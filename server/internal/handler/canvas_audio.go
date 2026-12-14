package handler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

type canvasAudioResult struct {
	URL      string `json:"url"`
	VideoURL string `json:"videoUrl,omitempty"`
	Label    string `json:"label"`
	Mode     string `json:"mode"`
	Model    string `json:"model,omitempty"`
}

// ExtractAudio 拆出无声视频与原音轨，或从音轨中分离人声。
func (h *CanvasHandler) ExtractAudio(c *gin.Context) {
	var body struct {
		URL  string `json:"url"`
		Mode string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	project, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if project.Archived {
		apperr.Fail(c, apperr.WithStatus(http.StatusConflict, "项目已归档，请先恢复"))
		return
	}
	if err := h.repo.RequireMedia(c.Request.Context(), middleware.UserID(c), body.URL); err != nil {
		apperr.Fail(c, err)
		return
	}

	// Leave time to send a useful error before the HTTP server's 5-minute write deadline.
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Minute+30*time.Second)
	defer cancel()
	ctx = h.repo.TrackMedia(ctx, middleware.UserID(c))
	result, err := h.extractAudio(ctx, body.URL, body.Mode)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *CanvasHandler) extractAudio(ctx context.Context, url, mode string) (canvasAudioResult, error) {
	var result canvasAudioResult
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "background" {
		return result, apperr.WithStatus(http.StatusGone, "背景音提取已下线")
	}
	if h.ffmpeg == "" || h.ffprobe == "" || h.mediaDir == "" {
		return result, apperr.WithStatus(http.StatusServiceUnavailable, "服务端未配置 FFmpeg 或 FFprobe，无法分离音视频")
	}
	if mode != "vocal" {
		mode = "separate"
	}
	result.Mode = mode
	url = strings.TrimSpace(url)
	if end := strings.IndexAny(url, "?#"); end >= 0 {
		url = url[:end]
	}
	key := storage.Canonical(url)
	if _, err := provider.MediaPath(key, h.mediaDir); err != nil || filepath.Ext(key) != ".mp4" {
		return result, apperr.New("请选择画布上的 MP4 视频")
	}
	src, err := storage.LocalizeFile(ctx, h.mediaDir, key)
	if err != nil {
		return result, apperr.NotFound("视频文件不可读，请检查素材后重试")
	}
	if err := h.checkAudioStream(ctx, src); err != nil {
		return result, err
	}

	dir, err := os.MkdirTemp(h.mediaDir, "tmp-audio-split-")
	if err != nil {
		return result, apperr.WithStatus(http.StatusInternalServerError, "无法写入分离结果")
	}
	defer os.RemoveAll(dir)
	id := provider.NewID()
	audioName := id + ".mp3"
	videoName := id + ".mp4"
	audioTmp := filepath.Join(dir, audioName)
	videoTmp := filepath.Join(dir, videoName)
	if mode == "separate" {
		if err := splitAudioVideo(ctx, h.ffmpeg, src, audioTmp, videoTmp); err != nil {
			return result, err
		}
		result.Label = "完整音轨"
	} else {
		model, err := h.separateVoice(ctx, src, dir, audioTmp)
		if err != nil {
			return result, err
		}
		result.Model = model
		result.Label = "提取人声"
	}

	if ctx.Err() != nil {
		return result, canvasAudioProcessError(ctx, "分离音视频失败")
	}
	// 两个文件全部生成后才发布。移动视频失败时撤回音频，避免留下半套结果。
	audioPath := filepath.Join(h.mediaDir, audioName)
	if err := moveCanvasMedia(audioTmp, audioPath); err != nil {
		return result, err
	}
	if mode == "separate" {
		videoPath := filepath.Join(h.mediaDir, videoName)
		if err := moveCanvasMedia(videoTmp, videoPath); err != nil {
			_ = os.Remove(audioPath)
			return result, err
		}
		result.VideoURL = storage.Publish(ctx, videoPath, "/media/"+videoName, "video/mp4")
	}
	result.URL = storage.Publish(ctx, audioPath, "/media/"+audioName, "audio/mpeg")
	return result, nil
}

func (h *CanvasHandler) checkAudioStream(ctx context.Context, src string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, h.ffprobe,
		"-v", "error", "-select_streams", "a:0", "-show_entries", "stream=index", "-of", "csv=p=0", src,
	).Output()
	if err != nil {
		return canvasAudioProcessError(ctx, "无法读取视频音轨，请检查视频文件及 FFprobe 配置")
	}
	if strings.TrimSpace(string(output)) == "" {
		return apperr.WithStatus(http.StatusUnprocessableEntity, "这个视频没有音轨")
	}
	return nil
}

