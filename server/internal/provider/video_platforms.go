package provider

import (
	"net/url"
	"strings"

	"qianfilm/internal/apperr"
)

type PlatformSettings struct {
	Enabled bool
	Base    string
	Key     string
}

type VideoPlatformSettings = PlatformSettings

type platformSpec struct{ label, provider, style string }

var videoPlatformSpecs = map[string]platformSpec{
	"yuanjet":   {"艺源（Yuanjet）", "seedance", "yuanjet"},
	"sand":      {"Sand.ai", "seedance", "sand"},
	"beatapi":   {"BeatAPI", BeatAPIProvider, "native"},
	"seedance":  {"Seedance 原生直连", "seedance", "native"},
	"dashscope": {"DashScope 直连", "dashscope", "native"},
}

func KnownVideoPlatform(id string) bool {
	_, ok := videoPlatformSpecs[id]
	return ok
}

func VideoPlatformLabel(id string) string { return videoPlatformSpecs[id].label }

func normalizedVideoPlatforms(raw any) (map[string]any, error) {
	return normalizePlatformSettings(raw, VideoPlatformLabel)
}

func normalizePlatformSettings(raw any, label func(string) string) (map[string]any, error) {
	input, ok := raw.(map[string]any)
	if !ok {
		return nil, apperr.New("平台配置格式不正确")
	}
	output := make(map[string]any, len(input))
	for id, value := range input {
		fields, ok := value.(map[string]any)
		if !ok || label(id) == "" {
			return nil, apperr.New("平台不存在或配置格式不正确")
		}
		settings := map[string]any{}
		if value, exists := fields["enabled"]; exists {
			enabled, ok := value.(bool)
			if !ok {
				return nil, apperr.New("平台开关格式不正确")
			}
			settings["enabled"] = enabled
		}
		// BeatAPI uses the shared, database-backed key and its fixed media endpoint.
		if id != BeatAPIProvider {
			if value, exists := fields["base"]; exists {
				base, ok := value.(string)
				base = strings.TrimRight(strings.TrimSpace(base), "/")
				if !ok || (base != "" && !validBase(base)) {
					return nil, apperr.New(label(id) + "的接口地址无效")
				}
				settings["base"] = base
			}
			if value, exists := fields["key"]; exists {
				key, ok := value.(string)
				key = strings.TrimSpace(key)
				if !ok || len(key) > 1024 || strings.ContainsAny(key, "\r\n\t ") {
					return nil, apperr.New(label(id) + "的密钥格式不正确")
				}
				settings["key"] = key
			}
		}
		output[id] = settings
	}
	return output, nil
}

func readVideoPlatforms(video map[string]any) map[string]VideoPlatformSettings {
	// Give upgrades the previous connection when a platform has one unambiguous
	// configuration. Read legacy settings here only from the persisted video JSON.
	return readPlatformSettings(video["platforms"], legacyVideoPlatforms(video), VideoPlatformLabel)
}

func readPlatformSettings(raw any, platforms map[string]PlatformSettings, label func(string) string) map[string]PlatformSettings {
	if raw, ok := raw.(map[string]any); ok {
		for id, item := range raw {
			fields, ok := item.(map[string]any)
			if !ok || label(id) == "" {
				continue
			}
			settings, exists := platforms[id]
			if !exists {
				settings.Enabled = true
			}
			if enabled, ok := fields["enabled"].(bool); ok {
				settings.Enabled = enabled
			}
			if id != BeatAPIProvider {
				if base, ok := fields["base"].(string); ok {
					if !videoSameOrigin(base, settings.Base) {
						settings.Key = ""
					}
					settings.Base = base
				}
				if key, ok := fields["key"].(string); ok {
					settings.Key = key
				}
			}
			platforms[id] = settings
		}
	}
	return platforms
}

func legacyVideoPlatforms(video map[string]any) map[string]VideoPlatformSettings {
	platforms := map[string]VideoPlatformSettings{}
	conflicts := map[string]bool{}
	base, key := strOf(video["base"]), strOf(video["key"])
	provider, style := strOf(video["provider"]), strOf(video["apiStyle"])
	add := func(id, address, token string) {
		if id == "" || id == BeatAPIProvider || address == "" || token == "" || conflicts[id] {
			return
		}
		candidate := VideoPlatformSettings{Enabled: true, Base: address, Key: token}
		if previous, ok := platforms[id]; ok && previous != candidate {
			conflicts[id] = true
			delete(platforms, id)
			return
		}
		platforms[id] = candidate
	}
	add(legacyVideoPlatform(strOf(video["model"]), provider, style), base, key)
	for model, endpoint := range NormalizeVideoEndpoints(video["endpoints"]) {
		if endpoint.Platform != "" {
			continue
		}
		address, token := videoSetting(endpoint.Base, base), endpoint.Key
		if token == "" && videoSameOrigin(address, base) {
			token = key
		}
		add(legacyVideoPlatform(model, videoSetting(endpoint.Provider, provider), videoSetting(endpoint.APIStyle, style)), address, token)
	}
	return platforms
}

func platformSettingsMap(platforms map[string]PlatformSettings, masked bool) map[string]any {
	output := make(map[string]any, len(platforms))
	for id, settings := range platforms {
		fields := map[string]any{"enabled": settings.Enabled}
		if id != BeatAPIProvider {
			fields["base"] = settings.Base
			fields["key"] = settings.Key
			if masked {
				fields["key"] = MaskKey(settings.Key)
				fields["keySet"] = settings.Key != ""
			}
		}
		output[id] = fields
	}
	return output
}

