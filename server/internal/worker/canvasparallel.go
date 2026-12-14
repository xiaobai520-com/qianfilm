package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

// 画布并发执行。
//
// 旧实现把 targets 当成严格串行队列：一个节点跑完、写回、requeue，再跑下一个。
// 用户选中的图片、视频、文本节点明明互不依赖，却要一张一张排队，
// 10 个节点就是 10 次模型调用的时间相加。
//
// 这里按画布连线做动态调度：
//   - 没有本次依赖、或依赖已全部完成的节点立刻同时开跑；
//   - 某个节点先完成就立刻写回，并把它解锁的下游继续放出去，
//     不用等同一批里更慢的视频；
//   - 所有结果仍由单个协程串行写回项目，项目 revision 不会互相踩。
//
// 同一画布也可以有多个独立任务；每次结果只更新对应节点。

type canvasWaveOutcome struct {
	index  int
	sub    map[string]any
	result map[string]any
	err    error
}

func canvasTargetIDs(targets []any) []string {
	ids := make([]string, 0, len(targets))
	for _, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if id := str(t[canvas.TargetNodeID]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func canvasStatusMap(targets []any) map[string]string {
	out := make(map[string]string, len(targets))
	for _, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		status := str(t[canvas.TargetStatus])
		if status == "" {
			status = "queued"
		}
		out[str(t[canvas.TargetNodeID])] = status
	}
	return out
}

func canvasTerminal(status string) bool {
	return status == "completed" || status == "failed" || status == "skipped"
}

// canvasBlockedTargets 把本次依赖已失败/跳过的节点标成 skipped。
// 只处理仍处于 queued 的项，返回本轮新跳过数量。
func canvasBlockedTargets(input map[string]any, deps map[string][]string) int {
	targets, _ := input["targets"].([]any)
	statuses := canvasStatusMap(targets)
	skipped := 0
	for i, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		status := str(t[canvas.TargetStatus])
		if status != "" && status != "queued" {
			continue
		}
		nodeID := str(t[canvas.TargetNodeID])
		for _, dep := range deps[nodeID] {
			if ds := statuses[dep]; ds == "failed" || ds == "skipped" {
				markTarget(input, i, "skipped", "上游节点执行失败，已跳过")
				statuses[nodeID] = "skipped"
				skipped++
				break
			}
		}
	}
	return skipped
}

// canvasReadyTargets 选出当前可以开跑的节点：本次依赖都已 completed。
func canvasReadyTargets(input map[string]any, deps map[string][]string) []int {
	targets, _ := input["targets"].([]any)
	statuses := canvasStatusMap(targets)
	var ready []int
	for i, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		status := str(t[canvas.TargetStatus])
		if status != "" && status != "queued" {
			continue
		}
		okReady := true
		for _, dep := range deps[str(t[canvas.TargetNodeID])] {
			if statuses[dep] != "completed" {
				okReady = false
				break
			}
		}
		if okReady {
			ready = append(ready, i)
		}
	}
	return ready
}

func canvasRemaining(targets []any) int {
	statuses := canvasStatusMap(targets)
	remaining := 0
	for _, status := range statuses {
		if !canvasTerminal(status) {
			remaining++
		}
	}
	return remaining
}

func canvasTerminalCount(targets []any) int {
	return len(targets) - canvasRemaining(targets)
}

func failRemainingCanvasTargets(input map[string]any, msg string) int {
	targets, _ := input["targets"].([]any)
	failed := 0
	for i, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok || canvasTerminal(str(t[canvas.TargetStatus])) {
			continue
		}
		markTarget(input, i, "failed", msg)
		failed++
	}
	return failed
}

// canvasParallelism 返回同一时间最多跑多少个节点。
// 0/未配置 = 不设上限（与批量图片/视频的默认一致）。
func canvasParallelism(input map[string]any) int {
	if v, ok := input["parallelism"].(float64); ok && int(v) > 0 {
		return int(v)
	}
	return parallelCap("CANVAS_PARALLELISM")
}

