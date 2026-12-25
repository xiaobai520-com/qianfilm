package provider

import (
	"context"
	"maps"
	"strings"

	"qianfilm/internal/apperr"
)

// ModelPlatformRoutes are scoped to a capability. One upstream can be on for
// text and off for audio without requiring duplicate model IDs or credentials
// for the shared BeatAPI account.
type ModelPlatformRoutes struct {
	Platforms map[string]PlatformSettings
	Bindings  map[string]string
}

var modelPlatformCatalog = map[string]map[string]platformSpec{
	"text": {
		"yuanjet":    {label: "艺源（Yuanjet）", provider: "compatible"},
		"beatapi":    {label: "BeatAPI", provider: BeatAPIProvider},
		"deepseek":   {label: "DeepSeek 直连", provider: "deepseek"},
		"compatible": {label: "其他兼容网关", provider: "compatible"},
	},
	"image": {
		"yuanjet":    {label: "艺源（Yuanjet）", provider: "compatible"},
		"beatapi":    {label: "BeatAPI", provider: BeatAPIProvider},
		"seedream":   {label: "Seedream 直连", provider: "seedream"},
		"compatible": {label: "其他兼容网关", provider: "compatible"},
	},
	"speech": {
		"yuanjet":    {label: "艺源（Yuanjet）"},
		"beatapi":    {label: "BeatAPI", provider: BeatAPIProvider},
		"seed-audio": {label: "Seed-Audio 方舟直连"},
		"compatible": {label: "其他兼容网关"},
	},
}

func platformCatalog(kind string) map[string]platformSpec {
	if kind == "video" {
		return videoPlatformSpecs
	}
	return modelPlatformCatalog[kind]
}

// PlatformConnection serves the admin catalog without doing generation or using
// an unrelated legacy key for a different platform.
func (c *Config) PlatformConnection(kind, id string) (base, key string, ok bool) {
	if _, ok = platformCatalog(kind)[id]; !ok {
		return "", "", false
	}
	if id == BeatAPIProvider {
		if kind == "text" {
			return BeatAPITextBase, c.BeatAPIKey, true
		}
		return BeatAPIMediaBase, c.BeatAPIKey, true
	}
	settings := platformSettingsFor(c.platformsFor(kind), id)
	return settings.Base, settings.Key, true
}

func (c *Config) platformsFor(kind string) map[string]PlatformSettings {
	if kind == "video" {
		return c.VideoPlatforms
	}
	return c.ModelRoutes[kind].Platforms
}

func normalizeModelBindings(kind string, raw any) (map[string]string, error) {
	var items map[string]any
	switch value := raw.(type) {
	case map[string]any:
		items = value
	case map[string]string:
		items = make(map[string]any, len(value))
		for model, id := range value {
			items[model] = id
		}
	default:
		return nil, apperr.New("模型平台绑定格式不正确")
	}
	if len(items) > 1000 {
		return nil, apperr.New("此类别的模型平台绑定过多")
	}
	bindings := map[string]string{}
	for rawModel, rawID := range items {
		model := strings.TrimSpace(rawModel)
		id, ok := rawID.(string)
		id = strings.TrimSpace(id)
		if !ok || model == "" || len([]rune(model)) > 120 {
			return nil, apperr.New("模型平台绑定格式不正确")
		}
		if id == "" {
			continue
		}
		if err := validateModelPlatform(kind, model, id); err != nil {
			return nil, err
		}
		if _, exists := bindings[model]; exists {
			return nil, apperr.New("模型平台绑定重复")
		}
		bindings[model] = id
	}
	return bindings, nil
}

func legacyModelPlatform(kind, model, adapter, base string) string {
	host := strings.ToLower(hostOf(base))
	switch {
	case adapter == BeatAPIProvider || kind == "text" && host == "direct.beatapi.io":
		return BeatAPIProvider
	case host == "api.yuanjet.com" || strings.HasSuffix(host, ".yuanjet.com"):
		return "yuanjet"
	case kind == "text" && adapter == "deepseek":
		return "deepseek"
	case kind == "image" && adapter == "seedream":
		return "seedream"
	case kind == "speech" && IsSeedAudioModel(model) && isArkAudioHost(host):
		return "seed-audio"
	default:
		return "compatible"
	}
}

func (c *Config) readModelRoutes(kind string, section map[string]any) {
	catalog := platformCatalog(kind)
	label := func(id string) string { return catalog[id].label }
	base, key := strOf(section["base"]), strOf(section["key"])
	id := legacyModelPlatform(kind, strOf(section["model"]), strOf(section["provider"]), base)
	platforms := map[string]PlatformSettings{}
	// Prefill a platform from the database's old connection, never an env-only key.
	if id != BeatAPIProvider && base != "" && key != "" {
		platforms[id] = PlatformSettings{Enabled: true, Base: base, Key: key}
	}
	bindings, _ := normalizeModelBindings(kind, section["bindings"])
	c.ModelRoutes = maps.Clone(c.ModelRoutes)
	if c.ModelRoutes == nil {
		c.ModelRoutes = map[string]ModelPlatformRoutes{}
	}
	c.ModelRoutes[kind] = ModelPlatformRoutes{
		Platforms: readPlatformSettings(section["platforms"], platforms, label), Bindings: bindings,
	}
}

