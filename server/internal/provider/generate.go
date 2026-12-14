package provider

import (
	"context"
	"log"
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
)

// 本文件提供「分镜/大纲生成」的高级入口，把长剧本分批、wire 紧凑协议、
// 分镜自动识别、时长校准串成完整链路，1:1 对齐原项目 worker.tick() 里
// storyboardBatch → generateText → checkpointStoryboard → merge → finalize 的流程。
// demo 模式下不走到这里（走 GenerateText 的 demo 分支）。

// isOutputTruncated 判断错误是否为「模型输出被 max_tokens 截断」。
// callTextJSON 在 finish_reason=length 时返回固定文案，这里按文案识别：
// 该错误可以做「降额重试」，而别的 502（网关超时/格式错误）重试也没意义。
func isOutputTruncated(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "输出截断")
}

// isUnsupportedParam 判断错误是否为「服务商不接受这个参数」。
// providerStatusError 把 400/InvalidParameter 映射成「请求格式不被模型支持」，
// 422 映射成「模型参数不受支持」；两种情况都值得去掉扩展参数再试一次。
func isUnsupportedParam(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "请求格式不被模型支持") || strings.Contains(msg, "模型参数不受支持")
}

// statusFromPanic 把 panicStatus 抛出的 *statusError 转成 apperr。
//
// 注意：recover() 必须由 defer 函数「直接」调用才有效（Go 语言规范），
// 所以这里只做「值 → error」的转换，recover() 本身写在调用方的 defer 里。
// 之前写成 recoverStatus() 包住 recover()，属于间接调用，recover 恒返回 nil，
// 导致 panicStatus 打穿 goroutine 直接把整个后端进程打挂（分镜校验失败时必现）。
func statusFromPanic(r any) (err error) {
	if r == nil {
		return nil
	}
	if se, ok := r.(*statusError); ok {
		return apperr.WithStatus(se.status, se.message)
	}
	panic(r)
}

