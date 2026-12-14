package repo

import (
	"encoding/json"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

var lockingUpdate = clause.Locking{Strength: "UPDATE"}

// WorkerProjects serializes project writes with a row lock. Regular project
// tasks also check the expected revision; canvas nodes merge into the latest one.
type WorkerProjects struct {
	db *gorm.DB
}

func NewWorkerProjects(db *gorm.DB) *WorkerProjects { return &WorkerProjects{db: db} }

// GetForWorker 返回项目原始 JSON 与当前版本号。
func (r *WorkerProjects) GetForWorker(id string) (json.RawMessage, int64, error) {
	var row model.Project
	if err := r.db.Where("id = ?", id).First(&row).Error; err != nil {
		return nil, 0, err
	}
	return json.RawMessage(row.Data), row.Version, nil
}

// UpdateForWorkerProgress 分镜分批的「中间落库」：改项目数据并递增版本号，
// 但**不写 revision 历史**。
//
// 一集分镜会分成十几批，如果每批都走 UpdateForWorker，项目修订历史里会多出
// 十几条半成品快照，用户翻历史时全是噪音。中间态只需要「当前可见」，
// 不需要「可回滚」，因此这里跳过 revision 写入。
// 返回写入后的新版本号，供后续 finish 做乐观锁基准。
func (r *WorkerProjects) UpdateForWorkerProgress(id string, fn func(project map[string]any) error) (int64, error) {
	var next int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var row model.Project
		if err := tx.Clauses(lockingUpdate).Where("id = ?", id).First(&row).Error; err != nil {
			return err
		}
		project := map[string]any{}
		if err := json.Unmarshal([]byte(row.Data), &project); err != nil {
			return err
		}
		if err := fn(project); err != nil {
			return err
		}
		data, err := json.Marshal(project)
		if err != nil {
			return err
		}
		title, _ := project["title"].(string)
		archived, _ := project["archived"].(bool)
		result := tx.Model(&model.Project{}).
			Where("id = ? AND version = ?", id, row.Version).
			Updates(map[string]any{
				"data": string(data), "version": row.Version + 1,
				"title": title, "archived": archived,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return apperr.Conflict("项目已更新，任务结果未写回；请核对项目当前状态后重试。")
		}
		next = row.Version + 1
		return nil
	})
	return next, err
}

// UpdateForWorker 事务内改项目并递增版本号。
// expectRevision > 0 时校验乐观锁，=0 表示 worker 内部写（不校验）。
func (r *WorkerProjects) UpdateForWorker(id string, expectRevision int64, fn func(project map[string]any) error) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		return updateWorkerProject(tx, id, expectRevision, fn)
	})
}

// UpdateCanvasJob saves the project change and the corresponding billable
// result together. Cancellation and result writing compete for the same job row.
func (r *WorkerProjects) UpdateCanvasJob(job *model.Job, fn func(project, input map[string]any) error) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		return updateWorkerProject(tx, job.ProjectID, 0, func(project map[string]any) error {
			var current model.Job
			if err := tx.Clauses(lockingUpdate).First(&current, "id = ?", job.ID).Error; err != nil {
				return err
			}
			if current.Status != "running" || current.RunID != job.RunID {
				return apperr.Conflict("画布任务已停止")
			}
			input := map[string]any{}
			if err := json.Unmarshal([]byte(current.Input), &input); err != nil {
				return err
			}
			if err := fn(project, input); err != nil {
				return err
			}
			data, err := json.Marshal(input)
			if err != nil {
				return err
			}
			return tx.Model(&current).Update("input", string(data)).Error
		})
	})
}

func updateWorkerProject(tx *gorm.DB, id string, expectRevision int64, fn func(project map[string]any) error) error {
	var row model.Project
	if err := tx.Clauses(lockingUpdate).Where("id = ?", id).First(&row).Error; err != nil {
		return err
	}
	// 乐观锁校验：任务执行期间项目被用户编辑（版本已变）则拒绝写回，
	// 对齐原版 store.update 的 409「项目已更新」语义。
	if expectRevision > 0 && row.Version != expectRevision {
		return apperr.Conflict("项目已更新，任务结果未写回；请核对项目当前状态后重试。")
	}
	project := map[string]any{}
	if err := json.Unmarshal([]byte(row.Data), &project); err != nil {
		return err
	}
	if err := fn(project); err != nil {
		return err
	}
	// 写历史版本
	if err := tx.Create(&model.Revision{
		ProjectID: row.ID, Version: row.Version,
		Data: row.Data,
	}).Error; err != nil {
		return err
	}
	data, err := json.Marshal(project)
	if err != nil {
		return err
	}
	title, _ := project["title"].(string)
	archived, _ := project["archived"].(bool)
	result := tx.Model(&model.Project{}).
		Where("id = ? AND version = ?", id, row.Version).
		Updates(map[string]any{
			"data": string(data), "version": row.Version + 1,
			"title": title, "archived": archived,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return apperr.Conflict("项目已更新，任务结果未写回；请核对项目当前状态后重试。")
	}
	return nil
}
