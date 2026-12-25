package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/jobtrace"
	"qianfilm/internal/storage"
)

// Sand's native API accepts HTTPS URLs or Sand assets, never a local path or a
// data URL. The Ark endpoint also accepts inline images. Both can use assets.
func prepareSandMedia(ctx context.Context, client *http.Client, cfg *Config, body map[string]any, mediaDir string) error {
	origin := officialSandOrigin(cfg.VideoBase)
	_, ark := body["content"]
	mediaBase := storage.MediaBase()
	resolved := make(map[string]string)
	for _, slot := range bodyImageSlots(body) {
		ref := slot.get()
		// The canvas can return our stored audio as a CDN URL after saving or
		// reopening a node. Use the same Sand asset upload as for a /media key.
		managedAudio := origin != nil && slot.audio && mediaBase != "" && strings.HasPrefix(ref, mediaBase+"/")
		if !managedAudio && (validSandMediaURL(ref) || ark && strings.HasPrefix(ref, "data:image/")) {
			continue
		}
		key := strings.SplitN(storage.Canonical(ref), "?", 2)[0]
		if _, err := MediaPath(key, mediaDir); err != nil {
			return apperr.Conflict(slot.name + " 需要已保存的素材、公开 HTTPS 直链或 Sand 素材 ID")
		}
		if value := resolved[key]; value != "" {
			slot.set(value)
			continue
		}
		remote := storage.RemoteURL(key)
		// Prefer the documented upload for locally saved audio so a CDN URL
		// with a missing or private object cannot silently replace the sample.
		if (origin == nil || !slot.audio) && validSandMediaURL(remote) {
			resolved[key] = remote
			slot.set(remote)
			continue
		}
		if origin == nil {
			return apperr.Conflict(slot.name + " 所在的 Sand 通道需要可直接下载的公网 HTTPS 素材地址")
		}
		asset, err := uploadSandAsset(ctx, client, origin.String()+"/v1/assets", cfg.VideoKey, mediaDir, key, slot)
		if err != nil {
			return fmt.Errorf("Sand 参考素材 %s：%w", slot.name, err)
		}
		resolved[key] = asset
		slot.set(asset)
	}
	return nil
}

func validSandMediaURL(ref string) bool {
	if id, ok := strings.CutPrefix(ref, "asset://"); ok {
		number, err := strconv.ParseInt(id, 10, 64)
		return err == nil && number > 0 && strconv.FormatInt(number, 10) == id
	}
	return len(ref) <= 8192 && publicHTTPSLink(ref)
}

func uploadSandAsset(ctx context.Context, client *http.Client, endpoint, token, mediaDir, key string, slot bodyImageSlot) (string, error) {
	if client == nil {
		client = HTTPClient
	}
	path, err := storage.LocalizeFile(ctx, mediaDir, key)
	if err != nil {
		return "", apperr.Conflict("素材文件无法读取，请重新上传")
	}
	limit := int64(29_999_999)
	formats := []string{".jpg", ".jpeg", ".png", ".webp", ".bmp", ".tif", ".tiff", ".gif", ".heic", ".heif"}
	switch {
	case slot.audio:
		limit, formats = 15_000_000, []string{".wav", ".mp3"}
	case slot.video:
		limit, formats = 200_000_000, []string{".mp4", ".mov"}
	}
	if !containsStr(formats, strings.ToLower(filepath.Ext(path))) {
		return "", apperr.Conflict("Sand 素材格式不支持，可用：" + strings.Join(formats, "、"))
	}
	file, err := os.Open(path)
	if err != nil {
		return "", apperr.Conflict("素材文件无法读取，请重新上传")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return "", apperr.Conflict("素材为空或超出 Sand 单文件大小上限")
	}

	var envelope bytes.Buffer
	writer := multipart.NewWriter(&envelope)
	if _, err := writer.CreateFormFile("file", filepath.Base(path)); err != nil {
		return "", err
	}
	start := envelope.Len()
	if err := writer.Close(); err != nil {
		return "", err
	}
	data := envelope.Bytes()
	upload := io.MultiReader(bytes.NewReader(data[:start]), io.LimitReader(file, info.Size()), bytes.NewReader(data[start:]))
	uploadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(uploadCtx, http.MethodPost, endpoint, upload)
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(len(data)) + info.Size()
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	transport := *client
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := jobtrace.Do(&transport, req, map[string]any{"file": filepath.Base(path), "bytes": info.Size()}, token)
	if err != nil {
		return "", apperr.WithStatus(502, "Sand 素材上传失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", providerStatusError(resp)
	}
	var result struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil || result.ID <= 0 {
		return "", apperr.WithStatus(502, "Sand 未返回有效的素材 ID")
	}
	return "asset://" + strconv.FormatInt(result.ID, 10), nil
}
