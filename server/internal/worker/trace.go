package worker

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"qianfilm/internal/jobtrace"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func (w *Worker) executeWithTrace(ctx context.Context, job *model.Job, project, input map[string]any, index int) (map[string]any, error) {
	db := w.store.db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	ctx = repo.TrackMedia(ctx, db, job.OwnerID)
	write := func(operation func(*gorm.DB) error) bool {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := operation(db.WithContext(writeCtx)); err != nil {
			log.Printf("worker: job %s 记录生成明细失败: %v", job.ID, err)
			return false
		}
		return true
	}
	update := func(id uint64, fields map[string]any) {
		write(func(db *gorm.DB) error { return db.Model(&model.JobTrace{}).Where("id = ?", id).Updates(fields).Error })
	}
	insert := func(trace *model.JobTrace) bool {
		return write(func(db *gorm.DB) error { return db.Create(trace).Error })
	}

	target := canvasNodeID(input)
	if target == "" {
		for _, field := range []string{"segmentId", "shotId", "assetId", "episodeId"} {
			if target = str(input[field]); target != "" {
				break
			}
		}
	}
	run := model.JobTrace{
		JobID: job.ID, Type: "execution", TargetIndex: index, TargetID: target,
		Request: jobtrace.JSON(input),
	}
	if !insert(&run) {
		return w.exec.Execute(ctx, job, project, input)
	}

	// Status polling keeps the latest response per endpoint for this execution.
	polls := make(map[string]uint64)
	var pollMu sync.Mutex
	ctx = jobtrace.WithRecorder(ctx, jobtrace.Recorder{
		Input: func(details any) {
			update(run.ID, map[string]any{"request": jobtrace.JSON(map[string]any{"job": input, "canvas": details})})
		},
		Call: func(request jobtrace.Request) func(jobtrace.Response) {
			call := model.JobTrace{
				JobID: job.ID, Type: "model", ExecutionID: run.ID,
				TargetIndex: index, TargetID: target, Method: request.Method, Endpoint: request.Endpoint, Request: request.Body,
			}
			if request.Method == http.MethodGet {
				pollMu.Lock()
				call.ID = polls[request.Endpoint]
				if call.ID == 0 && insert(&call) {
					polls[request.Endpoint] = call.ID
				}
				pollMu.Unlock()
			} else if !insert(&call) {
				return nil
			}
			if call.ID == 0 {
				return nil
			}
			return func(response jobtrace.Response) {
				update(call.ID, map[string]any{
					"status_code": response.Status, "response": response.Body,
					"error": response.Error, "finished_at": time.Now(),
				})
			}
		},
	})
	result, err := w.exec.Execute(ctx, job, project, input)
	message := ""
	if err != nil {
		message = jobtrace.Text(err.Error())
	}
	update(run.ID, map[string]any{"response": jobtrace.JSON(result), "error": message, "finished_at": time.Now()})
	return result, err
}
