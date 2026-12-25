package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/cache"
	"qianfilm/internal/domain"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// WorkspaceHandler 对齐原 /api/config、/api/preferences、/api/folders、/api/upload。
type WorkspaceHandler struct {
	rt      *provider.Runtime
	db      *gorm.DB
	ffprobe string
	// billing 用于 /config 下发 videoCatalog（清晰度单价 / 分段预计积分）。
	// 可能为 nil（未启用账务的裁剪部署），取用时判空。
	billing    *BillingHandler
	miniSafety *MiniContentSafety
	// dramaReady 短剧模块是否随路由一起启用；前端据此决定导航要不要显示「短剧」。
	dramaReady  bool
	siteUsageMu sync.Mutex
}

func NewWorkspaceHandler(rt *provider.Runtime, db *gorm.DB, ffprobe string) *WorkspaceHandler {
	return &WorkspaceHandler{rt: rt, db: db, ffprobe: ffprobe}
}

// cfg 取当前配置快照（/config 下发的模型名要跟后台设置一致）。
func (h *WorkspaceHandler) cfg() *provider.Config { return h.rt.Get() }

// modelAliases 后台配置的「模型 ID -> 显示名」。
//
// 只用于前端/小程序展示；模型 ID、套餐权限、计价和实际调用仍用原名。
// 配置读不到时返回空表，前端自动回退显示原模型名。
func (h *WorkspaceHandler) modelAliases(ctx context.Context) map[string]string {
	if h.db == nil {
		return map[string]string{}
	}
	db, err := h.db.DB()
	if err != nil {
		return map[string]string{}
	}
	data, _, _ := provider.LoadSettings(ctx, db)
	return provider.AliasMap(data)
}

// SetBilling 注入账务处理器，对齐原 index.mjs:206 往 /config 里塞 videoCatalog。
func (h *WorkspaceHandler) SetBilling(b *BillingHandler) { h.billing = b }

func (h *WorkspaceHandler) SetMiniContentSafety(checker *MiniContentSafety) { h.miniSafety = checker }

// SetDramaReady 告诉 /config 短剧模块是否可用。
// 不能用「请求打一下上游」来判断 —— 那会把 /config 变成依赖第三方网络状态的接口，
// 上游抖动时整个前端都加载不出来。
func (h *WorkspaceHandler) SetDramaReady(v bool) { h.dramaReady = v }

// ---------- GET /api/config ----------

var (
	configStyles = []string{
		"2D 国漫", "2D 简笔画", "真人电影", "3D 动画", "水彩插画", "像素艺术",
	}
	configRatios = []string{"16:9", "9:16", "1:1"}
)

func (h *WorkspaceHandler) Config(c *gin.Context) {
	userID := middleware.UserID(c)
	c.Header("Cache-Control", "private, no-store")
	// 每次进页面都会拉 /config，而它要做 6 次聚合查询；
	// 用量类数字容忍几秒延迟，因此整体做短缓存（写操作后由中间件失效）。
	cachedJSON(c, "config:"+userID, cache.Short(), func() (any, error) {
		return h.buildConfig(c.Request.Context(), userID)
	})
}

