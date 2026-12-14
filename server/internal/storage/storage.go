// Package storage 统一媒体存储：本机目录（默认）与云对象存储（COS/OSS）两种驱动。
//
// 设计取舍：
//   - 本地文件是**工作区 + 热缓存**：ffmpeg / ffprobe 需要真实路径，生成链路先落盘
//     再同步远端。启用远端后，本地不再是「永久仓库」——超过保留期且云端确认存在的
//     文件会被 SweepLocalMedia 清掉，需要时由 LocalizeFile 按需回源。
//     不这样做的话 data/media 会在服务器上无限增长。
//   - 远端不可用时只降级、不阻断：Publish 失败返回本地 /media 路径，
//     生成流程不会因为存储抖动而整体失败。
package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Driver 媒体存储驱动。
type Driver interface {
	// Name 驱动名，用于日志与健康检查。
	Name() string
	// Put 写入对象，key 是不带前导斜杠的对象名（如 "media/abc.png"）。
	Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error
	// Delete 删除对象。
	Delete(ctx context.Context, key string) error
	// URL 返回对象对外的访问地址。
	URL(key string) string
	// Remote 是否远端存储。
	Remote() bool
	// Fetch 把远端对象下载到本地文件（调用方负责目录；实现内部做原子写）。
	Fetch(ctx context.Context, key, dst string) error
	// Exists 远端对象是否存在（HEAD），用于本地热缓存的安全清理。
	Exists(ctx context.Context, key string) (bool, error)
}

// Config OSS 配置。环境变量为空时走本地驱动。
type Config struct {
	// Kind 存储类型：cos（腾讯云）/ oss（阿里云）；留空时按 endpoint 自动判断。
	Kind            string
	Endpoint        string // oss-cn-hangzhou.aliyuncs.com / cos.ap-guangzhou.myqcloud.com
	Bucket          string
	AccessKeyID     string
	AccessKeySecret string
	// PublicBase CDN 或自定义域名（https://cdn.example.com），留空则用 bucket.endpoint
	PublicBase string
	// Prefix 对象前缀，默认 media/
	Prefix string
	// LocalDir 本地落盘目录，始终保留
	LocalDir string
}

// Enabled 是否配置了远端存储。
func (c Config) Enabled() bool {
	return c.Endpoint != "" && c.Bucket != "" && c.AccessKeyID != "" && c.AccessKeySecret != ""
}

var (
	mu      sync.RWMutex
	current Driver = localDriver{}
)

type mediaRecorderKey struct{}

// WithMediaRecorder records files created by the current request or job, before
// they are returned to the caller. The recorder also runs in local storage mode.
func WithMediaRecorder(ctx context.Context, record func(path, key string)) context.Context {
	return context.WithValue(ctx, mediaRecorderKey{}, record)
}

func recordMedia(ctx context.Context, path, key string) {
	if record, ok := ctx.Value(mediaRecorderKey{}).(func(string, string)); ok {
		record(path, key)
	}
}

// SetDefault 设置全局驱动（启动时调用一次）。
func SetDefault(d Driver) {
	if d == nil {
		return
	}
	mu.Lock()
	current = d
	mu.Unlock()
}

// Default 返回当前驱动，永不为 nil。
func Default() Driver {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// FromConfig 按配置构造驱动：未配置远端时返回本地驱动。
func FromConfig(cfg Config) (Driver, error) {
	if !cfg.Enabled() {
		return localDriver{Dir: cfg.LocalDir}, nil
	}
	prefix := cfg.Prefix
	if prefix == "" {
		prefix = "media/"
	}
	if isCOS(cfg.Kind, cfg.Endpoint) {
		return newCOS(cfg, prefix)
	}
	return newOSS(cfg, prefix)
}

// isCOS 判定是否走腾讯云 COS。
//
// 优先看显式 STORAGE_KIND；没配时按域名判断 —— COS 的 endpoint 一定含
// myqcloud.com，阿里云 OSS 是 aliyuncs.com。两家签名算法不兼容，
// 判断错就是 403，所以这里既要能显式指定，也要有安全的兜底推断。
func isCOS(kind, endpoint string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "cos", "tencent", "qcloud":
		return true
	case "oss", "aliyun", "aliyuncs":
		return false
	}
	return strings.Contains(strings.ToLower(endpoint), "myqcloud.com")
}

