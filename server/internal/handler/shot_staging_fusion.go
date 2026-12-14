package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

func (h *ShotHandler) StagingFusion(c *gin.Context) {
	c.Request = c.Request.WithContext(h.repo.TrackMedia(c.Request.Context(), middleware.UserID(c)))
	var body struct {
		Revision   int64                 `json:"revision"`
		AssetID    string                `json:"assetId"`
		Background string                `json:"background"`
		CameraCell *domain.ShotSceneCell `json:"cameraCell"`
		Entries    []domain.StagingEntry `json:"entries"`
	}
	if c.ShouldBindJSON(&body) != nil || body.Revision < 1 || body.Entries == nil {
		apperr.Fail(c, apperr.New("站位草图数据无效，请重新打开后再应用"))
		return
	}
	projectID, episodeID, shotID := c.Param("id"), c.Param("eid"), c.Param("sid")
	owner := middleware.UserID(c)
	project, err := h.repo.GetOwned(projectID, owner)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if project.Archived || project.Revision != body.Revision {
		apperr.Fail(c, apperr.Conflict("项目已更新，请刷新后再融合"))
		return
	}
	scene, err := assetOf(project, body.AssetID)
	if err != nil || scene.Archived || scene.Kind != "scene" {
		apperr.Fail(c, apperr.Conflict("当前场景不可用，请重新打开站位草图"))
		return
	}
	background := storage.Canonical(body.Background)
	if background != "" && (scene.SceneOverhead == nil || storage.Canonical(scene.SceneOverhead.URL) != background ||
		storage.Canonical(scene.SceneOverhead.Source) != storage.Canonical(scene.Image)) {
		apperr.Fail(c, apperr.Conflict("当前场景的俯视图已变化，请重新打开站位草图"))
		return
	}
	episode, err := episodeOf(project, episodeID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	shot, err := shotOf(episode, shotID)
	if err == nil {
		// The editor already fits new route times to the shot. Normalize older
		// speech intervals before merging so they do not scale the route again.
		provider.ResizeStagingDomain(shot.Staging, shot.Duration, shot.Duration)
		err = applyStagingPatch(shot, &domain.Staging{Entries: body.Entries}, map[string]bool{"entries": true})
	}
	if err == nil {
		err = validateStagingAssets(project, shot.Staging)
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	provider.ResizeStagingDomain(shot.Staging, shot.Duration, shot.Duration)
	selection := body.CameraCell
	if selection == nil && shot.StagingFusion != nil && shot.StagingFusion.AssetID == scene.ID {
		selection = shot.StagingFusion.CameraCell
	}
	if selection != nil && selection.AssetID != scene.ID {
		apperr.Fail(c, apperr.Conflict("请选择当前场景的机位图"))
		return
	}
	cameraCell, err := resolveCameraCell(project, selection)
	if err == nil && cameraCell != nil {
		err = h.cropSceneCell(c.Request.Context(), cameraCell)
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	cameraBackground := ""
	if cameraCell != nil {
		cameraBackground = cameraCell.URL
	}
	fusion, err := provider.RenderShotStagingFusion(c.Request.Context(), project, shot, background, cameraBackground, h.mediaDir, h.ffmpeg)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	fusion.AssetID = scene.ID
	fusion.CameraCell = cameraCell
	updated, err := h.repo.UpdateOwned(projectID, owner, body.Revision, func(p *domain.Project) error {
		episode, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		current, err := shotOf(episode, shotID)
		if err != nil {
			return err
		}
		current.Staging = shot.Staging
		current.StagingFusion = &fusion
		invalidateEpisode(episode)
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}
