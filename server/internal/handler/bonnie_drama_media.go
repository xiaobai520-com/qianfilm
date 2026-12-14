package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

func dramaRefAssetID(runID, refID string) string {
	sum := sha256.Sum256([]byte(runID + "\x00" + refID))
	return "bref" + hex.EncodeToString(sum[:8])
}

func (h *BonnieDramaHandler) importDramaReferences(ctx context.Context, run *dramaRunRow, user *model.User,
	req *DramaRequest, project *domain.Project) (*domain.Project, error) {
	if len(req.References) == 0 {
		return project, nil
	}
	if err := h.setStage(run, dramaStageImportingRefs, 5); err != nil {
		return nil, err
	}
	type prepared struct {
		ref     DramaReference
		assetID string
		image   string
		audio   string
	}
	var items []prepared
	for _, ref := range req.References {
		assetID := dramaRefAssetID(run.ID, ref.RefID)
		if existing, ok := findDramaAsset(project, assetID); ok && existing.Image != "" &&
			(ref.AudioRef.UploadID == "" && ref.AudioRef.URL == "" || existing.Audio != "") {
			continue
		}
		image, err := h.resolveDramaMedia(ctx, user.ID, ref.MediaRef, "image")
		if err != nil {
			return nil, err
		}
		audio := ""
		if ref.AudioRef.UploadID != "" || ref.AudioRef.URL != "" {
			audio, err = h.resolveDramaMedia(ctx, user.ID, ref.AudioRef, "audio")
			if err != nil {
				return nil, err
			}
		}
		items = append(items, prepared{ref: ref, assetID: assetID, image: image, audio: audio})
	}
	if len(items) == 0 {
		return project, nil
	}
	updated, err := h.updateProject(run, func(p *domain.Project) error {
		for _, item := range items {
			existing, ok := findDramaAsset(p, item.assetID)
			context := "bonnie_ref:" + item.ref.RefID
			if item.ref.AlwaysInclude {
				context += ";always"
			}
			if ok {
				existing.Image = item.image
				existing.ImageLayout = item.ref.ImageLayout
				existing.Description = item.ref.Description
				existing.VisualDescription = item.ref.VisualPrompt
				existing.Source = "bonnie_reference"
				existing.UsageContext = context
				if item.audio != "" {
					existing.Audio = item.audio
					existing.AudioName = item.ref.Name + " 参考音频"
				}
				for i := range p.Assets {
					if p.Assets[i].ID == item.assetID {
						p.Assets[i] = existing
					}
				}
				continue
			}
			p.Assets = append(p.Assets, domain.Asset{
				ID: item.assetID, Kind: item.ref.Kind, Name: item.ref.Name,
				Description: item.ref.Description, VisualDescription: item.ref.VisualPrompt,
				UsageContext: context,
				Image:        item.image, ImageLayout: item.ref.ImageLayout,
				Audio: item.audio, AudioName: item.ref.Name + " 参考音频",
				Source: "bonnie_reference", Versions: []domain.MediaRef{},
				CreatedAt: time.Now(),
			})
		}
		h.mergeDramaReferenceAssets(req, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		data := map[string]any{
			"refId": item.ref.RefID, "assetId": item.assetID,
			"assetKind": item.ref.Kind, "image": item.image,
		}
		if item.audio != "" {
			data["audio"] = item.audio
		}
		h.emit(run.ID, "reference.imported", dramaStageImportingRefs, 0, run.PlannedEpisodes, 7,
			item.ref.Name, data)
	}
	return updated, nil
}

func (h *BonnieDramaHandler) resolveDramaMedia(ctx context.Context, ownerID string, ref DramaMediaRef, kind string) (string, error) {
	label := "参考图"
	if kind == "audio" {
		label = "参考音频"
	}
	if ref.UploadID != "" {
		row, err := loadDramaUpload(h.db, ref.UploadID, ownerID)
		if err != nil {
			return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_NOT_FOUND", "mediaRef.uploadId", label+"上传记录不存在")
		}
		if time.Now().After(row.ExpiresAt) {
			return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_EXPIRED", "mediaRef.uploadId", label+"上传记录已过期")
		}
		if strings.TrimSpace(row.URL) == "" {
			return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.uploadId", label+"文件不可读")
		}
		if _, err := providerMediaFile(row.URL, h.mediaDir); err != nil {
			return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.uploadId", label+"文件不可读")
		}
		return row.URL, nil
	}
	if ref.URL == "" {
		return "", dramaBadRequest("DRAMA_REFERENCE_METADATA_REQUIRED", "mediaRef", label+"缺少上传凭证或 URL")
	}
	if !dramaSafeMediaURL(ref.URL) {
		return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.url", label+" URL 不允许访问内网地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.URL, nil)
	if err != nil {
		return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.url", label+" URL 无效")
	}
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.url", label+"下载失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.url", label+"下载失败")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 20*1024*1024+1))
	if err != nil || len(data) == 0 || len(data) > 20*1024*1024 {
		return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef.url", label+"大小必须在 1 字节到 20 MB 之间")
	}
	return h.saveDramaMedia(ownerID, data, kind)
}

func (h *BonnieDramaHandler) saveDramaMedia(ownerID string, data []byte, kind string) (string, error) {
	ext, err := detectMedia(data, kind)
	if err != nil {
		if kind == "audio" {
			return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef", "参考音频只支持 MP3 或 WAV")
		}
		return "", dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", "mediaRef", "参考图只支持 PNG、JPEG 或 WebP")
	}
	name := mediaUID() + "." + ext
	dst := filepath.Join(h.mediaDir, name)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return "", err
	}
	url := "/media/" + name
	storage.Upload(context.Background(), dst, url, storage.MimeByExt("."+ext))
	if err := h.db.Create(&model.MediaOwnership{
		Name: name, UserID: ownerID, Bytes: int64(len(data)),
	}).Error; err != nil {
		// Ownership bookkeeping is not worth failing the whole run.
		logDrama("记录参考媒体归属失败 %s: %v", name, err)
	}
	return url, nil
}

func (h *BonnieDramaHandler) mergeDramaReferenceAssets(req *DramaRequest, p *domain.Project) {
	if p == nil {
		return
	}
	for _, ref := range req.References {
		asset, ok := dramaReferenceAsset(p, ref)
		if !ok {
			continue
		}
		mentioned := false
		for _, ep := range p.Episodes {
			if dramaTextMentions(ep.Script, ref.Name) {
				mentioned = true
				break
			}
		}
		for i := range p.Episodes {
			ep := &p.Episodes[i]
			if ref.AlwaysInclude || !mentioned || dramaTextMentions(ep.Script, ref.Name) {
				ep.AssetIDs = appendUniqueString(ep.AssetIDs, asset.ID)
			}
		}
	}
}

func dramaReferenceAsset(p *domain.Project, ref DramaReference) (domain.Asset, bool) {
	for _, asset := range p.Assets {
		if asset.Source == "bonnie_reference" && strings.Contains(asset.UsageContext, "bonnie_ref:"+ref.RefID) {
			return asset, true
		}
	}
	for _, asset := range p.Assets {
		if asset.Source == "bonnie_reference" && asset.Kind == ref.Kind &&
			strings.EqualFold(strings.TrimSpace(asset.Name), strings.TrimSpace(ref.Name)) {
			return asset, true
		}
	}
	return domain.Asset{}, false
}

func (h *BonnieDramaHandler) bindDramaShotReferences(p *domain.Project) {
	if p == nil {
		return
	}
	for i := range p.Episodes {
		ep := &p.Episodes[i]
		for j := range ep.Shots {
			shot := &ep.Shots[j]
			refs := append([]string{}, shot.ReferenceAssetIDs...)
			for _, id := range shot.AssetIDs {
				refs = appendUniqueString(refs, id)
			}
			text := shot.Description + "\n" + shot.Dialogue
			for _, id := range ep.AssetIDs {
				asset, ok := findDramaAsset(p, id)
				if !ok || asset.Source != "bonnie_reference" || asset.Image == "" {
					continue
				}
				always := strings.Contains(asset.UsageContext, ";always")
				if always || dramaTextMentions(text, asset.Name) {
					refs = appendUniqueString(refs, id)
				}
			}
			shot.ReferenceAssetIDs = refs
		}
	}
}

func appendUniqueString(list []string, value string) []string {
	if value == "" {
		return list
	}
	for _, v := range list {
		if v == value {
			return list
		}
	}
	return append(list, value)
}

func dramaTextMentions(text, name string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	name = strings.ToLower(strings.TrimSpace(name))
	return name != "" && strings.Contains(text, name)
}

func dramaSafeMediaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return false
		}
	}
	return true
}

func providerMediaFile(url, mediaDir string) (string, error) {
	// provider.MediaFile also handles remote storage caching.
	return provider.MediaFile(url, mediaDir)
}

func logDrama(format string, args ...any) {
	log.Printf("[bonnie-drama] "+format, args...)
}
