package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

type mcpWorkspaceListInput struct {
	Search string `json:"search,omitempty" jsonschema:"按名称搜索"`
	Offset int    `json:"offset,omitempty" jsonschema:"分页起点，默认 0"`
	Limit  int    `json:"limit,omitempty" jsonschema:"每页数量，默认 30，最多 100"`
}

type mcpWorkspaceAssetsInput struct {
	mcpWorkspaceListInput
	ProjectID string `json:"projectId,omitempty" jsonschema:"指定项目查项目资产；省略查账号自己的资产中心"`
	Kind      string `json:"kind,omitempty" jsonschema:"character 或 scene；省略时两类都查"`
}

type mcpReuseAssetInput struct {
	ProjectID       string `json:"projectId" jsonschema:"目标项目 ID"`
	Revision        int64  `json:"revision" jsonschema:"目标项目当前 revision"`
	SourceProjectID string `json:"sourceProjectId,omitempty" jsonschema:"来源项目 ID；省略时从资产中心读取"`
	AssetID         string `json:"assetId" jsonschema:"已有角色或场景的资产 ID"`
}

type mcpShotEdit struct {
	ShotID             string    `json:"shotId" jsonschema:"现有镜头 ID"`
	Description        *string   `json:"description,omitempty" jsonschema:"新画面描述；省略则不变"`
	Dialogue           *string   `json:"dialogue,omitempty" jsonschema:"新台词；空字符串可清空，省略则不变"`
	Camera             *string   `json:"camera,omitempty" jsonschema:"新景别或机位说明；省略则不变"`
	ReferenceAssetIDs  *[]string `json:"referenceAssetIds,omitempty" jsonschema:"完整的角色、场景及道具参考资产 ID 列表；省略则不变；分段视频应给段内相关镜头统一配置"`
	UseAssetReferences *bool     `json:"useAssetReferences,omitempty" jsonschema:"传 true 将此镜头设为参考图模式；分段视频以段首镜设置为准"`
}

type mcpEditShotsInput struct {
	ProjectID string        `json:"projectId"`
	EpisodeID string        `json:"episodeId"`
	Revision  int64         `json:"revision" jsonschema:"当前项目 revision，避免覆盖并发编辑"`
	Shots     []mcpShotEdit `json:"shots" jsonschema:"一次修改 1 至 30 个已有镜头；同一请求一次性保存"`
}

func (in mcpWorkspaceListInput) page() (int, int) {
	limit := in.Limit
	if limit <= 0 {
		limit = 30
	}
	return max(0, in.Offset), min(100, limit)
}

