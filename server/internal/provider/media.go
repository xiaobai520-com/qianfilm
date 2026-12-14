package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "golang.org/x/image/webp"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

// mediaNameRe 匹配媒体文件名：32 位 hex（provider 生成，NewID）或
// 36 位 UUID（用户上传，handler mediaUID）+ 合法扩展名。
var mediaNameRe = regexp.MustCompile(`^([a-f0-9]{32}|[a-f0-9-]{36})\.(png|jpg|webp|svg|mp4|srt|mp3|wav|m4a|aac)$`)

// NewID 对应 store.mjs 的 uid()：32 位十六进制（16 字节随机）。
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// MediaPath 只做「规范媒体键 → 本地路径」的换算，**不检查文件是否存在**。
//
// 给 /media 直读用：本地缺失时那里要 302 到云端，而不是先把整个文件下载下来。
func MediaPath(mediaURL, mediaDir string) (string, error) {
	mediaURL = storage.Canonical(mediaURL)
	if !strings.HasPrefix(mediaURL, "/media/") {
		return "", apperr.New("素材地址无效")
	}
	name := mediaURL[7:]
	if !mediaNameRe.MatchString(name) {
		return "", apperr.New("素材地址无效")
	}
	return filepath.Join(mediaDir, name), nil
}

// MediaFile 对应 worker.mjs 的 mediaFile()：取素材**可读**的本地路径。
//
// 启用云端存储后本地目录只是热缓存：文件被清理过时按需回源，
// ffmpeg / ASR / 打包拿到的永远是真实存在的路径。
// 兼容 32 位 hex（provider 生成）与 36 位 UUID（用户上传）两种命名。
func MediaFile(mediaURL, mediaDir string) (string, error) {
	key := storage.Canonical(mediaURL)
	path, err := MediaPath(key, mediaDir)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return path, nil
	}
	local, err := storage.LocalizeFile(context.Background(), mediaDir, key)
	if err != nil {
		return "", apperr.WithStatus(404, "素材文件不在本地，且从云端回源失败，请重新生成")
	}
	return local, nil
}

// DetectMedia 对应 providers.mjs 的 detectMedia()：魔数识别。
func DetectMedia(b []byte, kind string) (string, error) {
	switch kind {
	case "audio":
		if len(b) > 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE" {
			return "wav", nil
		}
		if len(b) > 12 && string(b[4:8]) == "ftyp" {
			return "m4a", nil
		}
		if len(b) > 2 && b[0] == 255 && b[1]&0xF6 == 0xF0 {
			return "aac", nil
		}
		if (len(b) > 3 && string(b[0:3]) == "ID3") || (len(b) > 2 && b[0] == 255 && b[1]&224 == 224) {
			return "mp3", nil
		}
		return "", apperr.New("仅支持 MP3 / WAV / M4A / AAC 音频")
	case "image":
		if len(b) > 8 && bytes.Equal(b[0:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
			return "png", nil
		}
		if len(b) > 3 && b[0] == 255 && b[1] == 216 && b[2] == 255 {
			return "jpg", nil
		}
		if len(b) > 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
			return "webp", nil
		}
		return "", apperr.New("仅支持 PNG、JPEG 或 WebP 图片")
	case "video":
		if len(b) > 8 && string(b[4:8]) == "ftyp" {
			return "mp4", nil
		}
		return "", apperr.New("仅支持 MP4 视频")
	}
	return "", apperr.New("素材类型无效")
}

// DownloadMedia 对应 media-download.mjs 的 downloadMedia()：
// 下载生成结果（HTTPS、域名白名单、大小上限）。
func DownloadMedia(ctx context.Context, client *http.Client, rawURL string, hosts []string, maxBytes int64) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https") || u.User != nil {
		return nil, apperr.WithStatus(502, "生成结果地址无效")
	}
	allowed := false
	for _, h := range hosts {
		if h != "" && strings.EqualFold(u.Hostname(), h) {
			allowed = true
			break
		}
	}
	if !allowed || u.Port() != "" && u.Port() != "443" {
		return nil, apperr.WithStatus(502, "生成结果域名未获管理员允许")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, apperr.WithStatus(502, "生成结果地址无效")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, apperr.WithStatus(502, "生成文件下载中断，可重试查询原任务")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.WithStatus(502, "无法下载生成结果，请重试查询原任务")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, apperr.WithStatus(502, "生成文件下载失败或超过大小限制")
	}
	if int64(len(data)) > maxBytes {
		return nil, apperr.WithStatus(413, "生成文件超过存储限制")
	}
	return data, nil
}

