package middleware

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/storage"
)

// MediaPublicURL 把接口响应里的 /media/xxx 换成 OSS / CDN 地址。
//
// 设计动机：
//   - 生成链路（ffmpeg、参考图内联、封面回退）全部依赖「/media/xxx 就是磁盘上的文件」
//     这一确定性约定，让它们去理解 CDN 地址会把复杂度扩散到十个包；
//   - 但对外交付（浏览器 <img>、下载、第三方拉取）必须走 OSS。
//   - 因此：库内仍存规范键 /media/xxx，只在「响应出网关」这一层做一次映射。
//
// 只在启用远端存储时挂载；本地模式零开销（不缓冲、不改写）。
// 同一 MCP 路径既返回 JSON，也返回订阅事件，写入时还要按响应类型区分。
type bodyBuffer struct {
	gin.ResponseWriter
	buf bytes.Buffer
}

func (w *bodyBuffer) Write(b []byte) (int, error) {
	if !bufferMediaResponse(w.Header().Get("Content-Type")) {
		return w.ResponseWriter.Write(b)
	}
	return w.buf.Write(b)
}

func (w *bodyBuffer) WriteString(s string) (int, error) {
	if !bufferMediaResponse(w.Header().Get("Content-Type")) {
		return w.ResponseWriter.WriteString(s)
	}
	return w.buf.WriteString(s)
}

func (w *bodyBuffer) Size() int     { return max(w.buf.Len(), w.ResponseWriter.Size()) }
func (w *bodyBuffer) Written() bool { return w.buf.Len() > 0 || w.ResponseWriter.Written() }

// MediaPublicURL 见上方说明。
func MediaPublicURL() gin.HandlerFunc {
	return func(c *gin.Context) {
		if storage.MediaBase() == "" || isStreamingPath(c.Request.URL.Path) || isMediaExport(c.Request) {
			c.Next()
			return
		}
		orig := c.Writer
		bw := &bodyBuffer{ResponseWriter: orig}
		c.Writer = bw
		c.Next()
		c.Writer = orig

		body := bw.buf.Bytes()
		if len(body) > 0 {
			body = storage.RewriteJSON(body)
			// 改写后长度可能变化，Content-Length 必须让 net/http 重新计算。
			orig.Header().Del("Content-Length")
		}
		if len(body) > 0 {
			_, _ = orig.Write(body)
		}
	}
}

func isMediaExport(r *http.Request) bool {
	if !strings.HasSuffix(r.URL.Path, "/export") {
		return false
	}
	if strings.Contains(r.URL.Path, "/segments/") {
		return true
	}
	switch r.URL.Query().Get("format") {
	case "video", "media-zip", "segment-videos":
		return true
	}
	return false
}

func bufferMediaResponse(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	ct := strings.ToLower(strings.TrimSpace(mediaType))
	// Flush 只能发送已写给底层的内容。MCP 客户端在订阅仍打开时就需要收到确认。
	if ct == "text/event-stream" {
		return false
	}
	return strings.Contains(ct, "json") || strings.HasPrefix(ct, "text/") || ct == ""
}

// isStreamingPath 判断这条路径是否属于「必须字节级实时到达客户端」的流。
//
// 命中的路径绝不能被 bodyBuffer 包起来：那个缓冲会把整条响应攒在内存里，
// 等 handler 返回才一次性写出。流式接口一旦被包，现象就是
// 「服务端日志一条条写着写成功，客户端一个字节都收不到（或等几十秒才一起收到）」。
//
// 新增流式接口时，**必须同步在这里加豁免**，否则会遇到同样的坑。
func isStreamingPath(p string) bool {
	if strings.HasSuffix(p, "/events") || strings.Contains(p, "/media/") ||
		strings.Contains(p, "/app/download/") ||
		(strings.Contains(p, "/gallery/works/") && strings.HasSuffix(p, "/video")) ||
		strings.HasSuffix(p, "/ai/generate") {
		return true
	}
	// 白模预演的内置创作 Agent：一轮 Agent 几十秒起，NDJSON 逐条推送，
	// 被 bodyBuffer 收走就等于整个「一句话自动布景」全程静默。
	if strings.Contains(p, "/singleAgent/") {
		return true
	}
	return false
}
