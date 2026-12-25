package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

// BonnieDramaHandler serves short drama MCP tools and manages their durable runs.
type BonnieDramaHandler struct {
	db       *gorm.DB
	projects *repo.ProjectRepo
	store    *worker.Store
	jobs     *JobHandler
	billing  *BillingHandler
	rt       *provider.Runtime

	mediaDir   string
	ffmpeg     string
	ffprobe    string
	publicBase string
	mcp        *bonnieMCP

	ctx context.Context

	mu      sync.Mutex
	eventMu sync.Mutex
	running map[string]bool
	// disableAutoStart is used by tests to create/inspect runs without a worker.
	disableAutoStart bool
}

func (h *BonnieDramaHandler) SetJobs(jobs *JobHandler) { h.jobs = jobs }

func NewBonnieDramaHandler(
	gdb *gorm.DB,
	projects *repo.ProjectRepo,
	store *worker.Store,
	billing *BillingHandler,
	rt *provider.Runtime,
	mediaDir, ffmpeg, ffprobe, publicBase string,
) (*BonnieDramaHandler, error) {
	if gdb == nil {
		return nil, apperr.New("短剧集成数据库未初始化")
	}
	if err := initDramaSchema(gdb); err != nil {
		return nil, err
	}
	h := &BonnieDramaHandler{
		db: gdb, projects: projects, store: store, billing: billing, rt: rt,
		mediaDir: mediaDir, ffmpeg: ffmpeg, ffprobe: ffprobe,
		publicBase: strings.TrimRight(publicBase, "/"),
		running:    map[string]bool{},
	}
	if err := h.configureMCPFromEnv(); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *BonnieDramaHandler) ready() bool {
	return h != nil && h.db != nil && h.projects != nil && h.store != nil && h.billing != nil
}

// MCPEnabled reports whether the direct MCP endpoint has a verified Bonnie
// signing key and can resolve users.
func (h *BonnieDramaHandler) MCPEnabled() bool {
	return h.ready() && h.mcp.enabled()
}

func (h *BonnieDramaHandler) Start(ctx context.Context) {
	if !h.ready() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.ctx = ctx
	rows, err := activeDramaRuns(h.db)
	if err != nil {
		log.Printf("[bonnie-drama] 恢复运行失败: %v", err)
		return
	}
	for i := range rows {
		if rows[i].Status == dramaStatusRunning {
			h.failRun(&rows[i], h.interruptedDramaError(&rows[i]))
			continue
		}
		h.startRun(rows[i].ID)
	}
}

// A worker may commit its failure just before the short-drama runner stops.
// Recover that known cause without resubmitting or changing the worker job.
func (h *BonnieDramaHandler) interruptedDramaError(run *dramaRunRow) error {
	var event dramaRunEventRow
	if err := h.db.Where("run_id = ? AND type = ?", run.ID, "job.created").Order("seq DESC").Take(&event).Error; err == nil {
		var data struct {
			JobID string `json:"jobId"`
		}
		if json.Unmarshal([]byte(event.DataJSON), &data) == nil && data.JobID != "" {
			job, err := h.store.GetOwned(data.JobID, run.OwnerID)
			if err == nil && job.Status == "failed" && job.GenerationErrorCode != "" {
				return dramaJobFailure(job)
			}
		}
	}
	return apperr.New("服务重启导致短剧生成中断，请核查原任务记录")
}

func (h *BonnieDramaHandler) cfg() *provider.Config {
	if h == nil || h.rt == nil {
		return &provider.Config{Mode: "demo"}
	}
	return h.rt.Get()
}

func (h *BonnieDramaHandler) startRun(runID string) {
	if h == nil || runID == "" || h.disableAutoStart {
		return
	}
	h.mu.Lock()
	if h.running[runID] {
		h.mu.Unlock()
		return
	}
	h.running[runID] = true
	h.mu.Unlock()
	go func() {
		defer func() {
			h.mu.Lock()
			delete(h.running, runID)
			h.mu.Unlock()
		}()
		if err := h.executeRun(runID); err != nil {
			log.Printf("[bonnie-drama] run=%s 执行失败: %v", runID, err)
		}
	}()
}

func (h *BonnieDramaHandler) runningOrQueued(runID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running[runID]
}

func (h *BonnieDramaHandler) context() context.Context {
	if h != nil && h.ctx != nil {
		return h.ctx
	}
	return context.Background()
}

func (h *BonnieDramaHandler) emit(runID, typ, stage string, episodeIndex, episodeCount, progress int, message string, data map[string]any) {
	if h == nil || h.db == nil || runID == "" {
		return
	}
	h.eventMu.Lock()
	defer h.eventMu.Unlock()
	ev := &DramaRunEventView{
		Type: typ, Stage: stage, EpisodeIndex: episodeIndex,
		EpisodeCount: episodeCount, Progress: progress, Message: message, Data: data,
	}
	if err := appendDramaEvent(h.db, runID, ev); err != nil {
		log.Printf("[bonnie-drama] 写事件失败 run=%s: %v", runID, err)
	}
}

