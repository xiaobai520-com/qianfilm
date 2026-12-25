package handler

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

func supportedCanvasTemplateKind(kind string) bool {
	return kind == "character" || kind == "shot" || kind == "movement" || kind == "style" || kind == "scene-rule" || timelineMediaKind(kind)
}

func timelineMediaKind(kind string) bool { return kind == "music" || kind == "subtitle-image" }

func canvasTemplateJSON(row model.CanvasTemplate) gin.H {
	return gin.H{
		"id": row.ID, "kind": row.Kind, "name": row.Name, "description": row.Description,
		"image": row.Image, "imageUrl": storage.PublicURL(row.Image), "prompt": row.Prompt,
		"cover": row.Cover, "coverUrl": storage.PublicURL(row.Cover),
		"sceneGridCount": row.SceneGridCount,
		"sort":           row.Sort, "enabled": row.Enabled, "updatedAt": row.UpdatedAt,
	}
}

func (h *AdminHandler) listCanvasTemplates(c *gin.Context, activeOnly bool) {
	h.listTemplatesOfKind(c, activeOnly, c.Query("kind"))
}

func (h *AdminHandler) listTemplatesOfKind(c *gin.Context, activeOnly bool, kind string) {
	if !supportedCanvasTemplateKind(kind) {
		apperr.Fail(c, apperr.New("画布模板类型不正确"))
		return
	}
	query := h.db.WithContext(c.Request.Context()).Where("kind = ?", kind)
	if activeOnly {
		query = query.Where("enabled = ?", true)
	}
	var rows []model.CanvasTemplate
	if err := query.Order("sort_order ASC, created_at DESC, id ASC").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		item := canvasTemplateJSON(row)
		if activeOnly && kind == "style" && strings.HasPrefix(row.Image, "/media/") {
			item["imageUrl"] = apipath.Join("/home/styles/image/" + row.ID)
		}
		items = append(items, item)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"templates": items})
}

func (h *AdminHandler) CanvasTemplates(c *gin.Context) {
	h.listCanvasTemplates(c, true)
}

func (h *AdminHandler) HomeStyles(c *gin.Context) {
	h.listTemplatesOfKind(c, true, "style")
}

func (h *AdminHandler) TimelineMedia(c *gin.Context) {
	kind := c.Query("kind")
	if !timelineMediaKind(kind) {
		apperr.Fail(c, apperr.New("时间线素材类型不正确"))
		return
	}
	h.listTemplatesOfKind(c, true, kind)
}

func (h *AdminHandler) HomeStyleImage(c *gin.Context) {
	var row model.CanvasTemplate
	if err := h.db.WithContext(c.Request.Context()).Where("id = ? AND kind = ? AND enabled = ?", c.Param("id"), "style", true).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = apperr.NotFound("画风图片不存在")
		}
		apperr.Fail(c, err)
		return
	}
	path, err := provider.MediaPath(row.Image, h.mediaDir)
	ext := filepath.Ext(path)
	if err != nil || (ext != ".jpg" && ext != ".png" && ext != ".webp") {
		apperr.Fail(c, apperr.NotFound("画风图片不存在"))
		return
	}
	c.Header("Cache-Control", "no-cache")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if remote := storage.RemoteURL(row.Image); remote != "" {
			c.Redirect(http.StatusFound, remote)
			return
		}
	}
	c.Header("Content-Type", mediaMime[ext])
	c.File(path)
}

func (h *AdminHandler) AdminCanvasTemplates(c *gin.Context) {
	if h.requireAdmin(c) != nil {
		h.listCanvasTemplates(c, false)
	}
}

type canvasTemplateInput struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	Image          string `json:"image"`
	Cover          string `json:"cover"`
	SceneGridCount int    `json:"sceneGridCount"`
	Prompt         string `json:"prompt"`
	Sort           int    `json:"sort"`
	Enabled        bool   `json:"enabled"`
}

