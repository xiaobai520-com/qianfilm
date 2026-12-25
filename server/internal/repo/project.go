package repo

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
)

type ProjectRepo struct {
	db           *gorm.DB
	createPolicy func(ownerID, mode string) (int, error)
}

func NewProjectRepo(db *gorm.DB) *ProjectRepo { return &ProjectRepo{db: db} }

func (r *ProjectRepo) SetCreatePolicy(policy func(ownerID, mode string) (int, error)) {
	r.createPolicy = policy
}

// Get 读取项目并反序列化。原项目 get() 找不到时抛 404「项目不存在」。
func (r *ProjectRepo) Get(id string) (*domain.Project, error) {
	return r.GetOwned(id, "")
}

// GetOwned 带属主校验的读取。ownerID 为空表示不校验（供内部任务使用）。
// 不校验属主就返回数据等于任何人猜到 id 就能读别人的项目，必须由调用方传 ownerID。
func (r *ProjectRepo) GetOwned(id, ownerID string) (*domain.Project, error) {
	q := r.db.Where("id = ?", id)
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	var row model.Project
	err := q.First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 无权访问与不存在统一返回 404，避免通过错误码探测项目是否存在
		return nil, apperr.NotFound("项目不存在")
	}
	if err != nil {
		return nil, err
	}
	var p domain.Project
	if err := json.Unmarshal([]byte(row.Data), &p); err != nil {
		return nil, err
	}
	p.Revision = row.Version
	p.PopulateUsedAssetIDs()
	return &p, nil
}

// GetForUpdate 事务内加行锁读取。
// 原项目 SQLite 的 BEGIN IMMEDIATE 天然串行，MySQL 必须显式 SELECT ... FOR UPDATE，
// 否则并发编辑会互相覆盖。这是迁移中最容易出数据损坏的点。
func (r *ProjectRepo) GetForUpdate(tx *gorm.DB, id string) (*domain.Project, error) {
	return r.GetForUpdateOwned(tx, id, "")
}

func (r *ProjectRepo) GetForUpdateOwned(tx *gorm.DB, id, ownerID string) (*domain.Project, error) {
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"})
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	var row model.Project
	err := q.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.NotFound("项目不存在")
	}
	if err != nil {
		return nil, err
	}
	var p domain.Project
	if err := json.Unmarshal([]byte(row.Data), &p); err != nil {
		return nil, err
	}
	p.Revision = row.Version
	return &p, nil
}

// Save 保存项目并维护 revision。
// 乐观锁语义与原项目一致：客户端带上 revision，不匹配就报 409。
func (r *ProjectRepo) Save(tx *gorm.DB, p *domain.Project, expectRevision int64) error {
	prevRevision := p.Revision
	p.Revision = expectRevision + 1
	p.UpdatedAt = time.Now()

	// 保存前把旧版本写入 revisions，与原项目 preserveFilms 行为对齐
	old, err := r.GetForUpdate(tx, p.ID)
	if err == nil {
		var owner string
		if err := tx.Model(&model.Project{}).Select("owner_id").Where("id = ?", p.ID).Scan(&owner).Error; err != nil {
			return err
		}
		if err := validateNewMedia(tx, owner, p, old); err != nil {
			return err
		}
		oldJSON, _ := json.Marshal(old)
		if err := tx.Create(&model.Revision{
			ProjectID: p.ID,
			Version:   prevRevision,
			Data:      string(oldJSON),
			CreatedAt: time.Now(),
		}).Error; err != nil {
			return err
		}
	}

	data, err := json.Marshal(p)
	if err != nil {
		return err
	}

	result := tx.Model(&model.Project{}).
		Where("id = ? AND version = ?", p.ID, expectRevision).
		Updates(map[string]any{
			"data":       string(data),
			"version":    p.Revision,
			"title":      p.Title,
			"archived":   p.Archived,
			"updated_at": p.UpdatedAt,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return apperr.Conflict("项目已更新，请刷新后再编辑")
	}
	return nil
}

// Update 在事务内执行变更函数，自动处理版本号与行锁。
// 对应原项目 store.mjs 的 update(id, revision, fn)。
func (r *ProjectRepo) Update(id string, expectRevision int64, fn func(*domain.Project) error) (*domain.Project, error) {
	return r.UpdateOwned(id, "", expectRevision, fn)
}

// UpdateOwned 带属主校验的更新。ownerID 为空时退回不校验，仅供内部调用。
func (r *ProjectRepo) UpdateOwned(id, ownerID string, expectRevision int64, fn func(*domain.Project) error) (*domain.Project, error) {
	return r.UpdateOwnedTx(id, ownerID, expectRevision, func(_ *gorm.DB, p *domain.Project) error { return fn(p) })
}

// Merge drafts use their own revisions, so saving them does not invalidate story jobs.
func (r *ProjectRepo) UpdateEpisodeMerge(id, owner string, update func(*domain.Project) (*domain.EpisodeMerge, error)) (*domain.EpisodeMerge, error) {
	var result *domain.EpisodeMerge
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var row model.Project
		if err := tx.Clauses(lockingUpdate).First(&row, "id = ? AND owner_id = ?", id, owner).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.NotFound("项目不存在")
			}
			return err
		}
		var project domain.Project
		if err := json.Unmarshal([]byte(row.Data), &project); err != nil {
			return err
		}
		var err error
		if result, err = update(&project); err != nil {
			return err
		}
		if project.EpisodeMerges[result.ID] == result {
			return nil
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(row.Data), &data); err != nil {
			return err
		}
		if err := validateNewMedia(tx, owner, result.Board, data); err != nil {
			return err
		}
		if project.EpisodeMerges == nil {
			project.EpisodeMerges = make(map[string]*domain.EpisodeMerge)
		}
		project.EpisodeMerges[result.ID] = result
		merges, err := json.Marshal(project.EpisodeMerges)
		if err != nil {
			return err
		}
		data["episodeMerges"] = merges
		encoded, err := json.Marshal(data)
		if err != nil {
			return err
		}
		return tx.Model(&row).UpdateColumn("data", string(encoded)).Error
	})
	return result, err
}