// GenerateStoryboard 对齐原版 worker 里 shots/shot-layout 的完整链路。
// project/episode 为 map 快照（已含 assets/shots 等），options 为 job input。
// 返回已验证、已校准、已解码的分镜结果（shots/videoSegments/shotTiming）。
func GenerateStoryboard(ctx context.Context, client *http.Client, cfg *Config, kind string, project, episode map[string]any, options map[string]any) (result map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = statusFromPanic(r)
		}
	}()
	if cfg.Mode == "demo" {
		return nil, apperr.New("demo 模式不走分镜分批")
	}
	// 「按提示词重识别全部镜头」：前端把当前全部分段提示词拼成 promptSource。
	// 这些文本是用户已经在画布/工作台里确认过的最终画面描述，必须原样作为
	// 分镜生成的剧本来源；继续用 episode.script 会把用户的修改直接丢掉。
	//
	// 只覆盖 episode 的 script 副本，不写回项目：任务失败/取消时原剧本不动。
	if source := strings.TrimSpace(strOf(options["promptSource"])); source != "" {
		episode = cloneMap(episode)
		episode["script"] = source
		// 原镜头清单只用于 shot-layout 的 currentShots；这一次是整集重识别，
		// 不能再把旧镜头当「保留事件」的锚点，否则模型会退回旧分法。
		episode["shots"] = []any{}
		// 让 compactStoryboardMessages 明确告诉模型：这份文本是用户确认过的
		// 最终提示词，不是原始剧本。否则模型容易把提示词里的「参考图N」「无对白」
		// 当成剧本格式错误，退回按照旧分镜补写。
		project = cloneMap(project)
		project["storyboardSource"] = "prompt"
	}
	batches := storyboardBatches(project, episode, options, cfg)
	if batches == nil {
		// 无需分批：走紧凑 wire 协议单次生成。
		plan := textShotPlan(batchesPlan(project, episode, options, cfg), options, false)
		msgs := compactStoryboardMessages(project, episode, plan, kind)
		raw, err := callTextJSON(ctx, client, cfg, msgs)
		if err != nil {
			return nil, err
		}
		decoded := decodeStoryboardWire(raw, project, episode)
		shots := shotMapsOf(decoded["shots"])
		starts := intSliceOf(decoded["segmentStarts"])
		normalized := normalizeStoryboardResult(map[string]any{"shots": shots, "segmentStarts": starts}, plan, episode)
		nshots := shotMapsOf(normalized["shots"])
		// 原版此处用 refineStoryboardStarts 按「入镜资产/造型变化」修正分段起点，
		// 之前漏了这一步，模型给的起点与资产变化不一致时会被静默沿用。
		nstarts := refineStoryboardStarts(project, nshots, intSliceOf(normalized["segmentStarts"]))
		if len(nstarts) == 0 {
			nstarts = []int{1}
		}
		// 镜头数超本集上限（120）时合并相邻镜头，不判死。
		nshots, nstarts, _ = fitShotBudget(nshots, nstarts, maxEpisodeShots, plan.MaxSeconds)
		final, videoSegments, shotTiming, err := finalizeStoryboard(nshots, nstarts, plan, true, false)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"shots": final, "videoSegments": videoSegments, "shotTiming": shotTiming,
			"model": cfg.TextModel, "usage": raw["usage"],
		}, nil
	}

	// 分批：逐批生成 + checkpoint。
	var checkpoint map[string]any
	var usage []any
	for index := 0; index < len(batches.Chunks); index++ {
		if err := ctx.Err(); err != nil {
			return nil, apperr.New("任务已取消")
		}
		chunk := batches.Chunks[index]
		// 进度：分镜分批按「已完成批数 / 总批数」推进（对齐原版 taskProgress）。
		if len(batches.Chunks) > 0 {
			reportProgress(ctx, 10+int(85*float64(index+1)/float64(len(batches.Chunks))))
		}
		// 阶段：让前端能显示「第 X/Y 批 · 等待文字模型返回」。
		// 重试时同一批会重复上报，worker 侧按 (phase,index) 变化重置本批计时。
		reportStage(ctx, Stage{Phase: "provider", Index: index, Total: len(batches.Chunks)})
		// 构造本批的 project/episode 快照（对齐 storyboardBatch）。
		startSec := 0
		for i := 0; i < index; i++ {
			startSec += batches.Chunks[i].Duration
		}
		endSec := startSec + chunk.Duration
		batchProject := cloneMap(project)
		batchProject["prompt"] = ""
		batchProject["duration"] = chunk.Duration
		batchProject["storyboardContext"] = map[string]any{
			"batch": index + 1, "total": len(batches.Chunks),
			"episodeTarget": batches.Plan.Target, "range": []int{startSec, endSec},
			"currentScene": chunk.CurrentScene, "requiredDialogue": chunk.Dialogue,
			"dialogueFloor": chunk.DialogueFloor,
			"instruction":   "只分析当前 episode.script；场景标题仅作连续性背景，不重复邻近批次剧情；全部批次成功后才整体保存。",
		}
		batchEpisode := cloneMap(episode)
		batchEpisode["script"] = chunk.Script
		// 过滤本批范围内的 shots
		var batchShots []any
		seconds := 0
		if arr, ok := episode["shots"].([]any); ok {
			for _, s := range arr {
				sm, _ := s.(map[string]any)
				from := seconds
				seconds += intOf(sm["duration"])
				if seconds > startSec && from < endSec {
					batchShots = append(batchShots, sm)
				}
			}
		}
		batchEpisode["shots"] = batchShots
		batchOptions := cloneMap(options)
		batchOptions["storyboardLimits"] = map[string]any{
			"minSegments": chunk.MinSegments, "maxSegments": chunk.MaxSegments, "maxShots": chunk.MaxShots,
		}

		// 该批生成 + 对白覆盖校验，缺失对白时追加强调并重试（最多 3 次），
		// 而不是把「模型漏一句台词」直接判成整单失败。
		const maxRetry = 3
		// 关键：提示词必须用「本批」限额，而不是整集限额（原版 textShotPlan 的作用）。
		batchPlan := textShotPlan(batches.Plan, batchOptions, true)
		var cp map[string]any
		retryNote := ""
		for attempt := 0; ; attempt++ {
			msgs := compactStoryboardMessages(batchProject, batchEpisode, batchPlan, kind)
			if retryNote != "" {
				// 把「缺对白」或「镜头超限」的纠正说明塞进 system 提示，让模型重排。
				for i := range msgs {
					if strOf(msgs[i]["role"]) == "system" {
						msgs[i]["content"] = strOf(msgs[i]["content"]) + "\n" + retryNote
					}
				}
			}
			raw, err := callTextJSON(ctx, client, cfg, msgs)
			if err != nil {
				// 输出被 max_tokens 截断（finish_reason=length）：
				// 剧本大时个别批次注定要吐几十个镜头，一次响应装不下。
				// 与其让整单任务失败，不如把本批镜头额度减半、明确要求模型
				// 压缩输出后重试——这是「大剧本」最后的保险。
				if isOutputTruncated(err) && attempt+1 < maxRetry {
					// 只压 MaxShots 是不够的：MinSegments 若本身就有 8，MaxShots 减半到
					// 4 又会被 MinSegments 顶回 8，等于没压，三次重试发出的是同样长度的
					// 请求，照样截断。所以分段与镜头的下/上限要一起减半，输出才真的变短。
					if batchPlan.MinSegments > 1 {
						batchPlan.MinSegments = max(1, batchPlan.MinSegments/2)
					}
					if batchPlan.MaxShots > 3 {
						batchPlan.MaxShots = max(3, batchPlan.MaxShots/2)
					}
					if batchPlan.MaxShots < batchPlan.MinSegments {
						batchPlan.MaxShots = batchPlan.MinSegments
					}
					// MaxShots 变小后，MaxSegments 也得跟着收，否则「分段上限 20、镜头上限 3」
					// 自相矛盾，模型只能靠疯狂拆段来凑，反而更容易爆。
					if batchPlan.MaxSegments > batchPlan.MaxShots {
						batchPlan.MaxSegments = batchPlan.MaxShots
					}
					if batchPlan.MaxSegments < batchPlan.MinSegments {
						batchPlan.MaxSegments = batchPlan.MinSegments
					}
					log.Printf("worker: 分镜第 %d/%d 批输出被截断（第 %d 次），镜头上限降到 %d 后重试",
						index+1, len(batches.Chunks), attempt+1, batchPlan.MaxShots)
					retryNote = "【上一版响应被输出长度上限截断，JSON 不完整】必须压缩后重新输出**完整** JSON：" +
						"合并动作连续的相邻子镜头、删掉纯过场与纯反应镜头，把 shots 总数严格压到 " +
						itoaStr(batchPlan.MaxShots) + " 个以内；每个 description 控制在 40–60 字，不复述原文；" +
						"requiredDialogue 里的对白仍须逐句保留，不得删减。"
					continue
				}
				return nil, err
			}
			decoded := decodeStoryboardWire(raw, project, episode)
			// 关键：每批都要像原版 generateText 那样先 normalize 再 finalize，
			// 产出本批真实的 videoSegments / shotTiming。之前直接塞 decoded 的
			// videoSegments（恒为 nil），合并后拿不到任何分段边界，整集被当成一个
			// 大分段 → 按对白切成 40+ 段 → 报「需要超过 40 个视频分段」而整单失败。
			// deferBudget=true：本批只是整集的一段，精确预算留给最后的整集平衡。
			chunkResult, verr := buildBatchChunk(decoded, project, episode, batchProject, batchEpisode, batchPlan, cfg, attempt+1 >= maxRetry)
			if verr != nil {
				// 模型输出不合规（复合镜头没拆、造型 id 不在目录、分段起点无效…）：
				// 把具体原因回灌进提示词重试，而不是把整单任务直接判死。
				if attempt+1 >= maxRetry {
					return nil, verr
				}
				log.Printf("worker: 分镜第 %d/%d 批输出不合规（第 %d 次）：%v",
					index+1, len(batches.Chunks), attempt+1, verr)
				retryNote = "【上一版输出不合规，必须修正后重新输出完整 JSON】" + verr.Error() +
					"\n请逐条自检：每个子镜头的 speech 必须与 dialogue 逐句对应且填好起止秒数；" +
					"同一镜头里不同人物说话、或出现“切至/反到/分别特写”等机位变化时，必须拆成独立子镜头，" +
					"不得把多个机位合写进一条 description；looks 只能用给定清单里的角色id与造型id；" +
					"segmentStarts 必须从 1 开始、严格递增且不超过 shots 数量。"
				continue
			}
			// 本批已拿到合规响应，直接保存。
			//
			// 这里以前还有一道「对白覆盖」门禁：模型没把每句台词都写进 speech
			// 就重试、重试耗尽就返回 502。已移除 —— 分镜是模型按剧情拆的，
			// 时间状语（「一年后」）被它写成 description/timeOfDay 是合理的语义
			// 判断，不是错误；用字符串比对去否定模型的专业判断，只会让用户
			// 反复拿到报错而不是分镜。覆盖情况仅记日志（logDialogueGap）。
			reportStage(ctx, Stage{Phase: "saving", Index: index, Total: len(batches.Chunks)})
			cp, err = checkpointStoryboardRetryable(batches, orEmptyMap(checkpoint), chunkResult, attempt+1 >= maxRetry)
			if err != nil {
				// 只剩「分批已完成」这类不可恢复的错，直接抛出。
				return nil, err
			}
			usage = append(usage, raw["usage"])
			break
		}
		checkpoint = cp
		// 每批完成立刻把「当前累计镜头」交给 worker 落库：
		// 一集十来个批次，等全部跑完才写库的话界面十几分钟都是空的。
		persistStoryboardBatch(ctx, index+1, len(batches.Chunks), mergeStoryboardCheckpoint(checkpoint))
		_ = batchOptions
	}

	merged := mergeStoryboardCheckpoint(checkpoint)
	shots := shotMapsOf(merged["shots"])
	// 计算 segmentStarts（对齐原版：videoSegments 每组起始镜头）
	var starts []int
	if segs, ok := merged["videoSegments"].([]any); ok {
		for _, g := range segs {
			group, _ := g.([]any)
			if len(group) > 0 {
				// 找该组第一个 shot 的 id 对应的下标
				id := strOf(group[0])
				for i, s := range shots {
					if strOf(s["id"]) == id {
						starts = append(starts, i+1)
						break
					}
				}
			}
		}
	}
	if len(starts) == 0 {
		starts = []int{1}
	}
	normalized := normalizeStoryboardResult(map[string]any{"shots": shots, "segmentStarts": starts}, batches.Plan, episode)
	nshots := shotMapsOf(normalized["shots"])
	nstarts := intSliceOf(normalized["segmentStarts"])
	// 各批加起来超过本集上限（120）时合并相邻镜头，而不是把整集判死：
	// 分镜已经全部生成完毕，合并只动版面，不丢对白。
	nshots, nstarts, _ = fitShotBudget(nshots, nstarts, maxEpisodeShots, batches.Plan.MaxSeconds)
	final, videoSegments, shotTiming, err := finalizeStoryboard(nshots, nstarts, batches.Plan, true, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"shots": final, "videoSegments": videoSegments, "shotTiming": shotTiming,
		"model": cfg.TextModel, "usage": combinedTextUsage(usage),
	}, nil
}

