// Package apipath 集中定义 HTTP API 的挂载前缀。
//
// v2 与老项目（Node，API 挂在 /api）同机共存，所以 v2 的 API 特意挪到了 /qianapi。
// 但代码里有多处「自己拼绝对路径」的地方（支付回调 notify_url、微信 OAuth redirect_uri、
// 缓存失效中间件的前缀匹配），历史上前缀从 /api 改成 /qianapi 时漏改了几处，
// 造成过「钱付了但回调 404、订单永远待支付」「项目列表缓存永不失效」这类极难定位的问题。
// 所有需要拼路径的代码统一引用这里，改前缀只改一处。
package apipath

// Prefix 是 API 路由组前缀，必须与 router 里 r.Group(...) 的取值一致。
const Prefix = "/qianapi"

// Join 把以 "/" 开头的资源路径拼到前缀后面。
func Join(rest string) string {
	return Prefix + rest
}
