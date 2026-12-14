package handler

import (
	"net/http"
	"net/url"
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
	data, rev := provider.LoadSettings(h.db)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, map[string]any{
		"view":         provider.SettingsView(h.cfg(), rev),
		"overrides":    maskedProviderOverrides(data),
		"capabilities": configuredModelChoices(h.cfg()),
		"warning":      h.pricingModelWarning(h.cfg()),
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
	data, next, err := h.candidateProviderSettings(data)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := validateProviderSelection(next, data); err != nil {
		apperr.Fail(c, err)
		return
	}
	rev, err := provider.SaveSettings(h.db, user.ID, data)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.rt.Set(next)
	clearGatewayModelsCache()
	invalidatePrefix(c, "config:")
	c.JSON(http.StatusOK, map[string]any{
		"revision":     rev,
		"view":         provider.SettingsView(next, rev),
		"overrides":    maskedProviderOverrides(data),
		"capabilities": configuredModelChoices(next),
		"warning":      h.pricingModelWarning(next),
	})
}

func maskedProviderOverrides(data provider.SettingsData) provider.SettingsData {
	result := provider.SettingsData{}
	for _, kind := range []string{"text", "image", "video", "speech"} {
		if fields, ok := data[kind].(map[string]any); ok {
			copyFields := make(map[string]any, len(fields))
			for field, value := range fields {
				if field == "key" {
					value = provider.MaskKey(strOfMap(value))
				}
				copyFields[field] = value
			}
			result[kind] = copyFields
		}
	}
	return result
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
	effective, _ := provider.SettingsFromConfig(cfg)[body.Kind].(map[string]any)
	base, key := strOfMap(effective["base"]), strOfMap(effective["key"])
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
	models, err := provider.FetchUpstreamModels(c.Request.Context(), provider.HTTPClient, base, key)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	rememberGatewayModels(base, key, models)
	choices := []providerModelChoice{}
	for _, m := range models {
		if upstreamModelKind(m) == body.Kind {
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
	Sizes           []string `json:"sizes,omitempty"`
	Qualities       []string `json:"qualities,omitempty"`
	Reasoning       []string `json:"reasoning,omitempty"`
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
	ParameterSource string   `json:"parameterSource,omitempty"`
	Unsupported     bool     `json:"unsupported,omitempty"`
}

func upstreamModelKind(model provider.UpstreamModel) string {
	fieldsByKind := map[string][]string{
		"video": {"video-generation", "video"}, "image": {"image-generation", "image"}, "speech": {"text-to-speech", "audio/speech", "tts", "speech"},
	}
	for _, kind := range []string{"video", "image", "speech"} {
		for _, field := range fieldsByKind[kind] {
			if model.Kind == field || slicesContainsFold(model.Endpoints, field) {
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
	case strings.Contains(strings.ToLower(model.ID), "embed"), strings.Contains(strings.ToLower(model.ID), "rerank"):
		return ""
	default:
		return "text"
	}
}

func slicesContainsFold(values []string, value string) bool {
	for _, candidate := range values {
		if strings.EqualFold(candidate, value) {
			return true
		}
	}
	return false
}

func providerChoice(kind string, model provider.UpstreamModel) providerModelChoice {
	choice := providerModelChoice{ID: model.ID, ParameterSource: "adapter"}
	switch kind {
	case "video":
		choice.Resolutions = provider.CatalogChoices(provider.VideoResolutions(model.ID), model.Resolutions)
		if len(choice.Resolutions) > 0 {
			duration := provider.CatalogVideoDuration(model.ID)
			choice.Duration = duration[:]
		}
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
			if id != "" {
				result[kind][id] = providerChoice(kind, provider.UpstreamModel{ID: id})
			}
		}
	}
	return result
}

func validateProviderSelection(cfg *provider.Config, data provider.SettingsData) error {
	if sec, ok := data["video"].(map[string]any); ok && cfg.VideoProvider != "" && cfg.VideoProvider != "none" {
		if resolution := strOfMap(sec["resolution"]); resolution != "" {
			if err := cfg.ValidateVideoSelection(cfg.VideoModel, strings.ToLower(resolution)); err != nil {
				return err
			}
		}
	}
	if cfg.ImageQuality != "" {
		options := provider.ImageQualityFor(cfg.ImageModel)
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
	_, next, err := h.candidateProviderSettings(data)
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

func (h *BillingHandler) candidateProviderSettings(data provider.SettingsData) (provider.SettingsData, *provider.Config, error) {
	current := h.cfg()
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
	provider.ApplySettings(base, data)
	return data, base, nil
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

// pricingModelWarning 提醒「换了模型但计价表里没有它」。
//
// 文本类目缺同模型规则时会退化到同类目规则（能跑，但单价可能不对）；
// 图片/视频/配音不退化，会直接 409 点名模型 —— 这两种都值得在保存时提醒一句。
func (h *BillingHandler) pricingModelWarning(cfg *provider.Config) string {
	if cfg == nil {
		return ""
	}
	rules := billing.RulesOf(h.generationPricing(h.pricing.Load(), cfg))
	has := func(kind, model string) bool {
		for _, r := range rules {
			rm, ok := r.(map[string]any)
			if !ok {
				continue
			}
			if strOfMap(rm["kind"]) == kind && strOfMap(rm["model"]) == model {
				return true
			}
		}
		return false
	}
	missing := []string{}
	if cfg.TextModel != "" && !has("outline", cfg.TextModel) && !has("shots", cfg.TextModel) {
		missing = append(missing, "文本")
	}
	if cfg.ImageModel != "" && !has("image", cfg.ImageModel) && !has("shot-image", cfg.ImageModel) {
		missing = append(missing, "图片")
	}
	if cfg.VideoModel != "" && !has("video", cfg.VideoModel) {
		missing = append(missing, "视频")
	}
	if cfg.SpeechModel != "" && !has("speech", cfg.SpeechModel) && !has("speech", cfg.SpeechGatewayModel) {
		missing = append(missing, "配音")
	}
	if len(missing) == 0 {
		return ""
	}
	msg := "当前模型还没有积分计价规则："
	for i, m := range missing {
		if i > 0 {
			msg += "、"
		}
		msg += m
	}
	return msg + "。普通用户将优先使用本工作区已有计价的可用模型。请在「模型计价」中为这些模型配置价格。"
}