// ImageRefError 表示某张参考图**取到了文件，但内容不是图片**。
//
// 服务商对这种情况只会回一句：
//
//	HTTP 400 image data 1 failed: Invalid image url: cannot identify image file
//
// 既不说哪张、也不说为什么。所以这里在发出去之前就把定位信息带上：
// 是哪个 /media 键、读到多少字节、实际是什么内容（HTML/JSON/截断）。
type ImageRefError struct {
	URL    string
	Size   int
	Reason string
}

func (e *ImageRefError) Error() string {
	return fmt.Sprintf("参考图 %s 不是有效图片（%d 字节，%s），请重新生成或重新上传这张图", e.URL, e.Size, e.Reason)
}

// InlineImages 对应 provider-media.mjs 的 inlineImages()：
// 把 /media/ 引用读成 data URL，总量 40MB 上限。
//
// 严格模式：任意一张不可用就整体报错（视频的首帧/尾帧不能被悄悄丢掉，
// 否则会生成一条画面完全不对的视频）。错误里带具体文件，用户知道该修哪张。
func InlineImages(urls []string, mediaDir string) ([]string, error) {
	result := make([]string, 0, len(urls))
	total := 0
	for _, u := range urls {
		data, err := imageData(u, mediaDir)
		if err != nil {
			return nil, err
		}
		total += len(data)
		if total > 40*1024*1024 {
			return nil, apperr.New("参考图片总量过大，请减少图片或压缩后上传")
		}
		result = append(result, data)
	}
	return result, nil
}

// InlineImagesLenient 宽松模式：跳过读不出图片的参考图，其余照常内联。
//
// 给「一次参考图很多的批量任务」用（资产/分镜图）：一张坏图不该让整条渲染失败 ——
// 尤其是服务商那句 400 根本没说清是哪张，用户只能看着 7/40 失败干瞪眼。
// 返回被跳过的清单，调用方可以记进任务结果里提示用户。
func InlineImagesLenient(urls []string, mediaDir string) (images []string, skipped []string) {
	total := 0
	for _, u := range urls {
		data, err := imageData(u, mediaDir)
		if err != nil {
			skipped = append(skipped, u)
			log.Printf("[provider] 跳过不可用的参考图 path=%s err=%v", u, err)
			continue
		}
		total += len(data)
		if total > 40*1024*1024 {
			// 超总大小就停，已经收下的照常用
			skipped = append(skipped, u)
			break
		}
		images = append(images, data)
	}
	return images, skipped
}

