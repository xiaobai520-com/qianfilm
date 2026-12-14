package handler

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
)

// NovelCatalogHandler 外部小说书目（选题用）。
//
// 与 WritingHandler 的「小说库」是两套东西，用途不同：
//   - /writing/books  用户自己导入、有正文、能章节改编；
//   - /novels/catalog 10 万本书目信息，只用于找选题，没有正文。
//
// 全部只读，走 Redis（cachedJSON）；列表是热点，用 cache.Short()，
// 分类/统计几乎不变，用 cache.Long()。
type NovelCatalogHandler struct {
	db *gorm.DB
	// coverDir 封面磁盘缓存目录（data/media/catalog-covers）。
	// 为空时 Cover 退化为 302 直连源站，不影响其它接口。
	coverDir string
}

func NewNovelCatalogHandler(db *gorm.DB, coverDir string) *NovelCatalogHandler {
	return &NovelCatalogHandler{db: db, coverDir: coverDir}
}

// enabled 选题书目总开关（后台「功能开关」可关）。
//
// 关闭后不再返回 404：小程序和网页的请求会把它当成接口错误。
// 现在统一返回 200 + 空数据 / disabled 标记，前端按空态隐藏入口。
func catalogEnabled() bool {
	return features.Current().NovelCatalog
}

// catalogFilter 把 query 收敛成安全的白名单条件，杜绝拼 SQL。
type catalogFilter struct {
	Cat    string
	Status string
	Sort   string
	Q      string
	Page   int
	Limit  int
}

func parseCatalogFilter(c *gin.Context) catalogFilter {
	f := catalogFilter{
		Cat:    strings.TrimSpace(c.Query("cat")),
		Status: strings.TrimSpace(c.Query("status")),
		Sort:   strings.TrimSpace(c.Query("sort")),
		Q:      strings.TrimSpace(c.Query("q")),
	}

	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 {
		limit = 24
	}
	if limit > 100 {
		limit = 100 // 与 writing 库的列表上限一致，防一次拉爆内存
	}
	f.Limit = limit

	page, _ := strconv.Atoi(c.Query("page"))
	if page <= 0 {
		page = 1
	}
	if page > 5000 {
		page = 5000
	}
	f.Page = page

	if f.Status != "连载中" && f.Status != "已完结" {
		f.Status = ""
	}
	if f.Cat == "all" {
		f.Cat = ""
	}
	if len([]rune(f.Q)) > 40 {
		f.Q = string([]rune(f.Q)[:40])
	}
	return f
}

// orderClause 只允许白名单，避免 ORDER BY 注入。
func orderClause(sort string) string {
	switch sort {
	case "word":
		return "word_count_wan DESC, id ASC"
	case "finish":
		// 中文按码点排序会把「连载中」排在「已完结」前面，必须用布尔表达式。
		return "(status = '已完结') DESC, id ASC"
	case "hot":
		return "word_count_wan DESC, id ASC" // 源数据无真实热度，退化为字数
	case "new":
		return "id ASC"
	default:
		return "updated_at_src DESC, id ASC"
	}
}

// buildWhere 构造条件与参数。
//
// 返回的是**不带 WHERE 关键字**的条件表达式（如 "cat_slug = ? AND status = ?"），
// 这样两种用法都对：
//   - GORM 链式：db.Model(x).Where(cond, args...) —— GORM 自己会拼 WHERE，
//     传进去带 "WHERE " 前缀会变成 "WHERE WHERE ..." 直接语法错；
//   - 原生 SQL：自己拼 "WHERE " + cond。
func buildWhere(f catalogFilter) (string, []any) {
	var parts []string
	var args []any

	if f.Cat != "" {
		parts = append(parts, "cat_slug = ?")
		args = append(args, f.Cat)
	}
	if f.Status != "" {
		parts = append(parts, "status = ?")
		args = append(args, f.Status)
	}
	if f.Q != "" {
		// LIKE 前缀匹配能走索引；转义通配符避免 % 扫全表。
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Q)
		parts = append(parts, "(title LIKE ? OR author LIKE ? OR protagonist LIKE ?)")
		args = append(args, esc+"%", esc+"%", esc+"%")
	}
	return strings.Join(parts, " AND "), args
}

