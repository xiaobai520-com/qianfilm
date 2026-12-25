package handler

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

// rangeBytes 匹配 "bytes=N-M" / "bytes=N-"，对齐原 index.mjs 的 ^bytes=(\d+)-(\d*)$。
var rangeBytes = regexp.MustCompile(`^bytes=(\d+)-(\d*)$`)

// mediaMime 对齐原 index.mjs 的 mime 表（仅媒体子集）。
var mediaMime = map[string]string{
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".webp": "image/webp",
	".mp4":  "video/mp4",
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".srt":  "text/plain; charset=utf-8",
}

// MediaHandler 提供登录后的 /media/* 静态文件。
// 对应原 index.mjs：isMedia → mediaFile() 白名单校验 + Range 支持
// （视频拖进度条）+ private,no-store 缓存语义。
type MediaHandler struct {
	MediaDir string
	DB       *gorm.DB
}

// Serve GET/HEAD /media/:name
//
// 顺序：本地有就直接吐（支持 Range，视频拖进度条）；
// 本地没有但配了云端存储就 302 过去（本地只是热缓存，文件会被清理）；
// 两边都没有才 404。
func (h *MediaHandler) Serve(c *gin.Context) {
	key := "/media/" + c.Param("name")
	path, err := provider.MediaPath(key, h.MediaDir)
	if err != nil {
		apperr.Fail(c, apperr.NotFound("素材不存在"))
		return
	}
	allowed, err := h.canRead(c, key)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if !allowed {
		apperr.Fail(c, apperr.NotFound("素材不存在"))
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		remote := storage.RemoteURL(key)
		if remote == "" {
			apperr.Fail(c, apperr.NotFound("素材不存在"))
			return
		}
		ext := filepath.Ext(path)
		readVideoPixels := c.Query("frameAnalysis") == "1" && ext == ".mp4"
		readImagePixels := c.Query("imagePixels") == "1" && strings.HasPrefix(mediaMime[ext], "image/")
		if !readVideoPixels && !readImagePixels {
			c.Header("Cache-Control", "private, no-store")
			c.Redirect(http.StatusFound, remote)
			return
		}
		// 画布取帧和裁图需要读取像素；通过同源提供已经校验归属的素材。
		if path, err = storage.LocalizeFile(c.Request.Context(), h.MediaDir, key); err != nil {
			apperr.Fail(c, apperr.WithStatus(http.StatusBadGateway, "素材回源失败，请稍后重试"))
			return
		}
		if info, err = os.Stat(path); err != nil || info.IsDir() {
			apperr.Fail(c, apperr.NotFound("素材不存在"))
			return
		}
	}

	ext := strings.ToLower(filepath.Ext(path))
	c.Header("Content-Type", mediaMime[ext])
	if mediaMime[ext] == "" {
		c.Header("Content-Type", "application/octet-stream")
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("Accept-Ranges", "bytes")

	rangeHeader := c.GetHeader("Range")
	if rangeHeader == "" {
		c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
		if c.Request.Method == http.MethodHead {
			c.Status(http.StatusOK)
			return
		}
		c.File(path)
		return
	}

	// Range：仅 bytes=N-M / bytes=N- 两种形态，非法一律 416。
	match := rangeBytes.FindStringSubmatch(rangeHeader)
	if match == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusRequestedRangeNotSatisfiable, "无效的 Range"))
		return
	}
	start, _ := strconv.ParseInt(match[1], 10, 64)
	end := info.Size() - 1
	if match[2] != "" {
		end = min(end, mustInt64(match[2]))
	}
	if start > end || start >= info.Size() {
		apperr.Fail(c, apperr.WithStatus(http.StatusRequestedRangeNotSatisfiable, "无效的 Range"))
		return
	}
	c.Header("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(info.Size(), 10))
	c.Header("Content-Length", strconv.FormatInt(end-start+1, 10))
	c.Status(http.StatusPartialContent)
	if c.Request.Method == http.MethodHead {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return
	}
	io.CopyN(c.Writer, f, end-start+1)
}

func (h *MediaHandler) canRead(c *gin.Context, key string) (bool, error) {
	db := h.DB.WithContext(c.Request.Context())
	owner := middleware.UserID(c)
	allowed, err := repo.OwnsMedia(db, owner, key)
	if allowed || err != nil {
		return allowed, err
	}
	allowed, err = repo.PublicMedia(db, key)
	if allowed || err != nil || owner == "" || !mediaAudioRe.MatchString(key) {
		return allowed, err
	}
	// Unlisting a shared song must not break audio already saved in an owned cut.
	var references int64
	err = db.Model(&model.Project{}).Where("owner_id = ?", owner).Where(`JSON_VALID(data) AND JSON_SEARCH(data, 'one', ?, NULL,
		'$.episodes[*].delivery.voice.url', '$.episodes[*].delivery.music.url', '$.episodeMerges.*.board.nodes[*].data.audioUrl') IS NOT NULL`, key).
		Count(&references).Error
	return references > 0, err
}

func mustInt64(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}