func (in canvasTemplateInput) template() (model.CanvasTemplate, error) {
	if !supportedCanvasTemplateKind(in.Kind) {
		return model.CanvasTemplate{}, apperr.New("画布模板类型不正确")
	}
	row := model.CanvasTemplate{ID: in.ID, Kind: in.Kind, Sort: min(9999, max(-9999, in.Sort)), Enabled: in.Enabled}
	for _, field := range []struct {
		target       *string
		value, label string
		limit        int
		required     bool
	}{
		{&row.Name, in.Name, "模板名称", 80, true},
		{&row.Description, in.Description, "模板说明", 200, false},
		{&row.Prompt, in.Prompt, "提示词", 5000, in.Kind != "style" && !timelineMediaKind(in.Kind)},
	} {
		value, err := apperr.Text(field.value, field.label, field.limit, field.required)
		if err != nil {
			return model.CanvasTemplate{}, err
		}
		*field.target = value
	}
	row.Image = strings.TrimSpace(in.Image)
	if in.Kind == "scene-rule" {
		if !domain.ValidSceneGridCount(in.SceneGridCount) {
			return model.CanvasTemplate{}, apperr.New("请选择场景出图版式")
		}
		row.SceneGridCount = in.SceneGridCount
	}
	if timelineMediaKind(in.Kind) {
		row.Image = repo.MediaKey(row.Image)
		if row.Image == "" {
			return model.CanvasTemplate{}, apperr.New("请先上传素材文件")
		}
		ext := filepath.Ext(row.Image)
		if in.Kind == "music" && !mediaAudioRe.MatchString(row.Image) {
			return model.CanvasTemplate{}, apperr.New("音乐库仅支持 MP3 或 WAV")
		}
		if in.Kind == "music" {
			row.Cover = repo.MediaKey(in.Cover)
			coverExt := filepath.Ext(row.Cover)
			if coverExt != ".png" && coverExt != ".jpg" && coverExt != ".webp" {
				return model.CanvasTemplate{}, apperr.New("请上传音乐封面，支持 PNG、JPEG 或 WebP")
			}
		}
		if in.Kind == "subtitle-image" && ext != ".png" && ext != ".jpg" && ext != ".webp" {
			return model.CanvasTemplate{}, apperr.New("字幕图片仅支持 PNG、JPEG 或 WebP")
		}
		return row, nil
	}
	if in.Kind == "style" && row.Description != "真人" && row.Description != "2D" && row.Description != "3D" {
		return model.CanvasTemplate{}, apperr.New("请选择画风分类")
	}
	isMedia := strings.HasPrefix(row.Image, "/media/") && repo.MediaKey(row.Image) == row.Image
	isHTTPS := strings.HasPrefix(row.Image, "https://") && validPCBannerLink(row.Image)
	if len(row.Image) > 1024 || (!isMedia && !isHTTPS) {
		return model.CanvasTemplate{}, apperr.New("请上传模板预览图，或填写有效的 HTTPS 图片地址")
	}
	return row, nil
}

func (h *AdminHandler) SaveCanvasTemplate(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	var input canvasTemplateInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	row, err := input.template()
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	db := h.db.WithContext(c.Request.Context())
	if timelineMediaKind(row.Kind) {
		var existing model.CanvasTemplate
		if row.ID != "" {
			// Other administrators can edit a shared entry without re-uploading unchanged files.
			if err := db.Where("id = ? AND kind = ?", row.ID, row.Kind).Take(&existing).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				apperr.Fail(c, apperr.NotFound("素材不存在"))
				return
			} else if err != nil {
				apperr.Fail(c, err)
				return
			}
		}
		for _, file := range []struct{ next, previous string }{{row.Image, existing.Image}, {row.Cover, existing.Cover}} {
			if file.next != "" && file.next != file.previous {
				if err := repo.RequireMedia(db, actor.ID, file.next); err != nil {
					apperr.Fail(c, err)
					return
				}
			}
		}
	}
	if row.ID == "" {
		row.ID = newID()
		err = db.Create(&row).Error
	} else {
		query := db.Model(&model.CanvasTemplate{}).Where("id = ? AND kind = ?", row.ID, row.Kind)
		err = query.Select("name", "description", "image", "cover", "scene_grid_count", "prompt", "sort_order", "enabled", "updated_at").Updates(&row).Error
		if err == nil {
			err = db.Where("id = ? AND kind = ?", row.ID, row.Kind).Take(&row).Error
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = apperr.NotFound("画布模板不存在")
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.auth.AdminAudit(actor.ID, "save-canvas-template", row.ID)
	c.JSON(http.StatusOK, gin.H{"template": canvasTemplateJSON(row)})
}

func (h *AdminHandler) DeleteCanvasTemplate(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	kind, id := c.Query("kind"), c.Param("id")
	if !supportedCanvasTemplateKind(kind) || id == "" {
		apperr.Fail(c, apperr.New("画布模板参数不正确"))
		return
	}
	res := h.db.WithContext(c.Request.Context()).Where("id = ? AND kind = ?", id, kind).Delete(&model.CanvasTemplate{})
	if res.Error != nil {
		apperr.Fail(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		apperr.Fail(c, apperr.NotFound("画布模板不存在"))
		return
	}
	h.auth.AdminAudit(actor.ID, "remove-canvas-template", id)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
