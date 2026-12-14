package middleware

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/model"
)

// Auth 解析会话并挂载当前用户。
// 注意：原项目的 /health 与 /billing/public/* 在认证之前处理，
// 所以这里不能强制拒绝所有匿名请求，else 分支交给后续路由自行判断。
func Auth(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := svc.Resolve(c)
		if user != nil {
			c.Set("user", user)
			c.Set("userID", user.ID)
			c.Set("csrf", c.MustGet("csrf").(string))
			c.Set("tokenHash", c.MustGet("tokenHash").(string))
		}
		c.Next()
	}
}

// RequireUser 需要登录才能访问的路由组使用。
func RequireUser() gin.HandlerFunc {
	return func(c *gin.Context) {
		u, ok := c.Get("user")
		if !ok || u == nil {
			apperr.Fail(c, apperr.Unauthorized("请先登录"))
			return
		}
		c.Next()
	}
}

// csrfExemptPrefixes 白模预演节点插件的接口前缀。
//
// 节点插件（trumanMap.umd.js）内部用裸 fetch 调 /api/singleAgent/*、/api/ai/generate，
// 用的是参考项目的约定：只带 Content-Type 和 x-toonflow-workspace，
// 既不知道本项目的 X-CSRF-Token，也没有办法注入（代码已打包）。
// 不豁免的话每次点「一句话自动布景」/场景内 AI 对话都被 403 挡在门外。
//
// 为什么 /ai/generate 也要在这里：它是 POST，而节点侧的 SSE 请求头是写死的，
// 无法补 CSRF。以前这个接口直接回 501，所以没暴露这个问题；一旦实现成真的
// 模型转发，不豁免就变成「前端能点、后端必 403」。
//
// These calls can consume credits. When the plugin cannot attach a CSRF token,
// require a browser-provided same-origin source instead of an unconditional bypass.
var csrfExemptPrefixes = []string{
	"/qianapi/singleAgent/",
	"/qianapi/ai/generate",
}

// csrfExempt 判断路径是否在豁免名单里。
func csrfExempt(path string) bool {
	for _, prefix := range csrfExemptPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// CSRF 对写操作校验 CSRF Token。
// 原项目的 assertWrite(req, current) 就是这个逻辑，GET 放行。
//
// Bearer 请求跳过：CSRF 防的是「浏览器自动带上 Cookie 被第三方站点借用」，
// 而 Authorization 头必须由调用方显式设置，不会被浏览器自动附加，
// 小程序/原生端也没法发两个头（token 已等同于凭证），所以对它校验 CSRF
// 只会把小程序挡死。
func CSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if v, ok := c.Get("authViaBearer"); ok && v == true {
			c.Next()
			return
		}
		if csrfExempt(c.Request.URL.Path) {
			if sameOriginPluginRequest(c.Request) {
				c.Next()
			} else {
				apperr.Fail(c, apperr.Forbidden("画布 AI 请求来源无效，请刷新页面重试"))
			}
			return
		}
		expected, ok := c.Get("csrf")
		if !ok {
			apperr.Fail(c, apperr.Forbidden("会话已失效，请重新登录"))
			return
		}
		actual := c.GetHeader(auth.CSRFHeader)
		if actual == "" || actual != expected.(string) {
			apperr.Fail(c, apperr.Forbidden("请求校验失败，请刷新页面重试"))
			return
		}
		c.Next()
	}
}

func sameOriginPluginRequest(request *http.Request) bool {
	if request.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true
	}
	source := request.Header.Get("Origin")
	if source == "" {
		source = request.Referer()
	}
	parsed, err := url.Parse(source)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") &&
		parsed.User == nil && strings.EqualFold(parsed.Host, request.Host)
}

// CurrentUser 便捷取值。
func CurrentUser(c *gin.Context) *model.User {
	if v, ok := c.Get("user"); ok {
		if u, ok := v.(*model.User); ok {
			return u
		}
	}
	return nil
}

func UserID(c *gin.Context) string {
	if v, ok := c.Get("userID"); ok {
		return v.(string)
	}
	return ""
}
