package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

// LibraryHandler 对齐原全局资产库路由：GET/POST /api/assets、organize、from-project。
type LibraryHandler struct {
	db       *gorm.DB
	projects *repo.ProjectRepo
	rt       *provider.Runtime
}

func NewLibraryHandler(db *gorm.DB, projects *repo.ProjectRepo, rt *provider.Runtime) *LibraryHandler {
	return &LibraryHandler{db: db, projects: projects, rt: rt}
}

// libraryAsset 全局库资产存储形态：asset JSON + folderId。
type libraryAsset struct {
	Asset    domain.Asset
	FolderID string
}

func (h *LibraryHandler) loadLibrary(ownerID string) ([]libraryAsset, error) {
	var rows []model.Library
	if err := h.db.Where("owner_id = ?", ownerID).Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]libraryAsset, 0, len(rows))
	for _, row := range rows {
		var a domain.Asset
		if json.Unmarshal([]byte(row.Data), &a) != nil {
			continue
		}
		out = append(out, libraryAsset{Asset: a})
	}
	// folderId 存在 asset_folders 关联表：一次批量查出来，避免每条资产一次查询（N+1）。
	if len(out) > 0 {
		ids := make([]string, 0, len(out))
		for i := range out {
			ids = append(ids, out[i].Asset.ID)
		}
		var afs []model.AssetFolder
		if err := h.db.Where("asset_id IN ?", ids).Find(&afs).Error; err == nil {
			folder := make(map[string]string, len(afs))
			for _, af := range afs {
				folder[af.AssetID] = af.FolderID
			}
			for i := range out {
				out[i].FolderID = folder[out[i].Asset.ID]
			}
		}
	}
	return out, nil
}

// List GET /api/assets —— 全局库 + 全部项目资产合并。
//
// 分页：limit（默认 60）/ offset。响应仍是数组（对齐原前端契约），
// 调用方用 `len(items) == limit` 判断是否还有下一页。
// 这样即使总资产上千条，首屏也只传一页、只渲染一页。
func (h *LibraryHandler) List(c *gin.Context) {
	userID := middleware.UserID(c)
	limit := clampQueryInt(c.Query("limit"), 60, 1, 200)
	offset := clampQueryInt(c.Query("offset"), 0, 0, 1<<20)
	lib, err := h.loadLibrary(userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(lib))
	for _, la := range lib {
		out = append(out, gin.H{
			"asset":        la.Asset,
			"folderId":     la.FolderID,
			"projectId":    nil,
			"projectTitle": "全局资产库",
		})
	}
	var rows []model.Project
	if err := h.db.Where("owner_id = ? AND archived = ?", userID, false).Order("updated_at DESC").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	// 项目资产的 folderId 一次批量取出，避免逐条查询。
	projectFolders := map[string]string{}
	{
		var afs []model.AssetFolder
		if err := h.db.Find(&afs).Error; err == nil {
			for _, af := range afs {
				projectFolders[af.AssetID] = af.FolderID
			}
		}
	}
	for _, row := range rows {
		p, err := h.projects.Get(row.ID)
		if err != nil {
			continue
		}
		for _, a := range p.Assets {
			out = append(out, gin.H{
				"asset":        a,
				"folderId":     projectFolders[a.ID],
				"projectId":    p.ID,
				"projectTitle": p.Title,
			})
		}
	}
	// 只切一页返回，排列顺序保持「全局库在前、项目资产按最近更新」。
	if offset >= len(out) {
		out = out[:0]
	} else {
		out = out[offset:]
		if len(out) > limit {
			out = out[:limit]
		}
	}
	c.JSON(http.StatusOK, out)
}

// Create POST /api/assets —— 新建全局库资产。
func (h *LibraryHandler) Create(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	asset, err := newAsset(raw)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	data, _ := json.Marshal(asset)
	row := model.Library{ID: asset.ID, OwnerID: middleware.UserID(c), Data: string(data), CreatedAt: time.Now()}
	if err := h.db.Create(&row).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"asset": asset, "folderId": "", "projectId": nil, "projectTitle": "全局资产库"})
}

// Patch PATCH /api/assets/:id —— 更新资产。
//
// GET /api/assets 返回的是「全局库 + 全部项目资产」的合并列表，所以同一个
// 按钮点下去，资产可能来自两张不同的表。这里先按全局库找，找不到再回落到
// 项目资产；只查全局库会让资产中心里所有项目资产（含演示项目自带的角色、
// 场景、道具）的改名/换图/归档/绑定音色全部 404「资产不存在」。
func (h *LibraryHandler) Patch(c *gin.Context) {
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	userID := middleware.UserID(c)
	assetID := c.Param("id")

	var row model.Library
	err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&row).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		apperr.Fail(c, err)
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		h.patchProjectAsset(c, userID, assetID, raw)
		return
	}

	var asset domain.Asset
	if err := json.Unmarshal([]byte(row.Data), &asset); err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := applyAssetPatch(&asset, raw); err != nil {
		apperr.Fail(c, err)
		return
	}
	data, _ := json.Marshal(asset)
	row.Data = string(data)
	row.UpdatedAt = time.Now()
	if err := h.db.Save(&row).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"asset": asset})
}

