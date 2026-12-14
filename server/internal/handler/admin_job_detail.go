package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/jobtrace"
	"qianfilm/internal/model"
)

func (h *AdminHandler) JobDetail(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	db := h.db.WithContext(c.Request.Context())
	var job model.Job
	if err := db.First(&job, "id = ?", c.Param("id")).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			apperr.Fail(c, apperr.NotFound("任务不存在"))
		} else {
			apperr.Fail(c, apperr.WithStatus(500, "读取任务失败"))
		}
		return
	}
	if h.jobs != nil {
		h.jobs.ReadProgress(c.Request.Context(), &job)
	}

	after, err := strconv.ParseUint(c.DefaultQuery("after", "0"), 10, 64)
	if err != nil {
		apperr.Fail(c, apperr.New("无效的记录页码"))
		return
	}
	const pageSize = 25
	traces := make([]model.JobTrace, 0, pageSize)
	if err := db.Where("job_id = ? AND id > ?", job.ID, after).Order("id ASC").Limit(pageSize + 1).Find(&traces).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取生成记录失败"))
		return
	}
	var next uint64
	if len(traces) > pageSize {
		traces = traces[:pageSize]
		next = traces[len(traces)-1].ID
	}
	result := gin.H{
		"id": job.ID, "projectId": job.ProjectID, "kind": job.Kind, "status": job.Status,
		"error": jobtrace.Text(job.Error), "createdAt": job.CreatedAt, "updatedAt": job.UpdatedAt,
		"input": jobtrace.JSON(json.RawMessage(job.Input)), "records": traces, "nextAfter": next,
	}
	if after == 0 && len(traces) == 0 && job.Kind == "canvas-node" {
		if historical := historicCanvasJobInput(db, job); historical != "" {
			result["historicalCanvasInput"] = historical
		}
	}
	c.JSON(http.StatusOK, result)
}

// Older tasks did not record HTTP calls. The first revision saved after the
// job was submitted preserves the project state immediately before that write.
func historicCanvasJobInput(db *gorm.DB, job model.Job) string {
	var input struct {
		Revision int64 `json:"revision"`
		Targets  []struct {
			NodeID string `json:"canvasNodeId"`
		} `json:"targets"`
	}
	if json.Unmarshal([]byte(job.Input), &input) != nil || input.Revision <= 0 || len(input.Targets) == 0 {
		return ""
	}
	var revision model.Revision
	if err := db.Where("project_id = ? AND created_at >= ? AND version <= ?", job.ProjectID, job.CreatedAt, input.Revision).
		Order("id ASC").First(&revision).Error; err != nil {
		return ""
	}
	var state struct {
		Canvas *domain.Canvas `json:"canvas"`
	}
	if json.Unmarshal([]byte(revision.Data), &state) != nil || state.Canvas == nil {
		return ""
	}
	nodes := make([]map[string]any, 0, len(input.Targets))
	for _, target := range input.Targets {
		if details := canvas.GenerationInput(*state.Canvas, target.NodeID); details != nil {
			nodes = append(nodes, details)
		}
	}
	if len(nodes) == 0 {
		return ""
	}
	return jobtrace.JSON(map[string]any{"revision": revision.Version, "nodes": nodes})
}