func splitAudioVideo(ctx context.Context, ffmpeg, src, audio, video string) error {
	return runCanvasAudioTool(ctx, ffmpeg, "分离音视频失败，请检查视频格式", []string{
		"-nostdin", "-hide_banner", "-v", "error", "-i", src,
		"-map", "0:a:0", "-vn", "-c:a", "libmp3lame", "-q:a", "2", audio,
		"-map", "0:V:0", "-an", "-c:v", "copy", "-movflags", "+faststart", video,
	})
}

const canvasVoiceModel = "UVR_MDXNET_9482"

func (h *CanvasHandler) separateVoice(ctx context.Context, src, dir, audio string) (string, error) {
	script, model := canvasSeparationFiles()
	if script == "" {
		return "", apperr.WithStatus(http.StatusServiceUnavailable, "人声分离模型未安装，请部署 scripts/audio-separation 目录")
	}
	python, err := canvasSeparationPython(filepath.Dir(script))
	if err != nil {
		return "", apperr.WithStatus(http.StatusServiceUnavailable, "人声分离需要 Python，请配置 AUDIO_SEPARATION_PYTHON")
	}

	select {
	case h.speechSeparation <- struct{}{}:
		defer func() { <-h.speechSeparation }()
	case <-ctx.Done():
		return "", canvasAudioProcessError(ctx, "人声分离失败")
	}
	mix := filepath.Join(dir, "mix.wav")
	if err := runCanvasAudioTool(ctx, h.ffmpeg, "无法解码视频音轨", []string{
		"-nostdin", "-hide_banner", "-v", "error", "-i", src, "-map", "0:a:0",
		"-vn", "-ac", "2", "-ar", "44100", "-c:a", "pcm_s16le", mix,
	}); err != nil {
		return "", err
	}
	separated := filepath.Join(dir, "stem.wav")
	if err := runCanvasAudioTool(ctx, python,
		"人声分离模型运行失败，请检查模型文件和 Python 的 numpy、onnxruntime 依赖", []string{script, model, mix, separated, "vocal"}); err != nil {
		return "", err
	}
	if err := runCanvasAudioTool(ctx, h.ffmpeg, "无法保存分离后的音频", []string{
		"-nostdin", "-hide_banner", "-v", "error", "-i", separated,
		"-c:a", "libmp3lame", "-q:a", "2", audio,
	}); err != nil {
		return "", err
	}
	return canvasVoiceModel, nil
}

func canvasSeparationFiles() (string, string) {
	relative := filepath.Join("scripts", "audio-separation")
	directories := []string{relative}
	if exe, err := os.Executable(); err == nil {
		directories = append(directories, filepath.Join(filepath.Dir(exe), relative))
	}
	for _, dir := range directories {
		script := filepath.Join(dir, "separate.py")
		model := filepath.Join(dir, canvasVoiceModel+".onnx")
		scriptInfo, scriptErr := os.Stat(script)
		modelInfo, modelErr := os.Stat(model)
		if scriptErr == nil && modelErr == nil && scriptInfo.Mode().IsRegular() && modelInfo.Mode().IsRegular() {
			return script, model
		}
	}
	return "", ""
}

func canvasSeparationPython(scriptDir string) (string, error) {
	if python := strings.TrimSpace(os.Getenv("AUDIO_SEPARATION_PYTHON")); python != "" {
		return exec.LookPath(python)
	}
	venv := filepath.Join(scriptDir, "..", "..", ".audio-venv")
	venvPython, systemPython := filepath.Join(venv, "bin", "python"), "python3"
	if runtime.GOOS == "windows" {
		venvPython, systemPython = filepath.Join(venv, "Scripts", "python.exe"), "python"
	}
	if python, err := exec.LookPath(venvPython); err == nil {
		return python, nil
	}
	return exec.LookPath(systemPython)
}

func runCanvasAudioTool(ctx context.Context, command, failure string, args []string) error {
	output, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() == nil {
		log.Printf("[canvas audio] %s: %v %.1200s", filepath.Base(command), err, output)
	}
	return canvasAudioProcessError(ctx, failure)
}

func canvasAudioProcessError(ctx context.Context, failure string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return apperr.WithStatus(http.StatusGatewayTimeout, "音视频分离超时，请重试")
	}
	if ctx.Err() != nil {
		return apperr.New("音视频分离已取消")
	}
	return apperr.WithStatus(http.StatusUnprocessableEntity, failure)
}

func moveCanvasMedia(src, dst string) error {
	if info, err := os.Stat(src); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return apperr.WithStatus(http.StatusUnprocessableEntity, "分离未生成有效的素材")
	}
	if err := os.Rename(src, dst); err != nil {
		log.Printf("[canvas audio] save %s: %v", filepath.Base(dst), err)
		return apperr.WithStatus(http.StatusInternalServerError, "无法保存分离结果")
	}
	return nil
}