// List GET /novels/catalog
func (h *NovelCatalogHandler) List(c *gin.Context) {
	if !catalogEnabled() {
		c.JSON(http.StatusOK, gin.H{
			"books": []any{}, "total": 0, "page": 1, "limit": 24, "pages": 1, "disabled": true,
		})
		return
	}
	if middleware.UserID(c) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnauthorized, "请先登录"))
		return
	}
	f := parseCatalogFilter(c)

	key := "novelcat:list:" + f.Cat + ":" + f.Status + ":" + f.Sort + ":" +
		strconv.Itoa(f.Limit) + ":" + strconv.Itoa(f.Page) + ":" + f.Q

	cachedJSON(c, key, cache.Short(), func() (any, error) {
		db := h.db
		where, args := buildWhere(f)

		var total int64
		if err := db.Model(&model.NovelCatalog{}).Where(where, args...).Count(&total).Error; err != nil {
			return nil, err
		}

		var rows []model.NovelCatalog
		offset := (f.Page - 1) * f.Limit
		q := db.Model(&model.NovelCatalog{})
		if where != "" {
			q = q.Where(where, args...)
		}
		// 用原生 ORDER BY（白名单）保证排序表达式不被 GORM 干扰；
		// Limit/Offset 给参数占位，避免拼字符串。
		sqlDB := q.Order(orderClause(f.Sort)).Limit(f.Limit).Offset(offset)
		if err := sqlDB.Find(&rows).Error; err != nil {
			return nil, err
		}

		pages := int((total + int64(f.Limit) - 1) / int64(f.Limit))
		if pages < 1 {
			pages = 1
		}
		return gin.H{
			"books": rows,
			"total": total,
			"page":  f.Page,
			"limit": f.Limit,
			"pages": pages,
		}, nil
	})
}

// Detail GET /novels/catalog/:id
func (h *NovelCatalogHandler) Detail(c *gin.Context) {
	if !catalogEnabled() {
		c.JSON(http.StatusOK, gin.H{"disabled": true})
		return
	}
	if middleware.UserID(c) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnauthorized, "请先登录"))
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" || len(id) > 16 {
		apperr.Fail(c, apperr.New("书籍编号无效"))
		return
	}

	cachedJSON(c, "novelcat:detail:"+id, cache.Long(), func() (any, error) {
		db := h.db
		var row model.NovelCatalog
		if err := db.Where("id = ?", id).First(&row).Error; err != nil {
			return nil, apperr.NotFound("书目不存在")
		}
		return row, nil
	})
}

// Categories GET /novels/catalog/categories
func (h *NovelCatalogHandler) Categories(c *gin.Context) {
	if !catalogEnabled() {
		c.JSON(http.StatusOK, gin.H{"categories": []any{}, "disabled": true})
		return
	}
	if middleware.UserID(c) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnauthorized, "请先登录"))
		return
	}
	cachedJSON(c, "novelcat:categories", cache.Long(), func() (any, error) {
		db := h.db
		var rows []model.NovelCatalogCategory
		if err := db.Order("sort_order ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		return gin.H{"categories": rows}, nil
	})
}

