package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/render"
	"qianfilm/internal/repo"
)

// executeRun drives one run through planning, production and packaging. All
// long-running work goes through the normal job queue and billing; this method
// only decides what to enqueue next and persists progress events.
func (h *BonnieDramaHandler) executeRun(runID string) error {
	run, err := loadDramaRun(h.db, runID)
	if err != nil {
		return err
	}
	switch run.Status {
	case dramaStatusCompleted, dramaStatusFailed, dramaStatusCancelled:
		return nil
	case dramaStatusApproval:
		// Waiting for approve_quote. The action endpoint restarts the run.
		return nil
	}
	req, err := dramaDecodeRequest(run)
	if err != nil {
		h.failRun(run, dramaBadRequest("DRAMA_INPUT_INVALID", "", "任务请求已损坏"))
		return err
	}
	var user model.User
	if err := h.db.Where("id = ?", run.OwnerID).Take(&user).Error; err != nil {
		h.failRun(run, apperr.NotFound("千影账号不存在"))
		return err
	}
	if user.Disabled {
		h.failRun(run, dramaForbidden("DRAMA_USER_DISABLED", "", "千影账号已停用"))
		return nil
	}
	if !user.UsesBonnieWallet() {
		h.failRun(run, dramaForbidden("DRAMA_USER_NOT_LINKED", "", "请先关联 Bonnie 账号"))
		return nil
	}
	if run.CancelRequested {
		h.cancelRun(run)
		return nil
	}
	if run.Status != dramaStatusRunning {
		run.Status = dramaStatusRunning
		now := time.Now()
		run.StartedAt = &now
		run.Stage = dramaStageValidating
		if err := saveDramaRun(h.db, run); err != nil {
			return err
		}
	}

	ctx := h.context()
	if err := h.setStage(run, dramaStageValidating, 1); err != nil {
		return err
	}
	if run.ProjectID == "" {
		if err := h.setStage(run, dramaStageCreatingProject, 3); err != nil {
			return err
		}
		project, err := h.createDramaProject(run, req)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		run.ProjectID = project.ID
		if err := updateDramaRunFields(h.db, run.ID, map[string]any{"project_id": project.ID}); err != nil {
			h.failRun(run, err)
			return err
		}
		h.emit(run.ID, "project.created", dramaStageCreatingProject, 0, run.PlannedEpisodes, 3,
			"", map[string]any{"projectId": project.ID})
	}
	project, err := h.refreshProject(run)
	if err != nil {
		h.failRun(run, err)
		return err
	}

	project, err = h.importDramaReferences(ctx, run, &user, req, project)
	if err != nil {
		h.failRun(run, err)
		return err
	}

	// Planning stage: outline, scripts, asset recognition and shot scripts.
	if strings.TrimSpace(project.Outline) == "" || len(project.Episodes) == 0 {
		if err := h.setStage(run, dramaStagePlanningOutline, 8); err != nil {
			return err
		}
		if _, err := h.runJob(ctx, run, &user, project, "outline", map[string]any{},
			"drama:"+run.ID+":outline"); err != nil {
			h.failRun(run, err)
			return err
		}
		project, err = h.refreshProject(run)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		if n := len(project.Episodes); n > 0 {
			run.PlannedEpisodes = n
			_ = updateDramaRunFields(h.db, run.ID, map[string]any{"planned_episodes": n})
		}
		project, err = h.updateProject(run, func(p *domain.Project) error {
			p.OutlineConfirmed = true
			for i := range p.Episodes {
				p.Episodes[i].ScriptConfirmed = true
			}
			return nil
		})
		if err != nil {
			h.failRun(run, err)
			return err
		}
		h.emit(run.ID, "outline.ready", dramaStagePlanningOutline, 0, run.PlannedEpisodes, 12,
			"", map[string]any{"episodeCount": len(project.Episodes)})
	}
	if len(project.Episodes) == 0 {
		err := apperr.WithStatus(502, "剧本没有生成任何分集，请稍后重试")
		h.failRun(run, err)
		return err
	}

	// Asset recognition is a text job per episode. It is idempotent: episodes
	// already marked confirmed are skipped on resume.
	if err := h.setStage(run, dramaStagePlanningAssets, 15); err != nil {
		return err
	}
	for i := range project.Episodes {
		ep := project.Episodes[i]
		if ep.AssetsConfirmed {
			continue
		}
		input := map[string]any{"episodeId": ep.ID}
		if _, err := h.runJob(ctx, run, &user, project, "assets", input,
			"drama:"+run.ID+":assets:"+ep.ID); err != nil {
			h.failRun(run, err)
			return err
		}
		project, err = h.refreshProject(run)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		h.emit(run.ID, "stage.progress", dramaStagePlanningAssets, i+1, len(project.Episodes),
			15+10*(i+1)/max(1, len(project.Episodes)), "已识别第 "+fmt.Sprint(i+1)+" 集资产", nil)
	}
	project, err = h.updateProject(run, func(p *domain.Project) error {
		for i := range p.Episodes {
			p.Episodes[i].AssetsConfirmed = true
		}
		h.mergeDramaReferenceAssets(req, p)
		return nil
	})
	if err != nil {
		h.failRun(run, err)
		return err
	}
	if !req.AutoComplete() {
		var missing []string
		for _, asset := range project.Assets {
			if asset.Archived || asset.Kind == "voice" || asset.Source == "bonnie_reference" {
				continue
			}
			if asset.Image == "" {
				missing = append(missing, asset.Name)
			}
		}
		if len(missing) > 0 {
			err := dramaBadRequest("DRAMA_REFERENCE_ASSET_INCOMPLETE", "references",
				"剧本还需要未提供参考图的资产："+strings.Join(missing, "、"))
			h.failRun(run, err)
			return err
		}
	}

	if err := h.setStage(run, dramaStagePlanningShots, 25); err != nil {
		return err
	}
	for i := range project.Episodes {
		ep := project.Episodes[i]
		if len(ep.Shots) > 0 {
			continue
		}
		input := map[string]any{"episodeId": ep.ID}
		if _, err := h.runJob(ctx, run, &user, project, "shots", input,
			"drama:"+run.ID+":shots:"+ep.ID); err != nil {
			h.failRun(run, err)
			return err
		}
		project, err = h.refreshProject(run)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		h.emit(run.ID, "stage.progress", dramaStagePlanningShots, i+1, len(project.Episodes),
			25+10*(i+1)/max(1, len(project.Episodes)), "已生成第 "+fmt.Sprint(i+1)+" 集镜头", nil)
	}

	// Final production quote. The initial quote is the only customer-facing
	// estimate; if the real script needs more credits, pause and ask for
	// approval instead of silently exceeding it.
	if err := h.setStage(run, dramaStageQuotingProduction, 35); err != nil {
		return err
	}
	finalCredits, err := h.quoteProduction(ctx, &user, project, req)
	if err != nil {
		h.failRun(run, err)
		return err
	}
	if finalCredits > run.EstimatedCredits && !run.ApprovalRequired {
		hash := dramaQuoteHash(run.ID, project.Revision, finalCredits, "final")
		run.Status = dramaStatusApproval
		run.Stage = dramaStageQuotingProduction
		run.ApprovalRequired = true
		run.FinalQuoteHash = hash
		run.FinalCredits = finalCredits
		// Keep the legacy upper_credits column aligned for rollback safety.
		run.UpperCredits = finalCredits
		run.Progress = 35
		if err := saveDramaRun(h.db, run); err != nil {
			return err
		}
		h.emit(run.ID, "quote.updated", dramaStageQuotingProduction, 0, run.PlannedEpisodes, 35,
			"实际生产费用超过初始预估，需要确认", map[string]any{
				"quoteId": run.ID, "quoteHash": hash,
				"estimatedCredits": finalCredits, "previousEstimatedCredits": run.EstimatedCredits,
			})
		return nil
	}
	if run.EstimatedCredits < finalCredits {
		run.EstimatedCredits = finalCredits
		run.UpperCredits = finalCredits
	}
	_ = saveDramaRun(h.db, run)
	h.emit(run.ID, "quote.final", dramaStageQuotingProduction, 0, run.PlannedEpisodes, 38,
		"", map[string]any{"productionCredits": finalCredits, "estimatedCredits": run.EstimatedCredits})

	// Production: first asset images (reference images are already present),
	// then shot images, then video, then episode renders.
	if err := h.setStage(run, dramaStageGeneratingAssets, 40); err != nil {
		return err
	}
	assetTargets := h.missingAssetTargets(project)
	if len(assetTargets) > 0 {
		for start := 0; start < len(assetTargets); start += batchTargetLimit {
			end := start + batchTargetLimit
			if end > len(assetTargets) {
				end = len(assetTargets)
			}
			if _, err := h.runJob(ctx, run, &user, project, "batch", map[string]any{
				"targets": assetTargets[start:end], "parallel": true,
			}, dramaTargetsKey(run.ID, "asset-images", assetTargets[start:end])); err != nil {
				h.failRun(run, err)
				return err
			}
			project, err = h.refreshProject(run)
			if err != nil {
				h.failRun(run, err)
				return err
			}
			h.emit(run.ID, "asset.generation.completed", dramaStageGeneratingAssets, 0,
				run.PlannedEpisodes, 40+10*end/max(1, len(assetTargets)), "", nil)
		}
	}
	// Asset images now exist. Bind them to every shot so the video provider uses
	// the right reference images. Reference assets always win over generated ones.
	project, err = h.updateProject(run, func(p *domain.Project) error {
		h.mergeDramaReferenceAssets(req, p)
		h.bindDramaShotReferences(p)
		return nil
	})
	if err != nil {
		h.failRun(run, err)
		return err
	}

	if req.ShotImages() {
		if err := h.setStage(run, dramaStageGeneratingShotImgs, 55); err != nil {
			return err
		}
		shotTargets := h.missingShotImageTargets(project)
		for start := 0; start < len(shotTargets); start += batchTargetLimit {
			end := start + batchTargetLimit
			if end > len(shotTargets) {
				end = len(shotTargets)
			}
			if _, err := h.runJob(ctx, run, &user, project, "batch", map[string]any{
				"targets": shotTargets[start:end], "parallel": true,
			}, dramaTargetsKey(run.ID, "shot-images", shotTargets[start:end])); err != nil {
				h.failRun(run, err)
				return err
			}
			project, err = h.refreshProject(run)
			if err != nil {
				h.failRun(run, err)
				return err
			}
			h.emit(run.ID, "stage.progress", dramaStageGeneratingShotImgs, 0,
				run.PlannedEpisodes, 55+8*end/max(1, len(shotTargets)), "分镜图生成中", nil)
		}
	}

	if provider.CustomVoiceEnabled {
		if err := h.setStage(run, dramaStageGeneratingVoice, 65); err != nil {
			return err
		}
		voiceTargets := h.missingVoiceTargets(project)
		for start := 0; start < len(voiceTargets); start += batchTargetLimit {
			end := start + batchTargetLimit
			if end > len(voiceTargets) {
				end = len(voiceTargets)
			}
			if _, err := h.runJob(ctx, run, &user, project, "batch", map[string]any{
				"targets": voiceTargets[start:end], "parallel": true,
			}, dramaTargetsKey(run.ID, "voice", voiceTargets[start:end])); err != nil {
				h.failRun(run, err)
				return err
			}
			project, err = h.refreshProject(run)
			if err != nil {
				h.failRun(run, err)
				return err
			}
			h.emit(run.ID, "stage.progress", dramaStageGeneratingVoice, 0,
				run.PlannedEpisodes, 65+8*end/max(1, len(voiceTargets)), "配音生成中", nil)
		}
	} else {
		h.emit(run.ID, "stage.progress", dramaStageGeneratingVoice, 0, run.PlannedEpisodes, 65,
			"站点未启用独立配音，使用视频模型自带声音", nil)
	}

	if err := h.setStage(run, dramaStageGeneratingVideo, 75); err != nil {
		return err
	}
	videoTargets := h.missingVideoTargets(project)
	for start := 0; start < len(videoTargets); start += batchTargetLimit {
		end := start + batchTargetLimit
		if end > len(videoTargets) {
			end = len(videoTargets)
		}
		if _, err := h.runJob(ctx, run, &user, project, "batch", map[string]any{
			"targets": videoTargets[start:end], "parallel": true,
		}, dramaTargetsKey(run.ID, "video", videoTargets[start:end])); err != nil {
			h.failRun(run, err)
			return err
		}
		project, err = h.refreshProject(run)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		h.emit(run.ID, "stage.progress", dramaStageGeneratingVideo, 0,
			run.PlannedEpisodes, 75+12*end/max(1, len(videoTargets)), "视频生成中", nil)
	}

	if err := h.setStage(run, dramaStagePackaging, 88); err != nil {
		return err
	}
	for i := range project.Episodes {
		ep := project.Episodes[i]
		if ep.Export != nil && ep.Export.Video != "" {
			continue
		}
		if _, err := h.runJob(ctx, run, &user, project, "render", map[string]any{
			"episodeId": ep.ID,
		}, "drama:"+run.ID+":render:"+ep.ID); err != nil {
			h.failRun(run, err)
			return err
		}
		project, err = h.refreshProject(run)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		h.emit(run.ID, "stage.progress", dramaStagePackaging, i+1, len(project.Episodes),
			88+8*(i+1)/max(1, len(project.Episodes)), "第 "+fmt.Sprint(i+1)+" 集已合成", nil)
	}

	// Optional whole-series concatenation.
	if req.WantsFullSeries() && len(project.Episodes) > 1 {
		full, err := h.concatDramaEpisodes(ctx, project)
		if err != nil {
			h.failRun(run, err)
			return err
		}
		run.FullSeriesVideo = full
		_ = saveDramaRun(h.db, run)
		h.emit(run.ID, "artifact.ready", dramaStagePackaging, 0, len(project.Episodes), 98,
			"全集合集已生成", map[string]any{"fullSeriesVideo": full})
	}

	h.completeRun(run)
	return nil
}