func (c *Config) videoPlatformView() map[string]any {
	return c.platformSettingsView(videoPlatformSpecs, c.VideoPlatforms, BeatAPIMediaBase)
}

func (c *Config) platformSettingsView(specs map[string]platformSpec, configured map[string]PlatformSettings, beatBase string) map[string]any {
	platforms := make(map[string]PlatformSettings, len(specs))
	for id := range specs {
		platforms[id] = platformSettingsFor(configured, id)
	}
	view := platformSettingsMap(platforms, true)
	for id, raw := range view {
		fields := raw.(map[string]any)
		fields["label"] = specs[id].label
		if id == BeatAPIProvider {
			fields["base"] = beatBase
			fields["keySet"] = c.BeatAPIKey != ""
		}
	}
	return view
}

func videoSameOrigin(left, right string) bool {
	a, errA := url.Parse(left)
	b, errB := url.Parse(right)
	return errA == nil && errB == nil && a.Host != "" && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// MergePlatformKeys keeps a saved key on an unchanged origin, never when
// the administrator points that platform at a different gateway.
func MergePlatformKeys(data SettingsData, current *Config) error {
	for _, kind := range []string{"text", "image", "speech", "video"} {
		section, _ := data[kind].(map[string]any)
		platforms, _ := section["platforms"].(map[string]any)
		if err := mergePlatformKeys(platforms, current.platformsFor(kind), platformCatalog(kind)); err != nil {
			return err
		}
	}
	return nil
}

func mergePlatformKeys(platforms map[string]any, current map[string]PlatformSettings, specs map[string]platformSpec) error {
	for id, item := range platforms {
		if id == BeatAPIProvider {
			continue
		}
		fields, _ := item.(map[string]any)
		old := platformSettingsFor(current, id)
		base := old.Base
		if value, ok := fields["base"].(string); ok {
			base = value
		}
		key := strOf(fields["key"])
		if key == "" || key == old.Key || key == MaskKey(old.Key) || strings.Contains(key, "…") {
			if old.Key != "" && base != "" && !videoSameOrigin(base, old.Base) {
				return apperr.New("更换「" + specs[id].label + "」地址后请填写新地址的密钥")
			}
			key = old.Key
		}
		fields["base"], fields["key"] = base, key
	}
	return nil
}

func legacyVideoPlatform(model, provider, style string) string {
	// Match the pre-existing adapter selection for projects without a platform binding.
	switch {
	case provider == BeatAPIProvider:
		return BeatAPIProvider
	case happywanRe.MatchString(model):
		return "dashscope"
	case style == "sand" && (model == "" || museVideoRe.MatchString(model)):
		return "sand"
	case provider == "seedance" && style == "yuanjet", style == "yuanjet" && museVideoRe.MatchString(model):
		return "yuanjet"
	case provider == "seedance":
		return "seedance"
	case provider == "dashscope":
		return "dashscope"
	default:
		return ""
	}
}

func (c *Config) videoPlatformSettings(id string) VideoPlatformSettings {
	return platformSettingsFor(c.VideoPlatforms, id)
}

func platformSettingsFor(platforms map[string]PlatformSettings, id string) PlatformSettings {
	if settings, exists := platforms[id]; exists {
		return settings
	}
	return PlatformSettings{Enabled: true}
}

func (c *Config) VideoPlatformFor(model string) string {
	selected := c.ForVideoModel(model)
	if selected.videoRoutePlatform != "" {
		return selected.videoRoutePlatform
	}
	return legacyVideoPlatform(model, selected.VideoProvider, selected.VideoAPIStyle)
}

func (c *Config) VideoPlatformEnabled(model string) bool {
	if c.videoRouteResume && c.videoRouteModel == model {
		return true
	}
	return c.videoPlatformSettings(c.VideoPlatformFor(model)).Enabled
}

func (c *Config) CheckVideoPlatform(model string) error {
	selected := c.ForVideoModel(model)
	id := selected.VideoPlatformFor(model)
	if !selected.VideoPlatformEnabled(model) {
		return apperr.Conflict("所选模型的视频平台「" + VideoPlatformLabel(id) + "」已关闭")
	}
	if selected.videoRouteBound {
		if err := ValidateVideoPlatformModel(id, model); err != nil {
			return err
		}
		if !selected.boundVideoConnectionReady() {
			return apperr.Conflict("视频平台「" + VideoPlatformLabel(id) + "」尚未配齐地址和密钥")
		}
	}
	return nil
}

func (c *Config) boundVideoConnectionReady() bool {
	if c.VideoProvider == BeatAPIProvider {
		return c.BeatAPIKey != ""
	}
	return validBase(c.VideoBase) && c.VideoKey != ""
}

func ValidateVideoPlatformModel(platform, model string) error {
	seedance := cdanceVideoModelRe.MatchString(model) || isArkSeedance(model)
	var supported bool
	switch platform {
	case BeatAPIProvider:
		return nil // BeatAPI uses its own catalog to validate model support.
	case "yuanjet":
		supported = seedance || museVideoRe.MatchString(model) || model == "minimax-h3"
	case "sand":
		supported = museVideoRe.MatchString(model)
	case "seedance":
		supported = seedance
	case "dashscope":
		supported = happywanRe.MatchString(model) || wan27Re.MatchString(model)
	}
	if !supported {
		return apperr.Conflict("模型「" + model + "」不支持绑定到「" + VideoPlatformLabel(platform) + "」")
	}
	return nil
}