// UpdateOwnedTx lets related records commit with the project edit under the same lock.
func (r *ProjectRepo) UpdateOwnedTx(id, ownerID string, expectRevision int64, fn func(*gorm.DB, *domain.Project) error) (*domain.Project, error) {
	var out *domain.Project
	err := r.db.Transaction(func(tx *gorm.DB) error {
		p, err := r.GetForUpdateOwned(tx, id, ownerID)
		if err != nil {
			return err
		}
		if expectRevision > 0 && p.Revision != expectRevision {
			return apperr.Conflict("项目已更新，请刷新后再编辑")
		}
		if err := fn(tx, p); err != nil {
			return err
		}
		if err := r.Save(tx, p, p.Revision); err != nil {
			return err
		}
		out = p
		return nil
	})
	if err == nil {
		out.PopulateUsedAssetIDs()
	}
	return out, err
}

// List 返回全部项目（原项目 list() 无分页，这里保持兼容但加了排序）。
func (r *ProjectRepo) List(ownerID string) ([]domain.Project, error) {
	var rows []model.Project
	q := r.db.Order("updated_at DESC")
	if ownerID != "" {
		q = q.Where("owner_id = ?", ownerID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]domain.Project, 0, len(rows))
	for _, row := range rows {
		var p domain.Project
		if err := json.Unmarshal([]byte(row.Data), &p); err != nil {
			continue
		}
		p.Revision = row.Version
		out = append(out, p)
	}
	return out, nil
}

// Summary 列表页专用轻量结构，避免把整个项目 JSON 传给前端。
// 原项目是对全量 list() 在前端做过滤，这里下沉到查询层，顺带解决大数据量卡顿。
type Summary struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Style        string `json:"style"`
	Ratio        string `json:"ratio"`
	Duration     int    `json:"duration"`
	CreationMode string `json:"creationMode"`
	// InputMode 卡片第二个标签（原项目 projectCard 的 mode 来自 p.inputMode）
	InputMode    string `json:"inputMode"`
	EpisodeTotal int    `json:"episodeTotal"`
	Archived     bool   `json:"archived"`
	Published    bool   `json:"published"`
	// Revision 供项目中心重命名 / 改封面 / 删除时带乐观锁，避免再拉一次完整项目。
	Revision  int64     `json:"revision"`
	Cover     string    `json:"cover"`
	UpdatedAt time.Time `json:"updatedAt"`
	CreatedAt time.Time `json:"createdAt"`
}

// SummaryQuery 列表页查询条件。
//
// 原实现是「一次查全量 project 行 + 逐行反序列化整段 JSON 再提取摘要」，
// 项目多时既吃带宽又吃内存，前端还要一次性渲染全部卡片。
// 这里把过滤/排序/分页全部下推到 SQL：只反序列化当前页的行。
type SummaryQuery struct {
	OwnerID       string
	Search        string
	ExcludeCanvas bool
	// Archived nil 表示不过滤归档状态（管理端用），true/false 按状态过滤。
	Archived  *bool
	Published *bool
	// Sort updated（默认）| created | title
	Sort string
	// Limit <=0 表示不分页（内部调用方需要完整列表时使用）
	Limit  int
	Offset int
}