func imageData(mediaURL, mediaDir string) (string, error) {
	mediaURL = storage.Canonical(mediaURL)
	// 命名规则与 MediaPath 保持一致：32 位 hex（provider 生成）或 36 位 UUID（用户上传），
	// 都必须带扩展名。曾用 len(mediaURL)==7+36 硬判长度 → 带 .png 的 UUID 一律被拒，
	// 用户上传的主角参考图进不了视频请求（角色跟参考图对不上）。
	rawName := strings.TrimPrefix(mediaURL, "/media/")
	ok := strings.HasPrefix(mediaURL, "/media/") && mediaNameRe.MatchString(rawName)
	var ext string
	if ok {
		switch filepath.Ext(rawName) {
		case ".png":
			ext = "png"
		case ".jpg":
			ext = "jpeg"
		case ".webp":
			ext = "webp"
		default:
			ok = false
		}
	}
	if !ok {
		// 报错必须点名是哪张图、什么格式：只说一句「须为已保存的 PNG、JPEG 或 WebP」
		// 用户根本不知道该改哪张参考图（真实案例：钻戒资产用的还是演示模式的 .svg 占位图）。
		name := rawName
		if name == "" {
			name = mediaURL
		}
		suffix := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
		if suffix != "" && suffix != "png" && suffix != "jpg" && suffix != "jpeg" && suffix != "webp" {
			return "", apperr.New(fmt.Sprintf(
				"参考图「%s」是 %s 格式，视频/图片模型只认 PNG、JPEG、WebP：请给这个资产重新生成或上传一张位图后再试",
				name, strings.ToUpper(suffix)))
		}
		return "", apperr.New(fmt.Sprintf(
			"参考图「%s」不是已保存的素材（文件名需为 32 位 ID 或 UUID）：请重新上传这张参考图", name))
	}
	// 走 MediaFile：本地热缓存被清理过时自动从云端回源。
	p, err := MediaFile(mediaURL, mediaDir)
	if err != nil {
		return "", apperr.New("参考图片为空或超过 16 MB")
	}
	b, err := os.ReadFile(p)
	if err == nil && (len(b) == 0 || len(b) > 16*1024*1024) {
		err = fmt.Errorf("size %d", len(b))
	}
	// 内容校验：扩展名说它是 png，不代表里面真是 png。
	// 实测踩过两类：云端回源把错误页（HTML/XML）存成了 .png；文件被截断。
	// 这种图发给服务商只有一个结果 —— “cannot identify image file”。
	actual, sniffErr := DetectMedia(b, "image")
	if err == nil && sniffErr != nil {
		// 本地文件内容是坏的：强制从云端重下一份再试一次。
		// 本地缓存只要非空就不会自动回源，坏文件会一直坏下去。
		if fresh, ferr := storage.LocalizeFileForce(context.Background(), mediaDir, mediaURL); ferr == nil && fresh != "" {
			if nb, rerr := os.ReadFile(fresh); rerr == nil && len(nb) > 0 && len(nb) <= 16*1024*1024 {
				if nExt, nErr := DetectMedia(nb, "image"); nErr == nil {
					b, actual, sniffErr = nb, nExt, nil
				}
			}
		}
	}
	if err != nil || sniffErr != nil {
		size := len(b)
		reason := "文件读不出来"
		if err != nil {
			reason = "读取失败：" + err.Error()
		} else {
			reason = "内容不是 PNG/JPEG/WebP（可能是被截断，或存成了网页/错误页）"
		}
		return "", &ImageRefError{URL: mediaURL, Size: size, Reason: reason}
	}
	// 以**实际内容**的格式发出去：上传时改了扩展名的图（.png 里装 jpeg）
	// 若还按扩展名声明 MIME，有些服务商会在解码前就按声明类型挑解码器而失败。
	if actual != "" {
		if actual == "jpg" {
			actual = "jpeg"
		}
		ext = actual
	}
	return fmt.Sprintf("data:image/%s;base64,%s", ext, base64Encode(b)), nil
}

const (
	videoImageMinAspect    = 0.39
	videoImageMaxAspect    = 2.50
	seedanceImageMinAspect = 0.4
	seedanceImageMinSide   = 300
	seedanceImageMaxSide   = 6000
)

// NormalizeVideoImage prepares a separate reference image when its dimensions
// or aspect ratio need adjustment for the selected model.
func NormalizeVideoImage(ctx context.Context, mediaURL, mediaDir, ffmpegPath, model string) (string, bool, error) {
	key := storage.Canonical(mediaURL)
	path := ""
	cleanup := func() {}
	if strings.HasPrefix(key, "/media/") {
		local, err := MediaFile(key, mediaDir)
		if err != nil {
			return "", false, err
		}
		path = local
	} else if strings.HasPrefix(key, "https://") || strings.HasPrefix(key, "http://") {
		local, err := downloadVideoImageSource(ctx, key, mediaDir)
		if err != nil {
			return "", false, err
		}
		path = local
		cleanup = func() { _ = os.Remove(local) }
	} else {
		return key, false, nil
	}
	defer cleanup()

	width, height := 0, 0
	file, openErr := os.Open(path)
	if openErr == nil {
		config, _, decodeErr := image.DecodeConfig(file)
		_ = file.Close()
		if decodeErr == nil {
			width, height = config.Width, config.Height
		}
	}
	filter := videoImageFilter(width, height, model)
	if filter == "" {
		return key, false, nil
	}

	if strings.TrimSpace(ffmpegPath) == "" {
		ffmpegPath = "ffmpeg"
	}
	derivedName := NewID() + ".jpg"
	derivedPath := filepath.Join(mediaDir, derivedName)
	processCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if _, err := RunProcess(processCtx, ffmpegPath, []string{
		"-y", "-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", path, "-vf", filter, "-frames:v", "1", "-q:v", "2", "-threads", "1", derivedPath,
	}); err != nil {
		_ = os.Remove(derivedPath)
		return "", false, apperr.WithStatus(422, fmt.Sprintf(
			"参考图「%s」（%d × %d）自动调整失败，请检查 FFmpeg 或更换图片", filepath.Base(key), width, height))
	}
	if info, statErr := os.Stat(derivedPath); statErr != nil || info.Size() == 0 {
		_ = os.Remove(derivedPath)
		return "", false, apperr.WithStatus(422, "参考图调整后未生成有效图片，请更换参考图")
	}

	derivedKey := "/media/" + derivedName
	if published := storage.Publish(ctx, derivedPath, derivedKey, "image/jpeg"); storage.Default().Remote() && published == derivedKey {
		_ = os.Remove(derivedPath)
		return "", false, apperr.WithStatus(502, "调整后的参考图未能上传到媒体存储，请稍后重试")
	}
	log.Printf("[video] 参考图 %s（%d×%d）已调整为 %s", filepath.Base(key), width, height, derivedKey)
	return derivedKey, true, nil
}