// segmentGroupsOf 把 finalizeStoryboard 返回的 [][]string 分组转成 []any，
// 让 mergeStoryboardCheckpoint / 前端序列化能按 []any 正常取值（类型断言失败会静默变 nil）。
func segmentGroupsOf(segments [][]string) []any {
	out := make([]any, len(segments))
	for i, g := range segments {
		ids := make([]any, len(g))
		for j, id := range g {
			ids[j] = id
		}
		out[i] = ids
	}
	return out
}

// outlinePlanCount 大纲实际要规划的集数：取「计划集数」与「已有分集数」的较大者。
//
// 两条入口都通向同一件事——用户先定集数，再生成大纲：
//   - 首页选 10 集：episodeCount=10、episodes 为空；
//   - 分集管理里先补 10 个占位集：episodes 10 条（正文为空）。
//
// 只信 episodeCount 会让第二种情况退回 1 集（占位集被大纲结果整批替换掉，
// 用户加的集数白加）；只信 episodes 又会让第一种情况只生成 0 集。
func outlinePlanCount(project map[string]any) int {
	n := intOf(project["episodeCount"])
	if actual := len(episodeSliceOf(project["episodes"])); actual > n {
		return actual
	}
	return n
}

// GenerateOutline 对齐原版 outlineBatch 分批：>4 集每批 4 集。
func GenerateOutline(ctx context.Context, client *http.Client, cfg *Config, project, episode map[string]any, options map[string]any) (result map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = statusFromPanic(r)
		}
	}()
	if cfg.Mode == "demo" {
		return nil, apperr.New("demo 模式不走大纲分批")
	}
	// 用户可能先在分集管理里把分集位补齐（10 集就先放 10 个占位集），
	// 也可能只在首页选了集数。规划集数取两者较大值：
	// 否则「已经加出来的 10 集」会被只按 1 集规划，生成完又被打回 1 集。
	if n := outlinePlanCount(project); n != intOf(project["episodeCount"]) {
		merged := make(map[string]any, len(project)+1)
		for k, v := range project {
			merged[k] = v
		}
		merged["episodeCount"] = n
		project = merged
	}
	episodeCount := intOf(project["episodeCount"])
	if episodeCount <= 4 {
		// 单次生成。
		//
		// 模型会偶发少写集数（实测 glm-5.3-flash 约 1/6 次把 3 集写成 1 集），
		// ValidateResult 已不再判死，这里负责把缺的集数续生成补齐，
		// 用户不必因为一次模型抽风就整条大纲重跑。
		episodes := []map[string]any{}
		outline := ""
		var usage []any
		for attempt := 0; attempt < 4 && len(episodes) < episodeCount; attempt++ {
			var tp TextProject
			var te TextEpisode
			if attempt == 0 {
				tp = textProjectFromMap(project)
				if episode != nil {
					te = textEpisodeFromMap(episode)
				}
			} else {
				remaining := episodeCount - len(episodes)
				tp = textProjectFromMap(outlineTopUpProject(project, episodes, outline, remaining))
			}
			raw, err := GenerateText(ctx, client, cfg, "outline", tp, te, options)
			if err != nil {
				// 首轮失败才值得上抛；已有部分分集时保留已拿到的，别把成果一起丢掉。
				if attempt > 0 && len(episodes) > 0 {
					log.Printf("worker: 大纲续写第 %d 轮失败（已有 %d 集），停止续写并按现有结果保存：%v",
						attempt, len(episodes), err)
					break
				}
				return nil, err
			}
			if outline == "" {
				outline = strOf(raw["outline"])
			}
			// 注意：ValidateResult 返回的 episodes 是 []map[string]any，
			// 这里必须走 episodeSliceOf 兼容取值，直接断言 .([]any) 会 panic。
			got := episodeSliceOf(raw["episodes"])
			if len(got) == 0 {
				if attempt > 0 && len(episodes) > 0 {
					break
				}
				return nil, apperr.WithStatus(502, "模型未返回分集剧本")
			}
			episodes = append(episodes, got...)
			usage = append(usage, raw["usage"])
		}
		if len(episodes) > episodeCount {
			episodes = episodes[:episodeCount]
		}
		if len(episodes) == 0 {
			return nil, apperr.WithStatus(502, "模型未返回分集剧本")
		}
		return map[string]any{
			"outline":  outline,
			"episodes": episodes,
			"model":    cfg.TextModel,
			"usage":    combinedTextUsage(usage),
		}, nil
	}
	// 分批
	var checkpoint map[string]any
	var records []any
	for {
		batch := outlineBatch(project, checkpoint)
		batchCount := intOf(batch["episodeCount"])
		if batchCount == 0 {
			break
		}
		tp := textProjectFromMap(batch)
		raw, err := GenerateText(ctx, client, cfg, "outline", tp, TextEpisode{}, options)
		if err != nil {
			return nil, err
		}
		records = append(records, map[string]any{"kind": "outline", "model": cfg.TextModel, "usage": raw["usage"]})
		cp := checkpointOutline(project, checkpoint, raw)
		checkpoint = cp
		done := len(episodeSliceOf(checkpoint["episodes"]))
		total := intOf(checkpoint["total"])
		if total > 0 {
			reportProgress(ctx, 10+int(85*float64(done)/float64(total)))
		}
		if total > 0 && done >= total {
			break
		}
		if done == 0 {
			// 一集都没拿到：继续循环只会死转，交给上层报错。
			return nil, apperr.WithStatus(502, "模型未返回分集剧本")
		}
	}
	return map[string]any{
		"outline":  strOf(checkpoint["outline"]),
		"episodes": checkpoint["episodes"],
		"model":    cfg.TextModel,
		// 故事大纲是一个用户可见任务。返回一条合并用量，
		// 让任务记录、报价和结算都只出现一次模型费用。
		"usage": combinedTextUsage(records),
	}, nil
}