// Publish 把一个已经落盘的文件同步到远端存储，返回可用的地址。
//
// publicPath 形如 "/media/abc.png"；本地驱动或上传失败时原样返回 publicPath，
// 保证「存储抖动不影响出图」。
func Publish(ctx context.Context, localPath, publicPath, contentType string) string {
	recordMedia(ctx, localPath, publicPath)
	d := Default()
	if !d.Remote() || !strings.HasPrefix(publicPath, mediaPrefix) {
		return publicPath
	}
	if err := putFile(ctx, d, localPath, publicPath, contentType); err != nil {
		log.Printf("[storage] 上传 OSS 失败，保留本地地址 path=%s err=%v", publicPath, err)
		return publicPath
	}
	return d.URL(strings.TrimPrefix(publicPath, mediaPrefix))
}

// Upload 只上传、不关心返回地址：给「库里仍保存 /media/xxx 规范键」的生成链路用。
// 失败只记日志，绝不影响产出；同时会进入后台重试队列，避免媒体长期只存在本地。
func Upload(ctx context.Context, localPath, publicPath, contentType string) {
	recordMedia(ctx, localPath, publicPath)
	d := Default()
	if !d.Remote() || !strings.HasPrefix(publicPath, mediaPrefix) {
		return
	}
	if err := putFile(ctx, d, localPath, publicPath, contentType); err != nil {
		log.Printf("[storage] 上传失败，转入后台重试 path=%s err=%v", publicPath, err)
		enqueueRetry(retryTask{
			localPath: localPath, publicPath: publicPath, contentType: contentType,
		})
	}
}

// putFile 单次上传。
func putFile(ctx context.Context, d Driver, localPath, publicPath, contentType string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if contentType == "" {
		contentType = MimeByExt(filepath.Ext(localPath))
	}
	return d.Put(ctx, strings.TrimPrefix(publicPath, mediaPrefix), f, info.Size(), contentType)
}

// PublicURL 把库里的规范键 /media/xxx 映射成远端访问地址。
// 本地驱动返回原值；非 /media/ 前缀（外链、data:）原样返回。
func PublicURL(publicPath string) string {
	d := Default()
	if !d.Remote() || !strings.HasPrefix(publicPath, mediaPrefix) {
		return publicPath
	}
	return d.URL(strings.TrimPrefix(publicPath, mediaPrefix))
}

// RemoteURL 远端访问地址；未启用远端、或不是规范媒体键时返回空串。
//
// 与 PublicURL 的区别：PublicURL「查不到就返回原值」，这里「查不到就返回空」，
// 方便调用方判断能不能把请求 302 到云端（/media 直读的兜底）。
func RemoteURL(publicPath string) string {
	d := Default()
	if !d.Remote() || !strings.HasPrefix(publicPath, mediaPrefix) {
		return ""
	}
	return d.URL(strings.TrimPrefix(publicPath, mediaPrefix))
}

// LocalizeFile 保证某个规范媒体键有可用的本地副本，返回本地绝对路径。
//
// 启用远端存储后本地目录只是「热缓存」：被清理过的老素材在渲染/识别/导出时
// 由这里按需回源，调用方（ffmpeg、ASR、打包）拿到的永远是真实可读的路径。
// 本地已有则直接返回，不产生网络请求。
func LocalizeFile(ctx context.Context, dir, publicPath string) (string, error) {
	if !strings.HasPrefix(publicPath, mediaPrefix) {
		return "", fmt.Errorf("不是本地媒体键: %s", publicPath)
	}
	name := strings.TrimPrefix(publicPath, mediaPrefix)
	local := filepath.Join(dir, filepath.FromSlash(name))
	if st, err := os.Stat(local); err == nil && !st.IsDir() && st.Size() > 0 {
		return local, nil
	}
	d := Default()
	if !d.Remote() {
		return local, os.ErrNotExist
	}
	if err := d.Fetch(ctx, name, local); err != nil {
		log.Printf("[storage] 回源失败 path=%s err=%v", publicPath, err)
		return local, err
	}
	log.Printf("[storage] 本地缓存缺失，已从远端回源 path=%s", publicPath)
	return local, nil
}

