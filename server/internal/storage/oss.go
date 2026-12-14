package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

// ossDriver 阿里云 OSS（REST API v1 签名）。
//
// 为什么不用 SDK：这里只需要 Put/Delete/拼接 URL 三个动作，
// 引一个 SDK 会拖进大量依赖，而 v1 签名规范稳定、可单测。
type ossDriver struct {
	bucket     string
	endpoint   string
	accessID   string
	accessKey  string
	publicBase string
	prefix     string
	scheme     string
	client     *http.Client
}

func newOSS(cfg Config, prefix string) (*ossDriver, error) {
	// 先剥协议再校验，允许 endpoint 写成 https://oss-cn-hangzhou.aliyuncs.com
	endpoint := strings.TrimSpace(cfg.Endpoint)
	scheme := "https"
	if strings.HasPrefix(endpoint, "http://") {
		scheme = "http"
		endpoint = strings.TrimPrefix(endpoint, "http://")
	}
	endpoint = strings.TrimSuffix(strings.TrimPrefix(endpoint, "https://"), "/")
	if strings.Contains(cfg.Bucket, "/") || strings.Contains(endpoint, "/") || endpoint == "" {
		return nil, fmt.Errorf("OSS 配置不合法：bucket/endpoint 不能包含路径")
	}
	return &ossDriver{
		bucket:     cfg.Bucket,
		endpoint:   endpoint,
		accessID:   cfg.AccessKeyID,
		accessKey:  cfg.AccessKeySecret,
		publicBase: strings.TrimSuffix(cfg.PublicBase, "/"),
		prefix:     strings.Trim(prefix, "/"),
		scheme:     scheme,
		client:     &http.Client{Timeout: 60 * time.Second},
	}, nil
}

func (d *ossDriver) Name() string { return "oss" }
func (d *ossDriver) Remote() bool { return true }

// objectName 把 "media/abc.png" 映射成带前缀的对象键。
func (d *ossDriver) objectName(key string) string {
	key = strings.TrimPrefix(key, "/")
	if d.prefix == "" {
		return key
	}
	return path.Join(d.prefix, key)
}

// URL 对外访问地址（可走 CDN / 自定义域名）。
func (d *ossDriver) URL(key string) string {
	name := escapeObjectName(d.objectName(key))
	if d.publicBase != "" {
		return d.publicBase + "/" + name
	}
	return d.apiURL(name)
}

// apiURL 直连 OSS 的地址，只有 Put/Delete 用；CDN 域名通常不接受写入。
func (d *ossDriver) apiURL(name string) string {
	return fmt.Sprintf("%s://%s.%s/%s", d.scheme, d.bucket, d.endpoint, name)
}

func (d *ossDriver) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, d.apiURL(escapeObjectName(name)), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	d.sign(req, name, contentType)
	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("OSS 上传失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("OSS 上传失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (d *ossDriver) Delete(ctx context.Context, key string) error {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, d.apiURL(escapeObjectName(name)), nil)
	if err != nil {
		return err
	}
	d.sign(req, name, "")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("OSS 删除失败: HTTP %d", resp.StatusCode)
	}
	return nil
}

// Fetch 下载对象到本地文件（写 .part 再 rename）。
func (d *ossDriver) Fetch(ctx context.Context, key, dst string) error {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.apiURL(escapeObjectName(name)), nil)
	if err != nil {
		return err
	}
	d.sign(req, name, "")
	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("OSS 下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return os.ErrNotExist
	}
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("OSS 下载失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return writeAtomic(dst, resp.Body)
}

// Exists HEAD 探测对象是否存在。
func (d *ossDriver) Exists(ctx context.Context, key string) (bool, error) {
	name := d.objectName(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, d.apiURL(escapeObjectName(name)), nil)
	if err != nil {
		return false, err
	}
	d.sign(req, name, "")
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
		return false, fmt.Errorf("OSS HEAD 失败: HTTP %d", resp.StatusCode)
	}
}

// sign 写入 OSS v1 签名头。
// StringToSign = VERB \n Content-MD5 \n Content-Type \n Date \n CanonicalizedOSSHeaders + CanonicalizedResource
func (d *ossDriver) sign(req *http.Request, objectName, contentType string) {
	date := time.Now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", date)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resource := "/" + d.bucket + "/" + objectName
	sig := ossSignature(d.accessKey, req.Method, req.Header.Get("Content-MD5"), req.Header.Get("Content-Type"), date, resource)
	req.Header.Set("Authorization", "OSS "+d.accessID+":"+sig)
}

// ossSignature 独立出来便于单测：签名算法一旦错，线上就是 403 且很难定位。
func ossSignature(secret, verb, contentMD5, contentType, date, canonicalResource string) string {
	toSign := strings.Join([]string{verb, contentMD5, contentType, date, canonicalResource}, "\n")
	mac := hmac.New(sha1.New, []byte(secret))
	mac.Write([]byte(toSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// escapeObjectName 逐段转义，保留 "/" 分隔符。
func escapeObjectName(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}
