package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/sse"
	"qianfilm/internal/storage"
	"qianfilm/internal/worker"
)

// JobHandler 对应原 index.mjs 的 /api/jobs 全部路由。
type JobHandler struct {
	store            *worker.Store
	projects         *repo.ProjectRepo
	workers          JobCanceler
	rt               *provider.Runtime
	broker           *sse.Broker
	db               *gorm.DB
	billing          JobBilling
	submitsPerMinute int
	generationMu     sync.Mutex
	generationWindow time.Time
	generationCounts map[string]int
}

// JobCanceler 解耦 handler 与 worker 实例（main 装配时注入）。
type JobCanceler interface {
	Cancel(id string) error
}

func NewJobHandler(store *worker.Store, projects *repo.ProjectRepo, canceler JobCanceler, rt *provider.Runtime, broker *sse.Broker, db *gorm.DB) *JobHandler {
	return &JobHandler{store: store, projects: projects, workers: canceler, rt: rt, broker: broker, db: db}
}

// cfg 取当前配置快照（模型/密钥后台改完即时生效）。
func (h *JobHandler) cfg() *provider.Config { return h.rt.Get() }

// allowedKinds 对应原 enqueue 的 kind 白名单。
var allowedKinds = map[string]bool{
	"outline": true, "assets": true, "shots": true, "shot-layout": true,
	"rewrite": true, "summary": true, "shot-links": true, "next-episode": true,
	"image": true, "shot-image": true, "speech": true, "video": true,
	"render": true, "batch": true, "subtitle-align": true,
	// 2 代画布的节点运行：按拓扑顺序逐个跑节点，结果写回节点自身 data。
	// 单独立一个 kind 而不是复用 batch —— 语义差得远：
	// batch 是「同一批素材各出一份」，画布是「上游出图后下游拿它当输入」，必须严格串行。
	"canvas-node":               true,
	provider.CanvasStructureJob: true, provider.CanvasPromptOptimizeJob: true,
	provider.DirectorImageJob: true,
	provider.VoiceDesignJob:   true,
}

// JobBilling 入队/重试时的计费钩子，由 BillingHandler 实现。
//
// 抽成接口而不是直接依赖 *BillingHandler：job 包不需要知道账务细节，
// 也避免 handler 内部互相 import 循环。
type JobBilling interface {
	CreateBilledJob(store *worker.Store, user *model.User, job *model.Job, project *domain.Project, input map[string]any) error
	QuoteForRequest(ctx context.Context, user *model.User, project *domain.Project, input map[string]any) (map[string]any, error)
	CheckBonnieRetry(jobID string) error
	// ApplyJobModels 按套餐权限校验模型并写进 input（视频不在授权内直接拒绝）。
	ApplyJobModels(user *model.User, project map[string]any, kind string, input map[string]any) error
}

// SetBilling 注入计费钩子（main 装配时调用）。
func (h *JobHandler) SetBilling(b JobBilling) { h.billing = b }

func (h *JobHandler) SetGenerationRateLimit(limit int) { h.submitsPerMinute = limit }

func (h *JobHandler) QueueDepth(ctx context.Context) (int64, error) {
	return h.store.QueueDepth(ctx)
}

type enqueueReq struct {
	Kind           string          `json:"kind"`
	Input          json.RawMessage `json:"input"`
	IdempotencyKey string          `json:"idempotencyKey"`
	QuoteHash      string          `json:"quoteHash"`
}