// Stats GET /novels/catalog/stats
func (h *NovelCatalogHandler) Stats(c *gin.Context) {
	if !catalogEnabled() {
		c.JSON(http.StatusOK, gin.H{
			"total": 0, "finished": 0, "ongoing": 0, "totalWordWan": 0, "authors": 0, "disabled": true,
		})
		return
	}
	if middleware.UserID(c) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnauthorized, "请先登录"))
		return
	}
	// 注意不能直接用 cachedJSON：统计数据是 cache.Long()（默认 5 分钟），
	// 而「表里还是空的」是**过渡状态**，不是稳定事实。
	// 之前导入完把 100000 行灌进库，页面列表立刻是 10 万本（列表走 Short，10 秒就换），
	// 三个统计却还是 0 —— 因为导入前有人点过书目页签，把 {total:0} 缓存住了。
	// 现在的规则：total=0 的结果**不写缓存**，永远实时查；
	// 有了数据才缓存（这时才是稳定事实）。导入成功时也会 PurgeCaches 兜一层。
	cc := cache.Default()
	if cc.Enabled() {
		var raw json.RawMessage
		if cc.Get(c.Request.Context(), "novelcat:stats", &raw) {
			c.Header("X-Cache", "HIT")
			c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
			return
		}
		c.Header("X-Cache", "MISS")
	}
	row, err := h.catalogStats()
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if row.Total > 0 && cc.Enabled() {
		if body, merr := json.Marshal(row); merr == nil {
			cc.Set(c.Request.Context(), "novelcat:stats", json.RawMessage(body), cache.Long())
		}
	}
	if !cc.Enabled() {
		c.Header("X-Cache", "OFF")
	}
	c.JSON(http.StatusOK, row)
}

// catalogStats 实际查库（拆出来是为了让「空表不缓存」的规则写在上面显眼处）。
func (h *NovelCatalogHandler) catalogStats() (catalogStatsRow, error) {
	var row catalogStatsRow
	err := h.db.Raw(`SELECT
		COUNT(*) AS total,
		COALESCE(SUM(status = '已完结'), 0) AS finished,
		COALESCE(SUM(status = '连载中'), 0) AS ongoing,
		COALESCE(SUM(word_count_wan), 0) AS total_word,
		COUNT(DISTINCT author) AS authors
		FROM novel_catalog`).Scan(&row).Error
	return row, err
}

type catalogStatsRow struct {
	Total     int64   `gorm:"column:total" json:"total"`
	Finished  int64   `gorm:"column:finished" json:"finished"`
	Ongoing   int64   `gorm:"column:ongoing" json:"ongoing"`
	TotalWord float64 `gorm:"column:total_word" json:"totalWordWan"`
	Authors   int64   `gorm:"column:authors" json:"authors"`
}

/* --------------------------------------------------------------- 封面代理
   源站图片 CDN（img22.ixdzs.com）会间歇性回「200 但 0 字节」，
   实测 24 张里有 4 张加载失败，前端只能退回首字色块 —— 一屏书脊全糊掉。

   这里做最小的反向代理 + 磁盘缓存：
     1. 本地 data/media/catalog-covers/<hash>.jpg 有就直接吐（秒开、离线可用）；
     2. 没有就回源取一次，**只有拿到非空且确实是图片的响应才落盘**，
        避免把空响应缓存成一个永久坏文件；
     3. 回源失败时回 302 源站原图，让浏览器自己再试一次（多一次机会）。

   只放行 *.ixdzs.com / *.ixdzs8.com，防止被人当开放代理用。 */

// coverHostAllowed 白名单：只代理书目数据里那几个图片域名。
func coverHostAllowed(host string) bool {
	h := strings.ToLower(host)
	return h == "ixdzs.com" || strings.HasSuffix(h, ".ixdzs.com") ||
		h == "ixdzs8.com" || strings.HasSuffix(h, ".ixdzs8.com") ||
		h == "ixdzs8.net" || strings.HasSuffix(h, ".ixdzs8.net")
}

// coverCacheName 用 URL 的 sha1 前 20 位做文件名（原图是内容哈希命名，天然唯一）。
func coverCacheName(u string) string {
	sum := sha1.Sum([]byte(u))
	return hex.EncodeToString(sum[:])[:20] + ".img"
}

// coverClient 单次回源超时。
// 3 秒是权衡：源站正常 1~2 秒出图，慢的时候 5~24 秒都有；
// 超过这条线就放弃，让浏览器直接去源站（302），比在这里排队更划算。
var coverClient = &http.Client{Timeout: 3 * time.Second}

