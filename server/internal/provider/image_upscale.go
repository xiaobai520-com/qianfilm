package provider

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

const RealESRGANModel = "real-esrgan"

// Old canvases stored this instruction when upscale still called a picture model.
const LegacyCanvasUpscalePrompt = "在保持人物、构图、光线和整体风格完全一致的前提下，对这张图进行高清放大，补全皮肤、布料、材质和边缘细节，不要新增或删除画面内容。"

const (
	realESRGANWeights = "realesrgan-x4plus"
	upscaleFactor     = 4
	maxSourcePixels   = 4096 * 4096
)

// A single local inference at a time avoids exhausting the GPU when a canvas
// runs several upscale nodes in parallel. Waiting remains cancellable.
var upscaleGPU = make(chan struct{}, 1)

func (c *Config) realESRGAN() (string, error) {
	name := "realesrgan-ncnn-vulkan"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	configured := strings.TrimSpace(c.RealESRGANPath)
	candidates := []string{configured}
	if configured == "" {
		candidates = []string{
			filepath.Join("tools", "realesrgan", name),
			filepath.Join("..", "tools", "realesrgan", name),
		}
		if exe, err := os.Executable(); err == nil {
			base := filepath.Dir(exe)
			candidates = append(candidates, filepath.Join(base, "tools", "realesrgan", name), filepath.Join(base, "..", "tools", "realesrgan", name))
		}
		candidates = append(candidates, name)
	}
	missingWeights, inaccessible := false, false
	for _, candidate := range candidates {
		binary, err := exec.LookPath(candidate)
		if err != nil {
			inaccessible = inaccessible || errors.Is(err, os.ErrPermission)
			continue
		}
		binary, err = filepath.Abs(binary)
		if err != nil {
			continue
		}
		weights := filepath.Join(filepath.Dir(binary), "models", realESRGANWeights)
		if readableUpscaleWeight(weights+".param") && readableUpscaleWeight(weights+".bin") {
			return binary, nil
		}
		missingWeights = true
	}
	switch {
	case missingWeights:
		return "", apperr.Conflict("服务器已找到 Real-ESRGAN，但无法读取模型权重。请检查可执行文件旁 models 目录下的 realesrgan-x4plus.param 和 realesrgan-x4plus.bin。")
	case inaccessible:
		return "", apperr.Conflict("服务器上的 Real-ESRGAN 无执行权限，请检查文件权限和千影后端运行账号。")
	case configured != "":
		return "", apperr.Conflict("服务器配置的 REAL_ESRGAN_PATH 找不到可执行文件，请核对路径并重启千影后端。")
	default:
		return "", apperr.Conflict("服务器找不到 Real-ESRGAN 可执行文件。请安装 Linux 或 Windows 对应版本，或配置 REAL_ESRGAN_PATH 后重启后端。")
	}
}

func readableUpscaleWeight(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func (c *Config) AssertCanvasUpscaleReady() error {
	_, err := c.realESRGAN()
	return err
}

func UpscaleCanvasImage(ctx context.Context, cfg *Config, reference, mediaDir string) (map[string]any, error) {
	binary, err := cfg.realESRGAN()
	if err != nil {
		return nil, err
	}
	key := storage.Canonical(reference)
	if strings.HasPrefix(key, "/media/") {
		if end := strings.IndexAny(key, "?#"); end >= 0 {
			key = key[:end]
		}
	}
	if _, err := MediaPath(key, mediaDir); err != nil {
		return nil, apperr.Conflict("高清放大需要一张已保存的原图")
	}
	source, err := storage.LocalizeFile(ctx, mediaDir, key)
	if err != nil {
		return nil, apperr.Conflict("高清放大的原图不可用，请重新上传")
	}
	input, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	size, _, err := image.DecodeConfig(input)
	if err != nil || size.Width <= 0 || size.Height <= 0 {
		return nil, apperr.Conflict("高清放大仅支持可读取的 PNG、JPEG 或 WebP 原图")
	}
	// Avoid an unbounded allocation in ncnn and in the output decoder.
	if size.Width > maxSourcePixels/size.Height {
		return nil, apperr.Conflict("原图过大，请先等比缩小后再高清放大")
	}

	select {
	case upscaleGPU <- struct{}{}:
	case <-ctx.Done():
		return nil, apperr.New("任务已取消")
	}
	defer func() { <-upscaleGPU }()

	workDir, err := os.MkdirTemp(mediaDir, "upscale-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	workDir, err = filepath.Abs(workDir)
	if err != nil {
		return nil, err
	}
	resultPath := filepath.Join(workDir, "output.png")
	inputPath := filepath.Join(workDir, "input.png")
	if _, err := input.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	picture, _, err := image.Decode(input)
	if err != nil {
		return nil, apperr.Conflict("无法读取用于高清放大的原图")
	}
	// The native tool only needs a PNG and an ASCII filename. This also handles
	// WebP sources and Chinese filenames without relying on the tool's codecs.
	file, err := os.Create(inputPath)
	if err != nil {
		return nil, err
	}
	encodeErr := png.Encode(file, picture)
	closeErr := file.Close()
	if encodeErr != nil {
		return nil, encodeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}

	callCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(callCtx, binary, "-i", "input.png", "-o", "output.png", "-f", "png", "-s", strconv.Itoa(upscaleFactor),
		"-n", realESRGANWeights, "-m", filepath.Join(filepath.Dir(binary), "models"))
	cmd.Dir = workDir
	if output, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, apperr.New("任务已取消")
		}
		if callCtx.Err() != nil {
			return nil, apperr.WithStatus(504, "Real-ESRGAN 高清放大超时")
		}
		log.Printf("[upscale] Real-ESRGAN: %v: %s", err, truncate(string(output), 600))
		return nil, apperr.WithStatus(502, "Real-ESRGAN 高清放大失败，请管理员检查显卡和模型文件")
	}
	if ctx.Err() != nil {
		return nil, apperr.New("任务已取消")
	}
	output, err := os.Open(resultPath)
	if err != nil {
		return nil, apperrImage("Real-ESRGAN 未返回高清图片")
	}
	resultSize, err := png.DecodeConfig(output)
	_ = output.Close()
	if err != nil || resultSize.Width != size.Width*upscaleFactor || resultSize.Height != size.Height*upscaleFactor {
		return nil, apperrImage(fmt.Sprintf("Real-ESRGAN 未返回原比例的四倍图片（原图 %d×%d）", size.Width, size.Height))
	}
	filename := NewID() + ".png"
	path := filepath.Join(mediaDir, filename)
	if err := os.Rename(resultPath, path); err != nil {
		return nil, err
	}
	url := "/media/" + filename
	storage.Upload(ctx, path, url, "image/png")
	return map[string]any{"url": url, "source": "local", "model": RealESRGANModel}, nil
}