// Enqueue POST /api/projects/:id/jobs
// 语义对齐原 index.mjs 的 jobs POST：kind 白名单、revision 一致性、
// 幂等键查重（同 key 返回原任务）、validateJob 前置校验、单任务并发限制。
func (h *JobHandler) Enqueue(c *gin.Context) {
	projectID := c.Param("id")
	userID := middleware.UserID(c)

	var body enqueueReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	kind := body.Kind
	if kind == "" {
		// 原版 kind 在 input 里；两种形态都支持
		input0, err := parseJobInput(body.Input)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		kind = strOf(input0["kind"])
	}
	if !allowedKinds[kind] {
		apperr.Fail(c, apperr.New("任务类型无效"))
		return
	}

	project, err := h.projects.GetOwned(projectID, userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	input, err := parseJobInput(body.Input)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	input["kind"] = kind
	clearJobProgress(input)
	h.submitProjectJob(c, userID, project, kind, input, body.IdempotencyKey, body.QuoteHash, "")
}

// Execution progress and provider receipts are written by the worker. Exclude them
// from new submissions and quotes, including fields that batch execution expands.
func clearJobProgress(input map[string]any) {
	for _, key := range []string{"index", "results", "resultText", "outlinePlan", "outlineUsage", "storyboardUsage", "textFailure", "remoteTask", "canvasRun", "retryOf", "quoteHash", "libraryId"} {
		delete(input, key)
	}
	if targets, ok := input["targets"].([]any); ok {
		for _, raw := range targets {
			target, _ := raw.(map[string]any)
			for _, key := range []string{"done", "status", "error", "index", "results", "remoteTask", "targets", "library", "libraryId", "models", "outlinePlan", "canvasRun", "canvasNodeId", "nodeId", "sceneViewCount", "imageReferenceMode"} {
				delete(target, key)
			}
		}
	}
}

// submitProjectJob 项目任务的公共落地流程：幂等查重 → 画布展开 → 入队前校验 →
// 音色补齐 → 模型授权 → 同项目串行 → 冻结积分 → 建任务。
//
// 抽出来的原因：除了 POST /projects/:id/jobs，**资产中心点开「项目里的」角色**
// 也要走同一套流程（见 enqueueProjectAssetJob）。此前那条入口只查 library 表，
// 项目资产一律 404「资产不存在」，用户看到的却是「换个音色重新配音，一直生成不了」。
func (h *JobHandler) submitProjectJob(c *gin.Context, userID string, project *domain.Project, kind string, input map[string]any, clientKey, quoteHash, retryOf string) {
	projectID := project.ID
	delete(input, "library")
	delete(input, "libraryId")
	canvasResult := provider.IsCanvasResultJob(kind)
	// kind 必须落到 input 里：计费和 worker 都从
	// input["kind"] 读任务类型，缺了就会被计价层判成「任务类型无效」，
	// 表现是任务压根建不出来、也没有任何任务记录。
	input["kind"] = kind

	// 幂等键查重（对齐原 findJobByKey）：同 key 且同项目同类型 → 返回原任务
	idempotency := clientKey
	if idempotency == "" {
		idempotency = strOf(input["key"])
	}
	if idempotency == "" {
		idempotency = newID()
	} else if h.respondExistingJob(c, userID, projectID, kind, idempotency) {
		return
	}

	if canvasResult {
		// 结果只写入任务。丢弃客户端提供的执行状态、模型覆盖和结算字段。
		if kind == provider.DirectorImageJob {
			input = map[string]any{"kind": kind, "image": directorImageKey(strOf(input["image"])),
				"targetKind": strOf(input["targetKind"]), "targetName": strOf(input["targetName"])}
		} else {
			input = map[string]any{"kind": kind, "messages": input["messages"]}
		}
		if retryOf != "" {
			input["retryOf"] = retryOf
		}
		if h.billing == nil {
			apperr.Fail(c, apperr.WithStatus(503, "积分计费服务暂不可用"))
			return
		}
	} else {
		if clientRev, ok := input["revision"].(float64); ok && int64(clientRev) != project.Revision && kind != "canvas-node" {
			apperr.Fail(c, apperr.WithStatus(409, "项目已更新，请刷新后重试"))
			return
		}
		input["revision"] = project.Revision
	}

	// canvasOptions：画布批量执行把 canvasOptions 展开为 batch targets + 快照。
	if kind == "batch" {
		if opts, ok := input["canvasOptions"].(map[string]any); ok && len(opts) > 0 {
			plan, err := canvas.PlanCanvas(project, opts, project.Revision)
			if err != nil {
				apperr.Fail(c, err)
				return
			}
			if len(plan.Targets) == 0 {
				apperr.Fail(c, apperr.WithStatus(409, "画布中的所选结果均已就绪，无需生成"))
				return
			}
			targets := make([]any, 0, len(plan.Targets))
			for _, t := range plan.Targets {
				rawTarget, _ := json.Marshal(t)
				var m map[string]any
				_ = json.Unmarshal(rawTarget, &m)
				targets = append(targets, m)
			}
			input["targets"] = targets
			input["index"] = 0
			input["canvasRun"] = map[string]any{
				"snapshot": plan.Snapshot, "options": plan.Options, "skipped": plan.Skipped,
			}
		}
		delete(input, "canvasOptions")
	}

	// canvas-node：把「要跑哪些节点」展开成按拓扑顺序排好的 targets。
	//
	// 展开放在入队这一步，是为了让**报价与执行用同一份清单**：
	// billing.QuoteJob 直接数 targets，worker 逐项跑，
	// 两边看到的节点集合、顺序、时长完全一致，不会出现「报价 3 个、执行 5 个」。
	if kind == "canvas-node" {
		delete(input, "targets")
		if err := expandCanvasTargets(project, input); err != nil {
			apperr.Fail(c, err)
			return
		}
	} else {
		delete(input, "canvasNodeId")
		delete(input, "nodeId")
	}

	// 冻结本次生成使用的模型，再用同一配置校验服务是否就绪。
	cfg := *h.cfg()
	if h.billing != nil {
		if err := h.billing.ApplyJobModels(middleware.CurrentUser(c), projectToMap(project), kind, input); err != nil {
			apperr.Fail(c, err)
			return
		}
		models, _ := input["models"].(map[string]any)
		cfg.ApplyJobModels(models)
	}
	if err := validateJob(project, &cfg, kind, input); err != nil {
		apperr.Fail(c, err)
		return
	}

	// 旁白配音：入队字段 {narration:true, speechText, voiceId, speed, shotId}。
	//
	// 旁白不属于任何角色资产，所以不能走下面两条路（lineId 找台词 / assetId 找
	// 声音素材）。产物由 worker 写回 shot.narration.url，随后作为参考音频
	// 跟着视频请求发给模型 —— 这就是「配置旁白的声音」整条链路的中间环节。
	if kind == "speech" && boolOf(input["narration"]) {
		if err := resolveNarrationVoiceInput(project, input); err != nil {
			apperr.Fail(c, err)
			return
		}
	}

	// 台词配音：对齐 dubbingTarget —— 入队时解析音色与指纹并合并进 input，
	// worker 侧 executeSpeech 直接消费 voiceId/speed/speechFingerprint。
	if kind == "speech" && !boolOf(input["narration"]) && strOf(input["lineId"]) != "" {
		voice, fingerprint, err := dubbingTargetOf(project, input)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		for k, v := range voice {
			input[k] = v
		}
		input["speechFingerprint"] = fingerprint
	}

	// 非台词配音（角色试听 / 声音素材）同样要在入队时补齐音色，
	// 对齐原版 index.mjs:799-801。
	if kind == "speech" && !boolOf(input["narration"]) && strOf(input["lineId"]) == "" {
		if err := resolveSpeechVoiceInput(project, input); err != nil {
			apperr.Fail(c, err)
			return
		}
	}

	// batch 里的 speech 子任务同样在入队时解析音色（对齐原 validateJob batch 分支）。
	if kind == "batch" {
		targets, _ := input["targets"].([]any)
		for _, t := range targets {
			tm, ok := t.(map[string]any)
			if !ok {
				continue
			}
			delete(tm, "canvasNodeId")
			delete(tm, "nodeId")
			delete(tm, "models")
			if strOf(tm["kind"]) == "video" {
				if strOf(tm["episodeId"]) == "" {
					tm["episodeId"] = strOf(input["episodeId"])
				}
				// 串行批次会覆盖上一项的参数；即使本项没有分段也要写入空值。
				tm["segmentId"] = strOf(tm["segmentId"])
			}
			if strOf(tm["kind"]) != "speech" || strOf(tm["lineId"]) == "" {
				continue
			}
			sub := map[string]any{
				"episodeId": tm["episodeId"], "shotId": tm["shotId"], "lineId": tm["lineId"],
			}
			if sub["episodeId"] == nil {
				sub["episodeId"] = input["episodeId"]
			}
			voice, fingerprint, err := dubbingTargetOf(project, sub)
			if err != nil {
				apperr.Fail(c, err)
				return
			}
			for k, v := range voice {
				tm[k] = v
			}
			tm["speechFingerprint"] = fingerprint
		}
	}

	// 计费：入队前先冻结积分（对齐原 store.onJobQueued）。
	// quoteHash 是「用户确认过的那份报价」的指纹，必须落进 input：
	// 重试时要拿它再比对一次，报价变了就不许按旧价重跑。
	// 注意顺序 —— 先冻结再建任务：冻结失败（402 余额不足 / 409 报价已变）
	// 时不该留下一条排队中的任务。jobID 提前生成，hold 直接挂在它上面。
	if quoteHash != "" {
		input["quoteHash"] = quoteHash
	}
	sanitized, err := json.Marshal(input)
	if err != nil {
		apperr.Fail(c, apperr.New("任务参数无效"))
		return
	}
	jobID := newID()
	job := model.Job{
		ID: jobID, ProjectID: projectID, OwnerID: userID,
		Kind: kind, Status: "queued", Progress: 0,
		Input:          string(sanitized),
		IdempotencyKey: idempotency,
		CreatedAt:      time.Now(), UpdatedAt: time.Now(),
	}
	h.acceptJob(c, &job, project, input)
}

func (h *JobHandler) acceptJob(c *gin.Context, job *model.Job, project *domain.Project, input map[string]any) {
	if job.Kind == provider.VoiceDesignJob && h.billing == nil {
		apperr.Fail(c, apperr.WithStatus(503, "音色生成的积分计费暂不可用"))
		return
	}
	if err := h.takeGeneration(c.Request.Context(), job.OwnerID); err != nil {
		if h.respondExistingJob(c, job.OwnerID, job.ProjectID, job.Kind, job.IdempotencyKey) {
			return
		}
		apperr.Fail(c, err)
		return
	}
	var err error
	if h.billing != nil {
		err = h.billing.CreateBilledJob(h.store, middleware.CurrentUser(c), job, project, input)
	} else {
		err = h.store.CreateWithCharge(job, func(tx *sql.Tx) error {
			return lockJobTarget(tx, job, input["library"] == true)
		})
	}
	if err != nil {
		if !h.respondExistingJob(c, job.OwnerID, job.ProjectID, job.Kind, job.IdempotencyKey) {
			apperr.Fail(c, err)
		}
		return
	}
	c.JSON(http.StatusAccepted, worker.Public(job))
}

func (h *JobHandler) takeGeneration(ctx context.Context, ownerID string) error {
	if h.submitsPerMinute <= 0 {
		return nil
	}
	limiter := cache.Default()
	wait, err := limiter.Take(ctx, "generation:"+ownerID, h.submitsPerMinute, time.Minute, 0)
	if !limiter.Enabled() || err != nil {
		h.generationMu.Lock()
		now := time.Now()
		if !now.Before(h.generationWindow) {
			h.generationWindow = now.Truncate(time.Minute).Add(time.Minute)
			h.generationCounts = make(map[string]int)
		}
		if h.generationCounts[ownerID] >= h.submitsPerMinute {
			wait = h.generationWindow.Sub(now)
		} else {
			h.generationCounts[ownerID]++
		}
		h.generationMu.Unlock()
	}
	if wait > 0 {
		seconds := (wait + time.Second - 1) / time.Second
		return apperr.WithStatus(http.StatusTooManyRequests, fmt.Sprintf("生成请求过于频繁，请在 %d 秒后重试", seconds))
	}
	return nil
}

func (h *JobHandler) respondExistingJob(c *gin.Context, userID, projectID, kind, key string) bool {
	previous, err := h.store.GetByKey(key)
	if err != nil || previous == nil {
		return false
	}
	if previous.OwnerID != userID || previous.ProjectID != projectID || previous.Kind != kind {
		apperr.Fail(c, apperr.Conflict("请求标识已用于其他任务"))
		return true
	}
	c.JSON(http.StatusAccepted, worker.Public(previous))
	return true
}

// libraryKinds 全局资产库允许的任务类型（对齐原 index.mjs：
// 「全局资产仅支持图片或配音生成」）。
var libraryKinds = map[string]bool{"image": true, "speech": true, "batch": true, provider.VoiceDesignJob: true}

// LibraryEnqueue POST /api/assets/:id/jobs —— 全局资产库的「生成 / 重绘」。
//
// 素材库条目不属于任何项目，所以这里和项目入队有两点差异：
//   - job.project_id 存的是资产 id。任务中心据此把归属显示成资产名
//     （前端 ownerName / openTarget 已按 job.library 分流到「打开资产库」）。
//   - input 里带 library=true + libraryId，worker 侧据此合成项目快照、
//     并由 finishLibrary 把结果写回 library 表（写 image/versions，不进项目）。
//
// 其余语义与项目入队一致：kind 白名单、幂等键查重、validateJob 前置校验、
// 同一资产同时只允许一个进行中任务。
func (h *JobHandler) LibraryEnqueue(c *gin.Context) {
	userID := middleware.UserID(c)
	assetID := c.Param("id")
	if h.db == nil {
		apperr.Fail(c, apperr.New("资产服务未启动"))
		return
	}

	var body enqueueReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	input, err := parseJobInput(body.Input)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	kind := body.Kind
	if kind == "" {
		kind = strOf(input["kind"])
	}
	if !libraryKinds[kind] {
		apperr.Fail(c, apperr.WithStatus(409, "全局资产仅支持图片、配音或音色生成"))
		return
	}
	clearJobProgress(input)

	p, library, err := h.jobAssetProject(userID, assetID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if !library {
		input["assetId"], input["revision"] = assetID, float64(p.Revision)
		h.submitProjectJob(c, userID, p, kind, input, body.IdempotencyKey, body.QuoteHash, "")
		return
	}
	h.submitLibraryJob(c, p, kind, input, body.IdempotencyKey, body.QuoteHash)
}

func (h *JobHandler) submitLibraryJob(c *gin.Context, p *domain.Project, kind string, input map[string]any, idempotency, quoteHash string) {
	userID, assetID := middleware.UserID(c), p.ID
	// 幂等键查重（对齐 findJobByKey：同 key 同资产同类型返回原任务）。
	if idempotency == "" {
		idempotency = strOf(input["key"])
	}
	if idempotency == "" {
		idempotency = newID()
	} else if h.respondExistingJob(c, userID, assetID, kind, idempotency) {
		return
	}
	if err := prepareLibraryJob(p, kind, input); err != nil {
		apperr.Fail(c, err)
		return
	}
	input["quoteHash"] = quoteHash
	if h.billing != nil {
		if err := h.billing.ApplyJobModels(middleware.CurrentUser(c), projectToMap(p), kind, input); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	var active int64
	if err := h.store.CountActive(assetID, &active); err != nil {
		apperr.Fail(c, err)
		return
	}
	if active > 0 {
		apperr.Fail(c, apperr.Conflict("该资产已有进行中的任务，请等待完成或先取消"))
		return
	}
	sanitized, err := json.Marshal(input)
	if err != nil {
		apperr.Fail(c, apperr.New("任务参数无效"))
		return
	}
	job := model.Job{
		ID: newID(), ProjectID: assetID, OwnerID: userID, Kind: kind, Status: "queued",
		Input: string(sanitized), IdempotencyKey: idempotency, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	h.acceptJob(c, &job, p, input)
}

func prepareLibraryJob(p *domain.Project, kind string, input map[string]any) error {
	assetID := p.ID
	input["kind"] = kind
	input["library"] = true
	input["libraryId"] = assetID
	input["assetId"] = assetID
	input["revision"] = float64(0)
	if _, hasReferenceMode := input["imageReferenceMode"]; hasReferenceMode {
		return apperr.Conflict("请在项目工作台的角色、场景与道具编辑中使用参考图模式")
	}

	// 多候选：targets 全部指向本资产（对齐原版 batch 校验），缺省按 candidateCount 补齐。
	if kind == "batch" {
		count := 0
		if v, ok := input["candidateCount"].(float64); ok {
			count = int(v)
		}
		if count < 1 {
			count = 1
		}
		targets, _ := input["targets"].([]any)
		if len(targets) == 0 {
			if count > batchTargetLimit {
				return apperr.New("批量候选数量过多")
			}
			for i := 0; i < count; i++ {
				targets = append(targets, map[string]any{"kind": "image", "assetId": assetID})
			}
		}
		for _, t := range targets {
			tm, ok := t.(map[string]any)
			if !ok || strOf(tm["kind"]) != "image" || strOf(tm["assetId"]) != assetID {
				return apperr.New("候选图片必须属于当前资产")
			}
		}
		input["candidateCount"] = float64(len(targets))
		input["targets"] = targets
	}

	// 素材库里的角色试听同样要在入队时补齐音色（与项目入队同一套规则）。
	if kind == "speech" && strOf(input["lineId"]) == "" {
		return resolveSpeechVoiceInput(p, input)
	}
	return nil
}

// jobAssetProject loads either a library asset or the project that owns the asset.
func (h *JobHandler) jobAssetProject(userID, assetID string) (*domain.Project, bool, error) {
	if h.projects == nil || h.db == nil {
		return nil, false, apperr.NotFound("资产不存在")
	}
	var library model.Library
	err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&library).Error
	if err == nil {
		var asset domain.Asset
		if err := json.Unmarshal([]byte(library.Data), &asset); err != nil {
			return nil, false, apperr.New("素材库数据损坏")
		}
		return &domain.Project{ID: assetID, Title: asset.Name, Archived: asset.Archived || library.Archived, Assets: []domain.Asset{asset}}, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	var rows []model.Project
	if err := h.db.Where("owner_id = ? AND data LIKE ?", userID, "%"+assetID+"%").
		Select("id").Find(&rows).Error; err != nil {
		return nil, false, err
	}
	for _, r := range rows {
		p, err := h.projects.GetOwned(r.ID, userID)
		if err != nil {
			continue
		}
		for i := range p.Assets {
			if p.Assets[i].ID == assetID {
				return p, false, nil
			}
		}
	}
	return nil, false, apperr.NotFound("资产不存在")
}

func (h *JobHandler) LibraryQuote(c *gin.Context) {
	var input map[string]any
	if c.ShouldBindJSON(&input) != nil || input == nil || !libraryKinds[strOf(input["kind"])] {
		apperr.Fail(c, apperr.New("请提供有效的资产生成参数"))
		return
	}
	clearJobProgress(input)
	delete(input, "library")
	delete(input, "models")
	p, library, err := h.jobAssetProject(middleware.UserID(c), c.Param("id"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	input["assetId"], input["revision"] = c.Param("id"), float64(p.Revision)
	if library {
		if err := prepareLibraryJob(p, strOf(input["kind"]), input); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	h.writeJobQuote(c, p, input)
}

func (h *JobHandler) writeJobQuote(c *gin.Context, p *domain.Project, input map[string]any) {
	if h.billing == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "积分计费服务暂不可用"))
		return
	}
	quote, err := h.billing.QuoteForRequest(c.Request.Context(), middleware.CurrentUser(c), p, input)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, quote)
}

// List GET /api/jobs?project=xxx&limit=&offset=
//
// 返回两段数据：
//   - jobs：**已结束**任务的分页结果（limit/offset 作用于此，total/hasMore 也按它算）
//   - active：全部排队/执行中的任务（不分页，保证正在跑的任务永远看得到）
func (h *JobHandler) List(c *gin.Context) {
	userID := middleware.UserID(c)
	projectID := c.Query("project")
	limit := clampQueryInt(c.Query("limit"), 30, 1, 200)
	offset := clampQueryInt(c.Query("offset"), 0, 0, 1<<20)
	jobs, total, err := h.store.ListPage(userID, projectID, limit, offset)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]worker.PublicJob, 0, len(jobs))
	for i := range jobs {
		out = append(out, worker.Public(&jobs[i]))
	}
	activeOut := []worker.PublicJob{}
	if active, err := h.store.ActiveJobs(userID, projectID); err == nil {
		for i := range active {
			activeOut = append(activeOut, h.store.PublicJob(c.Request.Context(), &active[i]))
		}
	}
	counts, _ := h.store.CountByStatus(userID, projectID)
	c.JSON(http.StatusOK, gin.H{
		"jobs": out, "active": activeOut, "total": total, "counts": counts,
		"hasMore": int64(offset+len(out)) < total,
	})
}

// Events GET /api/jobs/events —— SSE 任务状态推送。
// 客户端 EventSource 订阅后，先收到当前任务快照，随后收到增量变更。
// 消息为 `data: <PublicJob JSON>\n\n`，每 15s 心跳一次 `: keepalive`。
func (h *JobHandler) Events(c *gin.Context) {
	userID := middleware.UserID(c)
	if h.broker == nil {
		apperr.Fail(c, apperr.New("实时推送未启用"))
		return
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		apperr.Fail(c, apperr.New("当前连接不支持流式推送"))
		return
	}
	// 关键：SSE 是长连接，而 http.Server 的 WriteTimeout（5 分钟）是**整个响应**的绝对
	// 写截止时间，到点由底层连接直接掐断，心跳也救不回来——表现为「连了 5 分钟就断一次」，
	// 用户看到的就是进度条卡住不实时。这里把本请求的写截止时间清掉，改由心跳判定存活：
	// 写失败＝对端已断开，主动退出并释放订阅。
	if rc := http.NewResponseController(c.Writer); rc != nil {
		if err := rc.SetWriteDeadline(time.Time{}); err != nil {
			log.Printf("sse: 取消失败于清除写截止时间: %v", err)
		}
	}
	ch, cancel := h.broker.Subscribe(userID)
	defer cancel()

	// 初始快照：只推**进行中**的任务。
	//
	// 原来这里推最近 200 条，前端收到后全部 upsert 进列表，等于绕过了分页，
	// 任务一多就变成「进任务中心先渲染几百条」。历史数据由列表接口按页取。
	if jobs, err := h.store.ActiveJobs(userID, ""); err == nil {
		for i := range jobs {
			if payload, err := json.Marshal(h.store.PublicJob(c.Request.Context(), &jobs[i])); err == nil {
				fmt.Fprintf(c.Writer, "data: %s\n\n", storage.RewriteJSON(payload))
			}
		}
	}
	flusher.Flush()

	// write 统一处理写错误：对端断开后必须立刻退出，否则 goroutine 与 broker 订阅会堆积
	// （切页/关标签页反复连接后，服务端会攥着一堆死连接，广播被白白分摊）。
	write := func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(c.Writer, format, args...); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case payload := <-ch:
			if !write("data: %s\n\n", storage.RewriteJSON(payload)) {
				return
			}
		case <-heartbeat.C:
			// 心跳必须发成**具名事件**而不是纯注释行：EventSource 只把 data 行交给 JS，
			// 注释行前端完全看不到，没法判断「连接还活着但没消息」还是「连接已经死了」。
			// 前端据此做存活看门狗，超时主动重连，不需要任何轮询。
			if !write(": keepalive\n\nevent: ping\ndata: {}\n\n") {
				return
			}
		case <-c.Request.Context().Done():
			return
		}
	}
}

