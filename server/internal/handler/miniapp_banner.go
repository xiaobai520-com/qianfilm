package handler

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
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
		"link":      b.Link,
		"sort":      b.Sort,
		"enabled":   b.Enabled,
		"createdAt": b.CreatedAt,
		"updatedAt": b.UpdatedAt,
	}
}

func (h *AdminHandler) Banners(platform string) gin.HandlerFunc {
	return func(c *gin.Context) { h.listBanners(c, platform) }
}

func (h *AdminHandler) listBanners(c *gin.Context, platform string) {
	if h.requireAdmin(c) == nil {
		return
	}
	rows := []model.MiniAppBanner{}
	if err := h.db.Where("platform = ?", platform).Order("sort_order ASC, created_at DESC, id ASC").Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		out = append(out, bannerJSON(row))
	}
	c.JSON(http.StatusOK, gin.H{"banners": out})
}

func (h *AdminHandler) BannersPublic(platform string) gin.HandlerFunc {
	return func(c *gin.Context) { h.listPublicBanners(c, platform) }
}

func (h *AdminHandler) listPublicBanners(c *gin.Context, platform string) {
	c.Header("Cache-Control", "no-store")
	rows := []model.MiniAppBanner{}
	if err := h.db.Where("platform = ? AND enabled = ?", platform, true).
		Order("sort_order ASC, created_at DESC, id ASC").Limit(20).Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		item := gin.H{
			"id":       row.ID,
			"image":    storage.PublicURL(row.Image),
			"badge":    row.Badge,
			"title":    row.Title,
			"subtitle": row.Subtitle,
		}
		if platform == model.BannerPC {
			item["link"] = row.Link
		}
		out = append(out, item)
	}
	result := gin.H{"banners": out}
	if platform == model.BannerPC {
		configured := len(rows) > 0
		if !configured {
			var id string
			res := h.db.Model(&model.MiniAppBanner{}).Where("platform = ?", platform).Select("id").Limit(1).Scan(&id)
			if res.Error != nil {
				apperr.Fail(c, res.Error)
				return
			}
			configured = res.RowsAffected > 0
		}
		result["configured"] = configured
	}
	c.JSON(http.StatusOK, result)
}

type miniAppBannerReq struct {
	ID       string `json:"id"`
	Image    string `json:"image"`
	Badge    string `json:"badge"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Link     string `json:"link"`
	Sort     int    `json:"sort"`
	Enabled  bool   `json:"enabled"`
}

func (h *AdminHandler) BannerSave(platform string) gin.HandlerFunc {
	return func(c *gin.Context) { h.saveBanner(c, platform) }
}

func (h *AdminHandler) saveBanner(c *gin.Context, platform string) {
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
	link := ""
	if platform == model.BannerPC {
		link = strings.TrimSpace(in.Link)
		if link != "" && !validPCBannerLink(link) {
			apperr.Fail(c, apperr.New("跳转地址请填写站内路径（如 /templates）或有效的 HTTPS 链接"))
			return
		}
	}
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

	row := model.MiniAppBanner{ID: in.ID, Platform: platform, Image: image, Badge: badge, Title: title, Subtitle: subtitle, Link: link, Sort: sort, Enabled: in.Enabled}
	if in.ID != "" {
		row.UpdatedAt = time.Now()
		if err := h.db.Model(&model.MiniAppBanner{}).Where("id = ? AND platform = ?", in.ID, platform).
			Select("image", "badge", "title", "subtitle", "link", "sort_order", "enabled", "updated_at").Updates(&row).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
		if err := h.db.Where("id = ? AND platform = ?", in.ID, platform).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				apperr.Fail(c, apperr.NotFound("轮播图不存在"))
				return
			}
			apperr.Fail(c, err)
			return
		}
	} else {
		row.ID = newID()
		if err := h.db.Create(&row).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	h.auth.AdminAudit(actor.ID, "save-"+platform+"-banner", row.ID)
	c.JSON(http.StatusOK, gin.H{"banner": bannerJSON(row)})
}

func validPCBannerLink(link string) bool {
	if len(link) > 1024 || strings.ContainsAny(link, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(link)
	if err != nil || u.User != nil {
		return false
	}
	if u.IsAbs() {
		return u.Scheme == "https" && u.Hostname() != ""
	}
	return u.Host == "" && strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(u.Path, "//") && !strings.Contains(u.Path, "\\")
}

func (h *AdminHandler) BannerAction(platform string) gin.HandlerFunc {
	return func(c *gin.Context) { h.removeBanner(c, platform) }
}

func (h *AdminHandler) removeBanner(c *gin.Context, platform string) {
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
	res := h.db.Where("id = ? AND platform = ?", in.ID, platform).Delete(&model.MiniAppBanner{})
	if res.Error != nil {
		apperr.Fail(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		apperr.Fail(c, apperr.NotFound("轮播图不存在"))
		return
	}
	h.auth.AdminAudit(actor.ID, "remove-"+platform+"-banner", in.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BannerUpload stores the multipart image in media and publishes it to remote storage.
func (h *AdminHandler) BannerUpload(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if h.mediaDir == "" {
		apperr.Fail(c, apperr.WithStatus(500, "服务端未配置媒体目录"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bannerImageLimit+(64<<10))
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
