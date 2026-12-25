package provider

import (
	"strings"
)

// VideoEndpoint 是单个视频模型的服务配置覆盖。
//
// 空字段表示沿用全局视频配置；密钥为空表示沿用全局密钥。
// TimeoutMs / PollMs 在配置结构里统一用毫秒，后台提交的是秒。
type VideoEndpoint struct {
	Platform  string   `json:"platform,omitempty"`
	Provider  string   `json:"provider,omitempty"`
	APIStyle  string   `json:"apiStyle,omitempty"`
	Base      string   `json:"base,omitempty"`
	Key       string   `json:"key,omitempty"`
	TimeoutMs int      `json:"-"`
	PollMs    int      `json:"-"`
	Hosts     []string `json:"hosts,omitempty"`
}

// NormalizeVideoEndpoints 清洗后台提交的「模型 -> 服务配置」表。
func NormalizeVideoEndpoints(raw any) map[string]VideoEndpoint {
	out := map[string]VideoEndpoint{}
	switch value := raw.(type) {
	case map[string]VideoEndpoint:
		for model, endpoint := range value {
			model = strings.TrimSpace(model)
			if model == "" || len([]rune(model)) > 120 {
				continue
			}
			out[model] = normalizeVideoEndpoint(endpoint)
		}
	case map[string]any:
		for rawModel, item := range value {
			model := strings.TrimSpace(rawModel)
			if model == "" || len([]rune(model)) > 120 {
				continue
			}
			fields, ok := item.(map[string]any)
			if !ok {
				continue
			}
			endpoint := VideoEndpoint{
				Platform: strings.TrimSpace(strOf(fields["platform"])),
				Provider: strings.ToLower(strings.TrimSpace(strOf(fields["provider"]))),
				Base:     strings.TrimRight(strings.TrimSpace(strOf(fields["base"])), "/"),
				Key:      strings.TrimSpace(strOf(fields["key"])),
				Hosts:    stringsOfAny(fields["hosts"]),
			}
			if style := strings.TrimSpace(strOf(fields["apiStyle"])); style != "" {
				endpoint.APIStyle = normalizeVideoAPIStyle(style)
			}
			if seconds := intOf(fields["timeoutSeconds"]); seconds > 0 && seconds <= 3600 {
				endpoint.TimeoutMs = seconds * 1000
			}
			if seconds := intOf(fields["pollSeconds"]); seconds > 0 && seconds <= 120 {
				endpoint.PollMs = seconds * 1000
			}
			endpoint = normalizeVideoEndpoint(endpoint)
			if endpoint.Platform == "" && endpoint.Provider == "" && endpoint.APIStyle == "" && endpoint.Base == "" &&
				endpoint.Key == "" && endpoint.TimeoutMs == 0 && endpoint.PollMs == 0 && len(endpoint.Hosts) == 0 {
				continue
			}
			out[model] = endpoint
		}
	}
	return out
}

func normalizeVideoEndpoint(endpoint VideoEndpoint) VideoEndpoint {
	endpoint.Platform = strings.TrimSpace(endpoint.Platform)
	if !KnownVideoPlatform(endpoint.Platform) {
		endpoint.Platform = ""
	}
	endpoint.Provider = strings.ToLower(strings.TrimSpace(endpoint.Provider))
	if endpoint.Provider != "dashscope" && endpoint.Provider != "seedance" && endpoint.Provider != BeatAPIProvider {
		endpoint.Provider = ""
	}
	if style := strings.TrimSpace(endpoint.APIStyle); style != "" {
		endpoint.APIStyle = normalizeVideoAPIStyle(style)
	} else {
		endpoint.APIStyle = ""
	}
	endpoint.Base = strings.TrimRight(strings.TrimSpace(endpoint.Base), "/")
	endpoint.Key = strings.TrimSpace(endpoint.Key)
	if endpoint.TimeoutMs < 0 || endpoint.TimeoutMs > 3600*1000 {
		endpoint.TimeoutMs = 0
	}
	if endpoint.PollMs < 0 || endpoint.PollMs > 120*1000 {
		endpoint.PollMs = 0
	}
	return endpoint
}

