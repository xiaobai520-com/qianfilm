package provider

import (
	"strings"

	"qianfilm/internal/apperr"
)

// VideoCapability 是单个视频模型的可配置能力。
//
// 以前这些值分散在 videomodel.go / 前端 shot-core.ts 两套硬编码里：
// 后台换个模型、上游多支持一档清晰度或更长时长，都得改代码重新发版。
// 现在后台「模型与密钥 → 视频」可以按模型覆盖，后端、网页端和小程序
// 统一从 /config 读同一份能力。
//
// 布尔字段用指针：nil = 沿用内置默认，true/false = 运营显式开关。
type VideoCapability struct {
	Resolutions []string `json:"resolutions,omitempty"`
	MinDuration int      `json:"minDuration,omitempty"`
	MaxDuration int      `json:"maxDuration,omitempty"`

	ReferenceImages  *bool `json:"referenceImages,omitempty"`
	ReferenceVideos  *bool `json:"referenceVideos,omitempty"`
	ReferenceAudios  *bool `json:"referenceAudios,omitempty"`
	AudioNeedsVisual bool  `json:"audioNeedsVisual,omitempty"`
	FirstFrame       *bool `json:"firstFrame,omitempty"`
	LastFrame        *bool `json:"lastFrame,omitempty"`

	MaxImages int `json:"maxImages,omitempty"`
	MaxVideos int `json:"maxVideos,omitempty"`
	MaxAudios int `json:"maxAudios,omitempty"`
}

func boolPointer(value bool) *bool { return &value }

// DefaultVideoCapability 是代码内置的兜底能力，与旧版硬编码保持一致。
func DefaultVideoCapability(model string) VideoCapability {
	minSeconds, maxSeconds := videoDurationBounds(model)
	capability := VideoCapability{
		Resolutions:     append([]string{}, videoResolutions(model)...),
		MinDuration:     minSeconds,
		MaxDuration:     maxSeconds,
		ReferenceImages: boolPointer(true),
		ReferenceVideos: boolPointer(false),
		ReferenceAudios: boolPointer(false),
		FirstFrame:      boolPointer(true),
		LastFrame:       boolPointer(true),
		MaxImages:       9,
	}

	switch {
	case happywanRe.MatchString(model):
		// HappyWan：参考图 50、参考视频 10、参考音频 10，首尾帧可单独/组合。
		capability.ReferenceVideos = boolPointer(true)
		capability.ReferenceAudios = boolPointer(true)
		capability.MaxImages = 50
		capability.MaxVideos = 10
		capability.MaxAudios = 10
	case museVideoRe.MatchString(model):
		// Sand.ai Muse / MAGI：最多 10 张参考图、5 段参考视频、5 段参考音频。
		capability.ReferenceVideos = boolPointer(true)
		capability.ReferenceAudios = boolPointer(true)
		capability.MaxImages = 10
		capability.MaxVideos = 5
		capability.MaxAudios = 5
	case model == "minimax-h3":
		capability.ReferenceAudios = boolPointer(true)
		capability.MaxImages = 9
		capability.MaxAudios = 3
	case wan27Re.MatchString(model):
		// Wan2.7-T2V's audio_url is a soundtrack input, not a timbre reference.
		capability.ReferenceImages = boolPointer(false)
		capability.FirstFrame = boolPointer(false)
		capability.LastFrame = boolPointer(false)
	case cdanceRe.MatchString(model) || isArkSeedance(model):
		capability.ReferenceVideos = boolPointer(true)
		capability.ReferenceAudios = boolPointer(true)
		capability.AudioNeedsVisual = cdance20Re.MatchString(model) || arkSeedance20Re.MatchString(model)
		capability.MaxImages = 50
		capability.MaxVideos = 10
		capability.MaxAudios = videoAudioReferenceLimit(model)
		if capability.MaxAudios <= 0 {
			capability.MaxAudios = 3
		}
	}

	return capability
}

