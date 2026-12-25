package handler

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/render"
	"qianfilm/internal/repo"
)

// WorkflowHandler 对齐原 index.mjs 的分集/镜头/文本编辑类路由。
// 全部操作都在项目事务内进行（UpdateOwned），与原 store.update 一致。
type WorkflowHandler struct {
	repo *repo.ProjectRepo
	rt   *provider.Runtime
}

func NewWorkflowHandler(r *repo.ProjectRepo) *WorkflowHandler {
	return &WorkflowHandler{repo: r}
}

// SetRuntime 注入 provider 配置快照：保存生成设置时要用它判「模型是否已开通」
// 与「该模型支持哪些清晰度」。不注入也不崩，只是缺少这两项校验。
func (h *WorkflowHandler) SetRuntime(rt *provider.Runtime) { h.rt = rt }

func (h *WorkflowHandler) cfg() *provider.Config {
	if h.rt == nil {
		return nil
	}
	return h.rt.Get()
}

func mustCompile(pattern string) *regexp.Regexp {
	return regexp.MustCompile(pattern)
}

// ---------- 帮助函数（对齐 index.mjs 顶部 episodeOf/assetOf/shotOf/invalidateEpisode） ----------

func episodeOf(p *domain.Project, id string) (*domain.Episode, error) {
	for i := range p.Episodes {
		if p.Episodes[i].ID == id {
			return &p.Episodes[i], nil
		}
	}
	return nil, apperr.NotFound("分集不存在")
}

func assetOf(p *domain.Project, id string) (*domain.Asset, error) {
	for i := range p.Assets {
		if p.Assets[i].ID == id {
			return &p.Assets[i], nil
		}
	}
	return nil, apperr.NotFound("资产不存在")
}

func shotOf(e *domain.Episode, id string) (*domain.Shot, error) {
	for i := range e.Shots {
		if e.Shots[i].ID == id {
			return &e.Shots[i], nil
		}
	}
	return nil, apperr.NotFound("镜头不存在")
}

func invalidateEpisode(e *domain.Episode) { e.Export = nil }

// round3 对齐原 boundedNumber 的 Math.round(n*1000)/1000。
func round3(n float64) float64 { return math.Round(n*1000) / 1000 }

// boundedNumber 对齐 delivery-core.js 的 boundedNumber。
func boundedNumber(value float64, label string, min, max float64) (float64, error) {
	if math.IsNaN(value) || value < min || value > max {
		return 0, apperr.New(label + "超出有效范围")
	}
	return round3(value), nil
}

// originalText 对齐 store.mjs 的 originalText：原文快照允许空串，但必须是字符串。
func originalText(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", apperr.New("原文格式无效")
	}
	if len([]rune(s)) > 500000 {
		return "", apperr.New("原文过长")
	}
	return s, nil
}

// ---------- POST /projects/:id/episode-actions（对齐 workflow-core.js editEpisodes） ----------

type episodeActionReq struct {
	Revision  int64  `json:"revision"`
	EpisodeID string `json:"episodeId"`
	Action    string `json:"action"`
	Direction int    `json:"direction"`
}

