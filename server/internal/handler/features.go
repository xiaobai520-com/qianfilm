package handler

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
	"qianfilm/internal/novelimport"
)

// FeaturesHandler 后台「功能开关」。
//
// 只做两件事：读/写全站开关、顺带把书目数据集的状态（条数、投放目录、文件）
// 一并回传 —— 关闭「选题书目」最常见的原因就是「数据还没灌进去，
// 点进去是空列表」，把「为什么空」摆在开关旁边，运营就不用猜。
type FeaturesHandler struct {
	db         *gorm.DB
	sqlDB      *sql.DB
	dataDir    string
	billing    *BillingHandler
	miniSafety *MiniContentSafety
	saveMu     sync.Mutex
}

func NewFeaturesHandler(db *gorm.DB, dataDir string, billing *BillingHandler, miniSafety *MiniContentSafety) *FeaturesHandler {
	h := &FeaturesHandler{db: db, dataDir: dataDir, billing: billing, miniSafety: miniSafety}
	if db != nil {
		if sqlDB, err := db.DB(); err == nil {
			h.sqlDB = sqlDB
		}
	}
	return h
}

func (h *FeaturesHandler) requireAdmin(c *gin.Context) bool {
	if h.billing == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "账务模块未启用"))
		return false
	}
	if err := h.billing.admin(middleware.CurrentUser(c)); err != nil {
		apperr.Fail(c, err)
		return false
	}
	return true
}

// Get GET /billing/admin/features
func (h *FeaturesHandler) Get(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	snap := features.Current()
	st := novelimport.Inspect(h.db, novelimport.Dir(h.dataDir))
	c.JSON(http.StatusOK, gin.H{
		"features":                  snap,
		"canvasPromptMaxChars":      domain.CanvasPromptMaxChars,
		"miniContentSecurityStatus": h.miniSafety.status(snap),
		"dataset":                   st,
		// 给前端一句「为什么这里是空的」的现成解释，省得运营自己推。
		"hint": novelDatasetHint(st),
	})
}

// Save POST /billing/admin/features  body: {"features":{"novelCatalog":false}}
func (h *FeaturesHandler) Save(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	var body struct {
		Features *struct {
			NovelCatalog              *bool                        `json:"novelCatalog"`
			CanvasPromptLimits        *features.CanvasPromptLimits `json:"canvasPromptLimits"`
			MiniContentSecurity       *bool                        `json:"miniContentSecurity"`
			MiniContentEncodingAESKey string                       `json:"miniContentEncodingAESKey"`
		} `json:"features"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Features == nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	limits := body.Features.CanvasPromptLimits
	if limits != nil && !limits.Valid() {
		apperr.Fail(c, apperr.New(fmt.Sprintf("画布提示词上限须为 0–%d 的整数", domain.CanvasPromptMaxChars)))
		return
	}
	var keyCiphertext string
	if rawKey := strings.TrimSpace(body.Features.MiniContentEncodingAESKey); rawKey != "" {
		var err error
		keyCiphertext, err = h.miniSafety.sealPushKey(rawKey)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	// 设置块可以独立保存，合并和写入须在同一把锁内，避免相互覆盖。
	h.saveMu.Lock()
	next := features.Current()
	if v := body.Features.NovelCatalog; v != nil {
		next.NovelCatalog = *v
	}
	if limits != nil {
		next.CanvasPromptLimits = *limits
	}
	if keyCiphertext != "" {
		next.MiniContentKeyCiphertext = keyCiphertext
	}
	status := h.miniSafety.status(next)
	if v := body.Features.MiniContentSecurity; v != nil {
		if *v && status.SetupIssue != "" {
			h.saveMu.Unlock()
			apperr.Fail(c, apperr.New(status.SetupIssue))
			return
		}
		next.MiniContentSecurity = *v
	}
	actor := ""
	if user := middleware.CurrentUser(c); user != nil {
		actor = user.ID
	}
	rev, err := features.Save(h.sqlDB, actor, next)
	h.saveMu.Unlock()
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	// 开关变了要立刻清缓存，否则最长一个 TTL 内前端还拿着旧的 novelCatalogReady，
	// 出现「后台关了但页签还在」「后台开了但页签不出来」。
	features.PurgeCaches(c.Request.Context())
	st := novelimport.Inspect(h.db, novelimport.Dir(h.dataDir))
	c.JSON(http.StatusOK, gin.H{
		"features":                  next,
		"canvasPromptMaxChars":      domain.CanvasPromptMaxChars,
		"miniContentSecurityStatus": status,
		"revision":                  rev,
		"dataset":                   st,
		"hint":                      novelDatasetHint(st),
	})
}

// Import POST /billing/admin/features/import
//
// 把文件丢进投放目录后点一下即可，不用重启进程（重启也会自动导一次）。
func (h *FeaturesHandler) Import(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	dir := novelimport.Dir(h.dataDir)
	file, err := novelimport.Pick(dir)
	if err != nil {
		apperr.Fail(c, apperr.New("读取投放目录失败："+err.Error()))
		return
	}
	if file == "" {
		apperr.Fail(c, apperr.New("投放目录里没有可导入的文件（支持 .xlsx / .ndjson / .csv）："+dir))
		return
	}
	n, err := novelimport.Import(h.db, dir, file)
	if err != nil {
		apperr.Fail(c, apperr.New("导入失败："+err.Error()))
		return
	}
	// 导入完必须清缓存：novelcat:stats / novelcat:categories 挂的是 cache.Long()（默认 5 分钟），
	// 导入前只要有人点过书目页签，就会把 {total:0} 缓存住 —— 结果就是「列表已经 10 万本了，
	// 上面三个统计还是 0」。这里不清，用户得等 5 分钟才自愈。
	features.PurgeCaches(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{
		"imported": n,
		"file":     file,
		"dataset":  novelimport.Inspect(h.db, dir),
	})
}

// novelDatasetHint 把「开关开着但没数据」这种最常见的空列表原因说清楚。
func novelDatasetHint(st novelimport.Status) string {
	if st.Rows > 0 {
		return ""
	}
	if !st.Exists {
		return "数据集目录不存在：" + st.Dir + "（把 books.xlsx 放进去后重启，或点「重新导入」）"
	}
	if len(st.Files) == 0 {
		return "数据集目录是空的：" + st.Dir + "（把 books.xlsx 放进去后重启，或点「重新导入」）"
	}
	return "投放目录里有文件但表里没数据：" + st.Dir + "（多半是表头认不出来，检查是否有「书名」列）"
}
