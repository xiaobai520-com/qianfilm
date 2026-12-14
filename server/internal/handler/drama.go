package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/drama"
)

// DramaHandler 短剧模块（红果短剧数据源）。
//
// 全部是只读代理接口，挂在需要登录的路由组下：
// 上游免签名、CORS 也开放，但把它当成本站的栏目内容来运营，
// 未登录用户不该看到；同时也避免被外部当成免费中转刷。
type DramaHandler struct {
	client *drama.Client
}

func NewDramaHandler(client *drama.Client) *DramaHandler {
	return &DramaHandler{client: client}
}

// guard 统一处理「未配置数据源」：回 503 + 可读提示，
// 而不是让它掉进 500 的通用错误里（运维一眼就知道是没配 DRAMA_API_BASE_URL）。
func (h *DramaHandler) guard(c *gin.Context) bool {
	if h == nil || h.client == nil || !h.client.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "短剧数据源未配置，请设置 DRAMA_API_BASE_URL"})
		return false
	}
	return true
}

// fail 把上游错误原样抛出。上游 msg 本身就是中文，直接给前端展示最准确。
func (h *DramaHandler) fail(c *gin.Context, err error) {
	// 参数类错误（我们自己的校验）按 400；上游不可达按 502，方便区分是谁的问题
	msg := err.Error()
	status := http.StatusBadGateway
	if strings.Contains(msg, "请先选择") || strings.Contains(msg, "请输入搜索") ||
		strings.Contains(msg, "缺少剧集") || strings.Contains(msg, "集数必须") ||
		strings.Contains(msg, "该集暂无") {
		status = http.StatusBadRequest
	}
	c.JSON(status, gin.H{"error": msg})
}

// Categories GET /dramas/categories —— 分类树。
func (h *DramaHandler) Categories(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	list, err := h.client.Categories(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	// 顺便把「扁平分类表」也给出：前端做筛选栏时不用自己递归拍平
	flat := make([]gin.H, 0, 32)
	for _, top := range list {
		flat = append(flat, gin.H{"slug": top.Slug, "name": top.Name, "level": 1})
		for _, sub := range top.Children {
			flat = append(flat, gin.H{"slug": sub.Slug, "name": sub.Name, "level": 2, "parent": top.Slug})
		}
	}
	c.JSON(http.StatusOK, gin.H{"categories": list, "flat": flat})
}

// Rank GET /dramas/rank?type=&page= —— 排行榜。
// type: hot（全站热度）/ real（真人）/ ai（AI 剧）/ comic（漫剧）
func (h *DramaHandler) Rank(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	page := clampQueryInt(c.Query("page"), 1, 1, 200)
	out, err := h.client.Rank(c.Request.Context(), c.Query("type"), page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// List GET /dramas/list?category=&page= —— 分类列表。
func (h *DramaHandler) List(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	page := clampQueryInt(c.Query("page"), 1, 1, 200)
	out, err := h.client.List(c.Request.Context(), c.Query("category"), page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// Search GET /dramas/search?keyword=&page= —— 关键词搜索。
func (h *DramaHandler) Search(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	page := clampQueryInt(c.Query("page"), 1, 1, 200)
	out, err := h.client.Search(c.Request.Context(), c.Query("keyword"), page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// Detail GET /dramas/detail/:seriesId —— 剧集详情 + 全集列表。
func (h *DramaHandler) Detail(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	out, err := h.client.DetailOf(c.Request.Context(), c.Param("seriesId"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// Play GET /dramas/play?series_id=&ep=&q=&codec=&mode= —— 取某一集的播放直链。
func (h *DramaHandler) Play(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	ep := clampQueryInt(c.Query("ep"), 0, 0, 10000)
	q := clampQueryInt(c.Query("q"), 0, 0, 2160)
	out, err := h.client.Play(
		c.Request.Context(),
		c.Query("series_id"),
		ep,
		q,
		c.Query("codec"),
		c.Query("mode"),
	)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// EpisodeList GET /dramas/:seriesId/episodes —— 只取集数表，给前端的选集器用。
//
// 详情接口会带完整的 intro/tags/cover，选集器只要 ep/playable，
// 单独开一个轻量接口，避免每次切集都传一遍大段简介。
func (h *DramaHandler) EpisodeList(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	d, err := h.client.DetailOf(c.Request.Context(), c.Param("seriesId"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"series_id":    d.SeriesID,
		"episode_cnt":  d.EpisodeCnt,
		"playable_cnt": d.PlayableCnt,
		"episodes":     d.Episodes,
	})
}
