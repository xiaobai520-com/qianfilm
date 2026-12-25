package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

const (
	MiniMediaReviewPath = "/miniapp/content-review/media/"
	miniMediaMaxBytes   = 10 << 20
	miniMediaWindow     = 35 * time.Minute
)

var miniReviewTokenPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var miniTracePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type pendingMiniMedia struct {
	err *apperr.AppError
	id  string
}

func (p *pendingMiniMedia) Error() string { return p.err.Error() }
func (p *pendingMiniMedia) Unwrap() error { return p.err }

func miniMediaPending(id string) error {
	return &pendingMiniMedia{id: id, err: apperr.WithCode(http.StatusConflict, "MINI_MEDIA_REVIEW_PENDING", "素材正在进行微信安全检测，请稍后用同一素材重试")}
}

func miniMediaRejected() error {
	return apperr.WithCode(http.StatusUnprocessableEntity, "MINI_MEDIA_REVIEW_REJECTED", "素材未通过微信内容安全检测，请更换后重试")
}

func miniAuditExtension(extension string, mediaType int) string {
	switch mediaType {
	case miniImageReview:
		switch extension {
		case "png", "jpg", "jpeg", "bmp", "gif":
			return extension
		case "webp":
			return "jpg"
		}
	case miniAudioReview:
		switch extension {
		case "mp3", "wav", "aac", "ac3", "wma", "flac", "opus":
			return extension
		case "m4a":
			return "aac"
		}
	}
	return ""
}

func (m *MiniContentSafety) image(ctx context.Context, subject *miniContentSubject, scene int, ref string) error {
	if subject == nil || ref == "" {
		return nil
	}
	key := repo.MediaKey(ref)
	if err := repo.RequireMedia(m.db.WithContext(ctx), subject.userID, key); err != nil {
		return err
	}
	path, err := storage.LocalizeFile(ctx, m.mediaDir, key)
	if err != nil {
		return apperr.New("无法读取待审核的图片，请重新上传")
	}
	file, err := os.Open(path)
	if err != nil {
		return apperr.New("无法读取待审核的图片，请重新上传")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, miniMediaMaxBytes+1))
	if err != nil {
		return miniSafetyUnavailable()
	}
	return m.media(ctx, subject, scene, miniImageReview, strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."), data)
}

// media does not return success until the signed callback has accepted this
// exact content, user and scene. Retries reuse the pending check or verdict.
func (m *MiniContentSafety) media(ctx context.Context, subject *miniContentSubject, scene, mediaType int, extension string, data []byte) error {
	if subject == nil {
		return nil
	}
	if len(data) == 0 || len(data) > miniMediaMaxBytes {
		return apperr.New("微信安全检测仅支持不超过 10 MB 的图片或音频")
	}
	auditExtension := miniAuditExtension(extension, mediaType)
	if auditExtension == "" {
		return apperr.New("素材格式不支持微信安全检测")
	}
	contentHash := sha256.Sum256(data)
	key := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%s/%d/%d/%x", m.client.appID, subject.userID, subject.openID, scene, mediaType, contentHash)))
	now := time.Now()
	next := model.WechatMediaReview{ID: hex.EncodeToString(key[:]), AppID: m.client.appID, Token: newID(),
		Extension: auditExtension, ExpiresAt: now.Add(miniMediaWindow)}
	old, start, err := m.claimMediaReview(ctx, next, now)
	if err != nil {
		return miniSafetyUnavailable()
	}
	if !start {
		return m.mediaResult(ctx, old)
	}
	m.removeAuditCopy(old)
	if err := m.prepareAuditCopy(ctx, next, extension, data); err != nil {
		m.abandonMediaReview(ctx, next)
		return err
	}
	mediaURL := m.origin + apipath.Join(MiniMediaReviewPath+next.Token+"."+next.Extension)
	reply, err := m.check(ctx, "/wxa/media_check_async", map[string]any{
		"openid": subject.openID, "version": 2, "scene": scene, "media_type": mediaType, "media_url": mediaURL,
	})
	if err != nil || !miniTracePattern.MatchString(reply.TraceID) {
		m.abandonMediaReview(ctx, next)
		if err != nil {
			return err
		}
		return miniSafetyUnavailable()
	}
	updated := m.db.WithContext(ctx).Model(&model.WechatMediaReview{}).
		Where("id = ? AND token = ?", next.ID, next.Token).Update("trace_id", reply.TraceID)
	if updated.Error != nil || updated.RowsAffected != 1 {
		return miniSafetyUnavailable()
	}
	next.TraceID = &reply.TraceID
	return m.mediaResult(ctx, next)
}

func (m *MiniContentSafety) claimMediaReview(ctx context.Context, next model.WechatMediaReview, now time.Time) (model.WechatMediaReview, bool, error) {
	db := m.db.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&next).Error; err != nil {
		return model.WechatMediaReview{}, false, err
	}
	var old model.WechatMediaReview
	if err := db.Take(&old, "id = ?", next.ID).Error; err != nil {
		return old, false, err
	}
	if old.Token == next.Token {
		return model.WechatMediaReview{}, true, nil
	}
	if old.ExpiresAt.After(now) {
		return old, false, nil
	}
	// Compare the previous token so concurrent retries can start only one check.
	changed := db.Model(&model.WechatMediaReview{}).Where("id = ? AND token = ?", next.ID, old.Token).
		Updates(map[string]any{"token": next.Token, "trace_id": nil, "extension": next.Extension, "expires_at": next.ExpiresAt})
	if changed.Error == nil && changed.RowsAffected == 0 {
		old = model.WechatMediaReview{ID: next.ID} // Another request won; tell the caller to wait.
	}
	return old, changed.RowsAffected == 1, changed.Error
}

