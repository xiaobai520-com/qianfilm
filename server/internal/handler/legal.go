package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

// LegalDocs 运营后台读取两份协议。未保存过的返回内置模板（saved=false），
// 让运营第一次打开就能看到可编辑的完整草稿，而不是空白页。
func (h *AdminHandler) LegalDocs(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	docs := make([]gin.H, 0, len(legalDocMetas))
	for _, meta := range legalDocMetas {
		doc, saved, err := h.legalDocOrDefault(meta.Slug)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		docs = append(docs, legalDocPayload(doc, saved))
	}
	c.JSON(http.StatusOK, gin.H{"docs": docs})
}

// SaveLegalDoc 保存一份协议。只允许固定 slug，避免这张表被当成任意文本存储。
func (h *AdminHandler) SaveLegalDoc(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	var body struct {
		Slug    string `json:"slug"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	slug := strings.TrimSpace(body.Slug)
	if !isLegalSlug(slug) {
		apperr.Fail(c, apperr.NotFound("协议类型不存在"))
		return
	}
	title := strings.TrimSpace(body.Title)
	content := strings.TrimSpace(body.Content)
	if title == "" {
		apperr.Fail(c, apperr.New("协议标题不能为空"))
		return
	}
	if utf8.RuneCountInString(title) > 120 {
		apperr.Fail(c, apperr.New("协议标题不能超过 120 字"))
		return
	}
	if content == "" {
		apperr.Fail(c, apperr.New("协议内容不能为空"))
		return
	}
	if utf8.RuneCountInString(content) > 200000 {
		apperr.Fail(c, apperr.New("协议内容不能超过 200000 字"))
		return
	}
	doc := model.SiteDocument{
		Slug: slug, Title: title, Content: content, UpdatedAt: time.Now().UTC(),
	}
	if err := h.db.Save(&doc).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "协议保存失败，请稍后重试"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"doc": legalDocPayload(doc, true)})
}

// LegalDoc 给网页和小程序提供同一份公开协议。
// 只返回固定 slug，且不包含任何后台字段。
func (h *AdminHandler) LegalDoc(c *gin.Context) {
	slug := strings.TrimSpace(c.Param("slug"))
	if !isLegalSlug(slug) {
		apperr.Fail(c, apperr.NotFound("协议不存在"))
		return
	}
	doc, saved, err := h.legalDocOrDefault(slug)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.JSON(http.StatusOK, legalDocPayload(doc, saved))
}

func (h *AdminHandler) legalDocOrDefault(slug string) (model.SiteDocument, bool, error) {
	var doc model.SiteDocument
	err := h.db.Where("slug = ?", slug).First(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return defaultLegalDoc(slug), false, nil
	}
	if err != nil {
		return model.SiteDocument{}, false, err
	}
	if strings.TrimSpace(doc.Title) == "" {
		doc.Title = defaultLegalDoc(slug).Title
	}
	return doc, true, nil
}

func legalDocPayload(doc model.SiteDocument, saved bool) gin.H {
	updatedAt := ""
	if !doc.UpdatedAt.IsZero() {
		updatedAt = doc.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return gin.H{
		"slug":      doc.Slug,
		"title":     doc.Title,
		"content":   doc.Content,
		"updatedAt": updatedAt,
		"saved":     saved,
	}
}
