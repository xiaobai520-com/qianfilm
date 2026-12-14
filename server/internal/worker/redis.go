package worker

import (
	"context"
	"errors"
	"log"
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/model"
	"qianfilm/internal/queue"
)

const redisBudget = 200 * time.Millisecond

// MySQL is the source of truth for admission and recovery. Refill the Redis
// ready set after a restart, eviction, or an interrupted post-commit enqueue.
func (s *Store) reconcileQueue(ctx context.Context) {
	if s.queue == nil {
		return
	}
	var jobs []model.Job
	err := s.db.WithContext(ctx).Select("id", "created_at").Where("status = ?", "queued").
		FindInBatches(&jobs, 200, func(_ *gorm.DB, _ int) error {
			ready := make([]queue.Ready, 0, len(jobs))
			for _, job := range jobs {
				ready = append(ready, queue.Ready{ID: job.ID, CreatedAt: job.CreatedAt})
			}
			budget, cancel := context.WithTimeout(ctx, redisBudget)
			defer cancel()
			return s.queue.Enqueue(budget, ready...)
		}).Error
	if err != nil && ctx.Err() == nil {
		log.Printf("[worker] Redis 队列同步失败: %v", err)
	}
}

// QueueDepth includes any committed tasks that are awaiting Redis recovery.
func (s *Store) QueueDepth(ctx context.Context) (int64, error) {
	var count int64
	err := s.db.WithContext(ctx).Model(&model.Job{}).Where("status = ?", "queued").Count(&count).Error
	return count, err
}

func (s *Store) PublicJob(ctx context.Context, job *model.Job) PublicJob {
	current := *job
	s.ReadProgress(ctx, &current)
	return Public(&current)
}

func (s *Store) ReadProgress(ctx context.Context, job *model.Job) {
	if s.queue == nil || job.Status != "running" || job.RunID == "" {
		return
	}
	budget, cancel := context.WithTimeout(ctx, redisBudget)
	defer cancel()
	applyProgress(job, s.queue.GetProgress(budget, job.ID, job.RunID))
}

func applyProgress(job *model.Job, progress queue.Progress) {
	job.Progress = max(job.Progress, progress.Percent)
	if progress.UpdatedAt.After(job.UpdatedAt) {
		job.UpdatedAt = progress.UpdatedAt
	}
}

// Frequent progress updates do not run billing reconciliation. Dispatch,
// completed batch steps and terminal transitions still go through MySQL.
func (s *Store) setLiveProgress(ctx context.Context, running *model.Job, percent int) error {
	if s.queue == nil || running.RunID == "" {
		return s.setJobProgress(running.ID, running.RunID, percent)
	}
	progress := queue.Progress{Percent: percent, UpdatedAt: time.Now()}
	var job model.Job
	unlock := s.lockJobEvent(running.ID)
	active := s.db.WithContext(ctx).Where("id = ? AND run_id = ? AND status = ?", running.ID, running.RunID, "running")
	if err := active.Take(&job).Error; err != nil {
		unlock()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errJobInactive
		}
		return err
	}
	budget, cancel := context.WithTimeout(ctx, redisBudget)
	saved, err := s.queue.SetProgress(budget, job.ID, job.RunID, progress)
	cancel()
	if err != nil {
		unlock()
		return s.setJobProgress(job.ID, job.RunID, percent)
	}
	applyProgress(&job, saved)
	if s.notify != nil {
		s.notify(job.OwnerID, &job)
	}
	unlock()
	return nil
}