// LocalizeFileForce 忽略本地缓存，强制从远端重新下载一份覆盖本地。
//
// 给「本地文件内容是坏的」这种情况用：LocalizeFile 只要本地非空就直接返回，
// 于是被截断/存成错误内容的缓存会一直坏下去。参考图送服务商前会先做魔数校验，
// 校验不过就调这里重下一次，还是坏才判定这条素材真的没救。
func LocalizeFileForce(ctx context.Context, dir, publicPath string) (string, error) {
	if !strings.HasPrefix(publicPath, mediaPrefix) {
		return "", fmt.Errorf("不是本地媒体键: %s", publicPath)
	}
	name := strings.TrimPrefix(publicPath, mediaPrefix)
	local := filepath.Join(dir, filepath.FromSlash(name))
	d := Default()
	if !d.Remote() {
		return local, os.ErrNotExist
	}
	if err := d.Fetch(ctx, name, local); err != nil {
		log.Printf("[storage] 强制回源失败 path=%s err=%v", publicPath, err)
		return local, err
	}
	log.Printf("[storage] 本地文件不可用，已强制从远端回源 path=%s", publicPath)
	return local, nil
}

// MediaBase 远端媒体前缀（如 https://cdn.example.com/media），用于响应体批量改写。
// 本地驱动返回空串。
func MediaBase() string {
	d := Default()
	if !d.Remote() {
		return ""
	}
	return strings.TrimSuffix(d.URL(""), "/")
}

// Canonical 把远端地址还原成 /media/xxx 规范键。
// 用于兼容「历史数据里存过 CDN 绝对地址」的情况，让 ffmpeg 仍能找到本地文件。
//
// 【r53】必须能识别**任意**远端前缀，不能只认当前 MediaBase。
// 换 CDN 域名或换 bucket 之后，旧数据里存的还是旧域名的绝对地址：
//   - 只认当前 MediaBase → 旧地址原样返回 → 前端 mediaImageRe 校验失败 →
//     用户「上传图片 / 选历史版本」直接报 400「素材格式无效」，老资产图片全丢；
//   - 而且 RewriteJSON 只替换 `"/media/`，绝对地址永远改不动，CDN 换了也生效不了。
//
// 所以这里按「任何 host + /media/<uuid>.<ext>」兜底还原，只保留文件名部分。
func Canonical(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return p
	}
	base := MediaBase()
	if base != "" {
		if strings.HasPrefix(p, base+"/") {
			return mediaPrefix + strings.TrimPrefix(p, base+"/")
		}
	}
	// 兜底：任意 http(s) 地址里出现 /media/<安全文件名> 就还原成规范键。
	// 只取最后一段，且必须看起来像我们的媒体文件（uuid 或带扩展名），
	// 避免把第三方 CDN 上恰好含 /media/ 的外链误判成本地素材。
	if idx := strings.Index(p, mediaPrefix); idx > 0 {
		if !strings.HasPrefix(p, "http://") && !strings.HasPrefix(p, "https://") {
			return p
		}
		name := p[idx+len(mediaPrefix):]
		// 去掉查询串 / 锚点，只留对象名；带子路径的一律不认。
		if cut := strings.IndexAny(name, "?#"); cut >= 0 {
			name = name[:cut]
		}
		if name == "" || strings.Contains(name, "/") || !looksLikeMediaName(name) {
			return p
		}
		return mediaPrefix + name
	}
	return p
}

// looksLikeMediaName 判断对象名是否像我们发布的媒体文件。
//
// 必须严格按发布时的命名规则来（provider/media.go::mediaNameRe）：
//
//	32 位小写 hex（provider 的 NewID）或 36 位 UUID（前端/后端 uid），
//	扩展名限定在媒体类型内。
//
// 只放宽到「任何带连字符的字母串」会把第三方外链误认成本地素材：
// 例如 https://example.com/media/photo-of-someone-else.jpeg 会被截成
// /media/photo-of-someone-else.jpeg，本地根本不存在 → 用户看到「素材不存在」。
func looksLikeMediaName(name string) bool {
	dot := strings.LastIndex(name, ".")
	if dot <= 0 || dot == len(name)-1 {
		return false
	}
	stem := name[:dot]
	ext := strings.ToLower(name[dot+1:])
	switch ext {
	case "png", "jpg", "jpeg", "webp", "gif", "mp4", "mov", "webm", "mp3", "wav", "m4a", "aac", "srt", "vtt", "svg":
	default:
		return false
	}
	if !isLowerHex(stem, 32) && !isUUID36(stem) {
		return false
	}
	return true
}

