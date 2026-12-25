package handler

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
	"qianfilm/internal/worker"
)

// ShotHandler 对齐原 index.mjs 的镜头路由：POST/PATCH/reorder/capture + editor。
type ShotHandler struct {
	repo     *repo.ProjectRepo
	mediaDir string
	ffmpeg   string
	rt       *provider.Runtime

	captureMu    sync.Mutex
	captureOwner string
}

func NewShotHandler(r *repo.ProjectRepo, mediaDir, ffmpeg string) *ShotHandler {
	return &ShotHandler{repo: r, mediaDir: mediaDir, ffmpeg: ffmpeg}
}

// SetRuntime 同 WorkflowHandler：清晰度白名单要按当前视频模型算。
func (h *ShotHandler) SetRuntime(rt *provider.Runtime) { h.rt = rt }

func (h *ShotHandler) cfg() *provider.Config {
	if h.rt == nil {
		return nil
	}
	return h.rt.Get()
}

// shotDurationLimit 返回镜头计划时长的上限。
//
// 镜头时长是分镜计划值，不等于一次视频请求的时长；但 HappyWan 单次可生成
// 45 秒，旧版写死 30 会把合法的 31–45 秒镜头拦在编辑/新建阶段。这里按当前
// 模型能力取上限，并至少保留 30 秒，避免比旧版更严。
func (h *ShotHandler) shotDurationLimit(shot *domain.Shot) int {
	limit := 30
	cfg := h.cfg()
	if cfg == nil {
		return limit
	}
	generation := map[string]any(nil)
	if shot != nil {
		generation = shot.Generation
	}
	model, _ := provider.ResolveVideoSelection(generation, cfg)
	if _, maxSeconds := cfg.VideoModelDurationBounds(model); maxSeconds > limit {
		limit = maxSeconds
	}
	return limit
}

// ---------- POST /projects/:id/episodes/:eid/shots ----------

type addShotReq struct {
	Revision    int64  `json:"revision"`
	Description string `json:"description"`
	Dialogue    string `json:"dialogue"`
	Camera      string `json:"camera"`
	Duration    int    `json:"duration"`
	// 手工添加的镜头默认沿用相邻镜头的角色/场景参考，
	// 否则新镜头在提示词和参考图里都是「空」的：
	// 生成出来的人是凭空画的、台词也念不出来（用户投诉「成片里没有我加的内容」）。
	ReferenceAssetIDs    []string          `json:"referenceAssetIds"`
	AppearanceSelections map[string]string `json:"appearanceSelections"`
	// Video / Image 是「已经做好素材的镜头」：画布里的视频节点直接加成镜头时，
	// 视频已经在节点上出好了，不该再要求用户回工作台重新上传一遍。
	// 普通「添加镜头」不带这两个字段，行为不变。
	Video string `json:"video"`
	Image string `json:"image"`

	// 插入位置（2026-11-24 用户要求把「添加镜头」拆成「添加分段 / 添加镜头」）。
	//
	// 旧实现只会 append 到本集末尾，而一个不在 videoSegments 里的镜头会自成一段，
	// 所以「添加镜头」实际上等于「在最后加一个分段」——用户想往中间插只能先加再挪。
	// 现在允许指定落点：
	//   BeforeShotID 非空 → 插到这个镜头之前；
	//   AfterShotID  非空 → 插到这个镜头之后；
	//   都为空            → 仍然追加到末尾（保持旧行为）。
	BeforeShotID string `json:"beforeShotId"`
	AfterShotID  string `json:"afterShotId"`
	// NewSegment 决定新镜头是否自成分段：
	//   nil / true  → 自成一段（「添加分段」；旧行为也是这个语义）；
	//   false       → 并入落点前一个镜头所在的分段（「添加镜头」）。
	NewSegment *bool `json:"newSegment"`
}

func (h *ShotHandler) Add(c *gin.Context) {
	var body addShotReq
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
		if p.CreationMode != "canvas" && !e.AssetsConfirmed {
			return apperr.WithStatus(409, "请先确认本集资产")
		}
		if len(e.Shots) >= 120 {
			return apperr.New("本集最多 120 个镜头")
		}
		desc, err := apperr.Text(body.Description, "镜头描述", 4000, true)
		if err != nil {
			return err
		}
		dialogue, err := apperr.Text(body.Dialogue, "对白", 1000, false)
		if err != nil {
			return err
		}
		camera, err := apperr.Text(orDefault(body.Camera, "固定镜头"), "运镜", 100, true)
		if err != nil {
			return err
		}
		duration, err := apperr.Integer(orDefaultInt(body.Duration, 5), "镜头时长", 1, h.shotDurationLimit(nil))
		if err != nil {
			return err
		}
		shot := domain.Shot{
			ID: newID(), Description: desc, Dialogue: dialogue,
			Camera: camera, Duration: float64(duration),
			Video: "", Image: "",
		}
		// 带素材的镜头（画布视频 / 已出图）：素材已经在画布节点上生成好了，
		// 不该要求用户回工作台再上传一遍。
		//
		// 必须走 normalizeMediaRef 再校验：配了 COS 时 RewriteJSON 会把出网关的
		// "/media/" 换成 CDN 绝对地址，前端把那个地址原样传回来，
		// 直接比对 mediaVideoRe 一定不匹配（表现为「生成的视频加不进镜头」）。
		if v := normalizeMediaRef(body.Video); v != "" {
			if !mediaVideoRe.MatchString(v) {
				return apperr.New("镜头视频须为站内 MP4")
			}
			if !mediaRefExists(v) {
				return apperr.NotFound("镜头视频不存在")
			}
			shot.Video = v
			shot.VideoSource = "live"
		}
		if v := normalizeMediaRef(body.Image); v != "" {
			if !mediaImageRe.MatchString(v) {
				return apperr.New("镜头图片须为站内 PNG / JPEG / WebP")
			}
			if !mediaRefExists(v) {
				return apperr.NotFound("镜头图片不存在")
			}
			shot.Image = v
		}
		// 参考资产：只保留本集里真实存在的，避免脏 id 进参考图列表。
		if len(body.ReferenceAssetIDs) > 0 {
			exist := map[string]bool{}
			for _, id := range e.AssetIDs {
				exist[id] = true
			}
			for _, a := range p.Assets {
				exist[a.ID] = true
			}
			seen := map[string]bool{}
			refs := make([]string, 0, len(body.ReferenceAssetIDs))
			for _, id := range body.ReferenceAssetIDs {
				id = strings.TrimSpace(id)
				if id != "" && exist[id] && !seen[id] {
					seen[id] = true
					refs = append(refs, id)
				}
			}
			if len(refs) > 0 {
				shot.ReferenceAssetIDs = refs
			}
		}
		if len(body.AppearanceSelections) > 0 {
			sel := make(map[string]string, len(body.AppearanceSelections))
			for k, v := range body.AppearanceSelections {
				if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
					sel[k] = v
				}
			}
			if len(sel) > 0 {
				shot.AppearanceSelections = sel
			}
		}
		if e.Generation != nil {
			gen := map[string]any{"mode": "auto", "audio": true}
			for k, v := range e.Generation {
				gen[k] = v
			}
			shot.Generation = gen
		}
		// 落点：before 优先，其次 after，都没有就追加到末尾（旧行为）。
		position := len(e.Shots)
		if id := strings.TrimSpace(body.BeforeShotID); id != "" {
			position = -1
			for i, s := range e.Shots {
				if s.ID == id {
					position = i
					break
				}
			}
			if position < 0 {
				return apperr.New("插入位置无效")
			}
		} else if id := strings.TrimSpace(body.AfterShotID); id != "" {
			position = -1
			for i, s := range e.Shots {
				if s.ID == id {
					position = i + 1
					break
				}
			}
			if position < 0 {
				return apperr.New("插入位置无效")
			}
		}
		// 是否自成一段（「添加分段」为 true，「添加镜头」为 false）。
		newSegment := true
		if body.NewSegment != nil {
			newSegment = *body.NewSegment
		}

		// 先按旧分组算出「插入新镜头之后」的分组结构，再同时写 shots 与 videoSegments。
		// 只 append 不动 videoSegments 的话，插在中间会把原有分组切断（分组要求镜头连续），
		// 整段分组会因此被前端判为非法、回落到「一镜一段」。
		e.VideoSegments = insertIntoSegments(e.Shots, e.VideoSegments, shot.ID, position, newSegment)

		e.Shots = append(e.Shots, domain.Shot{})
		copy(e.Shots[position+1:], e.Shots[position:])
		e.Shots[position] = shot
		invalidateEpisode(e)
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, p)
}