func (h *WorkspaceHandler) buildConfig(ctx context.Context, userID string) (gin.H, error) {
	// usage 字段名必须与原版 access.mjs 的 usage() 完全一致：
	// 设置页直接读 usedBytes/maxBytes/projects/maxProjects/unlimited/ai*。
	var isAdmin bool
	if h.billing != nil {
		isAdmin = h.billing.isAdminUser(userID)
	} else {
		isAdmin = h.isAdminUser(userID)
	}

	// 套餐权限：管理员不受限（要能自测全部模型），普通用户按当前生效套餐。
	ent := billing.DefaultEntitlements()
	ent.Source = "free"
	if isAdmin {
		ent.Source = "admin"
	} else if h.billing != nil {
		ent = h.billing.EntitlementsOf(&model.User{ID: userID})
	}
	base := h.cfg()
	var catalogPricing, requiredPricing map[string]any
	if h.billing != nil {
		catalogPricing = h.billing.generationPricing(h.billing.pricing.Load(), base)
		if h.billing.enabled && base.Mode == "live" && !isAdmin {
			requiredPricing = catalogPricing
		}
	}
	eff := generationConfig(base, ent, requiredPricing, "story")
	canvas := generationConfig(base, ent, requiredPricing, "canvas")
	videoOptionsByWorkspace := make(map[string]map[string][]string, 4)
	videoDefaultsByWorkspace := make(map[string]any, 2)
	for _, workspace := range []string{"story", "whole", "episodic", "canvas"} {
		videoOptionsByWorkspace[workspace] = videoOptionsForWorkspace(requiredPricing, base, ent, workspace)
		if workspace == "whole" || workspace == "episodic" {
			selected := generationConfig(base, ent, requiredPricing, workspace)
			model, resolution := provider.ResolveVideoSelection(nil, selected)
			videoDefaultsByWorkspace[workspace] = gin.H{
				"model": model, "resolution": resolution, "resolutions": selected.VideoDefaultResolutions,
			}
		}
	}
	videoModels := []string{}
	videoQualityOptions := map[string]map[string]any{}
	availableModels := append([]string{}, base.VideoModels...)
	if len(ent.Models.Video) > 0 {
		availableModels = append([]string{}, ent.Models.Video...)
	}
	if len(availableModels) == 0 {
		availableModels = []string{base.VideoModel}
	}
	for _, model := range availableModels {
		resolutions := slices.Concat(
			videoOptionsByWorkspace["story"][model], videoOptionsByWorkspace["whole"][model],
			videoOptionsByWorkspace["episodic"][model], videoOptionsByWorkspace["canvas"][model],
		)
		if len(resolutions) > 0 {
			slices.Sort(resolutions)
			resolutions = slices.Compact(resolutions)
			videoModels = append(videoModels, model)
			// 分段时长由模型决定：一个分段就是一次视频请求，客户端要在提交前
			// 用同一份区间做校验，不能各自写死模型名单。
			bounds := provider.CatalogVideoDurationFor(base, model)
			videoQualityOptions[model] = map[string]any{
				"resolutions": resolutions,
				"duration":    []int{bounds[0], bounds[1]},
			}
		}
	}
	videoModel, videoResolution := provider.ResolveVideoSelection(nil, eff)
	canvasVideoModel, canvasVideoResolution := provider.ResolveVideoSelection(nil, canvas)
	if videoModel != "" && !slices.Contains(videoModels, videoModel) {
		videoModel, videoResolution = firstWorkspaceVideoOption(videoModels, videoOptionsByWorkspace["story"])
	}
	if canvasVideoModel != "" && !slices.Contains(videoModels, canvasVideoModel) {
		canvasVideoModel, canvasVideoResolution = firstWorkspaceVideoOption(videoModels, videoOptionsByWorkspace["canvas"])
	}

	dayStart := time.Now().UTC().Truncate(24 * time.Hour)
	counts := h.usageFor(ctx, userID, dayStart)

	usage := gin.H{
		"unlimited":       isAdmin,
		"usedBytes":       counts.UsedBytes,
		"maxBytes":        nil,
		"projects":        counts.Projects,
		"maxProjects":     nil,
		"aiUsed":          counts.AIUsed,
		"aiLimitsEnabled": false,
		"aiLimit":         nil,
		"aiRemaining":     nil,
	}
	var quotas features.Quotas
	if !isAdmin {
		sqlDB, err := h.db.DB()
		if err != nil {
			return nil, err
		}
		quotas, err = features.ReadQuotas(ctx, sqlDB)
		if err != nil {
			return nil, err
		}
		if maxBytesMB := billing.ResolveQuota(ent.Limits.StorageMB, quotas.UserStorageMB); maxBytesMB > 0 {
			usage["maxBytes"] = int64(maxBytesMB) * 1024 * 1024
		}
		if maxProjects := billing.ResolveQuota(ent.Limits.Projects, quotas.UserProjectLimit); maxProjects > 0 {
			usage["maxProjects"] = maxProjects
		}
	}
	personalAI, siteAI := dailyAILimits(quotas, ent.Limits)
	if !isAdmin && (personalAI > 0 || siteAI > 0) {
		usage["aiLimitsEnabled"] = true
		personalRemaining := max(0, personalAI-counts.AIUsed)
		if personalAI > 0 {
			usage["aiLimit"] = personalAI
			usage["aiRemaining"] = personalRemaining
		}
		if siteAI > 0 {
			siteRemaining := max(0, siteAI-h.siteAIUsage(ctx, dayStart))
			usage["siteAiLimit"] = siteAI
			usage["siteAiRemaining"] = siteRemaining
			if personalAI > 0 {
				usage["aiRemaining"] = min(personalRemaining, siteRemaining)
			}
		}
	}

	mode := base.Mode
	siteFeatures := features.Current()
	// 设置页要显示「文本：{提供商} · {模型}」，字段名与原版 /config 保持一致
	textProvider := eff.ForModelPlatform("text", eff.TextModel).TextProvider
	providerLabel := "兼容文本接口"
	if textProvider == "deepseek" {
		providerLabel = "DeepSeek"
	}
	if textProvider == provider.BeatAPIProvider {
		providerLabel = "BeatAPI"
	}
	speechVoices := base.SpeechVoices
	if speechVoices == nil {
		speechVoices = []string{}
	}
	textModels := canvas.TextModels
	if !canvas.WorkspaceModelPolicy("canvas", "text").Configured() {
		if base.TextProvider == provider.BeatAPIProvider {
			textModels = textModelOptions(base, ent, requiredPricing, "canvas")
		} else if len(ent.Models.Text) == 0 {
			if ids := configuredModelIDs(canvas, "text"); len(ids) > 0 {
				textModels = ids
			}
		}
	}
	textModels = availablePlatformModels(base, "text", textModels)
	storyTextModels := textModelOptions(base, ent, requiredPricing, "story")
	// 下拉候选以套餐为准；套餐没配某一类（空 = 不限）时展示站点全部可用模型。
	// 定价只影响报价，不再决定某个模型「能不能出现」。
	imageModels := append([]string{}, ent.Models.Image...)
	if len(imageModels) == 0 {
		imageModels = configuredModelIDs(base, "image")
		if len(imageModels) == 0 {
			imageModels = append([]string{}, base.ImageModels...)
		}
	}
	storyImages, canvasImages := imageModels, imageModels
	if base.WorkspaceModelPolicy("story", "image").Configured() {
		storyImages = eff.ImageModels
	}
	if base.WorkspaceModelPolicy("canvas", "image").Configured() {
		canvasImages = canvas.ImageModels
	}
	storyImages = availablePlatformModels(base, "image", storyImages)
	canvasImages = availablePlatformModels(base, "image", canvasImages)
	speechModels := append([]string{}, ent.Models.Speech...)
	if len(speechModels) == 0 {
		speechModels = configuredModelIDs(base, "speech")
		if len(speechModels) == 0 {
			speechModels = append([]string{}, base.SpeechModels...)
		}
	}
	speechModels = slices.DeleteFunc(speechModels, func(model string) bool {
		return provider.IsSeedAudioModel(model) && model != base.SpeechModel && !slices.Contains(base.SpeechModels, model)
	})
	storySpeech, canvasSpeech := speechModels, speechModels
	if base.WorkspaceModelPolicy("story", "speech").Configured() {
		storySpeech = eff.SpeechModels
	}
	if base.WorkspaceModelPolicy("canvas", "speech").Configured() {
		canvasSpeech = canvas.SpeechModels
	}
	storySpeech = availablePlatformModels(base, "speech", storySpeech)
	canvasSpeech = availablePlatformModels(base, "speech", canvasSpeech)
	speechModelReady := map[string]bool{}
	voicesByModel := map[string][]string{}
	for _, model := range slices.Concat(storySpeech, canvasSpeech) {
		selected := *eff
		selected.SelectSpeechModel(model)
		speechModelReady[model] = selected.SpeechReady()
		voicesByModel[model] = append([]string{}, selected.SpeechVoicesForModel(model)...)
	}
	if voices, ok := voicesByModel[eff.SpeechModel]; ok && !provider.IsSeedAudioModel(eff.SpeechModel) {
		speechVoices = voices
	}
	imageQualityOptions := map[string]provider.ImageQualityOptions{}
	for _, name := range slices.Concat([]string{eff.ImageModel, canvas.ImageModel}, storyImages, canvasImages) {
		if options := canvas.ImageModelQuality(name); len(options.Values) > 0 {
			imageQualityOptions[name] = options
		}
	}
	return gin.H{
		"version":             "0.32.7",
		"mode":                mode,
		"styles":              configStyles,
		"ratios":              configRatios,
		"videoModels":         videoModels,
		"videoQualityOptions": videoQualityOptions,
		// 每个视频模型最终生效的能力：分辨率、时长区间、参考图/视频/音频开关和素材上限。
		// 网页端和小程序共用这一份，避免各自再写一套模型判断。
		"videoCapabilities":             videoCapabilitiesFor(base, videoModels),
		"videoOptionsByWorkspace":       videoOptionsByWorkspace,
		"videoDefaultsByWorkspace":      videoDefaultsByWorkspace,
		"videoModel":                    videoModel,
		"videoApiStyle":                 base.VideoAPIStyle,
		"videoResolution":               videoResolution,
		"videoDefaultResolutions":       eff.VideoDefaultResolutions,
		"canvasVideoModel":              canvasVideoModel,
		"canvasVideoResolution":         canvasVideoResolution,
		"canvasVideoDefaultResolutions": canvas.VideoDefaultResolutions,
		"videoPricingRequired":          requiredPricing != nil,
		"generationPricingRequired":     requiredPricing != nil,
		"textProvider":                  textProvider,
		"textProviderLabel":             providerLabel,
		"promptOptimizationModel":       deepseekOptimizationModel(base),
		"textModel":                     eff.TextModel,
		"storyTextModels":               append([]string{}, storyTextModels...),
		"canvasTextModel":               canvas.TextModel,
		"canvasTextModels":              append([]string{}, textModels...),

		// 文本节点积分预估要用它算输出 token（后端 QuoteJob 就是按 TextMaxTokens 估输出）
		"textMaxTokens":      base.TextMaxTokens,
		"imageModel":         eff.ImageModel,
		"canvasImageModel":   canvas.ImageModel,
		"canvasImageModels":  append([]string{}, canvasImages...),
		"speechModel":        eff.SpeechModel,
		"canvasSpeechModel":  canvas.SpeechModel,
		"canvasSpeechModels": append([]string{}, canvasSpeech...),
		"storySpeechModels":  append([]string{}, storySpeech...),
		"canvasAgentModels":  canvasAgentModelOptions(canvas, ent, videoModels, videoOptionsByWorkspace["canvas"]),
		"textModels":         textModels,
		"imageModels":        append([]string{}, storyImages...),
		// 后台「模型与密钥」里配置的显示别名，key 形如 "video:wan2.7-t2v"。
		"modelAliases":        h.modelAliases(ctx),
		"imageQualityOptions": imageQualityOptions,
		// 前端据此决定「画布入口 / 清晰度上限 / 额度提示」，
		// 但真正的拦截在后端（改前端只是体验层）
		"entitlements": gin.H{
			"source":        ent.Source,
			"canvas":        ent.Features.Canvas,
			"maxResolution": ent.Features.MaxResolution,
			"videoModels":   ent.Models.Video,
			"models":        ent.Models,
			"limitations":   ent.Active(),
		},
		"textReady":   eff.TextReady() && (base.TextProvider != provider.BeatAPIProvider || len(storyTextModels) > 0),
		"imageReady":  eff.ImageReady(),
		"videoReady":  eff.VideoReady(),
		"speechReady": eff.SpeechReady(),
		"asrReady":    base.AsrReady(),
		// seedream（body.image）与 GPT Image（/images/edits）都吃参考图
		"imageReferenceReady": eff.ImageSupportsReference(),
		"voiceReady":          eff.SpeechReady(),
		"speechVoices":        speechVoices,
		"speechVoicesByModel": voicesByModel,
		"speechVoiceLabels":   base.SpeechVoiceLabels(),
		"seedAudioVoices":     base.SeedAudioVoiceIDs(),
		"speechModelReady":    speechModelReady,
		"videoCatalog":        videoCatalogFor(catalogPricing, base, ent),
		// 文本 / 图片 / 配音的计价行，画布节点卡片算预估用（与 videoCatalog 同源）。
		"generationCatalog": generationCatalogFor(catalogPricing),
		// 短剧模块开关：前端导航用它决定是否显示「短剧」入口
		"dramaReady": h.dramaReady,
		// 小说库「选题书目」开关（后台「功能开关」可关）。
		// 关掉时前端连页签都不渲染；后端 /novels/catalog/* 同时 404（第二道门）。
		"novelCatalogReady":    siteFeatures.NovelCatalog,
		"canvasPromptLimits":   siteFeatures.CanvasPromptLimits,
		"canvasPromptMaxChars": domain.CanvasPromptMaxChars,
		"canvasTextMaxChars":   domain.CanvasTextMaxChars,
		"cloud":                true,
		"usage":                usage,
	}, nil
}

