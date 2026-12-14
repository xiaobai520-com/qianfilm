package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// cosDriver 腾讯云 COS（XML API，q-sign-algorithm=sha1 签名）。
//
// 为什么单独写一个驱动：阿里云 OSS 用 `OSS AccessKeyId:签名` 的 v1 头，
// COS 用 `q-sign-algorithm=sha1&q-ak=...&q-signature=...` 的查询串式签名，
// 两者请求头完全不同，混用会 403。COS 的 bucket 也带 APPID 后缀
// （qianying-1492321433），virtual-hosted 域名是 <bucket>.cos.<region>.myqcloud.com。
type cosDriver struct {
	bucket     string
	endpoint   string // cos.ap-guangzhou.myqcloud.com
	secretID   string
	secretKey  string
	publicBase string
	prefix     string
	scheme     string
	client     *http.Client
}

func newCOS(cfg Config, prefix string) (*cosDriver, error) {
	// 先剥协议再校验：endpoint 允许写成 https://cos.ap-guangzhou.myqcloud.com，
	// 若先判「不能包含 /」会把这种写法误判成带了路径。
	endpoint := strings.TrimSpace(cfg.Endpoint)
	scheme := "https"
	if strings.HasPrefix(endpoint, "http://") {
		scheme = "http"
		endpoint = strings.TrimPrefix(endpoint, "http://")
	}
	endpoint = strings.TrimSuffix(strings.TrimPrefix(endpoint, "https://"), "/")
	if strings.Contains(cfg.Bucket, "/") || strings.Contains(endpoint, "/") || endpoint == "" {
		return nil, fmt.Errorf("COS 配置不合法：bucket/endpoint 不能包含路径")
	}
	d := &cosDriver{
		bucket:     cfg.Bucket,
		endpoint:   endpoint,
		secretID:   cfg.AccessKeyID,
		secretKey:  cfg.AccessKeySecret,
		publicBase: strings.TrimSuffix(cfg.PublicBase, "/"),
		prefix:     strings.Trim(prefix, "/"),
		scheme:     scheme,
		client:     &http.Client{Timeout: 60 * time.Second},
	}
	return d, nil
}

func (d *cosDriver) Name() string { return "cos" }
func (d *cosDriver) Remote() bool { return true }

func (d *cosDriver) objectName(key string) string {
	key = strings.TrimPrefix(key, "/")
	if d.prefix == "" {
		return key
	}
	return path.Join(d.prefix, key)
}

// URL 对外访问地址（可走 CDN / 自定义域名）。
func (d *cosDriver) URL(key string) string {
	name := escapeObjectName(d.objectName(key))
	if d.publicBase != "" {
		return d.publicBase + "/" + name
	}
	return d.apiURL(name)
}

// apiURL COS 的 virtual-hosted 地址，上传/删除/直读都走这里。
func (d *cosDriver) apiURL(name string) string {
	return fmt.Sprintf("%s://%s.%s/%s", d.scheme, d.bucket, d.endpoint, name)
}

func (d *cosDriver) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, d.apiURL(escapeObjectName(name)), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	d.sign(req, "/"+escapeObjectName(name))
	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("COS 上传失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("COS 上传失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (d *cosDriver) Delete(ctx context.Context, key string) error {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, d.apiURL(escapeObjectName(name)), nil)
	if err != nil {
		return err
	}
	d.sign(req, "/"+escapeObjectName(name))
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("COS 删除失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// Fetch 下载对象到本地文件。先写 .part 再 rename，避免中断留下半个文件
// 被 LocalizeFile 当成「本地已有」。
func (d *cosDriver) Fetch(ctx context.Context, key, dst string) error {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.apiURL(escapeObjectName(name)), nil)
	if err != nil {
		return err
	}
	d.sign(req, "/"+escapeObjectName(name))
	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("COS 下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return os.ErrNotExist
	}
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("COS 下载失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return writeAtomic(dst, resp.Body)
}

// Exists HEAD 探测对象是否存在（本地热缓存清理的前置条件）。
func (d *cosDriver) Exists(ctx context.Context, key string) (bool, error) {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, d.apiURL(escapeObjectName(name)), nil)
	if err != nil {
		return false, err
	}
	d.sign(req, "/"+escapeObjectName(name))
	resp, err := d.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode/100 == 2:
		return true, nil
	default:
		return false, fmt.Errorf("COS HEAD 失败: HTTP %d", resp.StatusCode)
	}
}

// sign 写入 COS 签名头。规范见 COS「请求签名」文档：//
//	SignKey     = HMAC-SHA1(SecretKey, KeyTime)
//	HttpString  = method \n pathname \n urlparam-string \n header-string \n
//	StringToSign= "sha1" \n KeyTime \n SHA1(HttpString) \n
//	Signature   = HMAC-SHA1(SignKey, StringToSign)
//
// 注意 HttpString 只有四段：方法、路径、URL 参数串、请求头串。
// **没有**单独的 header-list 行 —— 曾经的 bug 就在这儿：多拼了一行
// `content-type;host`，导致 SHA1 与 COS 算的永远不一致，稳定 403
// SignatureDoesNotMatch（而 header-list 只出现在 Authorization 字段里）。
//
// 只签 host 与 content-type 两个头：签得越少，越不容易因为代理改写
// content-length（PUT 分块上传时的常见坑）导致 403。
func (d *cosDriver) sign(req *http.Request, pathname string) {
	now := time.Now().Unix()
	signTime := fmt.Sprintf("%d;%d", now, now+3600)

	headerList, headerString := cosCanonicalHeaders(req)

	httpString := strings.ToLower(req.Method) + "\n" +
		pathname + "\n" +
		"" + "\n" +
		headerString + "\n"

	signKey := hmacSHA1Hex(d.secretKey, signTime)
	toSign := "sha1\n" + signTime + "\n" + sha1Hex(httpString) + "\n"
	signature := hmacSHA1Hex(signKey, toSign)

	req.Header.Set("Authorization", strings.Join([]string{
		"q-sign-algorithm=sha1",
		"q-ak=" + d.secretID,
		"q-sign-time=" + signTime,
		"q-key-time=" + signTime,
		"q-header-list=" + headerList,
		"q-url-param-list=",
		"q-signature=" + signature,
	}, "&"))
}

// cosCanonicalHeaders 生成 header-list（小写键，按字典序，";" 连接）
// 与 header-string（key=urlencode(value)，"&" 连接）。
func cosCanonicalHeaders(req *http.Request) (string, string) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	pairs := map[string]string{"host": host}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		pairs["content-type"] = ct
	}
	keys := make([]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+cosEncode(pairs[k]))
	}
	return strings.Join(keys, ";"), strings.Join(parts, "&")
}

func hmacSHA1Hex(key, data string) string {
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write([]byte(data))
	return hex.EncodeToString(mac.Sum(nil))
}

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// cosEncode RFC3986 编码：保留 A-Za-z0-9-_.~，其余按 %XX 大写。
// 不能直接用 url.QueryEscape —— 它把空格编成 "+"，COS 会判定签名不符。
func cosEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