// Summaries 返回摘要列表与过滤后的总数。
func (r *ProjectRepo) Summaries(query SummaryQuery) ([]Summary, int64, error) {
	base := r.db.Model(&model.Project{})
	if query.OwnerID != "" {
		base = base.Where("owner_id = ?", query.OwnerID)
	}
	if query.Search != "" {
		base = base.Where("title LIKE ?", "%"+query.Search+"%")
	}
	if query.ExcludeCanvas {
		base = base.Where("COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data,'$.creationMode')), '') <> ?", "canvas")
	}
	if query.Archived != nil {
		base = base.Where("archived = ?", *query.Archived)
	}
	published := r.db.Model(&model.GalleryWork{}).Select("1").
		Where("gallery_works.project_id = projects.id AND gallery_works.owner_id = projects.owner_id AND gallery_works.visibility = ?", "public")
	if query.Published != nil {
		if *query.Published {
			base = base.Where("EXISTS (?)", published)
		} else {
			base = base.Where("NOT EXISTS (?)", published)
		}
	}

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	q := base
	switch query.Sort {
	case "created":
		q = q.Order("created_at DESC, id DESC")
	case "title":
		q = q.Order("title ASC, id DESC")
	default:
		// id 作为次序键：同一时间戳的项目也不会在翻页时重复/漏出。
		q = q.Order("updated_at DESC").Order("id DESC")
	}
	if query.Limit > 0 {
		q = q.Limit(query.Limit).Offset(query.Offset)
	}

	var rows []struct {
		model.Project
		Published bool
	}
	if err := q.Select("projects.*, EXISTS (?) AS published", published).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]Summary, 0, len(rows))
	for _, row := range rows {
		var p domain.Project
		if err := json.Unmarshal([]byte(row.Data), &p); err != nil {
			continue
		}
		s := Summary{
			ID: p.ID, Title: p.Title, Style: p.Style, Ratio: p.Ratio,
			Duration: p.Duration, CreationMode: p.CreationMode, InputMode: p.InputMode,
			EpisodeTotal: p.EpisodeCount, Archived: row.Archived, Published: row.Published, Revision: row.Version,
			UpdatedAt: p.UpdatedAt, CreatedAt: p.CreatedAt,
		}
		if len(p.Episodes) > 0 {
			s.EpisodeTotal = len(p.Episodes)
		}
		// 原项目 projectCard()：const image = p.coverImage || p.assets?.find(a=>a.image)?.image
		// 顺序不能反 —— 先取项目封面/资产图（角色定妆照），取不到才退回首集首个有图的镜头。
		s.Cover = p.CoverImage
		if s.Cover == "" {
			for _, a := range p.Assets {
				if a.Image != "" {
					s.Cover = a.Image
					break
				}
			}
		}
		if s.Cover == "" {
			for _, e := range p.Episodes {
				for _, shot := range e.Shots {
					if shot.Image != "" {
						s.Cover = shot.Image
						break
					}
				}
				if s.Cover != "" {
					break
				}
			}
		}
		out = append(out, s)
	}
	return out, total, nil
}

// History 版本历史，对应原 history(id)。
func (r *ProjectRepo) History(id string) ([]map[string]any, error) {
	var rows []model.Revision
	if err := r.db.Where("project_id = ?", id).
		Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{"version": row.Version, "createdAt": row.CreatedAt})
	}
	return out, nil
}

// Restore 回滚到指定版本，版本号继续递增而不回退。
// 不校验属主，仅供内部/管理端使用。外部 HTTP 请求必须用 RestoreOwned。
func (r *ProjectRepo) Restore(id string, version, currentRevision int64) (*domain.Project, error) {
	return r.RestoreOwned(id, "", version, currentRevision)
}

// RestoreOwned 带属主校验的回滚。ownerID 为空时不校验（供内部调用）。
func (r *ProjectRepo) RestoreOwned(id, ownerID string, version, currentRevision int64) (*domain.Project, error) {
	var rev model.Revision
	err := r.db.Where("project_id = ? AND version = ?", id, version).
		Order("id DESC").First(&rev).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.NotFound("版本不存在")
	}
	if err != nil {
		return nil, err
	}
	return r.UpdateOwned(id, ownerID, currentRevision, func(p *domain.Project) error {
		var saved domain.Project
		if err := json.Unmarshal([]byte(rev.Data), &saved); err != nil {
			return err
		}
		keep := p.Revision
		*p = saved
		p.Revision = keep
		return nil
	})
}