func firstWorkspaceVideoOption(models []string, options map[string][]string) (string, string) {
	for _, model := range models {
		if resolutions := options[model]; len(resolutions) > 0 {
			return model, resolutions[0]
		}
	}
	return "", ""
}

func canvasAgentModelOptions(cfg *provider.Config, ent billing.Entitlements, videoModels []string, videoOptions map[string][]string) map[string][]string {
	models := map[string][]string{"text": {}, "image": {}, "video": {}, "speech": {}}
	if !ent.Features.Canvas {
		return models
	}
	for kind, candidates := range map[string][]string{
		"text": cfg.TextModels, "image": cfg.ImageModels, "video": videoModels, "speech": cfg.SpeechModels,
	} {
		for _, id := range candidates {
			if id == "" || !ent.AllowsModel(kind, id) || kind == "video" && len(videoOptions[id]) == 0 || slices.Contains(models[kind], id) {
				continue
			}
			models[kind] = append(models[kind], id)
		}
	}
	return models
}

func deepseekOptimizationModel(cfg *provider.Config) string {
	models := slices.Concat([]string{cfg.TextModel}, cfg.TextModels, gatewayModels(cfg))
	return selectDeepseekOptimizationModel(availablePlatformModels(cfg, "text", models))
}

func selectDeepseekOptimizationModel(models []string) string {
	for _, model := range models {
		if strings.EqualFold(model, "deepseek-v4.1-flash") {
			return model
		}
	}
	for _, model := range models {
		name := strings.ToLower(model)
		if strings.HasPrefix(name, "deepseek-") && !strings.Contains(name, "embed") && !strings.Contains(name, "rerank") {
			return model
		}
	}
	return ""
}