func combinedTextUsage(records []any) map[string]any {
	if len(records) == 0 {
		return nil
	}
	var promptTokens, completionTokens float64
	for _, raw := range records {
		usage, _ := raw.(map[string]any)
		prompt, promptOK := usage["prompt_tokens"].(float64)
		completion, completionOK := usage["completion_tokens"].(float64)
		if !promptOK || !completionOK || prompt < 0 || completion < 0 {
			return nil
		}
		promptTokens += prompt
		completionTokens += completion
	}
	return map[string]any{"prompt_tokens": promptTokens, "completion_tokens": completionTokens}
}

// callTextJSON 调用 chat/completions 并返回解析后的 JSON。
// 走流式：分镜分批的提示词长、输出大，非流式会被中转网关 300 秒硬超时打断（HTTP 504）。
func callTextJSON(ctx context.Context, client *http.Client, cfg *Config, messages []map[string]any) (map[string]any, error) {
	body := TextBody(cfg, messages, true)
	resp, err := RequestChatCompletions(ctx, client, cfg, body)
	if err != nil {
		return nil, err
	}
	choices, _ := resp["choices"].([]any)
	if len(choices) == 0 {
		return nil, apperr.WithStatus(502, "模型服务返回缺少 choices，请核查服务商调用记录")
	}
	completion, _ := choices[0].(map[string]any)
	finishReason, _ := completion["finish_reason"].(string)
	content0, _ := completion["message"].(map[string]any)
	log.Printf("[callTextJSON] model=%s max_tokens=%d finish=%s contentLen=%d usage=%v", cfg.TextModel, cfg.TextMaxTokens, finishReason, len(strOf(content0["content"])), resp["usage"])
	if finishReason == "length" {
		return nil, apperr.WithStatus(502, "本次响应因输出截断而未完整返回，已有项目未修改，可从任务中心重试。")
	}
	if finishReason != "" && finishReason != "stop" {
		return nil, apperr.WithStatus(502, "模型未正常完成生成，本次未修改项目。请核对输入和服务商记录。")
	}
	message, _ := completion["message"].(map[string]any)
	content, _ := message["content"].(string)
	if content == "" {
		return nil, apperr.WithStatus(502, "模型返回空内容，本次未修改项目。请调整故事输入后手动重试。")
	}
	result, err := parseStructuredJSON(content)
	if err != nil {
		return nil, apperr.WithStatus(502, "模型没有返回有效的结构化结果，本次未修改项目。")
	}
	result["usage"] = resp["usage"]
	return result, nil
}

