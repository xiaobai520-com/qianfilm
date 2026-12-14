package handler

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
	"qianfilm/internal/storage"
)

const bannerImageLimit int64 = 8 << 20

var bannerImageExt = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
}

func bannerJSON(b model.MiniAppBanner) gin.H {
	return gin.H{
		"id":        b.ID,
		"image":     b.Image,
		"imageUrl":  storage.PublicURL(b.Image),
		"badge":     b.Badge,
		"title":     b.Title,
		"subtitle":  b.Subtitle,
		"sort":      b.Sort,
		"enabled":   b.Enabled,
		"createdAt": b.CreatedAt,
		"updatedAt": b.UpdatedAt,
	}
}

// MiniAppBanners GET /qianapi/admin/miniapp-banners
func (h *AdminHandler) MiniAppBanners(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	rows := []model.MiniAppBanner{}
	if err := h.db.Order("sort_order ASC, created_at DESC").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		out = append(out, bannerJSON(row))
	}
	c.JSON(http.StatusOK, gin.H{"banners": out})
}

// MiniAppBannersPublic GET /qianapi/miniapp/banners
// 小程序首页匿名也要能拿到轮播图（Auth 只解析、不强制）。
func (h *AdminHandler) MiniAppBannersPublic(c *gin.Context) {
	rows := []model.MiniAppBanner{}
	if err := h.db.Where("enabled = ?", true).
		Order("sort_order ASC, created_at DESC").Limit(20).Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		out = append(out, gin.H{
			"id":       row.ID,
			"image":    storage.PublicURL(row.Image),
			"badge":    row.Badge,
			"title":    row.Title,
			"subtitle": row.Subtitle,
		})
	}
	c.JSON(http.StatusOK, gin.H{"banners": out})
}

type miniAppBannerReq struct {
	ID       string `json:"id"`
	Image    string `json:"image"`
	Badge    string `json:"badge"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Sort     int    `json:"sort"`
	Enabled  bool   `json:"enabled"`
}

// MiniAppBannerSave POST /qianapi/admin/miniapp-banners
func (h *AdminHandler) MiniAppBannerSave(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	var in miniAppBannerReq
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	image := strings.TrimSpace(in.Image)
	if image == "" {
		apperr.Fail(c, apperr.New("请先上传或填写轮播图图片"))
		return
	}
	if !strings.HasPrefix(image, "https://") && !strings.HasPrefix(image, "http://") &&
		!strings.HasPrefix(image, "/media/") {
		apperr.Fail(c, apperr.New("图片地址必须是 https:// 或 /media/ 开头"))
		return
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		apperr.Fail(c, apperr.New("请填写主标题"))
		return
	}
	badge := strings.TrimSpace(in.Badge)
	subtitle := strings.TrimSpace(in.Subtitle)
	if utf8.RuneCountInString(badge) > 32 ||
		utf8.RuneCountInString(title) > 120 ||
		utf8.RuneCountInString(subtitle) > 200 ||
		len(image) > 1024 {
		apperr.Fail(c, apperr.New("轮播图文案过长"))
		return
	}
	sort := in.Sort
	if sort < -9999 {
		sort = -9999
	}
	if sort > 9999 {
		sort = 9999
	}

	row := model.MiniAppBanner{}
	if in.ID != "" {
		if err := h.db.Where("id = ?", in.ID).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				apperr.Fail(c, apperr.NotFound("轮播图不存在"))
				return
			}
			apperr.Fail(c, err)
			return
		}
	} else {
		row.ID = newID()
	}
	row.Image = image
	row.Badge = badge
	row.Title = title
	row.Subtitle = subtitle
	row.Sort = sort
	row.Enabled = in.Enabled
	if err := h.db.Save(&row).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	h.auth.AdminAudit(actor.ID, "save-miniapp-banner", row.ID)
	c.JSON(http.StatusOK, gin.H{"banner": bannerJSON(row)})
}

// MiniAppBannerAction POST /qianapi/admin/miniapp-banners/action  {id, action:"remove"}
func (h *AdminHandler) MiniAppBannerAction(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	var in struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if in.ID == "" || in.Action != "remove" {
		apperr.Fail(c, apperr.New("参数不正确"))
		return
	}
	res := h.db.Where("id = ?", in.ID).Delete(&model.MiniAppBanner{})
	if res.Error != nil {
		apperr.Fail(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		apperr.Fail(c, apperr.NotFound("轮播图不存在"))
		return
	}
	h.auth.AdminAudit(actor.ID, "remove-miniapp-banner", in.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// MiniAppBannerUpload POST /qianapi/admin/miniapp-banners/upload
// multipart 字段名 file；图片落 media 根目录并同步到远端存储。
func (h *AdminHandler) MiniAppBannerUpload(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if h.mediaDir == "" {
		apperr.Fail(c, apperr.WithStatus(500, "服务端未配置媒体目录"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bannerImageLimit)
	file, err := c.FormFile("file")
	if err != nil {
		apperr.Fail(c, apperr.New("没有收到图片文件（字段名应为 file）"))
		return
	}
	if file.Size <= 0 {
		apperr.Fail(c, apperr.New("图片是空文件"))
		return
	}
	if file.Size > bannerImageLimit {
		apperr.Fail(c, apperr.WithStatus(413, "图片不能超过 8 MB"))
		return
	}
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if !bannerImageExt[ext] {
		apperr.Fail(c, apperr.New("只支持 jpg / jpeg / png / webp 图片"))
		return
	}
	if err := os.MkdirAll(h.mediaDir, 0o755); err != nil {
		apperr.Fail(c, err)
		return
	}
	name := mediaUID() + ext
	dst := filepath.Join(h.mediaDir, name)
	if err := saveMultipart(file, dst); err != nil {
		apperr.Fail(c, err)
		return
	}
	publicPath := "/media/" + name
	url := storage.Publish(c.Request.Context(), dst, publicPath, storage.MimeByExt(ext))
	c.JSON(http.StatusOK, gin.H{"url": url, "path": publicPath})
}