// countAIUnits 与原版 aiUsage() 同口径地统计消耗次数：
// 本地渲染和高清化不占 AI 次数；batch 按 input.targets 的条数计，其余每个任务记 1。
func countAIUnits(jobs []model.Job) int {
	total := 0
	for _, j := range jobs {
		if j.Kind == "render" || j.Kind == model.JobSegmentEnhance {
			continue
		}
		if j.Kind != "batch" {
			total++
			continue
		}
		var in struct {
			Targets []any `json:"targets"`
		}
		if json.Unmarshal([]byte(j.Input), &in) == nil && len(in.Targets) > 0 {
			total += len(in.Targets)
		} else {
			total++
		}
	}
	return total
}

type usageCounts struct {
	Day       string
	UsedBytes int64
	Projects  int64
	AIUsed    int
}

func (h *WorkspaceHandler) usageFor(ctx context.Context, userID string, day time.Time) usageCounts {
	key := "usage:user:" + userID
	date := day.Format(time.DateOnly)
	cc := cache.Default()
	var counts usageCounts
	if cc.Get(ctx, key, &counts) && counts.Day == date {
		return counts
	}
	counts = usageCounts{Day: date}
	db := h.db.WithContext(ctx)
	mediaErr := db.Model(&model.MediaOwnership{}).Where("user_id = ?", userID).
		Select("COALESCE(SUM(bytes),0)").Scan(&counts.UsedBytes).Error
	projectsErr := db.Model(&model.Project{}).Where("owner_id = ?", userID).Count(&counts.Projects).Error
	var jobs []model.Job
	jobsErr := db.Select("kind", "input").Where("owner_id = ? AND kind <> ? AND created_at >= ?", userID, "render", day).Find(&jobs).Error
	counts.AIUsed = countAIUnits(jobs)
	if mediaErr == nil && projectsErr == nil && jobsErr == nil {
		cc.Set(ctx, key, counts, 20*time.Second)
	}
	return counts
}

