package handler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qianfilm/internal/storage"
)

// mediaDir 由 router.New 注入，全部 handler 共享（原 index.mjs 的闭包 mediaDir）。
var mediaDir string

// SetMediaDir 在装配路由时调用一次。
func SetMediaDir(dir string) { mediaDir = dir }

// normalizeMediaRef 把「可能是远端绝对地址」的媒体引用还原成 /media/xxx 规范键。
//
// 为什么必须有这一步：
//   - 库里的规范键永远是 `/media/<uuid>.jpg`，但 middleware/mediaurl.go::RewriteJSON
//     会把**出网关的每个 JSON 响应**里的 `"/media/` 换成 `https://bucket.cos.../media/`。
//   - 于是前端拿到的是 COS 绝对地址；用户「上传图片」后把它原样 PATCH 回来，
//     后端 mediaImageRe（^/media/[a-f0-9-]{36}\.(png|jpg|webp)$）不匹配
//     → 400「素材格式无效」。COS 模式下「上传图片 / 选图片版本」整条链路都是坏的。
//
// 修法：在**所有**写入口先还原再校验、再落库。落库必须存规范键，
// 否则 DB 里混进 CDN 域名，换 bucket / 换 CDN 域名时历史数据全部失效。
//
// 非远端地址（本地模式、外链、data:）由 storage.Canonical 原样返回。
func normalizeMediaRef(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return storage.Canonical(s)
}

// mediaFileExists 检查 /media/<name> 是否真实存在（对齐原 fileExists 的 stat 部分）。
func mediaFileExists(url string) bool {
	url = normalizeMediaRef(url)
	if url == "" || !strings.HasPrefix(url, "/media/") {
		return false
	}
	path := filepath.Join(mediaDir, url[len("/media/"):])
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// mediaRefExists 校验媒体引用真的可访问：先看本地热缓存，再看远端仓库。
//
// 为什么不能只看本地：启用远端后 data/media 只是热缓存，
// SweepLocalMedia（默认 24h）会把老素材清掉，但云端还在。
// 只 stat 本地会把这些**完全正常**的老图判成「素材不存在」，
// 用户改个描述、换个造型都会被拒。
func mediaRefExists(ref string) bool {
	key := normalizeMediaRef(ref)
	if key == "" || !strings.HasPrefix(key, "/media/") {
		return false
	}
	name := key[len("/media/"):]
	if info, err := os.Stat(filepath.Join(mediaDir, filepath.FromSlash(name))); err == nil && !info.IsDir() {
		return true
	}
	d := storage.Default()
	if d == nil || !d.Remote() {
		return false
	}
	// 每次 PATCH 多一个 HEAD 太贵也不好用在同步路径上，
	// 但这里只在「本地缺失」时才发，正常热路径零网络开销。
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ok, err := d.Exists(ctx, name)
	return err == nil && ok
}
