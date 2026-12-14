package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apipath"
	"qianfilm/internal/cache"
)

// InvalidateUserListCache 写操作成功后清掉该用户的项目列表缓存。
//
// 为什么放在中间件而不是逐个 handler 调用：项目数据能被十几个不同入口改写
// （项目本身、分集、镜头、资产、导入、复制、队列任务回写），
// 逐个补 invalidation 必然漏；而漏一次的后果是用户「改了却看不到」，
// 这类问题极难复现。集中在一层，宁可多清一次。
func InvalidateUserListCache() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			return
		}
		if c.Writer.Status() >= 400 {
			return
		}
		// 只有可能改动项目/资产的接口才需要清缓存，避免每次改偏好设置都 SCAN 一遍。
		if !affectsProjects(c.Request.URL.Path) {
			return
		}
		cc := cache.Default()
		if !cc.Enabled() {
			return
		}
		if uid := UserID(c); uid != "" {
			cc.DelPrefix(c.Request.Context(), "projects:"+uid+":")
			// 用量/配额计数也在 /config 里，写操作后同样需要刷新。
			cc.Del(c.Request.Context(), "config:"+uid, "usage:user:"+uid)
			// 创作模板列表同理。
			if strings.HasPrefix(withinAPI(c.Request.URL.Path), "/writing") {
				cc.DelPrefix(c.Request.Context(), "templates:"+uid+":")
			}
		}
	}
}

// withinAPI 去掉 API 前缀，得到 /projects、/writing 这类资源路径。
// 历史坑：这里原来直接拿 "/api/..." 去比，而 v2 的前缀是 /qianapi，
// 于是 affectsProjects 永远 false —— 项目列表缓存从不失效（改了看不到）。
func withinAPI(p string) string {
	return strings.TrimPrefix(p, apipath.Prefix)
}

// affectsProjects 判断该路径的写操作是否可能改变项目列表（封面、集数、状态）。
func affectsProjects(p string) bool {
	p = withinAPI(p)
	for _, prefix := range []string{"/projects", "/jobs", "/assets", "/upload", "/writing", "/gallery/works"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}