func (h *WorkspaceHandler) siteAIUsage(ctx context.Context, day time.Time) int {
	key := "usage:site:" + day.Format(time.DateOnly)
	cc := cache.Default()
	var count int
	if cc.Enabled() {
		h.siteUsageMu.Lock()
		defer h.siteUsageMu.Unlock()
		if cc.Get(ctx, key, &count) {
			return count
		}
	}
	var jobs []model.Job
	if err := h.db.WithContext(ctx).Select("kind", "input").Where("kind <> ? AND created_at >= ?", "render", day).Find(&jobs).Error; err != nil {
		return 0
	}
	count = countAIUnits(jobs)
	cc.Set(ctx, key, count, 20*time.Second)
	return count
}

// ---------- /api/preferences ----------

// WorkspacePreference 用户偏好（界面语言/自定义风格）。
type workspacePrefRow struct {
	Data string `gorm:"type:longtext"`
}

func (h *WorkspaceHandler) GetPreferences(c *gin.Context) {
	prefs := h.readPrefs(middleware.UserID(c))
	c.JSON(http.StatusOK, prefs)
}

type localeReq struct {
	Locale string `json:"locale"`
}

func (h *WorkspaceHandler) PatchLocale(c *gin.Context) {
	var body localeReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if body.Locale != "zh-CN" && body.Locale != "en" {
		apperr.Fail(c, apperr.New("界面语言无效"))
		return
	}
	owner := middleware.UserID(c)
	prefs := h.readPrefs(owner)
	prefs["locale"] = body.Locale
	if err := h.savePrefs(owner, prefs); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, prefs)
}

