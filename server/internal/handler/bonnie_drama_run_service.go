package handler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
	"qianfilm/internal/storage"
)

type DramaEventsResponse struct {
	RunID     string              `json:"runId"`
	Status    string              `json:"status"`
	Stage     string              `json:"stage"`
	Progress  int                 `json:"progress"`
	Events    []DramaRunEventView `json:"events"`
	LatestSeq int64               `json:"latestSeq"`
	Terminal  bool                `json:"terminal"`
}

type DramaUploadResponse struct {
	UploadID  string `json:"uploadId"`
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

func (h *BonnieDramaHandler) createRunForUser(ctx context.Context, user *model.User,
	body DramaCreateRunRequest) (*DramaRunView, bool, error) {
	if h == nil || !h.ready() {
		return nil, false, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, false, apperr.Unauthorized("请先登录")
	}
	body.ClientRunID = strings.TrimSpace(body.ClientRunID)
	body.QuoteID = strings.TrimSpace(body.QuoteID)
	body.QuoteHash = strings.TrimSpace(body.QuoteHash)
	if body.ClientRunID == "" || body.QuoteID == "" || body.QuoteHash == "" {
		return nil, false, dramaBadRequest("DRAMA_INPUT_INVALID", "", "clientRunId、quoteId 和 quoteHash 不能为空")
	}
	if body.Approval != "confirmed" {
		return nil, false, dramaBadRequest("DRAMA_INPUT_INVALID", "approval", "请先确认报价")
	}
	if existing, err := loadDramaRunByClient(h.db, user.ID, body.ClientRunID); err != nil {
		return nil, false, err
	} else if existing != nil {
		return dramaRunToView(existing), true, nil
	}
	quote, err := loadDramaQuote(h.db, body.QuoteID, user.ID)
	if err != nil {
		return nil, false, dramaBadRequest("DRAMA_QUOTE_EXPIRED", "quoteId", "报价不存在或已失效")
	}
	if time.Now().After(quote.ExpiresAt) {
		return nil, false, dramaBadRequest("DRAMA_QUOTE_EXPIRED", "quoteId", "报价已过期，请重新报价")
	}
	if quote.QuoteHash != body.QuoteHash {
		return nil, false, dramaConflict("DRAMA_QUOTE_CHANGED", "quoteHash", "报价已变化，请刷新后重试")
	}
	if quote.ClientRunID != body.ClientRunID {
		return nil, false, dramaBadRequest("DRAMA_INPUT_INVALID", "clientRunId", "报价与 clientRunId 不匹配")
	}
	if quote.UsedAt != nil {
		return nil, false, dramaConflict("DRAMA_QUOTE_CHANGED", "quoteId", "该报价已使用，请重新报价")
	}
	// Best-effort balance re-check. The job billing path remains authoritative;
	// a transient wallet outage must not make the run impossible to create.
	if h.billing != nil && h.billing.enabled && h.billing.points != nil && h.billing.points.Enabled() {
		if balance, err := h.billing.sharedBalance(ctx, user); err == nil && balance.Available < quote.EstimatedCredits {
			return nil, false, dramaConflict("DRAMA_WALLET_INSUFFICIENT", "wallet",
				"Bonnie 共享积分不足，请充值后重试")
		}
	}
	var req DramaRequest
	if err := json.Unmarshal([]byte(quote.RequestJSON), &req); err != nil {
		return nil, false, dramaBadRequest("DRAMA_INPUT_INVALID", "", "报价请求已损坏")
	}
	episodes := req.Episode.Count
	source := req.Source.Prompt
	if req.Source.Type == "script" {
		source = req.Source.Script
	}
	countSource := "user"
	if req.Mode == dramaModeWhole {
		episodes = estimateWholeEpisodes(source, req.Episode.DurationSeconds)
		countSource = "estimated"
	}
	if err := markDramaQuoteUsed(h.db, quote.ID, time.Now()); err != nil {
		return nil, false, err
	}
	now := time.Now()
	run := &dramaRunRow{
		ID: newID(), OwnerID: user.ID, ClientRunID: req.ClientRunID,
		ContractVersion: req.ContractVersion, Mode: req.Mode,
		Status: dramaStatusQueued, Stage: dramaStageValidating,
		QuoteID: quote.ID, QuoteHash: quote.QuoteHash,
		RequestJSON: quote.RequestJSON, PlanJSON: quote.PlanJSON,
		PlannedEpisodes: episodes, EpisodeCountSource: countSource,
		EstimatedCredits: quote.EstimatedCredits, UpperCredits: quote.EstimatedCredits,
		CreatedAt: now, UpdatedAt: now,
	}
	if run.PlannedEpisodes < 1 {
		run.PlannedEpisodes = 1
	}
	if err := createDramaRun(h.db, run); err != nil {
		return nil, false, err
	}
	h.emit(run.ID, "run.created", dramaStageValidating, 0, run.PlannedEpisodes, 0,
		"", map[string]any{"mode": run.Mode, "episodeCount": run.PlannedEpisodes})
	h.startRun(run.ID)
	return dramaRunToView(run), false, nil
}

func (h *BonnieDramaHandler) runViewForUser(user *model.User, runID string) (*DramaRunView, error) {
	if h == nil || !h.ready() {
		return nil, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	run, err := loadDramaRunOwned(h.db, runID, user.ID)
	if err != nil {
		return nil, err
	}
	return dramaRunToView(run), nil
}

func (h *BonnieDramaHandler) eventsForUser(user *model.User, runID string, after int64, limit int) (*DramaEventsResponse, error) {
	if h == nil || !h.ready() {
		return nil, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	run, err := loadDramaRunOwned(h.db, runID, user.ID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	events, err := dramaEventsAfter(h.db, run.ID, after, limit)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []DramaRunEventView{}
	}
	latest, _ := latestDramaEventSeq(h.db, run.ID)
	return &DramaEventsResponse{
		RunID: run.ID, Status: run.Status, Stage: run.Stage, Progress: run.Progress,
		Events: events, LatestSeq: latest, Terminal: isTerminalDramaStatus(run.Status),
	}, nil
}

func (h *BonnieDramaHandler) actionRunForUser(ctx context.Context, user *model.User,
	runID string, body DramaActionRequest) (*DramaRunView, bool, error) {
	if h == nil || !h.ready() {
		return nil, false, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, false, apperr.Unauthorized("请先登录")
	}
	run, err := loadDramaRunOwned(h.db, runID, user.ID)
	if err != nil {
		return nil, false, err
	}
	body.Action = strings.TrimSpace(body.Action)
	switch body.Action {
	case "cancel":
		run.CancelRequested = true
		_ = saveDramaRun(h.db, run)
		if run.ProjectID != "" {
			var jobs []model.Job
			_ = h.db.Where("project_id = ? AND status IN ?", run.ProjectID,
				[]string{"queued", "running", model.JobAwaitingBonnie}).Find(&jobs).Error
			for _, job := range jobs {
				_ = h.store.Cancel(job.ID)
			}
		}
		if run.Status == dramaStatusApproval || run.Status == dramaStatusQueued {
			h.cancelRun(run)
		}
		return dramaRunToView(run), false, nil
	case "retry_stage", "retry_episode":
		if run.Status != dramaStatusFailed && run.Status != dramaStatusCancelled {
			return nil, false, dramaConflict("DRAMA_INPUT_INVALID", "action", "只有失败或取消的任务可以重试")
		}
		run.Status = dramaStatusQueued
		run.Stage = dramaStageValidating
		run.ErrorCode = ""
		run.ErrorMessage = ""
		run.CancelRequested = false
		run.ApprovalRequired = false
		run.FinishedAt = nil
		if err := saveDramaRun(h.db, run); err != nil {
			return nil, false, err
		}
		h.startRun(run.ID)
		return dramaRunToView(run), true, nil
	case "approve_quote":
		if !run.ApprovalRequired || run.Status != dramaStatusApproval {
			return nil, false, dramaConflict("DRAMA_INPUT_INVALID", "action", "当前任务不需要二次确认")
		}
		if body.QuoteHash == "" || body.QuoteHash != run.FinalQuoteHash {
			return nil, false, dramaConflict("DRAMA_QUOTE_CHANGED", "quoteHash", "报价已变化，请刷新后重试")
		}
		now := time.Now()
		run.ApprovedAt = &now
		run.ApprovalRequired = false
		run.UpperCredits = run.FinalCredits
		run.EstimatedCredits = run.FinalCredits
		run.Status = dramaStatusQueued
		run.Stage = dramaStageQuotingProduction
		if err := saveDramaRun(h.db, run); err != nil {
			return nil, false, err
		}
		h.emit(run.ID, "quote.approved", dramaStageQuotingProduction, 0, run.PlannedEpisodes, 35,
			"", map[string]any{"estimatedCredits": run.EstimatedCredits})
		h.startRun(run.ID)
		return dramaRunToView(run), true, nil
	default:
		return nil, false, dramaBadRequest("DRAMA_INPUT_INVALID", "action", "不支持的操作")
	}
}

func (h *BonnieDramaHandler) artifactsForUser(user *model.User, runID string) (*DramaArtifactsResponse, error) {
	if h == nil || !h.ready() {
		return nil, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	run, err := loadDramaRunOwned(h.db, runID, user.ID)
	if err != nil {
		return nil, err
	}
	project, err := h.refreshProject(run)
	if err != nil {
		return nil, err
	}
	out := DramaArtifactsResponse{
		RunID: run.ID, ProjectID: project.ID, Mode: run.Mode,
		EpisodeCount: len(project.Episodes), Episodes: []DramaEpisodeArtifact{},
	}
	for i, ep := range project.Episodes {
		item := DramaEpisodeArtifact{Index: i + 1, Title: ep.Title}
		if ep.Export != nil {
			item.Video = ep.Export.Video
			item.Subtitle = ep.Export.Subtitle
			item.DurationSeconds = ep.Export.Duration
		}
		out.Episodes = append(out.Episodes, item)
	}
	out.FullSeriesVideo = run.FullSeriesVideo
	if h.publicBase != "" {
		out.Project = &DramaProjectLink{ID: project.ID, URL: h.publicBase + "/#/project/" + project.ID}
	} else {
		out.Project = &DramaProjectLink{ID: project.ID}
	}
	return &out, nil
}

func (h *BonnieDramaHandler) uploadReferenceForUser(ctx context.Context, user *model.User,
	kind, encoded string) (*DramaUploadResponse, error) {
	if h == nil || !h.ready() {
		return nil, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	if kind == "" {
		kind = "image"
	}
	if kind != "image" && kind != "audio" {
		return nil, dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "kind", "只支持上传参考图或参考音频")
	}
	if len(encoded) > 23*1024*1024 {
		return nil, dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "base64", "参考媒体不能超过 16 MB")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 || len(raw) > 16*1024*1024 {
		return nil, dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "base64", "参考媒体大小必须在 1 字节到 16 MB 之间")
	}
	// Content-addressed upload ids make MCP retries safe: the same bytes for the
	// same user return the same upload instead of collecting duplicate files.
	sum := sha256.Sum256(raw)
	uploadID := "up" + hex.EncodeToString(sum[:16])
	var existing dramaUploadRow
	result := h.db.Where("id = ? AND owner_id = ?", uploadID, user.ID).Limit(1).Find(&existing)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected > 0 && time.Now().Before(existing.ExpiresAt) {
		return &DramaUploadResponse{
			UploadID: existing.ID, URL: existing.URL, ExpiresAt: existing.ExpiresAt.UTC().Format(time.RFC3339),
		}, nil
	}
	url, err := h.saveDramaMedia(user.ID, raw, kind)
	if err != nil {
		return nil, err
	}
	expires := time.Now().Add(2 * time.Hour)
	row := &dramaUploadRow{
		ID: uploadID, OwnerID: user.ID, URL: url, Mime: storage.MimeByExt(path.Ext(url)),
		Bytes: int64(len(raw)), ExpiresAt: expires, CreatedAt: time.Now(),
	}
	if err := h.db.Save(row).Error; err != nil {
		return nil, err
	}
	return &DramaUploadResponse{
		UploadID: row.ID, URL: row.URL, ExpiresAt: expires.UTC().Format(time.RFC3339),
	}, nil
}

// publicMediaURL makes artifact links absolute for the MCP response. Remote
// storage/CDN wins; without it the site origin is used so the user can open
// the link in the browser where their Qianfilm session is available.
func (h *BonnieDramaHandler) publicMediaURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	if remote := storage.PublicURL(raw); remote != "" && remote != raw {
		return remote
	}
	if strings.HasPrefix(raw, "/") {
		if h != nil && h.publicBase != "" {
			return h.publicBase + raw
		}
		return raw
	}
	return raw
}