// persistCanvasState 只把本协程负责的状态合并进 job.input，
// 不从旧快照整份覆盖 —— 仍在运行的节点可能刚把 remoteTask 写进库。
func (w *Worker) persistCanvasState(jobID string, input map[string]any) {
	targets, _ := input["targets"].([]any)
	err := w.store.UpdateJobInput(jobID, func(stored map[string]any) {
		storedTargets, _ := stored["targets"].([]any)
		for i := 0; i < len(storedTargets) && i < len(targets); i++ {
			st, ok1 := storedTargets[i].(map[string]any)
			lt, ok2 := targets[i].(map[string]any)
			if !ok1 || !ok2 {
				continue
			}
			for _, key := range []string{canvas.TargetStatus, canvas.TargetError} {
				if v, ok := lt[key]; ok && v != nil {
					st[key] = v
				} else {
					delete(st, key)
				}
			}
			// 服务商任务快照是 SetJobTargetRemote 在运行中写的，
			// 这里把它同步回本协程，后续 sub 展开/重试还能接上原任务。
			if rt, ok := st["remoteTask"]; ok && rt != nil {
				lt["remoteTask"] = rt
			}
		}
		stored["index"] = input["index"]
		stored["results"] = input["results"]
	})
	if err != nil {
		log.Printf("worker: job %s 画布状态写入失败: %v", jobID, err)
		return
	}
	w.store.NotifyJob(jobID)
}

func canvasErrorText(err error) string {
	if err == nil {
		return ""
	}
	var ae *apperr.AppError
	if asAppErr(err, &ae) {
		return ae.Message
	}
	return err.Error()
}

func (w *Worker) reloadCanvasProject(jobID string) (map[string]any, bool) {
	raw, _, err := w.projects.GetForWorker(jobID)
	if err != nil {
		log.Printf("worker: job %s 读取下游项目快照失败: %v", jobID, err)
		return nil, false
	}
	next := map[string]any{}
	if err := json.Unmarshal(raw, &next); err != nil {
		log.Printf("worker: job %s 下游项目快照损坏: %v", jobID, err)
		return nil, false
	}
	return next, true
}

func (w *Worker) failCanvasDeadline(job *model.Job, input map[string]any, hb *progressHeartbeat) {
	targets, _ := input["targets"].([]any)
	if failed := failRemainingCanvasTargets(input, "生成超过共享积分冻结窗口，本次任务已停止"); failed > 0 {
		input["index"] = float64(canvasTerminalCount(targets))
		w.persistCanvasState(job.ID, input)
	}
	hb.stop()
	_ = w.store.SetJobTerminal(job.ID, "failed", 0, "生成超过共享积分冻结窗口，本次任务已停止")
}