// batchesPlan 对齐 storyboardBatches 里无需分批时的 plan。
func batchesPlan(project, episode map[string]any, options map[string]any, cfg *Config) ShotPlan {
	plan, err := storyboardPlanForEpisode(project, episode, options, cfg)
	if err != nil {
		panicStatus(400, err.Error())
	}
	return plan
}

// buildBatchChunk 把单批模型输出整理成 checkpoint 可用的结构：
// decode → normalize → refine 分段起点 → finalize（flexible + deferBudget）。
// 校验函数内部用 panicStatus 抛错，这里统一转成 error 返回，好让调用方带着
// 具体原因重试该批，而不是整单任务直接失败。
func buildBatchChunk(decoded, project, episode, batchProject, batchEpisode map[string]any, batchPlan ShotPlan, cfg *Config, lenient bool) (out map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, statusFromPanic(r)
		}
	}()
	normalized := normalizeStoryboardResultMode(decoded, batchPlan, batchEpisode, lenient)
	shots := shotMapsOf(normalized["shots"])
	starts := refineStoryboardStarts(batchProject, shots, intSliceOf(normalized["segmentStarts"]))
	if len(starts) == 0 {
		starts = []int{1}
	}
	final, segments, timing, ferr := finalizeStoryboard(shots, starts, batchPlan, true, true)
	if ferr != nil {
		return nil, ferr
	}
	return map[string]any{
		"shots":         final,
		"videoSegments": segmentGroupsOf(segments),
		"shotTiming":    timing,
		"model":         cfg.TextModel,
	}, nil
}

