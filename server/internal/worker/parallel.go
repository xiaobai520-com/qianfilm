package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

const (
	// 【2026-11-24 用户要求：有多少就同时生成多少，不要人为限量】
	//
	// 原来是写死的 segmentParallelism=4 / imageParallelism=6。用户明确否掉：
	// 「你为什么给它限定只有三个？同时有多少就同时生成多少，谁让你限制四个，
	//   有多少就生成多少」
	//
	// 现在默认 **不限并发**（= 批次有多少项就同时起多少协程），
	// 需要限流时用环境变量显式收紧：
	//	IMAGE_PARALLELISM=6 / VIDEO_PARALLELISM=4
	// 填 0 或不填 = 不限。
	//
	// 上游能否承受由网关决定：实测 api.yuanjet.com + doubao-seedream-5.0-pro
	// 并发 8 张零 429。真撞上限流也不用怕 —— runParallelBatch 里对 429/5xx
	// 有退避重试，重试期间占着槽位，等于自动把并发降下来。
	unlimitedParallelism = 0
)

// parallelCap 读取环境变量里的并发上限；0 / 非法 / 未配置 = 不限。
func parallelCap(key string) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return unlimitedParallelism
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return unlimitedParallelism
	}
	return n
}

// parallelKind 这类目标可以并发出片。
//
// "image" 是资产图（写回 asset.image），"shot-image" 是分镜图（写回 shot.image），
// "video" 是分段视频，"speech" 是逐句配音 —— 都是单次独立调用，
// 谁先回来谁先写回，互不依赖，所以可以走同一套并发框架。
func parallelKind(kind string) bool {
	switch kind {
	case "video", "shot-image", "image", "speech":
		return true
	}
	return false
}

// batchParallel 判断这个批次要不要并发执行。
//
// 要求所有目标都是同一种可并发的类型：混批（图片+视频）走串行，
// 免得一套并发参数同时打到两种限流口径完全不同的接口上。
func batchParallel(input map[string]any) bool {
	if p, ok := input["parallel"].(bool); !ok || !p {
		return false
	}
	targets, _ := input["targets"].([]any)
	if len(targets) < 2 {
		return false
	}
	kind := ""
	for _, t := range targets {
		tm, ok := t.(map[string]any)
		if !ok {
			return false
		}
		k, _ := tm["kind"].(string)
		if !parallelKind(k) {
			return false
		}
		if kind == "" {
			kind = k
		} else if k != kind {
			return false
		}
	}
	return true
}

// parallelismFor 取本次批次的并发路数。
//
// 优先级：input.parallelism（显式指定）> 环境变量 > 不限。
// 返回 0 表示「不限」——上游都同时发，不排队。
func parallelismFor(kind string, input map[string]any) int {
	if v, ok := input["parallelism"].(float64); ok && int(v) > 0 {
		return int(v)
	}
	switch kind {
	case "video":
		return parallelCap("VIDEO_PARALLELISM")
	case "speech":
		return parallelCap("SPEECH_PARALLELISM")
	}
	return parallelCap("IMAGE_PARALLELISM")
}

// batchUnit 进度文案的量词：视频说「段」，配音说「句」，图片说「张」。
func batchUnit(kind string) string {
	switch kind {
	case "video":
		return "段"
	case "speech":
		return "句"
	}
	return "张"
}

// reHTTPStatus 从 provider 的错误文案里取回上游 HTTP 状态码。
//
// provider 把所有非 2xx 都统一包成 502（providerStatusError），真实状态码
// 只留在文案里「（HTTP 429，服务商：…）」这段。不发请求就没法区分
// 「限流可重试」和「参数错了重试也没用」，所以这里把状态码抠出来。
var reHTTPStatus = regexp.MustCompile(`HTTP (\d{3})`)

// retryableBatchErr 这个错误值得退避重试吗。
//
// 只认限流和上游 5xx：参数错误（400/422）、内容审核、余额不足重试多少次都一样，
// 反而把失败拖成几分钟、用户以为卡死。
func retryableBatchErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if m := reHTTPStatus.FindStringSubmatch(msg); m != nil {
		code, _ := strconv.Atoi(m[1])
		return code == 429 || code >= 500
	}
	return strings.Contains(msg, "请求过于频繁") ||
		strings.Contains(msg, "模型服务繁忙") ||
		strings.Contains(msg, "服务商网关超时")
}

