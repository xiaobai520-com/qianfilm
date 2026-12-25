package provider

import (
	"net/url"
	"strings"

	"qianfilm/internal/apperr"
)

const sandArkPath = "/compatible/ark/api/v3"

// Sand's native API only accepts general references. Use explicit frame roles
// for canvas frame inputs on the official Sand origin, with the same account.
func sandArkFrameBase(shot map[string]any, cfg *Config, model string) string {
	if cfg.VideoProvider == BeatAPIProvider || cfg.VideoAPIStyle != "sand" || !museVideoRe.MatchString(model) ||
		!boolOf(shot["canvasNode"]) || shotVideoMode(shot) != "frames" {
		return ""
	}
	base := officialSandOrigin(cfg.VideoBase)
	if base == nil {
		return ""
	}
	base.Path = sandArkPath
	return base.String()
}

func officialSandOrigin(raw string) *url.URL {
	base, err := url.Parse(raw)
	if err != nil || base.Scheme != "https" || (base.Port() != "" && base.Port() != "443") || !validBase(raw) {
		return nil
	}
	switch strings.ToLower(base.Hostname()) {
	case "api.sand.ai", "api.sandai.cn":
	default:
		return nil
	}
	if path := strings.TrimRight(base.Path, "/"); path != "" && path != sandArkPath {
		return nil
	}
	base.Path, base.RawPath = "", ""
	return base
}

func (cfg *Config) ValidateCanvasVideoFrames(model string) error {
	selected := cfg.ForVideoModel(model)
	if museVideoRe.MatchString(model) && selected.VideoProvider != BeatAPIProvider &&
		(selected.VideoAPIStyle != "sand" || officialSandOrigin(selected.VideoBase) == nil) {
		return apperr.Conflict("当前 MAGI-2 通道未配置支持首尾帧的接口；Sand 原生参考图接口无法指定首帧或尾帧")
	}
	return nil
}

func sandFrameImages(shot map[string]any, capability VideoCapability) ([]string, error) {
	if !capability.AllowsReference("first_frame") {
		return nil, apperr.Conflict("当前 Muse 模型配置不允许首帧")
	}
	first := strOf(shot["image"])
	if first == "" {
		return nil, apperr.Conflict("请先生成或上传镜头首帧")
	}
	frames := []string{first}
	if last := strOf(shot["lastFrame"]); last != "" {
		if !capability.AllowsReference("last_frame") {
			return nil, apperr.Conflict("当前 Muse 模型配置不允许尾帧")
		}
		frames = append(frames, last)
	}
	return frames, nil
}

func sandArkFrameRequest(project, shot map[string]any, cfg *Config, model string, duration int, audio bool, placement scenePlacementMode) (map[string]any, error) {
	if duration != -1 {
		if err := cfg.ValidateVideoDuration(model, duration); err != nil {
			return nil, err
		}
	}
	frames, err := sandFrameImages(shot, cfg.VideoModelCapability(model))
	if err != nil {
		return nil, err
	}
	prompt, _ := videoShotPrompt(project, shot, nil, placement)
	if len([]rune(prompt)) > 15000 {
		return nil, apperr.Conflict("Muse 提示词超过 15000 个字符")
	}
	content := make([]map[string]any, 0, len(frames)+1)
	if strings.TrimSpace(prompt) != "" {
		content = append(content, map[string]any{"type": "text", "text": prompt})
	}
	roles := []string{"first_frame", "last_frame"}
	for i, frame := range frames {
		content = append(content, map[string]any{"type": "image_url", "role": roles[i], "image_url": map[string]any{"url": frame}})
	}
	body := map[string]any{
		"model": "magi-2", "content": content, "duration": duration, "ratio": "adaptive",
		"resolution": "1080p", "generate_audio": audio,
	}
	if origin := officialSandOrigin(cfg.VideoBase); cfg.VisibleWatermark && origin != nil && strings.EqualFold(origin.Hostname(), "api.sandai.cn") {
		body["watermark"] = true
	}
	return body, nil
}