// SuggestProfile POST /api/assets/:id/profile-suggest
//
// 从「人物简介」识别性别/年龄/时代/阶层/职业/性格/标志，**只读不写**：
// 结果回给前端填进编辑表单，用户确认后走原来的 PATCH 落库。
//
// 为什么只读不写：这几项会原样进提示词。模型猜错（线上出现过「阶层：长沙」）
// 如果直接落库，用户既看不出哪一步错了，也不知道该改哪里。
// 识别不到的字段一律回空串，前端显示「未识别，点击填写」。
//
// 资产可能来自全局库，也可能是某个项目里的 —— 和 PATCH 一样两边都找。
func (h *LibraryHandler) SuggestProfile(c *gin.Context) {
	userID := middleware.UserID(c)
	assetID := c.Param("id")

	var asset *domain.Asset
	var row model.Library
	err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&row).Error
	switch {
	case err == nil:
		var lib domain.Asset
		if err := json.Unmarshal([]byte(row.Data), &lib); err != nil {
			apperr.Fail(c, apperr.New("资产数据损坏"))
			return
		}
		asset = &lib
	case errors.Is(err, gorm.ErrRecordNotFound):
		asset = h.projectAssetByID(userID, assetID)
		if asset == nil {
			apperr.Fail(c, apperr.NotFound("资产不存在"))
			return
		}
	default:
		apperr.Fail(c, err)
		return
	}

	if asset.Kind != "character" {
		apperr.Fail(c, apperr.New("仅角色可以识别资料"))
		return
	}
	cfg := h.rt.Get()
	if cfg == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "模型服务配置未就绪"))
		return
	}
	// 单个人物的小任务，超时给 90 秒：比整剧生成短，但慢通道也够用。
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	out, err := provider.SuggestAssetProfile(ctx, provider.HTTPClient, cfg, asset.Name, asset.Description, asset.VisualDescription)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"suggestion": out})
}

// projectAssetByID 在用户名下的项目里找一个资产（只读）。
// 与 patchProjectAsset 一样先用 data LIKE 缩小候选，再逐条精确比对。
func (h *LibraryHandler) projectAssetByID(userID, assetID string) *domain.Asset {
	var rows []model.Project
	if err := h.db.Where("owner_id = ? AND data LIKE ?", userID, "%"+assetID+"%").
		Select("id").Find(&rows).Error; err != nil {
		return nil
	}
	for _, r := range rows {
		p, err := h.projects.Get(r.ID)
		if err != nil {
			continue
		}
		for i := range p.Assets {
			if p.Assets[i].ID == assetID {
				return &p.Assets[i]
			}
		}
	}
	return nil
}