// UpdateOwnedFromHistory reads revision snapshots under the same project lock as the edit.
func (r *ProjectRepo) UpdateOwnedFromHistory(id, ownerID string, revision int64, fn func(*domain.Project, func(int64) (*domain.Project, error)) error) (*domain.Project, error) {
	return r.UpdateOwnedTx(id, ownerID, revision, func(tx *gorm.DB, p *domain.Project) error {
		load := func(version int64) (*domain.Project, error) {
			var row model.Revision
			if err := tx.Where("project_id = ? AND version = ?", id, version).Order("id DESC").First(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, apperr.Conflict("替换记录对应的项目版本不存在")
				}
				return nil, err
			}
			var saved domain.Project
			if err := json.Unmarshal([]byte(row.Data), &saved); err != nil {
				return nil, err
			}
			return &saved, nil
		}
		return fn(p, load)
	})
}

func (r *ProjectRepo) creationLimit(ownerID, mode string) (int, error) {
	if r.createPolicy == nil {
		return 0, nil
	}
	return r.createPolicy(ownerID, mode)
}

func checkProjectCount(db *gorm.DB, ownerID string, limit int) error {
	var count int64
	if err := db.Model(&model.Project{}).Where("owner_id = ?", ownerID).Count(&count).Error; err != nil {
		return err
	}
	if count >= int64(limit) {
		return apperr.WithCode(http.StatusForbidden, apperr.ProjectLimitReached, fmt.Sprintf("当前最多可保留 %d 个项目（含已归档），项目数已满", limit))
	}
	return nil
}

// CheckCreateQuota rejects an already full account before consuming a quote.
// Create still enforces the quota under lock for concurrent submissions.
func (r *ProjectRepo) CheckCreateQuota(ownerID, mode string) error {
	limit, err := r.creationLimit(ownerID, mode)
	if err != nil || limit <= 0 {
		return err
	}
	return checkProjectCount(r.db, ownerID, limit)
}

// Create 新建项目。
func (r *ProjectRepo) Create(p *domain.Project, ownerID string) error {
	_, err := r.create(r.db, ownerID, p.CreationMode, func(*gorm.DB) (*domain.Project, error) { return p, nil })
	return err
}

func (r *ProjectRepo) create(db *gorm.DB, ownerID, mode string, prepare func(*gorm.DB) (*domain.Project, error)) (*domain.Project, error) {
	limit, err := r.creationLimit(ownerID, mode)
	if err != nil {
		return nil, err
	}
	var p *domain.Project
	if err := db.Transaction(func(tx *gorm.DB) error {
		if limit > 0 {
			var owner model.User
			if err := tx.Clauses(lockingUpdate).Select("id").First(&owner, "id = ?", ownerID).Error; err != nil {
				return err
			}
			if err := checkProjectCount(tx, ownerID, limit); err != nil {
				return err
			}
		}
		var err error
		if p, err = prepare(tx); err != nil {
			return err
		}
		if err := validateNewMedia(tx, ownerID, p, nil); err != nil {
			return err
		}
		p.Revision = 1
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		row := model.Project{
			ID: p.ID, OwnerID: ownerID, Title: p.Title, Data: string(data),
			Version: 1, Archived: false, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		}
		return tx.Create(&row).Error
	}); err != nil {
		return nil, err
	}
	p.PopulateUsedAssetIDs()
	return p, nil
}

// Delete removes a project and withdraws its gallery works. Terminal jobs are
// retained because payment settlement can run after a job has finished.
func (r *ProjectRepo) Delete(id string, ownerID string) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		var row model.Project
		if err := tx.Clauses(lockingUpdate).Select("id").First(&row, "id = ? AND owner_id = ?", id, ownerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.NotFound("项目不存在")
			}
			return err
		}
		var active int64
		if err := tx.Model(&model.Job{}).Where("project_id = ? AND status IN ?", id,
			[]string{"queued", "running", model.JobAwaitingBonnie}).Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return apperr.Conflict("项目仍有任务在执行，请等待完成或先取消任务")
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.Revision{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.GalleryWork{}).Where("project_id = ? AND owner_id = ? AND visibility = ?", id, ownerID, "public").
			Update("visibility", "private").Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).Delete(&model.Project{}).Error
	})
}
