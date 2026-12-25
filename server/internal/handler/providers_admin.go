package handler

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
)

// 模型 / 密钥的后台维护接口。
//
// 以前换模型只能改 .env 再重启，运营做不了这件事。现在配置存在 provider_settings，
// 保存后立刻重建内存快照（provider.Runtime），下一个请求就用新配置 —— 不用重启、
// 不用登服务器。密钥回传时一律打码，前端原样回传打码值时不覆盖真实密钥。

// AdminProviders 读取当前生效的模型 / 密钥配置（密钥打码）。
func (h *BillingHandler) AdminProviders(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	if h.rt == nil {
		apperr.Fail(c, apperr.New("模型配置未初始化"))
		return
	}
	data, rev, cfg, err := h.savedProviderConfig(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.rt.SetSaved(cfg, rev)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, map[string]any{
		"source":       "database",
		"view":         provider.SettingsView(cfg, rev, data),
		"overrides":    maskedProviderOverrides(data),
		"capabilities": configuredModelChoices(cfg),
		"warning":      h.pricingModelWarning(cfg),
	})
}

// AdminProvidersSave 保存并**立即生效**。
//
// 语义：非空字段覆盖 .env，留空回落 .env —— 改错了把框清空保存就能恢复。
// 保存后会把新配置同步进内存快照，正在跑的任务仍用旧快照（已取走），新任务用新的。
func (h *BillingHandler) AdminProvidersSave(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	if h.rt == nil {
		apperr.Fail(c, apperr.New("模型配置未初始化"))
		return
	}
	var body struct {
		Data     map[string]any `json:"data"`
		Revision int            `json:"revision"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	patch, err := provider.NormalizeSettings(provider.SettingsData(body.Data))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if len(patch) == 0 || body.Revision < 1 {
		apperr.Fail(c, apperr.Conflict("请刷新页面读取当前模型配置后再保存。"))
		return
	}
	saved, previousRev, current, err := h.savedProviderConfig(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if previousRev != body.Revision {
		apperr.Fail(c, apperr.Conflict("模型配置已更新，请刷新页面后重新编辑；这次修改没有覆盖已保存的配置。"))
		return
	}
	data, next, err := h.candidateProviderSettings(mergeProviderPatch(saved, patch), current)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if next.BeatAPIKey != "" && (current.BeatAPIKey == "" || (patch["video"] != nil && !slices.Equal(beatAPIVideoModels(current), beatAPIVideoModels(next)))) {
		if err := provider.PrepareBeatAPIVideoSpecs(c.Request.Context(), provider.HTTPClient, next, data); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	if (patch["text"] != nil || next.BeatAPIKey != current.BeatAPIKey) && next.BeatAPIKey != "" &&
		(next.BeatAPIKey != current.BeatAPIKey || !slices.Equal(beatAPITextModels(current), beatAPITextModels(next))) {
		if err := validateBeatAPITextSelection(c.Request.Context(), next); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	if err := validateProviderSelection(next, patch); err != nil {
		apperr.Fail(c, err)
		return
	}
	rev, err := provider.SaveSettings(c.Request.Context(), h.db, user.ID, data, previousRev)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	clearGatewayModelsCache()
	invalidatePrefix(c, "config:")
	// Return values read from the DB, not the pending form or process snapshot.
	persisted, storedRev, active, err := h.savedProviderConfig(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if storedRev != rev {
		h.rt.SetSaved(active, storedRev)
		apperr.Fail(c, apperr.Conflict("模型配置刚被其他操作更新。请刷新后核对数据库中最新版本。"))
		return
	}
	h.rt.SetSaved(active, storedRev)
	if !reflect.DeepEqual(provider.VideoEndpointsSettings(next.VideoModelEndpoints), provider.VideoEndpointsSettings(active.VideoModelEndpoints)) {
		apperr.Fail(c, apperr.WithStatus(http.StatusInternalServerError, "数据库回读的单模型视频服务与提交配置不一致，请刷新核对。"))
		return
	}
	if !maps.Equal(next.VideoPlatforms, active.VideoPlatforms) {
		apperr.Fail(c, apperr.WithStatus(http.StatusInternalServerError, "数据库回读的视频平台配置与提交不一致，请刷新核对。"))
		return
	}
	if !reflect.DeepEqual(next.ModelRoutes, active.ModelRoutes) {
		apperr.Fail(c, apperr.WithStatus(http.StatusInternalServerError, "数据库回读的文本、图片或音频平台与提交不一致，请刷新核对。"))
		return
	}
	if next.ImageTimeoutSeconds != active.ImageTimeoutSeconds || !maps.Equal(next.ImageModelTimeouts, active.ImageModelTimeouts) {
		apperr.Fail(c, apperr.WithStatus(http.StatusInternalServerError, "数据库回读的图片超时配置不一致，请刷新核对。"))
		return
	}
	if !reflect.DeepEqual(next.WorkspaceModels, active.WorkspaceModels) {
		apperr.Fail(c, apperr.WithStatus(http.StatusInternalServerError, "数据库回读的创作模式模型配置不一致，请刷新核对。"))
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, map[string]any{
		"source":       "database",
		"revision":     rev,
		"view":         provider.SettingsView(active, rev, persisted),
		"overrides":    maskedProviderOverrides(persisted),
		"capabilities": configuredModelChoices(active),
		"warning":      h.pricingModelWarning(active),
	})
}

func maskedProviderOverrides(data provider.SettingsData) provider.SettingsData {
	result := provider.SettingsData{}
	for _, kind := range []string{"text", "image", "video", "speech"} {
		if fields, ok := data[kind].(map[string]any); ok {
			copyFields := make(map[string]any, len(fields))
			for field, value := range fields {
				if field == "key" || (kind == "speech" && field == "seedAudioKey") {
					value = provider.MaskKey(strOfMap(value))
				}
				if kind == "video" && field == "endpoints" {
					value = provider.MaskedVideoEndpoints(provider.NormalizeVideoEndpoints(value))
				}
				if field == "platforms" {
					// The masked, effective platform settings are already in the view.
					continue
				}
				copyFields[field] = value
			}
			result[kind] = copyFields
		}
	}
	return result
}

func mergeProviderPatch(saved, patch provider.SettingsData) provider.SettingsData {
	out := maps.Clone(saved)
	for kind, value := range patch {
		fields, _ := value.(map[string]any)
		previous, _ := saved[kind].(map[string]any)
		section := make(map[string]any, len(previous)+len(fields))
		maps.Copy(section, previous)
		maps.Copy(section, fields)
		if fields["platforms"] != nil {
			savedPlatforms, _ := previous["platforms"].(map[string]any)
			updatedPlatforms, _ := fields["platforms"].(map[string]any)
			platforms := make(map[string]any, len(savedPlatforms)+len(updatedPlatforms))
			maps.Copy(platforms, savedPlatforms)
			for id, updated := range updatedPlatforms {
				oldFields, _ := savedPlatforms[id].(map[string]any)
				newFields, _ := updated.(map[string]any)
				merged := make(map[string]any, len(oldFields)+len(newFields))
				maps.Copy(merged, oldFields)
				maps.Copy(merged, newFields)
				platforms[id] = merged
			}
			section["platforms"] = platforms
		}
		out[kind] = section
	}
	return out
}

func beatAPIVideoModels(cfg *provider.Config) []string {
	var models []string
	for _, id := range append([]string{cfg.VideoModel}, cfg.VideoModels...) {
		if id != "" && cfg.VideoPlatformEnabled(id) && cfg.VideoPlatformFor(id) == provider.BeatAPIProvider && !slices.Contains(models, id) {
			models = append(models, id)
		}
	}
	slices.Sort(models)
	return models
}

// AdminProviderCatalog queries the connection in the editor, including unsaved changes.
func (h *BillingHandler) AdminProviderCatalog(c *gin.Context) {
	if err := h.admin(middleware.CurrentUser(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	var body struct {
		Kind string         `json:"kind"`
		Data map[string]any `json:"data"`
	}
	if c.ShouldBindJSON(&body) != nil || (body.Kind != "text" && body.Kind != "image" && body.Kind != "video" && body.Kind != "speech") {
		apperr.Fail(c, apperr.New("模型类别无效"))
		return
	}
	cfg := h.cfg()
	id := strings.TrimSpace(strOfMap(body.Data["platform"]))
	effective, _ := provider.SettingsFromConfig(cfg)[body.Kind].(map[string]any)
	base, key := strOfMap(effective["base"]), strOfMap(effective["key"])
	if id != "" {
		var ok bool
		base, key, ok = cfg.PlatformConnection(body.Kind, id)
		if !ok {
			apperr.Fail(c, apperr.New("此类别不支持所选平台"))
			return
		}
	}
	if id == provider.BeatAPIProvider || (id == "" && strOfMap(body.Data["provider"]) == provider.BeatAPIProvider) {
		key := strings.TrimSpace(strOfMap(body.Data["key"]))
		if key == "" {
			key = cfg.BeatAPIKey
		}
		models, err := provider.FetchBeatAPICatalog(c.Request.Context(), provider.HTTPClient, key, body.Kind)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		if body.Kind == "text" {
			rememberGatewayModels(provider.BeatAPITextBase, key, models)
		}
		choices := make([]providerModelChoice, 0, len(models))
		for _, model := range models {
			choices = append(choices, beatAPIProviderChoice(body.Kind, model))
		}
		c.JSON(http.StatusOK, gin.H{"models": choices, "upstreamCount": len(models)})
		return
	}
	draftBase := strings.TrimSpace(strOfMap(body.Data["base"]))
	draftKey := strings.TrimSpace(strOfMap(body.Data["key"]))
	if draftKey != "" && draftKey != provider.MaskKey(key) {
		key = draftKey
	} else if draftBase != "" && !sameProviderOrigin(base, draftBase) {
		apperr.Fail(c, apperr.New("更换网关后请填写该网关的密钥，再拉取模型"))
		return
	}
	if draftBase != "" {
		base = draftBase
	}
	fetchModels := provider.FetchUpstreamModels
	if body.Kind == "speech" {
		fetchModels = provider.FetchSpeechUpstreamModels
	} else if body.Kind == "text" && isBeatAPITextGateway(base) {
		fetchModels = func(ctx context.Context, client *http.Client, _, key string) ([]provider.UpstreamModel, error) {
			return provider.FetchBeatAPICatalog(ctx, client, key, "text")
		}
	}
	models, err := fetchModels(c.Request.Context(), provider.HTTPClient, base, key)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	rememberGatewayModels(base, key, models)
	choices := []providerModelChoice{}
	for _, m := range models {
		kind := classifyUpstreamModel(m)
		if body.Kind == "speech" && kind == "unknown" {
			choice := providerChoice(body.Kind, m)
			choice.Unverified = true
			choices = append(choices, choice)
		} else if kind == body.Kind || (body.Kind == "text" && kind == "unknown") {
			choices = append(choices, providerChoice(body.Kind, m))
		}
	}
	c.JSON(http.StatusOK, gin.H{"models": choices, "upstreamCount": len(models)})
}

func sameProviderOrigin(a, b string) bool {
	x, err := url.Parse(a)
	y, otherErr := url.Parse(b)
	return err == nil && otherErr == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

type providerModelChoice struct {
	ID              string   `json:"id"`
	Resolutions     []string `json:"resolutions,omitempty"`
	Duration        []int    `json:"duration,omitempty"`
	MinDuration     int      `json:"minDuration,omitempty"`
	MaxDuration     int      `json:"maxDuration,omitempty"`
	Sizes           []string `json:"sizes,omitempty"`
	Qualities       []string `json:"qualities,omitempty"`
	Reasoning       []string `json:"reasoning,omitempty"`
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
	ParameterSource string   `json:"parameterSource,omitempty"`
	Unsupported     bool     `json:"unsupported,omitempty"`
	Unverified      bool     `json:"unverified,omitempty"`

	ReferenceImages bool `json:"referenceImages"`
	ReferenceVideos bool `json:"referenceVideos"`
	ReferenceAudios bool `json:"referenceAudios"`
	FirstFrame      bool `json:"firstFrame"`
	LastFrame       bool `json:"lastFrame"`
	MaxImages       int  `json:"maxImages,omitempty"`
	MaxVideos       int  `json:"maxVideos,omitempty"`
	MaxAudios       int  `json:"maxAudios,omitempty"`
}

func beatAPIProviderChoice(kind string, model provider.UpstreamModel) providerModelChoice {
	choice := providerChoice(kind, model)
	switch kind {
	case "video":
		if model.VideoCapability != nil {
			applyVideoCapability(&choice, *model.VideoCapability)
		}
		choice.Unsupported = len(choice.Resolutions) == 0
	case "image":
		choice.Sizes, choice.Qualities = model.Sizes, model.Qualities
	}
	return choice
}

func validateBeatAPITextSelection(ctx context.Context, cfg *provider.Config) error {
	selected := beatAPITextModels(cfg)
	if len(selected) == 0 {
		return nil
	}
	models, err := provider.FetchBeatAPICatalog(ctx, provider.HTTPClient, cfg.BeatAPIKey, "text")
	if err != nil {
		return err
	}
	for _, id := range selected {
		if !slices.ContainsFunc(models, func(model provider.UpstreamModel) bool { return model.ID == id }) {
			return apperr.New("「" + id + "」不在当前密钥开放的 BeatAPI 对话模型中，请重新拉取文本模型后选择")
		}
	}
	return nil
}

func beatAPITextModels(cfg *provider.Config) []string {
	var models []string
	for _, id := range append([]string{cfg.TextModel}, cfg.TextModels...) {
		if cfg.ModelPlatformFor("text", id) == provider.BeatAPIProvider && cfg.ModelPlatformAvailable("text", id) && !slices.Contains(models, id) {
			models = append(models, id)
		}
	}
	slices.Sort(models)
	return models
}

func applyVideoCapability(choice *providerModelChoice, capability provider.VideoCapability) {
	choice.Resolutions = append([]string{}, capability.Resolutions...)
	choice.MinDuration = capability.MinDuration
	choice.MaxDuration = capability.MaxDuration
	choice.Duration = []int{capability.MinDuration, capability.MaxDuration}
	choice.ReferenceImages = capability.ReferenceImages != nil && *capability.ReferenceImages
	choice.ReferenceVideos = capability.ReferenceVideos != nil && *capability.ReferenceVideos
	choice.ReferenceAudios = capability.ReferenceAudios != nil && *capability.ReferenceAudios
	choice.FirstFrame = capability.FirstFrame != nil && *capability.FirstFrame
	choice.LastFrame = capability.LastFrame != nil && *capability.LastFrame
	choice.MaxImages = capability.MaxImages
	choice.MaxVideos = capability.MaxVideos
	choice.MaxAudios = capability.MaxAudios
}

func upstreamModelKind(model provider.UpstreamModel) string {
	if kind := classifyUpstreamModel(model); kind != "unknown" {
		return kind
	}
	return "text"
}

func classifyUpstreamModel(model provider.UpstreamModel) string {
	if provider.IsSeedAudioModel(model.ID) {
		return "speech"
	}
	fieldsByKind := map[string][]string{
		"video": {"video-generation", "video"}, "image": {"image-generation", "image"}, "speech": {"text-to-speech", "audio/speech", "tts", "speech", "speech-generation", "speech-synthesis"},
	}
	for _, kind := range []string{"video", "image", "speech"} {
		for _, field := range fieldsByKind[kind] {
			if catalogFieldMatches(model.Kind, field) || slices.ContainsFunc(model.Endpoints, func(value string) bool { return catalogFieldMatches(value, field) }) {
				return kind
			}
		}
	}
	switch {
	case hasAnyPrefix(model.ID, videoModelPrefixes):
		return "video"
	case provider.IsGPTImageModel(model.ID) || hasAnyPrefix(model.ID, imageModelPrefixes):
		return "image"
	case hasAnyPrefix(model.ID, speechModelPrefixes):
		return "speech"
	case catalogFieldMatches(model.Kind, "asr"), catalogFieldMatches(model.Kind, "speech-to-text"),
		slices.ContainsFunc(model.Endpoints, func(value string) bool { return catalogFieldMatches(value, "audio/transcriptions") }),
		hasAnyPrefix(model.ID, []string{"whisper", "paraformer", "sensevoice", "funasr", "asr-"}),
		strings.Contains(strings.ToLower(model.ID), "embed"), strings.Contains(strings.ToLower(model.ID), "rerank"):
		return ""
	case catalogFieldMatches(model.Kind, "text"), catalogFieldMatches(model.Kind, "chat"),
		slices.ContainsFunc(model.Endpoints, func(value string) bool { return catalogFieldMatches(value, "chat/completions") }):
		return "text"
	default:
		return "unknown"
	}
}

func catalogFieldMatches(value, field string) bool {
	value = strings.ReplaceAll(strings.ToLower(strings.Trim(strings.TrimSpace(value), "/")), "_", "-")
	return value == field || strings.Contains(field, "/") && strings.HasSuffix(value, "/"+field)
}

func providerChoice(kind string, model provider.UpstreamModel) providerModelChoice {
	choice := providerModelChoice{ID: model.ID, ParameterSource: "adapter"}
	if kind == "speech" && provider.IsSeedAudioModel(model.ID) {
		choice.Unverified = !slices.ContainsFunc(model.Endpoints, func(value string) bool { return catalogFieldMatches(value, "contents/generations") })
	}
	switch kind {
	case "video":
		capability := provider.DefaultVideoCapability(model.ID)
		capability.Resolutions = provider.CatalogChoices(capability.Resolutions, model.Resolutions)
		applyVideoCapability(&choice, capability)
		choice.Unsupported = len(choice.Resolutions) == 0
	case "image":
		options := provider.ImageQualityFor(model.ID)
		if options.Parameter == "size" {
			choice.Sizes = provider.CatalogChoices(options.Values, model.Sizes)
		} else if options.Parameter == "quality" {
			choice.Qualities = provider.CatalogChoices(options.Values, model.Qualities)
			choice.Sizes = provider.CatalogChoices([]string{"auto", "1024x1024", "1536x1024", "1024x1536", "1920x1088", "1088x1920"}, model.Sizes)
		} else {
			choice.Sizes = model.Sizes
		}
	case "text":
		choice.Reasoning = model.Reasoning
		choice.MaxOutputTokens = model.MaxOutputTokens
	}
	if len(model.Resolutions)+len(model.Sizes)+len(model.Qualities)+len(model.Reasoning) > 0 || model.MaxOutputTokens > 0 {
		choice.ParameterSource = "upstream"
	}
	return choice
}

func configuredModelChoices(cfg *provider.Config) map[string]map[string]providerModelChoice {
	result := map[string]map[string]providerModelChoice{}
	for kind, ids := range map[string][]string{
		"text": {cfg.TextModel}, "image": {cfg.ImageModel}, "speech": {cfg.SpeechModel},
		"video": append([]string{cfg.VideoModel}, cfg.VideoModels...),
	} {
		result[kind] = map[string]providerModelChoice{}
		for _, id := range ids {
			if id == "" {
				continue
			}
			choice := providerChoice(kind, provider.UpstreamModel{ID: id})
			if kind == "video" {
				applyVideoCapability(&choice, cfg.VideoModelCapability(id))
				choice.Unsupported = len(choice.Resolutions) == 0
			}
			if kind == "image" && cfg.ModelPlatformFor("image", id) == provider.BeatAPIProvider {
				choice.Sizes, choice.Qualities = nil, nil
				options := cfg.ImageModelQuality(id)
				if options.Parameter == "size" {
					choice.Sizes = options.Values
				} else {
					choice.Qualities = options.Values
				}
			}
			result[kind][id] = choice
		}
	}
	return result
}

func validateProviderSelection(cfg *provider.Config, data provider.SettingsData) error {
	for _, scope := range []string{"story", "canvas"} {
		if _, changed := data[scope+"Models"]; !changed {
			continue
		}
		for _, kind := range []string{"text", "image", "video", "speech"} {
			policy := cfg.WorkspaceModelPolicy(scope, kind)
			if !policy.Configured() {
				continue
			}
			available := configuredModelIDs(cfg, kind)
			for _, id := range append([]string{policy.Model}, policy.Models...) {
				if id != "" && !slices.Contains(available, id) {
					return apperr.New("模型「" + id + "」尚未接入，请先在通用设置中启用")
				}
			}
		}
	}
	for _, selection := range []struct{ kind, model string }{
		{"text", cfg.TextModel}, {"image", cfg.ImageModel}, {"speech", cfg.SpeechModel},
	} {
		if _, changed := data[selection.kind]; changed && cfg.ModelPlatformFor(selection.kind, selection.model) == provider.BeatAPIProvider && cfg.ModelPlatformAvailable(selection.kind, selection.model) {
			if err := cfg.AssertReady(selection.kind); err != nil {
				return err
			}
		}
	}
	if sec, ok := data["video"].(map[string]any); ok {
		if _, bindingsChanged := sec["endpoints"]; bindingsChanged {
			for id, endpoint := range cfg.VideoModelEndpoints {
				if endpoint.Platform != "" {
					if err := provider.ValidateVideoPlatformModel(endpoint.Platform, id); err != nil {
						return err
					}
				}
			}
		}
		if resolution := strOfMap(sec["resolution"]); resolution != "" && cfg.VideoModelEnabled(cfg.VideoModel) {
			if err := cfg.ValidateVideoSelection(cfg.VideoModel, strings.ToLower(resolution)); err != nil {
				return err
			}
		}
	}
	if _, ok := data["image"]; ok {
		for _, selection := range []struct{ label, model string }{
			{"元素编辑", cfg.CanvasElementEditModel},
			{"多角度", cfg.CanvasAngleImageModel},
		} {
			if selection.model == "" {
				continue
			}
			if selection.model != cfg.ImageModel && !slices.Contains(cfg.ImageModels, selection.model) {
				return apperr.New(selection.label + "默认模型必须是已启用的图片模型，请在「画布功能与限制」调整")
			}
			selected := *cfg
			selected.ImageModel = selection.model
			if !selected.ImageSupportsReference() {
				return apperr.New(selection.label + "默认模型必须支持参考图")
			}
		}
	}
	if data["image"] != nil && cfg.ImageQuality != "" {
		options := cfg.ImageModelQuality(cfg.ImageModel)
		if options.Parameter != "quality" {
			return apperr.New("当前图片模型请使用尺寸档位设置画质")
		}
		if _, err := options.Resolve(cfg.ImageQuality, ""); err != nil {
			return err
		}
	}
	return nil
}

// AdminProvidersTest 用「候选配置」真发一次最小请求，验证地址/密钥/模型可用。
//
// 换模型最怕「后台保存成功，一生成就 401/404」——这里让运营自己点一下就知道。
// 不改任何状态：候选配置只在内存里构造。
func (h *BillingHandler) AdminProvidersTest(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	if h.rt == nil {
		apperr.Fail(c, apperr.New("模型配置未初始化"))
		return
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	data, err := provider.NormalizeSettings(provider.SettingsData(body.Data))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	saved, _, current, err := h.savedProviderConfig(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	_, next, err := h.candidateProviderSettings(mergeProviderPatch(saved, data), current)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	out, err := provider.TestText(c.Request.Context(), provider.HTTPClient, next)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	out["model"] = next.TextModel
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) candidateProviderSettings(data provider.SettingsData, current *provider.Config) (provider.SettingsData, *provider.Config, error) {
	base, err := h.buildConfig(data)
	if err != nil {
		return nil, nil, err
	}
	currentFields := provider.SettingsFromConfig(current)
	nextFields := provider.SettingsFromConfig(base)
	for _, kind := range []string{"text", "image", "video", "speech"} {
		section, ok := data[kind].(map[string]any)
		if !ok {
			continue
		}
		prior, _ := currentFields[kind].(map[string]any)
		next, _ := nextFields[kind].(map[string]any)
		key := strOfMap(section["key"])
		oldKey := strOfMap(prior["key"])
		if oldKey != "" && !sameProviderOrigin(strOfMap(prior["base"]), strOfMap(next["base"])) &&
			(key == "" || key == provider.MaskKey(oldKey) || strings.Contains(key, "…")) {
			return nil, nil, apperr.New("更换网关后请填写该网关的密钥")
		}
	}
	data = provider.MergeMaskedKeys(data, current)
	if err := provider.MergePlatformKeys(data, current); err != nil {
		return nil, nil, err
	}
	provider.ApplySettings(base, data)
	return data, base, nil
}

func (h *BillingHandler) savedProviderConfig(c *gin.Context) (provider.SettingsData, int, *provider.Config, error) {
	data, revision, err := provider.LoadSettings(c.Request.Context(), h.db)
	if err != nil {
		_ = c.Error(err)
		return nil, 0, nil, apperr.WithStatus(http.StatusServiceUnavailable, "暂时无法读取已保存的模型配置，未使用默认配置替代，请稍后刷新。")
	}
	cfg, err := h.buildConfig(data)
	return data, revision, cfg, err
}

// buildConfig .env 基线 + 后台覆盖 → 一份新的 Config（不碰运行时快照）。
func (h *BillingHandler) buildConfig(data provider.SettingsData) (*provider.Config, error) {
	base, err := provider.LoadConfig()
	if err != nil {
		return nil, apperr.New("读取基础配置失败：" + err.Error())
	}
	provider.ApplySettings(base, data)
	return base, nil
}

// pricingModelWarning names the default models and modes with no matching price.
func (h *BillingHandler) pricingModelWarning(cfg *provider.Config) string {
	if cfg == nil {
		return ""
	}
	pricing := h.generationPricing(h.pricing.Load(), cfg)
	modes := []struct{ key, label string }{{"whole", "整剧"}, {"episodic", "逐集"}, {"canvas", "画布"}}
	var missing []string
	for _, mode := range modes {
		active := generationConfig(cfg, billing.DefaultEntitlements(), nil, mode.key)
		models := []struct{ kind, label, id string }{
			{"text", "文本", active.TextModel}, {"image", "图片", active.ImageModel},
			{"video", "视频", active.VideoModel}, {"speech", "配音", active.SpeechModel},
		}
		for _, model := range models {
			if model.id == "" {
				continue
			}
			var resolutions []string
			if model.kind == "video" {
				resolutions = active.VideoModelResolutions(model.id)
			}
			if !billing.HasModelPrice(pricing, model.kind, model.id, mode.key, resolutions) {
				missing = append(missing, mode.label+"默认"+model.label+"模型「"+model.id+"」缺少模型专价或统一价。")
			}
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return strings.Join(missing, "\n") +
		"\n有本模式可用价目时，任务按该价目报价。没有可用价目时，付费任务无法提交。" +
		"\n请在「一键创作」或「画布创作」的「模型与计费」设置对应价目。"
}