// VideoEndpointsSettings 把内部毫秒配置转成后台可编辑的秒结构。
func VideoEndpointsSettings(endpoints map[string]VideoEndpoint) map[string]any {
	out := map[string]any{}
	for model, endpoint := range endpoints {
		fields := map[string]any{}
		if endpoint.Platform != "" {
			fields["platform"] = endpoint.Platform
		}
		if endpoint.Provider != "" {
			fields["provider"] = endpoint.Provider
		}
		if endpoint.APIStyle != "" {
			fields["apiStyle"] = endpoint.APIStyle
		}
		if endpoint.Base != "" {
			fields["base"] = endpoint.Base
		}
		if endpoint.Key != "" {
			fields["key"] = endpoint.Key
		}
		if endpoint.TimeoutMs > 0 {
			fields["timeoutSeconds"] = endpoint.TimeoutMs / 1000
		}
		if endpoint.PollMs > 0 {
			fields["pollSeconds"] = endpoint.PollMs / 1000
		}
		if len(endpoint.Hosts) > 0 {
			fields["hosts"] = endpoint.Hosts
		}
		out[model] = fields
	}
	return out
}

// MaskedVideoEndpoints returns a copy suitable for admin API responses.
func MaskedVideoEndpoints(endpoints map[string]VideoEndpoint) map[string]any {
	out := VideoEndpointsSettings(endpoints)
	for model, item := range out {
		fields := item.(map[string]any)
		key := endpoints[model].Key
		fields["key"] = MaskKey(key)
		fields["keySet"] = key != ""
	}
	return out
}

// VideoEndpointFor 返回模型绑定的服务配置；没有单独绑定返回 false。
func (c *Config) VideoEndpointFor(model string) (VideoEndpoint, bool) {
	if c == nil || len(c.VideoModelEndpoints) == 0 {
		return VideoEndpoint{}, false
	}
	model = strings.TrimSpace(model)
	if endpoint, ok := c.VideoModelEndpoints[model]; ok {
		return endpoint, true
	}
	// 历史模型 ID 大小写可能不一致，做一次不区分大小写的兜底。
	lower := strings.ToLower(model)
	for key, endpoint := range c.VideoModelEndpoints {
		if strings.ToLower(strings.TrimSpace(key)) == lower {
			return endpoint, true
		}
	}
	return VideoEndpoint{}, false
}

// ForVideoModel 返回按模型覆盖服务配置后的配置副本。
//
// 没绑定单独服务的模型直接返回原配置，保持旧行为。
func (c *Config) ForVideoModel(model string) *Config {
	if c == nil {
		return nil
	}
	if c.videoRouteModel == model && c.videoRoutePlatform != "" {
		return c
	}
	endpoint, ok := c.VideoEndpointFor(model)
	if !ok {
		return c
	}
	out := *c
	if endpoint.Platform != "" {
		out = c.forVideoPlatform(model, endpoint.Platform)
	} else {
		out.VideoProvider = videoSetting(endpoint.Provider, c.VideoProvider)
		out.VideoAPIStyle = videoSetting(endpoint.APIStyle, c.VideoAPIStyle)
		out.VideoBase = videoSetting(endpoint.Base, c.VideoBase)
		out.VideoKey = videoSetting(endpoint.Key, c.VideoKey)
		out.videoRouteModel = model
		out.videoRoutePlatform = legacyVideoPlatform(model, out.VideoProvider, out.VideoAPIStyle)
		out.videoRouteBound = false
		out.videoRouteResume = false
	}
	if endpoint.TimeoutMs > 0 {
		out.VideoTimeout = endpoint.TimeoutMs
	}
	if endpoint.PollMs > 0 {
		out.VideoPollMs = endpoint.PollMs
	}
	if len(endpoint.Hosts) > 0 {
		out.VideoHosts = endpoint.Hosts
	}
	return &out
}

func (c *Config) forVideoPlatform(model, id string) Config {
	out := *c
	spec, settings := videoPlatformSpecs[id], c.videoPlatformSettings(id)
	out.VideoProvider, out.VideoAPIStyle = spec.provider, spec.style
	out.VideoBase, out.VideoKey = settings.Base, settings.Key
	if id == BeatAPIProvider {
		out.VideoBase = BeatAPIMediaBase
	}
	out.videoRouteModel, out.videoRoutePlatform = model, id
	out.videoRouteBound, out.videoRouteResume = true, false
	return out
}

func videoSetting(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
