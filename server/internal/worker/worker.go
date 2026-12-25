package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/maphash"
	"log"
	"math"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/queue"
)

// JobRow 是 worker 视角的 job 行，input 里存 JSON。
// 对应原 jobs 表语义：同项目同时只允许一个 queued/running；
// nextJob 按 created_at 最旧优先；batch 类任务 index<total 时回 queued。
type JobRow struct {
	ID          string          `json:"id"`
	ProjectID   string          `json:"projectId"`
	OwnerID     string          `json:"ownerId"`
	Kind        string          `json:"kind"`
	Status      string          `json:"status"`
	Progress    int             `json:"progress"`
	Input       json.RawMessage `json:"input"`
	Error       string          `json:"error,omitempty"`
	Idempotency string          `json:"-"` // 不透出
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

// PublicJob 对应 store.mjs 的 publicJob()：前端可见形状。
// 原版会剥掉 input/idempotency_key，再从 input 派生只读字段：
// retryOf / execution / canvas+canvasSteps / library /
// completedTargets+totalTargets / generationResults。
type PublicJob struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Progress  int    `json:"progress"`
	// Cancelable 只有还没提交到上游服务商时才能取消；提交后前端隐藏取消入口。
	Cancelable bool      `json:"cancelable"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`

	RetryOf           string          `json:"retryOf,omitempty"`
	Execution         *JobExecution   `json:"execution,omitempty"`
	Canvas            bool            `json:"canvas,omitempty"`
	CanvasSteps       []CanvasStep    `json:"canvasSteps,omitempty"`
	Library           bool            `json:"library"`
	CompletedTargets  int             `json:"completedTargets,omitempty"`
	TotalTargets      int             `json:"totalTargets,omitempty"`
	GenerationResults []GenResultInfo `json:"generationResults,omitempty"`
}

// JobExecution 对应原 job-execution-core.js 的 execution 输出：任务中心/项目横幅的执行明细。
type JobExecution struct {
	Kind                 string `json:"kind"`
	TargetIndex          int    `json:"targetIndex"`
	TargetTotal          int    `json:"targetTotal,omitempty"`
	TargetName           string `json:"targetName,omitempty"`
	Phase                string `json:"phase"`
	StartedAt            string `json:"startedAt"`
	PhaseStartedAt       string `json:"phaseStartedAt"`
	TargetElapsedSeconds int    `json:"targetElapsedSeconds"`
	PhaseElapsedSeconds  int    `json:"phaseElapsedSeconds,omitempty"`
	TotalElapsedSeconds  int    `json:"totalElapsedSeconds"`
}