func orDefaultInt(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// groupShotIDs 按与前端 segmentGroups 完全相同的校验收敛分段：
// 只接受「镜头都还在、无重复、在原数组里连续」的分组，其余镜头各自成组。
// 返回的分组顺序与 e.Shots 一致，并且**覆盖每一个镜头**。
func groupShotIDs(shots []domain.Shot, saved []domain.ShotIDs) [][]string {
	index := make(map[string]int, len(shots))
	for i, s := range shots {
		index[s.ID] = i
	}
	valid := make(map[string][]string)
	used := make(map[string]bool)
	for _, group := range saved {
		ids := make([]string, 0, len(group))
		for _, id := range group {
			if _, ok := index[id]; ok {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		for i := 1; i < len(ids); i++ {
			for j := i; j > 0 && index[ids[j]] < index[ids[j-1]]; j-- {
				ids[j], ids[j-1] = ids[j-1], ids[j]
			}
		}
		start := index[ids[0]]
		ok := true
		for i, id := range ids {
			if used[id] || start+i >= len(shots) || shots[start+i].ID != id {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		valid[ids[0]] = ids
		for _, id := range ids {
			used[id] = true
		}
	}
	groups := make([][]string, 0, len(valid)+1)
	for i := 0; i < len(shots); {
		ids, ok := valid[shots[i].ID]
		if !ok {
			ids = []string{shots[i].ID}
		}
		groups = append(groups, ids)
		i += len(ids)
	}
	return groups
}

// insertIntoSegments 在既有分段结构里给新镜头找准位置，返回完整覆盖所有镜头的新分段。
//
// position 是「新镜头插到 shots 的哪个下标」（0..len，等于插入后的下标）。
// newSegment=true  → 新镜头单起一段（「添加分段」）；
// newSegment=false → 并入落点前一个镜头所在分段（「添加镜头」）。
//
// 为什么必须重算而不能再 append：分段要求镜头在原数组里连续，
// 插到一段中间会把这段切断，前端 segmentGroups 校验不过就会整段作废、
// 回落成「一镜一段」——用户看到的就是「分段莫名其妙散了」。
func insertIntoSegments(shots []domain.Shot, saved []domain.ShotIDs, newID string, position int, newSegment bool) []domain.ShotIDs {
	return insertShotsIntoSegments(shots, saved, []string{newID}, position, newSegment)
}

// insertShotsIntoSegments 是 insertIntoSegments 的多镜头版本，供回收站恢复使用：
// 恢复一整段是「一次插回 N 个镜头」，不能退化成 N 次单条插入 ——
// 那样每个镜头都会各自成一段，恢复出来的分段结构就散了。
func insertShotsIntoSegments(shots []domain.Shot, saved []domain.ShotIDs, newIDs []string, position int, newSegment bool) []domain.ShotIDs {
	if len(newIDs) == 0 {
		return flattenSegments(groupShotIDs(shots, saved))
	}
	batch := append([]string(nil), newIDs...)
	groups := groupShotIDs(shots, saved)
	clone := func(g []string) []string { return append([]string(nil), g...) }

	out := make([][]string, 0, len(groups)+1)
	if position <= 0 || len(groups) == 0 {
		out = append(out, batch)
		for _, g := range groups {
			out = append(out, clone(g))
		}
		return flattenSegments(out)
	}

	// 锚点 = 包含 position-1 的那一段（新镜头紧随其后的镜头所在分段）
	anchor := -1
	at := 0
	for gi, g := range groups {
		start, end := at, at+len(g)
		at = end
		if position-1 >= start && position-1 < end {
			anchor = gi
			break
		}
	}
	if anchor < 0 {
		for _, g := range groups {
			out = append(out, clone(g))
		}
		return flattenSegments(append(out, batch))
	}

	at = 0
	for gi, g := range groups {
		start := at
		at += len(g)
		if gi != anchor {
			out = append(out, clone(g))
			continue
		}
		offset := position - start
		switch {
		case offset >= len(g):
			// 追加在本段末尾（「添加镜头」最常见的情况）
			if newSegment {
				out = append(out, clone(g), batch)
			} else {
				out = append(out, append(clone(g), batch...))
			}
		case offset <= 0:
			out = append(out, batch, clone(g))
		default:
			// 插在一段中间：拆成前后两截，新镜头单独成段或并入前一截
			left, right := clone(g[:offset]), clone(g[offset:])
			if newSegment {
				out = append(out, left, batch, right)
			} else {
				out = append(out, append(left, batch...), right)
			}
		}
	}
	return flattenSegments(out)
}

func flattenSegments(groups [][]string) []domain.ShotIDs {
	out := make([]domain.ShotIDs, 0, len(groups))
	for _, g := range groups {
		out = append(out, domain.ShotIDs(g))
	}
	return out
}

// regroupAfterReorder 按新镜头顺序重算分段，保持每个镜头原来的分段归属。
//
// 规则：遍历新顺序，把**连续属于同一旧分段**的镜头收成一组；一旦归属变了就另起一组。
// 段内排序不会改变归属，所以整段原样保留（只是内部顺序变了）；
// 真被挪出本段的镜头会自成一组，同段其余镜头仍成组。
//
// 参数 oldGroups 必须是 groupShotIDs 的输出（已覆盖全部镜头）。
func regroupAfterReorder(oldGroups [][]string, ids []string) []domain.ShotIDs {
	groupOf := make(map[string]int, len(ids))
	for gi, g := range oldGroups {
		for _, id := range g {
			groupOf[id] = gi
		}
	}
	segments := make([][]string, 0, len(oldGroups))
	for _, id := range ids {
		gi := groupOf[id]
		if n := len(segments); n > 0 && groupOf[segments[n-1][0]] == gi {
			segments[n-1] = append(segments[n-1], id)
			continue
		}
		segments = append(segments, []string{id})
	}
	return flattenSegments(segments)
}

// ---------- PATCH /projects/:id/episodes/:eid/shots/:sid ----------

type shotPatchReq struct {
	Revision             int64             `json:"revision"`
	Description          *string           `json:"description"`
	Dialogue             *string           `json:"dialogue"`
	Camera               *string           `json:"camera"`
	Duration             *float64          `json:"duration"`
	Image                any               `json:"image"`
	LastFrame            any               `json:"lastFrame"`
	Video                *string           `json:"video"`
	ReferenceVideo       any               `json:"referenceVideo"`
	SourceStart          *float64          `json:"sourceStart"`
	Direction            map[string]any    `json:"direction"`
	Continuity           map[string]any    `json:"continuity"`
	ReferenceMode        string            `json:"referenceMode"`
	ReferenceAssetIDs    []string          `json:"referenceAssetIds"`
	AppearanceSelections map[string]string `json:"appearanceSelections"`
	Generation           map[string]any    `json:"generation"`
	// Narration 旁白配置 {enabled,voiceId,speed,text,url,name}。
	// 与 generation 同层：都是「生成参数」，写在段首镜上，分段视频整体生效。
	Narration   map[string]any  `json:"narration"`
	Staging     *domain.Staging `json:"staging"`
	SelectImage *int            `json:"selectImage"`
	SelectVideo *int            `json:"selectVideo"`
	// SceneViews 应用场景多视角参考图后的 URL 列表（供视频生成当额外参考图）。
	SceneViews []string              `json:"sceneViews"`
	SceneCell  *domain.ShotSceneCell `json:"sceneCell"`
	// 草图只保存 staging，生成时把新位置写进手改稿的对应子镜头。
	KeepPromptOverride bool `json:"keepPromptOverride"`
}

// 无效化白名单：只改这些字段不需要重算导出（对齐原 invalidateEpisode 条件）。
var noInvalidateKeys = map[string]bool{
	"revision": true, "continuity": true, "generation": true,
	"referenceAssetIds": true, "referenceMode": true,
	"appearanceSelections": true, "lastFrame": true, "staging": true,
	// narration 只影响下一次视频请求（音频当参考素材发出去），
	// 不改变已有成片，所以不该把导出缓存打掉。
	"narration": true,
	// 站位草图内部标志，不是镜头内容，不参与成片失效判断。
	"keepPromptOverride": true, "sceneViews": true, "sceneCell": true,
}

func (h *ShotHandler) Patch(c *gin.Context) {
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var body shotPatchReq
	if err := json.Unmarshal(mustMarshal(raw), &body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	// 图片/视频地址与文件存在性校验（事务外，对齐原版先校验再更新）
	// 前端拿到的是被 mediaurl.go 改写过的远端绝对地址，先还原成 /media/xxx 再校验；
	// 还原结果回写 raw，避免把 CDN 域名落库（详见 mediafs.go::normalizeMediaRef）。
	for _, field := range []string{"image", "lastFrame"} {
		if v, ok := raw[field]; ok && string(v) != "null" {
			var s string
			json.Unmarshal(v, &s)
			if s != "" {
				s = normalizeMediaRef(s)
				if !mediaImageRe.MatchString(s) {
					apperr.Fail(c, apperr.New("请选择 PNG、JPEG 或 WebP 图片"))
					return
				}
				if !mediaRefExists(s) {
					apperr.Fail(c, apperr.NotFound("图片不存在"))
					return
				}
				raw[field] = mustMarshal(s)
			}
		}
	}
	if body.Video != nil && *body.Video != "" {
		*body.Video = normalizeMediaRef(*body.Video)
		if !mediaVideoRe.MatchString(*body.Video) {
			apperr.Fail(c, apperr.New("文件类型不正确"))
			return
		}
		if !mediaRefExists(*body.Video) {
			apperr.Fail(c, apperr.NotFound("素材文件不存在"))
			return
		}
		raw["video"] = mustMarshal(*body.Video)
	}
	// 参考视频：null 清除，字符串校验存在
	var referenceVideo any
	hasReferenceVideo := false
	if v, ok := raw["referenceVideo"]; ok {
		hasReferenceVideo = true
		if string(v) == "null" {
			referenceVideo = nil
		} else {
			var s string
			json.Unmarshal(v, &s)
			if s != "" {
				s = normalizeMediaRef(s)
			}
			if s == "" || !mediaVideoRe.MatchString(s) || !mediaRefExists(s) {
				apperr.Fail(c, apperr.NotFound("参考视频不存在"))
				return
			}
			referenceVideo = s
			raw["referenceVideo"] = mustMarshal(s)
		}
	}

	// staging 是补丁里唯一「结构体整体反序列化」的字段，所以必须知道用户
	// 这次到底显式带了哪几个键。
	//
	// 原因：用户只想改「剧情时段」时，前端发的是 {staging:{timeOfDay,lighting}}。
	// 按 domain.Staging 反序列化后 entries/speech 都是 nil —— 若直接赋值，
	// 出场安排会被整块清掉（镜头里所有人的出入场时间轴全没了），
	// 而用户改的只是那行文字。这是「改一个字、毁一段数据」的典型。
	//
	// 所以按「带了哪个键就覆盖哪个键」合并，其余一律保留库里的值。
	stagingKeys := map[string]bool{}
	if v, ok := raw["staging"]; ok && string(v) != "null" {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(v, &m); err == nil {
			for k := range m {
				stagingKeys[k] = true
			}
		}
	}

	needInvalidate := false
	for k := range raw {
		if !noInvalidateKeys[k] {
			needInvalidate = true
			break
		}
	}

	episodeID := c.Param("eid")
	shotID := c.Param("sid")
	userID := middleware.UserID(c)
	_, hasSceneCell := raw["sceneCell"]
	if body.SceneCell != nil {
		p, err := h.repo.GetOwned(c.Param("id"), userID)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		e, err := episodeOf(p, episodeID)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		s, err := shotOf(e, shotID)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		if body.Revision > 0 && p.Revision != body.Revision {
			apperr.Fail(c, apperr.Conflict("项目已更新，请刷新后重试"))
			return
		}
		cell, err := resolveShotSceneCell(p, s.SceneCell, body.SceneCell)
		if err == nil && cell != s.SceneCell {
			err = h.cropSceneCell(c.Request.Context(), cell)
		}
		if err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), userID, body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		s, err := shotOf(e, shotID)
		if err != nil {
			return err
		}
		if err := applyShotTextFields(s, body.Description, body.Dialogue, body.Camera); err != nil {
			return err
		}
		if body.Duration != nil {
			v, err := boundedNumber(*body.Duration, "镜头时长", 0.1, float64(h.shotDurationLimit(s)))
			if err != nil {
				return err
			}
			// 改时长必须同步缩放出场安排 —— 原版 storyboard-plan-core.js:63
			// 每次重排时长都调 resizeStaging，所以它的落库数据时间轴永远自洽。
			// 少了这一步，镜头从 6 秒改成 3 秒，staging 还写着 0–6 秒，
			// 提示词就会告诉视频模型「这一镜 3 秒，但有个人从 0 演到 6 秒」，
			// 模型只能自己重排谁在哪个区间出现 —— 参考图里的人因此被挤掉或换脸。
			if s.Staging != nil && s.Duration > 0 && s.Duration != v {
				provider.ResizeStagingDomain(s.Staging, s.Duration, v)
			}
			s.Duration = v
		}
		if hasReferenceVideo {
			s.ReferenceVideo = referenceVideo
		}
		if body.SourceStart != nil {
			v, err := boundedNumber(*body.SourceStart, "视频素材起点", 0, 600)
			if err != nil {
				return err
			}
			s.SourceStart = v
		}
		if body.Direction != nil {
			s.Direction = body.Direction
		}
		if body.Continuity != nil {
			s.Continuity = body.Continuity
		}
		if body.ReferenceMode != "" {
			if body.ReferenceMode != "auto" && body.ReferenceMode != "manual" && body.ReferenceMode != "detect" {
				return apperr.New("资产关联方式无效")
			}
		}
		if body.ReferenceAssetIDs != nil || body.AppearanceSelections != nil || body.ReferenceMode != "" {
			automatic := body.ReferenceMode == "auto" || body.ReferenceMode == "detect"
			refs := s.ReferenceAssetIDs
			if body.ReferenceAssetIDs != nil && !automatic {
				refs = body.ReferenceAssetIDs
			}
			if automatic {
				refs = nil
			}
			for _, id := range refs {
				if _, err := assetOf(p, id); err != nil {
					return apperr.New("镜头参考资产无效")
				}
			}
			ids := map[string]bool{}
			for _, id := range refs {
				ids[id] = true
			}
			if len(ids) == 0 {
				for _, id := range s.AssetIDs {
					ids[id] = true
				}
			}
			sel := s.AppearanceSelections
			if body.AppearanceSelections != nil {
				sel = body.AppearanceSelections
			} else {
				filtered := map[string]string{}
				for id, v := range s.AppearanceSelections {
					if ids[id] {
						filtered[id] = v
					}
				}
				sel = filtered
			}
			for id := range sel {
				if !ids[id] {
					return apperr.New("镜头造型引用无效")
				}
			}
			if automatic {
				s.ReferenceAssetIDs = nil
			} else {
				s.ReferenceAssetIDs = refs
			}
			s.AppearanceSelections = sel
		}
		if body.Generation != nil {
			gen, err := normalizeVideoSettings(body.Generation, h.cfg())
			if err != nil {
				return err
			}
			s.Generation = gen
		}
		if body.Narration != nil {
			nar, err := normalizeNarration(body.Narration)
			if err != nil {
				return err
			}
			s.Narration = nar
		}
		if body.SceneViews != nil {
			s.SceneViews = canonicalSceneViews(body.SceneViews)
		}
		if hasSceneCell {
			cell, err := resolveShotSceneCell(p, s.SceneCell, body.SceneCell)
			if err != nil {
				return err
			}
			s.SceneCell = cell
		}
		if body.Staging != nil {
			if body.KeepPromptOverride && stagingKeys["entries"] {
				provider.ResizeStagingDomain(s.Staging, s.Duration, s.Duration)
			}
			if err := applyStagingPatch(s, body.Staging, stagingKeys); err != nil {
				return err
			}
			if err := validateStagingAssets(p, s.Staging); err != nil {
				return err
			}
		}
		provider.ResizeStagingDomain(s.Staging, s.Duration, s.Duration)
		for _, field := range []string{"image", "lastFrame"} {
			if v, ok := raw[field]; ok {
				if string(v) == "null" {
					if field == "image" {
						s.Image = ""
					} else {
						s.LastFrame = ""
					}
				} else {
					var sv string
					if err := json.Unmarshal(v, &sv); err != nil {
						return apperr.New("图片地址无效")
					}
					if field == "image" {
						s.Image = sv
					} else {
						s.LastFrame = sv
					}
				}
			}
		}
		if body.SelectImage != nil {
			idx := *body.SelectImage
			if idx < 0 || idx >= len(s.ImageVersions) {
				return apperr.New("图片版本不存在")
			}
			s.Image = s.ImageVersions[idx].URL
		}
		if body.SelectVideo != nil {
			idx := *body.SelectVideo
			if idx < 0 || idx >= len(s.VideoVersions) {
				return apperr.New("视频版本不存在")
			}
			v := s.VideoVersions[idx]
			s.Video = v.URL
			s.GeneratedLastFrame = strOf(v.Meta) // lastFrame 存于 Meta 的场景由前端保证
			s.SourceStart = 0
			if m, ok := v.Meta.(map[string]any); ok {
				s.GeneratedLastFrame = strOf(m["lastFrame"])
				s.SourceStart = numOr(m["sourceStart"], 0)
			}
		}
		if body.Video != nil {
			s.Video = *body.Video
			s.SourceStart = 0
			s.GeneratedLastFrame = ""
		}
		// 用户直接改镜头字段时，旧的整段提示词覆盖必须失效：
		// 否则他改完台词/画面，展示和生成仍读 direction.promptOverride 的旧稿，
		// 表现就是「表单改了，卡片和视频提示词都没变」。
		// 段内提示词是共用的，所以按当前分段把所有镜头的覆盖一起清掉，
		// 下一次打开分段提示词会按新镜头字段重新拼。
		if !body.KeepPromptOverride &&
			(body.Description != nil || body.Dialogue != nil || body.Camera != nil ||
				body.Duration != nil || body.Staging != nil || body.Direction != nil) {
			clearSegmentPromptOverride(e, shotID)
		}
		if needInvalidate {
			invalidateEpisode(e)
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func applyShotTextFields(s *domain.Shot, description, dialogue, camera *string) error {
	for _, field := range []struct {
		value, target *string
		name          string
		max           int
		required      bool
	}{
		{description, &s.Description, "description", 4000, true},
		{dialogue, &s.Dialogue, "dialogue", 1000, false},
		{camera, &s.Camera, "camera", 100, true},
	} {
		if field.value == nil {
			continue
		}
		text, err := apperr.Text(*field.value, field.name, field.max, field.required)
		if err != nil {
			return err
		}
		*field.target = text
	}
	return nil
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// clearSegmentPromptOverride 清掉本镜所属分段内所有镜头的整段提示词覆盖。
//
// 分段提示词是「按当时镜头字段拼出来的快照」。用户后来又改镜头字段时，
// 这份快照就过期了；继续优先读它会盖住新值（卡片、生成请求都不同步）。
// 这里不是删用户数据：清掉后下一次打开「分段提示词」会按最新镜头字段重新拼接。
func clearSegmentPromptOverride(e *domain.Episode, shotID string) {
	var em map[string]any
	if err := json.Unmarshal(mustMarshal(e), &em); err != nil {
		return
	}
	segmentID := worker.SegmentIDForShot(em, shotID)
	ids := worker.SegmentShotIDs(em, segmentID)
	if len(ids) == 0 {
		ids = []string{shotID}
	}
	for _, id := range ids {
		s, err := shotOf(e, id)
		if err != nil || s.Direction == nil {
			continue
		}
		delete(s.Direction, provider.PromptOverrideKey)
	}
}

// applyStagingPatch 把一次 PATCH 的 staging 增量合并进镜头，返回是否改动了数据。
//
// 抽成独立函数（而不是留在 Patch 的闭包里）是为了能单测：
// entries / speech 被误清空这类事故只在「正确场景」以外发生，
// 想稳定复现就必须能直接喂一份 staging 进去，不必起 MySQL。
//
// keys 是请求体里 staging 这个对象**显式出现过**的字段名集合。
// 语义是「带了哪个键就覆盖哪个键」，漏传的键一律保留原值：
//
//		只发 {timeOfDay}             → 只改时段，时间轴、台词、灯光全部原样
//		发 {entries:[]}              → 明确要清空时间轴（这才是清空）
//		发 {}（staging: {}）          → 全空且没有任何键 → 按旧语义清掉整份出场安排
//
//	  - 为什么必须有 keys，而不能靠零值判断：domain.Staging 的零值就是 "",
//	    0, nil。用户把时段清空成 "" 与「根本没提这个字段」在结构体里长得一样，
//	    只用零值判断的话，改灯光会顺手把时段抹掉。
func applyStagingPatch(s *domain.Shot, in *domain.Staging, keys map[string]bool) error {
	if in == nil {
		return nil
	}
	// 显式清空整份出场安排：请求里 staging 是空对象，一个键都没出现。
	//
	// 这里**只能用 keys 判断，不能用零值判断**。踩过两次同一类坑：
	//   {staging:{entries:[]}}   想清空时间轴 → 零值判断会连 timeOfDay 一起抹掉
	//   {staging:{timeOfDay:""}} 想抹掉时段   → 零值判断会连整份 staging 删掉
	// 两个请求的「内容字段」看起来都全空，只有 keys 能区分意图。
	if len(keys) == 0 && in.Source == "" && in.Text == "" && len(in.Entries) == 0 && len(in.Speech) == 0 {
		s.Staging = nil
		return nil
	}

	st := domain.Staging{}
	if s.Staging != nil {
		st = *s.Staging
	}
	if keys["timeOfDay"] {
		v, err := apperr.Text(in.TimeOfDay, "剧情时段", 60, false)
		if err != nil {
			return err
		}
		st.TimeOfDay = v
	}
	if keys["lighting"] {
		v, err := apperr.Text(in.Lighting, "灯光", 200, false)
		if err != nil {
			return err
		}
		st.Lighting = v
	}
	if keys["duration"] {
		st.Duration = in.Duration
	}
	if keys["source"] {
		st.Source = in.Source
	}
	if keys["text"] {
		st.Text = in.Text
	}
	if keys["entries"] {
		for i := range in.Entries {
			entry := &in.Entries[i]
			for _, coord := range []*float64{entry.X, entry.Y, entry.CameraX, entry.CameraY} {
				if coord != nil && (math.IsNaN(*coord) || *coord < 0 || *coord > 100) {
					return apperr.New("人物落脚点坐标无效，请重新放置")
				}
			}
			text, err := apperr.Text(entry.PlacementNote, "落脚点说明", 100, false)
			if err != nil {
				return err
			}
			entry.PlacementNote = strings.Join(strings.Fields(text), " ")
		}
		st.Entries = in.Entries
	}
	if keys["speech"] {
		st.Speech = in.Speech
	}
	s.Staging = &st
	return nil
}

func validateStagingAssets(p *domain.Project, staging *domain.Staging) error {
	if staging != nil {
		for _, entry := range staging.Entries {
			if _, err := assetOf(p, entry.AssetID); err != nil {
				return apperr.New("出场安排引用的资产不存在")
			}
			for _, path := range [][]domain.StagingPathPoint{entry.Path, entry.CameraPath} {
				if len(path) == 0 {
					continue
				}
				if len(path) < 2 || len(path) > 40 {
					return apperr.New("人物走位至少需要起点和终点，且最多 40 个路径点")
				}
				previous := math.Inf(-1)
				for _, point := range path {
					if math.IsNaN(point.X) || math.IsInf(point.X, 0) || point.X < 0 || point.X > 100 ||
						math.IsNaN(point.Y) || math.IsInf(point.Y, 0) || point.Y < 0 || point.Y > 100 ||
						math.IsNaN(point.Time) || math.IsInf(point.Time, 0) || point.Time <= previous {
						return apperr.New("人物走位路径坐标或时间无效，请重新绘制")
					}
					previous = point.Time
				}
			}
		}
	}
	return nil
}

// ---------- GET /projects/:id/episodes/:eid/shot-prompts ----------
//
// 镜头卡片要能展开看**真正发给视频模型的那段提示词**。
//
// 之前前端只显示 shot.description（一句话），用户根本看不到后端拼出来的
// 子镜头时间轴、场景锚定、逐秒出场、参考图约束、对白完整性提示 ——
// 于是「视频和参考图不一样」时无从核对，只能靠猜。
//
// 这里的 prompt 必须来自生成时的同一条路径：
//   worker.SegmentTargetForPrompt（分段合成 target，与 executeVideo 共用切段算法）
//   -> provider.VideoPromptForShot（与 videoRequest 共用同一个提示词出口）
// 任何一处另写一份拼装，预览就会变成「看起来对、生成不对」。

type shotPromptsResp struct {
	Shots    []shotPromptItem    `json:"shots"`
	Segments []segmentPromptItem `json:"segments"`
	Warnings []string            `json:"warnings,omitempty"`
}

type shotPromptItem struct {
	ID        string  `json:"id"`
	SegmentID string  `json:"segmentId"`
	Index     int     `json:"index"`
	Duration  float64 `json:"duration"`
	// Prompt 是该镜头生成视频时实际使用的提示词；同段镜头共用一份（分段视频）。
	Prompt string `json:"prompt"`
	// Scope 为 segment 表示「这一段整体生成一条视频」，shot 表示单镜头生成。
	Scope string `json:"scope"`
	// SegmentLabel 例如「第 5 段（镜头 12–14）」，前端拿来分组显示。
	SegmentLabel string `json:"segmentLabel,omitempty"`
	// 分段的参考素材统一由对应段返回。
	Reference []provider.VideoPromptReference `json:"reference,omitempty"`
}

type segmentPromptItem struct {
	ID       string   `json:"id"`
	ShotIDs  []string `json:"shotIds"`
	Duration float64  `json:"duration"`
	Prompt   string   `json:"prompt"`
	// Overridden 表示这一段使用过「保存修改」写入的 direction.promptOverride。
	// 前端据此在镜头卡片上标「已手改」，用户找得到自己改过的那一段。
	Overridden bool `json:"overridden,omitempty"`
	// Stale 表示手改稿已经和当前子镜头数量 / 参考图顺序脱节。
	// 此时 Prompt 返回的是自动重算稿（生成也会用自动稿），前端应提示用户。
	Stale bool `json:"stale,omitempty"`
	// Label 由镜头序号算出来，前端分组标题直接用（别在前端再算一遍）。
	Label     string                          `json:"label,omitempty"`
	Reference []provider.VideoPromptReference `json:"reference,omitempty"`
	Error     string                          `json:"error,omitempty"`
}

func (h *ShotHandler) Prompts(c *gin.Context) {
	owner := middleware.UserID(c)
	p, err := h.repo.GetOwned(c.Param("id"), owner)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	episodeID := c.Param("eid")
	if _, err := episodeOf(p, episodeID); err != nil {
		apperr.Fail(c, err)
		return
	}

	// 提示词代码全程读 map（assets / ratio / style / language 等），
	// 用与落库完全一致的 json tag 转一次，避免手写字段名漂移。
	var project map[string]any
	if err := json.Unmarshal(mustMarshal(p), &project); err != nil {
		apperr.Fail(c, apperr.New("项目数据读取失败"))
		return
	}
	episode := worker.FindEpisodeForPrompt(project, episodeID)
	if episode == nil {
		apperr.Fail(c, apperr.NotFound("分集不存在"))
		return
	}

	c.JSON(http.StatusOK, buildShotPrompts(project, episode, h.cfg()))
}

func buildShotPrompts(project, episode map[string]any, cfg *provider.Config) shotPromptsResp {
	resp := shotPromptsResp{Shots: []shotPromptItem{}, Segments: []segmentPromptItem{}}

	// 段提示词只算一次：同一段里所有镜头共用一条视频、一份提示词。
	segPrompt := map[string]segmentPromptItem{}
	segIndex := 0
	shots, _ := episode["shots"].([]any)
	for i, rawShot := range shots {
		sm, ok := rawShot.(map[string]any)
		if !ok {
			continue
		}
		shotID, _ := sm["id"].(string)
		if shotID == "" {
			continue
		}
		segmentID := worker.SegmentIDForShot(episode, shotID)
		scope := "shot"
		label := ""
		prompt := ""
		var singleRefs []provider.VideoPromptReference

		if segmentID != "" {
			scope = "segment"
			item, seen := segPrompt[segmentID]
			if !seen {
				segIndex++
				item = segmentPromptItem{
					ID:      segmentID,
					ShotIDs: worker.SegmentShotIDs(episode, segmentID),
				}
				target, _ := worker.SegmentTargetForPrompt(project, episode, segmentID, segmentID, cfg)
				if target == nil {
					item.Error = "分段不存在或起始镜头不一致"
				} else {
					item.Duration = numOr(target["duration"], 0)
					item.Overridden = provider.PromptOverride(target) != ""
					if preview, perr := provider.VideoPromptForShot(project, target, cfg); perr != nil {
						// 预览不该因为「参考资产无效」这类问题整集 500：
						// 把错误随该段返回，前端就地显示，其它段照常可看。
						item.Error = perr.Error()
					} else {
						item.Prompt = preview.Text
						item.Reference = preview.References
						item.Stale = preview.Stale
					}
				}
				item.Label = fmtSegmentLabel(segIndex, item.ShotIDs, shots)
				segPrompt[segmentID] = item
			}
			prompt = item.Prompt
			label = item.Label
		} else {
			target, _ := worker.SegmentTargetForPrompt(project, episode, shotID, "", cfg)
			preview, perr := provider.VideoPromptForShot(project, target, cfg)
			if perr == nil {
				prompt = preview.Text
				singleRefs = preview.References
			} else {
				resp.Warnings = append(resp.Warnings, "镜头 "+shotID+"："+perr.Error())
			}
		}

		resp.Shots = append(resp.Shots, shotPromptItem{
			ID: shotID, SegmentID: segmentID, Index: i + 1,
			Duration: numOr(sm["duration"], 0), Prompt: prompt,
			Scope: scope, SegmentLabel: label, Reference: singleRefs,
		})
	}

	for _, id := range orderedSegmentIDs(resp.Shots) {
		resp.Segments = append(resp.Segments, segPrompt[id])
	}
	return resp
}

// ---------- PATCH /projects/:id/episodes/:eid/segment-prompts ----------
//
// 工作台的「分段提示词」是**可改的**：用户看到自动拼出来的整段提示词，
// 觉得哪句不对就自己改，改完这一段生成视频就发他改的这份。
//
// 存哪儿：段内每个镜头的 direction.promptOverride（见 provider.PromptOverrideKey）。
//   - 为什么不用 shot 顶层字段：项目 JSON 过 domain.Shot 这个强类型结构体，
//     没声明的字段会被静默丢掉，改完一刷新就没了；direction 是 open 结构。
//   - 为什么写段内**每个**镜头：分段生成读的是段首镜（workerSegmentTarget =
//     cloneMap(段首镜)），只写首镜也能生效；但用户随时可能调整分段划分，
//     把改动留在段内所有镜头上，重新切段时不至于只剩第一镜有。
//   - 空字符串 = 清除覆盖，恢复自动拼接（前端「还原为自动」用它）。
type segmentPromptChange struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt"`
}

type segmentPromptsReq struct {
	Revision int64 `json:"revision"`
	// PositionsOnly 由站位草图使用：提示词只改了「位置：…」，
	// 不要再用 syncShotFromPrompt 把整段镜头字段/资产引用重新解析一遍。
	PositionsOnly bool                  `json:"positionsOnly"`
	Segments      []segmentPromptChange `json:"segments"`
}

// promptOverrideMax 与 provider 的 5000 字上限对齐：提示词超过 5000 字，
// 方舟请求会被直接拒绝，不如在保存时就拦住并告诉他。
const promptOverrideMax = 5000

// promptFieldValue 从整段提示词里取「键：值」行。
// 只认行首（允许前导空格 / 列表符号），避免把台词或描述里的「时间：」误读。
func promptFieldValue(text string, keys ...string) string {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimLeft(raw, "-*• \t\u3000"))
		for _, key := range keys {
			for _, sep := range []string{"：", ":"} {
				prefix := key + sep
				if strings.HasPrefix(line, prefix) {
					v := strings.TrimSpace(strings.TrimPrefix(line, prefix))
					v = strings.TrimRight(v, "。.；;，,")
					if v != "" {
						return v
					}
				}
			}
		}
	}
	return ""
}

type promptSectionStaging struct {
	timeOfDay   string
	lighting    string
	camera      string
	scene       string
	description string
	dialogue    string
	duration    float64
	start       float64
	entries     []domain.StagingEntry
	speech      []domain.StagingCue
}

// 分段提示词里每个子镜头的标题行：「子镜头1，片段内0–4秒…」。
var (
	subShotHeadingRe = regexp.MustCompile(`^\s*子镜头\s*\d+`)
	subShotRangeRe   = regexp.MustCompile(`片段内\s*([0-9]+(?:\.[0-9]+)?)\s*[–\-~]\s*([0-9]+(?:\.[0-9]+)?)\s*秒`)
	subShotCameraRe  = regexp.MustCompile(`景别与运镜[：:]\s*([^。\n]+)`)
	promptSpeechRe   = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)\s*[–\-~]\s*([0-9]+(?:\.[0-9]+)?)\s*秒[，,]\s*(.*?)[“"](.+?)[”"]`)
	promptEntryRe    = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)\s*[–\-~]\s*([0-9]+(?:\.[0-9]+)?)\s*秒[，,]\s*(.+?)[，,]\s*位置[：:]\s*(.*?)[；;]\s*动作/用途[：:]\s*(.*?)。?\s*$`)
	parenthesisRe    = regexp.MustCompile(`（[^）]*）|\([^)]*\)`)
)

func promptSectionStagingOf(p *domain.Project, body string) promptSectionStaging {
	timeOfDay := promptFieldValue(body, "剧情时段")
	if timeOfDay == "" {
		// 兼容旧写法「时间：白天，水晶吊灯…」：只取第一个逗号前的时段，
		// 不把灯光一起塞进 timeOfDay。
		timeOfDay = promptFieldValue(body, "时间")
		if i := strings.IndexAny(timeOfDay, "，,；;"); i > 0 {
			timeOfDay = strings.TrimSpace(timeOfDay[:i])
		}
	}
	scene := promptFieldValue(body, "场景")
	if fields := strings.FieldsFunc(scene, func(r rune) bool {
		return r == '（' || r == '(' || r == '；' || r == ';'
	}); len(fields) > 0 {
		scene = strings.TrimSpace(fields[0])
	}
	sec := promptSectionStaging{
		timeOfDay:   timeOfDay,
		lighting:    promptFieldValue(body, "灯光", "光线"),
		scene:       scene,
		description: promptFieldValue(body, "画面"),
	}
	heading := ""
	for _, line := range strings.Split(body, "\n") {
		if subShotHeadingRe.MatchString(line) {
			heading = line
			break
		}
	}
	if heading != "" {
		if m := subShotCameraRe.FindStringSubmatch(heading); len(m) > 1 {
			sec.camera = strings.TrimSpace(m[1])
		}
		if m := subShotRangeRe.FindStringSubmatch(heading); len(m) > 2 {
			start, _ := strconv.ParseFloat(m[1], 64)
			end, _ := strconv.ParseFloat(m[2], 64)
			sec.start = start
			if end > start {
				sec.duration = end - start
			}
		}
	}
	sec.entries, sec.speech, sec.dialogue = parsePromptEntriesAndSpeech(p, body, sec.start)
	return sec
}

// parsePromptEntriesAndSpeech 从子镜头的逐秒行里解析：
//
//	0–7秒，旁白（画外音）：“台词”                 -> 台词/旁白
//	8–13秒，周明轩（参考图2）画内说话：“台词”       -> 台词
//	0–7秒，林晚 · 造型（参考图1），位置：…；动作/用途：… -> 出场条目
//
// 只解析能稳定识别的行；识别不到的保持库里原值，避免把用户手写的镜头稿清空。
func parsePromptEntriesAndSpeech(p *domain.Project, body string, sectionStart float64) ([]domain.StagingEntry, []domain.StagingCue, string) {
	var entries []domain.StagingEntry
	var speech []domain.StagingCue
	var dialogue []string
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := promptSpeechRe.FindStringSubmatch(line); len(m) > 4 {
			start, _ := strconv.ParseFloat(m[1], 64)
			end, _ := strconv.ParseFloat(m[2], 64)
			before := strings.TrimSpace(m[3])
			text := strings.TrimSpace(m[4])
			speaker, mode := promptSpeechSpeaker(before)
			if text == "" {
				continue
			}
			if speaker != "" {
				dialogue = append(dialogue, speaker+"："+text)
			} else {
				dialogue = append(dialogue, text)
			}
			cue := domain.StagingCue{
				SpeakerID: promptAssetIDByName(p, speaker, "character"),
				Speaker:   speaker,
				Mode:      mode,
				Start:     math.Max(0, start-sectionStart),
				End:       math.Max(0, end-sectionStart),
				Text:      text,
			}
			speech = append(speech, cue)
			continue
		}
		if m := promptEntryRe.FindStringSubmatch(line); len(m) > 5 {
			if strings.Contains(line, "旁白") || strings.ContainsAny(line, "“”") {
				continue
			}
			name := strings.TrimSpace(m[3])
			if i := strings.Index(name, "（参考图"); i > 0 {
				name = strings.TrimSpace(name[:i])
			}
			if i := strings.Index(name, "(参考图"); i > 0 {
				name = strings.TrimSpace(name[:i])
			}
			if i := strings.IndexAny(name, "·・"); i > 0 {
				name = strings.TrimSpace(name[:i])
			}
			assetID := promptAssetIDByName(p, name, "")
			if assetID == "" {
				continue
			}
			start, _ := strconv.ParseFloat(m[1], 64)
			end, _ := strconv.ParseFloat(m[2], 64)
			action, _, _ := strings.Cut(m[5], "；"+provider.StagingRoutePrefix)
			entries = append(entries, domain.StagingEntry{
				AssetID:  assetID,
				Start:    math.Max(0, start-sectionStart),
				End:      math.Max(0, end-sectionStart),
				Position: strings.TrimSpace(m[4]),
				Action:   strings.TrimSpace(action),
			})
		}
	}
	if len(dialogue) == 0 {
		// 没有逐句台词行时退回「本镜台词全文」；它没有说话人，原样写进 dialogue。
		if i := strings.Index(body, "本镜台词全文"); i >= 0 {
			rest := body[i:]
			if a := strings.IndexAny(rest, "「“"); a >= 0 {
				rest = rest[a+len("「"):]
				if b := strings.IndexAny(rest, "」”"); b >= 0 {
					if text := strings.TrimSpace(rest[:b]); text != "" {
						dialogue = append(dialogue, text)
					}
				}
			}
		}
	}
	return entries, speech, strings.Join(dialogue, "\n")
}

func promptSpeechSpeaker(before string) (string, string) {
	mode := "onscreen"
	if strings.Contains(before, "旁白") {
		mode = "narration"
	}
	if i := strings.Index(before, "画内说话"); i >= 0 {
		before = before[:i]
	} else if i := strings.Index(before, "画外音"); i >= 0 {
		mode = "offscreen"
		before = before[:i]
	}
	before = parenthesisRe.ReplaceAllString(before, "")
	before = strings.TrimSpace(strings.TrimRight(before, "：: "))
	if i := strings.IndexAny(before, "·・"); i > 0 {
		before = strings.TrimSpace(before[:i])
	}
	if strings.Contains(before, "旁白") {
		return "旁白", "narration"
	}
	return before, mode
}

func promptAssetIDByName(p *domain.Project, name, kind string) string {
	name = strings.TrimSpace(name)
	if p == nil || name == "" {
		return ""
	}
	for _, a := range p.Assets {
		if a.Archived || (kind != "" && a.Kind != kind) || a.Kind == "voice" {
			continue
		}
		if a.Name == name {
			return a.ID
		}
	}
	for _, a := range p.Assets {
		if a.Archived || (kind != "" && a.Kind != kind) || a.Kind == "voice" {
			continue
		}
		if strings.Contains(name, a.Name) || strings.Contains(a.Name, name) {
			return a.ID
		}
	}
	return ""
}

// splitPromptStagingSections 按「子镜头N」把整段提示词切成 N 段。
// 没有子镜头标题时返回「整段」一个 section，旧数据/单镜提示词照旧处理。
func splitPromptStagingSections(p *domain.Project, text string) []promptSectionStaging {
	lines := strings.Split(text, "\n")
	var sections []promptSectionStaging
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			sections = append(sections, promptSectionStagingOf(p, strings.Join(buf, "\n")))
			buf = nil
		}
	}
	started := false
	for _, line := range lines {
		if subShotHeadingRe.MatchString(line) {
			flush()
			started = true
			buf = append(buf, line)
			continue
		}
		if started {
			buf = append(buf, line)
		}
	}
	flush()
	if len(sections) == 0 {
		return []promptSectionStaging{promptSectionStagingOf(p, text)}
	}
	return sections
}

// syncShotFromPrompt 把整段提示词里能稳定识别的字段写回 shot：
//
//	剧情时段 / 灯光          -> staging.timeOfDay / lighting
//	景别与运镜                -> camera
//	片段内X–Y秒               -> duration
//	画面：…                   -> description
//	逐句台词 / 旁白           -> dialogue + staging.speech
//	逐秒出场行                -> staging.entries
//	场景：…                   -> 匹配到的场景资产写进 assetIds
//
// 这是用户 2026-11-26 明确要求：「是这里面全部都要同步啊」。
// 以前只同步时段/灯光，所以提示词里台词加了数字，镜头卡片的声音行还是旧稿。
func syncShotFromPrompt(p *domain.Project, s *domain.Shot, text string, shotIndex int) {
	sections := splitPromptStagingSections(p, text)
	if len(sections) == 0 {
		return
	}
	if shotIndex < 0 {
		shotIndex = 0
	}
	// 没有对应子镜头段落时**不要**拿 sections[0] 顶上。
	// 旧实现会把第一段的时间轴/出场安排复制到段内所有多出来的镜头上，
	// 用户看到的就是「每个分段的占用草图资产都一样、第三镜和第一镜同站位」。
	if shotIndex >= len(sections) {
		return
	}
	pick := sections[shotIndex]
	if pick.timeOfDay == "" {
		pick.timeOfDay = sections[0].timeOfDay
	}
	if pick.lighting == "" {
		pick.lighting = sections[0].lighting
	}
	if pick.camera != "" {
		s.Camera = pick.camera
	}
	if pick.duration > 0 && pick.duration != s.Duration {
		provider.ResizeStagingDomain(s.Staging, s.Duration, pick.duration)
		s.Duration = pick.duration
	}
	if pick.description != "" {
		s.Description = pick.description
	}
	if pick.dialogue != "" {
		s.Dialogue = pick.dialogue
	}
	if s.Staging == nil {
		s.Staging = &domain.Staging{}
	}
	if pick.timeOfDay != "" {
		s.Staging.TimeOfDay = pick.timeOfDay
	}
	if pick.lighting != "" {
		s.Staging.Lighting = pick.lighting
	}
	if pick.duration > 0 {
		s.Staging.Duration = pick.duration
	}
	if len(pick.entries) > 0 {
		// 分段提示词里不写 x/y；如果提示词里的位置文字没变，就把草图坐标
		// 从旧 entries 带回来，避免用户保存一次提示词就把拖动结果冲掉。
		old := make(map[string]domain.StagingEntry, len(s.Staging.Entries))
		for _, entry := range s.Staging.Entries {
			old[entry.AssetID] = entry
		}
		for i := range pick.entries {
			if prev, ok := old[pick.entries[i].AssetID]; ok &&
				strings.TrimSpace(prev.Position) == strings.TrimSpace(pick.entries[i].Position) {
				pick.entries[i].X = prev.X
				pick.entries[i].Y = prev.Y
				pick.entries[i].Path = prev.Path
				pick.entries[i].PlacementNote = prev.PlacementNote
			}
		}
		s.Staging.Entries = pick.entries
	}
	if len(pick.speech) > 0 {
		s.Staging.Speech = pick.speech
	}
	provider.ResizeStagingDomain(s.Staging, s.Duration, s.Duration)
	// 场景名匹配到项目场景资产时，把它补进本镜 assetIds：卡片场景行、
	// 生成时的 selectedReferences() 都会立刻用这一张。
	if pick.scene != "" {
		if id := promptAssetIDByName(p, pick.scene, "scene"); id != "" {
			found := false
			for _, existing := range s.AssetIDs {
				if existing == id {
					found = true
					break
				}
			}
			if !found {
				s.AssetIDs = append(s.AssetIDs, id)
			}
		}
	}
}

func (h *ShotHandler) PatchSegmentPrompts(c *gin.Context) {
	var body segmentPromptsReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if len(body.Segments) == 0 {
		apperr.Fail(c, apperr.New("没有要保存的提示词"))
		return
	}
	episodeID := c.Param("eid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		return applySegmentPrompts(p, e, body)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func applySegmentPrompts(p *domain.Project, e *domain.Episode, body segmentPromptsReq) error {
	// 切段算法必须与生成/预览共用同一条实现（worker.workerSegmentLayout）。
	// 这里先按落库的 JSON 转成 map 再取段内镜头，而不是自己遍历 VideoSegments ——
	// 用户没手动切过段时 VideoSegments 是空的、分段由时长自动算出，
	// 自己遍历会「找不到这个分段」，界面上的保存就永远失败。
	var em map[string]any
	if err := json.Unmarshal(mustMarshal(e), &em); err != nil {
		return apperr.New("分集数据读取失败")
	}
	for _, seg := range body.Segments {
		id := strings.TrimSpace(seg.ID)
		if id == "" {
			continue
		}
		text, terr := apperr.Text(seg.Prompt, "提示词", promptOverrideMax, false)
		if terr != nil {
			return terr
		}
		ids := worker.SegmentShotIDs(em, id)
		if len(ids) == 0 {
			// 不在任何分段里：这个 id 是镜头 id（单镜生成 scope=shot）。
			if _, serr := shotOf(e, id); serr != nil {
				return apperr.New("分段不存在或已变更，请刷新后重试")
			}
			ids = []string{id}
		}
		for i, sid := range ids {
			s, serr := shotOf(e, sid)
			if serr != nil {
				continue
			}
			if s.Direction == nil {
				s.Direction = map[string]any{}
			}
			if text == "" {
				delete(s.Direction, provider.PromptOverrideKey)
				continue
			}
			s.Direction[provider.PromptOverrideKey] = text
			// 站位草图只改位置行，不重解析镜头字段：否则会把 staging 里的
			// x/y 坐标冲掉，还可能因为场景资产补进 assetIds 而重排参考图编号。
			if body.PositionsOnly {
				continue
			}
			// 用户改的是整段提示词，但镜头卡片读的是 shot 字段：时段/灯光、
			// 景别、画面、台词、出场行都要按子镜头序号回写，否则会出现
			// 「提示词里台词加了数字，卡片的声音行还是旧稿」。
			syncShotFromPrompt(p, s, text, i)
		}
	}
	return nil
}

func (h *ShotHandler) ReplacePromptText(c *gin.Context) {
	var body struct {
		Revision  int64  `json:"revision"`
		EpisodeID string `json:"episodeId"`
		Find      string `json:"find"`
		Replace   string `json:"replace"`
	}
	if c.ShouldBindJSON(&body) != nil || body.Revision <= 0 || strings.TrimSpace(body.Find) == "" || body.Find == body.Replace ||
		utf8.RuneCountInString(body.Find) > promptOverrideMax || utf8.RuneCountInString(body.Replace) > promptOverrideMax {
		apperr.Fail(c, apperr.New("请填写有效的查找文字和替换内容"))
		return
	}
	count, prompts := 0, 0
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		if body.EpisodeID != "" {
			if _, err := episodeOf(p, body.EpisodeID); err != nil {
				return err
			}
		}
		var project map[string]any
		if err := json.Unmarshal(mustMarshal(p), &project); err != nil {
			return err
		}
		cfg := h.cfg()
		for i := range p.Episodes {
			e := &p.Episodes[i]
			if len(e.Shots) == 0 || (body.EpisodeID != "" && e.ID != body.EpisodeID) {
				continue
			}
			preview := buildShotPrompts(project, worker.FindEpisodeForPrompt(project, e.ID), cfg)
			var changes []segmentPromptChange
			add := func(id, text string) error {
				n := strings.Count(text, body.Find)
				if n == 0 {
					return nil
				}
				next := strings.ReplaceAll(text, body.Find, body.Replace)
				if strings.TrimSpace(next) == "" {
					return apperr.New("替换后不能将整段提示词清空；如需恢复自动稿，请使用「还原为自动」")
				}
				changes = append(changes, segmentPromptChange{ID: id, Prompt: next})
				count += n
				return nil
			}
			for _, seg := range preview.Segments {
				if err := add(seg.ID, seg.Prompt); err != nil {
					return err
				}
			}
			for _, shot := range preview.Shots {
				if shot.Scope == "shot" {
					if err := add(shot.ID, shot.Prompt); err != nil {
						return err
					}
				}
			}
			if len(changes) > 0 {
				if err := applySegmentPrompts(p, e, segmentPromptsReq{Segments: changes}); err != nil {
					return err
				}
				prompts += len(changes)
			}
		}
		if count == 0 {
			return apperr.New("在所选范围的可用提示词中没有找到完全相同的文字")
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"project": p, "matches": count, "prompts": prompts})
}

// orderedSegmentIDs 按镜头顺序去重取分段 id，保证 segments 数组顺序与画面一致。
func orderedSegmentIDs(items []shotPromptItem) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if it.SegmentID == "" || seen[it.SegmentID] {
			continue
		}
		seen[it.SegmentID] = true
		out = append(out, it.SegmentID)
	}
	return out
}

