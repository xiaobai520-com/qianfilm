package worker

import (
	"encoding/json"
	"log"
	"strconv"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/model"
)

// 画布节点任务（kind=canvas-node）的旧串行推进。
//
// 【2026-12-08】worker 已改走 canvasparallel.go 的并发调度：互不依赖的节点
// 同时执行，完成一个就写回并解锁下游。本文件里的逐项 requeue 路径保留给
// 老任务/测试与失败兜底，新任务不会再走 advanceCanvasJob 串行推进。
//
// 为什么不复用 batch：batch 的语义是「同一批素材，各出一份」，任一项失败就整单失败；
// 而画布的语义是「按拓扑顺序逐个跑，某个节点挂了不影响其它分支」。
// 两者在失败处理、进度、写回目标上都不一样，硬塞进 batch 会把 batch 的
// 上千行并发逻辑全部污染。
//
// 这里只做三件事：
//  1. expandCanvasInput：把 input.targets[index] 展开成当前节点的执行参数；
//  2. skipBlocked：上游失败的下游直接标 skipped，不浪费钱；
//  3. advanceCanvasJob：写完一个节点就推进 index，全部走完（含跳过）才算完成。

// canvasTargetIndex 当前处理到第几项。
func canvasTargetIndex(input map[string]any) int {
	if v, ok := input["index"].(float64); ok {
		return int(v)
	}
	return 0
}

// expandCanvasTarget 把 targets[index] 摊进 input 的纯逻辑部分（不碰 store）。
//
// 抽出来是为了可测：进度推进、状态回写这些「跑起来才发现」的分支，
// 光靠读代码很容易漏掉某个字段没被覆盖。
func expandCanvasTarget(input map[string]any, index int) (kind string, ok bool) {
	targets, _ := input["targets"].([]any)
	if index < 0 || index >= len(targets) {
		return "", false
	}
	target, isMap := targets[index].(map[string]any)
	if !isMap {
		return "", false
	}
	kind = str(target[canvas.TargetTaskKind])
	// 旧目标可能没有这些参数，不能沿用上一项展开到顶层的值。
	delete(input, canvas.TargetDuration)
	delete(input, canvas.TargetModel)
	delete(input, canvas.TargetRes)
	delete(input, canvas.TargetOperation)
	delete(input, canvas.TargetPromptLimit)
	for key, val := range target {
		switch key {
		case canvas.TargetLabel, canvas.TargetStatus, canvas.TargetError:
			continue
		}
		input[key] = val
	}
	input[canvas.TargetNodeID] = str(target[canvas.TargetNodeID])
	input["kind"] = kind
	if rt, ok := target["remoteTask"]; ok && rt != nil {
		input["remoteTask"] = rt
	} else {
		delete(input, "remoteTask")
	}
	return kind, true
}

// expandCanvasInput 把当前项合并进 input，返回**底层任务类型**。
//
// stop=true 表示这个任务不需要执行（已全部跑完 / 上游失败被跳过 / 数据异常），
// 此时任务状态已经写好，调用方直接 return。
//
// 返回的 kind 只用于进度上报和日志；真正的分派靠 execute.go 里的 canvasNodeID，
// 因为画布节点和资产生图的 kind 可能同为 "image"，用 kind 分不开。
func (w *Worker) expandCanvasInput(job *model.Job, input map[string]any) (kind string, stop bool) {
	targets, _ := input["targets"].([]any)
	index := canvasTargetIndex(input)
	if index >= len(targets) {
		// 理论上 advanceCanvasJob 会在 index 追平总数时收尾，走到这里说明
		// 上一次推进的写入丢了（进程被杀/DB 抖动）。按「已全部完成」处理，
		// 不要报错吓用户 —— 节点结果都已经写进画布了。
		_ = w.store.SetJobTerminal(job.ID, "completed", 100, "")
		return "", true
	}
	kind, ok := expandCanvasTarget(input, index)
	if !ok {
		_ = w.store.SetJobTerminal(job.ID, "failed", 0, "画布节点参数无效")
		return "", true
	}
	return kind, false
}

// markTarget 回写 targets[i] 的执行状态。
//
// 必须落在 job.input 里而不是只在内存：任务中心、画布刷新后的状态还原、
// 以及失败重试都读这份 targets。
func markTarget(input map[string]any, index int, status, errMsg string) {
	targets, _ := input["targets"].([]any)
	if index < 0 || index >= len(targets) {
		return
	}
	t, ok := targets[index].(map[string]any)
	if !ok {
		return
	}
	t[canvas.TargetStatus] = status
	if errMsg != "" {
		t[canvas.TargetError] = errMsg
	} else {
		delete(t, canvas.TargetError)
	}
}

