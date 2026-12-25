package provider

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

const SeedAudioModelID = "doubao-seed-audio-1-5-261128"

// Presets from the Doubao Voice 2.0 catalog linked by the Seed-Audio API.
// https://docs.volcengine.com/docs/DoubaoVoice/Tonelist-1?lang=zh
var seedAudioPresets = []struct{ ID, Name string }{
	{"speaker://zh_female_tianmeitaozi_uranus_bigtts", "甜美桃子 2.0"},
	{"speaker://zh_female_xiaohe_uranus_bigtts", "小何 2.0"},
	{"speaker://zh_female_vv_uranus_bigtts", "Vivi 2.0"},
	{"speaker://zh_female_tuanzi_uranus_bigtts", "团子 2.0"},
	{"speaker://zh_male_m191_uranus_bigtts", "云舟 2.0"},
	{"speaker://zh_male_taocheng_uranus_bigtts", "小天 2.0"},
	{"speaker://zh_male_shaonianzixin_uranus_bigtts", "少年梓辛 2.0"},
	{"speaker://zh_male_liufei_uranus_bigtts", "刘飞 2.0"},
}

func IsSeedAudioVoice(id string) bool {
	if !strings.HasPrefix(id, "speaker://") && !strings.HasPrefix(id, "file://") {
		return false
	}
	u, err := url.Parse(id)
	return err == nil && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && !strings.ContainsAny(u.Host, ":") && !strings.ContainsAny(id, " \t\r\n?#")
}

