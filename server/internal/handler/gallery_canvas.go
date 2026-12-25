package handler

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

// PublishCanvas shares the saved graph at an explicit revision. Further edits
// to the author's project do not change what other people can copy.
func (h *GalleryHandler) PublishCanvas(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	if c.GetString("wechatMiniAppID") != "" || (c.GetBool("authViaBearer") && c.GetHeader("X-Qianfilm-Client") != "app") {
		apperr.Fail(c, apperr.Forbidden("请在网页端公开画布"))
		return
	}
	var input struct {
		Revision int64  `json:"revision"`
		Cover    string `json:"cover"`
		Video    string `json:"video"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || input.Revision <= 0 {
		apperr.Fail(c, apperr.New("请先保存画布再公开"))
		return
	}
	cover, video := repo.MediaKey(strings.TrimSpace(input.Cover)), repo.MediaKey(strings.TrimSpace(input.Video))
	switch path.Ext(cover) {
	case ".jpg", ".png", ".webp":
	default:
		apperr.Fail(c, apperr.New("请先上传 PNG、JPEG 或 WebP 封面图"))
		return
	}
	if path.Ext(video) != ".mp4" {
		apperr.Fail(c, apperr.New("请先上传本项目的 MP4 视频"))
		return
	}
	duration, err := h.canvasPublicationVideo(c.Request.Context(), user.ID, cover, video)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	var work model.GalleryWork
	err = h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		project, err := h.projects.GetForUpdateOwned(tx, c.Param("id"), user.ID)
		if err != nil {
			return err
		}
		if project.CreationMode != "canvas" || project.Archived {
			return apperr.Conflict("当前项目不可公开为画布")
		}
		if project.Revision != input.Revision {
			return apperr.Conflict("画布已更新，请刷新后再公开")
		}
		if project.Canvas == nil || len(project.Canvas.Nodes) == 0 {
			return apperr.New("请先添加节点再公开画布")
		}
		title, err := apperr.Text(orDefault(strings.TrimSpace(project.Title), "未命名画布"), "作品标题", 160, true)
		if err != nil {
			return err
		}
		snapshot, nodeCount := canvasPublicationSnapshot(project, title, cover)
		if err := repo.ValidateCanvasPublicationMedia(tx, user.ID, snapshot); err != nil {
			return err
		}
		data, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select(galleryDetailFields).
			Where("owner_id = ? AND project_id = ? AND episode_id = ?", user.ID, project.ID, "").Take(&work).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			work = model.GalleryWork{ID: newID(), OwnerID: user.ID, ProjectID: project.ID}
		} else if err != nil {
			return err
		}
		work.OwnerName = user.DisplayName
		work.Title = title
		work.Ratio = snapshot.Ratio
		work.Cover, work.Video = cover, video
		work.Duration = duration
		work.CanvasSnapshot = string(data)
		work.CanvasNodeCount = nodeCount
		work.Visibility = "public"
		return tx.Save(&work).Error
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"work": h.one(user.ID, work)})
}

func (h *GalleryHandler) canvasPublicationVideo(ctx context.Context, owner, cover, video string) (float64, error) {
	var owned int64
	err := h.db.WithContext(ctx).Model(&model.MediaOwnership{}).
		Where("user_id = ? AND name IN ?", owner, []string{path.Base(cover), path.Base(video)}).Count(&owned).Error
	if err != nil {
		return 0, err
	}
	if owned != 2 {
		return 0, apperr.NotFound("找不到当前账号上传的封面图或项目视频")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := storage.LocalizeFile(ctx, h.mediaDir, cover); err != nil {
		return 0, apperr.New("封面图无法读取，请重新上传")
	}
	file, err := storage.LocalizeFile(ctx, h.mediaDir, video)
	if err != nil {
		return 0, apperr.New("项目视频无法读取，请重新上传")
	}
	output, err := provider.RunProcess(ctx, h.ffprobe, []string{
		"-v", "error", "-protocol_whitelist", "file", "-f", "mov", "-select_streams", "V:0",
		"-show_entries", "stream=width,height:format=duration", "-of", "json", file,
	})
	var probe struct {
		Streams []struct{ Width, Height int }
		Format  struct{ Duration string }
	}
	invalidVideo := apperr.New("请上传可播放的 MP4 项目视频")
	if err != nil || json.Unmarshal([]byte(output), &probe) != nil || len(probe.Streams) == 0 ||
		probe.Streams[0].Width < 1 || probe.Streams[0].Height < 1 {
		return 0, invalidVideo
	}
	duration, err := strconv.ParseFloat(probe.Format.Duration, 64)
	if err != nil || duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0, invalidVideo
	}
	return duration, nil
}

func (h *GalleryHandler) CopyCanvas(c *gin.Context) {
	owner := middleware.UserID(c)
	if owner == "" {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	project, err := h.projects.CopyPublishedCanvas(c.Request.Context(), owner, c.Param("id"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, project)
}

func canvasPublicationSnapshot(src *domain.Project, title, cover string) (*domain.Project, int) {
	assetIDs, shotIDs := map[string]bool{}, map[string]bool{}
	var prepareNodes func([]domain.CanvasNode) int
	prepareNodes = func(nodes []domain.CanvasNode) int {
		count := len(nodes)
		for _, node := range nodes {
			switch node.Type {
			case "asset":
				assetIDs[node.Ref] = true
			case "shot":
				shotIDs[node.Ref] = true
			}
			for _, key := range []string{"runtime", "status", "jobId", "error", "canvasReadonly", "directorSceneId"} {
				delete(node.Data, key)
			}
			if node.Subflow != nil {
				count += prepareNodes(node.Subflow.Nodes)
			}
		}
		return count
	}
	count := prepareNodes(src.Canvas.Nodes)
	// Legacy canvas cards can point to assets and shots. Copy those records,
	// without the old episode, its script, or unrelated project assets.
	episode := domain.Episode{Title: "画布镜头", Shots: []domain.Shot{}, AssetIDs: []string{}}
	for _, old := range src.Episodes {
		for _, shot := range old.Shots {
			if shotIDs[shot.ID] {
				shot.Status, shot.SegmentStatus = "", ""
				episode.Shots = append(episode.Shots, shot)
			}
		}
	}
	for _, id := range episode.AssetIDsInUse(src.Assets) {
		assetIDs[id] = true
	}
	assets := make([]domain.Asset, 0, len(assetIDs))
	for _, asset := range src.Assets {
		if assetIDs[asset.ID] {
			assets = append(assets, asset)
			episode.AssetIDs = append(episode.AssetIDs, asset.ID)
		}
	}
	return &domain.Project{
		Title: title, CreationMode: "canvas", InputMode: "idea", Style: src.Style,
		Language: src.Language, Ratio: orDefault(src.Ratio, "16:9"), Duration: src.Duration,
		SceneGridCount: domain.SingleSceneImage, EpisodeCount: 1, Episodes: []domain.Episode{episode},
		Canvas: src.Canvas, Assets: assets, CoverImage: cover,
	}, count
}