type stylePrefReq struct {
	Style  string `json:"style"`
	Action string `json:"action"`
}

func (h *WorkspaceHandler) PostStyles(c *gin.Context) {
	var body stylePrefReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	name, err := apperr.Text(body.Style, "风格描述", 100, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	owner := middleware.UserID(c)
	prefs := h.readPrefs(owner)
	styles, _ := prefs["styles"].([]any)
	if body.Action == "remove" {
		out := make([]any, 0, len(styles))
		for _, s := range styles {
			if s != name {
				out = append(out, s)
			}
		}
		styles = out
	} else {
		exists := false
		for _, s := range styles {
			if s == name {
				exists = true
				break
			}
		}
		if !exists {
			if len(styles) >= 30 {
				apperr.Fail(c, apperr.New("最多保存 30 个自定义风格"))
				return
			}
			styles = append(styles, name)
		}
	}
	prefs["styles"] = styles
	if err := h.savePrefs(owner, prefs); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, prefs)
}

func (h *WorkspaceHandler) readPrefs(owner string) map[string]any {
	var row workspacePrefRow
	err := h.db.Raw("SELECT data FROM workspace_preferences WHERE user_id = ?", owner).Scan(&row).Error
	if err != nil || row.Data == "" {
		return map[string]any{"styles": []any{}}
	}
	var prefs map[string]any
	if json.Unmarshal([]byte(row.Data), &prefs) != nil {
		return map[string]any{"styles": []any{}}
	}
	if _, ok := prefs["styles"]; !ok {
		prefs["styles"] = []any{}
	}
	return prefs
}