// skipBlockedTargets 把「上游已失败」的后续项一次性标成 skipped。
//
// 返回跳过后的新 index 与是否还有可执行的项。
//
// 为什么不在执行完一项后才逐个判断：整图执行时一个节点挂掉，它的下游
// 可能还排着十几项。逐项推进意味着要 requeue 十几次，每次都读一遍项目、
// 写一次 job —— 用户看到的是进度条一格一格原地跳，实际什么也没跑。
func (w *Worker) skipBlockedTargets(job *model.Job, input map[string]any, project map[string]any) (int, bool) {
	targets, _ := input["targets"].([]any)
	index := canvasTargetIndex(input)
	failed := map[string]bool{}
	for _, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if str(t[canvas.TargetStatus]) == "failed" {
			failed[str(t[canvas.TargetNodeID])] = true
		}
	}
	if len(failed) == 0 {
		return index, false
	}
	skipped := 0
	for index < len(targets) {
		t, ok := targets[index].(map[string]any)
		if !ok {
			index++
			continue
		}
		nodeID := str(t[canvas.TargetNodeID])
		if !canvas.BlockedByFromMap(project, nodeID, failed) {
			break
		}
		markTarget(input, index, "skipped", "上游节点执行失败，已跳过")
		// 跳过也算失败传播源：它的下游同样拿不到输入。
		failed[nodeID] = true
		index++
		skipped++
	}
	if skipped > 0 {
		log.Printf("worker: job %s 跳过 %d 个上游失败的下游节点", job.ID, skipped)
	}
	return index, index >= len(targets)
}

// advanceCanvasJob 画布节点逐项推进：写回结果 → 标状态 → index+1 → requeue 或收尾。
//
// 与 batch 的关键差别：**失败不停整单**。
// 一个节点失败时记下 targets[i].status=failed 和 error 文案，继续推进下一个；
// 只有全部项都走到终态（completed / failed / skipped）才算任务结束，
// 汇总成「已完成 x/y，其中 z 个失败」这种用户能看懂的结论。
func (w *Worker) advanceCanvasJob(job *model.Job, input, result map[string]any) error {
	index := canvasTargetIndex(input)
	if index < len(mustTargets(input)) {
		markTarget(input, index, "completed", "")
	}
	next := cloneMap(input)
	next["index"] = index + 1
	// 顶层 remoteTask 属于这一项，传下去会让下一项的指纹校验必挂。
	delete(next, "remoteTask")
	// results 汇总每项的产出记录（kind/model/usage），供扣费和任务中心展示。
	results, _ := input["results"].([]any)
	record := map[string]any{
		"kind": str(input[canvas.TargetTaskKind]), "model": result["model"],
		"usage": result["usage"], "nodeId": str(input[canvas.TargetNodeID]),
	}
	results = append(results, record)
	next["results"] = results
	// 乐观锁基准推进到当前版本：本项结果刚写回，版本号已经变了。
	if _, rev, err := w.projects.GetForWorker(job.ProjectID); err == nil {
		next["revision"] = float64(rev)
	}
	return w.requeueOrFinish(job.ID, next, canvas.TargetStatus)
}

// failCanvasTarget 记录当前项失败并推进到下一项（不终止整单）。
func (w *Worker) failCanvasTarget(job *model.Job, input map[string]any, msg string) error {
	index := canvasTargetIndex(input)
	markTarget(input, index, "failed", msg)
	next := cloneMap(input)
	next["index"] = index + 1
	delete(next, "remoteTask")
	if _, rev, err := w.projects.GetForWorker(job.ProjectID); err == nil {
		next["revision"] = float64(rev)
	}
	return w.requeueOrFinish(job.ID, next, canvas.TargetStatus)
}

// requeueOrFinish 落 input 并按是否还有剩余项决定 requeue / 收尾。
func (w *Worker) requeueOrFinish(jobID string, next map[string]any, statusKey string) error {
	targets, _ := next["targets"].([]any)
	index := canvasTargetIndex(next)
	raw, _ := json.Marshal(next)
	if err := w.store.SetJobInput(jobID, raw); err != nil {
		return err
	}
	if index >= len(targets) {
		return w.finishCanvasSummary(jobID, targets)
	}
	// 进度按「已处理项数」算。不是按成功数 —— 用户关心的是「还要等多久」，
	// 失败的项也算是「这一格已经过去了」。
	return w.store.RequeueBatch(jobID, index*100/len(targets))
}