// patchProjectAsset 把 PATCH /api/assets/:id 落到项目内的资产上。
// 先用 data LIKE 缩小候选项目（资产 ID 是 32 位十六进制，不会误伤），再逐条
// 精确比对，避免把所有项目的完整 JSON 都解一遍。
func (h *LibraryHandler) patchProjectAsset(c *gin.Context, userID, assetID string, raw map[string]json.RawMessage) {
	var rows []model.Project
	if err := h.db.Where("owner_id = ? AND data LIKE ?", userID, "%"+assetID+"%").
		Select("id").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	projectID := ""
	for _, r := range rows {
		p, err := h.projects.Get(r.ID)
		if err != nil {
			continue
		}
		for _, a := range p.Assets {
			if a.ID == assetID {
				projectID = p.ID
				break
			}
		}
		if projectID != "" {
			break
		}
	}
	if projectID == "" {
		apperr.Fail(c, apperr.NotFound("资产不存在"))
		return
	}

	var patched domain.Asset
	_, err := h.projects.UpdateOwned(projectID, userID, 0, func(p *domain.Project) error {
		a, err := assetOf(p, assetID)
		if err != nil {
			return err
		}
		before := assetConfirmationKey(a)
		if err := applyAssetPatch(a, raw); err != nil {
			return err
		}
		patched = *a
		// 改动了影响出片的字段就要把相关分集打回「未确认」，与项目工作台里的
		// PATCH /projects/:id/assets/:aid 保持一致，否则会拿旧确认态直接生成。
		if before == assetConfirmationKey(a) {
			return nil
		}
		for i := range p.Episodes {
			e := &p.Episodes[i]
			if !contains(e.AssetIDs, a.ID) {
				continue
			}
			if a.Archived {
				kept := make([]string, 0, len(e.AssetIDs))
				for _, id := range e.AssetIDs {
					if id != a.ID {
						kept = append(kept, id)
					}
				}
				e.AssetIDs = kept
			}
			e.AssetsConfirmed = false
			e.Export = nil
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"asset": patched, "projectId": projectID})
}

// applyAssetPatch 全局库与项目资产共用的字段更新逻辑。
//
// 全局库的表是 asset JSON 整体覆盖写，项目资产是整份 project JSON 落盘，
// 两者字段语义完全一致，所以合并成一处，避免两边规则漂移（比如一边支持
// speechVoice、另一边漏了）。
func applyAssetPatch(a *domain.Asset, raw map[string]json.RawMessage) error {
	if err := applyAssetAnnotations(a, raw["imageAnnotations"]); err != nil {
		return err
	}
	// 这一次补丁到底改了哪些「媒体字段」。结尾的固化必须只同步被改的那些，
	// 否则就是灾难：
	//   用户切到「麻衣」，随手改个角色名 → 顶层主图被灌进麻衣 → 麻衣的图没了。
	// 这正是投诉里「我点 AI 识别子图，子图又没有」的另一半原因。
	var imagePatched, layoutPatched, promptPatched bool
	// selectImage 是「从历史版本里挑一张当主图」，语义上属于 image 改动。
	var selectedVersion bool
	// 目标造型：前端在「形象选择」里选中谁，这一批媒体改动就写到谁身上。
	// 为空表示老前端 / 非角色，按主形象处理。
	var targetLookID string
	if v, ok := raw["imageAppearanceId"]; ok {
		json.Unmarshal(v, &targetLookID)
		targetLookID = strings.TrimSpace(targetLookID)
	}
	if v, ok := raw["name"]; ok {
		var s string
		json.Unmarshal(v, &s)
		t, err := apperr.Text(s, "资产名称", 120, true)
		if err != nil {
			return err
		}
		a.Name = t
	}
	if v, ok := raw["description"]; ok {
		var s string
		json.Unmarshal(v, &s)
		t, err := apperr.Text(s, "资产描述", 8000, true)
		if err != nil {
			return err
		}
		a.Description = t
	}
	if v, ok := raw["visualDescription"]; ok {
		var s string
		json.Unmarshal(v, &s)
		a.VisualDescription, _ = apperr.Text(s, "外形描述", 4000, false)
	}
	if err := applyAssetProfile(a, raw); err != nil {
		return err
	}
	if v, ok := raw["image"]; ok {
		patched, err := applyAssetImagePatch(a, v, targetLookID)
		if err != nil {
			return err
		}
		imagePatched = patched
	}
	if v, ok := raw["archived"]; ok {
		json.Unmarshal(v, &a.Archived)
	}
	if v, ok := raw["speechVoice"]; ok {
		if string(v) == "null" {
			a.SpeechVoice = nil
		} else {
			var sv map[string]any
			if err := json.Unmarshal(v, &sv); err != nil {
				return apperr.New("请选择配音音色")
			}
			voice, err := voiceSettings(sv)
			if err != nil {
				return err
			}
			// voice == nil 是「空 voiceId = 主动不绑定」，写 nil 即解绑。
			// 不能当成错误，也不能保留旧值 —— 否则用户清空音色后角色还挂着上一把嗓子。
			a.SpeechVoice = voice
			// 把本次音色快照推入历史头部，最多 12 条。
			// 和 Tago voice-history 一样让用户能回滚之前试过的嗓子。
			if voice != nil {
				source := "manual"
				// 若调用方在 raw 里传了 voiceSource，就用它。
				// "ai" = AI 设计，"rollback" = 用户回滚到历史音色，其余为手动。
				if src, ok2 := raw["voiceSource"]; ok2 {
					var s string
					json.Unmarshal(src, &s)
					if s == "ai" || s == "rollback" {
						source = s
					}
				}
				entry := domain.VoiceHistoryEntry{
					ID:      newID(),
					Voice:   voice,
					SavedAt: time.Now(),
					Source:  source,
				}
				hist := append([]domain.VoiceHistoryEntry{entry}, a.VoiceHistory...)
				if len(hist) > 12 {
					hist = hist[:12]
				}
				a.VoiceHistory = hist
			}
		}
	}
	if err := applySeedAudioVoicePatch(a, raw["seedAudioVoice"]); err != nil {
		return err
	}
	if v, ok := raw["voiceSample"]; ok {
		if err := applyAssetVoiceSample(a, v); err != nil {
			return err
		}
	}
	// 试听样音（speechPreview {url,voiceId,speed,pitch,style,text}）。
	//
	// 为什么允许 PATCH 写它：voice-design 接口现在会顺手合成一句试听并返回 URL，
	// 前端把「新音色 + 这段样音」在**同一次 PATCH** 里落库。分两步（先存音色、
	// 再等 speech 任务）会有一个中间态：音色已换但样音还是旧的，
	// 用户点试听听到上一把嗓子，表现成「AI 生成的音色没生效」。
	//
	// 只接受 /media/ 下的音频，防止有人把它当任意 URL 存储通道用。
	if v, ok := raw["speechPreview"]; ok {
		if string(v) == "null" {
			a.SpeechPreview = nil
		} else {
			var sp struct {
				URL     string  `json:"url"`
				VoiceID string  `json:"voiceId"`
				Speed   float64 `json:"speed"`
				Pitch   float64 `json:"pitch"`
				Style   string  `json:"style"`
				Text    string  `json:"text"`
			}
			if err := json.Unmarshal(v, &sp); err != nil {
				return apperr.New("试听样音格式无效")
			}
			url := normalizeMediaRef(sp.URL)
			if url == "" || !strings.HasPrefix(url, "/media/") {
				return apperr.New("试听样音格式无效")
			}
			// 不校验文件是否存在：远端模式下本地只是热缓存，
			// 严格 stat 会把刚上传、还没回源的文件判死。
			rec := map[string]any{
				"url": url, "voiceId": sp.VoiceID,
				"speed": sp.Speed, "pitch": sp.Pitch,
			}
			if s := strings.TrimSpace(sp.Style); s != "" {
				rec["style"] = clipText(s, 60)
			}
			if s := strings.TrimSpace(sp.Text); s != "" {
				rec["text"] = clipText(s, 200)
			}
			a.SpeechPreview = rec
		}
	}
	// 生图设置（原版 imageSettings）：画面风格 / 图片布局 / 补充要求。
	if v, ok := raw["imageStyle"]; ok {
		var s string
		json.Unmarshal(v, &s)
		a.ImageStyle, _ = apperr.Text(s, "画面风格", 100, false)
	}
	if v, ok := raw["imageLayout"]; ok {
		layoutPatched = true
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return apperr.New("图片布局格式无效")
		}
		if s != "" && s != "portrait" && s != "turnaround" {
			return apperr.New("图片布局无效")
		}
		// 对齐原版 asset-core.js：非角色不允许三视图版式。
		if s == "turnaround" && a.Kind != "character" {
			return apperr.New("图片布局无效")
		}
		a.ImageLayout = s
	}
	if v, ok := raw["imagePrompt"]; ok {
		promptPatched = true
		var s string
		json.Unmarshal(v, &s)
		a.ImagePrompt, _ = apperr.Text(s, "图片补充要求", 1600, false)
	}
	// 口音：与项目资产同语义，仅角色可设。项目导入全局库资产时一并带过去。
	if v, ok := raw["accent"]; ok {
		if a.Kind != "character" {
			return apperr.New("仅角色可以设置口音")
		}
		var s string
		json.Unmarshal(v, &s)
		a.Accent, _ = apperr.Text(s, "口音", 200, false)
	}
	// 角色造型（原版 appearance-core.js editAppearance）：create/select/update。
	if v, ok := raw["appearanceAction"]; ok {
		var action string
		json.Unmarshal(v, &action)
		if err := editAppearance(a, action, raw); err != nil {
			return err
		}
	}
	// 版本设为当前图片（原版 selectImage: index）。
	if v, ok := raw["selectImage"]; ok {
		var idx float64
		if err := json.Unmarshal(v, &idx); err != nil || idx < 0 {
			return apperr.New("图片版本无效")
		}
		i := int(idx)
		if i >= len(a.Versions) {
			return apperr.New("图片版本不存在")
		}
		a.Image = a.Versions[i].URL
		// 「形象图历史」列的是主图的版本流，所以选版本只改主图那套造型。
		// 不改 targetLookID：sub 造型没有自己独立的版本历史，
		// 把主图版本灌过去的后果就是「子形象的图被换成主图的某张历史图」。
		if targetLookID == "" {
			targetLookID = mainLookIDOf(a)
		}
		selectedVersion = true
	}
	// 版本重命名（原版 imageIndex+imageLabel）。
	if v, ok := raw["imageIndex"]; ok {
		var idx float64
		if err := json.Unmarshal(v, &idx); err != nil || idx < 0 {
			return apperr.New("图片版本无效")
		}
		i := int(idx)
		if i >= len(a.Versions) {
			return apperr.New("图片版本不存在")
		}
		if lv, ok := raw["imageLabel"]; ok {
			var s string
			json.Unmarshal(lv, &s)
			label, err := apperr.Text(s, "形象名称", 60, true)
			if err != nil {
				return err
			}
			a.Versions[i].Label = label
		}
	}
	// 媒体字段（image / versions / imageLayout / imagePrompt / source）的落点。
	//
	// 旧实现是无条件 `syncAppearance(a)` —— 把顶层值灌进「当前选中的造型」。
	// 这条在「切造型」上出了两个数据事故（2026-11-17 用户投诉）：
	//   1. 用户切到「麻衣」（还没图）后保存任意字段 → 主图被灌进麻衣，
	//      下次再点「AI 识别子图」，识别结果写进麻衣又被这里覆盖，
	//      用户看到「子图又没有」；
	//   2. 用户在麻衣上上传图 → 图写进顶层和被灌进麻衣，切回主形象时主图
	//      变成了麻衣的样子。
	//
	// 正确语义（用户口径「第一张就是主图，子图是子形象」）：
	//   - 顶层 image 恒等于**主形象**的图，它是主图，不随切造型变化；
	//   - 有 mediaAppearanceId 时，媒体字段只写那套造型，顶层不动（除非就是主形象）；
	//   - 没有任何媒体改动时，什么都不固化 —— 切造型是纯浏览动作。
	if imagePatched || layoutPatched || promptPatched || selectedVersion {
		syncAppearanceFields(a, targetLookID, imagePatched || selectedVersion, layoutPatched, promptPatched)
	}
	mirrorMainAppearance(a)
	return nil
}