func dramaTargetsKey(runID, stage string, targets []any) string {
	raw, _ := json.Marshal(targets)
	sum := sha256.Sum256(raw)
	return "drama:" + runID + ":" + stage + ":" + hex.EncodeToString(sum[:8])
}

func (h *BonnieDramaHandler) createDramaProject(run *dramaRunRow, req *DramaRequest) (*domain.Project, error) {
	now := time.Now()
	prompt, inputMode := req.Source.Prompt, "idea"
	if req.Source.Type == "script" {
		prompt, inputMode = req.Source.Script, "script"
	}
	p := &domain.Project{
		ID: newID(), Title: req.Title, Prompt: prompt, InputMode: inputMode,
		Style: req.Style.VisualStyle, CreationMode: req.Mode,
		Language: req.Style.Language, Ratio: req.Style.Ratio,
		Duration: req.Episode.DurationSeconds, EpisodeCount: run.PlannedEpisodes,
		SceneGridCount: domain.DefaultSceneGridCount,
		Outline:        "", OutlineConfirmed: false,
		Episodes: []domain.Episode{}, Assets: []domain.Asset{},
		Revision: 1, Archived: false, CreatedAt: now, UpdatedAt: now,
	}
	if p.EpisodeCount < 1 {
		p.EpisodeCount = 1
	}
	if err := h.projects.Create(p, run.OwnerID); err != nil {
		return nil, err
	}
	return p, nil
}