// setTargetRemote 把服务商任务快照写进本项 target。
func setTargetRemote(input map[string]any, index int, remote map[string]any) {
	targets, _ := input["targets"].([]any)
	if index < 0 || index >= len(targets) {
		return
	}
	t, ok := targets[index].(map[string]any)
	if !ok {
		return
	}
	t["remoteTask"] = remote
	targets[index] = t
	input["targets"] = targets
}

// setTargetDone 标记本项已经出好并写回项目：重试整个批次时跳过它，不重复烧钱。
func setTargetDone(input map[string]any, index int, done bool) {
	targets, _ := input["targets"].([]any)
	if index < 0 || index >= len(targets) {
		return
	}
	t, ok := targets[index].(map[string]any)
	if !ok {
		return
	}
	t["done"] = done
	targets[index] = t
	input["targets"] = targets
}

// batchTargetInput 展开第 index 项，语义与 runJob 的串行展开一致，
// 只是作用在一份深拷贝上 —— 并发跑多条时不能共享同一个 map。
func batchTargetInput(base map[string]any, index int) (map[string]any, error) {
	sub := cloneMap(base)
	targets, _ := sub["targets"].([]any)
	if index < 0 || index >= len(targets) {
		return nil, apperr.New("批次进度越界")
	}
	target, ok := targets[index].(map[string]any)
	if !ok {
		return nil, apperr.New("批次任务参数无效")
	}
	kind := "batch"
	if k, ok := target["kind"].(string); ok && k != "" {
		kind = k
	}
	for k, v := range target {
		sub[k] = v
	}
	sub["kind"] = kind
	sub["index"] = float64(index)
	// 快照按项取：没带就清掉顶层的，绝不能让本项继承上一项的号。
	if rt, ok := target["remoteTask"]; ok && rt != nil {
		sub["remoteTask"] = rt
	} else {
		delete(sub, "remoteTask")
	}
	return sub, nil
}