func videoImageFilter(width, height int, model string) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	seedance := isArkSeedance(model) || cdanceRe.MatchString(model)
	minAspect := videoImageMinAspect
	if seedance {
		minAspect = seedanceImageMinAspect
	}
	filters := make([]string, 0, 3)
	if ratio := float64(width) / float64(height); ratio < minAspect || ratio > videoImageMaxAspect {
		cropWidth := min(width, int(float64(height)*videoImageMaxAspect))
		cropHeight := min(height, int(float64(width)/minAspect))
		filters = append(filters, fmt.Sprintf("crop=%d:%d:%d:%d:exact=1", cropWidth, cropHeight, (width-cropWidth)/2, (height-cropHeight)/2))
		width, height = cropWidth, cropHeight
	}
	if seedance {
		shortSide, longSide := min(width, height), max(width, height)
		scale := 1.0
		if shortSide < seedanceImageMinSide {
			scale = float64(seedanceImageMinSide) / float64(shortSide)
		} else if longSide > seedanceImageMaxSide {
			scale = float64(seedanceImageMaxSide) / float64(longSide)
		}
		if scale != 1 {
			width, height = int(math.Round(float64(width)*scale)), int(math.Round(float64(height)*scale))
			filters = append(filters, fmt.Sprintf("scale=%d:%d:flags=lanczos", width, height))
		}
	}
	return strings.Join(filters, ",")
}

func downloadVideoImageSource(ctx context.Context, rawURL, mediaDir string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", apperr.WithStatus(422, "参考图地址无效，无法检查图片宽高比")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return "", apperr.WithStatus(422, "参考图下载失败，无法检查图片宽高比")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", apperr.WithStatus(422, "参考图下载失败，无法检查图片宽高比")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 16*1024*1024+1))
	if err != nil || len(data) == 0 || len(data) > 16*1024*1024 {
		return "", apperr.WithStatus(422, "参考图过大或无法读取，无法检查图片宽高比")
	}
	if _, err := DetectMedia(data, "image"); err != nil {
		return "", apperr.WithStatus(422, "参考图地址返回的内容不是 PNG、JPEG 或 WebP 图片")
	}
	ext := "jpg"
	if strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "png") {
		ext = "png"
	}
	path := filepath.Join(mediaDir, NewID()+"."+ext)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func base64Encode(b []byte) string {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var sb strings.Builder
	for i := 0; i < len(b); i += 3 {
		var chunk [3]byte
		copy(chunk[:], b[i:])
		n := (uint32(chunk[0]) << 16) | (uint32(chunk[1]) << 8) | uint32(chunk[2])
		sb.WriteByte(chars[(n>>18)&63])
		sb.WriteByte(chars[(n>>12)&63])
		if i+1 < len(b) {
			sb.WriteByte(chars[(n>>6)&63])
		} else {
			sb.WriteByte('=')
		}
		if i+2 < len(b) {
			sb.WriteByte(chars[n&63])
		} else {
			sb.WriteByte('=')
		}
	}
	return sb.String()
}

// SafeUsage 对应 provider-media.mjs 的 safeUsage()：只保留白名单数值字段。
func SafeUsage(value any) map[string]any {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	allowed := map[string]bool{
		"input_tokens": true, "output_tokens": true, "prompt_tokens": true,
		"completion_tokens": true, "total_tokens": true, "generated_images": true,
		"output_images": true, "seconds": true,
	}
	out := map[string]any{}
	for k, v := range obj {
		if allowed[k] {
			if n, ok := v.(float64); ok && n >= 0 {
				out[k] = n
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MarshalCompact 供写 job.input 等场景统一 JSON 形状。
func MarshalCompact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