// CanvasStep 对应原 canvasRun.targets 的逐项进度。
type CanvasStep struct {
	NodeID   string `json:"nodeId"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Progress int    `json:"progress,omitempty"`
	// Error 该项失败的原始原因（2 代画布才有）。
	// 只给「哪一格挂了」用，不是整单错误 —— 整单错误在 PublicJob.Error。
	Error string `json:"error,omitempty"`
}

// GenResultInfo 对应原 generationResults：仅保留 kind/model/usage。
type GenResultInfo struct {
	Kind  string         `json:"kind"`
	Model string         `json:"model"`
	Usage map[string]any `json:"usage,omitempty"`
}

// Public 把 model.Job 转为前端可见形状（原版 publicJob 完整移植）。
func Public(j *model.Job) PublicJob {
	out := PublicJob{
		ID: j.ID, ProjectID: j.ProjectID, Kind: j.Kind,
		Status: j.Status, Progress: j.Progress, Error: provider.GenerationErrorMessage(j.Error),
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
	}
	if j.Status == model.JobAwaitingBonnie {
		out.Status = "queued"
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(j.Input), &detail); err == nil && detail != nil {
		if v, ok := detail["retryOf"].(string); ok && v != "" {
			out.RetryOf = v
		}
		out.Library, _ = detail["library"].(bool)
		out.Execution = publicExecution(j, detail)
		applyCanvasSteps(&out, detail)
		applyTargets(&out, j, detail)
		applyResults(&out, detail)
	}
	// 放在解析块外：input 为空或坏 JSON 时也要按状态给出正确的可取消性，
	// 不能让「排队中」因为解析失败而默认成不可取消。
	out.Cancelable = jobCancelable(j.Status, detail)
	return out
}

func jobCancelable(status string, detail map[string]any) bool {
	if status != "queued" && status != "running" && status != model.JobAwaitingBonnie {
		return false
	}
	return detail["imageSubmitted"] != true && !hasRemoteTask(detail)
}

func hasRemoteTask(detail map[string]any) bool {
	if detail == nil {
		return false
	}
	if value, ok := detail["remoteTask"]; ok && value != nil {
		return true
	}
	targets, _ := detail["targets"].([]any)
	for _, item := range targets {
		target, _ := item.(map[string]any)
		if target == nil {
			continue
		}
		if value, ok := target["remoteTask"]; ok && value != nil {
			return true
		}
	}
	return false
}

// RemoteSubmitted 判断任务是否已经把请求提交给上游服务商。
// 用于取消接口：上游已接单后本地取消只能停轮询，停不掉上游任务。
func RemoteSubmitted(input string) bool {
	detail := map[string]any{}
	if strings.TrimSpace(input) == "" || json.Unmarshal([]byte(input), &detail) != nil {
		return false
	}
	return detail["imageSubmitted"] == true || hasRemoteTask(detail)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// toInt 把 JSON 数字（float64）安全转 int。
func toInt(v any) int {
	f, ok := v.(float64)
	if !ok {
		return 0
	}
	return int(f)
}

// isIntVal 对应 Number.isInteger。
func isIntVal(v any) bool {
	f, ok := v.(float64)
	return ok && f == math.Trunc(f)
}

// parseISO 解析前端/worker 写入 input 的 ISO 时间串。
func parseISO(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func elapsedSeconds(end, from time.Time) int {
	d := end.Sub(from)
	if d < 0 {
		return 0
	}
	return int(d.Seconds())
}

// publicExecution 对应原 job-execution-core.js 的 publicExecution()：
// 从 input.execution 派生任务执行明细；不满足条件返回 nil（原版返回 {}）。
func publicExecution(j *model.Job, detail map[string]any) *JobExecution {
	raw, ok := detail["execution"].(map[string]any)
	if !ok {
		return nil
	}
	kind := str(raw["kind"])
	phase := str(raw["phase"])
	targetIndex := toInt(raw["targetIndex"])
	targetTotal := toInt(raw["targetTotal"])
	startedAt := str(raw["startedAt"])
	phaseStartedAt := str(raw["phaseStartedAt"])

	running := j.Status == "running" || j.Status == "queued"
	end := time.Now()
	if !running {
		end = j.UpdatedAt
	}

	if kind == "shots" || kind == "shot-layout" {
		if !((phase == "provider" || phase == "saving") &&
			isIntVal(raw["targetIndex"]) && isIntVal(raw["targetTotal"]) &&
			targetIndex >= 0 && targetTotal >= 1 && targetTotal <= 200 && targetIndex < targetTotal) {
			return nil
		}
		if j.Status == "queued" {
			if cp, ok := detail["storyboardCheckpoint"].(map[string]any); ok && toInt(cp["index"]) > targetIndex {
				return nil
			}
		}
		at, ok1 := parseISO(startedAt)
		_, ok2 := parseISO(phaseStartedAt)
		if !ok1 || !ok2 {
			return nil
		}
		return &JobExecution{
			Kind: kind, TargetIndex: targetIndex, TargetTotal: targetTotal,
			Phase: phase, StartedAt: startedAt, PhaseStartedAt: phaseStartedAt,
			TargetElapsedSeconds: elapsedSeconds(end, at),
			TotalElapsedSeconds:  elapsedSeconds(end, j.CreatedAt),
		}
	}

	phases := map[string]bool{"preparing": true, "provider": true, "downloading": true, "validating": true, "saving": true}
	// targetIndex 上限跟着批量上限走（原来是 39，即 40 项）。
	// 不放宽的话，>40 项的批次进度条会整段不显示。
	if !phases[phase] || (kind != "image" && kind != "shot-image") ||
		!isIntVal(raw["targetIndex"]) || targetIndex < 0 || targetIndex > 199 {
		return nil
	}
	// 批量任务对齐：running/queued 时只显示与 input.index 一致的那一项
	if _, ok := detail["targets"].([]any); ok && running {
		if idx, ok := detail["index"].(float64); ok && targetIndex != int(idx) {
			return nil
		}
	}
	started, ok1 := parseISO(startedAt)
	phaseAt, ok2 := parseISO(phaseStartedAt)
	if !ok1 || !ok2 {
		return nil
	}
	name := []rune(str(raw["targetName"]))
	if len(name) > 180 {
		name = name[:180]
	}
	return &JobExecution{
		Kind: kind, TargetIndex: targetIndex,
		TargetName: string(name), Phase: phase,
		StartedAt: startedAt, PhaseStartedAt: phaseStartedAt,
		TargetElapsedSeconds: elapsedSeconds(end, started),
		PhaseElapsedSeconds:  elapsedSeconds(end, phaseAt),
		TotalElapsedSeconds:  elapsedSeconds(end, j.CreatedAt),
	}
}

// applyCanvasSteps 对应原 canvasRun 展开：画布自动执行的逐项进度。
//
// 两代画布共用这里：
//   - 1 代（canvasRun.targets）靠 index 推状态，因为那时没有逐项状态字段；
//   - 2 代（canvas-node.targets）每项自带 status，直接读，别再去猜。
//
// 为什么非要分开判：2 代的 index 会因为「跳过上游失败的下游」一次前进好几格，
// 用 index 推断状态会把被跳过的项显示成「已完成」—— 用户看画布时会以为
// 那几张图真的出来了，实际它们根本没跑。
func applyCanvasSteps(out *PublicJob, detail map[string]any) {
	if run, ok := detail["canvasRun"].(map[string]any); ok {
		applyLegacyCanvasSteps(out, detail, run)
		return
	}
	targets, ok := detail["targets"].([]any)
	if !ok || len(targets) == 0 {
		return
	}
	// 只有画布节点的 targets 才有 canvasNodeId；普通 batch 也会写 targets，
	// 不加这个判据会把图片批次也显示成「画布执行中」。
	if str(mustMap(targets[0])[canvas.TargetNodeID]) == "" {
		return
	}
	index := toInt(detail["index"])
	out.Canvas = true
	explicitRunning := false
	for _, raw := range targets {
		if t, ok := raw.(map[string]any); ok && str(t[canvas.TargetStatus]) == "running" {
			explicitRunning = true
			break
		}
	}
	steps := make([]CanvasStep, 0, len(targets))
	for i, t := range targets {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}
		status := str(m[canvas.TargetStatus])
		if status == "" {
			status = "queued"
			if i < index {
				status = "completed"
			}
		}
		errorText := provider.GenerationErrorMessage(str(m[canvas.TargetError]))
		if status == "queued" || status == "running" {
			switch {
			case out.Status == "cancelled":
				status = "cancelled"
			case out.Status == "failed" && i == index:
				status = "failed"
				errorText = out.Error
			case out.Status == "failed":
				status = "skipped"
			case out.Status == "running" && status == "running":
				// 并发画布：同一时间可能有多个 target 处于 running。
				status = "running"
			case out.Status == "running" && !explicitRunning && i == index:
				// 旧版串行任务没有逐项 running 状态，按执行下标补上。
				status = "running"
			default:
				status = "queued"
			}
		}
		step := CanvasStep{
			NodeID: str(m[canvas.TargetNodeID]), Label: str(m[canvas.TargetLabel]),
			Kind: str(m[canvas.TargetNodeKind]), Status: status,
			Error: errorText,
		}
		if status == "running" {
			step.Progress = min(99, max(0, out.Progress))
		}
		steps = append(steps, step)
	}
	out.CanvasSteps = steps
}

// mustMap 安全取 map（不是 map 就返回空 map，调用方不用重复断言）。
func mustMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

// applyLegacyCanvasSteps 1 代 canvasRun.targets 的进度（保持原行为）。
func applyLegacyCanvasSteps(out *PublicJob, detail, run map[string]any) {
	targets, ok := run["targets"].([]any)
	if !ok {
		return
	}
	index := toInt(detail["index"])
	out.Canvas = true
	steps := make([]CanvasStep, 0, len(targets))
	for i, t := range targets {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}
		status := "queued"
		if i < index {
			status = "completed"
		} else if i == index {
			switch out.Status {
			case "running":
				status = "running"
			case "failed":
				status = "failed"
			case "cancelled":
				status = "cancelled"
			}
		} else if out.Status == "cancelled" {
			status = "cancelled"
		}
		steps = append(steps, CanvasStep{
			NodeID: str(m["nodeId"]), Label: str(m["label"]),
			Kind: str(m["kind"]), Status: status,
		})
	}
	out.CanvasSteps = steps
}

// applyTargets 对应原 completedTargets/totalTargets 三分支。
func applyTargets(out *PublicJob, j *model.Job, detail map[string]any) {
	if cp, ok := detail["storyboardCheckpoint"].(map[string]any); ok {
		out.CompletedTargets = toInt(cp["index"])
		out.TotalTargets = toInt(cp["total"])
		return
	}
	if op, ok := detail["outlinePlan"].(map[string]any); ok {
		total := toInt(op["total"])
		if j.Status == "completed" {
			out.CompletedTargets = total
		} else if eps, ok := op["episodes"].([]any); ok {
			out.CompletedTargets = len(eps)
		}
		out.TotalTargets = total
		return
	}
	if targets, ok := detail["targets"].([]any); ok {
		out.CompletedTargets = toInt(detail["index"])
		out.TotalTargets = len(targets)
	}
}

// applyResults 对应原 generationResults：input.results 仅保留 kind/model/usage。
func applyResults(out *PublicJob, detail map[string]any) {
	results, ok := detail["results"].([]any)
	if !ok || len(results) == 0 {
		return
	}
	list := make([]GenResultInfo, 0, len(results))
	for _, r := range results {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		usage, _ := m["usage"].(map[string]any)
		list = append(list, GenResultInfo{Kind: str(m["kind"]), Model: str(m["model"]), Usage: usage})
	}
	out.GenerationResults = list
}

// Store 是 worker 使用的 job 存取层。
type Store struct {
	db        *gorm.DB
	queue     *queue.Redis
	jobEvents [32]sync.Mutex
	// notify 在任务状态变更后回调（ownerID + 完整 job），
	// 由 main 注入 SSE Broker 的 Publish，实现无轮询推送。
	notify func(ownerID string, job *model.Job)
	// settle 在任务状态变更后结算冻结积分（由 main 注入 billing）。
	settle func(jobID string)
}

func NewStore(db *gorm.DB) *Store { return &Store{db: db} }

func (s *Store) SetQueue(q *queue.Redis) { s.queue = q }

// SetNotify 注入状态变更通知回调。
func (s *Store) SetNotify(fn func(ownerID string, job *model.Job)) { s.notify = fn }

// SetSettle 注入结算回调（对应原版 store.onJobState → billing.reconcileJob）。
//
// 领取、重排队、取消和终态触发对账。Redis 进度心跳只更新展示数据。
func (s *Store) SetSettle(fn func(jobID string)) { s.settle = fn }

// SetJobExecution 把分批任务的执行明细写进 `job.input.execution`。
//
// 为什么单独一个方法：progress 只能表达「完成了百分之几」，一批几分钟的等待里
// 数字纹丝不动，用户无法判断是在等模型还是卡死。把「第几批 / 哪一步 / 本批什么时候开始」
// 写进 input 后，Public() 的 publicExecution 会派生出：
//
//	文字分析 · 第 10/11 批 · 总用时 4 分 12 秒
//	等待文字模型返回 · 本批已用 2 分 30 秒
//
// 只更新 input 并推送，不动 status/progress；条件更新保证已取消/已结束的任务不被改回。
func (s *Store) SetJobExecution(id string, execution map[string]any) error {
	var job model.Job
	if err := s.db.First(&job, "id = ?", id).Error; err != nil {
		return err
	}
	raw := map[string]any{}
	if job.Input != "" {
		_ = json.Unmarshal([]byte(job.Input), &raw)
	}
	raw["execution"] = execution
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	res := s.db.Model(&model.Job{}).
		Where("id = ? AND status IN ?", id, []string{"queued", "running"}).
		Update("input", string(encoded))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		s.notifyJob(id)
	}
	return nil
}

// notifyJob 读最新 job 并回调。失败静默（推送是尽力而为）。
func (s *Store) notifyJob(id string) {
	if s.settle != nil {
		s.settle(id)
	}
	if s.notify == nil && s.queue == nil {
		return
	}
	unlock := s.lockJobEvent(id)
	defer unlock()
	if j, err := s.GetJob(id); err == nil {
		s.publishJob(j)
	}
}

var eventLockSeed = maphash.MakeSeed()

func (s *Store) lockJobEvent(id string) func() {
	mu := &s.jobEvents[maphash.String(eventLockSeed, id)%uint64(len(s.jobEvents))]
	mu.Lock()
	return mu.Unlock
}

func (s *Store) publishJob(job *model.Job) {
	if s.queue != nil && job.Status == "queued" {
		ctx, cancel := context.WithTimeout(context.Background(), redisBudget)
		err := s.queue.Enqueue(ctx, queue.Ready{ID: job.ID, CreatedAt: job.CreatedAt})
		cancel()
		if err != nil {
			log.Printf("[worker] Redis 投递任务失败，稍后由数据库补投 job=%s: %v", job.ID, err)
		}
	}
	if s.notify != nil {
		s.ReadProgress(context.Background(), job)
		s.notify(job.OwnerID, job)
	}
}

// NotifyJob publishes a job state committed by billing admission.
func (s *Store) NotifyJob(id string) { s.notifyJob(id) }

// Recover 对应 store.mjs 的 recover()：启动时把 running 置 failed，
// 提示用户结果未知、防重复计费。
func (s *Store) Recover() {
	// 先收集受影响的 id：这批任务从 running 变 failed 也要走一次结算，
	// 否则重启前冻结的积分会一直挂着（holds 里永远显示「冻结中」）。
	var ids []string
	s.db.Model(&model.Job{}).Where("status = ? AND kind <> ?", "running", model.JobInlineCanvasText).Pluck("id", &ids)
	s.db.Model(&model.Job{}).
		Where("status = ? AND kind <> ?", "running", model.JobInlineCanvasText).
		Updates(map[string]any{
			"status": "failed", "progress": 0,
			"error": "服务重启导致任务中断；结果未知，请核对服务商调用记录。",
		})
	if s.settle != nil {
		for _, id := range ids {
			s.settle(id)
		}
	}
}

// NextJob takes a candidate from Redis and confirms the claim in MySQL.
// The conditional write rejects duplicate deliveries and tasks that were cancelled.
func (s *Store) NextJob() (*model.Job, error) {
	useRedis := s.queue != nil
	for i := 0; i < 50; i++ {
		var id string
		if useRedis {
			ctx, cancel := context.WithTimeout(context.Background(), redisBudget)
			var err error
			id, err = s.queue.Dequeue(ctx)
			cancel()
			useRedis = err == nil
		}
		if !useRedis {
			if err := s.db.Model(&model.Job{}).Where("status = ?", "queued").
				Order("created_at ASC, id ASC").Limit(1).Pluck("id", &id).Error; err != nil {
				return nil, err
			}
		}
		if id == "" {
			return nil, gorm.ErrRecordNotFound
		}
		var job model.Job
		err := s.db.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&model.Job{}).Where("id = ? AND status = ?", id, "queued").Updates(map[string]any{
				"status": "running", "updated_at": time.Now(), "run_id": provider.NewID(),
				"progress": gorm.Expr("CASE WHEN kind = ? THEN 0 ELSE progress END", "canvas-node"),
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return gorm.ErrRecordNotFound
			}
			return tx.Take(&job, "id = ?", id).Error
		})
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.notifyJob(job.ID)
		return &job, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// SetJob 对应 setJob(id, status, progress, error)。
func (s *Store) SetJob(id, status string, progress int, errMsg string) error {
	updates := map[string]any{"status": status, "progress": progress, "updated_at": time.Now()}
	if errMsg != "" {
		updates["error"] = errMsg
	} else if status == "queued" || status == "running" {
		updates["error"] = ""
	}
	err := s.db.Model(&model.Job{}).Where("id = ?", id).Updates(updates).Error
	if err == nil {
		s.notifyJob(id)
	}
	return err
}

// errJobInactive 表示任务已不在「排队/执行中」，在途的进度写入必须作废。
var errJobInactive = errors.New("job inactive")

// SetJobProgress persists the initial progress for a claimed job. An update
// must match the running state so a late heartbeat cannot revive the job.
func (s *Store) SetJobProgress(id string, progress int) error {
	return s.setJobProgress(id, "", progress)
}

func (s *Store) setJobProgress(id, runID string, progress int) error {
	query := s.db.Model(&model.Job{}).Where("id = ? AND status = ?", id, "running")
	if runID != "" {
		query = query.Where("run_id = ?", runID)
	}
	result := query.Updates(map[string]any{"progress": gorm.Expr("GREATEST(progress, ?)", progress), "updated_at": time.Now()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errJobInactive
	}
	s.notifyJob(id)
	return nil
}

// SetJobTerminal 写终态，同样只在任务还活着时生效。
// 与 SetJobProgress 的区别：允许写 completed/failed，但仍不允许覆盖 cancelled。
func (s *Store) SetJobTerminal(id, status string, progress int, errMsg string, input ...json.RawMessage) error {
	return s.setJobTerminal(id, status, progress, errMsg, "", input...)
}

func (s *Store) setJobTerminal(id, status string, progress int, errMsg, generationCode string, input ...json.RawMessage) error {
	updates := map[string]any{"status": status, "progress": progress, "updated_at": time.Now()}
	if errMsg != "" {
		updates["error"] = errMsg
	}
	if len(input) > 0 {
		updates["input"] = string(input[0])
	}
	if generationCode != "" {
		updates["generation_error_code"] = generationCode
	}
	result := s.db.Model(&model.Job{}).
		Where("id = ? AND status IN ?", id, []string{"queued", "running"}).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		s.notifyJob(id)
	}
	return nil
}

// RequeueBatch 把批次任务推回 queued，同样只在任务仍活跃时生效。
// 批次逐项推进若无视取消，会把已取消的任务重新排上队 —— 又是一次「取消了又出现」。
func (s *Store) RequeueBatch(id string, progress int) error {
	result := s.db.Model(&model.Job{}).
		Where("id = ? AND status IN ?", id, []string{"queued", "running"}).
		Updates(map[string]any{"status": "queued", "progress": progress, "error": "", "updated_at": time.Now()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errJobInactive
	}
	s.notifyJob(id)
	return nil
}

// SetJobInput 对应 setJobInput(id, input)。
func (s *Store) SetJobInput(id string, input json.RawMessage) error {
	return s.db.Model(&model.Job{}).Where("id = ?", id).
		Updates(map[string]any{
			"input":      gorm.Expr("CASE WHEN "+imageSubmittedSQL+" THEN JSON_SET(?, '$.imageSubmitted', JSON_EXTRACT('true', '$')) ELSE ? END", string(input), string(input)),
			"updated_at": time.Now(),
		}).Error
}

const imageSubmittedSQL = "IF(JSON_VALID(input), COALESCE(JSON_UNQUOTE(JSON_EXTRACT(input, '$.imageSubmitted')) = 'true', FALSE), FALSE)"

// BeginImageSubmission and Cancel compete on the same row. Local reference
// preparation can still be cancelled, but after this write only the job can finish.
func (s *Store) BeginImageSubmission(ctx context.Context, id, runID string) error {
	current := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ? AND status = ? AND run_id = ?", id, "running", runID)
	result := current.Session(&gorm.Session{}).Where("NOT (" + imageSubmittedSQL + ")").Updates(map[string]any{
		"input": gorm.Expr("JSON_SET(input, '$.imageSubmitted', JSON_EXTRACT('true', '$'))"), "updated_at": time.Now(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		s.notifyJob(id)
		return nil
	}
	// Another image in the same running batch may already have locked cancellation.
	var count int64
	if err := current.Where(imageSubmittedSQL).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return errJobInactive
	}
	return nil
}

// UpdateJobInput 串行化地读-改-写 job.input。
//
// 画布并发执行时，多个节点的服务商任务快照会经由 SetJobTargetRemote 写入；
// 如果主协程随后用整份旧 input 覆盖，会把仍在运行的节点的 remoteTask 抹掉，
// 失败重试时就会重新提交、二次扣费。这里统一在同一把锁下合并。
func (s *Store) UpdateJobInput(id string, fn func(input map[string]any)) error {
	jobInputMu.Lock()
	defer jobInputMu.Unlock()
	var job model.Job
	if err := s.db.Where("id = ?", id).First(&job).Error; err != nil {
		return err
	}
	input := map[string]any{}
	if strings.TrimSpace(job.Input) != "" {
		_ = json.Unmarshal([]byte(job.Input), &input)
	}
	fn(input)
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return s.SetJobInput(id, b)
}

// SetJobRemote 对应原版 store.mjs:313 setJobRemote(id, remoteTask)：
// 把服务商任务快照并进 job.input，让失败重试能接上同一条任务而不是重新提交。
//
// 必须读-改-写而不是整条覆盖：input 里还有 revision / segmentId / models 等，
// 覆盖掉会让重试的乐观锁基准失效。
func (s *Store) SetJobRemote(id string, remote map[string]any) error {
	jobInputMu.Lock()
	defer jobInputMu.Unlock()
	var job model.Job
	if err := s.db.Where("id = ?", id).First(&job).Error; err != nil {
		return err
	}
	input := map[string]any{}
	if strings.TrimSpace(job.Input) != "" {
		_ = json.Unmarshal([]byte(job.Input), &input)
	}
	input["remoteTask"] = remote
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return s.SetJobInput(id, b)
}

// jobInputMu 串行化 job.input 的「读-改-写」。
//
// 分段视频批次是并发跑多条的，几条同时完成回写 remoteTask 时，
// 不串行化会互相覆盖：丢一个服务商任务号，重试就会重新提交、二次扣费。
var jobInputMu sync.Mutex

// SetJobTargetRemote 把批次里第 index 项的服务商任务快照写进 targets[index].remoteTask。
//
// 快照必须按项存：批次是同一行 job 反复执行不同 target，
// 顶层只有一份 remoteTask，第二项继承到第一项的号，指纹校验必挂。
func (s *Store) SetJobTargetRemote(id string, index int, remote map[string]any) error {
	jobInputMu.Lock()
	defer jobInputMu.Unlock()
	var job model.Job
	if err := s.db.Where("id = ?", id).First(&job).Error; err != nil {
		return err
	}
	input := map[string]any{}
	if strings.TrimSpace(job.Input) != "" {
		_ = json.Unmarshal([]byte(job.Input), &input)
	}
	targets, _ := input["targets"].([]any)
	if index < 0 || index >= len(targets) {
		return nil
	}
	target, ok := targets[index].(map[string]any)
	if !ok {
		return nil
	}
	target["remoteTask"] = remote
	targets[index] = target
	input["targets"] = targets
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return s.SetJobInput(id, b)
}

// SetJobBatchDone 更新批次的「已完成项数」（input.index）。
//
// 并发批次没有逐项 requeue，index 不会自己往前走；不写它的话前端横幅
// 整场都停在「已完成 0/N 项」，看起来像一点没动。
func (s *Store) SetJobBatchDone(id string, done int) error {
	jobInputMu.Lock()
	defer jobInputMu.Unlock()
	var job model.Job
	if err := s.db.Where("id = ?", id).First(&job).Error; err != nil {
		return err
	}
	input := map[string]any{}
	if strings.TrimSpace(job.Input) != "" {
		_ = json.Unmarshal([]byte(job.Input), &input)
	}
	input["index"] = float64(done)
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return s.SetJobInput(id, b)
}

// GetJob 读单条。
func (s *Store) GetJob(id string) (*model.Job, error) {
	var job model.Job
	if err := s.db.Where("id = ?", id).First(&job).Error; err != nil {
		return nil, err
	}
	return &job, nil
}

// Get / GetOwned / List / CountActive / Create 供 handler 层使用。
func (s *Store) Get(id string) (*model.Job, error) { return s.GetJob(id) }

func (s *Store) GetOwned(id, ownerID string) (*model.Job, error) {
	var job model.Job
	q := s.db.Where("id = ?", id)
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	if err := q.First(&job).Error; err != nil {
		return nil, err
	}
	return &job, nil
}

// ListPage 分页查询**已结束**的任务，同时返回总数。
//
// 为什么不把进行中任务混进分页：任务多了以后，正在跑的任务可能被挤出第一页，
// 用户进来只看到一堆历史记录、找不到自己在等的那一个。所以这里只翻历史，
// 进行中的任务统一走 ActiveJobs 全量返回（数量天然有限）。
func (s *Store) ListPage(ownerID, projectID string, limit, offset int) ([]model.Job, int64, error) {
	base := s.db.Model(&model.Job{}).Where("status NOT IN ?", []string{"queued", "running"})
	if ownerID != "" {
		base = base.Where("owner_id = ?", ownerID)
	}
	if projectID != "" {
		base = base.Where("project_id = ?", projectID)
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	q := base.Order("created_at DESC").Order("id DESC")
	if limit > 0 {
		q = q.Limit(limit).Offset(offset)
	}
	var jobs []model.Job
	if err := q.Find(&jobs).Error; err != nil {
		return nil, 0, err
	}
	return jobs, total, nil
}

// ActiveJobs 返回全部排队/执行中的任务（不分页）。
// 数量上界由并发限制和用户行为决定，通常个位数，全量返回不会影响性能。
func (s *Store) ActiveJobs(ownerID, projectID string) ([]model.Job, error) {
	q := s.db.Where("status IN ?", []string{"queued", "running"})
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	if projectID != "" {
		q = q.Where("project_id = ?", projectID)
	}
	var jobs []model.Job
	err := q.Order("created_at DESC").Order("id DESC").Find(&jobs).Error
	return jobs, err
}

// CountByStatus 按状态统计任务数。
// 任务中心顶部三张统计卡需要「全量口径」，而列表已经分页，
// 不能再用已加载的那一页去数，否则翻页前后数字会变。
func (s *Store) CountByStatus(ownerID, projectID string) (map[string]int64, error) {
	q := s.db.Model(&model.Job{})
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	if projectID != "" {
		q = q.Where("project_id = ?", projectID)
	}
	type row struct {
		Status string
		N      int64
	}
	var rows []row
	if err := q.Select("status, COUNT(*) AS n").Group("status").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Status] = r.N
	}
	return out, nil
}

// List 最近 N 条任务。
func (s *Store) List(ownerID, projectID string, limit int) ([]model.Job, error) {
	q := s.db.Order("created_at DESC").Limit(limit)
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	if projectID != "" {
		q = q.Where("project_id = ?", projectID)
	}
	var jobs []model.Job
	err := q.Find(&jobs).Error
	return jobs, err
}

// CountActive 统计项目活跃任务数。
func (s *Store) CountActive(projectID string, out *int64) error {
	return s.db.Model(&model.Job{}).
		Where("project_id = ? AND status IN ?", projectID, []string{"queued", "running", model.JobAwaitingBonnie}).
		Count(out).Error
}

// GetByKey 幂等键查重（对齐原 findJobByKey）。找不到返回 (nil, nil)。
func (s *Store) GetByKey(key string) (*model.Job, error) {
	if key == "" {
		return nil, nil
	}
	var job model.Job
	err := s.db.Where("idempotency_key = ?", key).First(&job).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &job, nil
}

// Create 写入新任务。
func (s *Store) Create(job *model.Job) error {
	if err := s.db.Create(job).Error; err != nil {
		return err
	}
	unlock := s.lockJobEvent(job.ID)
	s.publishJob(job)
	unlock()
	return nil
}

// CreateWithCharge locks and validates the target before inserting the job.
// The job and any billing record are committed before notifying subscribers.
func (s *Store) CreateWithCharge(job *model.Job, charge func(*sql.Tx) error) error {
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
		if !ok {
			return errors.New("无法使用同一事务创建任务并扣除积分")
		}
		if err := charge(sqlTx); err != nil {
			return err
		}
		return tx.Create(job).Error
	}); err != nil {
		return err
	}
	unlock := s.lockJobEvent(job.ID)
	s.publishJob(job)
	unlock()
	return nil
}

// Cancel 取消待确认积分、排队或运行中的任务。
// 条件更新防止与 worker 完成写回竞态（completed/failed 不允许被改写为 cancelled）。
func (s *Store) Cancel(id string) error {
	result := s.db.Model(&model.Job{}).
		Where("id = ? AND status IN ?", id, []string{"queued", "running", model.JobAwaitingBonnie}).
		Where("NOT (" + imageSubmittedSQL + ")").
		Updates(map[string]any{
			"status": "cancelled", "progress": 0,
			"error": "用户取消", "updated_at": time.Now(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// 没有活跃任务被取消：要么不存在，要么已结束。
		job, err := s.Get(id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperr.NotFound("任务不存在")
		}
		if err != nil {
			return err
		}
		if (job.Status == "running" || job.Status == "queued") && RemoteSubmitted(job.Input) {
			return apperr.Conflict("任务已提交到上游服务商，无法取消；请等待它完成")
		}
		return apperr.WithStatus(409, "任务已结束")
	}
	s.notifyJob(id)
	return nil
}

// Worker 任务执行器。
//
// 最初照抄原项目：靠一个 busy 标志保证「全站同一时刻只跑一个任务」。
// 后来改成固定 N 个槽位（WORKER_CONCURRENCY，默认 2）——但这仍然是个人为上限：
// 第 3 个用户开始生成时，还是得等前面的人跑完。
//
// 现在默认**不设上限**：有多少排队任务就起多少个执行 goroutine，并发量由
// 「实际有多少用户在用」决定，而不是由一个拍脑袋的数字决定。想限流仍可显式配：
// WORKER_CONCURRENCY=1 回到全局串行，=N 则是硬上限 N。
//
// Project and node conflicts are checked at admission. Independent canvas
// nodes merge results under the project row lock.
type Worker struct {
	store     *Store
	projects  ProjectStore
	rt        *provider.Runtime
	mediaDir  string
	ffmpeg    string
	ffprobe   string
	client    *http.Client
	slots     chan struct{} // 并发槽位令牌池；nil = 不设上限
	mu        sync.Mutex
	cancelled map[string]bool // jobID → 已请求取消
	// cancels 保存运行中任务的 context 取消函数。
	// 只有置起 cancelled 标记是不够的：provider 的长请求（视频轮询/大模型）
	// 会继续跑几分钟，期间白烧额度；取消要能真正掐断这一次 HTTP 调用。
	cancels map[string]context.CancelFunc
	exec    JobExecutor
}

// ProjectStore 由 repo 层注入的项目读写接口（避免循环依赖）。
type ProjectStore interface {
	GetForWorker(id string) (json.RawMessage, int64, error)
	UpdateForWorker(id string, expectRevision int64, fn func(project map[string]any) error) error
	UpdateCanvasJob(job *model.Job, fn func(project, input map[string]any) error) error
	// UpdateForWorkerProgress 分镜分批的中间落库：只更新数据与版本号，
	// 不写 revision 历史（十几批半成品快照会把「项目修订」刷满）。
	// 返回新的版本号，供 finish 的乐观锁基准使用。
	UpdateForWorkerProgress(id string, fn func(project map[string]any) error) (int64, error)
}

// JobExecutor 由 provider 层注入：执行单个任务并返回结果 map。
// input 由 runJob 展开（batch 子任务字段已合并），Execute 不再重复解析
// job.Input——否则 batch 的 kind/shotId/assetId 永远到不了 dispatch。
type JobExecutor interface {
	Execute(ctx context.Context, job *model.Job, project map[string]any, input map[string]any) (map[string]any, error)
}

// cfg 取当前配置快照：后台换了模型/密钥，下一个任务就用新配置，不用重启。
func (w *Worker) cfg() *provider.Config { return w.rt.Get() }

// New 构造 worker。tickInterval 固定 300ms，对齐原版。
//
// concurrency 语义（WORKER_CONCURRENCY）：
//   - 0 或负数（默认）：**不设上限**，有多少排队任务就并行多少；
//   - 1：回到原版的全局串行（线上出异常时的回退开关）；
//   - N>1：硬上限 N。
func New(store *Store, projects ProjectStore, rt *provider.Runtime, exec JobExecutor, mediaDir, ffmpeg, ffprobe string, concurrency ...int) *Worker {
	n := 0
	if len(concurrency) > 0 {
		n = concurrency[0]
	}
	w := &Worker{
		store: store, projects: projects, rt: rt, exec: exec,
		mediaDir: mediaDir, ffmpeg: ffmpeg, ffprobe: ffprobe,
		client:    provider.HTTPClient,
		cancelled: map[string]bool{},
		cancels:   map[string]context.CancelFunc{},
	}
	if n > 0 {
		w.slots = make(chan struct{}, n)
	}
	return w
}

// Concurrency 当前并发上限（日志/健康检查用）。0 表示不设上限。
func (w *Worker) Concurrency() int {
	if w.slots == nil {
		return 0
	}
	return cap(w.slots)
}

// Run 启动 worker 循环，ctx 取消时退出。
func (w *Worker) Run(ctx context.Context) {
	w.store.Recover()
	w.store.reconcileQueue(ctx)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	repair := time.NewTicker(5 * time.Second)
	defer repair.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-repair.C:
			w.store.reconcileQueue(ctx)
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

// IsCancelled worker 内部取消查询（handler 层取消任务时写入）。
func (w *Worker) IsCancelled(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cancelled[id]
}

// RequestCancel 供 handler 调用：标记取消并让运行中的任务尽快中断。
func (w *Worker) RequestCancel(id string) {
	w.mu.Lock()
	w.cancelled[id] = true
	cancel := w.cancels[id]
	w.mu.Unlock()
	// 掐断这一次 provider 调用：不取消 context 的话请求会一直跑到自然结束，
	// 期间额度照烧、进度心跳照跳（旧实现的「取消无效」就出在这里）。
	if cancel != nil {
		cancel()
	}
}

// Cancel 实现 handler 需要的取消语义（状态改写 + 中断通知）。
func (w *Worker) Cancel(id string) error {
	if err := w.store.Cancel(id); err != nil {
		return err
	}
	w.RequestCancel(id)
	return nil
}

// maxSpawnPerTick 不限并发时，单轮 tick 最多领多少个任务。
// 只是防止一次 tick 在 NextJob 上转太久（比如队列里堆了几千条）；
// 没领完的下一轮（300ms 后）接着领，用户感知不到。
const maxSpawnPerTick = 64

func (w *Worker) tick(ctx context.Context) {
	// 不限并发：把这一轮能领的任务全部领出来，各自起 goroutine。
	if w.slots == nil {
		for i := 0; i < maxSpawnPerTick; i++ {
			job, err := w.store.NextJob()
			if err != nil {
				return // 队列空了（或数据库报错），下一轮再看
			}
			w.launch(ctx, job, nil)
		}
		return
	}

	// 限流模式（WORKER_CONCURRENCY>0）：有空闲槽位才去队列取任务；
	// 取不到令牌就直接返回，下一轮 300ms 再看。
	// 这样空闲时不会白跑 SQL，满载时也不会反复抢锁。
	select {
	case w.slots <- struct{}{}:
	default:
		return
	}

	job, err := w.store.NextJob()
	if err != nil {
		<-w.slots // 没任务，把令牌还回去
		return
	}
	w.launch(ctx, job, func() { <-w.slots })
}

// launch 起一个 goroutine 执行 job；release 非 nil 时在任务结束后归还并发槽位。
func (w *Worker) launch(ctx context.Context, job *model.Job, release func()) {
	go func() {
		if release != nil {
			defer release()
		}
		// 兜底：单个任务里的任何 panic 都不能把整个后端进程带走。
		// provider 里有用 panic 携带 400 校验结果的写法（panicStatus），
		// 一旦上层漏了 recover，进程会直接退出、所有在跑的任务全部丢失。
		defer func() {
			if r := recover(); r != nil {
				buf := make([]byte, 8<<10)
				buf = buf[:runtime.Stack(buf, false)]
				log.Printf("worker: job %s (%s) panic: %v\n%s", job.ID, job.Kind, r, buf)
				_ = w.store.SetJobTerminal(job.ID, "failed", 0, "任务执行异常，已停止本次生成。请核查任务记录。")
			}
		}()
		w.runJob(ctx, job)
	}()
}

func (w *Worker) runJob(ctx context.Context, job *model.Job) {
	// batch 展开对应原版：kind=batch 时以 input.targets[index] 为当前子任务。
	kind := job.Kind
	input := map[string]any{}
	if err := json.Unmarshal([]byte(job.Input), &input); err != nil {
		_ = w.store.SetJobTerminal(job.ID, "failed", 0, "任务参数无效")
		return
	}
	if kind == "batch" {
		// 并发批次（分段视频）不在这里展开：每项在各自的 goroutine 里展开，
		// 顶层一旦展开就会被第 0 项的 shotId/segmentId/remoteTask 污染。
		if libraryInput(input) || !batchParallel(input) {
			targets, _ := input["targets"].([]any)
			index := 0
			if v, ok := input["index"].(float64); ok {
				index = int(v)
			}
			if index >= len(targets) {
				_ = w.store.SetJobTerminal(job.ID, "failed", 0, "批次进度越界")
				return
			}
			if target, ok := targets[index].(map[string]any); ok {
				if k, ok := target["kind"].(string); ok {
					kind = k
				}
				// 覆盖语义（对齐原版 Object.assign(input, target)）：
				// 否则 input 顶层的 kind:"batch" 会挡住 target 的 kind:"image"，
				// Execute 里永远拿到 batch → "批次任务展开失败"。
				for key, val := range target {
					input[key] = val
				}
				input["kind"] = kind
				// remoteTask 必须按项隔离：上一项完成后服务商快照会被写回顶层，
				// 若这一项直接继承，指纹（按本项请求体算）和服务商记录对不上，
				// GenerationCheckpoint 就会报「镜头或生成配置已发生变化」。
				if rt, ok := target["remoteTask"]; ok && rt != nil {
					input["remoteTask"] = rt
				} else {
					delete(input, "remoteTask")
				}
			}
		}
	}

	// 取消检查
	if w.IsCancelled(job.ID) {
		w.mu.Lock()
		delete(w.cancelled, job.ID)
		w.mu.Unlock()
		return // 状态已由 Cancel 改写
	}
	// 再以库里的状态兜一次：cancelled 标记只活在内存，进程重启后丢失
	// （队列里残留的已取消任务会被重新捡起来，表现为「取消了又自己跑起来」）。
	if cur, err := w.store.GetJob(job.ID); err == nil && cur.Status == "cancelled" {
		return
	}

	// 本次执行的 context：取消时由 RequestCancel 直接取消，
	// 让在途的 provider 请求立刻中断，而不是等它自己跑完。
	var jobCtx context.Context
	var cancelJob context.CancelFunc
	if job.BillingDeadline > 0 {
		deadline := time.UnixMilli(job.BillingDeadline)
		if !time.Now().Before(deadline) {
			_ = w.store.SetJobTerminal(job.ID, "failed", 0, "Bonnie 积分冻结等待超时，请重新提交")
			return
		}
		jobCtx, cancelJob = context.WithDeadline(ctx, deadline)
	} else {
		jobCtx, cancelJob = context.WithCancel(ctx)
	}
	w.mu.Lock()
	w.cancels[job.ID] = cancelJob
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.cancels, job.ID)
		w.mu.Unlock()
		cancelJob()
	}()

	// 起始进度写入 MySQL，后续心跳走 Redis。
	if err := w.store.SetJobProgress(job.ID, 10); err != nil {
		return
	}
	// 进度心跳：单个大模型请求/视频轮询期间 provider 不会再回调，进度条会钉在
	// 10% 几十秒到几分钟，用户判断成卡死。心跳按耗时把进度缓慢推到 88%，
	// provider 真实回调优先（取 max），finish 前必须先停掉。
	hb := newHeartbeat(w.store, job, kind)
	hb.start(jobCtx)
	defer hb.stop()
	// done 统一收尾：先停心跳再写最终状态，避免心跳的 running 覆盖 completed。
	// 用 SetJobTerminal：用户已经取消的任务不允许被写成 failed/completed。
	done := func(status string, progress int, msg string) {
		hb.stop()
		_ = w.store.SetJobTerminal(job.ID, status, progress, msg)
	}
	// 项目快照。
	//
	// library 类任务（全局资产库里的图片/配音）没有项目：project_id 存的是资产 id。
	// 这类任务必须走合成快照，否则 GetForWorker 一定失败、任务永远报「项目不存在」，
	// 素材库里点「生成 / 重绘」就永远起不来（finish 侧早已支持 finishLibrary）。
	var project map[string]any
	if job.Kind == model.JobBonnieAudio {
		project = map[string]any{}
	} else if libraryInput(input) {
		synthetic, err := w.libraryProject(job.OwnerID, input)
		if err != nil {
			done("failed", 0, err.Error())
			return
		}
		project = synthetic
		// 素材库没有乐观锁，写回时不做 revision 校验。
		input["revision"] = float64(0)
	} else {
		rawProject, revision, err := w.projects.GetForWorker(job.ProjectID)
		if err != nil {
			done("failed", 0, "项目不存在或已删除")
			return
		}
		project = map[string]any{}
		if err := json.Unmarshal(rawProject, &project); err != nil {
			done("failed", 0, "项目数据损坏")
			return
		}
		if archived, _ := project["archived"].(bool); archived {
			done("failed", 0, "项目已归档")
			return
		}
		if inputRevision, ok := input["revision"].(float64); ok && int64(inputRevision) != revision && kind != "canvas-node" && kind != domain.EpisodeMergeJob {
			done("failed", 0, "排队期间项目已修改，请核对后重试。")
			return
		}
		// 把「执行开始时」读到的最新 revision 回填进 input：finish 写回时用这个值
		// 做乐观锁基准，而不是入队时可能已陈旧的 input.revision。否则任务执行前
		// 校验通过、但入队→执行之间项目又被碰过（revision 前进）时，写回会被误判为
		// 「项目已更新」而丢弃结果——症状就是「任务显示 completed/failed，内容却写不进去」。
		input["revision"] = revision
	}

	// canvasStep：画布批量执行前校验快照并应用连线参考（对应 canvas-run.mjs）。
	if err := w.canvasStep(project, input); err != nil {
		done("failed", 0, err.Error())
		return
	}

	// 画布节点：按依赖关系并发执行。
	//
	// 同一波次里互不依赖的图片/视频/文本节点同时开跑；某个节点先完成就立刻
	// 写回，并解锁它的下游。这里不再走「一个 target 一次 requeue」的串行路径。
	if job.Kind == "canvas-node" {
		w.runCanvasParallel(jobCtx, job, input, project, hb)
		return
	}

	// 分段视频批次：并发跑，不再一项一项排队。
	// 上面的 project 快照只用于读镜头/分段；每项在协程里各拿一份拷贝。
	if job.Kind == "batch" && !libraryInput(input) && batchParallel(input) {
		w.runParallelBatch(jobCtx, job, input, project, hb)
		return
	}

	// 进度回调：服务商的里程碑经 SSE 推送，与心跳共享进度缓存。
	progressCtx := provider.WithProgress(jobCtx, func(percent int) {
		if w.IsCancelled(job.ID) {
			return
		}
		hb.observe(percent)
		_ = w.store.setLiveProgress(jobCtx, job, percent)
	})

	// 分批阶段上报：百分比之外再给出「第几批 / 哪一步」。
	// 一大模型调用动辄几十秒到几分钟，光有 87% 这个数字，用户没法判断是卡死还是正常。
	execStart := time.Now()
	execPhase, execIndex, execPhaseAt := "", -1, execStart
	progressCtx = provider.WithStage(progressCtx, func(s provider.Stage) {
		if w.IsCancelled(job.ID) {
			return
		}
		if s.Total <= 0 || s.Index < 0 || s.Index >= s.Total {
			return
		}
		// 换了批次或换了阶段：本批计时重新起算（重试也重新算，用户看到的是「这一轮已经等多久」）。
		if s.Phase != execPhase || s.Index != execIndex {
			execPhase, execIndex, execPhaseAt = s.Phase, s.Index, time.Now()
		}
		_ = w.store.SetJobExecution(job.ID, map[string]any{
			"kind":           kind,
			"phase":          s.Phase,
			"targetIndex":    s.Index,
			"targetTotal":    s.Total,
			"startedAt":      execStart.Format(time.RFC3339),
			"phaseStartedAt": execPhaseAt.Format(time.RFC3339),
		})
	})

	// 分镜分批的中间落库：每完成一批就把「当前累计镜头」写进项目。
	// 默认关闭（原子入库：全部批次成功才写回，中途失败不残留半成品）。
	// 需要「边生成边看到分镜逐条出现」时，在 .env 设 STORYBOARD_STREAM_PERSIST=true。
	if (kind == "shots" || kind == "shot-layout") && input["segmentShotIds"] == nil && !libraryInput(input) && w.cfg().StoryboardStreamPersist {
		if epID := str(input["episodeId"]); epID != "" {
			progressCtx = provider.WithBatchPersist(progressCtx, func(done, total int, shots []map[string]any, videoSegments, shotTiming any) {
				if w.IsCancelled(job.ID) {
					return
				}
				arr := make([]any, 0, len(shots))
				for _, s := range shots {
					arr = append(arr, s)
				}
				rev, err := w.projects.UpdateForWorkerProgress(job.ProjectID, func(proj map[string]any) error {
					ep := workerFindEpisode(proj, epID)
					if ep == nil {
						return nil
					}
					preserveSegmentVideos(ep, arr)
					ep["shots"] = arr
					if videoSegments != nil {
						ep["videoSegments"] = videoSegments
					}
					return nil
				})
				if err != nil {
					// 中间态写不进去不该拖垮整单生成：继续跑，最后 finish 还会整体写一次。
					log.Printf("worker: job %s 第 %d/%d 批中间落库失败（继续生成）: %v", job.ID, done, total, err)
					return
				}
				// finish 用 input.revision 做乐观锁基准，中间落库推进了版本号，
				// 这里必须同步推进，否则最后整体写回会被判成「项目已更新」而丢弃。
				input["revision"] = float64(rev)
			})
		}
	}

	result, execErr := w.executeWithTrace(progressCtx, job, project, input, toInt(input["index"]))
	if job.BillingDeadline > 0 && errors.Is(jobCtx.Err(), context.DeadlineExceeded) {
		done("failed", 0, "生成超过共享积分冻结窗口，本次任务已停止")
		return
	}
	if execErr != nil {
		if w.IsCancelled(job.ID) {
			w.mu.Lock()
			delete(w.cancelled, job.ID)
			w.mu.Unlock()
			return
		}
		msg := "任务执行失败，请检查服务配置后重试。"
		var ae *apperr.AppError
		if asAppErr(execErr, &ae) {
			msg = ae.Message
		}
		// 画布节点：单个节点失败不终止整单。
		//
		// 画布是多分支的，一个节点挂了另外 7 个的产出已经真实写回画布；
		// 整单标 failed 会让前端把已生成的内容一起当失败处理。
		// 这里只把这一项标 failed 并推进到下一项，最后由 finishCanvasSummary
		// 汇总成「已完成 7/9，2 个失败」。
		if job.Kind == "canvas-node" {
			hb.stop()
			msg = canvasNodeKindError(str(input[canvas.TargetNodeKind]), execErr).Error()
			_ = w.markCanvasNodeError(job, input, msg)
			if err := w.failCanvasTarget(job, input, msg); err != nil {
				log.Printf("worker: job %s 画布节点失败后推进失败: %v", job.ID, err)
			}
			log.Printf("worker: job %s 画布节点 %s 失败: %v", job.ID, str(input[canvas.TargetNodeID]), execErr)
			return
		}
		hb.stop()
		_ = w.store.setJobTerminal(job.ID, "failed", 0, msg, provider.GenerationFailureCode(execErr))
		log.Printf("worker: job %s (%s) 失败: %v", job.ID, kind, execErr)
		return
	}
	if jobCtx.Err() != nil {
		return
	}
	if w.IsCancelled(job.ID) {
		w.mu.Lock()
		delete(w.cancelled, job.ID)
		w.mu.Unlock()
		return
	}

	// finish：把结果写回项目并推进任务状态。
	// 先停心跳：finish 会写 completed/100 或（批次）queued，不能被心跳的 running 覆盖。
	hb.stop()
	if err := w.finish(job, kind, input, result); err != nil {
		msg := "任务执行失败，请检查服务配置后重试。"
		var ae *apperr.AppError
		if asAppErr(err, &ae) {
			msg = ae.Message
		}
		// 同样走 SetJobTerminal：写回失败的瞬间用户可能刚点取消，
		// 无条件的 SetJob 会把 cancelled 改写成 failed，任务中心里「已取消」又变回「失败」。
		_ = w.store.SetJobTerminal(job.ID, "failed", 0, msg)
		log.Printf("worker: job %s 写回失败: %v", job.ID, err)
	}
}

// libraryInput 判断是否为全局资产库任务（原版 input.library）。
func libraryInput(input map[string]any) bool {
	v, ok := input["library"].(bool)
	return ok && v
}

// libraryProject 为 library 类任务合成「只有一个资产」的项目快照。
//
// 对齐原项目 server/store.mjs 的 imageWorkspace(store, id, true)：
//
//	{id, revision, title, style: asset.imageStyle || '2D简笔画', ratio: '1:1',
//	 assets: [asset], episodes: []}
//
// 执行器（executeImage → provider.AssetPrompt）只从 project 里取 style / ratio / assets，
// 所以这张快照足以让素材库资产走完整条生图链路；写回由 finishLibrary 负责。
func (w *Worker) libraryProject(ownerID string, input map[string]any) (map[string]any, error) {
	id := str(input["libraryId"])
	if id == "" {
		id = str(input["assetId"])
	}
	if id == "" {
		return nil, apperr.New("素材库条目不存在")
	}
	var row model.Library
	if err := w.store.db.Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return nil, apperr.NotFound("素材库条目不存在")
	}
	asset := map[string]any{}
	if err := json.Unmarshal([]byte(row.Data), &asset); err != nil {
		return nil, apperr.New("素材库数据损坏")
	}
	if archived, _ := asset["archived"].(bool); archived {
		return nil, apperr.WithStatus(409, "资产已归档，请先恢复")
	}
	style, _ := asset["imageStyle"].(string)
	if style == "" {
		style = "2D 简笔画"
	}
	title, _ := asset["name"].(string)
	return map[string]any{
		"id": row.ID, "revision": float64(0), "title": title,
		"style": style, "ratio": "1:1",
		"assets": []any{asset}, "episodes": []any{},
	}, nil
}

// 必须用 errors.As 而不是裸类型断言：provider 里很多错误会被 fmt.Errorf("%w") 包一层，
// 裸断言认不出就会统一退化成「任务执行失败，请检查服务配置后重试。」，把真实原因吞掉。
func asAppErr(err error, target **apperr.AppError) bool {
	return errors.As(err, target)
}

// canvasStep 对应 canvas-run.mjs 的 canvasStep：
// 快照一致才执行，随后把连线参考写进镜头（批次内的每一步都要过这一关）。
func (w *Worker) canvasStep(project map[string]any, input map[string]any) error {
	if _, ok := input["canvasRun"]; !ok {
		return nil
	}
	canvasRun, _ := input["canvasRun"].(map[string]any)
	rawProject, _ := json.Marshal(project)
	var dp domain.Project
	if err := json.Unmarshal(rawProject, &dp); err != nil {
		return apperr.New("项目数据损坏")
	}
	curRaw, _ := json.Marshal(dp.Canvas)
	curNorm, err := canvas.Normalize(curRaw, &dp, false)
	if err != nil {
		return err
	}
	snapRaw, _ := json.Marshal(canvasRun["snapshot"])
	var snapNorm domain.Canvas
	_ = json.Unmarshal(snapRaw, &snapNorm)
	a, _ := json.Marshal(curNorm)
	b, _ := json.Marshal(snapNorm)
	if string(a) != string(b) {
		return apperr.WithStatus(409, "画布已变化，请重新规划执行")
	}
	if err := canvas.ApplyReferences(&dp, input); err != nil {
		return err
	}
	out, _ := json.Marshal(dp)
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	for k, v := range m {
		project[k] = v
	}
	return nil
}