// applyAssetImagePatch 处理 image 补丁：上传 / 清空，并按目标造型决定写到哪。
// 返回「顶层主图是否被改动」，调用方据此决定结尾要不要往主形象里固化。
//
// 全局库与项目资产必须共用这一份。这两个入口以前各写一段，项目那份在清空分支
// 漏了目标造型判断：在子形象上点「清空图片」，被清掉的是主图，子形象的图还在
// （用户看到的就是「删除当前图片点击没有生效」，主图反而没了）。
func applyAssetImagePatch(a *domain.Asset, v json.RawMessage, targetLookID string) (bool, error) {
	// 空串 / null 都表示「取消当前图片」。
	var s string
	cleared := false
	if string(v) == "null" {
		cleared = true
	} else if err := json.Unmarshal(v, &s); err != nil {
		return false, apperr.New("素材格式无效")
	} else if s == "" {
		cleared = true
	} else {
		// 前端传的是被 mediaurl.go 改写过的远端绝对地址，先还原成规范键
		s = normalizeMediaRef(s)
		if !mediaImageRe.MatchString(s) || !mediaRefExists(s) {
			return false, apperr.New("素材格式无效")
		}
	}

	// 子形象的图只落在子形象自己身上，顶层主图一个字都不动。
	if sub := subLookForWrite(a, targetLookID); sub != nil {
		if cleared {
			sub.Image = ""
			sub.Versions = []domain.MediaRef{}
		} else if s != sub.Image {
			sub.Image = s
			sub.Versions = append(sub.Versions, domain.MediaRef{URL: s, CreatedAt: time.Now()})
			sub.Source = "manual"
		}
		return false, nil
	}

	if cleared {
		a.Image = ""
		a.Versions = []domain.MediaRef{}
	} else if s != a.Image {
		a.Image = s
		a.Versions = append(a.Versions, domain.MediaRef{URL: s, CreatedAt: time.Now()})
	}
	return true, nil
}

