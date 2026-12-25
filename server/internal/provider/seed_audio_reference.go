package provider

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
)

const SeedAudioReferencePath = "/seed-audio/reference/"

type seedAudioVideoLink struct {
	path    string
	expires time.Time
	ctx     context.Context
}

var seedAudioVideoLinks sync.Map

func localSeedAudioVideoURL(ctx context.Context, cfg *Config, ref, mediaDir string) (string, error) {
	origin, err := url.Parse(cfg.PublicOrigin)
	if err != nil || origin.Hostname() == "" || (origin.Scheme != "https" && origin.Scheme != "http") ||
		origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" {
		return "", apperr.Conflict("本地参考视频需要配置站点公网地址 PUBLIC_ORIGIN，或使用对象存储的公开视频地址")
	}
	path, err := MediaPath(ref, mediaDir)
	if err != nil {
		return "", apperr.Conflict("Seed-Audio 参考视频地址无效")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".mp4") {
		return "", apperr.Conflict("本地参考视频无法读取，请重新上传 MP4")
	}
	if info.Size() < 1 || info.Size() > 200_000_000 {
		return "", apperr.Conflict("Seed-Audio 公网参考视频不能超过 200 MB")
	}
	token := NewID()
	seedAudioVideoLinks.Store(token, seedAudioVideoLink{path: path, expires: time.Now().Add(12 * time.Minute), ctx: ctx})
	context.AfterFunc(ctx, func() { seedAudioVideoLinks.Delete(token) })
	return strings.TrimRight(cfg.PublicOrigin, "/") + apipath.Join(SeedAudioReferencePath+token), nil
}

// ServeSeedAudioReference exposes only the nominated file while the upstream request is active.
func ServeSeedAudioReference(w http.ResponseWriter, r *http.Request, token string) {
	item, ok := seedAudioVideoLinks.Load(token)
	link, _ := item.(seedAudioVideoLink)
	if !ok || link.ctx.Err() != nil || time.Now().After(link.expires) {
		http.NotFound(w, r)
		return
	}
	path := link.path
	file, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 200_000_000 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), file)
}