func (cfg *Config) SeedAudioVoiceIDs() []string {
	ids := make([]string, 0, len(seedAudioPresets))
	for _, voice := range seedAudioPresets {
		ids = append(ids, voice.ID)
	}
	for _, id := range cfg.SpeechVoices {
		if IsSeedAudioVoice(id) && !containsString(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func IsSeedAudioModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "doubao-seed-audio-1-5")
}

func isArkAudioHost(host string) bool {
	host = strings.ToLower(host)
	return strings.HasPrefix(host, "ark.") && strings.HasSuffix(host, ".volces.com")
}

type SeedAudioReferences struct {
	Audio  []string
	Images []string
	Videos []string
}

func SeedAudioJobInputs(input map[string]any) (string, SeedAudioReferences, error) {
	prompt := strings.TrimSpace(strOf(input["seedAudioPrompt"]))
	var refs SeedAudioReferences
	if input["voiceDirection"] != nil {
		return "", refs, apperr.Conflict("本次输入用于传统音色设计，请重新选择配音模型后提交；未改用 Seed-Audio 生成")
	}
	if len([]rune(prompt)) > 10000 {
		return "", refs, apperr.New("Seed-Audio 提示词不能超过 10000 字")
	}
	if input["seedAudioRefs"] == nil {
		return prompt, refs, nil
	}
	data, ok := input["seedAudioRefs"].(map[string]any)
	if !ok {
		return "", refs, apperr.New("Seed-Audio 参考素材格式不正确")
	}
	for _, group := range []struct {
		key  string
		urls *[]string
	}{
		{"audio", &refs.Audio}, {"image", &refs.Images}, {"video", &refs.Videos},
	} {
		for _, ref := range stringsOfAny(data[group.key]) {
			u, err := url.Parse(ref)
			if err != nil || (!strings.HasPrefix(ref, "/media/") &&
				(u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https" && !(group.key == "video" && u.Scheme == "tos")))) {
				return "", SeedAudioReferences{}, apperr.New("Seed-Audio 参考素材地址无效")
			}
			*group.urls = append(*group.urls, ref)
		}
	}
	return prompt, refs, nil
}

func (refs SeedAudioReferences) Validate(voice string) error {
	audioCount := len(refs.Audio)
	if IsSeedAudioVoice(voice) && !containsString(refs.Audio, voice) {
		audioCount++
	}
	if audioCount > 6 || len(refs.Videos) > 1 || len(refs.Images) > 1 ||
		(len(refs.Images) > 0 && audioCount+len(refs.Videos) > 0) {
		return apperr.Conflict("Seed-Audio 最多接收 6 段参考音频（含音色）和 1 段视频，或单独接收 1 张参考图")
	}
	return nil
}

// The upstream's synchronous endpoint accepts at most five concurrent calls.
var seedAudioSlots = make(chan struct{}, 5)

func (cfg *Config) seedAudioEndpoint() (string, string, error) {
	base := strings.TrimSpace(cfg.SpeechBase)
	key := strings.TrimSpace(cfg.SpeechKey)
	u, err := url.Parse(base)
	if err != nil || !validBase(base) || u.Hostname() == "" || key == "" {
		return "", "", apperr.Conflict("请在「模型与密钥 → 配音」配置服务地址和密钥")
	}
	// Yuanjet exposes its OpenAI-compatible catalog and TTS under /v1,
	// but forwards Ark's native Content Generation endpoint under /api/v3.
	if strings.EqualFold(u.Hostname(), "api.yuanjet.com") {
		switch strings.TrimRight(u.Path, "/") {
		case "", "/v1", "/v1/models", "/v1/audio/speech", "/v1/contents/generations", "/api/v3", "/api/v3/models", "/api/v3/contents/generations":
			u.Path = "/api/v3/contents/generations"
			u.RawPath = ""
			return u.String(), key, nil
		}
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/contents/generations") {
		return base, key, nil
	}
	base = strings.TrimSuffix(base, "/audio/speech")
	base = strings.TrimSuffix(base, "/models")
	if !strings.HasSuffix(base, "/v1") && !strings.HasSuffix(base, "/api/v3") {
		if isArkAudioHost(u.Hostname()) {
			base += "/api/v3"
		} else {
			base += "/v1"
		}
	}
	return base + "/contents/generations", key, nil
}

func seedAudioReferenceURL(ctx context.Context, cfg *Config, ref, kind, mediaDir string) (string, error) {
	if kind == "audio" && (strings.HasPrefix(ref, "speaker://") || strings.HasPrefix(ref, "file://")) {
		if IsSeedAudioVoice(ref) {
			return ref, nil
		}
		return "", apperr.Conflict("Seed-Audio 音色引用无效，请使用有效的 speaker:// 或 file:// 地址")
	}
	urlText := storage.PublicURL(ref)
	if kind == "video" {
		if u, err := url.Parse(ref); err == nil && u.Scheme == "tos" && u.Host != "" && u.Path != "" && u.User == nil {
			return ref, nil
		}
		if strings.HasPrefix(ref, "/media/") && urlText == ref {
			return localSeedAudioVideoURL(ctx, cfg, ref, mediaDir)
		}
	}
	if u, err := url.Parse(urlText); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil {
		return urlText, nil
	}
	if kind == "video" {
		return "", apperr.Conflict("Seed-Audio 参考视频需要公网 HTTP(S) 或已授权的 TOS 地址；本地上传的视频需要配置站点公网地址或对象存储")
	}
	path, err := MediaPath(ref, mediaDir)
	if err != nil {
		return "", apperr.Conflict("Seed-Audio 参考素材地址无效")
	}
	var mime string
	limit := int64(10 << 20)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3":
		mime = "audio/mpeg"
	case ".wav":
		mime = "audio/wav"
	case ".png":
		mime = "image/png"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".webp":
		mime = "image/webp"
	}
	if !strings.HasPrefix(mime, kind+"/") {
		return "", apperr.Conflict("Seed-Audio 参考素材格式不支持，音频请使用 WAV 或 MP3")
	}
	if kind == "audio" {
		limit = 15 << 20
	}
	file, err := os.Open(path)
	if err != nil {
		return "", apperr.Conflict("Seed-Audio 参考素材无法读取")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return "", apperr.Conflict("Seed-Audio 参考素材为空、无法读取或超过大小限制")
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

func GenerateSeedAudio(ctx context.Context, client *http.Client, cfg *Config, mediaDir, prompt, voice string, speed, pitch float64, refs SeedAudioReferences) (map[string]any, error) {
	cfg = cfg.mediaRunConfig(ctx, "speech", cfg.SpeechModel, "audio")
	if err := cfg.CheckModelPlatform("speech", cfg.SpeechModel); err != nil {
		return nil, err
	}
	endpoint, key, err := cfg.seedAudioEndpoint()
	if err != nil {
		return nil, err
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || len([]rune(prompt)) > 10000 {
		return nil, apperr.Conflict("Seed-Audio 提示词须为 1–10000 个字符")
	}
	if err := refs.Validate(voice); err != nil {
		return nil, err
	}
	if IsSeedAudioVoice(voice) {
		if !containsString(refs.Audio, voice) {
			refs.Audio = append(append([]string(nil), refs.Audio...), voice)
			if len(refs.Audio) == 1 && !strings.Contains(prompt, "@音频1") {
				prompt = "使用 @音频1 的参考音色。\n" + prompt
			} else if len(refs.Audio) > 1 {
				prompt = fmt.Sprintf("未另行指定参考音色的角色使用 @音频%d。\n%s", len(refs.Audio), prompt)
			}
		}
	}
	select {
	case seedAudioSlots <- struct{}{}:
		defer func() { <-seedAudioSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	referenceCtx, releaseReferences := context.WithCancel(ctx)
	defer releaseReferences()
	content := []map[string]any{{"type": "text", "text": prompt}}
	for _, group := range []struct {
		kind string
		refs []string
	}{{"audio", refs.Audio}, {"image", refs.Images}, {"video", refs.Videos}} {
		for _, ref := range group.refs {
			input, err := seedAudioReferenceURL(referenceCtx, cfg, ref, group.kind, mediaDir)
			if err != nil {
				return nil, err
			}
			field := group.kind + "_url"
			content = append(content, map[string]any{"type": field, field: map[string]any{"url": input}, "role": "reference_" + group.kind})
		}
	}
	model := cfg.SpeechModel
	if cfg.SpeechGatewayModel != "" {
		model = cfg.SpeechGatewayModel
	}
	if speed <= 0 {
		speed = 1
	}
	reportProgress(ctx, 30)
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := RequestJSON(ctx, &clientCopy, endpoint, key, map[string]any{
		"model": model, "content": content, "output_format": "mp3",
		"audio_config": map[string]any{
			"sample_rate": 44100, "speech_rate": int(math.Round(100 * (math.Max(.5, math.Min(2, speed)) - 1))),
			"pitch_rate": int(math.Round(math.Max(-12, math.Min(12, pitch)))),
		},
	}, 10*time.Minute, 2<<20)
	releaseReferences()
	if err != nil {
		if strings.Contains(err.Error(), "HTTP 404") {
			return nil, apperr.WithStatus(502, "Seed-Audio 生成路由或模型不可用（上游 HTTP 404）。请核对配音服务的 contents/generations 地址和模型开通状态")
		}
		return nil, err
	}
	if failure, _ := response["error"].(map[string]any); len(failure) > 0 {
		if err := generationResponseError(response, key); err != nil {
			return nil, err
		}
		return nil, apperr.WithStatus(502, "Seed-Audio 拒绝了生成请求")
	}
	result, _ := response["content"].(map[string]any)
	audios := shotMapsOf(result["audios"])
	if len(audios) != 1 || strOf(audios[0]["url"]) == "" {
		return nil, apperr.WithStatus(502, "Seed-Audio 未返回单条生成音频")
	}
	resultURL := strOf(audios[0]["url"])
	host := hostOf(resultURL)
	if host == "" || (host != hostOf(endpoint) && !strings.HasSuffix(host, ".tos-cn-beijing.volces.com")) {
		return nil, apperr.WithStatus(502, "Seed-Audio 的结果地址不属于当前网关或方舟音频存储")
	}
	downloadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	data, err := DownloadMedia(downloadCtx, &clientCopy, resultURL, []string{host}, 32<<20)
	if err != nil {
		return nil, err
	}
	format, detectErr := DetectMedia(data, "audio")
	if detectErr != nil || (format != "mp3" && format != "wav") {
		return nil, apperr.WithStatus(502, "Seed-Audio 结果无法识别为 MP3 或 WAV")
	}
	filename := NewID() + "." + format
	path := filepath.Join(mediaDir, filename)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	if duration := ProbeDuration(ctx, cfgFFprobe(), path); duration <= 0 || duration > 360.2 {
		_ = os.Remove(path)
		return nil, errors.New("Seed-Audio 音频校验失败")
	}
	mediaURL := "/media/" + filename
	contentType := "audio/mpeg"
	if format == "wav" {
		contentType = "audio/wav"
	}
	storage.Upload(ctx, path, mediaURL, contentType)
	reportProgress(ctx, 90)
	return map[string]any{"url": mediaURL, "source": "live", "model": cfg.SpeechModel, "usage": response["usage"]}, nil
}