// finishCanvasSummary 汇总画布任务结果。
//
// 文案规则（用户侧口径）：
//   - 全成功 → 直接 completed，不留 error 文案；
//   - 有失败 → **仍然 completed**，但 error 里写清「哪几个失败、为什么」。
//
// 为什么部分失败不写 failed：画布是多分支的，一条支路挂了另外 7 个节点
// 的产出都已经真实写回画布。整个任务标 failed 会让前端把那些已生成的图
// 也一起当「失败」处理（任务中心文案、重试按钮的语义全乱）。
// 用 completed + 明细文案，用户能精确看到「第 3 格视频失败了，图都出来了」。
func (w *Worker) finishCanvasSummary(jobID string, targets []any) error {
	status, msg := summarizeCanvasTargets(targets)
	return w.store.SetJobTerminal(jobID, status, 100, msg)
}

// summarizeCanvasTargets 把逐项状态汇总成 (任务状态, 文案)。
//
// 抽成纯函数是因为这段文案是用户唯一能看到的「这次跑到什么程度」，
// 写法错一个字（比如把 skipped 算成失败）就会让用户以为画了钱没出东西。
func summarizeCanvasTargets(targets []any) (string, string) {
	total, failed, skipped := 0, 0, 0
	var firstErr string
	for _, raw := range targets {
		t, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		total++
		switch str(t[canvas.TargetStatus]) {
		case "failed":
			failed++
			if firstErr == "" {
				firstErr = str(t[canvas.TargetError])
			}
		case "skipped":
			skipped++
		}
	}
	if failed == 0 && skipped == 0 {
		return "completed", ""
	}
	msg := "已完成 " + itoa(total-failed-skipped) + "/" + itoa(total) + " 个节点"
	if skipped > 0 {
		msg += "，" + itoa(skipped) + " 个因上游失败跳过"
	}
	if failed > 0 {
		msg += "，" + itoa(failed) + " 个失败"
		if firstErr != "" {
			msg += "：" + firstErr
		}
	}
	return "completed", msg
}

// mustTargets 取 targets 列表（不存在返回 nil）。
func mustTargets(input map[string]any) []any {
	t, _ := input["targets"].([]any)
	return t
}

// canvasNodeKindError 把画布节点执行错误转成用户能看懂的一句话。
//
// provider 抛出的原始错误常常是「HTTP 400：...」或服务商英文 message，
// 直接甩到画布节点上用户不知道该怎么办。这里只做**归类**，
// 不替换原始文案 —— 原始 message 附在后面，排查时才不会丢线索。
func canvasNodeKindError(nodeKind string, err error) error {
	var ae *apperr.AppError
	if asAppErr(err, &ae) {
		return err
	}
	label := nodeKind
	switch nodeKind {
	case "text":
		label = "文本"
	case "shot-breakdown":
		label = "分镜拆解"
	case "image", "imageEdit", "storyboard":
		label = "图片"
	case "video":
		label = "视频"
	case "audio":
		label = "配音"
	case "clip":
		label = "视频剪辑"
	case "timeline":
		label = "多轨剪辑"
	}
	return apperr.WithStatus(502, label+"节点生成失败："+err.Error())
}

func itoa(n int) string { return strconv.Itoa(n) }

// markCanvasNodeError 把失败写回节点自身（data.status=failed + data.error）。
//
// 为什么节点也要存错误：任务中心的 error 是「整单」视角的一段汇总文案，
// 用户在画布上盯着的是某一格。刷新页面后节点如果还显示「运行中」，
// 用户会一直等一个永远不会来的结果。这里把状态落进节点，画布重载即可如实显示。
//
// 写失败不影响任务推进：节点可能已被删除，或项目版本刚好被用户改动；
// 这种情况下任务本身还是要继续跑（错误已经在 targets[i] 里留了一份）。
func (w *Worker) markCanvasNodeError(job *model.Job, input map[string]any, msg string) error {
	nodeID := canvasNodeID(input)
	if nodeID == "" {
		return nil
	}
	jobInputMu.Lock()
	defer jobInputMu.Unlock()
	return w.projects.UpdateCanvasJob(job, func(project, _ map[string]any) error {
		node, _ := findCanvasNodeMap(project, nodeID)
		if node == nil || (str(input[canvas.TargetNodeKind]) != "" && str(input[canvas.TargetNodeKind]) != strOfNode(node, "kind")) {
			return nil
		}
		data, _ := node["data"].(map[string]any)
		if data == nil {
			data = map[string]any{}
			node["data"] = data
		}
		data["status"] = "failed"
		data["error"] = msg
		return nil
	})
}