func (c *Config) modelPlatformView(kind string) map[string]any {
	base := BeatAPIMediaBase
	if kind == "text" {
		base = BeatAPITextBase
	}
	return c.platformSettingsView(platformCatalog(kind), c.platformsFor(kind), base)
}

func (c *Config) legacyPlatformFor(kind, model string) string {
	switch kind {
	case "text":
		return legacyModelPlatform(kind, model, c.TextProvider, c.TextBase)
	case "image":
		return legacyModelPlatform(kind, model, c.ImageProvider, c.ImageBase)
	case "speech":
		return legacyModelPlatform(kind, model, c.SpeechProvider, c.SpeechBase)
	}
	return ""
}

func (c *Config) ModelPlatformFor(kind, model string) string {
	if kind == "video" {
		return c.VideoPlatformFor(model)
	}
	if c.resumeMediaKind == kind {
		return BeatAPIProvider
	}
	return videoSetting(c.ModelRoutes[kind].Bindings[model], c.legacyPlatformFor(kind, model))
}

func validateModelPlatform(kind, model, id string) error {
	spec, ok := platformCatalog(kind)[id]
	if !ok {
		return apperr.New("模型绑定的平台不支持此类别")
	}
	if kind == "image" && id == BeatAPIProvider {
		if _, ok := beatAPIImages[model]; !ok {
			return apperr.Conflict("请选择已适配的 BeatAPI 图片模型")
		}
	}
	if kind == "speech" && ((id == BeatAPIProvider && model != beatAPISpeechModel) || (id == "seed-audio" && !IsSeedAudioModel(model))) {
		return apperr.Conflict("音频模型不支持绑定到「" + spec.label + "」")
	}
	return nil
}

func (c *Config) CheckModelPlatform(kind, model string) error {
	if kind == "video" {
		return c.CheckVideoPlatform(model)
	}
	id := c.ModelPlatformFor(kind, model)
	settings := platformSettingsFor(c.platformsFor(kind), id)
	label := platformCatalog(kind)[id].label
	if c.resumeMediaKind != kind && !settings.Enabled {
		return apperr.Conflict("所选模型的平台「" + label + "」已关闭")
	}
	if c.ModelRoutes[kind].Bindings[model] == "" && c.resumeMediaKind != kind {
		return nil // Legacy service readiness checks are unchanged.
	}
	if err := validateModelPlatform(kind, model, id); err != nil {
		return err
	}
	if id == BeatAPIProvider {
		if c.BeatAPIKey != "" {
			return nil
		}
	} else if validBase(settings.Base) && settings.Key != "" {
		return nil
	}
	return apperr.Conflict("平台「" + label + "」尚未配齐地址和密钥")
}

func (c *Config) ModelPlatformAvailable(kind, model string) bool {
	return model != "" && c.CheckModelPlatform(kind, model) == nil
}

func (c *Config) SpeechVoicesForModel(model string) []string {
	selected := c.ForModelPlatform("speech", model)
	if IsSeedAudioModel(model) {
		return selected.SeedAudioVoiceIDs()
	}
	return selected.SpeechVoices
}

func (c *Config) HasModelPlatformRouting() bool {
	for _, routes := range c.ModelRoutes {
		if len(routes.Bindings) != 0 {
			return true
		}
		for _, platform := range routes.Platforms {
			if !platform.Enabled {
				return true
			}
		}
	}
	return false
}

// ForModelPlatform applies the chosen connection only to a request-local copy.
func (c *Config) ForModelPlatform(kind, model string) *Config {
	if c == nil || (c.ModelRoutes[kind].Bindings[model] == "" && c.resumeMediaKind != kind) {
		return c
	}
	id := c.ModelPlatformFor(kind, model)
	spec, settings := platformCatalog(kind)[id], platformSettingsFor(c.platformsFor(kind), id)
	out := *c
	switch kind {
	case "text":
		out.TextProvider, out.TextBase, out.TextKey = spec.provider, settings.Base, settings.Key
	case "image":
		out.ImageProvider, out.ImageBase, out.ImageKey = spec.provider, settings.Base, settings.Key
		// Seedream models keep their native request body on compatible gateways.
		if id != BeatAPIProvider && strings.HasPrefix(strings.TrimPrefix(strings.ToLower(model), "doubao-"), "seedream") {
			out.ImageProvider = "seedream"
		}
	case "speech":
		out.SpeechProvider, out.SpeechBase, out.SpeechKey = spec.provider, settings.Base, settings.Key
		if id == BeatAPIProvider {
			out.SpeechVoices = beatAPISpeechVoices(c.SpeechVoices)
		} else if c.SpeechProvider == BeatAPIProvider {
			out.SpeechVoices = c.savedSpeechVoices
			if len(out.SpeechVoices) == 0 {
				out.SpeechVoices = MergeCatalogVoices(c.SpeechVoices)
			}
		}
		if !videoSameOrigin(c.SpeechBase, out.SpeechBase) {
			out.SpeechGatewayModel = ""
		}
	}
	return &out
}

// Only BeatAPI has asynchronous image/audio tasks. Continue on that adapter
// after a switch or rebind; runBeatAPITask verifies the existing checkpoint.
func (c *Config) mediaRunConfig(ctx context.Context, kind, model, taskKind string) *Config {
	if RemoteTaskID(beatAPIJobOptions(ctx, taskKind).Resume) != "" {
		copy := *c
		copy.resumeMediaKind = kind
		c = &copy
	}
	return c.ForModelPlatform(kind, model)
}
