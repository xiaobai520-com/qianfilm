package handler

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"qianfilm/internal/apperr"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
)

const (
	// Slot 1 is the existing feature toggle document.
	siteStorageSlot      = 2
	defaultSiteStorageMB = 4096
	maxSiteStorageMB     = 2147483647
)

func readSiteStorageLimit(db *gorm.DB) (int, error) {
	var raw string
	err := db.Raw("SELECT data FROM app_features WHERE slot = ?", siteStorageSlot).Row().Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultSiteStorageMB, nil
	}
	if err != nil {
		return 0, apperr.WithStatus(http.StatusServiceUnavailable, "暂时无法读取全站素材存储额度")
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 0 || limit > maxSiteStorageMB {
		return 0, apperr.WithStatus(http.StatusServiceUnavailable, "全站素材存储额度配置无效")
	}
	return limit, nil
}

func (h *FeaturesHandler) GetSiteStorage(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	limit, err := readSiteStorageLimit(h.db.WithContext(c.Request.Context()))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	quotas, err := features.ReadQuotas(c.Request.Context(), h.sqlDB)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"totalStorageMB": limit, "quotas": quotas})
}

func (h *FeaturesHandler) SaveSiteStorage(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	var body struct {
		TotalStorageMB *int             `json:"totalStorageMB"`
		Quotas         *features.Quotas `json:"quotas"`
	}
	if c.ShouldBindJSON(&body) != nil || body.TotalStorageMB == nil || *body.TotalStorageMB < 0 || *body.TotalStorageMB > maxSiteStorageMB {
		apperr.Fail(c, apperr.New("全站素材存储额度须为 0–2147483647 之间的整数（MB）"))
		return
	}
	if body.Quotas != nil && !body.Quotas.Valid() {
		apperr.Fail(c, apperr.New("全局额度必须是 0–2147483647 之间的整数"))
		return
	}
	limit := *body.TotalStorageMB
	ctx := c.Request.Context()
	tx, err := h.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	defer tx.Rollback()
	if err := lockSiteQuota(tx, "storage-uploads"); err != nil {
		apperr.Fail(c, err)
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO app_features (slot,data,revision,updated_by,updated_at)
		VALUES (?,?,1,?,?) ON DUPLICATE KEY UPDATE data=VALUES(data),revision=revision+1,
		updated_by=VALUES(updated_by),updated_at=VALUES(updated_at)`,
		siteStorageSlot, strconv.Itoa(limit), middleware.UserID(c), time.Now().UTC().Format(time.RFC3339Nano))
	if err == nil && body.Quotas != nil {
		err = features.SaveQuotas(ctx, tx, *body.Quotas, middleware.UserID(c))
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "保存全局额度失败"))
		return
	}
	features.PurgeCaches(context.WithoutCancel(ctx))
	c.JSON(http.StatusOK, gin.H{"totalStorageMB": limit, "quotas": body.Quotas})
}