// Cover GET /novels/catalog/cover?u=<源站图片地址>
//
// 返回的是同一张图，只是经过服务端兜底与缓存。前端把 img.src 指到这里即可。
func (h *NovelCatalogHandler) Cover(c *gin.Context) {
	if !catalogEnabled() {
		c.Status(http.StatusNoContent)
		return
	}
	if middleware.UserID(c) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnauthorized, "请先登录"))
		return
	}
	raw := strings.TrimSpace(c.Query("u"))
	if raw == "" || len(raw) > 300 {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "缺少图片地址"))
		return
	}

	// 只接受 http(s)，其它协议（file:// 等）一律拒绝
	if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "图片地址无效"))
		return
	}
	parsed, uerr := url.Parse(raw)
	if uerr != nil || !coverHostAllowed(parsed.Host) {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "图片地址不在允许范围"))
		return
	}

	// 1) 本地缓存命中
	path := ""
	if h.coverDir != "" {
		path = filepath.Join(h.coverDir, coverCacheName(raw))
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() && info.Size() > 1024 {
			c.Header("Content-Type", "image/jpeg")
			// 源图不可变（内容哈希命名），可以让浏览器长期缓存
			c.Header("Cache-Control", "public, max-age=604800")
			c.File(path)
			return
		}
	}

	// 2) 回源。只给一次机会、3 秒上限，理由：
	//   源站偶发「200 + 0 字节」，也偶发卡到 5~24 秒。24 张封面并发时如果每张
	//   都等 6 秒再重试一次，图片队列会长到一个多分钟，用户早就滚过去了。
	//   快速失败 + 302 交给浏览器自己是更划算的：- 已缓存的图 1ms 直出（绝大多数）；
	//   - 没缓存的图最多让书脊色块多显示 3 秒（前端是「渐变垫底 + 图叠上」，不会空白）；
	//   - 302 之后浏览器直连源站，和以前的行为一致，不会更差。
	body, ctype, ferr := fetchCover(c.Request.Context(), raw)
	if ferr != nil || len(body) <= 1024 {
		// 3) 回源失败：让浏览器直连源站再试（不落盘，下次仍然回源）
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusFound, raw)
		return
	}

	// 落盘：先写临时文件再 rename，避免并发读到半截文件
	if path != "" && len(body) > 1024 {
		if mkErr := os.MkdirAll(h.coverDir, 0o755); mkErr == nil {
			tmp := path + ".tmp"
			if wErr := os.WriteFile(tmp, body, 0o644); wErr == nil {
				_ = os.Rename(tmp, path)
			} else {
				_ = os.Remove(tmp)
			}
		}
	}

	if ctype == "" || !strings.HasPrefix(ctype, "image/") {
		ctype = "image/jpeg"
	}
	c.Header("Content-Type", ctype)
	c.Header("Cache-Control", "public, max-age=604800")
	c.Data(http.StatusOK, ctype, body)
}

// fetchCover 取一次原图。只接受 image/* 且体积合理的响应，
// 空响应（源站偶发的 200 + 0 字节）按失败处理。
func fetchCover(ctx context.Context, raw string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	// 部分图床对没有 Referer 的请求回空，带上自己的 Referer 更稳
	req.Header.Set("Referer", "https://ixdzs8.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) qianfilm/1.0")
	req.Header.Set("Accept", "image/avif,image/webp,image/jpeg,image/*;q=0.8")

	resp, err := coverClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", errCoverStatus(resp.StatusCode)
	}
	ctype := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if ctype != "" && !strings.HasPrefix(ctype, "image/") {
		return nil, "", errCoverNotImage(ctype)
	}
	// 封面最大 5MB：单张都在 100KB 以内，超过说明拿到的不是图
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if rerr != nil {
		return nil, "", rerr
	}
	return body, ctype, nil
}

type coverErr string

func (e coverErr) Error() string { return string(e) }

func errCoverStatus(code int) error { return coverErr("封面源站返回 " + strconv.Itoa(code)) }
func errCoverNotImage(t string) error {
	return coverErr("封面源站返回非图片类型 " + t)
}