// isLowerHex 判断 s 是否为恰好 n 位小写十六进制。
func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isUUID36 判断 s 是否为 8-4-4-4-12 的十六进制 UUID（大小写都收）。
func isUUID36(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// RewriteJSON 把 JSON 文本里的 "/media/xxx" 批量换成远端地址。
//
// 为什么按字节替换而不是逐字段改：媒体地址散落在 project/shot/asset/job 的
// 嵌套结构里（DB 里存的是整段 JSON），逐字段改写要穿透所有域模型，
// 改动面大且容易漏。这里只匹配 JSON 字符串起始处的 `"/media/`，
// 命中率 100%，且不会误伤第三方外链。
func RewriteJSON(body []byte) []byte {
	base := MediaBase()
	if base == "" || len(body) == 0 {
		return body
	}
	from := []byte("\"" + mediaPrefix)
	if !bytes.Contains(body, from) {
		return body
	}
	to := []byte("\"" + base + "/")
	return bytes.ReplaceAll(body, from, to)
}

const mediaPrefix = "/media/"

// MimeByExt 媒体后缀到 Content-Type。与原 mediaMime 表保持一致。
func MimeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".mp4":
		return "video/mp4"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".srt":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

// localDriver 本机目录驱动：Publish 直接返回本地 URL，不产生网络请求。
type localDriver struct {
	Dir string
}

func (localDriver) Name() string { return "local" }
func (localDriver) Remote() bool { return false }
func (l localDriver) URL(key string) string {
	return mediaPrefix + strings.TrimPrefix(key, "/")
}
func (l localDriver) Put(context.Context, string, io.Reader, int64, string) error {
	return fmt.Errorf("本地存储驱动不支持上传")
}
func (l localDriver) Delete(context.Context, string) error        { return nil }
func (l localDriver) Fetch(context.Context, string, string) error { return os.ErrNotExist }
func (l localDriver) Exists(context.Context, string) (bool, error) {
	return false, nil
}

// ---------- 上传失败的后台重试 ----------
//
// 生成链路不能因为 OSS 抖动而失败，但也不能让文件永远只躺在本地：
// 首次上传失败进入有界队列，后台按 2s/10s/45s 退避重试三次。
// 队列满则丢弃并打日志（宁可少一次重试，也不阻塞生成）。

type retryTask struct {
	localPath   string
	publicPath  string
	contentType string
}

var (
	retryCh   = make(chan retryTask, 256)
	retryOnce sync.Once
)

func enqueueRetry(t retryTask) {
	retryOnce.Do(startRetryWorker)
	select {
	case retryCh <- t:
	default:
		log.Printf("[storage] 重试队列已满，放弃 path=%s", t.publicPath)
	}
}

func startRetryWorker() {
	go func() {
		for t := range retryCh {
			go retryUpload(t)
		}
	}()
}

func retryUpload(t retryTask) {
	waits := []time.Duration{2 * time.Second, 10 * time.Second, 45 * time.Second}
	for i, wait := range waits {
		time.Sleep(wait)
		d := Default()
		if !d.Remote() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		err := putFile(ctx, d, t.localPath, t.publicPath, t.contentType)
		cancel()
		if err == nil {
			log.Printf("[storage] 重试成功 path=%s attempt=%d", t.publicPath, i+1)
			return
		}
		log.Printf("[storage] 重试仍失败 path=%s attempt=%d err=%v", t.publicPath, i+1, err)
	}
}

// writeAtomic 把 r 写到 dst：先写 .part 再 rename。
// 回源中断时不能留下半个文件，否则本地缓存会被判定为「已有」而永远不再下载。
func writeAtomic(dst string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+"-*.part")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// ---------- 本地热缓存清理 ----------
//
// 配了远端存储后，本地 media 目录只是「生成时的工作区 + 热缓存」。
// 不清理的话服务器磁盘会被素材慢慢撑爆（线上 data/media 就是这么涨起来的）。
//
// 安全边界（宁可少删，不能删错）：
//   - 只删顶层、扩展名在白名单、且 mtime 超过 retention 的文件；
//   - 删之前先 HEAD 远端，对象不存在就保留（上传失败的文件还在重试队列里）；
//   - 渲染/识别用的临时子目录（render-*、asr-*）整体过期才整目录删。

var mediaExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".svg": true,
	".mp4": true, ".mp3": true, ".wav": true, ".m4a": true, ".aac": true, ".srt": true,
}

