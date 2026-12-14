package handler

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

const directorImageModel = "deepseek-v4.1-flash"

func directorImageKey(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return storage.Canonical(raw)
}

func directorImageSource(ctx context.Context, db *sql.DB, project *domain.Project, userID, raw string) (string, error) {
	image := directorImageKey(raw)
	if mimeOfPath(image) == "" {
		return "", apperr.New("请选择 PNG、JPEG 或 WebP 图片")
	}
	if _, err := provider.MediaPath(image, ""); err != nil {
		return "", err
	}
	name := strings.TrimPrefix(image, "/media/")
	var owner string
	err := db.QueryRowContext(ctx, "SELECT user_id FROM media_ownership WHERE name=?", name).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if owner != "" {
		if owner == userID {
			return image, nil
		}
		return "", apperr.NotFound("找不到此图片素材")
	}
	// A client-editable canvas reference alone cannot grant access. Older
	// generated images must have a server-side execution receipt.
	var generated bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs j JOIN job_traces t ON t.job_id=j.id
		WHERE j.owner_id=? AND t.type='execution' AND t.error=''
		AND JSON_SEARCH(IF(JSON_VALID(t.response),t.response,'{}'), 'one', ?, NULL,
		'$.url', '$.image', '$.shots[*].image') IS NOT NULL)`, userID, "%"+image).Scan(&generated); err != nil {
		return "", err
	}
	if generated {
		return image, nil
	}
	return "", apperr.NotFound("找不到此图片素材，请先将图片保存到当前画布")
}

// DirectorImage serves a same-origin texture when a cloud-hosted image cannot be read by WebGL.
func (h *JobHandler) DirectorImage(mediaDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := middleware.UserID(c)
		project, err := h.projects.GetOwned(c.Param("id"), userID)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		db, err := h.db.DB()
		if err == nil {
			var image string
			image, err = directorImageSource(c.Request.Context(), db, project, userID, c.Query("image"))
			if err == nil {
				var path string
				path, err = storage.LocalizeFile(c.Request.Context(), mediaDir, image)
				if err == nil {
					c.Header("Cache-Control", "private, max-age=300")
					c.Header("Content-Type", mimeOfPath(path))
					c.Header("X-Content-Type-Options", "nosniff")
					c.File(path)
					return
				}
				err = apperr.NotFound("图片素材回源失败，请重新上传")
			}
		}
		apperr.Fail(c, err)
	}
}

func validateDirectorImageModel(cfg *provider.Config) error {
	if cfg.Mode != "live" || cfg.TextModel != directorImageModel {
		return apperr.WithStatus(http.StatusServiceUnavailable, "DeepSeek 识图服务未配置")
	}
	return cfg.AssertReady("text")
}