// applyAssetProfile 写入结构化资料：profile（性别/年龄/时代/阶层/职业）、
// personality（性格）、traits（固定辨识特征）。
//
// 这三块不是备注，而是提示词的输入：prompt.go 会把它们拼成
// 「性别 男；年龄 儿童（8岁）…」「性格：…」「固定辨识特征：…」写进
// 形象图、分镜图和视频提示词。所以它们必须走和描述一样的校验与落库路径，
// 不能只在前端存着（否则改完页面、重新生成视频，模型完全不知道）。
func applyAssetProfile(a *domain.Asset, raw map[string]json.RawMessage) error {
	if v, ok := raw["profile"]; ok {
		var p domain.AssetProfile
		if err := json.Unmarshal(v, &p); err != nil {
			return apperr.New("角色资料格式无效")
		}
		for _, f := range []struct {
			label string
			value *string
		}{
			{"性别", &p.Gender},
			{"年龄", &p.Age},
			{"时代", &p.Era},
			{"阶层", &p.Class},
			{"职业", &p.Occupation},
		} {
			t, err := apperr.Text(*f.value, f.label, 60, false)
			if err != nil {
				return err
			}
			*f.value = t
		}
		a.Profile = p
	}
	if v, ok := raw["personality"]; ok {
		var list []string
		if err := json.Unmarshal(v, &list); err != nil {
			return apperr.New("性格标签格式无效")
		}
		a.Personality = cleanAssetTags(list)
	}
	if v, ok := raw["traits"]; ok {
		var list []string
		if err := json.Unmarshal(v, &list); err != nil {
			return apperr.New("固定特征格式无效")
		}
		a.Traits = cleanAssetTags(list)
	}
	return nil
}

// cleanAssetTags 归一化标签列表：去空白、去重、限长、限数量。
// 标签会原样进提示词，所以既不能留空串（会拼出「性格：、、」），
// 也不能让一个标签长成一整段小传（那样就退化成 description 了）。
func cleanAssetTags(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		if r := []rune(s); len(r) > 40 {
			s = string(r[:40])
		}
		seen[s] = true
		out = append(out, s)
		if len(out) >= 24 {
			break
		}
	}
	return out
}

// syncAppearanceFields 把顶层刚写入的媒体字段固化进**指定的**造型。
//
// lookID 为空 / 不存在 / 非角色时退回「主形象」：老前端只传 image，
// 语义上就是「改主图」，写到主形象上才是对的行为。
//
// onlyImage 为 true 时同步 image + versions；onlyLayout/onlyPrompt 分开传，
// 因为用户可能只改版式（不该把顶层 image 一起灌过去，会覆盖子形象的图）。
func syncAppearanceFields(a *domain.Asset, lookID string, withImage, withLayout, withPrompt bool) {
	if a.Kind != "character" {
		return
	}
	if len(a.Appearances) == 0 {
		a.Appearances = appearanceList(a)
		if a.ActiveAppearanceID == "" {
			a.ActiveAppearanceID = "initial"
		}
	}
	target := activeAppearanceByID(a, lookID)
	if target == nil {
		target = mainAppearance(a)
	}
	if target == nil {
		return
	}
	if withImage {
		target.Image = a.Image
		target.Versions = a.Versions
		target.Source = a.Source
	}
	if withLayout {
		target.ImageLayout = a.ImageLayout
	}
	if withPrompt {
		target.ImagePrompt = a.ImagePrompt
	}
}

// appearanceLookups 返回资产的造型列表（角色至少兜底一档「初始造型」），
// 对齐原版 appearance-core.js 的 appearances()。
func appearanceList(a *domain.Asset) []domain.Appearance {
	if a.Kind != "character" {
		return nil
	}
	if len(a.Appearances) > 0 {
		return a.Appearances
	}
	return []domain.Appearance{{
		ID:          "initial",
		Name:        "初始造型",
		Description: "",
		Image:       a.Image,
		Versions:    a.Versions,
		ImageLayout: a.ImageLayout,
		ImagePrompt: a.ImagePrompt,
		Source:      a.Source,
	}}
}