func (h *BonnieDramaHandler) missingAssetTargets(project *domain.Project) []any {
	var targets []any
	for _, asset := range project.Assets {
		if asset.Archived || asset.Source == "bonnie_reference" || asset.Image != "" {
			continue
		}
		if asset.Kind != "character" && asset.Kind != "scene" && asset.Kind != "prop" {
			continue
		}
		targets = append(targets, map[string]any{"kind": "image", "assetId": asset.ID})
	}
	return targets
}

func (h *BonnieDramaHandler) missingShotImageTargets(project *domain.Project) []any {
	var targets []any
	for _, ep := range project.Episodes {
		for _, shot := range ep.Shots {
			if shot.Image != "" || shot.Video != "" {
				continue
			}
			targets = append(targets, map[string]any{
				"kind": "shot-image", "episodeId": ep.ID, "shotId": shot.ID,
			})
		}
	}
	return targets
}

func (h *BonnieDramaHandler) missingVoiceTargets(project *domain.Project) []any {
	cfg := h.cfg()
	voiceID := ""
	if cfg != nil && len(cfg.SpeechVoices) > 0 {
		voiceID = cfg.SpeechVoices[0]
	}
	var targets []any
	for _, ep := range project.Episodes {
		for _, shot := range ep.Shots {
			text := strings.TrimSpace(shot.Dialogue)
			if text == "" || shot.Dubbing != nil {
				continue
			}
			voice := voiceID
			for _, id := range shot.ResolvedAssetIDs() {
				if asset, ok := findDramaAsset(project, id); ok {
					if v := dramaAssetVoiceID(asset); v != "" {
						voice = v
						break
					}
				}
			}
			if voice == "" {
				continue
			}
			targets = append(targets, map[string]any{
				"kind": "speech", "episodeId": ep.ID, "shotId": shot.ID,
				"speechText": text, "voiceId": voice,
			})
		}
	}
	return targets
}

