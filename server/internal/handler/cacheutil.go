package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
)

// cachedJSON 读缓存 + 回源的标准写法。
//
// 语义：
//   - Redis 未启用时等价于「直接执行 load 并输出」，不引入任何额外分支；
//   - 命中时直接吐原始 JSON 字节（不再序列化一次）；
//   - load 返回错误时照常按业务错误返回，且不写缓存。
//
// key 必须包含区分维度的全部变量（用户、查询串、分页游标），
// 否则会串数据——这比「缓存没生效」危险得多。
// 附带 X-Cache 响应头（HIT / MISS / OFF）：
// 只读诊断用，客户端不感知。没有它只能靠「第二次更快」猜缓存是否生效，
// 而 Redis 本地往返本来就只有 1ms，快慢差不可辨（e2e 里就误判过）。
func cachedJSON(c *gin.Context, key string, ttl time.Duration, load func() (any, error)) {
	cc := cache.Default()
	if cc.Enabled() {
		var raw json.RawMessage
		if cc.Get(c.Request.Context(), key, &raw) {
			c.Header("X-Cache", "HIT")
			c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
			return
		}
		c.Header("X-Cache", "MISS")
		v, err := load()
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		body, merr := json.Marshal(v)
		if merr != nil {
			apperr.Fail(c, apperr.New("响应序列化失败"))
			return
		}
		cc.Set(c.Request.Context(), key, json.RawMessage(body), ttl)
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
		return
	}

	v, err := load()
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.Header("X-Cache", "OFF")
	c.JSON(http.StatusOK, v)
}

// invalidate 写操作后清掉相关缓存；错误只记日志（cache 内部已处理）。
func invalidate(c *gin.Context, keys ...string) {
	if cc := cache.Default(); cc.Enabled() && len(keys) > 0 {
		cc.Del(c.Request.Context(), keys...)
	}
}

// invalidatePrefix 批量失效（如某用户的全部列表缓存）。
func invalidatePrefix(c *gin.Context, prefix string) {
	if cc := cache.Default(); cc.Enabled() {
		cc.DelPrefix(c.Request.Context(), prefix)
	}
}
