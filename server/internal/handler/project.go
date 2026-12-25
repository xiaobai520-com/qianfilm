package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

type ProjectHandler struct {
	repo *repo.ProjectRepo
	// billing validates model choices; the shared repository enforces creation limits.
	billing *BillingHandler
}

func NewProjectHandler(r *repo.ProjectRepo) *ProjectHandler {
	return &ProjectHandler{repo: r}
}

func (h *ProjectHandler) SetBilling(b *BillingHandler) { h.billing = b }

var (
	ratios        = []string{"16:9", "9:16", "1:1"}
	inputModes    = []string{"idea", "novel", "adapt", "script"}
	creationModes = []string{"whole", "episodic", "canvas"}
	languages     = []string{"自动", "中文", "英语", "日语", "韩语", "西班牙语"}
)

type createProjectReq struct {
	Title        string `json:"title"`
	Prompt       string `json:"prompt"`
	InputMode    string `json:"inputMode"`
	Style        string `json:"style"`
	CreationMode string `json:"creationMode"`
	TextModel    string `json:"textModel"`
	ImageModel   string `json:"imageModel"`
	VideoModel   string `json:"videoModel"`
	Language     string `json:"language"`
	Ratio        string `json:"ratio"`
	Duration     int    `json:"duration"`
	EpisodeCount int    `json:"episodeCount"`
}

// List GET /projects
//
// 分页参数：limit（默认 24，上限 120）、offset、archived=true|false、sort。
// 响应固定为 { projects, total, hasMore }——前端据此决定是否显示「加载更多」。
func (h *ProjectHandler) List(c *gin.Context) {
	userID := middleware.UserID(c)
	view := c.Query("view")
	q := c.Query("q")

	if view == "summary" {
		limit := clampQueryInt(c.Query("limit"), 24, 1, 120)
		offset := clampQueryInt(c.Query("offset"), 0, 0, 1<<20)
		query := repo.SummaryQuery{
			OwnerID: userID,
			Search:  q,
			Sort:    c.Query("sort"),
			Limit:   limit,
			Offset:  offset,
		}
		if v, ok := c.GetQuery("archived"); ok && v != "" {
			archived := v == "true" || v == "1"
			query.Archived = &archived
		}
		if v := c.Query("published"); v == "true" || v == "false" {
			published := v == "true"
			query.Published = &published
		}
		key := fmt.Sprintf("projects:%s:summary:%s:%s:%s:%s:%d:%d", userID, q, c.DefaultQuery("archived", "all"), c.Query("published"), query.Sort, limit, offset)
		cachedJSON(c, key, cache.Short(), func() (any, error) {
			list, total, err := h.repo.Summaries(query)
			if err != nil {
				return nil, err
			}
			return gin.H{
				"projects": list,
				"total":    total,
				"hasMore":  int64(offset+len(list)) < total,
			}, nil
		})
		return
	}

	list, err := h.repo.List(userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"projects": list})
}

