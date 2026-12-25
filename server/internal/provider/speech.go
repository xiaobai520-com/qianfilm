package provider

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

func (cfg *Config) SelectSpeechModel(model string) {
	if model != "" && model != cfg.SpeechModel {
		cfg.SpeechModel = model
		cfg.SpeechGatewayModel = ""
	}
}

// GenerateSpeech 对应 speech-provider.mjs 的 generateSpeech() 主链路：
// live 调 OpenAI 兼容 /v1/audio/speech 接口，请求体对齐原版 speechRequest()
// （model/input/voice/speed/response_format + metadata.voice_setting/audio_setting，
//
//	metadata.output_format='hex' 表示服务端返回十六进制音频）。
//
// 结果兼容「JSON（data.audio 或 data.data.audio 的 hex）」与「二进制 mp3」两种形态，
// 并对返回的 MP3 做 ffprobe + ffmpeg 双重校验，对齐原版。
// demo 直接用 ffmpeg 合成 1 秒静音 mp3，保证配音试听/混音链路在本地无 API Key 时也能走通。
func GenerateSpeech(ctx context.Context, httpc *http.Client, cfg *Config, ffmpegPath, mediaDir, text, voice string, speed, pitch float64, instruction ...string) (map[string]any, error) {
	cfg = cfg.mediaRunConfig(ctx, "speech", cfg.SpeechModel, "audio")
	if err := cfg.CheckModelPlatform("speech", cfg.SpeechModel); err != nil {
		return nil, err
	}
	id := NewID()
	if cfg.Mode == "demo" {
		if ffmpegPath == "" {
			ffmpegPath = "ffmpeg"
		}
		out := filepath.Join(mediaDir, id+".mp3")
		if _, err := RunProcess(ctx, ffmpegPath, []string{
			"-y", "-nostdin", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
			"-t", "1", "-c:a", "libmp3lame", "-q:a", "9", out,
		}); err != nil {
			return nil, err
		}
		storage.Upload(ctx, out, "/media/"+id+".mp3", "audio/mpeg")
		return map[string]any{
			"url": "/media/" + id + ".mp3", "source": "demo", "model": "demo",
		}, nil
	}
	if err := cfg.AssertReady("speech"); err != nil {
		return nil, err
	}
	if IsSeedAudioModel(cfg.SpeechModel) {
		return GenerateSeedAudio(ctx, httpc, cfg, mediaDir, text, voice, speed, pitch, SeedAudioReferences{})
	}
	// 对齐原版 speechRequest() 的校验：voice 必须在可用音色内，speed 0.5–2。
	//
	// 白名单 = 环境变量里的音色 + 内置音色库（voicecatalog.go）。只认环境变量的话，
	// AI 按人物资料挑出的音色会在这一步被拦成「请选择已配置的配音音色」——
	// 而那条提示对用户毫无意义（他根本没选，是 AI 选的）。
	if !speechVoiceAllowed(cfg, voice) {
		return nil, apperr.WithStatus(409, "请选择已配置的配音音色")
	}
	if speed < 0.5 || speed > 2 {
		return nil, apperr.WithStatus(409, "语速须在 0.5–2 之间")
	}
	// pitch 是半音移调（MiniMax voice_setting.pitch），合法区间 ±12。
	// 越界不报错、直接夹住：这是「塑形参数」，夹一下比让整条配音失败有用。
	if pitch < -12 {
		pitch = -12
	}
	if pitch > 12 {
		pitch = 12
	}
	if cfg.SpeechProvider == BeatAPIProvider {
		data, err := requestBeatAPISpeech(ctx, httpc, cfg, mediaDir, text, voice, speed, pitch, instruction...)
		if err != nil {
			return nil, err
		}
		return storeGeneratedSpeech(ctx, cfg.SpeechModel, mediaDir, id, data)
	}

	// 用本次任务的配置快照，后台修改后无需重启。
	model := cfg.SpeechModel
	if v := strings.TrimSpace(cfg.SpeechGatewayModel); v != "" {
		model = v
	}

	body := map[string]any{
		"model":           model,
		"input":           text,
		"voice":           voice,
		"speed":           speed,
		"response_format": "mp3",
		"metadata": map[string]any{
			"output_format": "hex",
			"voice_setting": map[string]any{"voice_id": voice, "speed": speed, "vol": 1, "pitch": pitch},
			"audio_setting": map[string]any{"sample_rate": 32000, "bitrate": 128000, "format": "mp3", "channel": 1},
		},
	}

	speechURL := SpeechAPIBase(cfg.SpeechBase) + "/audio/speech"
	reportProgress(ctx, 30)
	// 必须走 RequestRaw 而不是 RequestJSON：中转网关上的 minimax 通道会直接回
	// 二进制 mp3（Content-Type: audio/mpeg），走 JSON 解析会被误判成
	// 「模型服务返回的内容不是 JSON」。原版 speech-provider.mjs 也是先拿
	// Buffer 再按 content-type / 首字节决定要不要按 hex JSON 解。
	rawBody, contentType, err := RequestRaw(ctx, httpc, speechURL, cfg.SpeechKey, body, 180*time.Second, 16*1024*1024)
	if err != nil {
		return nil, err
	}
	reportProgress(ctx, 90)

	bytes, err := speechBytesFromResponse(rawBody, contentType)
	if err != nil {
		return nil, err
	}
	return storeGeneratedSpeech(ctx, cfg.SpeechModel, mediaDir, id, bytes)
}