// fmtSegmentLabel 例：「第 5 段（镜头 12–14）」。单镜段显示「第 5 段（镜头 12）」。
func fmtSegmentLabel(ordinal int, shotIDs []string, allShots []any) string {
	if len(shotIDs) == 0 {
		return ""
	}
	indexOf := func(id string) int {
		for i, raw := range allShots {
			if sm, ok := raw.(map[string]any); ok && strOf(sm["id"]) == id {
				return i + 1
			}
		}
		return 0
	}
	first := indexOf(shotIDs[0])
	last := indexOf(shotIDs[len(shotIDs)-1])
	if first == 0 {
		return ""
	}
	if first == last {
		return "第 " + strconv.Itoa(ordinal) + " 段（镜头 " + strconv.Itoa(first) + "）"
	}
	return "第 " + strconv.Itoa(ordinal) + " 段（镜头 " + strconv.Itoa(first) + "–" + strconv.Itoa(last) + "）"
}

// promptRefsOf 返回这**一次请求**实际带上的参考图，编号与提示词里的「参考图N」严格对应。
//
// 注意：编号是**每个请求内部**的次序（referenceAssets 的返回顺序），
// 不是全剧/全集的全局编号。所以必须按段/按镜头各算一份，
// 汇总成全集唯一编号会让「参考图3」在提示词里指咖啡厅、在侧栏里指王浩。
var (
	mediaImageRe = mustCompile(`^/media/[a-f0-9-]{36}\.(png|jpg|webp)$`)
	mediaVideoRe = mustCompile(`^/media/[a-f0-9-]{36}\.(mp4)$`)
)

