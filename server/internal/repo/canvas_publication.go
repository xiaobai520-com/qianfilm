package repo

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

// ValidateCanvasPublicationMedia allows the author's assets and enabled
// reusable templates. A preview of someone else's gallery work does not grant
// the right to redistribute its media in an editable canvas.
func ValidateCanvasPublicationMedia(tx *gorm.DB, ownerID string, snapshot *domain.Project) error {
	for key := range mediaReferences(snapshot) {
		owns, err := OwnsMedia(tx, ownerID, key)
		if err != nil {
			return err
		}
		if owns {
			continue
		}
		var templates int64
		refs := []string{key, storage.PublicURL(key)}
		if err := tx.Model(&model.CanvasTemplate{}).Where("enabled = ? AND (image IN ? OR cover IN ?)", true, refs, refs).Count(&templates).Error; err != nil {
			return err
		}
		if templates == 0 {
			return apperr.New("画布含有无法公开的素材，请更换或重新上传后再试")
		}
	}
	return nil
}

// WithdrawIncompleteCanvasPublications preserves older snapshots and existing
// copies while requiring both attachments before a work can go public again.
func WithdrawIncompleteCanvasPublications(db *gorm.DB) error {
	return db.Model(&model.GalleryWork{}).Where("canvas_node_count > 0 AND visibility = ?", "public").
		Where("(COALESCE(cover, '') = '' OR COALESCE(video, '') = '')").UpdateColumn("visibility", "private").Error
}

func (r *ProjectRepo) CopyPublishedCanvas(ctx context.Context, ownerID, workID string) (*domain.Project, error) {
	return r.create(r.db.WithContext(ctx), ownerID, "canvas", func(tx *gorm.DB) (*domain.Project, error) {
		var work model.GalleryWork
		err := tx.Clauses(lockingUpdate).Select("id", "canvas_snapshot").
			Where("id = ? AND visibility = ? AND canvas_node_count > 0 AND cover <> '' AND video <> ''", workID, "public").Take(&work).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.NotFound("可复制的画布不存在或已取消公开")
		}
		if err != nil {
			return nil, err
		}
		var p domain.Project
		if err := json.Unmarshal([]byte(work.CanvasSnapshot), &p); err != nil {
			return nil, err
		}
		if p.CreationMode != "canvas" || p.Canvas == nil || len(p.Canvas.Nodes) == 0 {
			return nil, apperr.NotFound("可复制的画布不存在或已取消公开")
		}
		p.ID = provider.NewID()
		title := []rune(p.Title)
		p.Title = string(title[:min(len(title), 74)]) + " · 副本"
		p.CreatedAt = time.Now()
		p.UpdatedAt = p.CreatedAt
		p.Archived = false
		for i := range p.Episodes {
			p.Episodes[i].ID = provider.NewID()
		}
		resetDirectorSceneIDs(p.Canvas.Nodes)

		// The grants and the new project commit together, under the same lock
		// that protects the publication from cancellation or replacement.
		refs := mediaReferences(&p)
		names := make([]string, 0, len(refs))
		for key := range refs {
			names = append(names, path.Base(key))
		}
		slices.Sort(names)
		if len(names) > 0 {
			grants := make([]model.CanvasMediaGrant, 0, len(names))
			for _, name := range names {
				grants = append(grants, model.CanvasMediaGrant{UserID: ownerID, Name: name})
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&grants, 100).Error; err != nil {
				return nil, err
			}
		}
		return &p, nil
	})
}

// The director's scene draft lives in localStorage; keep the copied node
// separate from the author's draft even on a shared browser.
func resetDirectorSceneIDs(nodes []domain.CanvasNode) {
	for _, node := range nodes {
		if node.Data["tn"] == "remote-director3dNode" {
			node.Data["directorSceneId"] = provider.NewID()
		}
		if node.Subflow != nil {
			resetDirectorSceneIDs(node.Subflow.Nodes)
		}
	}
}