func workspaceHash(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func isReusableAsset(asset domain.Asset) bool {
	return !asset.Archived && (asset.Kind == "character" || asset.Kind == "scene")
}

func (h *BonnieDramaHandler) workspaceAssets(ctx context.Context, user *model.User, in mcpWorkspaceAssetsInput) (any, error) {
	if in.Kind != "" && in.Kind != "character" && in.Kind != "scene" {
		return nil, apperr.New("资产类型必须是角色或场景")
	}
	offset, limit := in.page()
	search := strings.TrimSpace(in.Search)
	items := make([]mcpDramaProjectAsset, 0, limit)
	if in.ProjectID != "" {
		p, err := h.projects.GetOwned(in.ProjectID, user.ID)
		if err != nil {
			return nil, err
		}
		total := 0
		for _, asset := range p.Assets {
			if !isReusableAsset(asset) || (in.Kind != "" && asset.Kind != in.Kind) || !strings.Contains(strings.ToLower(asset.Name), strings.ToLower(search)) {
				continue
			}
			if total >= offset && len(items) < limit {
				items = append(items, h.mcpProjectAsset(asset))
			}
			total++
		}
		return map[string]any{"items": items, "total": total, "revision": p.Revision}, nil
	}
	q := h.db.WithContext(ctx).Model(&model.Library{}).Where("owner_id = ? AND archived = ?", user.ID, false)
	if in.Kind == "" {
		q = q.Where("kind IN ?", []string{"character", "scene"})
	} else {
		q = q.Where("kind = ?", in.Kind)
	}
	if search != "" {
		q = q.Where("name LIKE ?", "%"+search+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []model.Library
	if err := q.Order("updated_at DESC, id DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		var asset domain.Asset
		if json.Unmarshal([]byte(row.Data), &asset) != nil || !isReusableAsset(asset) {
			continue
		}
		asset.ID = row.ID
		items = append(items, h.mcpProjectAsset(asset))
	}
	return map[string]any{"items": items, "total": total}, nil
}

func (h *BonnieDramaHandler) reuseWorkspaceAsset(ctx context.Context, user *model.User, in mcpReuseAssetInput) (any, error) {
	if in.ProjectID == "" || in.AssetID == "" || in.Revision <= 0 {
		return nil, apperr.New("请提供目标项目、项目版本和已有资产 ID")
	}
	var asset domain.Asset
	if in.SourceProjectID == "" {
		var row model.Library
		if err := h.db.WithContext(ctx).Where("id = ? AND owner_id = ? AND archived = ?", in.AssetID, user.ID, false).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, apperr.NotFound("资产不存在")
			}
			return nil, err
		}
		if err := json.Unmarshal([]byte(row.Data), &asset); err != nil {
			return nil, err
		}
		asset.ID = row.ID
	} else {
		source, err := h.projects.GetOwned(in.SourceProjectID, user.ID)
		if err != nil {
			return nil, err
		}
		item, err := assetOf(source, in.AssetID)
		if err != nil {
			return nil, err
		}
		asset = *item
	}
	if !isReusableAsset(asset) {
		return nil, apperr.NotFound("可复用的角色或场景不存在")
	}
	target, err := h.projects.GetOwned(in.ProjectID, user.ID)
	if err != nil {
		return nil, err
	}
	if target.Archived {
		return nil, apperr.Conflict("目标项目已归档")
	}
	if in.SourceProjectID == in.ProjectID {
		return map[string]any{"asset": h.mcpProjectAsset(asset), "revision": target.Revision, "existing": true}, nil
	}
	asset.ID = workspaceHash("reuse", user.ID, in.ProjectID, in.SourceProjectID, in.AssetID)[:32]
	if existing, err := assetOf(target, asset.ID); err == nil && isReusableAsset(*existing) {
		return map[string]any{"asset": h.mcpProjectAsset(*existing), "revision": target.Revision, "existing": true}, nil
	}
	updated, err := h.projects.UpdateOwned(in.ProjectID, user.ID, in.Revision, func(p *domain.Project) error {
		if p.Archived {
			return apperr.Conflict("目标项目已归档")
		}
		if _, err := assetOf(p, asset.ID); err == nil {
			return apperr.Conflict("复用的资产已经归档，请先恢复它")
		}
		p.Assets = append(p.Assets, asset)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"asset": h.mcpProjectAsset(asset), "revision": updated.Revision, "existing": false}, nil
}

func workspaceReferenceIDs(shot *domain.Shot) []string {
	var input map[string]any
	_ = json.Unmarshal(mustMarshal(shot), &input)
	return provider.ResolvedAssetIDs(nil, input)
}

func setWorkspaceShotRefs(p *domain.Project, shot *domain.Shot, ids []string) error {
	if len(ids) == 0 || len(ids) > 16 {
		return apperr.New("参考资产请选择 1 至 16 项")
	}
	selected := make(map[string]bool, len(ids))
	var scenes []string
	for _, id := range ids {
		asset, err := assetOf(p, id)
		if err != nil || asset.Archived || (asset.Kind != "character" && asset.Kind != "scene" && asset.Kind != "prop") {
			return apperr.NotFound("所选参考资产不存在或已归档")
		}
		if selected[id] {
			return apperr.New("参考资产不能重复")
		}
		selected[id] = true
		if asset.Kind == "scene" {
			scenes = append(scenes, id)
		}
	}
	var oldScenes []string
	for _, id := range workspaceReferenceIDs(shot) {
		if asset, err := assetOf(p, id); err == nil && asset.Kind == "scene" {
			oldScenes = append(oldScenes, id)
		}
	}
	if !slices.Equal(scenes, oldScenes) {
		shot.SceneViews, shot.SceneCell, shot.StagingFusion = nil, nil, nil
	}
	shot.ReferenceAssetIDs = slices.Clone(ids)
	for id := range shot.AppearanceSelections {
		if !selected[id] {
			delete(shot.AppearanceSelections, id)
		}
	}
	if shot.Staging != nil {
		shot.Staging.Entries = slices.DeleteFunc(shot.Staging.Entries, func(entry domain.StagingEntry) bool { return !selected[entry.AssetID] })
		shot.Staging.Speech = slices.DeleteFunc(shot.Staging.Speech, func(cue domain.StagingCue) bool { return cue.SpeakerID != "" && !selected[cue.SpeakerID] })
	}
	return nil
}

func (h *BonnieDramaHandler) editWorkspaceShots(user *model.User, in mcpEditShotsInput) (any, error) {
	if in.ProjectID == "" || in.EpisodeID == "" || in.Revision <= 0 || len(in.Shots) < 1 || len(in.Shots) > 30 {
		return nil, apperr.New("请提供项目、分集、项目版本以及 1 至 30 条镜头修改")
	}
	seen := make(map[string]bool, len(in.Shots))
	ids := make([]string, 0, len(in.Shots))
	updated, err := h.projects.UpdateOwned(in.ProjectID, user.ID, in.Revision, func(p *domain.Project) error {
		if p.Archived {
			return apperr.Conflict("项目已归档")
		}
		episode, err := episodeOf(p, in.EpisodeID)
		if err != nil {
			return err
		}
		for _, change := range in.Shots {
			if change.ShotID == "" || seen[change.ShotID] || (change.Description == nil && change.Dialogue == nil && change.Camera == nil && change.ReferenceAssetIDs == nil && change.UseAssetReferences == nil) {
				return apperr.New("镜头编号不能重复或为空，每个镜头至少修改一个字段")
			}
			shot, err := shotOf(episode, change.ShotID)
			if err != nil {
				return err
			}
			seen[change.ShotID] = true
			ids = append(ids, change.ShotID)
			if err := applyShotTextFields(shot, change.Description, change.Dialogue, change.Camera); err != nil {
				return err
			}
			if change.ReferenceAssetIDs != nil {
				if err := setWorkspaceShotRefs(p, shot, *change.ReferenceAssetIDs); err != nil {
					return err
				}
			}
			if change.UseAssetReferences != nil {
				if !*change.UseAssetReferences {
					return apperr.New("启用参考图模式请传 true；不修改生成模式时请省略")
				}
				if shot.Generation == nil {
					shot.Generation = map[string]any{}
				}
				shot.Generation["mode"] = "reference"
			}
			if change.Dialogue != nil && shot.Dialogue == "" && shot.Staging != nil {
				shot.Staging.Speech = nil
			}
			clearSegmentPromptOverride(episode, shot.ID)
			if change.Description != nil || change.Dialogue != nil || change.Camera != nil {
				invalidateEpisode(episode)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"projectId": updated.ID, "episodeId": in.EpisodeID, "revision": updated.Revision, "shotIds": ids}, nil
}

func (h *BonnieDramaHandler) registerWorkspaceTools(server *mcpsdk.Server, user *model.User) {
	read := &mcpsdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
	edit := &mcpsdk.ToolAnnotations{OpenWorldHint: boolPtr(false), DestructiveHint: boolPtr(true)}
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_list_projects", Description: "查找当前账号已有的整剧和逐集项目，返回项目 ID、版本与分集数。", Annotations: read},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in mcpWorkspaceListInput) (*mcpsdk.CallToolResult, any, error) {
			offset, limit := in.page()
			rows, total, err := h.projects.Summaries(repo.SummaryQuery{OwnerID: user.ID, Search: strings.TrimSpace(in.Search), Offset: offset, Limit: limit, ExcludeCanvas: true})
			if err != nil {
				return workspaceMCPResult(nil, err)
			}
			items := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				items = append(items, map[string]any{"projectId": row.ID, "title": row.Title, "revision": row.Revision, "episodeCount": row.EpisodeTotal, "mode": row.CreationMode, "archived": row.Archived})
			}
			return nil, map[string]any{"items": items, "nextOffset": offset + limit, "hasMore": int64(offset+limit) < total}, nil
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_list_assets", Description: "读取已有角色、场景及已绑定音色。传 projectId 查询项目资产，不传查询自己的资产中心。", Annotations: read},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in mcpWorkspaceAssetsInput) (*mcpsdk.CallToolResult, any, error) {
			out, err := h.workspaceAssets(ctx, user, in)
			return workspaceMCPResult(out, err)
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_reuse_asset", Description: "将已有角色或场景复制到指定项目，保留参考图、造型和绑定音色，不生成新图或新音色。重复复用会返回已有资产。", Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)}},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in mcpReuseAssetInput) (*mcpsdk.CallToolResult, any, error) {
			out, err := h.reuseWorkspaceAsset(ctx, user, in)
			return workspaceMCPResult(out, err)
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_edit_shots", Description: "修改已有项目分集中的分镜画面描述、台词、机位和参考资产。不新建项目、不提交生成。为指定角色或场景生成视频前，可先用本工具设置相关镜头的 referenceAssetIds。", Annotations: edit},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in mcpEditShotsInput) (*mcpsdk.CallToolResult, any, error) {
			out, err := h.editWorkspaceShots(user, in)
			return workspaceMCPResult(out, err)
		})
	h.registerWorkspaceVideoTools(server, user)
}

func workspaceMCPResult(out any, err error) (*mcpsdk.CallToolResult, any, error) {
	if err == nil {
		return nil, out, nil
	}
	code := "DRAMA_WORKSPACE_ERROR"
	var app *apperr.AppError
	if errors.As(err, &app) && app.Code != "" {
		code = app.Code
	}
	encoded, _ := json.Marshal(map[string]string{"error_code": code, "user_message": mcpToolError(err).Error()})
	return &mcpsdk.CallToolResult{IsError: true, Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(encoded)}}}, nil, nil
}