// mirrorMainAppearance 把「主形象」的字段镜像回资产顶层（主形象 → 主图）。
//
// 为什么不能镜像「当前造型」：顶层的 image 在前端就是用户眼里的**主图**
// （资产卡片缩略图、AI 识别子图的参考图、镜头取图的兜底）。
// 而切造型是个纯浏览动作 —— 用户点一下「麻衣」只是想看看这套造型，
// 旧实现却把麻衣的图镜像回顶层：
//   - 麻衣还没图 → 主图被清空成 ""（用户看到「我的主图没了」）；
//   - 麻衣已有图 → 主图被换成麻衣的样子（用户看到「主图被换了」）。
//
// 2026-11-16 投诉的「ai识别子图为什么你把我主图都换了啊」，除了生图写回
// 那条路径，另一半就是这个镜像。
//
// 用户口径是「第一张就是主图，主形象图」，所以顶层只跟主形象走：
// 主形象是 initial；没有 initial 的老数据取第一套造型。
//
// 防御：主形象可能只有 image 没有 versions（早期数据 / 手写种子），
// 这时不能拿空版本去覆盖顶层已有的版本历史，否则「形象图历史」整段消失。
func mirrorMainAppearance(a *domain.Asset) {
	if a.Kind != "character" {
		return
	}
	main := mainAppearance(a)
	if main == nil || strings.TrimSpace(main.Image) == "" {
		// 主形象还没图：顶层保持原样，别把用户当前主图清掉。
		return
	}
	a.Image = main.Image
	if len(main.Versions) > 0 {
		a.Versions = main.Versions
	}
	a.ImageLayout = main.ImageLayout
	a.ImagePrompt = main.ImagePrompt
	a.Source = main.Source
}

// mainAppearance 取「主形象」：initial 优先，其次第一套造型。
// 与 provider.mainLookID / worker.isMainLookID 是同一套口径。
func mainAppearance(a *domain.Asset) *domain.Appearance {
	if a == nil || len(a.Appearances) == 0 {
		return nil
	}
	for i := range a.Appearances {
		if a.Appearances[i].ID == "initial" {
			return &a.Appearances[i]
		}
	}
	return &a.Appearances[0]
}

func activeAppearance(a *domain.Asset) *domain.Appearance {
	want := a.ActiveAppearanceID
	if want == "" {
		want = "initial"
	}
	for i := range a.Appearances {
		if a.Appearances[i].ID == want {
			return &a.Appearances[i]
		}
	}
	if len(a.Appearances) > 0 {
		return &a.Appearances[0]
	}
	return nil
}

// editAppearance 处理造型 create/select/update/delete，对齐原版 appearance-core.js
// （原版只有前三者，delete 是本项目补的）。
func editAppearance(a *domain.Asset, action string, raw map[string]json.RawMessage) error {
	if a.Kind != "character" {
		return apperr.New("仅角色可以管理造型")
	}
	if action != "create" && action != "select" && action != "update" && action != "delete" {
		return apperr.New("造型操作无效")
	}
	var name, description string
	// 只有 create / update 需要名称与说明；select 只切选中，delete 只认 id。
	if action != "select" && action != "delete" {
		if nv, ok := raw["appearanceName"]; ok {
			json.Unmarshal(nv, &name)
		}
		if dv, ok := raw["appearanceDescription"]; ok {
			json.Unmarshal(dv, &description)
		}
		name = strings.TrimSpace(name)
		description = strings.TrimSpace(description)
		if name == "" || len([]rune(name)) > 60 {
			return apperr.New("造型名称须为 1–60 字")
		}
		if len([]rune(description)) > 4000 {
			return apperr.New("造型说明最多 4000 字")
		}
	}
	// 这里不再调 syncAppearance(a)。
	//
	// 媒体字段（image / imageLayout / imagePrompt）在 applyAssetPatch 里已经按
	// imageAppearanceId 直接写进了目标造型，顶层 image 恒等于主形象。
	// 再固化一次的方向是「顶层 → 当前造型」：用户在子形象上保存形象描述或改名时，
	// 主图就被灌进那套子形象，三视图被顶成主图（2026-11-17 投诉
	// 「点放大再缩小就变回主图了」）。create 同理：新建时当前造型还是上一次
	// 停留的那套，灌进去等于把它的图换掉。
	if action == "create" {
		if len(a.Appearances) >= 20 {
			return apperr.New("每个角色最多 20 套造型")
		}
		// 新造型的版式继承「主形象」：主图是三视图，子形象也是三视图。
		//
		// 旧实现写死 portrait，于是用户按主图识别出来的子形象永远是单人图，
		// 和并排摆着的三视图主图放在一起就是两个人（用户原话
		// 「主图是三面图，子图就是形象图也是三面图啊」）。
		//
		// 这里必须取 mainAppearance 而不是 activeAppearance：用户切到某套
		// 单人子形象后再新增造型时，activeAppearance 是那套子形象（portrait），
		// 拿它当参照会让新造型继续是单人图，与「子图也是三视图」相违背。
		layout := "turnaround"
		if main := mainAppearance(a); main != nil {
			if v := main.ImageLayout; v == "turnaround" || v == "portrait" {
				layout = v
			}
		}
		a.Appearances = append(a.Appearances, domain.Appearance{
			ID:          newID(),
			Name:        name,
			Description: description,
			Image:       "",
			Versions:    []domain.MediaRef{},
			ImageLayout: layout,
			ImagePrompt: "",
			Source:      "manual",
		})
		a.ActiveAppearanceID = a.Appearances[len(a.Appearances)-1].ID
	} else {
		var id string
		if iv, ok := raw["appearanceId"]; ok {
			json.Unmarshal(iv, &id)
		}
		if action == "delete" {
			return deleteAppearance(a, strings.TrimSpace(id))
		}
		if action == "update" && id == "initial" && len(a.Appearances) == 0 {
			a.Appearances = appearanceList(a)
			a.ActiveAppearanceID = id
		}
		look := activeAppearanceByID(a, id)
		if look == nil {
			return apperr.New("角色造型不存在")
		}
		if action == "update" {
			look.Name = name
			look.Description = description
		} else {
			a.ActiveAppearanceID = look.ID
		}
	}
	// 结尾：把「主形象」镜像回顶层（主形象 → 主图），而**不是**当前造型。
	//
	// 旧实现镜像 activeAppearance，于是「点一下麻衣看看」就把主图换成麻衣的图；
	// 麻衣还没图时更糟 —— 主图直接被清空。用户看到的是
	// 「我的主图怎么没了 / 怎么变成别人了」，而主图是他自己上传的原图。
	// 顶层 image 的语义只能是「第一张主图」，跟着主形象走才恒定。
	mirrorMainAppearance(a)
	return nil
}