func (h *ShotHandler) mediaExists(url string) bool {
	return mediaFileExists(url)
}

// ---------- POST /projects/:id/episodes/:eid/shots/reorder ----------

type reorderReq struct {
	Revision int64    `json:"revision"`
	IDs      []string `json:"ids"`
}

func (h *ShotHandler) Reorder(c *gin.Context) {
	var body reorderReq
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
		return reorderEpisodeShots(e, body.IDs)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func reorderEpisodeShots(e *domain.Episode, ids []string) error {
	if len(ids) != len(e.Shots) || len(unique(ids)) != len(ids) {
		return apperr.New("镜头顺序无效")
	}
	byID := make(map[string]domain.Shot, len(e.Shots))
	for _, shot := range e.Shots {
		byID[shot.ID] = shot
	}
	ordered := make([]domain.Shot, 0, len(ids))
	for _, id := range ids {
		shot, ok := byID[id]
		if !ok {
			return apperr.New("镜头顺序无效")
		}
		ordered = append(ordered, shot)
	}
	// Preserve each shot's segment membership when the new order is still contiguous.
	oldGroups := groupShotIDs(e.Shots, e.VideoSegments)
	e.Shots = ordered
	e.VideoSegments = regroupAfterReorder(oldGroups, ids)
	invalidateEpisode(e)
	return nil
}

// ---------- POST /projects/:id/episodes/:eid/shots/:sid/capture ----------

type captureReq struct {
	Revision int64   `json:"revision"`
	Kind     string  `json:"kind"`
	Name     string  `json:"name"`
	At       float64 `json:"at"`
}

func (h *ShotHandler) Capture(c *gin.Context) {
	var body captureReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	owner := middleware.UserID(c)
	h.captureMu.Lock()
	if h.captureOwner == owner {
		h.captureMu.Unlock()
		apperr.Fail(c, apperr.WithStatus(429, "正在保存截帧，请稍后再试"))
		return
	}
	h.captureOwner = owner
	h.captureMu.Unlock()
	defer func() {
		h.captureMu.Lock()
		h.captureOwner = ""
		h.captureMu.Unlock()
	}()

	episodeID := c.Param("eid")
	shotID := c.Param("sid")
	// 先在当前版本上定位镜头，截帧成功后再在事务里落库
	current, err := h.repo.GetOwned(c.Param("id"), owner)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if body.Revision != current.Revision {
		apperr.Fail(c, apperr.WithStatus(409, "内容已更新，请刷新后重试"))
		return
	}
	e, err := episodeOf(current, episodeID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	shot, err := shotOf(e, shotID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	kind, err := apperr.Choice(orDefault(body.Kind, "image"), []string{"image", "scene", "prop"}, "资产类型")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	desc := shot.Description
	if r := []rune(desc); len(r) > 3000 {
		desc = string(r[:3000])
	}
	name, err := apperr.Text(orDefault(body.Name, "视频截帧"), "资产名称", 120, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if shot.Video == "" || !h.mediaExists(shot.Video) {
		apperr.Fail(c, apperr.NotFound("视频不存在"))
		return
	}
	if len(current.Assets) >= 200 {
		apperr.Fail(c, apperr.New("请选择图片资产类型，且本剧资产不超过 200 项"))
		return
	}

	if err := h.repo.RequireMedia(c.Request.Context(), owner, shot.Video); err != nil {
		apperr.Fail(c, err)
		return
	}
	frameURL, err := h.captureFrame(h.repo.TrackMedia(c.Request.Context(), owner), shot.Video, body.At)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	asset := domain.Asset{
		ID: newID(), Kind: kind, Name: name,
		Description: "视频截帧 · " + desc,
		Image:       frameURL, ImageLayout: "portrait",
		Source:   "capture",
		Versions: []domain.MediaRef{{URL: frameURL, Source: "capture"}},
	}
	asset.Capture = map[string]any{"video": shot.Video, "sourceTime": body.At}

	p, err := h.repo.UpdateOwned(c.Param("id"), owner, body.Revision, func(p *domain.Project) error {
		if len(p.Assets) >= 200 {
			return apperr.New("本剧资产不超过 200 项")
		}
		p.Assets = append(p.Assets, asset)
		return nil
	})
	if err != nil {
		_ = os.Remove(filepath.Join(h.mediaDir, frameURL[len("/media/"):]))
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"project": p, "assetId": asset.ID, "image": frameURL})
}

// captureFrame 用 ffmpeg 抓取指定时间点的帧。
func (h *ShotHandler) captureFrame(ctx context.Context, videoURL string, at float64) (string, error) {
	// MediaFile 会自动从云端回源（本地热缓存可能已清理）
	src, err := provider.MediaFile(videoURL, mediaDir)
	if err != nil {
		return "", err
	}
	name := newID() + ".png"
	dst := filepath.Join(mediaDir, name)
	atStr := strconv.FormatFloat(math.Max(0, at), 'f', 3, 64)
	cmd := exec.Command(h.ffmpeg, "-y", "-ss", atStr, "-i", src, "-frames:v", "1", dst)
	out, err := cmd.CombinedOutput()
	if err != nil || !mediaFileExists("/media/"+name) {
		_ = os.Remove(dst)
		return "", apperr.New("截帧失败，请确认视频文件有效")
	}
	_ = out
	// 截帧结果同样进 OSS；失败只记日志，不影响截帧本身成功。
	storage.Upload(ctx, dst, "/media/"+name, "image/png")
	return "/media/" + name, nil
}