// StartLocalSweeper 启动后台清理。retention<=0 或未启用远端时不启动。
func StartLocalSweeper(dir string, retention, interval time.Duration) {
	if dir == "" || retention <= 0 {
		log.Printf("[storage] 本地媒体清理已关闭（retention=%s，0 表示不清理）", retention)
		return
	}
	if !Default().Remote() {
		log.Printf("[storage] 本地媒体清理未启用：当前是本地存储，删了就等于丢文件")
		return
	}
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	log.Printf("[storage] 本地媒体清理已启动：超过 %s 且已同步到云端的本地文件会被删除", retention)
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			SweepLocalMedia(dir, retention)
			<-t.C
		}
	}()
}

// SweepLocalMedia 扫描一遍并删除「已同步且过期」的本地文件，返回删除数量。
func SweepLocalMedia(dir string, retention time.Duration) int {
	d := Default()
	if !d.Remote() || retention <= 0 {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-retention)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	removed := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if info.IsDir() {
			if isScratchDir(e.Name()) && info.ModTime().Before(cutoff) {
				if os.RemoveAll(full) == nil {
					removed++
				}
			}
			continue
		}
		if !mediaExts[strings.ToLower(filepath.Ext(e.Name()))] || !info.ModTime().Before(cutoff) {
			continue
		}
		// 云端确认存在才删：上传失败/未上传的文件必须留着。
		ok, err := d.Exists(ctx, e.Name())
		if err != nil || !ok {
			continue
		}
		if os.Remove(full) == nil {
			removed++
		}
	}
	if removed > 0 {
		log.Printf("[storage] 本地热缓存清理 %d 项（retention=%s）", removed, retention)
	}
	return removed
}

// isScratchDir 渲染/识别留下的中间目录前缀。
func isScratchDir(name string) bool {
	for _, p := range []string{"render-", "asr-", "tmp-"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ---------- 历史素材补传 ----------
//
// 清理只删「云端确认存在」的文件，所以早年纯本地跑出来的素材永远不会被清掉，
// 服务器磁盘照样只增不减。这里在启用云端存储后把本地存量补传一遍：
// 传成功的，下一轮清理自然会把本地副本删掉，磁盘就慢慢降下来了。

// StartLocalBackfill 后台补传本地存量素材。远端未启用时直接返回。
func StartLocalBackfill(dir string, interval time.Duration) {
	if dir == "" || !Default().Remote() {
		return
	}
	if interval <= 0 {
		interval = 30 * time.Minute
	}
	log.Printf("[storage] 本地存量素材补传已启动（间隔 %s，串行、失败不重试）", interval)
	go func() {
		for {
			if n := BackfillLocalMedia(dir, 0); n > 0 {
				log.Printf("[storage] 存量补传完成，本轮上传 %d 个文件", n)
			}
			time.Sleep(interval)
		}
	}()
}

// BackfillLocalMedia 扫描本地素材，把云端缺失的补传上去，返回上传数量。
// limit<=0 表示不限量。
func BackfillLocalMedia(dir string, limit int) int {
	d := Default()
	if !d.Remote() {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	uploaded := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !mediaExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		if ok, err := d.Exists(ctx, name); err != nil || ok {
			continue // 云端已有（或探测失败）就跳过，绝不重复占带宽
		}
		if err := putFile(ctx, d, filepath.Join(dir, name), mediaPrefix+name, MimeByExt(filepath.Ext(name))); err != nil {
			log.Printf("[storage] 存量补传失败 file=%s err=%v", name, err)
			continue
		}
		uploaded++
		if limit > 0 && uploaded >= limit {
			break
		}
		time.Sleep(50 * time.Millisecond) // 串行限速，别把服务器出网打满
	}
	return uploaded
}