// deleteAppearance 删除一套子形象。
//
// 主形象（initial）不允许删除：顶层主图、资产卡片缩略图、AI 识别子图的参考图
// 全都指着它，删掉等于给这个角色挖个洞。想换主形象就重画或直接换图。
//
// 删掉的正好是当前选中那套时，选中态回落到主形象；顶层主图不受影响
// （mirrorMainAppearance 只跟主形象走）。被镜头引用的造型由调用方清理引用。
func deleteAppearance(a *domain.Asset, id string) error {
	if id == "" {
		return apperr.New("请选择要删除的子形象")
	}
	if id == mainLookIDOf(a) {
		return apperr.New("主形象不能删除，可以改它的描述或直接换图")
	}
	idx := -1
	for i := range a.Appearances {
		if a.Appearances[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return apperr.New("子形象不存在")
	}
	a.Appearances = append(a.Appearances[:idx], a.Appearances[idx+1:]...)
	if a.ActiveAppearanceID == id {
		a.ActiveAppearanceID = mainLookIDOf(a)
	}
	mirrorMainAppearance(a)
	return nil
}

func activeAppearanceByID(a *domain.Asset, id string) *domain.Appearance {
	if id == "" {
		return nil
	}
	for i := range a.Appearances {
		if a.Appearances[i].ID == id {
			return &a.Appearances[i]
		}
	}
	return nil
}

// mainLookIDOf 主形象造型的 id：initial 优先，其次第一套造型，没有造型数组返回 ""。
// 与 mainAppearance / worker.isMainLookID / provider.mainLookID 同一口径。
func mainLookIDOf(a *domain.Asset) string {
	main := mainAppearance(a)
	if main == nil {
		return ""
	}
	return main.ID
}

// subLookForWrite 判断这次媒体写入的目标是不是「子形象」。
//
// 返回非 nil 表示：lookID 指向一套存在、且**不是主形象**的造型。
// 这种情况图片必须写进那套造型，顶层主图保持不动。
//
// 返回 nil 表示：没有指定造型 / 指定的是主形象 / 非角色 / 造型不存在 ——
// 一律按「改主图」处理（老前端只传 image，语义就是改主图）。
func subLookForWrite(a *domain.Asset, lookID string) *domain.Appearance {
	if a.Kind != "character" || strings.TrimSpace(lookID) == "" {
		return nil
	}
	look := activeAppearanceByID(a, lookID)
	if look == nil {
		return nil
	}
	if main := mainAppearance(a); main != nil && main.ID == look.ID {
		return nil
	}
	return look
}

// Get GET /api/assets/:id
//
// 和 Patch / SuggestProfile 一样两边都找：资产中心的列表是「全局库 + 各项目资产」，
// 弹窗里的「生成完成后重新取一次」会拿项目资产的 id 打这个口。
// 只查全局库的话，项目资产的图生成好了也刷不回来（静默 404）。
func (h *LibraryHandler) Get(c *gin.Context) {
	userID := middleware.UserID(c)
	assetID := c.Param("id")
	var row model.Library
	err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&row).Error
	if err == nil {
		var asset domain.Asset
		if err := json.Unmarshal([]byte(row.Data), &asset); err != nil {
			apperr.Fail(c, err)
			return
		}
		c.JSON(http.StatusOK, asset)
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		apperr.Fail(c, err)
		return
	}
	if asset := h.projectAssetByID(userID, assetID); asset != nil {
		c.JSON(http.StatusOK, asset)
		return
	}
	apperr.Fail(c, apperr.NotFound("资产不存在"))
}