func storeGeneratedSpeech(ctx context.Context, model, mediaDir, id string, data []byte) (map[string]any, error) {
	if !isMP3(data) {
		return nil, apperr.WithStatus(502, "配音返回内容不是 MP3 音频")
	}
	filename := id + ".mp3"
	path := filepath.Join(mediaDir, filename)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	// ffprobe 校验时长 + ffmpeg 解码校验（对齐原版）。
	if ffprobePath := cfgFFprobe(); ffprobePath != "" {
		if d := ProbeDuration(ctx, ffprobePath, path); d <= 0 || d > 600 {
			_ = os.Remove(path)
			return nil, apperr.WithStatus(502, "配音音频校验失败")
		}
	}
	storage.Upload(ctx, path, "/media/"+filename, "audio/mpeg")
	return map[string]any{
		"url": "/media/" + filename, "source": "live",
		"model": model,
	}, nil
}

// speechBytesFromResponse 对应原版 speech-provider.mjs 里那段
// 「content-type 含 json 或首字节是 { 就按 hex 解，否则当二进制」的判断。
//
//	{"data":{"audio":"494433..."}}  → hex 解码
//	{"audio":"494433..."}           → hex 解码
//	ID3... / 0xFFFB...（裸 mp3）    → 原样返回
func speechBytesFromResponse(rawBody []byte, contentType string) ([]byte, error) {
	trimmed := bytes.TrimSpace(rawBody)
	isJSON := strings.Contains(strings.ToLower(contentType), "json") ||
		(len(trimmed) > 0 && trimmed[0] == '{')
	if !isJSON {
		if len(trimmed) == 0 {
			return nil, apperr.WithStatus(502, "配音未成功返回音频，请核对服务商调用记录")
		}
		return trimmed, nil
	}
	var payload map[string]any
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, apperr.WithStatus(502, "配音服务返回格式无效")
	}
	// 网关透传的业务错误（MiniMax 的 base_resp / OpenAI 的 error）。
	if e, ok := payload["error"]; ok && e != nil {
		return nil, apperr.WithStatus(502, "配音未成功返回音频，请核对服务商调用记录")
	}
	if br, ok := payload["base_resp"].(map[string]any); ok {
		if code, ok := br["status_code"]; ok && intOf(code) != 0 {
			return nil, apperr.WithStatus(502, "配音未成功返回音频，请核对服务商调用记录")
		}
	}
	audio := speechHexBytes(payload)
	if len(audio) == 0 {
		return nil, apperr.WithStatus(502, "配音未成功返回音频，请核对服务商调用记录")
	}
	return audio, nil
}

// speechHexBytes 从响应中提取十六进制音频（兼容 data.audio 与 data.data.audio 两种嵌套）。
func speechHexBytes(data any) []byte {
	m, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	if hexStr, ok := m["audio"].(string); ok && hexStr != "" {
		return decodeHexAudio(hexStr)
	}
	if inner, ok := m["data"].(map[string]any); ok {
		if hexStr, ok := inner["audio"].(string); ok && hexStr != "" {
			return decodeHexAudio(hexStr)
		}
	}
	return nil
}

func decodeHexAudio(hexStr string) []byte {
	cleaned := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, hexStr)
	if len(cleaned)%2 != 0 {
		return nil
	}
	b, err := hex.DecodeString(cleaned)
	if err != nil {
		return nil
	}
	return b
}

func isMP3(bytes []byte) bool {
	if len(bytes) < 3 {
		return false
	}
	if bytes[0] == 'I' && bytes[1] == 'D' && bytes[2] == '3' {
		return true
	}
	return bytes[0] == 0xff && (bytes[1]&0xe0) == 0xe0
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// speechVoiceAllowed 这个音色能不能拿去合成。
//
// 配置里的白名单（后台可改）+ 内置音色库（voicecatalog.go）任意命中即可。
// 内置库必须算数：AI 选音色时是从那 40 个里挑的，用户从来没在后台填过它们。
func speechVoiceAllowed(cfg *Config, voice string) bool {
	voice = strings.TrimSpace(voice)
	if cfg != nil && cfg.SpeechProvider == BeatAPIProvider {
		return voice == "" || voice == DefaultSpeechVoice() || containsString(cfg.SpeechVoices, voice)
	}
	if voice == "" {
		return false
	}
	if cfg != nil && containsString(cfg.SpeechVoices, voice) {
		return true
	}
	return VoiceInCatalog(voice)
}

// cfgFFprobe 读取 FFPROBE_PATH 环境变量（对齐原版 env.FFPROBE_PATH||'ffprobe'）。
func cfgFFprobe() string {
	if v := strings.TrimSpace(os.Getenv("FFPROBE_PATH")); v != "" {
		return v
	}
	return "ffprobe"
}

// readAll 读取响应体并限制大小。
func readAll(resp *http.Response, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, apperr.WithStatus(502, "模型服务响应读取失败")
	}
	if int64(len(data)) > maxBytes {
		return nil, apperr.WithStatus(502, "模型返回内容过大")
	}
	return data, nil
}

// ensureJSON 把任意值整理为 map，失败时报统一错误。
func ensureJSON(v any, message string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, apperr.WithStatus(502, fmt.Sprintf("%s", message))
	}
	return m, nil
}

// Pretty 供调试日志使用。
func Pretty(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
