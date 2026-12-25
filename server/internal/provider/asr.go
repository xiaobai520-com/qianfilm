package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

// AnalyzeSubtitles 对齐原项目 subtitle-analysis.mjs 的 analyzeSubtitles()：
// 用 ffmpeg 从镜头视频抽取单声道 16kHz WAV，再交给本地 faster-whisper
// （ASR_PYTHON + scripts/asr/transcribe.py --model ASR_MODEL_PATH）做离线
// 人声识别，返回字幕 cues。音频永远不出本机。
//
// 前置：镜头必须有 video 且形如 /media/<uuid>.mp4；ASR 环境已配置（AsrReady）。
func AnalyzeSubtitles(ctx context.Context, cfg *Config, ffmpegPath, mediaDir string, shot map[string]any, language string) (map[string]any, error) {
	// 报错要指到具体缺哪一项：早期一律「尚未安装」，管理员不知道该装 python 还是模型。
	if !cfg.AsrReady() {
		return nil, apperr.WithStatus(409, cfg.AsrHint())
	}
	video := strOf(shot["video"])
	// mediaVideoRe 只认 UUID 命名；旧版本上传的文件是 32 位 hex 命名，
	// 用同一套 URL 结构却匹配不上，会被误报成「请先准备视频」。放宽到两种都认。
	if !IsLocalMediaVideo(video) {
		return nil, apperr.WithStatus(409, "请先准备当前镜头视频")
	}
	// 临时目录：mediaDir 下 asr-*，识别完删除。
	dir, err := os.MkdirTemp(mediaDir, "asr-")
	if err != nil {
		return nil, apperr.WithStatus(422, "人声识别失败，请核对模型安装和视频音轨；已有字幕保留")
	}
	defer os.RemoveAll(dir)
	audio := filepath.Join(dir, "speech.wav")

	sourceStart := floatOf(shot["sourceStart"])
	duration := floatOf(shot["duration"])
	dialogue := strOf(shot["dialogue"])

	// ffmpeg 抽音轨：对齐原版 -ss sourceStart -i media/video -t duration -vn -ac 1 -ar 16000 -threads 1
	// 走 MediaFile：本地热缓存被清理过时先回源，否则 ffmpeg 会报找不到输入文件。
	mediaPath, err := MediaFile(video, mediaDir)
	if err != nil {
		return nil, err
	}
	ffArgs := []string{
		"-nostdin", "-v", "error",
		"-ss", trimFloat(sourceStart),
		"-i", mediaPath,
		"-t", trimFloat(duration),
		"-vn", "-ac", "1", "-ar", "16000", "-threads", "1",
		audio,
	}
	if _, err := RunProcess(ctx, ffmpegPath, ffArgs); err != nil {
		return nil, err
	}
	if info, err := os.Stat(audio); err != nil || info.Size() > 3000000 {
		return nil, apperr.WithStatus(400, "识别音频过长")
	}

	// 构造 hint（对齐原版：去人名标签、去括号注释，截断 1000 字）。
	hint := cleanDialogueHint(dialogue)

	// 调 transcribe.py（脚本路径与二进制同目录，优先 scripts/asr/transcribe.py）。
	scriptPath := asrScriptPath()
	if scriptPath == "" {
		return nil, apperr.WithStatus(409, "原声字幕识别脚本缺失：找不到 scripts/asr/transcribe.py，请重新部署服务端")
	}
	// 先验一次 python 与模型目录，避免把「环境没装好」笼统报成「人声识别失败」。
	if err := asrEnvCheck(ctx, cfg); err != nil {
		return nil, err
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 600*time.Second)
	defer cancel()
	args := []string{scriptPath, "--model", cfg.ASRModelPath, "--audio", audio, "--hint", hint}
	if language != "" && language != "auto" {
		args = append(args, "--language", language)
	}
	out, err := exec.CommandContext(cmdCtx, cfg.ASRPython, args...).Output()
	if err != nil {
		if cmdCtx.Err() != nil {
			return nil, apperr.New("任务已取消")
		}
		return nil, apperr.WithStatus(422, "人声识别失败，请核对模型安装和视频音轨；已有字幕保留")
	}

	// encoding/json would silently replace invalid UTF-8 inside text with �.
	if !utf8.Valid(out) {
		return nil, apperr.WithStatus(422, "字幕识别结果编码无效，已有字幕保留")
	}

	var result struct {
		Language string `json:"language"`
		Cues     []struct {
			Text  string  `json:"text"`
			Start float64 `json:"start"`
			End   float64 `json:"end"`
		} `json:"cues"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, apperr.WithStatus(422, "人声识别失败，请核对模型安装和视频音轨；已有字幕保留")
	}

	// validateCues 对齐原版：start>=0, end<=duration, end>start。
	cues := []map[string]any{}
	for _, c := range result.Cues {
		start := c.Start
		if start < 0 {
			start = 0
		}
		end := c.End
		if end > duration {
			end = duration
		}
		if end > start {
			cues = append(cues, map[string]any{"text": c.Text, "start": start, "end": end})
		}
	}
	if len(cues) == 0 {
		return nil, ErrNoSubtitleSpeech
	}
	lang := result.Language
	if len([]rune(lang)) > 20 {
		lang = string([]rune(lang)[:20])
	}
	return map[string]any{
		"cues":      cues,
		"source":    subtitleSource(shot),
		"model":     "faster-whisper-small",
		"language":  lang,
		"createdAt": time.Now().UTC().Format(time.RFC3339),
	}, nil
}

var ErrNoSubtitleSpeech = apperr.WithStatus(422, "未识别到清晰人声，原字幕保留；可导入 SRT 或手动校时")

// AnalyzeTimelineSubtitles reads the rendered mix in windows below the WAV size limit.
func AnalyzeTimelineSubtitles(ctx context.Context, cfg *Config, ffmpegPath, mediaDir, video string, duration float64) ([]map[string]any, error) {
	const window = 75.0
	var cues []map[string]any
	for start := 0.0; start < duration; start += window {
		result, err := AnalyzeSubtitles(ctx, cfg, ffmpegPath, mediaDir, map[string]any{
			"video": video, "sourceStart": start, "duration": math.Min(window, duration-start),
		}, "auto")
		if err == ErrNoSubtitleSpeech {
			continue
		}
		if err != nil {
			return nil, err
		}
		part, _ := result["cues"].([]map[string]any)
		for _, cue := range part {
			cue["start"] = floatOf(cue["start"]) + start
			cue["end"] = floatOf(cue["end"]) + start
		}
		cues = append(cues, part...)
	}
	if len(cues) == 0 {
		return nil, ErrNoSubtitleSpeech
	}
	return cues, nil
}

// IsLocalMediaVideo 判断镜头 video 是不是「本项目自己的 mp4 素材」。
//
// 原版只认 /^\/media\/[a-f0-9-]{36}\.mp4$/（36 位 UUID），但本项目 provider
// 产出的视频是 32 位 hex（NewID）+ .mp4，用户上传的是 36 位 UUID。
// 只认 UUID 会把 provider 生成的镜头全部误报成「请先准备当前镜头视频」，
// 所以这里复用 MediaPath 的同一套命名门槛，只额外要求扩展名是 mp4。
//
// 入队校验（handler）与识别执行（AnalyzeSubtitles）共用它，保证两处说法一致。
func IsLocalMediaVideo(video string) bool {
	if strings.HasPrefix(video, "data:") || strings.HasPrefix(video, "http://") || strings.HasPrefix(video, "https://") {
		return false
	}
	key := storage.Canonical(video)
	if !strings.HasPrefix(key, "/media/") {
		return false
	}
	name := key[7:]
	if !mediaNameRe.MatchString(name) {
		return false
	}
	return strings.HasSuffix(strings.ToLower(name), ".mp4")
}

// asrEnvCheck 真去验一遍解释器与模型目录，把「配了但不通」和「没配」区分开。
//
// AsrReady 只看字符串非空，管理员把路径写成占位符也能过。真到识别时才
// 报「人声识别失败」，看起来像模型/音轨问题，实际是环境没装好。
func asrEnvCheck(ctx context.Context, cfg *Config) error {
	py := cfg.ASRPython
	if _, err := os.Stat(py); err != nil {
		return apperr.WithStatus(409, "原声字幕识别环境不可用：ASR_PYTHON 指向的文件不存在（"+py+"）")
	}
	// 模型目录必须含 model.bin；Systran/faster-whisper-* 的权重都叫这个名字。
	modelBin := filepath.Join(cfg.ASRModelPath, "model.bin")
	if info, err := os.Stat(modelBin); err != nil || info.IsDir() {
		return apperr.WithStatus(409, "原声字幕识别环境不可用：ASR_MODEL_PATH 下没有 model.bin（"+cfg.ASRModelPath+"）")
	}
	// 解释器能跑才算真装上（venv 建失败、依赖没装都会在这里暴露）。
	//
	// 只 import 不够：faster-whisper 1.2.x 声明 av>=11 但没上界，而 PyAV 14
	// 起删掉了 av.open(metadata_errors=...)，装到 av 14+ 时 import 一切正常、
	// 一解码音频就 TypeError（本机实测 av 19.0.2 必崩）。顺手把签名探一遍。
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	probe := "import faster_whisper, av, inspect, sys; " +
		"sys.exit(0 if 'metadata_errors' in inspect.signature(av.open).parameters else 3)"
	out, err := exec.CommandContext(cctx, py, "-c", probe).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len([]rune(msg)) > 200 {
			msg = string([]rune(msg)[:200])
		}
		if msg == "" {
			// 无输出且非 0 退出 = 依赖齐了但 av 与 faster-whisper 对不上。
			return apperr.WithStatus(409, "原声字幕识别环境不可用：av 版本与 faster-whisper 不兼容（需 av<14，推荐 av==13.1.0）")
		}
		return apperr.WithStatus(409, "原声字幕识别环境不可用：ASR_PYTHON 无法 import faster_whisper（"+msg+"）")
	}
	return nil
}

// cleanDialogueHint 对齐原版 hint 处理：
// 去掉行首「人名：」标签、去掉（）或 () 注释，截断 1000 字。
func cleanDialogueHint(dialogue string) string {
	h := dialogue
	h = hintSpeakerRe.ReplaceAllString(h, "")
	h = hintParenRe.ReplaceAllString(h, "")
	r := []rune(h)
	if len(r) > 1000 {
		r = r[:1000]
	}
	return string(r)
}

var hintSpeakerRe = regexp.MustCompile(`(?m)^[^：:\n]{1,30}[：:]\s*`)
var hintParenRe = regexp.MustCompile(`（[^）]*）|\([^)]*\)`)

// subtitleSource 对齐 subtitle-analysis-core.js 的 subtitleSource()：
// 只指纹本地媒体身份与裁剪范围，绝不使用远端 URL。
func subtitleSource(shot map[string]any) string {
	b, _ := json.Marshal([]any{strOf(shot["video"]), floatOf(shot["sourceStart"]), floatOf(shot["duration"])})
	return string(b)
}

// asrScriptPath 定位 transcribe.py：优先当前工作目录下的 scripts/asr/transcribe.py，
// 其次可执行文件同目录的 scripts/asr/transcribe.py。
func asrScriptPath() string {
	candidates := []string{
		filepath.Join("scripts", "asr", "transcribe.py"),
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "scripts", "asr", "transcribe.py"))
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func trimFloat(v float64) string {
	s := fmt.Sprintf("%.6f", v)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

// floatOf 把 any 数值转 float64（JSON 反序列化后是 float64）。
//
// 同时认模型偶发写成字符串的秒数（"5"、"5s"、"5秒"）：这是纯类型漂移，
// 以前会静默变成 0，再被下游判成「时长为 0」而整批失败。
func floatOf(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(s, "秒"), "s"))
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return 0
}