func (h *WorkspaceHandler) savePrefs(owner string, prefs map[string]any) error {
	data, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	return h.db.Exec("INSERT INTO workspace_preferences(user_id,data,updated_at) VALUES(?,?,NOW(3)) ON DUPLICATE KEY UPDATE data=VALUES(data), updated_at=NOW(3)", owner, string(data)).Error
}

// ---------- /api/folders ----------

func (h *WorkspaceHandler) ListFolders(c *gin.Context) {
	var rows []model.Folder
	if err := h.db.Where("owner_id = ?", middleware.UserID(c)).Order("created_at").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, f := range rows {
		out = append(out, gin.H{"id": f.ID, "name": f.Name})
	}
	c.JSON(http.StatusOK, out)
}

type folderReq struct {
	Name string `json:"name"`
}

func (h *WorkspaceHandler) AddFolder(c *gin.Context) {
	var body folderReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	name, err := apperr.Text(body.Name, "文件夹", 80, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	f := model.Folder{ID: newID(), OwnerID: middleware.UserID(c), Name: name, CreatedAt: time.Now()}
	if err := h.db.Create(&f).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": f.ID, "name": f.Name})
}

func (h *WorkspaceHandler) RenameFolder(c *gin.Context) {
	var body folderReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	name, err := apperr.Text(body.Name, "文件夹", 80, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	res := h.db.Model(&model.Folder{}).
		Where("id = ? AND owner_id = ?", c.Param("id"), middleware.UserID(c)).
		Update("name", name)
	if res.Error != nil {
		apperr.Fail(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		apperr.Fail(c, apperr.NotFound("文件夹不存在"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": c.Param("id"), "name": name})
}

// ---------- POST /api/upload ----------

var base64Re = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

type uploadReq struct {
	Kind   string `json:"kind"`
	Base64 string `json:"base64"`
}

func (h *WorkspaceHandler) Upload(c *gin.Context) {
	var body uploadReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	kind, err := apperr.Choice(body.Kind, []string{"image", "video", "audio"}, "文件类型")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if !base64Re.MatchString(body.Base64) || len(body.Base64) > 23*1024*1024 {
		apperr.Fail(c, apperr.New("文件编码无效或文件过大"))
		return
	}
	bytesData, err := base64.StdEncoding.DecodeString(body.Base64)
	if err != nil || len(bytesData) == 0 || len(bytesData) > 16*1024*1024 {
		apperr.Fail(c, apperr.New("文件大小必须在 1 字节到 16 MB 之间"))
		return
	}
	extension, err := detectMedia(bytesData, kind)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	name := mediaUID() + "." + extension
	url := "/media/" + name
	dst := filepath.Join(mediaDir, name)
	if err := os.WriteFile(dst, bytesData, 0o644); err != nil {
		apperr.Fail(c, err)
		return
	}
	result := gin.H{"url": url, "kind": kind}
	if kind == "audio" {
		duration, err := h.probeAudio(dst)
		if err != nil {
			_ = os.Remove(dst)
			apperr.Fail(c, err)
			return
		}
		result["duration"] = duration
		subject, err := h.miniSafety.subject(c)
		if err == nil {
			err = h.miniSafety.media(c.Request.Context(), subject, miniUploadScene, miniAudioReview, extension, bytesData)
			err = h.miniSafety.waitForAudioReview(c.Request.Context(), err)
		}
		if err != nil {
			_ = os.Remove(dst)
			apperr.Fail(c, err)
			return
		}
	}
	userID := middleware.UserID(c)
	ent := billing.DefaultEntitlements()
	if h.billing != nil {
		ent = h.billing.EntitlementsOf(&model.User{ID: userID})
	}
	media := model.MediaOwnership{Name: name, UserID: userID, Bytes: int64(len(bytesData))}
	if err := registerMediaUpload(c.Request.Context(), h.db, ent, h.isAdminUser(userID), media); err != nil {
		_ = os.Remove(dst)
		apperr.Fail(c, err)
		return
	}
	storage.Upload(c.Request.Context(), dst, url, storage.MimeByExt("."+extension))
	c.JSON(http.StatusCreated, result)
}

// isAdminUser 与 auth.Service.IsAdmin 同口径：system_admins 登记过的用户不占存储额度。
func (h *WorkspaceHandler) isAdminUser(userID string) bool {
	if userID == "" {
		return false
	}
	var count int64
	h.db.Raw("SELECT COUNT(1) FROM system_admins WHERE user_id=?", userID).Scan(&count)
	return count > 0
}

// probeAudio returns the duration of a playable audio-only file, up to 600 seconds.
func (h *WorkspaceHandler) probeAudio(path string) (float64, error) {
	ctx, cancel := contextWithTimeout(10 * time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.ffprobe, "-v", "error", "-show_streams", "-show_format", "-of", "json", path)
	out, err := cmd.Output()
	if err != nil {
		return 0, apperr.New("音频校验失败，请确认文件可播放")
	}
	var probe struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	invalidAudio := apperr.New("音频须为可播放的 MP3 / WAV / M4A / AAC，且时长不超过 10 分钟")
	if json.Unmarshal(out, &probe) != nil {
		return 0, invalidAudio
	}
	hasAudio, hasVideo := false, false
	for _, s := range probe.Streams {
		switch s.CodecType {
		case "audio":
			hasAudio = true
		case "video":
			hasVideo = true
		}
	}
	duration := 0.0
	if json.Unmarshal([]byte(probe.Format.Duration), &duration) != nil || !hasAudio || hasVideo || duration <= 0 || duration > 600 {
		return 0, invalidAudio
	}
	return duration, nil
}

// mediaUID 生成 36 位 uuid 形态的文件名（对齐原 uid()，白名单正则 [a-f0-9-]{36}）。
func mediaUID() string {
	id := newID() // 32 hex
	return id[0:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:32]
}

// detectMedia 对齐原 media.mjs 的魔数识别。
func detectMedia(b []byte, kind string) (string, error) {
	hasMagic := func(off int, magic string) bool {
		return len(b) > off+len(magic) && string(b[off:off+len(magic)]) == magic
	}
	switch kind {
	case "image":
		if hasMagic(0, "\x89PNG") {
			return "png", nil
		}
		if len(b) > 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF {
			return "jpg", nil
		}
		if hasMagic(0, "RIFF") && hasMagic(8, "WEBP") {
			return "webp", nil
		}
		return "", apperr.New("仅支持 PNG、JPEG 或 WebP 图片")
	case "video":
		if len(b) > 8 && string(b[4:8]) == "ftyp" {
			return "mp4", nil
		}
		return "", apperr.New("仅支持 MP4 视频")
	case "audio":
		if hasMagic(0, "RIFF") && hasMagic(8, "WAVE") {
			return "wav", nil
		}
		// 手机录音/文件常见 M4A；ADTS AAC 的同步字是 0xFFF，
		// 必须先于 MP3 的 0xFFEx 判断，否则会被误标成 mp3。
		if len(b) > 12 && string(b[4:8]) == "ftyp" {
			return "m4a", nil
		}
		if len(b) > 2 && b[0] == 0xFF && b[1]&0xF6 == 0xF0 {
			return "aac", nil
		}
		if hasMagic(0, "ID3") || (len(b) > 2 && b[0] == 0xFF && b[1]&0xE0 == 0xE0) {
			return "mp3", nil
		}
		return "", apperr.New("仅支持 MP3 / WAV / M4A / AAC 音频")
	}
	return "", apperr.New("素材类型无效")
}