func (h *BonnieDramaHandler) missingVideoTargets(project *domain.Project) []any {
	var targets []any
	for _, ep := range project.Episodes {
		segments := ep.VideoSegments
		if len(segments) > 0 {
			for _, seg := range segments {
				if len(seg) == 0 {
					continue
				}
				first := ""
				for _, id := range seg {
					if shot, ok := findDramaShot(&ep, id); ok && shot.Video == "" {
						first = id
						break
					}
				}
				if first == "" {
					continue
				}
				targets = append(targets, map[string]any{
					"kind": "video", "episodeId": ep.ID,
					"shotId": first, "segmentId": seg[0],
				})
			}
			continue
		}
		for _, shot := range ep.Shots {
			if shot.Video != "" {
				continue
			}
			targets = append(targets, map[string]any{
				"kind": "video", "episodeId": ep.ID, "shotId": shot.ID,
			})
		}
	}
	return targets
}

func (h *BonnieDramaHandler) quoteProduction(ctx context.Context, user *model.User, project *domain.Project, req *DramaRequest) (int, error) {
	var targets []any
	targets = append(targets, h.missingAssetTargets(project)...)
	if req.ShotImages() {
		targets = append(targets, h.missingShotImageTargets(project)...)
	}
	if provider.CustomVoiceEnabled {
		targets = append(targets, h.missingVoiceTargets(project)...)
	}
	targets = append(targets, h.missingVideoTargets(project)...)
	if len(targets) == 0 {
		return 0, nil
	}
	total := 0
	for start := 0; start < len(targets); start += batchTargetLimit {
		end := start + batchTargetLimit
		if end > len(targets) {
			end = len(targets)
		}
		payload := map[string]any{
			"kind": "batch", "targets": targets[start:end], "index": 0,
			"revision": float64(project.Revision),
		}
		if models := req.Options.ModelMap(); len(models) > 0 {
			payload["models"] = models
		}
		if req.Options.Models.Image != "" {
			payload["model"] = req.Options.Models.Image
		}
		q, err := h.billing.quoteProject(user, project, payload)
		if err != nil {
			return 0, err
		}
		total += dramaQuoteTotal(q)
	}
	return total, nil
}