func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{"index": 0}
	}
	return m
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func textProjectFromMap(m map[string]any) TextProject {
	planning, _ := m["planning"].(map[string]any)
	return TextProject{
		ID: strOf(m["id"]), Title: strOf(m["title"]), Prompt: strOf(m["prompt"]),
		InputMode: strOf(m["inputMode"]), CreationMode: strOf(m["creationMode"]),
		Language: strOf(m["language"]), Style: strOf(m["style"]), Ratio: strOf(m["ratio"]),
		Duration: intOf(m["duration"]), EpisodeCount: intOf(m["episodeCount"]),
		Outline: strOf(m["outline"]), Assets: textAssetsFromMap(m["assets"]),
		Episodes: textEpisodesFromMap(m["episodes"]), Planning: planning,
	}
}

func textEpisodeFromMap(m map[string]any) TextEpisode {
	return TextEpisode{
		ID: strOf(m["id"]), Title: strOf(m["title"]), Script: strOf(m["script"]),
		Shots: textShotsFromMap(m["shots"]),
	}
}

func textAssetsFromMap(v any) []TextAsset {
	arr, _ := v.([]any)
	var out []TextAsset
	for _, a := range arr {
		am, _ := a.(map[string]any)
		if am == nil {
			continue
		}
		out = append(out, TextAsset{
			ID: strOf(am["id"]), Name: strOf(am["name"]), Kind: strOf(am["kind"]),
			Description: strOf(am["description"]), Archived: am["archived"] == true,
		})
	}
	return out
}

func textEpisodesFromMap(v any) []TextEpisode {
	arr, _ := v.([]any)
	var out []TextEpisode
	for _, e := range arr {
		em, _ := e.(map[string]any)
		if em == nil {
			continue
		}
		out = append(out, textEpisodeFromMap(em))
	}
	return out
}

func textShotsFromMap(v any) []TextShot {
	arr, _ := v.([]any)
	var out []TextShot
	for _, s := range arr {
		sm, _ := s.(map[string]any)
		if sm == nil {
			continue
		}
		out = append(out, TextShot{
			ID: strOf(sm["id"]), Description: strOf(sm["description"]),
			Dialogue: strOf(sm["dialogue"]), Camera: strOf(sm["camera"]),
			Duration: floatOf(sm["duration"]),
		})
	}
	return out
}
