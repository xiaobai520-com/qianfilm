package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

const segmentEnhancePriceSlot = 4

var segmentEnhanceResolutions = [...]int{720, 1080, 1440, 2160}

func readSegmentEnhancePrices(ctx context.Context, db *sql.DB) (map[int]int, error) {
	prices := make(map[int]int, len(segmentEnhanceResolutions))
	for _, resolution := range segmentEnhanceResolutions {
		prices[resolution] = 0
	}
	var raw string
	err := db.QueryRowContext(ctx, "SELECT data FROM app_features WHERE slot=?", segmentEnhancePriceSlot).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return prices, nil
	}
	var saved map[int]*int
	if err != nil || json.Unmarshal([]byte(raw), &saved) != nil {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "暂时无法读取高清化积分配置")
	}
	return validateSegmentEnhancePrices(saved)
}

func validateSegmentEnhancePrices(values map[int]*int) (map[int]int, error) {
	invalid := apperr.New("请为 720p、1080p、1440p 和 2160p 填写 0–2147483647 之间的整数积分")
	if len(values) != len(segmentEnhanceResolutions) {
		return nil, invalid
	}
	prices := make(map[int]int, len(values))
	for _, resolution := range segmentEnhanceResolutions {
		points := values[resolution]
		if points == nil || *points < 0 || *points > 2147483647 {
			return nil, invalid
		}
		prices[resolution] = *points
	}
	return prices, nil
}

func (h *FeaturesHandler) GetSegmentEnhancePrices(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	prices, err := readSegmentEnhancePrices(c.Request.Context(), h.sqlDB)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"prices": prices})
}

func (h *FeaturesHandler) SaveSegmentEnhancePrices(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	var input struct {
		Prices map[int]*int `json:"prices"`
	}
	if c.ShouldBindJSON(&input) != nil {
		apperr.Fail(c, apperr.New("高清化积分格式不正确"))
		return
	}
	prices, err := validateSegmentEnhancePrices(input.Prices)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	raw, _ := json.Marshal(prices)
	_, err = h.sqlDB.ExecContext(c.Request.Context(), `INSERT INTO app_features (slot,data,revision,updated_by,updated_at)
		VALUES (?,?,1,?,?) ON DUPLICATE KEY UPDATE data=VALUES(data),revision=revision+1,
		updated_by=VALUES(updated_by),updated_at=VALUES(updated_at)`,
		segmentEnhancePriceSlot, string(raw), middleware.UserID(c), time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "保存高清化积分失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"prices": prices})
}

func (h *BillingHandler) quoteSegmentEnhance(user *model.User, project *domain.Project, input map[string]any) (map[string]any, error) {
	ctx := context.Background()
	prices, err := readSegmentEnhancePrices(ctx, h.db)
	if err != nil {
		return nil, err
	}
	resolution, _ := input["resolution"].(float64)
	points, supported := prices[int(resolution)]
	if !supported || resolution != float64(int(resolution)) {
		return nil, apperr.New("请选择支持的高清化画质")
	}
	episodeID, segmentID := strOf(input["episodeId"]), strOf(input["segmentId"])
	episode, err := episodeOf(project, episodeID)
	if err != nil {
		return nil, err
	}
	segment, _, err := segmentForExport(episode, segmentID, int(resolution))
	if err != nil {
		return nil, err
	}
	shots, _ := segment["shots"].([]any)
	for _, raw := range shots {
		shot, _ := raw.(map[string]any)
		if err := h.projects.RequireMedia(ctx, user.ID, strOf(shot["video"])); err != nil {
			return nil, err
		}
	}
	input["enhanceSegment"] = segment
	if h.isAdmin(user) {
		points = 0
	}
	quote := map[string]any{"required": points > 0, "total": points, "currency": "CNY",
		"hash":  dramaQuoteHash(model.JobSegmentEnhance, project.ID, project.Revision, episode.ID, segmentID, resolution, points),
		"items": []any{map[string]any{"kind": model.JobSegmentEnhance, "label": fmt.Sprintf("分段高清化 · %dp", int(resolution)), "credits": points}}}
	if points > 0 {
		if !user.UsesBonnieWallet() {
			return nil, apperr.WithCode(http.StatusConflict, "BONNIE_LINK_REQUIRED", "请先关联 Bonnie 账号后再提交高清化")
		}
		if !h.points.Enabled() {
			return nil, apperr.WithStatus(http.StatusServiceUnavailable, "Bonnie 共享积分暂不可用")
		}
		quote["walletSource"] = "bonnie"
	}
	return quote, nil
}

func (h *JobHandler) SegmentVideo(c *gin.Context) {
	job, err := h.store.GetJob(c.Param("id"))
	if err != nil || job == nil || job.OwnerID != middleware.UserID(c) || job.Kind != model.JobSegmentEnhance || job.Status != "completed" {
		apperr.Fail(c, apperr.NotFound("高清化视频暂不可用"))
		return
	}
	var result struct {
		Video      string `json:"segmentVideo"`
		Resolution int    `json:"resolution"`
	}
	if json.Unmarshal([]byte(job.Input), &result) != nil || !provider.IsLocalMediaVideo(result.Video) {
		apperr.Fail(c, apperr.NotFound("高清化视频暂不可用"))
		return
	}
	path, err := storage.LocalizeFile(c.Request.Context(), mediaDir, result.Video)
	if err != nil {
		apperr.Fail(c, apperr.NotFound("高清化视频暂不可下载"))
		return
	}
	mode := "attachment"
	if c.Query("inline") == "1" {
		mode = "inline"
	}
	c.Header("Content-Type", "video/mp4")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Disposition", contentDisposition(mode, fmt.Sprintf("分段高清化-%dp.mp4", result.Resolution)))
	c.File(path)
}