func (h *BonnieDramaHandler) concatDramaEpisodes(ctx context.Context, project *domain.Project) (string, error) {
	var owner string
	if err := h.db.Model(&model.Project{}).Select("owner_id").Where("id = ?", project.ID).Scan(&owner).Error; err != nil {
		return "", err
	}
	ctx = repo.TrackMedia(ctx, h.db, owner)
	var videos []string
	for _, ep := range project.Episodes {
		if ep.Export != nil && ep.Export.Video != "" {
			videos = append(videos, ep.Export.Video)
		}
	}
	if len(videos) == 0 {
		return "", apperr.New("没有可合成的分集视频")
	}
	if len(videos) > 40 {
		// Merge in chunks, then merge the chunks. This mirrors the canvas/node
		// limit while still supporting a 120-episode whole-series run.
		var chunks []string
		for start := 0; start < len(videos); start += 40 {
			end := start + 40
			if end > len(videos) {
				end = len(videos)
			}
			result, err := render.MergeVideos(ctx, projectToMap(project), h.mediaDir, h.ffmpeg, h.ffprobe, videos[start:end])
			if err != nil {
				return "", err
			}
			if url, _ := result["video"].(string); url != "" {
				chunks = append(chunks, url)
			}
		}
		videos = chunks
	}
	result, err := render.MergeVideos(ctx, projectToMap(project), h.mediaDir, h.ffmpeg, h.ffprobe, videos)
	if err != nil {
		return "", err
	}
	url, _ := result["video"].(string)
	return url, nil
}

func (h *BonnieDramaHandler) cancelRun(run *dramaRunRow) {
	if h == nil || h.db == nil || run == nil {
		return
	}
	now := time.Now()
	run.Status = dramaStatusCancelled
	run.Stage = dramaStageCancelled
	run.ErrorCode = "DRAMA_RUN_CANCELLED"
	run.ErrorMessage = "任务已取消"
	run.FinishedAt = &now
	_ = saveDramaRun(h.db, run)
	h.emit(run.ID, "run.cancelled", dramaStageCancelled, 0, run.PlannedEpisodes, run.Progress, "任务已取消", nil)
}

func findDramaAsset(project *domain.Project, id string) (domain.Asset, bool) {
	for _, a := range project.Assets {
		if a.ID == id {
			return a, true
		}
	}
	return domain.Asset{}, false
}

func findDramaShot(ep *domain.Episode, id string) (domain.Shot, bool) {
	for _, s := range ep.Shots {
		if s.ID == id {
			return s, true
		}
	}
	return domain.Shot{}, false
}

func dramaAssetVoiceID(asset domain.Asset) string {
	if asset.SpeechVoice == nil {
		return ""
	}
	if m, ok := asset.SpeechVoice.(map[string]any); ok {
		return strOfMap(m["voiceId"])
	}
	return ""
}
