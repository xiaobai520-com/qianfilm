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
	billing *BillingHandler
	// dramaReady 短剧模块是否随路由一起启用；前端据此决定导航要不要显示「短剧」。
	dramaReady  bool
	siteUsageMu sync.Mutex
}

func NewWorkspaceHandler(rt *provider.Runtime, db *gorm.DB, ffprobe string) *WorkspaceHandler {
	return &WorkspaceHandler{rt: rt, db: db, ffprobe: ffprobe}
}

// cfg 取当前配置快照（/config 下发的模型名要跟后台设置一致）。
func (h *WorkspaceHandler) cfg() *provider.Config { return h.rt.Get() }

// SetBilling 注入账务处理器，对齐原 index.mjs:206 往 /config 里塞 videoCatalog。
func (h *WorkspaceHandler) SetBilling(b *BillingHandler) { h.billing = b }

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
	// 每次进页面都会拉 /config，而它要做 6 次聚合查询；
	// 用量类数字容忍几秒延迟，因此整体做短缓存（写操作后由中间件失效）。
	cachedJSON(c, "config:"+userID, cache.Short(), func() (any, error) {
		return h.buildConfig(c.Request.Context(), userID), nil
	})
}

func (h *WorkspaceHandler) buildConfig(ctx context.Context, userID string) gin.H {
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
	displayOptions := videoDisplayOptions(base, ent)
	storyOptions := mergeVideoOptions(billing.VideoOptions(requiredPricing, ent, base, "story"), displayOptions)
	canvasOptions := mergeVideoOptions(billing.VideoOptions(requiredPricing, ent, base, "canvas"), displayOptions)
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
		resolutions := slices.Concat(storyOptions[model], canvasOptions[model])
		if len(resolutions) > 0 {
			slices.Sort(resolutions)
			resolutions = slices.Compact(resolutions)
			videoModels = append(videoModels, model)
			// 分段时长由模型决定：一个分段就是一次视频请求，客户端要在提交前
			// 用同一份区间做校验，不能各自写死模型名单。
			bounds := provider.CatalogVideoDuration(model)
			videoQualityOptions[model] = map[string]any{
				"resolutions": resolutions,
				"duration":    []int{bounds[0], bounds[1]},
			}
		}
	}
	videoModel, videoResolution := provider.ResolveVideoSelection(nil, eff)
	canvasVideoModel, canvasVideoResolution := provider.ResolveVideoSelection(nil, canvas)
	if len(videoModels) > 0 {
		if !slices.Contains(videoModels, videoModel) {
			videoModel = videoModels[0]
			videoResolution = firstVideoResolution(videoModel)
		}
		if !slices.Contains(videoModels, canvasVideoModel) {
			canvasVideoModel = videoModels[0]
			canvasVideoResolution = firstVideoResolution(canvasVideoModel)
		}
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
		"aiLimitsEnabled": !isAdmin && base.AIUsageLimitsEnabled,
		"aiLimit":         nil,
		"aiRemaining":     nil,
	}
	if !isAdmin {
		maxBytesMB := base.UserStorageMB
		if ent.Limits.StorageMB > 0 {
			maxBytesMB = ent.Limits.StorageMB
		}
		maxProjects := base.UserProjectLimit
		if ent.Limits.Projects > 0 {
			maxProjects = ent.Limits.Projects
		}
		usage["maxBytes"] = int64(maxBytesMB) * 1024 * 1024
		usage["maxProjects"] = maxProjects
	}
	// 套餐里配了「每日 AI 次数」就算作已启用限额，不必再依赖全局开关
	aiLimitsEnabled := base.AIUsageLimitsEnabled || ent.Limits.DailyAI > 0
	usage["aiLimitsEnabled"] = !isAdmin && aiLimitsEnabled
	if !isAdmin && aiLimitsEnabled {
		usedAll := h.siteAIUsage(ctx, dayStart)
		limit := base.UserDailyAILimit
		if ent.Limits.DailyAI > 0 {
			limit = ent.Limits.DailyAI
		}
		usage["aiLimit"] = limit
		remain := limit - counts.AIUsed
		if allRemain := base.TotalDailyAILimit - usedAll; allRemain < remain {
			remain = allRemain
		}
		if remain < 0 {
			remain = 0
		}
		usage["aiRemaining"] = remain
	}

	mode := base.Mode
	// 设置页要显示「文本：{提供商} · {模型}」，字段名与原版 /config 保持一致
	providerLabel := "兼容文本接口"
	if base.TextProvider == "deepseek" {
		providerLabel = "DeepSeek"
	}
	speechVoices := base.SpeechVoices
	if speechVoices == nil {
		speechVoices = []string{}
	}
	textModels := canvas.TextModels
	if len(ent.Models.Text) == 0 {
		if ids := configuredModelIDs(canvas, "text"); len(ids) > 0 {
			textModels = ids
		}
	}
	storyTextModels := textModelOptions(base, ent, requiredPricing, "story")
	// 下拉候选以套餐为准；套餐没配某一类（空 = 不限）时展示站点全部可用模型。
	// 定价只影响报价，不再决定某个模型「能不能出现」。
	imageModels := append([]string{}, ent.Models.Image...)
	if len(imageModels) == 0 {
		imageModels = configuredModelIDs(canvas, "image")
		if len(imageModels) == 0 {
			imageModels = append([]string{}, canvas.ImageModels...)
		}
	}
	speechModels := append([]string{}, ent.Models.Speech...)
	if len(speechModels) == 0 {
		speechModels = configuredModelIDs(canvas, "speech")
		if len(speechModels) == 0 {
			speechModels = append([]string{}, canvas.SpeechModels...)
		}
	}
	imageQualityOptions := map[string]provider.ImageQualityOptions{}
	for _, name := range append([]string{canvas.ImageModel}, imageModels...) {
		if options := provider.ImageQualityFor(name); len(options.Values) > 0 {
			imageQualityOptions[name] = options
		}
	}
	return gin.H{
		"version":                       "0.32.7",
		"mode":                          mode,
		"styles":                        configStyles,
		"ratios":                        configRatios,
		"videoModels":                   videoModels,
		"videoQualityOptions":           videoQualityOptions,
		"videoOptionsByWorkspace":       gin.H{"story": storyOptions, "canvas": canvasOptions},
		"videoModel":                    videoModel,
		"videoApiStyle":                 base.VideoAPIStyle,
		"videoResolution":               videoResolution,
		"videoDefaultResolutions":       eff.VideoDefaultResolutions,
		"canvasVideoModel":              canvasVideoModel,
		"canvasVideoResolution":         canvasVideoResolution,
		"canvasVideoDefaultResolutions": canvas.VideoDefaultResolutions,
		"videoPricingRequired":          requiredPricing != nil,
		"generationPricingRequired":     requiredPricing != nil,
		"textProvider":                  base.TextProvider,
		"textProviderLabel":             providerLabel,
		"promptOptimizationModel":       deepseekOptimizationModel(base),
		"textModel":                     eff.TextModel,
		"storyTextModels":               append([]string{}, storyTextModels...),
		"canvasTextModel":               canvas.TextModel,
		"canvasTextModels":              append([]string{}, textModels...),

		// 文本节点积分预估要用它算输出 token（后端 QuoteJob 就是按 TextMaxTokens 估输出）
		"textMaxTokens":       base.TextMaxTokens,
		"imageModel":          eff.ImageModel,
		"canvasImageModel":    canvas.ImageModel,
		"canvasImageModels":   append([]string{}, imageModels...),
		"speechModel":         eff.SpeechModel,
		"canvasSpeechModel":   canvas.SpeechModel,
		"canvasSpeechModels":  append([]string{}, speechModels...),
		"textModels":          textModels,
		"imageModels":         imageModels,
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
		"textReady":   eff.TextReady(),
		"imageReady":  eff.ImageReady(),
		"videoReady":  eff.VideoReady(),
		"speechReady": eff.SpeechReady(),
		"asrReady":    base.AsrReady(),
		// seedream（body.image）与 GPT Image（/images/edits）都吃参考图
		"imageReferenceReady": eff.ImageSupportsReference(),
		"voiceReady":          eff.SpeechReady(),
		"speechVoices":        speechVoices,
		"videoCatalog":        videoCatalogFor(catalogPricing, base, ent),
		// 文本 / 图片 / 配音的计价行，画布节点卡片算预估用（与 videoCatalog 同源）。
		"generationCatalog": generationCatalogFor(catalogPricing),
		// 短剧模块开关：前端导航用它决定是否显示「短剧」入口
		"dramaReady": h.dramaReady,
		// 小说库「选题书目」开关（后台「功能开关」可关）。
		// 关掉时前端连页签都不渲染；后端 /novels/catalog/* 同时 404（第二道门）。
		"novelCatalogReady": features.Current().NovelCatalog,
		"cloud":             true,
		"usage":             usage,
	}
}

