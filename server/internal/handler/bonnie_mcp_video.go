package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

type mcpVideoTarget struct {
	ProjectID    string   `json:"projectId"`
	EpisodeID    string   `json:"episodeId"`
	Revision     int64    `json:"revision"`
	ShotID       string   `json:"shotId,omitempty" jsonschema:"单镜头 ID，与 segmentId 二选一"`
	SegmentID    string   `json:"segmentId,omitempty" jsonschema:"分段 ID（段首镜的 ID），与 shotId 二选一"`
	CharacterIDs []string `json:"characterIds" jsonschema:"要使用的已选角色 ID，无人物场景传空数组"`
	SceneID      string   `json:"sceneId" jsonschema:"要使用的已有场景 ID，需先设为目标镜头参考资产"`
}

type mcpSubmitVideoInput struct {
	mcpVideoTarget
	QuoteHash string `json:"quoteHash" jsonschema:"drama_quote_video 返回的报价凭证"`
	Approval  string `json:"approval" jsonschema:"用户确认本次生成后传 confirmed"`
	RequestID string `json:"requestId" jsonschema:"本次提交唯一 ID，重试时原样复用"`
}

type mcpWorkspaceJobInput struct {
	JobID string `json:"jobId"`
}

func (in mcpVideoTarget) fingerprint() string {
	characters := slices.Clone(in.CharacterIDs)
	slices.Sort(characters)
	return workspaceHash(append([]string{in.ProjectID, in.EpisodeID, strconv.FormatInt(in.Revision, 10), in.ShotID, in.SegmentID, in.SceneID}, characters...)...)
}