func (h *WorkflowHandler) EpisodeActions(c *gin.Context) {
	var body episodeActionReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		idx := -1
		for i := range p.Episodes {
			if p.Episodes[i].ID == body.EpisodeID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return apperr.NotFound("分集不存在")
		}
		e := &p.Episodes[idx]
		switch body.Action {
		case "duplicate":
			if len(p.Episodes) >= 120 {
				return apperr.New("最多保留 120 集")
			}
			// 深拷贝：JSON round-trip 是最可靠的通用克隆方式
			raw, _ := json.Marshal(e)
			var copy domain.Episode
			if err := json.Unmarshal(raw, &copy); err != nil {
				return err
			}
			copy.ID = newID()
			title := []rune(e.Title)
			if len(title) > 74 {
				title = title[:74]
			}
			copy.Title = string(title) + " · 副本"
			copy.Export = nil
			copy.LastAssetReplacement = nil
			// 给每个镜头换新 ID，同时建立旧 ID → 新 ID 的映射表，
			// 用于同步更新 VideoSegments（否则分段信息全部失效）。
			oldToNew := make(map[string]string, len(copy.Shots))
			for i := range copy.Shots {
				oldID := copy.Shots[i].ID
				newShotID := newID()
				oldToNew[oldID] = newShotID
				copy.Shots[i].ID = newShotID
			}
			// 把 VideoSegments 里的旧 ID 替换成新 ID
			for gi, group := range copy.VideoSegments {
				for si, id := range group {
					if newShotID, ok := oldToNew[id]; ok {
						copy.VideoSegments[gi][si] = newShotID
					}
				}
			}
			p.Episodes = append(p.Episodes[:idx+1], append([]domain.Episode{copy}, p.Episodes[idx+1:]...)...)
		case "move":
			if body.Direction != -1 && body.Direction != 1 {
				return apperr.New("移动方向无效")
			}
			next := idx + body.Direction
			if next < 0 || next >= len(p.Episodes) {
				return apperr.New("已到分集边界")
			}
			p.Episodes[idx], p.Episodes[next] = p.Episodes[next], p.Episodes[idx]
		case "remove":
			if len(p.Episodes) <= 1 {
				return apperr.New("请至少保留一集")
			}
			removed := e.ID
			p.Episodes = append(p.Episodes[:idx], p.Episodes[idx+1:]...)
			// 同步清理该集的创作建议
			drafts := make([]any, 0, len(p.TextDrafts))
			for _, d := range p.TextDrafts {
				if dm, ok := d.(map[string]any); ok && dm["episodeId"] == removed {
					continue
				}
				drafts = append(drafts, d)
			}
			p.TextDrafts = drafts
		default:
			return apperr.New("分集操作无效")
		}
		// 计划集数（episodeCount）语义：
		//   - remove：用户主动删掉一集，计划跟着实际集数收缩；
		//   - duplicate 等其它动作：只增不减，避免把首页设的「10 集」计划
		//     缩成实际集数导致重新生成大纲时集数变少。
		if body.Action == "remove" || len(p.Episodes) > p.EpisodeCount {
			p.EpisodeCount = len(p.Episodes)
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// ---------- POST /projects/:id/text-drafts（对齐 workflow-core.js applyTextDraft） ----------

type textDraftReq struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
	DraftID  string `json:"draftId"`
}

func (h *WorkflowHandler) TextDrafts(c *gin.Context) {
	var body textDraftReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		if body.Action == "apply" && p.InputMode == "script" {
			return apperr.WithStatus(409, "原版剧本不采用 AI 改编或优化建议")
		}
		var draft map[string]any
		idx := -1
		for i, d := range p.TextDrafts {
			if dm, ok := d.(map[string]any); ok && dm["id"] == body.DraftID {
				draft = dm
				idx = i
				break
			}
		}
		if draft == nil {
			return apperr.NotFound("创作建议不存在")
		}
		if body.Action == "apply" {
			e, err := episodeOf(p, strOf(draft["episodeId"]))
			if err != nil {
				return err
			}
			if e.Script != strOf(draft["original"]) {
				return apperr.WithStatus(409, "剧本已修改，请重新生成建议，避免覆盖新内容")
			}
			text, err := apperr.Text(strOf(draft["text"]), "剧本", 50000, true)
			if err != nil {
				return err
			}
			e.SetScript(text)
		} else if body.Action != "dismiss" {
			return apperr.New("建议操作无效")
		}
		p.TextDrafts = append(p.TextDrafts[:idx], p.TextDrafts[idx+1:]...)
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// ---------- PATCH /projects/:id/episodes/:eid（对齐 index.mjs 的分集 PATCH） ----------

type episodePatchReq struct {
	Revision        int64    `json:"revision"`
	RestoreOriginal bool     `json:"restoreOriginal"`
	AssetIDs        []string `json:"assetIds"`
	Title           *string  `json:"title"`
	Script          *string  `json:"script"`
	ScriptConfirmed bool     `json:"scriptConfirmed"`
	AssetsConfirmed bool     `json:"assetsConfirmed"`
}

func (h *WorkflowHandler) PatchEpisode(c *gin.Context) {
	var body episodePatchReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	episodeID := c.Param("eid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		if body.RestoreOriginal {
			if p.InputMode != "script" || e.OriginalScript == nil {
				return apperr.WithStatus(409, "本集没有可恢复的原文快照")
			}
			s, err := originalText(e.OriginalScript)
			if err != nil {
				return err
			}
			body.Script = &s
		}
		if body.AssetIDs != nil {
			if len(body.AssetIDs) > 200 || len(unique(body.AssetIDs)) != len(body.AssetIDs) {
				return apperr.New("本集资产无效")
			}
			for _, id := range body.AssetIDs {
				a, err := assetOf(p, id)
				if err != nil || a.Archived {
					return apperr.New("本集资产无效")
				}
			}
			manual := make([]string, 0, len(e.ManualAssetIDs))
			for _, id := range body.AssetIDs {
				if contains(e.ManualAssetIDs, id) || !contains(e.AssetIDs, id) {
					manual = append(manual, id)
				}
			}
			e.AssetIDs = body.AssetIDs
			e.ManualAssetIDs = manual
			kept := make([]string, 0, len(e.RemovedAssetIDs))
			for _, id := range e.RemovedAssetIDs {
				if !contains(body.AssetIDs, id) {
					kept = append(kept, id)
				}
			}
			e.RemovedAssetIDs = kept
			e.AssetsConfirmed = false
			e.Export = nil
		}
		if body.Title != nil {
			t, err := apperr.Text(*body.Title, "分集名称", 80, true)
			if err != nil {
				return err
			}
			e.Title = t
		}
		if body.Script != nil && *body.Script != e.Script {
			var script string
			if p.InputMode == "script" {
				script, err = originalText(*body.Script)
			} else {
				script, err = apperr.Text(*body.Script, "剧本", 50000, true)
			}
			if err != nil {
				return err
			}
			e.SetScript(script)
		}
		if body.ScriptConfirmed {
			if !p.OutlineConfirmed || e.Script == "" {
				return apperr.WithStatus(409, "请先确认故事大纲和填写剧本")
			}
			e.ScriptConfirmed = true
		}
		if body.AssetsConfirmed {
			ids := e.AssetIDs
			if p.CreationMode != "canvas" {
				ids = e.AssetIDsInUse(p.Assets)
			}
			if !e.ScriptConfirmed || len(ids) == 0 {
				return apperr.WithStatus(409, "请先确认剧本并添加本集资产")
			}
			e.AssetIDs = ids
			e.AssetsConfirmed = true
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// ---------- POST /projects/:id/episodes（对齐 index.mjs 追加分集） ----------

// addEpisodeReq 追加分集。
//
// 两个语义放宽（原来会把「先定集数、再生成大纲」这条路彻底堵死）：
//  1. 不再要求 outlineConfirmed：故事大纲还没生成时，用户也要能在分集管理里
//     先把分集位补齐（10 集就先占 10 个位），生成大纲时按实际集数规划；
//  2. script 可空：占位分集只有标题，正文留到剧本阶段再写。
//
// count > 1 时一次补多集（分集管理里的「批量添加」），标题统一按「第 N 集」顺延。
type addEpisodeReq struct {
	Revision int64   `json:"revision"`
	Title    string  `json:"title"`
	Script   *string `json:"script"`
	Count    int     `json:"count"`
}

func (h *WorkflowHandler) AddEpisode(c *gin.Context) {
	var body addEpisodeReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		if p.CreationMode != "episodic" {
			return apperr.WithStatus(409, "只有逐集模式可追加分集")
		}
		count := body.Count
		if count <= 0 {
			count = 1
		}
		if count > 120 {
			return apperr.New("一次最多添加 120 集")
		}
		if len(p.Episodes)+count > 120 {
			return apperr.New("每个项目最多 120 集")
		}
		script := strings.TrimSpace(deref(body.Script))
		// 只有「单集 + 有正文」时才做正文校验；批量添加 / 占位添加不带正文。
		if count == 1 && script != "" {
			if p.InputMode == "script" {
				s, err := originalText(script)
				if err != nil {
					return err
				}
				script = s
			} else if s, err := apperr.Text(script, "剧本", 50000, true); err != nil {
				return err
			} else {
				script = s
			}
		} else if len([]rune(script)) > 50000 {
			return apperr.New("剧本不能超过 50000 个字符")
		}
		title := strings.TrimSpace(body.Title)
		base := len(p.Episodes)
		for i := 0; i < count; i++ {
			// 批量添加时自定义标题会变成一串同名分集，直接按序号命名；
			// 单集添加才用用户填的标题（留空同样按序号）。
			t := title
			if count > 1 || t == "" {
				t = fmt.Sprintf("第 %d 集", base+i+1)
			}
			e := domain.Episode{
				ID: newID(), Title: t,
				ScriptConfirmed: false, AssetsConfirmed: false,
				AssetIDs: []string{}, Shots: []domain.Shot{},
				Export: nil,
			}
			if script != "" {
				e.Script = script
				if p.InputMode == "script" {
					e.OriginalScript = script
				}
			}
			p.Episodes = append(p.Episodes, e)
		}
		// 计划集数跟着实际集数走，但不能比用户设定的计划集数更小：
		// 首页选「10 集」还没生成大纲就手动加 1 集时，不能把计划从 10 缩成 1。
		if len(p.Episodes) > p.EpisodeCount {
			p.EpisodeCount = len(p.Episodes)
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, p)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func unique(list []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(list))
	for _, v := range list {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// ---------- PATCH /projects/:id/episodes/:eid/segments（对齐 segment-core.js） ----------

type segmentsReq struct {
	Revision int64    `json:"revision"`
	Order    []string `json:"order"`
	StartIDs []string `json:"startIds"`
}

func (h *WorkflowHandler) PatchSegments(c *gin.Context) {
	var body segmentsReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	episodeID := c.Param("eid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		if len(body.Order) > 0 {
			return orderSegments(e, body.Order)
		}
		return setSegments(e, body.StartIDs, h.cfg())
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// setSegments 对齐 segment-core.js setSegments。
//
// 分段上限按段首镜实际使用的模型能力计算：旧版写死 30 秒，后台把
// HappyWan 调到 45 秒后，用户把一段合到 31–45 秒会被这里直接拒绝。
func setSegments(e *domain.Episode, startIDs []string, cfg *provider.Config) error {
	if startIDs == nil || len(unique(startIDs)) != len(startIDs) {
		return apperr.New("分段起点必须属于本集，且包含第一个镜头")
	}
	for _, id := range startIDs {
		found := false
		for _, s := range e.Shots {
			if s.ID == id {
				found = true
				break
			}
		}
		if !found {
			return apperr.New("分段起点必须属于本集，且包含第一个镜头")
		}
	}
	if len(e.Shots) > 0 && !contains(startIDs, e.Shots[0].ID) {
		return apperr.New("分段起点必须属于本集，且包含第一个镜头")
	}
	groups := make([]domain.ShotIDs, 0)
	for _, shot := range e.Shots {
		if contains(startIDs, shot.ID) {
			groups = append(groups, domain.ShotIDs{})
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], shot.ID)
	}
	for _, ids := range groups {
		total := 0.0
		var first *domain.Shot
		for _, id := range ids {
			for i := range e.Shots {
				s := &e.Shots[i]
				if s.ID == id {
					total += s.Duration
					if first == nil {
						first = s
					}
				}
			}
		}
		maxSeconds := 30
		if cfg != nil {
			model := ""
			if first != nil && first.Generation != nil {
				model = strOf(first.Generation["model"])
			}
			if model == "" {
				model = cfg.VideoModel
			}
			if _, configured := cfg.VideoModelDurationBounds(model); configured > maxSeconds {
				maxSeconds = configured
			}
		}
		if total > float64(maxSeconds) {
			return apperr.New(fmt.Sprintf("每个分段最多 %d 秒，请增加分段起点", maxSeconds))
		}
	}
	e.VideoSegments = groups
	return nil
}

// orderSegments 对齐 segment-core.js orderSegments。
func orderSegments(e *domain.Episode, ids []string) error {
	// 先还原分组（对齐 segmentGroups 的校验逻辑：只保留连续有效的分组）
	type group struct {
		id    string
		shots []domain.Shot
	}
	shots := e.Shots
	valid := map[string][]string{}
	used := map[string]bool{}
	for _, saved := range e.VideoSegments {
		ids2 := []string{}
		for _, id := range saved {
			for _, s := range shots {
				if s.ID == id && !used[id] {
					ids2 = append(ids2, id)
					break
				}
			}
		}
		if len(ids2) == 0 {
			continue
		}
		// 按镜头顺序排序
		pos := map[string]int{}
		for i, s := range shots {
			pos[s.ID] = i
		}
		for i := 0; i < len(ids2); i++ {
			for j := i + 1; j < len(ids2); j++ {
				if pos[ids2[j]] < pos[ids2[i]] {
					ids2[i], ids2[j] = ids2[j], ids2[i]
				}
			}
		}
		ok := true
		seen := map[string]bool{}
		for _, id := range ids2 {
			if seen[id] {
				ok = false
				break
			}
			seen[id] = true
		}
		if !ok {
			continue
		}
		start := pos[ids2[0]]
		for i, id := range ids2 {
			if start+i >= len(shots) || shots[start+i].ID != id {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		valid[ids2[0]] = ids2
		for _, id := range ids2 {
			used[id] = true
		}
	}
	groups := []group{}
	for i := 0; i < len(shots); {
		ids2, ok := valid[shots[i].ID]
		if !ok {
			ids2 = []string{shots[i].ID}
		}
		items := make([]domain.Shot, 0, len(ids2))
		for _, id := range ids2 {
			for _, s := range shots {
				if s.ID == id {
					items = append(items, s)
					break
				}
			}
		}
		groups = append(groups, group{id: ids2[0], shots: items})
		i += len(ids2)
	}
	if len(ids) != len(groups) || len(unique(ids)) != len(ids) {
		return apperr.New("分段顺序无效")
	}
	byID := map[string]group{}
	for _, g := range groups {
		byID[g.id] = g
	}
	newShots := make([]domain.Shot, 0, len(shots))
	newSegs := make([]domain.ShotIDs, 0, len(ids))
	for _, id := range ids {
		g, ok := byID[id]
		if !ok {
			return apperr.New("分段顺序无效")
		}
		newShots = append(newShots, g.shots...)
		segIDs := make(domain.ShotIDs, 0, len(g.shots))
		for _, s := range g.shots {
			segIDs = append(segIDs, s.ID)
		}
		newSegs = append(newSegs, segIDs)
	}
	e.Shots = newShots
	e.VideoSegments = newSegs
	e.Export = nil
	return nil
}

// ---------- PATCH /projects/:id/episodes/:eid/generation（对齐 generation PATCH） ----------

type generationReq struct {
	Revision   int64          `json:"revision"`
	Generation map[string]any `json:"generation"`
}

// normalizeVideoSettings 对齐 public/video-model-core.js 的 normalizeVideoSettings。
//
// 清晰度白名单**必须**取自 provider.VideoResolutions(model)，不能在这里另写一份：
// 之前这里硬编码 case "720p","1080p"，而 Seedance Mini/Fast 只支持 480p/720p、
// minimax-h3 只支持 768p/2k —— 前端按模型正确给出 480p，保存时却被判
// 「视频清晰度无效」，用户根本没法用 mini 出片。
//
// fallbackModel 是「请求没带 model 时」用来算白名单与默认清晰度的模型（来自当前配置）。
func normalizeVideoSettings(v map[string]any, cfg *provider.Config) (map[string]any, error) {
	out := map[string]any{}
	model, _ := v["model"].(string)
	model = strings.TrimSpace(model)
	if model != "" && len(model) > 100 {
		return nil, apperr.New("视频模型无效")
	}
	effective := model
	if effective == "" && cfg != nil {
		effective = cfg.VideoModel
	}
	// 模型必须在已开通列表里，否则保存下来也只会在生成时报 409，不如当场说清。
	if model != "" && cfg != nil && len(cfg.VideoModels) > 0 && !contains(cfg.VideoModels, model) {
		return nil, apperr.WithStatus(409, "视频模型尚未开通")
	}
	if model != "" {
		out["model"] = model
	}

	allowed := provider.VideoResolutions(effective)
	if cfg != nil {
		allowed = cfg.VideoModelResolutions(effective)
	}
	res := strings.TrimSpace(strOf(v["resolution"]))
	res = strings.ToLower(res)
	if res == "" {
		// 未指定时沿用配置默认值；配置值不在该模型白名单内就取白名单第一项
		res = ""
		if cfg != nil {
			res = strings.ToLower(strings.TrimSpace(cfg.VideoResolution))
		}
		if res == "" || !contains(allowed, res) {
			if len(allowed) > 0 {
				res = allowed[0]
			} else {
				res = "720p"
			}
		}
	} else if !contains(allowed, res) {
		// 保留「当前模型不支持所选生成分辨率」作为前缀：en.json 里就是这个 key，
		// 括号里的可选档位会在中文界面提示用户该选什么。
		return nil, apperr.New("当前模型不支持所选生成分辨率（可选：" + strings.Join(allowed, " / ") + "）")
	}
	out["resolution"] = res
	return out, nil
}

func (h *WorkflowHandler) PatchGeneration(c *gin.Context) {
	var body generationReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	episodeID := c.Param("eid")
	setting, err := normalizeVideoSettings(body.Generation, h.cfg())
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		e.Generation = setting
		// 模型默认值只影响后续生成，不改变已出片镜头：保留镜头已有设置再覆盖分集默认。
		for i := range e.Shots {
			gen := map[string]any{"mode": "auto", "audio": true}
			if e.Shots[i].Generation != nil {
				for k, v := range e.Shots[i].Generation {
					gen[k] = v
				}
			}
			for k, v := range setting {
				gen[k] = v
			}
			e.Shots[i].Generation = gen
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// ---------- PATCH /projects/:id/episodes/:eid/delivery（对齐 delivery PATCH） ----------

type deliveryReq struct {
	Revision      int64           `json:"revision"`
	Settings      json.RawMessage `json:"settings"`
	SubtitleStyle json.RawMessage `json:"subtitleStyle"`
	Resolution    *int            `json:"resolution"`
	SubtitleMode  *string         `json:"subtitleMode"`
}

// deliverySettings 对齐 delivery-core.js 的 deliverySettings。
func deliverySettings(raw json.RawMessage) (map[string]any, error) {
	var value map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, apperr.New("导出格式无效")
		}
	}
	resolution := 720.0
	if v, ok := value["resolution"].(float64); ok {
		resolution = v
	}
	if resolution != 720 && resolution != 1080 && resolution != 1440 && resolution != 2160 {
		return nil, apperr.New("导出格式无效")
	}
	subtitleMode, _ := value["subtitleMode"].(string)
	if subtitleMode == "" {
		// 与 render.DeliverySettings 保持一致：默认把字幕烧进画面。
		subtitleMode = "burn"
	}
	if subtitleMode != "sidecar" && subtitleMode != "burn" {
		return nil, apperr.New("导出格式无效")
	}
	style, err := render.NormalizeSubtitleStyle(value["subtitleStyle"])
	if err != nil {
		return nil, err
	}
	originalVolume := numOr(value["originalVolume"], 1)
	ov, err := boundedNumber(originalVolume, "原声响度", 0, 2)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"resolution":     resolution,
		"subtitleMode":   subtitleMode,
		"originalVolume": ov,
		"subtitleStyle":  style,
	}
	for _, kind := range []string{"voice", "music"} {
		t, _ := value[kind].(map[string]any)
		if t == nil {
			continue
		}
		u, _ := t["url"].(string)
		if u == "" {
			continue
		}
		if !mediaAudioRe.MatchString(u) {
			return nil, apperr.New("音频地址无效")
		}
		vol := 1.0
		if kind == "music" {
			vol = 0.2
		}
		start, err := boundedNumber(numOr(t["start"], 0), "音频起点", 0, 600)
		if err != nil {
			return nil, err
		}
		sourceStart, err := boundedNumber(numOr(t["sourceStart"], 0), "音频素材起点", 0, 600)
		if err != nil {
			return nil, err
		}
		duration, err := boundedNumber(numOr(t["duration"], 0), "音频截取长度", 0, 600)
		if err != nil {
			return nil, err
		}
		fadeIn, err := boundedNumber(numOr(t["fadeIn"], 0), "音频淡入", 0, 10)
		if err != nil {
			return nil, err
		}
		fadeOut, err := boundedNumber(numOr(t["fadeOut"], 0), "音频淡出", 0, 10)
		if err != nil {
			return nil, err
		}
		volume, err := boundedNumber(numOr(t["volume"], vol), "音频响度", 0, 2)
		if err != nil {
			return nil, err
		}
		name := strOf(t["name"])
		if len([]rune(name)) > 120 {
			name = string([]rune(name)[:120])
		}
		if name == "" {
			name = "音频"
		}
		out[kind] = map[string]any{
			"url": u, "name": name, "start": start, "sourceStart": sourceStart,
			"duration": duration, "fadeIn": fadeIn, "fadeOut": fadeOut,
			"volume": volume, "loop": kind == "music" && t["loop"] == true,
		}
	}
	return out, nil
}

func numOr(v any, def float64) float64 {
	if n, ok := v.(float64); ok {
		return n
	}
	return def
}

var mediaAudioRe = mustCompile(`^/media/[a-f0-9-]{36}\.(mp3|wav)$`)

func (h *WorkflowHandler) PatchDelivery(c *gin.Context) {
	var body deliveryReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	episodeID := c.Param("eid")
	partial := body.Resolution != nil || body.SubtitleMode != nil
	if partial && (len(body.Settings) > 0 || len(body.SubtitleStyle) > 0) {
		apperr.Fail(c, apperr.New("请选择一种导出设置格式"))
		return
	}
	if partial {
		details := map[string]any{}
		if body.Resolution != nil {
			details["resolution"] = float64(*body.Resolution)
		}
		if body.SubtitleMode != nil {
			details["subtitleMode"] = *body.SubtitleMode
		}
		raw, _ := json.Marshal(details)
		if _, err := deliverySettings(raw); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	var settings map[string]any
	var err error
	if len(body.SubtitleStyle) > 0 {
		var style map[string]any
		if len(body.Settings) > 0 || json.Unmarshal(body.SubtitleStyle, &style) != nil || style == nil {
			apperr.Fail(c, apperr.New("字幕样式无效"))
			return
		}
		settings, err = render.NormalizeSubtitleStyle(style)
	} else if !partial {
		settings, err = deliverySettings(body.Settings)
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		if partial {
			delivery, _ := e.Delivery.(map[string]any)
			if delivery == nil {
				delivery = map[string]any{}
			}
			if body.Resolution != nil {
				delivery["resolution"] = *body.Resolution
			}
			if body.SubtitleMode != nil {
				delivery["subtitleMode"] = *body.SubtitleMode
			}
			e.Delivery = delivery
			return nil
		}
		if len(body.SubtitleStyle) > 0 {
			delivery, _ := e.Delivery.(map[string]any)
			if delivery == nil {
				delivery = map[string]any{}
			}
			delivery["subtitleStyle"] = settings
			e.Delivery = delivery
		} else {
			// The legacy delivery form only submits its four basic subtitle fields.
			if delivery, ok := e.Delivery.(map[string]any); ok {
				if current, ok := delivery["subtitleStyle"].(map[string]any); ok {
					next := settings["subtitleStyle"].(map[string]any)
					for key, value := range current {
						if _, supplied := next[key]; !supplied {
							next[key] = value
						}
					}
				}
			}
			e.Delivery = settings
		}
		e.Export = nil
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}
