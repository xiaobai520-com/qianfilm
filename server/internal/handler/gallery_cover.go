package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

// Cover serves the uploaded canvas cover or a still from an episode's video.
func (h *GalleryHandler) Cover(c *gin.Context) {
	work, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	if work.CanvasNodeCount > 0 {
		key := repo.MediaKey(work.Cover)
		file, err := storage.LocalizeFile(ctx, h.mediaDir, key)
		if err != nil {
			apperr.Fail(c, apperr.NotFound("作品封面暂时无法读取"))
			return
		}
		c.Header("Content-Type", storage.MimeByExt(filepath.Ext(key)))
		c.Header("Cache-Control", "private, no-store")
		c.File(file)
		return
	}
	if !h.canReadVideo(c, work.OwnerID, work.Video) {
		return
	}
	path, err := h.videoCover(ctx, work.Video)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = apperr.WithStatus(http.StatusGatewayTimeout, "作品封面生成超时，请稍后重试")
		}
		apperr.Fail(c, err)
		return
	}
	c.Header("Content-Type", "image/jpeg")
	c.Header("Cache-Control", "private, no-store")
	c.File(path)
}

// Video serves the published work video through the API domain.
//
// 小程序直接对 COS 域名调 wx.downloadFile 时，真机要求该域名在
// 「downloadFile 合法域名」里；视频组件能播并不代表 downloadFile 能下。
// 走这个同源端点后，下载只依赖 API 域名，和封面/项目导出保持同一出口。
func (h *GalleryHandler) Video(c *gin.Context) {
	work, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	if !h.canReadVideo(c, work.OwnerID, work.Video) {
		return
	}
	path, err := provider.MediaFile(work.Video, h.mediaDir)
	if err != nil || path == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusNotFound, "作品视频暂时无法读取"))
		return
	}
	name := strings.TrimSpace(work.Title)
	if name == "" {
		name = "video"
	}
	c.Header("Content-Type", "video/mp4")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Accept-Ranges", "bytes")
	c.Header("Content-Disposition", contentDisposition("attachment", name+".mp4"))
	c.File(path)
}

func (h *GalleryHandler) canReadVideo(c *gin.Context, ownerID, video string) bool {
	allowed, err := repo.OwnsMedia(h.db.WithContext(c.Request.Context()), ownerID, video)
	if err != nil {
		apperr.Fail(c, err)
		return false
	}
	if !allowed {
		apperr.Fail(c, apperr.NotFound("作品视频不存在"))
	}
	return allowed
}

func (h *GalleryHandler) videoCover(ctx context.Context, ref string) (string, error) {
	if cut := strings.IndexAny(ref, "?#"); cut >= 0 {
		ref = ref[:cut]
	}
	key := storage.Canonical(ref)
	// Gallery records can contain historical CDN URLs. Resolve only known storage media keys.
	source, err := provider.MediaPath(key, h.mediaDir)
	if err != nil || !strings.HasSuffix(key, ".mp4") {
		return "", apperr.NotFound("找不到作品视频")
	}
	sum := sha256.Sum256([]byte(key))
	path := filepath.Join(h.coverDir, hex.EncodeToString(sum[:])+".jpg")
	if coverExists(path) {
		return path, nil
	}
	select {
	case h.coverWorkers <- struct{}{}:
		defer func() { <-h.coverWorkers }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if coverExists(path) {
		return path, nil
	}
	input := []string{"-protocol_whitelist", "file"}
	if !coverExists(source) {
		// Let FFmpeg seek with HTTP ranges against our configured storage, even when
		// the MP4 index is at the end. A first frame should not download the whole film.
		source = storage.RemoteURL(key)
		if source == "" {
			return "", apperr.NotFound("作品视频暂时无法读取")
		}
		input = []string{"-protocol_whitelist", "http,https,tcp,tls", "-seekable", "1", "-rw_timeout", "12000000"}
	}
	if err := os.MkdirAll(h.coverDir, 0755); err != nil {
		return "", err
	}
	tmp := filepath.Join(h.coverDir, provider.NewID()+".jpg")
	defer os.Remove(tmp)
	args := append([]string{"-loglevel", "error", "-nostdin"}, input...)
	args = append(args,
		"-f", "mov", "-threads", "1", "-i", source,
		"-map", "0:V:0", "-frames:v", "1", "-vf", "scale=480:480:force_original_aspect_ratio=decrease",
		"-q:v", "3", "-threads", "1", tmp,
	)
	_, err = provider.RunProcess(ctx, h.ffmpeg, args)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || !coverExists(tmp) {
		return "", apperr.WithStatus(http.StatusUnprocessableEntity, "未能读取作品视频的第一帧")
	}
	if err := os.Rename(tmp, path); err != nil && !coverExists(path) {
		return "", err
	}
	return path, nil
}

func coverExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}