// Get GET /api/jobs/:id —— 前端任务中心轮询。
func (h *JobHandler) Get(c *gin.Context) {
	userID := middleware.UserID(c)
	job, err := h.store.GetOwned(c.Param("id"), userID)
	if err != nil {
		apperr.Fail(c, apperr.NotFound("任务不存在"))
		return
	}
	response := struct {
		worker.PublicJob
		ResultText string `json:"resultText,omitempty"`
	}{PublicJob: h.store.PublicJob(c.Request.Context(), job)}
	if job.Status == "completed" && provider.IsCanvasResultJob(job.Kind) {
		var result struct {
			Text string `json:"resultText"`
		}
		if json.Unmarshal([]byte(job.Input), &result) == nil {
			response.ResultText = result.Text
		}
	}
	c.JSON(http.StatusOK, response)
}

// Cancel POST /api/jobs/:id/cancel
func (h *JobHandler) Cancel(c *gin.Context) {
	userID := middleware.UserID(c)
	job, err := h.store.GetOwned(c.Param("id"), userID)
	if err != nil {
		apperr.Fail(c, apperr.NotFound("任务不存在"))
		return
	}
	if job.Kind == model.JobInlineCanvasText {
		apperr.Fail(c, apperr.Conflict("请在画布对话中停止此次生成"))
		return
	}
	if err := h.workers.Cancel(c.Param("id")); err != nil {
		apperr.Fail(c, err)
		return
	}
	updated, err := h.store.Get(c.Param("id"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, worker.Public(updated))
}

// Retry POST /api/jobs/:id/retry —— 失败任务重试（原 retryOf 语义）。
// 对齐原版：重试时把 input.revision 重置为项目当前版本（项目在任务失败
// 期间可能被编辑过，保留旧 revision 会让重试立刻被乐观锁打死）。
func (h *JobHandler) Retry(c *gin.Context) {
	job, project, input, err := h.retryJob(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var body struct {
		QuoteHash string `json:"quoteHash"`
	}
	if c.Request.ContentLength > 0 && c.ShouldBindJSON(&body) != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if body.QuoteHash == "" {
		// Older clients can retry only when the originally confirmed quote still matches.
		var original map[string]any
		_ = json.Unmarshal([]byte(job.Input), &original)
		body.QuoteHash = strOf(original["quoteHash"])
	}
	key := "retry:" + job.ID
	if input["library"] == true {
		h.submitLibraryJob(c, project, job.Kind, input, key, body.QuoteHash)
		return
	}
	h.submitProjectJob(c, job.OwnerID, project, job.Kind, input, key, body.QuoteHash, job.ID)
}

func (h *JobHandler) RetryQuote(c *gin.Context) {
	_, project, input, err := h.retryJob(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.writeJobQuote(c, project, input)
}

func (h *JobHandler) retryJob(id, userID string) (*model.Job, *domain.Project, map[string]any, error) {
	job, err := h.store.GetOwned(id, userID)
	if err != nil {
		return nil, nil, nil, apperr.NotFound("任务不存在")
	}
	if job.Status != "failed" && job.Status != "cancelled" {
		return nil, nil, nil, apperr.Conflict("仅失败或已取消的任务可以重试")
	}
	if h.billing != nil {
		if err := h.billing.CheckBonnieRetry(job.ID); err != nil {
			return nil, nil, nil, err
		}
	}
	input, err := parseJobInput(json.RawMessage(job.Input))
	if err != nil {
		return nil, nil, nil, err
	}
	var project *domain.Project
	if input["library"] == true {
		var library bool
		project, library, err = h.jobAssetProject(userID, job.ProjectID)
		if err == nil && !library {
			err = apperr.NotFound("原素材库资产已不存在")
		}
	} else {
		project, err = h.projects.GetOwned(job.ProjectID, userID)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if job.Kind == "batch" || job.Kind == "canvas-node" {
		targets, _ := input["targets"].([]any)
		remaining := make([]any, 0, len(targets))
		var remainingNodeIDs []any
		for _, raw := range targets {
			target, _ := raw.(map[string]any)
			if target["done"] != true && target[canvas.TargetStatus] != "completed" {
				remaining = append(remaining, raw)
				if job.Kind == "canvas-node" {
					nodeID := strOf(target[canvas.TargetNodeID])
					if nodeID == "" {
						return nil, nil, nil, apperr.Conflict("原任务缺少画布节点编号，请从画布重新运行")
					}
					remainingNodeIDs = append(remainingNodeIDs, nodeID)
				}
			}
		}
		if len(remaining) == 0 {
			return nil, nil, nil, apperr.Conflict("此任务没有需要重试的项目")
		}
		input["targets"] = remaining
		if job.Kind == "canvas-node" {
			delete(input, "targets")
			delete(input, "canvasNodeId")
			input["canvasNodeIds"] = remainingNodeIDs
			input["includeUpstream"] = false
		}
	}
	clearJobProgress(input)
	delete(input, "models")
	input["revision"] = float64(project.Revision)
	input["kind"] = job.Kind
	input["retryOf"] = job.ID
	return job, project, input, nil
}

// noopCanceler 兜底（未装配 worker 时返回 409）。
type noopCanceler struct{}

func (noopCanceler) Cancel(id string) error { return apperr.WithStatus(409, "任务服务未启动") }

// resolveSpeechVoiceInput 为非台词配音任务补齐音色，对齐原版 index.mjs:796-801
// 的 kind==='speech' 分支：
//
//	if (b.shotId) { dubbingTarget }
//	else if (b.preview===true) { 取角色 speechVoice + checkedVoice }
//	else { 必须是未归档的 voice 素材 }
//
// 两个真实故障都出在这里：
//  1. 前端「生成角色试听」只发 {preview, assetId, speechText}，**不发音色**。
//     缺这一步 → input 无 voiceId → GenerateSpeech 用空音色，
//     被 `!containsString(SpeechVoices,"")` 拦成「请选择已配置的配音音色」，
//     而用户明明保存过音色（2026-11-12 现场：沈小满=female-yujie 仍报错）。
//  2. 声音素材（kind=voice）配音没有 kind/archived 守卫，归档素材也能拿去合成。
func resolveSpeechVoiceInput(p *domain.Project, input map[string]any) error {
	assetID := strOf(input["assetId"])
	if assetID == "" {
		return apperr.New("请先保存角色音色")
	}
	asset, err := assetOf(p, assetID)
	if err != nil {
		return err
	}
	if preview, _ := input["preview"].(bool); preview {
		if asset.Kind != "character" || asset.Archived {
			return apperr.New("请先保存角色音色")
		}
		voice, err := dubVoiceSettings(asset.SpeechVoice)
		if err != nil {
			return err
		}
		if voice == nil {
			return apperr.New("请先保存角色音色")
		}
		for k, v := range voice {
			input[k] = v
		}
		return nil
	}
	if asset.Kind != "voice" || asset.Archived {
		return apperr.New("请选择未归档的声音素材")
	}
	return nil
}

// resolveNarrationVoiceInput 补齐旁白配音任务的入队参数。
//
// 【这是「录音色样音」，不是「念旁白稿」】用户只要选一个音色，我们就用一段固定
// 台词（NarrationSampleText）把它合成出来，整段音频只作为**音色参考**随视频请求
// 发给视频模型；成片里的台词由分镜本身决定。所以这里不再要求前端传文字 ——
// 以前那句「请先填写旁白文字」正是用户投诉的来源（他要的是音色，不是稿子）。
//
// 与角色配音的区别：旁白没有资产，音色来自
//  1. 前端这次显式传的 voiceId（用户在「旁白音色」里选的）；
//  2. 否则回落到本集 episode.narrationVoice（「角色与旁白音色」面板存下的）。
//
// 两条都没有就明确报错 —— 空 voiceId 一路走到 GenerateSpeech 会被拦成
// 「请选择已配置的配音音色」，用户看到的错误跟自己刚才的操作对不上。
func resolveNarrationVoiceInput(p *domain.Project, input map[string]any) error {
	text := strings.TrimSpace(strOf(input["speechText"]))
	if text == "" {
		text = strings.TrimSpace(strOf(input["text"]))
	}
	if text == "" {
		// 没给词就是「录音色」：用固定样音台词，不让用户为了生成音色去编一句话。
		text = NarrationSampleText
	}
	if len([]rune(text)) > 1000 {
		return apperr.New("旁白文字不能超过 1000 个字符")
	}
	input["speechText"] = text
	delete(input, "text")

	ep, err := episodeOf(p, strOf(input["episodeId"]))
	if err != nil {
		return err
	}
	shotID := strOf(input["shotId"])
	if shotID == "" {
		return apperr.New("请先选择要配置旁白的镜头")
	}
	if _, err := shotOf(ep, shotID); err != nil {
		return err
	}

	if strings.TrimSpace(strOf(input["voiceId"])) == "" {
		if v := episodeNarrationVoiceID(ep); v != "" {
			input["voiceId"] = v
		}
	}
	if strings.TrimSpace(strOf(input["voiceId"])) == "" {
		return apperr.New("请先选择旁白音色")
	}
	if s := floatOf(input["speed"]); s <= 0 {
		input["speed"] = 1.0
	}
	return nil
}

// episodeNarrationVoiceID 取本集保存的旁白音色 id（没有就返回空串）。
func episodeNarrationVoiceID(ep *domain.Episode) string {
	if ep == nil || ep.NarrationVoice == nil {
		return ""
	}
	if m, ok := ep.NarrationVoice.(map[string]any); ok {
		return strings.TrimSpace(strOf(m["voiceId"]))
	}
	return strings.TrimSpace(strOf(ep.NarrationVoice))
}