// runCanvasParallel 执行一个 canvas-node job 的全部 targets。
//
// 调用方（runJob）已经完成项目快照、取消上下文和 heartbeat 初始化。
// 返回时任务一定是终态（completed 或 failed），取消/上下文结束时除外。
func (w *Worker) runCanvasParallel(ctx context.Context, job *model.Job, input, project map[string]any, hb *progressHeartbeat) {
	targets, _ := input["targets"].([]any)
	total := len(targets)
	if total == 0 {
		hb.stop()
		_ = w.store.SetJobTerminal(job.ID, "failed", 0, "画布任务没有可执行节点")
		return
	}
	deps := canvas.TargetDependencies(project, canvasTargetIDs(targets))
	results, _ := input["results"].([]any)
	execCtx := provider.WithProgress(ctx, hb.observe)
	limit := canvasParallelism(input)
	if limit <= 0 || limit > total {
		limit = total
	}
	launched := make([]bool, total)
	done := make(chan canvasWaveOutcome, total)
	inFlight := 0

	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				w.failCanvasDeadline(job, input, hb)
				return
			}
			w.mu.Lock()
			delete(w.cancelled, job.ID)
			w.mu.Unlock()
			return
		}
		if w.IsCancelled(job.ID) {
			w.mu.Lock()
			delete(w.cancelled, job.ID)
			w.mu.Unlock()
			return
		}
		if skipped := canvasBlockedTargets(input, deps); skipped > 0 {
			log.Printf("worker: job %s 跳过 %d 个上游失败的下游节点", job.ID, skipped)
			w.persistCanvasState(job.ID, input)
		}

		started := false
		for _, index := range canvasReadyTargets(input, deps) {
			if launched[index] {
				continue
			}
			if inFlight >= limit {
				break
			}
			launched[index] = true
			sub := cloneMap(input)
			if _, ok := expandCanvasTarget(sub, index); !ok {
				markTarget(input, index, "failed", "画布节点参数无效")
				continue
			}
			sub["index"] = float64(index)
			markTarget(input, index, "running", "")
			started = true
			inFlight++
			snapshot := cloneMap(project)
			go func(index int, sub, projectSnapshot map[string]any) {
				out := canvasWaveOutcome{index: index, sub: sub}
				defer func() {
					if r := recover(); r != nil {
						out.err = apperr.New(fmt.Sprintf("画布节点生成异常：%v", r))
					}
					done <- out
				}()
				if execCtx.Err() != nil {
					out.err = apperr.WithStatus(499, "任务已取消")
					return
				}
				res, err := w.executeWithTrace(execCtx, job, cloneMap(projectSnapshot), sub, index)
				for attempt := 1; attempt <= 2 && err != nil && retryableBatchErr(err) && execCtx.Err() == nil; attempt++ {
					wait := time.Duration(attempt) * 3 * time.Second
					log.Printf("worker: job %s 画布节点 %s 遇限流/网关错误，%s 后重试：%v",
						job.ID, canvasNodeID(sub), wait, err)
					select {
					case <-time.After(wait):
					case <-execCtx.Done():
					}
					if execCtx.Err() != nil {
						break
					}
					res, err = w.executeWithTrace(execCtx, job, cloneMap(projectSnapshot), sub, index)
				}
				out.result, out.err = res, err
			}(index, sub, snapshot)
		}
		if started {
			w.persistCanvasState(job.ID, input)
			hb.observe(hbFloor + (hbCeil-hbFloor)*canvasTerminalCount(targets)/maxInt(1, total))
		}

		if inFlight == 0 {
			if remaining := canvasRemaining(targets); remaining > 0 {
				// 拓扑顺序下不该发生；历史脏数据有环时也不能让任务永远挂着。
				for i, raw := range targets {
					t, ok := raw.(map[string]any)
					if !ok || canvasTerminal(str(t[canvas.TargetStatus])) {
						continue
					}
					markTarget(input, i, "failed", "上游节点未完成，无法继续执行")
				}
				log.Printf("worker: job %s 有 %d 个画布节点没有就绪上游，已标记失败", job.ID, remaining)
				w.persistCanvasState(job.ID, input)
			}
			break
		}

		var out canvasWaveOutcome
		select {
		case out = <-done:
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				w.failCanvasDeadline(job, input, hb)
			} else {
				w.mu.Lock()
				delete(w.cancelled, job.ID)
				w.mu.Unlock()
			}
			return
		}
		inFlight--

		if out.sub == nil {
			markTarget(input, out.index, "failed", canvasErrorText(out.err))
		} else {
			if rt, ok := out.sub["remoteTask"].(map[string]any); ok && rt != nil {
				setTargetRemote(input, out.index, rt)
			}
			if out.err != nil {
				msg := canvasNodeKindError(str(out.sub[canvas.TargetNodeKind]), out.err).Error()
				_ = w.markCanvasNodeError(job, out.sub, msg)
				markTarget(input, out.index, "failed", msg)
			} else {
				record := map[string]any{
					"kind": str(out.sub[canvas.TargetTaskKind]), "model": out.result["model"], "usage": out.result["usage"],
					"nodeId": canvasNodeID(out.sub),
				}
				jobInputMu.Lock()
				err := w.projects.UpdateCanvasJob(job, func(project, stored map[string]any) error {
					if err := applyCanvasNodeResult(project, out.sub, out.result); err != nil {
						return err
					}
					markTarget(stored, out.index, "completed", "")
					storedResults, _ := stored["results"].([]any)
					stored["results"] = append(storedResults, record)
					return nil
				})
				jobInputMu.Unlock()
				if err != nil {
					msg := canvasErrorText(err)
					markTarget(input, out.index, "failed", msg)
					_ = w.markCanvasNodeError(job, out.sub, msg)
					log.Printf("worker: job %s 画布节点 %s 写回失败: %v", job.ID, canvasNodeID(out.sub), err)
				} else {
					markTarget(input, out.index, "completed", "")
					results = append(results, record)
				}
			}
		}
		input["results"] = results
		input["index"] = float64(canvasTerminalCount(targets))
		w.persistCanvasState(job.ID, input)

		if next, ok := w.reloadCanvasProject(job.ProjectID); ok {
			project = next
		} else {
			if failed := failRemainingCanvasTargets(input, "读取项目快照失败，任务已停止"); failed > 0 {
				input["index"] = float64(canvasTerminalCount(targets))
				w.persistCanvasState(job.ID, input)
			}
			break
		}
	}

	// 兜底：任何非终态项都不能在汇总里被当成成功。
	if failed := failRemainingCanvasTargets(input, "任务执行中断，未完成的节点已停止"); failed > 0 {
		input["index"] = float64(canvasTerminalCount(targets))
		w.persistCanvasState(job.ID, input)
	}
	hb.stop()
	if err := w.finishCanvasSummary(job.ID, mustTargets(input)); err != nil {
		log.Printf("worker: job %s 画布汇总失败: %v", job.ID, err)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