// runParallelBatch 在一个 job 内用协程把整批 target 跑完。
//
// 为什么不用「每项一个 job、靠 RequeueBatch 推进」：
//  1. 同一项目同时只允许一个活跃任务，靠 job 排队等于强制串行；
//  2. 串行时第 N 项的耗时 = 前 N-1 项之和，8 段视频要等一小时以上。
//
// 这里所有项同时起 goroutine（并发路数见 parallelismFor），谁先完成谁先写回项目，
// 用户能立刻看到第一段视频/第一张图；失败项不影响其它项。
func (w *Worker) runParallelBatch(ctx context.Context, job *model.Job, input map[string]any, project map[string]any, hb *progressHeartbeat) {
	targets, _ := input["targets"].([]any)
	total := len(targets)
	if total == 0 {
		hb.stop()
		_ = w.store.SetJobTerminal(job.ID, "failed", 0, "批次任务没有可执行项")
		return
	}
	kind := ""
	if t, ok := targets[0].(map[string]any); ok {
		kind, _ = t["kind"].(string)
	}
	unit := batchUnit(kind)
	limit := parallelismFor(kind, input)
	// limit<=0 表示不限：有多少项就同时起多少协程。
	// limit>total 时钳到 total，免得白建一堆空槽位。
	if limit <= 0 || limit > total {
		limit = total
	}

	// 先把每项的展开结果（深拷贝）准备好，goroutine 里就不再读共享 map。
	subs := make([]map[string]any, total)
	errs := make([]error, total)
	baseDone := 0
	for i := 0; i < total; i++ {
		// 重试场景：上次已经出好并写回的段别再花钱重跑一遍。
		if t, ok := targets[i].(map[string]any); ok {
			if d, _ := t["done"].(bool); d {
				baseDone++
				continue // subs[i] 留 nil，下面的分支直接计入已完成
			}
		}
		sub, err := batchTargetInput(input, i)
		if err != nil {
			errs[i] = err
			continue
		}
		subs[i] = sub
	}

	// 进度只喂给心跳，不直写 job：直写会和心跳的 running/88 互相覆盖。
	execCtx := provider.WithProgress(ctx, func(percent int) { hb.observe(percent) })

	results := make([]map[string]any, total)
	var mu sync.Mutex
	finished := baseDone
	// limit 已经保证 >=1（上面把 0 兜成 total），这里不会出现无缓冲死锁。
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup

	for i := 0; i < total; i++ {
		if ctx.Err() != nil || w.IsCancelled(job.ID) {
			break
		}
		if subs[i] == nil {
			// 展开就失败（参数无效）的项不占协程，直接计入已完成。
			mu.Lock()
			finished++
			mu.Unlock()
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			// 单项 panic 不能把整个批次的协程带走。
			defer func() {
				if r := recover(); r != nil {
					errs[i] = apperr.New(fmt.Sprintf("第 %d %s生成异常：%v", i+1, unit, r))
				}
				mu.Lock()
				finished++
				n := finished
				mu.Unlock()
				if total > 0 {
					hb.observe(hbFloor + n*(hbCeil-hbFloor)/total)
					// 让横幅的「已完成 N/M 项」跟着走（并发批次没有逐项 requeue）。
					_ = w.store.SetJobBatchDone(job.ID, n)
				}
			}()
			if ctx.Err() != nil {
				errs[i] = apperr.WithStatus(499, "任务已取消")
				return
			}
			// 每项一份独立快照：provider 侧可能改写项目（画布连线参考等），
			// 并发共用一个 map 会直接 data race。
			res, err := w.executeWithTrace(execCtx, job, cloneMap(project), subs[i], i)
			// 限流 / 上游 5xx 自动退避重试。
			//
			// 图片是同步请求，几张一起发很容易撞 429；视频提交阶段同样会被限流。
			// 一张 429 就让整批复用不了太亏 —— 等几秒再发通常就过了。
			// 重试期间仍占着并发槽位，等于临时把并发降下来，正合适。
			for attempt := 1; attempt <= 2 && err != nil && retryableBatchErr(err) && ctx.Err() == nil; attempt++ {
				wait := time.Duration(attempt) * 3 * time.Second
				log.Printf("worker: job %s 第 %d %s遇限流/网关错误，%s 后重试：%v",
					job.ID, i+1, unit, wait, err)
				select {
				case <-time.After(wait):
				case <-ctx.Done():
				}
				if ctx.Err() != nil {
					break
				}
				res, err = w.executeWithTrace(execCtx, job, cloneMap(project), subs[i], i)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[i] = err
				return
			}
			results[i] = res
		}(i)
	}
	wg.Wait()

	// 取消：状态已由 Cancel 改写，这里只清理，不再写终态。
	if w.IsCancelled(job.ID) || ctx.Err() != nil {
		w.mu.Lock()
		delete(w.cancelled, job.ID)
		w.mu.Unlock()
		return
	}

	// 逐项写回项目。必须串行：每次写回都会推进项目 revision，
	// 并发写会互相把对方的乐观锁打失败。
	applied := baseDone
	processed := baseDone
	var firstErr error
	records := make([]any, 0, total)
	for i := 0; i < total; i++ {
		if subs[i] != nil {
			if rt, ok := subs[i]["remoteTask"].(map[string]any); ok && rt != nil {
				setTargetRemote(input, i, rt)
			}
		}
		if errs[i] != nil {
			processed++
			if firstErr == nil {
				firstErr = errs[i]
			}
			continue
		}
		if results[i] == nil {
			continue
		}
		processed++
		kind, _ := subs[i]["kind"].(string)
		if _, rev, err := w.projects.GetForWorker(job.ProjectID); err == nil {
			subs[i]["revision"] = float64(rev)
		}
		if err := w.applyProjectResult(job, kind, subs[i], results[i]); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			log.Printf("worker: job %s 第 %d 段写回失败: %v", job.ID, i+1, err)
			continue
		}
		applied++
		setTargetDone(input, i, true)
		records = append(records, map[string]any{
			"kind": kind, "model": results[i]["model"], "usage": results[i]["usage"],
		})
	}

	if len(records) > 0 {
		old, _ := input["results"].([]any)
		input["results"] = append(old, records...)
	}
	input["index"] = float64(processed)
	if raw, err := json.Marshal(input); err == nil {
		_ = w.store.SetJobInput(job.ID, raw)
	}

	hb.stop()
	if applied >= total {
		_ = w.store.SetJobTerminal(job.ID, "completed", 100, "")
		return
	}
	msg := fmt.Sprintf("已完成 %d/%d %s", applied, total, unit)
	if firstErr != nil {
		m := firstErr.Error()
		var ae *apperr.AppError
		if asAppErr(firstErr, &ae) {
			m = ae.Message
		}
		msg = fmt.Sprintf("%s，%d %s失败：%s", msg, total-applied, unit, m)
	}
	_ = w.store.SetJobTerminal(job.ID, "failed", applied*100/total, msg)
	log.Printf("worker: job %s 批次并发部分失败: %s", job.ID, msg)
}