func (m *MiniContentSafety) mediaResult(ctx context.Context, review model.WechatMediaReview) error {
	if review.TraceID == nil {
		return miniMediaPending(review.ID)
	}
	var verdict model.WechatMediaVerdict
	err := m.db.WithContext(ctx).Take(&verdict, "app_id = ? AND trace_id = ? AND expires_at > ?", review.AppID, *review.TraceID, time.Now()).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return miniMediaPending(review.ID)
	}
	if err != nil {
		return miniSafetyUnavailable()
	}
	m.removeAuditCopy(review)
	switch verdict.State {
	case "pass":
		return nil
	case "risky", "review":
		return miniMediaRejected()
	default:
		retryAt := time.Now().Add(10 * time.Second)
		_ = m.db.WithContext(ctx).Model(&model.WechatMediaReview{}).
			Where("id = ? AND token = ? AND expires_at > ?", review.ID, review.Token, retryAt).
			Update("expires_at", retryAt).Error
		return miniSafetyUnavailable()
	}
}

// Give audio uploads a short window to finish review on the same request, so
// a recording can be saved without selecting the original file again. A slow
// callback still leaves the check in the database for an idempotent retry.
func (m *MiniContentSafety) waitForAudioReview(ctx context.Context, err error) error {
	var pending *pendingMiniMedia
	if !errors.As(err, &pending) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return pending
		case <-ticker.C:
			var review model.WechatMediaReview
			if m.db.WithContext(ctx).Take(&review, "id = ? AND expires_at > ?", pending.id, time.Now()).Error != nil {
				return pending
			}
			result := m.mediaResult(ctx, review)
			if !errors.As(result, &pending) {
				return result
			}
		}
	}
}

func (m *MiniContentSafety) auditPath(review model.WechatMediaReview) string {
	return filepath.Join(m.auditDir, review.Token+"."+review.Extension)
}

func (m *MiniContentSafety) removeAuditCopy(review model.WechatMediaReview) {
	if !miniReviewTokenPattern.MatchString(review.Token) || review.Extension == "" {
		return
	}
	if miniAuditExtension(review.Extension, miniImageReview) == review.Extension || miniAuditExtension(review.Extension, miniAudioReview) == review.Extension {
		_ = os.Remove(m.auditPath(review))
	}
	switch review.Extension {
	case "jpg":
		_ = os.Remove(filepath.Join(m.auditDir, review.Token+"-source.webp"))
	case "aac":
		_ = os.Remove(filepath.Join(m.auditDir, review.Token+"-source.m4a"))
	}
}

func (m *MiniContentSafety) abandonMediaReview(ctx context.Context, review model.WechatMediaReview) {
	m.removeAuditCopy(review)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = m.db.WithContext(ctx).Model(&model.WechatMediaReview{}).
		Where("id = ? AND token = ?", review.ID, review.Token).Update("expires_at", time.Now()).Error
}

func (m *MiniContentSafety) prepareAuditCopy(ctx context.Context, review model.WechatMediaReview, extension string, data []byte) error {
	path := m.auditPath(review)
	if review.Extension == extension {
		if err := os.WriteFile(path, data, 0600); err != nil {
			return miniSafetyUnavailable()
		}
		return nil
	}
	// WeChat doesn't accept WebP or the M4A container. Convert only the audit
	// copy; the original file is returned to the user after approval.
	source := filepath.Join(m.auditDir, review.Token+"-source."+extension)
	if err := os.WriteFile(source, data, 0600); err != nil {
		return miniSafetyUnavailable()
	}
	defer os.Remove(source)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := []string{"-nostdin", "-v", "error", "-y", "-i", source}
	if review.Extension == "jpg" {
		args = append(args, "-frames:v", "1", "-update", "1")
	} else {
		args = append(args, "-vn", "-map", "0:a:0", "-c:a", "aac", "-b:a", "96k")
	}
	if err := exec.CommandContext(ctx, m.ffmpeg, append(args, path)...).Run(); err != nil {
		return apperr.New("无法转换待审核的素材，请更换格式后重试")
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 || info.Size() > miniMediaMaxBytes {
		return apperr.New("待审核的素材超出微信检测的 10 MB 限制")
	}
	return nil
}

// AuditMedia exposes one temporary copy to WeChat by an unguessable, expiring
// URL, without exposing the original private file or accepting arbitrary URLs.
func (m *MiniContentSafety) AuditMedia(c *gin.Context) {
	fileName := c.Param("file")
	token, extension, ok := strings.Cut(fileName, ".")
	var review model.WechatMediaReview
	if !ok || !miniReviewTokenPattern.MatchString(token) ||
		m.db.WithContext(c.Request.Context()).Take(&review, "token = ? AND extension = ? AND expires_at > ?", token, extension, time.Now()).Error != nil {
		c.Status(http.StatusNotFound)
		return
	}
	file, err := os.Open(m.auditPath(review))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > miniMediaMaxBytes {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", storage.MimeByExt("."+review.Extension))
	http.ServeContent(c.Writer, c.Request, fileName, info.ModTime(), file)
}

func (m *MiniContentSafety) Cleanup(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		var expired []model.WechatMediaReview
		now := time.Now()
		db := m.db.WithContext(ctx)
		if db.Where("expires_at <= ?", now).Limit(500).Find(&expired).Error == nil {
			for _, row := range expired {
				if db.Where("id = ? AND token = ? AND expires_at <= ?", row.ID, row.Token, now).Delete(&model.WechatMediaReview{}).RowsAffected > 0 {
					m.removeAuditCopy(row)
				}
			}
		}
		db.Where("expires_at <= ?", now).Delete(&model.WechatMediaVerdict{})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
