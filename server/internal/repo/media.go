package repo

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

// MediaKey also accepts CDN URLs from existing projects and clients.
func MediaKey(ref string) string {
	key, _, _ := strings.Cut(ref, "?")
	key, _, _ = strings.Cut(key, "#")
	key = storage.Canonical(key)
	if _, err := provider.MediaPath(key, ""); err != nil {
		return ""
	}
	return key
}

// TrackMedia records generated outputs at the point they are saved; references
// supplied by clients never create an ownership record.
func TrackMedia(ctx context.Context, db *gorm.DB, ownerID string) context.Context {
	return storage.WithMediaRecorder(ctx, func(path, key string) {
		if ownerID == "" || MediaKey(key) == "" {
			return
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		row := model.MediaOwnership{Name: filepath.Base(key), UserID: ownerID, Bytes: info.Size()}
		if err := db.WithContext(writeCtx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			log.Printf("[media] 记录生成素材归属失败: %v", err)
		}
	})
}

// OwnsMedia uses the upload/output ledger first. Older generated files can
// also be attributed by a server-recorded execution result.
func OwnsMedia(db *gorm.DB, ownerID, ref string) (bool, error) {
	key := MediaKey(ref)
	if key == "" || ownerID == "" {
		return false, nil
	}
	var owner model.MediaOwnership
	result := db.Where("name = ?", filepath.Base(key)).Find(&owner)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected > 0 && owner.UserID == ownerID {
		return true, nil
	}
	var grants int64
	if err := db.Model(&model.CanvasMediaGrant{}).Where("user_id = ? AND name = ?", ownerID, filepath.Base(key)).Count(&grants).Error; err != nil {
		return false, err
	}
	if grants > 0 || result.RowsAffected > 0 {
		return grants > 0, nil
	}
	var found bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM jobs JOIN job_traces ON CAST(job_traces.job_id AS BINARY)=CAST(jobs.id AS BINARY)
		WHERE jobs.owner_id=? AND job_traces.type='execution' AND job_traces.error=''
		AND JSON_SEARCH(IF(JSON_VALID(job_traces.response),job_traces.response,'{}'), 'one', ?, NULL,
		'$.url', '$.image', '$.video', '$.audio', '$.lastFrame', '$.subtitle', '$.shots[*].image', '$.shots[*].video',
		'$.shots[*].lastFrame', '$.shots[*].url', '$.previewUrl', '$.sample.url') IS NOT NULL)`, ownerID, "%"+key).Scan(&found).Error
	if err != nil || found || !strings.HasSuffix(key, ".mp4") {
		return found, err
	}
	// Old delivery exports may have neither a ledger row nor execution traces.
	// Only consult saved episode exports, never arbitrary project references.
	// A ledger row for another owner above is authoritative, and an ambiguous
	// legacy export shared between owners cannot establish ownership.
	err = db.Raw(`SELECT COALESCE(MIN(owner_id) = ? AND MAX(owner_id) = ?, FALSE)
		FROM projects WHERE JSON_SEARCH(IF(JSON_VALID(data),data,'{}'), 'one', ?, NULL,
		'$.episodes[*].export.video', '$.episodes[*].export.url') IS NOT NULL`, ownerID, ownerID, "%"+key).Scan(&found).Error
	return found, err
}

func (r *ProjectRepo) TrackMedia(ctx context.Context, ownerID string) context.Context {
	return TrackMedia(ctx, r.db, ownerID)
}

func (r *ProjectRepo) RequireMedia(ctx context.Context, ownerID, ref string) error {
	return RequireMedia(r.db.WithContext(ctx), ownerID, ref)
}

// RequireMedia checks private ownership, not mere possession of a filename.
func RequireMedia(db *gorm.DB, ownerID, ref string) error {
	allowed, err := OwnsMedia(db, ownerID, ref)
	if err != nil {
		return err
	}
	if !allowed {
		return apperr.NotFound("素材不存在或不属于当前账号")
	}
	return nil
}

// Published gallery media, the publish-time asset snapshot of a work, banners
// and user avatars are explicit read grants. A publication record is itself
// the access decision: old works may predate media_ownership, so requiring an
// extra ownership row would make their covers and videos disappear.
func PublicMedia(db *gorm.DB, ref string) (bool, error) {
	key := MediaKey(ref)
	if key == "" {
		return false, nil
	}
	refs := []string{key, storage.PublicURL(key)}
	var count int64
	if err := db.Model(&model.GalleryWork{}).
		Where("visibility = ? AND (video IN ? OR cover IN ?)", "public", refs, refs).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := db.Model(&model.MiniAppBanner{}).Where("enabled = ? AND image IN ?", true, refs).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := db.Model(&model.CanvasTemplate{}).Where("enabled = ? AND (image IN ? OR cover IN ?)", true, refs, refs).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := db.Model(&model.User{}).Where("avatar IN ?", refs).Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	// Asset images are public only when they belong to a work's publish-time
	// asset snapshot. Deriving this from the whole project would expose every
	// asset image as soon as any one episode is published.
	if err := db.Model(&model.GalleryWork{}).
		Where("visibility = ?", "public").
		Where("JSON_VALID(assets) AND JSON_SEARCH(assets, 'one', ?, NULL, '$.image') IS NOT NULL", "%"+key).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func mediaReferences(value any) map[string]bool {
	data, _ := json.Marshal(value)
	var tree any
	_ = json.Unmarshal(data, &tree)
	refs := map[string]bool{}
	var visit func(any)
	visit = func(value any) {
		switch value := value.(type) {
		case string:
			if key := MediaKey(value); key != "" {
				refs[key] = true
			}
		case []any:
			for _, child := range value {
				visit(child)
			}
		case map[string]any:
			for _, child := range value {
				visit(child)
			}
		}
	}
	visit(tree)
	return refs
}

// Check new references only. Existing projects remain readable while old
// generated-file receipts are migrated or reconciled.
func validateNewMedia(db *gorm.DB, ownerID string, value, previous any) error {
	old := mediaReferences(previous)
	for ref := range mediaReferences(value) {
		if old[ref] {
			continue
		}
		owns, err := OwnsMedia(db, ownerID, ref)
		if err != nil {
			return err
		}
		if !owns {
			public, err := PublicMedia(db, ref)
			if err != nil {
				return err
			}
			if !public {
				return apperr.NotFound("素材不存在或不属于当前账号")
			}
		}
	}
	return nil
}