func (h *BonnieDramaHandler) prepareWorkspaceVideo(ctx context.Context, user *model.User, in mcpVideoTarget) (*domain.Project, map[string]any, map[string]any, error) {
	if h.jobs == nil || h.jobs.billing == nil || h.billing == nil {
		return nil, nil, nil, apperr.WithStatus(http.StatusServiceUnavailable, "视频任务服务暂不可用")
	}
	if in.ProjectID == "" || in.EpisodeID == "" || in.Revision <= 0 || (in.ShotID == "") == (in.SegmentID == "") || in.SceneID == "" || len(in.CharacterIDs) > 10 {
		return nil, nil, nil, apperr.New("请提供项目、分集、当前版本、单镜头或分段，以及所选角色和场景 ID")
	}
	p, err := h.projects.GetOwned(in.ProjectID, user.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	if p.Archived || p.CreationMode == "canvas" {
		return nil, nil, nil, apperr.Conflict("请选择未归档的整剧或逐集项目")
	}
	if p.Revision != in.Revision {
		return nil, nil, nil, apperr.Conflict("项目已更新，请重新读取项目并报价")
	}
	want := map[string]string{in.SceneID: "scene"}
	for _, id := range in.CharacterIDs {
		if id == "" || want[id] != "" {
			return nil, nil, nil, apperr.New("指定的角色和场景不能重复或为空")
		}
		want[id] = "character"
	}
	for id, kind := range want {
		asset, err := assetOf(p, id)
		if err != nil || asset.Archived || asset.Kind != kind {
			return nil, nil, nil, apperr.NotFound("指定的角色或场景在此项目中不存在")
		}
	}
	input := map[string]any{"kind": "video", "episodeId": in.EpisodeID, "shotId": in.ShotID, "segmentId": in.SegmentID, "revision": p.Revision}
	if err := h.billing.ApplyJobModels(user, projectToMap(p), "video", input); err != nil {
		return nil, nil, nil, err
	}
	cfg := *h.cfg()
	models, _ := input["models"].(map[string]any)
	cfg.ApplyJobModels(models)
	if err := validateJob(p, &cfg, "video", input); err != nil {
		return nil, nil, nil, err
	}
	project := projectToMap(p)
	episode := worker.FindEpisodeForPrompt(project, in.EpisodeID)
	shotID := worker.VideoShotID(input)
	target, groupSize := worker.SegmentTargetForPrompt(project, episode, shotID, in.SegmentID, &cfg)
	if target == nil || (in.SegmentID != "" && groupSize == 0) {
		return nil, nil, nil, apperr.NotFound("视频分段不存在，请使用分段首镜 ID")
	}
	actual := make(map[string]bool, len(want))
	for _, id := range provider.ResolvedAssetIDs(project, target) {
		if asset, err := assetOf(p, id); err == nil && !asset.Archived && (asset.Kind == "character" || asset.Kind == "scene") {
			actual[id] = true
		}
	}
	for id := range want {
		if !actual[id] || len(actual) != len(want) {
			return nil, nil, nil, apperr.Conflict("镜头或分段实际引用的角色、场景与本次选择不一致，请先用 drama_edit_shots 更新参考资产，再读取新版本并报价")
		}
	}
	if cfg.Mode == "live" {
		preview, err := provider.VideoPromptForShot(project, target, &cfg)
		if err != nil {
			return nil, nil, nil, err
		}
		visual := make(map[string]bool, len(want))
		for _, ref := range preview.References {
			if ref.MediaType == "image" && !ref.PreviewOnly {
				visual[ref.AssetID] = true
			}
		}
		for id := range want {
			if !visual[id] {
				return nil, nil, nil, apperr.Conflict("所选角色或场景未进入参考图请求，请补齐资产图片，并通过 drama_edit_shots 在段首镜启用参考图模式，使用支持多图参考的模型")
			}
		}
	}
	quote, err := h.billing.QuoteForRequest(ctx, user, p, input)
	if err != nil {
		return nil, nil, nil, err
	}
	return p, input, quote, nil
}

func workspaceVideoQuoteHash(user *model.User, in mcpVideoTarget, quote map[string]any) string {
	return workspaceHash("workspace-video-quote", user.ID, in.fingerprint(), strOfMap(quote["hash"]))
}

func mcpExistingVideoJob(job *model.Job, user *model.User, in mcpSubmitVideoInput) (any, error) {
	var stored struct {
		Quote  string `json:"mcpWorkspaceQuote"`
		Target string `json:"mcpWorkspaceTarget"`
	}
	_ = json.Unmarshal([]byte(job.Input), &stored)
	if job.OwnerID != user.ID || job.ProjectID != in.ProjectID || job.Kind != "video" || stored.Quote != in.QuoteHash || stored.Target != in.mcpVideoTarget.fingerprint() {
		return nil, apperr.Conflict("请求 ID 已用于其他提交，请生成新的请求 ID")
	}
	return map[string]any{"job": worker.Public(job), "existing": true}, nil
}

func (h *BonnieDramaHandler) submitWorkspaceVideo(ctx context.Context, user *model.User, in mcpSubmitVideoInput) (any, error) {
	if in.Approval != "confirmed" || in.QuoteHash == "" || strings.TrimSpace(in.RequestID) == "" || len(in.RequestID) > 128 {
		return nil, apperr.New("请先获取视频报价，经用户确认后再提交，并提供请求 ID")
	}
	key := "mcp-video:" + workspaceHash(user.ID, strings.TrimSpace(in.RequestID))
	if job, err := h.store.GetByKey(key); err != nil {
		return nil, err
	} else if job != nil {
		return mcpExistingVideoJob(job, user, in)
	}
	p, input, quote, err := h.prepareWorkspaceVideo(ctx, user, in.mcpVideoTarget)
	if err != nil {
		return nil, err
	}
	if workspaceVideoQuoteHash(user, in.mcpVideoTarget, quote) != in.QuoteHash {
		return nil, apperr.Conflict("视频报价或生成范围已变化，请重新报价并确认")
	}
	input["quoteHash"] = strOfMap(quote["hash"])
	input["mcpWorkspaceQuote"] = in.QuoteHash
	input["mcpWorkspaceTarget"] = in.mcpVideoTarget.fingerprint()
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	job := &model.Job{ID: newID(), ProjectID: p.ID, OwnerID: user.ID, Kind: "video", Status: "queued", Input: string(payload), IdempotencyKey: key, CreatedAt: now, UpdatedAt: now}
	if err := h.jobs.commitProjectJob(ctx, user, job, p, input); err != nil {
		if previous, lookupErr := h.store.GetByKey(key); lookupErr == nil && previous != nil {
			return mcpExistingVideoJob(previous, user, in)
		}
		return nil, err
	}
	return map[string]any{"job": worker.Public(job), "existing": false}, nil
}

func (h *BonnieDramaHandler) registerWorkspaceVideoTools(server *mcpsdk.Server, user *model.User) {
	read := &mcpsdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_quote_video", Description: "为已有项目的单镜或分段报价，校验指定角色和场景确实是目标的参考资产。不扣积分。若资产不一致，请先通过 drama_edit_shots 设置段内镜头的参考资产。", Annotations: read},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in mcpVideoTarget) (*mcpsdk.CallToolResult, any, error) {
			_, _, quote, err := h.prepareWorkspaceVideo(ctx, user, in)
			if err != nil {
				return workspaceMCPResult(nil, err)
			}
			return nil, map[string]any{"quoteHash": workspaceVideoQuoteHash(user, in, quote), "quote": quote, "target": in}, nil
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_submit_video", Description: "经用户确认后，沿用 drama_quote_video 的目标参数与 quoteHash，提交指定角色和场景的视频生成。会使用正常额度与计费；重复 requestId 不会再次生成。", Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false)}},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in mcpSubmitVideoInput) (*mcpsdk.CallToolResult, any, error) {
			out, err := h.submitWorkspaceVideo(ctx, user, in)
			return workspaceMCPResult(out, err)
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_get_video_job", Description: "按 drama_submit_video 返回的 job.id 查询视频生成进度和结果。已完成后也可用 drama_project 查看镜头或分段视频。", Annotations: read},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in mcpWorkspaceJobInput) (*mcpsdk.CallToolResult, any, error) {
			job, err := h.store.GetOwned(in.JobID, user.ID)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				err = apperr.NotFound("视频生成任务不存在")
			}
			if err == nil && job.Kind != "video" {
				err = apperr.NotFound("视频生成任务不存在")
			}
			if err != nil {
				return workspaceMCPResult(nil, err)
			}
			return nil, map[string]any{"job": worker.Public(job)}, nil
		})
}