// Delete DELETE /api/assets/:id —— 彻底删除资产（不是归档）。
//
// 与 PATCH {archived:true} 的区别：归档是软删除，资产还在库里、可以切到「已归档」恢复；
// 这里是真删，删掉就再也不出现在列表里。界面上两颗按钮语义不同，不能混用。
//
// 资产可能来自全局库，也可能属于某个项目（资产中心合并展示两者），所以：
//   - 全局库命中 → 删 library 行 + 它的文件夹关联；
//   - 否则落到项目里 → 删资产本体并清理所有引用（见 removeAssetFromProject）。
//
// 媒体文件一律不删：同一个 /media/xxx 可能被多个项目、多个版本历史引用，
// 删文件是「一处操作、多处白屏」。项目侧删掉的资产仍可从修订历史恢复。
func (h *LibraryHandler) Delete(c *gin.Context) {
	userID := middleware.UserID(c)
	assetID := c.Param("id")

	var row model.Library
	err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&row).Error
	switch {
	case err == nil:
		if err := h.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("asset_id = ?", assetID).Delete(&model.AssetFolder{}).Error; err != nil {
				return err
			}
			return tx.Where("id = ? AND owner_id = ?", assetID, userID).Delete(&model.Library{}).Error
		}); err != nil {
			apperr.Fail(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "projectId": nil})
		return
	case errors.Is(err, gorm.ErrRecordNotFound):
		// 不是全局库资产，往下找项目
	default:
		apperr.Fail(c, err)
		return
	}

	// 项目资产：先用 data LIKE 缩小候选（资产 id 是 32 位十六进制，不会误伤），
	// 再逐条精确比对，跟 patchProjectAsset 同一套做法。
	var rows []model.Project
	if err := h.db.Where("owner_id = ? AND data LIKE ?", userID, "%"+assetID+"%").
		Select("id").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	projectID := ""
	for _, r := range rows {
		p, err := h.projects.Get(r.ID)
		if err != nil {
			continue
		}
		for _, a := range p.Assets {
			if a.ID == assetID {
				projectID = p.ID
				break
			}
		}
		if projectID != "" {
			break
		}
	}
	if projectID == "" {
		apperr.Fail(c, apperr.NotFound("资产不存在"))
		return
	}
	if _, err := h.projects.UpdateOwned(projectID, userID, 0, func(p *domain.Project) error {
		return removeAssetFromProject(p, assetID)
	}); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "projectId": projectID})
}

// Organize POST /api/assets/organize —— 批量移动到文件夹。
func (h *LibraryHandler) Organize(c *gin.Context) {
	var body struct {
		IDs      []string `json:"ids"`
		FolderID string   `json:"folderId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > 200 {
		apperr.Fail(c, apperr.New("请选择 1–200 项资产"))
		return
	}
	userID := middleware.UserID(c)
	lib, err := h.loadLibrary(userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	known := map[string]bool{}
	for _, la := range lib {
		known[la.Asset.ID] = true
	}
	for _, id := range body.IDs {
		if !known[id] {
			apperr.Fail(c, apperr.NotFound("资产不存在"))
			return
		}
	}
	folderID := body.FolderID
	if folderID != "" {
		var count int64
		h.db.Model(&model.Folder{}).Where("id = ? AND owner_id = ?", folderID, userID).Count(&count)
		if count == 0 {
			apperr.Fail(c, apperr.New("文件夹不存在"))
			return
		}
	}
	for _, id := range body.IDs {
		h.db.Where("asset_id = ?", id).Delete(&model.AssetFolder{})
		if folderID != "" {
			h.db.Create(&model.AssetFolder{AssetID: id, FolderID: folderID})
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// FromProject POST /api/assets/from-project —— 把项目资产保存到全局库。
func (h *LibraryHandler) FromProject(c *gin.Context) {
	var body struct {
		ProjectID string `json:"projectId"`
		Revision  int64  `json:"revision"`
		AssetID   string `json:"assetId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	p, err := h.projects.GetOwned(body.ProjectID, middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if p.Revision != body.Revision {
		apperr.Fail(c, apperr.WithStatus(409, "项目已更新，请刷新"))
		return
	}
	a, err := assetOf(p, body.AssetID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if a.Archived {
		apperr.Fail(c, apperr.WithStatus(409, "请先恢复资产"))
		return
	}
	// 已保存过同名同内容资产则复用（对齐原 saveProjectAsset 的 reused 语义）
	var all []model.Library
	h.db.Where("owner_id = ?", middleware.UserID(c)).Find(&all)
	var row model.Library
	reused := false
	for _, lib := range all {
		var existing domain.Asset
		if json.Unmarshal([]byte(lib.Data), &existing) != nil {
			continue
		}
		if existing.Kind == a.Kind && existing.Name == a.Name && existing.Image == a.Image {
			reused = true
			row = lib
			break
		}
	}
	if !reused {
		data, _ := json.Marshal(*a)
		row = model.Library{ID: newID(), OwnerID: middleware.UserID(c), Data: string(data), CreatedAt: time.Now()}
		if err := h.db.Create(&row).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	var saved domain.Asset
	json.Unmarshal([]byte(row.Data), &saved)
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{"asset": saved, "librarySaveReused": reused})
}