// clampQueryInt 解析查询串里的整数并夹到区间内：
// 外部传 limit=100000 时不能让数据库跟着跑。
func clampQueryInt(raw string, def, min, max int) int {
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

// Get GET /projects/:id
func (h *ProjectHandler) Get(c *gin.Context) {
	id := c.Param("id")
	owner := middleware.UserID(c)
	p, err := h.repo.GetOwned(id, owner)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	// 历史数据修复（一次性、幂等）：早期版本写分镜时漏了 id，导致
	// videoSegments 落成 [["",""],…]，前端拿不到可用的分镜 id，
	// 视频任务只会回「分镜不存在」。这里补 id 后立刻持久化，
	// 失败（并发冲突等）就只返回修复后的内存副本，不影响本次读取。
	if repairShotIDs(p) {
		if saved, err := h.repo.UpdateOwned(id, owner, p.Revision, func(np *domain.Project) error {
			repairShotIDs(np)
			return nil
		}); err == nil && saved != nil {
			p = saved
		}
	}
	if p.Canvas != nil {
		for _, node := range p.Canvas.Nodes {
			if message, ok := node.Data["error"].(string); ok {
				node.Data["error"] = provider.GenerationErrorMessage(message)
			}
		}
	}
	c.JSON(http.StatusOK, p)
}

// repairShotIDs 给缺 id / 重复 id 的分镜补 id，并按原分组长度回填 videoSegments。
// 分组本身是有序且连续的（storyboard 分段即按顺序切），因此按长度顺序回填是无损还原；
// 长度对不上时宁可清空 videoSegments（前端会回落成「一镜一段」），也不乱猜。
//
// 【重复 id 也要修】早期 provider.timedDialogueShots 把「一镜多人说话」拆成多个子镜头时
// 漏了给子镜头换 id，拆出来的 N 个镜头共用同一个 id，videoSegments 也跟着落成
// [a,a,a,a]。后果是前端 segmentGroups 用 find(id) 解析，N 次都命中第 1 镜，
// 算出 N 倍的假时长（3s×4=12s）；后端 workerSegmentGroup 按 id 去重后连续性校验
// 必然失败，该段作废、回落「一镜一段」，只把第 1 镜提交给服务商（3 秒），
// 被「AI 视频时长须为 4–15 秒」打回。这里按「第 1 次出现的保留原 id、其余换新 id」
// 就地修复，存量项目只要被读一次就自愈。
func repairShotIDs(p *domain.Project) bool {
	if p == nil {
		return false
	}
	changed := false
	for i := range p.Episodes {
		e := &p.Episodes[i]
		if len(e.Shots) == 0 {
			continue
		}
		dirty := false
		seen := make(map[string]bool, len(e.Shots))
		for _, s := range e.Shots {
			if s.ID == "" {
				dirty = true
				continue
			}
			if seen[s.ID] {
				dirty = true
				continue
			}
			seen[s.ID] = true
		}
		if !dirty {
			continue
		}
		ids := make([]string, len(e.Shots))
		taken := make(map[string]bool, len(e.Shots))
		for j := range e.Shots {
			id := e.Shots[j].ID
			if id == "" || taken[id] {
				// 空 id 和重复 id 都换新号；碰撞概率极低，仍兜一层。
				id = newID()
				for taken[id] {
					id = newID()
				}
				e.Shots[j].ID = id
			}
			taken[id] = true
			ids[j] = id
		}
		// videoSegments 里存的是旧 id（空串 / 重复号），按分组长度顺序重新映射。
		pos := 0
		ok := len(e.VideoSegments) > 0
		if ok {
			for _, g := range e.VideoSegments {
				if len(g) == 0 || pos+len(g) > len(ids) {
					ok = false
					break
				}
				for k := range g {
					g[k] = ids[pos]
					pos++
				}
			}
			if pos != len(ids) {
				ok = false
			}
		}
		if !ok {
			e.VideoSegments = nil
		}
		changed = true
	}
	return changed
}

// Create POST /projects
func (h *ProjectHandler) Create(c *gin.Context) {
	var body createProjectReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}

	title, err := apperr.Text(body.Title, "项目名称", 80, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	inputMode, err := apperr.Choice(orDefault(body.InputMode, "idea"), inputModes, "创作类型")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	creationMode, err := apperr.Choice(orDefault(body.CreationMode, "whole"), creationModes, "创作模式")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	language, err := apperr.Choice(orDefault(body.Language, "自动"), languages, "对白语言")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	ratio, err := apperr.Choice(orDefault(body.Ratio, "16:9"), ratios, "画面比例")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	duration := body.Duration
	if duration == 0 {
		duration = 30
	}
	if _, err := apperr.Integer(duration, "单集时长", 5, 600); err != nil {
		apperr.Fail(c, err)
		return
	}
	count := body.EpisodeCount
	if count == 0 {
		count = 1
	}
	if _, err := apperr.Integer(count, "集数", 1, 120); err != nil {
		apperr.Fail(c, err)
		return
	}
	// 逐集模式以前被钉死在 1 集（「从第 1 集开始，后续逐集追加」），结果是：
	// 用户在首页选了「1-2 分钟 + 10 集」，创建出来的项目只有 1 集，生成大纲时
	// 模型也只写 1 集、总片长 90 秒 —— 用户看到的就是「说好每集 1-2 分钟，
	// 结果整部剧才 1-2 分钟」。
	//
	// 集数在两种模式下都只是「计划集数」：生成大纲时按它规划每一集，
	// 每集的片长取 project.duration（单集时长），不是总时长。
	// 逐集模式的差异只在于「之后还能继续一集一集往下加」，不再是集数上限 1。

	// 套餐权限：画布模式开关 + 项目数上限。

	textModel, err := apperr.Text(body.TextModel, "文本模型", 100, false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if creationMode != "canvas" && textModel != "" {
		if err := h.billing.validateProjectTextSelection(middleware.CurrentUser(c), textModel); err != nil {
			apperr.Fail(c, err)
			return
		}
	} else {
		textModel = ""
	}
	imageModel, err := apperr.Text(body.ImageModel, "图片模型", 100, false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if creationMode != "canvas" && imageModel != "" {
		if err := h.billing.validateProjectImageSelection(middleware.CurrentUser(c), imageModel); err != nil {
			apperr.Fail(c, err)
			return
		}
	} else {
		imageModel = ""
	}
	videoModel, err := apperr.Text(body.VideoModel, "视频模型", 100, false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if creationMode == "canvas" {
		videoModel = ""
	} else if videoModel != "" {
		if err := h.billing.validateProjectVideoSelection(middleware.CurrentUser(c), videoModel, creationMode); err != nil {
			apperr.Fail(c, err)
			return
		}
	}

	// 画布模式允许空提示词，其他模式必填
	required := creationMode != "canvas"
	prompt, err := apperr.Text(body.Prompt, "故事或剧本", 50000, required)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	style := body.Style
	if creationMode != "canvas" {
		style = orDefault(style, "2D 国漫")
	}
	now := time.Now()
	p := &domain.Project{
		ID: newID(), Title: title, Prompt: prompt,
		InputMode: inputMode, Style: style,
		SceneGridCount: domain.SingleSceneImage,
		CreationMode:   creationMode, TextModel: textModel, ImageModel: imageModel, VideoModel: videoModel, Language: language, Ratio: ratio,
		Duration: duration, EpisodeCount: count,
		Outline: "", OutlineConfirmed: false,
		Episodes: []domain.Episode{},
		Assets:   []domain.Asset{},
		Revision: 1, Archived: false,
		CreatedAt: now, UpdatedAt: now,
	}
	if creationMode == "canvas" {
		p.EpisodeCount = 1
		p.Episodes = []domain.Episode{{
			ID: newID(), Title: "画布镜头", Shots: []domain.Shot{},
			AssetIDs: []string{},
		}}
		p.Canvas = &domain.Canvas{Nodes: []domain.CanvasNode{}, Edges: []domain.CanvasEdge{}}
	}

	if err := h.repo.Create(p, middleware.UserID(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, p)
}

// Update PATCH /projects/:id
// 客户端通过 revision 字段做乐观锁，与原项目语义一致。
// 对齐原版 store.update：revision 必填（0/缺失一律 400），否则跳过校验
// 会把并发编辑直接覆盖掉。
func (h *ProjectHandler) Update(c *gin.Context) {
	// 对齐原版：PATCH 的整个 body 就是项目补丁（revision 除外）。
	// 同时兼容 {revision, patch:{...}} 的包裹形态（早期前端契约）。
	var rawBody map[string]json.RawMessage
	if err := c.ShouldBindJSON(&rawBody); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var revision int64
	if v, ok := rawBody["revision"]; ok {
		_ = json.Unmarshal(v, &revision)
	}
	if revision <= 0 {
		apperr.Fail(c, apperr.New("请提供项目版本号（revision）"))
		return
	}
	patchRaw, hasPatch := rawBody["patch"]
	if !hasPatch || len(patchRaw) == 0 {
		inner := make(map[string]json.RawMessage, len(rawBody))
		for k, v := range rawBody {
			if k == "revision" {
				continue
			}
			inner[k] = v
		}
		patchRaw, _ = json.Marshal(inner)
	}

	id, owner := c.Param("id"), middleware.UserID(c)
	p, err := h.repo.UpdateOwnedTx(id, owner, revision, func(tx *gorm.DB, p *domain.Project) error {
		if len(patchRaw) == 0 {
			return nil
		}
		previous := *p
		if err := applyPatch(p, patchRaw); err != nil {
			return err
		}
		if p.TextModel != "" && p.TextModel != previous.TextModel {
			if err := h.billing.validateProjectTextSelection(middleware.CurrentUser(c), p.TextModel); err != nil {
				return err
			}
		}
		if p.ImageModel != "" && p.ImageModel != previous.ImageModel {
			if err := h.billing.validateProjectImageSelection(middleware.CurrentUser(c), p.ImageModel); err != nil {
				return err
			}
		}
		if p.CharacterTemplateID != previous.CharacterTemplateID || p.CharacterTemplateName != previous.CharacterTemplateName {
			p.CharacterTemplateName, p.CharacterTemplatePrompt = "", ""
			if p.CharacterTemplateID != "" && p.CharacterTemplateID != "portrait" {
				var template model.CanvasTemplate
				if err := tx.Where("id = ? AND kind = ? AND enabled = ?", p.CharacterTemplateID, "character", true).Take(&template).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return apperr.NotFound("形象模板已下架，请重新选择")
					}
					return err
				}
				p.CharacterTemplateName, p.CharacterTemplatePrompt = template.Name, template.Prompt
			}
		}
		if p.SceneImageTemplateID != previous.SceneImageTemplateID || p.SceneImageTemplateName != previous.SceneImageTemplateName {
			p.SceneImageTemplateName = ""
			if p.SceneImageTemplateID != "" {
				template, err := repo.RequireSceneImageRule(tx, p.SceneImageTemplateID)
				if err != nil {
					return err
				}
				p.SceneGridCount = template.SceneGridCount
				p.SceneImageTemplateName = template.Name
			}
		} else if p.SceneGridCount != previous.SceneGridCount {
			p.SceneImageTemplateID, p.SceneImageTemplateName = "", ""
		}
		if p.CreationMode == "canvas" && p.Canvas != previous.Canvas {
			return saveCanvasMediaHistory(tx, owner, p, &previous)
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// Delete DELETE /projects/:id
// 项目中心「删除项目」：物理删除项目与修订历史（仅属主可删）。
func (h *ProjectHandler) Delete(c *gin.Context) {
	id, owner := c.Param("id"), middleware.UserID(c)
	if err := h.repo.Delete(id, owner); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// History GET /projects/:id/history
func (h *ProjectHandler) History(c *gin.Context) {
	// 先校验属主，否则可以枚举任意项目的版本时间线
	if _, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	list, err := h.repo.History(c.Param("id"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"versions": list})
}

// Archive POST /projects/:id/archive
func (h *ProjectHandler) Archive(c *gin.Context) {
	var body struct {
		Archived bool  `json:"archived"`
		Revision int64 `json:"revision"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		p.Archived = body.Archived
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// Restore POST /projects/:id/restore —— 回滚到指定版本（版本号继续递增）。
func (h *ProjectHandler) Restore(c *gin.Context) {
	var body struct {
		Version  int64 `json:"version"`
		Revision int64 `json:"revision"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if body.Version <= 0 {
		apperr.Fail(c, apperr.New("请提供要回滚到的版本号"))
		return
	}
	if body.Revision <= 0 {
		apperr.Fail(c, apperr.New("请提供项目版本号（revision）"))
		return
	}
	p, err := h.repo.RestoreOwned(c.Param("id"), middleware.UserID(c), body.Version, body.Revision)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}