// Overlay 用运营配置覆盖内置默认；空值表示沿用默认。
func (base VideoCapability) Overlay(custom VideoCapability) VideoCapability {
	out := base
	if len(custom.Resolutions) > 0 {
		out.Resolutions = append([]string{}, custom.Resolutions...)
	}
	if custom.MinDuration > 0 {
		out.MinDuration = custom.MinDuration
	}
	if custom.MaxDuration > 0 {
		out.MaxDuration = custom.MaxDuration
	}
	if custom.ReferenceImages != nil {
		out.ReferenceImages = custom.ReferenceImages
	}
	if custom.ReferenceVideos != nil {
		out.ReferenceVideos = custom.ReferenceVideos
	}
	if custom.ReferenceAudios != nil {
		out.ReferenceAudios = custom.ReferenceAudios
	}
	if custom.FirstFrame != nil {
		out.FirstFrame = custom.FirstFrame
	}
	if custom.LastFrame != nil {
		out.LastFrame = custom.LastFrame
	}
	if custom.MaxImages > 0 {
		out.MaxImages = custom.MaxImages
	}
	if custom.MaxVideos > 0 {
		out.MaxVideos = custom.MaxVideos
	}
	if custom.MaxAudios > 0 {
		out.MaxAudios = custom.MaxAudios
	}
	if out.MinDuration < 1 {
		out.MinDuration = 1
	}
	if out.MaxDuration < out.MinDuration {
		out.MaxDuration = out.MinDuration
	}
	return out
}

// VideoModelCapability 返回当前配置下该模型最终生效的能力。
func (cfg *Config) VideoModelCapability(model string) VideoCapability {
	base := DefaultVideoCapability(model)
	if cfg == nil {
		return base
	}
	selected := cfg.ForVideoModel(model)
	if selected.VideoProvider == BeatAPIProvider {
		spec, _ := cfg.beatAPISpec(model)
		capability := spec.capability()
		capability.AudioNeedsVisual = spec.Audios > 0 && beatAPIAudioNeedsVisual(model)
		return capability
	}
	if custom, ok := cfg.VideoCapabilities[model]; ok {
		base = base.Overlay(custom)
	}
	if museVideoRe.MatchString(model) {
		if selected.VideoAPIStyle != "sand" {
			base.ReferenceAudios, base.MaxAudios = boolPointer(false), 0
			base.ReferenceVideos, base.MaxVideos = boolPointer(false), 0
		}
		if selected.Mode == "live" && cfg.ValidateCanvasVideoFrames(model) != nil {
			base.FirstFrame, base.LastFrame = boolPointer(false), boolPointer(false)
		}
	}
	if !videoModelSupportsAssetAudio(model) || wan27Re.MatchString(model) ||
		(selected.VideoProvider != "seedance" && (cdanceRe.MatchString(model) || model == "minimax-h3")) {
		base.ReferenceAudios, base.MaxAudios = boolPointer(false), 0
	}
	if limit := videoAudioReferenceLimit(model); limit > 0 && base.AllowsReference("audio") {
		base.MaxAudios = min(base.MaxAudios, limit)
	}
	return base
}

func (cfg *Config) VideoModelResolutions(model string) []string {
	return cfg.VideoModelCapability(model).Resolutions
}

func (cfg *Config) VideoModelDurationBounds(model string) (int, int) {
	capability := cfg.VideoModelCapability(model)
	return capability.MinDuration, capability.MaxDuration
}

// ValidateVideoDuration 按当前配置的能力校验时长。
func (cfg *Config) ValidateVideoDuration(model string, duration int) error {
	minSeconds, maxSeconds := cfg.VideoModelDurationBounds(model)
	if duration < minSeconds || duration > maxSeconds {
		return apperr.WithStatus(409, "AI 视频时长须为 "+itoaStr(minSeconds)+"–"+itoaStr(maxSeconds)+" 秒（收到 "+itoaStr(duration)+" 秒）")
	}
	return nil
}