func deepseekOptimizationModel(cfg *provider.Config) string {
	return selectDeepseekOptimizationModel(append([]string{cfg.TextModel}, gatewayModels(cfg)...))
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
// render 不计费；batch 按 input.targets 的条数计，其余每个任务记 1。
func countAIUnits(jobs []model.Job) int {
	total := 0
	for _, j := range jobs {
		if j.Kind == "render" {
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
	// 存储配额：对齐原项目 access.mjs reserve()——个人额度 + 全站额度双重校验，
	// 管理员不占额度。这里在落盘前拦，避免先写文件再回滚。
	if userID := middleware.UserID(c); !h.isAdminUser(userID) {
		var usedBytes, totalBytes int64
		h.db.Model(&model.MediaOwnership{}).Where("user_id = ?", userID).
			Select("COALESCE(SUM(bytes),0)").Scan(&usedBytes)
		h.db.Model(&model.MediaOwnership{}).
			Select("COALESCE(SUM(bytes),0)").Scan(&totalBytes)
		incoming := int64(len(bytesData))
		storageMB := h.cfg().UserStorageMB
		if h.billing != nil {
			// 套餐里配了存储额度就以套餐为准（0 = 沿用全局）
			if ent := h.billing.EntitlementsOf(&model.User{ID: userID}); ent.Limits.StorageMB > 0 {
				storageMB = ent.Limits.StorageMB
			}
		}
		maxBytes := int64(storageMB) * 1024 * 1024
		maxGlobal := int64(h.cfg().TotalStorageMB) * 1024 * 1024
		if (maxBytes > 0 && usedBytes+incoming > maxBytes) ||
			(maxGlobal > 0 && totalBytes+incoming > maxGlobal) {
			apperr.Fail(c, apperr.WithStatus(413, "素材存储额度不足，请联系管理员"))
			return
		}
	}

	name := mediaUID() + "." + extension
	url := "/media/" + name
	dst := filepath.Join(mediaDir, name)
	if err := os.WriteFile(dst, bytesData, 0o644); err != nil {
		apperr.Fail(c, err)
		return
	}
	if kind == "audio" {
		ok, perr := h.probeAudio(dst)
		if perr != nil || !ok {
			_ = os.Remove(dst)
			apperr.Fail(c, or2(perr, apperr.New("音频须为可播放的 MP3 / WAV / M4A / AAC，且时长不超过 10 分钟")))
			return
		}
	}
	if err := h.db.Create(&model.MediaOwnership{Name: name, UserID: middleware.UserID(c), Bytes: int64(len(bytesData))}).Error; err != nil {
		_ = os.Remove(dst)
		apperr.Fail(c, err)
		return
	}
	storage.Upload(c.Request.Context(), dst, url, storage.MimeByExt("."+extension))
	c.JSON(http.StatusCreated, gin.H{"url": url, "kind": kind})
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

func or2(err error, def error) error {
	if err != nil {
		return err
	}
	return def
}

// probeAudio 用 ffprobe 校验：必须是纯音频流，时长 0–600 秒。
func (h *WorkspaceHandler) probeAudio(path string) (bool, error) {
	ctx, cancel := contextWithTimeout(10 * time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.ffprobe, "-v", "error", "-show_streams", "-show_format", "-of", "json", path)
	out, err := cmd.Output()
	if err != nil {
		return false, apperr.New("音频校验失败，请确认文件可播放")
	}
	var probe struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(out, &probe) != nil {
		return false, nil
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
	json.Unmarshal([]byte(probe.Format.Duration), &duration)
	return hasAudio && !hasVideo && duration > 0 && duration <= 600, nil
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