func (h *BonnieDramaHandler) setStage(run *dramaRunRow, stage string, progress int) error {
	if run == nil {
		return nil
	}
	run.Stage = stage
	run.Progress = progress
	if err := updateDramaRunFields(h.db, run.ID, map[string]any{
		"stage": stage, "progress": progress,
	}); err != nil {
		return err
	}
	h.emit(run.ID, "stage.started", stage, 0, run.PlannedEpisodes, progress, "", nil)
	return nil
}

func (h *BonnieDramaHandler) refreshProject(run *dramaRunRow) (*domain.Project, error) {
	if h == nil || h.projects == nil || run == nil || run.ProjectID == "" {
		return nil, apperr.New("项目尚未创建")
	}
	return h.projects.GetOwned(run.ProjectID, run.OwnerID)
}

func (h *BonnieDramaHandler) updateProject(run *dramaRunRow, fn func(*domain.Project) error) (*domain.Project, error) {
	if h == nil || h.projects == nil || run == nil {
		return nil, apperr.New("项目服务未初始化")
	}
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		p, err := h.projects.GetOwned(run.ProjectID, run.OwnerID)
		if err != nil {
			return nil, err
		}
		if err := fn(p); err != nil {
			return nil, err
		}
		for i := range p.Episodes {
			p.Episodes[i].UsedAssetIDs = nil
		}
		updated, err := h.projects.UpdateOwned(run.ProjectID, run.OwnerID, p.Revision, func(cur *domain.Project) error {
			*cur = *p
			cur.Revision = p.Revision
			return nil
		})
		if err == nil {
			return updated, nil
		}
		lastErr = err
		if !strings.Contains(err.Error(), "已被修改") {
			return nil, err
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil, lastErr
}

func (h *BonnieDramaHandler) runJob(ctx context.Context, run *dramaRunRow, user *model.User,
	project *domain.Project, kind string, input map[string]any, idempotencyKey string) (*model.Job, error) {
	if h == nil || h.store == nil || h.billing == nil || run == nil || user == nil || project == nil {
		return nil, apperr.New("短剧任务服务未初始化")
	}
	if h.dramaCancelRequested(run.ID) {
		return nil, dramaConflict("DRAMA_RUN_CANCELLED", "", "任务已取消")
	}
	if input == nil {
		input = map[string]any{}
	}
	input["kind"] = kind
	input["revision"] = float64(project.Revision)
	input["dramaRunId"] = run.ID
	delete(input, "models")
	// MCP 用户选择的模型：图片走 input.model（ApplyJobModels 已有校验），
	// 文本/视频/配音走 requestedModels，由 ApplyJobModels 校验后写入 models。
	if req, e := dramaDecodeRequest(run); e == nil {
		sel := req.Options.Models
		if sel.Image != "" {
			input["model"] = sel.Image
		}
		requested := map[string]any{}
		if sel.Text != "" {
			requested["text"] = sel.Text
		}
		if sel.Video != "" {
			requested["video"] = sel.Video
		}
		if sel.Speech != "" {
			requested["speech"] = sel.Speech
		}
		if len(requested) > 0 {
			input["requestedModels"] = requested
		}
	}

	if idempotencyKey == "" {
		idempotencyKey = "drama:" + run.ID + ":" + kind + ":" + newID()
	}
	previous, err := h.store.GetByKey(idempotencyKey)
	if err != nil {
		return nil, err
	}
	if previous != nil {
		if previous.Status == "completed" {
			return previous, nil
		}
		return h.waitJob(ctx, previous)
	}

	if err := h.billing.ApplyJobModels(user, projectToMap(project), kind, input); err != nil {
		return nil, err
	}
	quote, err := h.billing.quoteProject(user, project, input)
	if err != nil {
		return nil, err
	}
	if quote["required"] == true {
		input["quoteHash"] = strOfMap(quote["hash"])
	}
	job := &model.Job{
		ID: newID(), ProjectID: project.ID, OwnerID: user.ID,
		Kind: kind, Status: "queued", Progress: 0,
		IdempotencyKey: idempotencyKey,
		CreatedAt:      time.Now(), UpdatedAt: time.Now(),
	}
	h.emit(run.ID, "job.created", run.Stage, 0, run.PlannedEpisodes, run.Progress,
		kind, map[string]any{"jobId": job.ID, "kind": kind})
	if err := h.billing.CreateBilledJob(h.store, user, job, project, input); err != nil {
		return nil, err
	}
	return h.waitJob(ctx, job)
}

func (h *BonnieDramaHandler) dramaCancelRequested(runID string) bool {
	if h == nil || h.db == nil || runID == "" {
		return false
	}
	var row dramaRunRow
	if err := h.db.Select("cancel_requested").Where("id = ?", runID).Take(&row).Error; err != nil {
		return false
	}
	return row.CancelRequested
}

func (h *BonnieDramaHandler) waitJob(ctx context.Context, job *model.Job) (*model.Job, error) {
	if job == nil {
		return nil, apperr.New("任务不存在")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(8 * time.Hour)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
		if time.Now().After(deadline) {
			return nil, apperr.New("等待任务结果超时，请核查原任务记录")
		}
		cur, err := h.store.GetJob(job.ID)
		if err != nil {
			// Reading the job is not evidence that generation failed. Keep
			// waiting on the same ID within the existing run deadline.
			continue
		}
		switch cur.Status {
		case "completed":
			return cur, nil
		case "failed":
			return nil, dramaJobFailure(cur)
		case "cancelled":
			return nil, dramaConflict("DRAMA_RUN_CANCELLED", "", "任务已取消")
		}
	}
}

func dramaJobFailure(job *model.Job) error {
	message := "生成失败，请核查任务记录"
	if strings.TrimSpace(job.Error) != "" {
		message = "生成失败：" + job.Error
	}
	return provider.WithGenerationFailure(apperr.WithStatus(http.StatusBadGateway, message), job.GenerationErrorCode)
}

func (h *BonnieDramaHandler) failRun(run *dramaRunRow, err error) {
	if h == nil || h.db == nil || run == nil {
		return
	}
	if !run.CancelRequested {
		var current dramaRunRow
		if e := h.db.Select("cancel_requested").Where("id = ?", run.ID).Take(&current).Error; e == nil && current.CancelRequested {
			run.CancelRequested = true
		}
	}
	if run.CancelRequested {
		h.cancelRun(run)
		return
	}
	code, message := "DRAMA_INTERNAL_ERROR", "短剧任务执行失败，请核查任务记录"
	status := http.StatusInternalServerError
	var de *DramaError
	var ae *apperr.AppError
	if errors.As(err, &de) {
		code, message = de.Code, de.Message
		if de.Status > 0 {
			status = de.Status
		}
	} else if errors.As(err, &ae) {
		message = ae.Message
		if _, known := dramaFailureMessages[ae.Code]; known {
			code = ae.Code
		}
		if ae.Status > 0 {
			status = ae.Status
		}
	} else if err != nil && !errors.Is(err, context.Canceled) {
		message = err.Error()
	}
	if errors.Is(err, context.Canceled) {
		code, message, status = "DRAMA_RUN_CANCELLED", "任务已取消", http.StatusConflict
	}
	now := time.Now()
	run.Status = dramaStatusFailed
	run.Stage = dramaStageFailed
	run.ErrorCode = code
	run.ErrorMessage = message
	run.GenerationErrorCode = provider.GenerationFailureCode(err)
	run.FinishedAt = &now
	if err := saveDramaRun(h.db, run); err != nil {
		log.Printf("[bonnie-drama] 保存失败原因失败 run=%s: %v", run.ID, err)
		return
	}
	eventData := map[string]any{"code": code, "status": status}
	if safeCode, safe := dramaPublicFailure(code, run.GenerationErrorCode); safe != "" {
		eventData["error_code"] = safeCode
		eventData["user_message"] = safe
	}
	h.emit(run.ID, "run.failed", dramaStageFailed, 0, run.PlannedEpisodes, run.Progress, message,
		eventData)
}

func (h *BonnieDramaHandler) completeRun(run *dramaRunRow) {
	if h == nil || h.db == nil || run == nil {
		return
	}
	now := time.Now()
	run.Status = dramaStatusCompleted
	run.Stage = dramaStageCompleted
	run.Progress = 100
	run.FinishedAt = &now
	_ = saveDramaRun(h.db, run)
	h.emit(run.ID, "run.completed", dramaStageCompleted, 0, run.PlannedEpisodes, 100, "", nil)
}

func dramaRunToView(run *dramaRunRow) *DramaRunView {
	if run == nil {
		return nil
	}
	return &DramaRunView{
		ID: run.ID, ClientRunID: run.ClientRunID, Mode: run.Mode,
		Status: run.Status, Stage: run.Stage, ProjectID: run.ProjectID,
		PlannedEpisodeCount: run.PlannedEpisodes, EpisodeCountSource: run.EpisodeCountSource,
		Progress: run.Progress, EstimatedCredits: run.EstimatedCredits,
		ErrorCode:    run.ErrorCode,
		ErrorMessage: run.ErrorMessage, GenerationErrorCode: run.GenerationErrorCode,
		CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt,
	}
}

func dramaDecodeRequest(run *dramaRunRow) (*DramaRequest, error) {
	if run == nil {
		return nil, apperr.New("任务不存在")
	}
	var req DramaRequest
	if err := json.Unmarshal([]byte(run.RequestJSON), &req); err != nil {
		return nil, fmt.Errorf("任务请求解析失败: %w", err)
	}
	return &req, nil
}