// VideoModelAllowsReference 判断模型是否允许某类参考素材。
func (cfg *Config) VideoModelAllowsReference(model, kind string) bool {
	capability := cfg.VideoModelCapability(model)
	enabled := func(value *bool) bool { return value != nil && *value }
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image", "reference_image":
		return enabled(capability.ReferenceImages)
	case "video", "reference_video":
		return enabled(capability.ReferenceVideos)
	case "audio", "reference_audio":
		return enabled(capability.ReferenceAudios)
	case "first_frame":
		return enabled(capability.FirstFrame)
	case "last_frame":
		return enabled(capability.LastFrame)
	}
	return false
}

func (capability VideoCapability) AllowsReference(kind string) bool {
	enabled := func(value *bool) bool { return value != nil && *value }
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image", "reference_image":
		return enabled(capability.ReferenceImages)
	case "video", "reference_video":
		return enabled(capability.ReferenceVideos)
	case "audio", "reference_audio":
		return enabled(capability.ReferenceAudios)
	case "first_frame":
		return enabled(capability.FirstFrame)
	case "last_frame":
		return enabled(capability.LastFrame)
	}
	return false
}

// NormalizeVideoCapabilities 清洗后台提交的能力表。
func NormalizeVideoCapabilities(raw map[string]any) map[string]VideoCapability {
	out := map[string]VideoCapability{}
	for model, value := range raw {
		model = strings.TrimSpace(model)
		if model == "" || len([]rune(model)) > 120 {
			continue
		}
		fields, ok := value.(map[string]any)
		if !ok {
			continue
		}
		capability := VideoCapability{}
		if list := stringsOfAny(fields["resolutions"]); len(list) > 0 {
			for _, item := range list {
				item = strings.ToLower(strings.TrimSpace(item))
				if item != "" && !containsStr(capability.Resolutions, item) {
					capability.Resolutions = append(capability.Resolutions, item)
				}
			}
		}
		capability.MinDuration = intOf(fields["minDuration"])
		capability.MaxDuration = intOf(fields["maxDuration"])
		if capability.MinDuration < 0 || capability.MinDuration > 300 {
			capability.MinDuration = 0
		}
		if capability.MaxDuration < 0 || capability.MaxDuration > 300 {
			capability.MaxDuration = 0
		}
		capability.ReferenceImages = optionalBool(fields["referenceImages"])
		capability.ReferenceVideos = optionalBool(fields["referenceVideos"])
		capability.ReferenceAudios = optionalBool(fields["referenceAudios"])
		capability.FirstFrame = optionalBool(fields["firstFrame"])
		capability.LastFrame = optionalBool(fields["lastFrame"])
		capability.MaxImages = clampInt(intOf(fields["maxImages"]), 0, 100)
		capability.MaxVideos = clampInt(intOf(fields["maxVideos"]), 0, 100)
		capability.MaxAudios = clampInt(intOf(fields["maxAudios"]), 0, 100)
		out[model] = capability
	}
	return out
}

// ParseVideoCapabilities 兼容 map[string]VideoCapability 和
// 数据库读回来的 map[string]any 两种形状。
func ParseVideoCapabilities(raw any) map[string]VideoCapability {
	switch value := raw.(type) {
	case map[string]VideoCapability:
		if len(value) == 0 {
			return nil
		}
		out := make(map[string]VideoCapability, len(value))
		for model, capability := range value {
			out[model] = capability
		}
		return out
	case map[string]any:
		if len(value) == 0 {
			return nil
		}
		return NormalizeVideoCapabilities(value)
	}
	return nil
}

func optionalBool(value any) *bool {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case bool:
		return boolPointer(typed)
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "1", "on":
			return boolPointer(true)
		case "false", "0", "off":
			return boolPointer(false)
		}
	}
	return nil
}

func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}
