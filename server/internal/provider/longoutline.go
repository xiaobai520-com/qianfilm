package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// 本文件 1:1 移植原项目 server/long-outline.mjs：
// outlineBatch（>4 集每批 4 集分批）+ checkpointOutline。
// 目的：多集项目的大纲生成按批推进，避免一次输出全部集数被截断。

const outlineBatchSize = 4

// outlineSignature 对齐 outlineSignature(project)。
func outlineSignature(project map[string]any) string {
	seed := []any{
		strOf(project["title"]), strOf(project["prompt"]), strOf(project["inputMode"]),
		strOf(project["style"]), strOf(project["ratio"]), intOf(project["duration"]),
		strOf(project["language"]), intOf(project["episodeCount"]),
	}
	b, _ := json.Marshal(seed)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// outlineBatch 对齐 outlineBatch(project,checkpoint)。
// 返回本批要生成的 project 快照（episodeCount 限制为单批数量，携带 planning 上下文）。
func outlineBatch(project map[string]any, checkpoint map[string]any) map[string]any {
	episodeCount := intOf(project["episodeCount"])
	if episodeCount < 1 || episodeCount > 120 {
		panicStatus(400, "集数须为 1–120")
	}
	if checkpoint != nil {
		if strOf(checkpoint["signature"]) != outlineSignature(project) {
			panicStatus(409, "创作设置已变化，不能继续旧分批任务，请重新生成大纲")
		}
	}
	completed := episodeSliceOf(checkpoint["episodes"])
	if len(completed) >= episodeCount {
		panicStatus(409, "分批生成已经完成")
	}
	batchCount := outlineBatchSize
	if remaining := episodeCount - len(completed); remaining < batchCount {
		batchCount = remaining
	}
	planning := map[string]any{
		"totalEpisodes": episodeCount,
		"startEpisode":  len(completed) + 1,
	}
	var previousEpisodes []map[string]any
	for i, e := range completed {
		previousEpisodes = append(previousEpisodes, map[string]any{
			"number":  i + 1,
			"title":   strOf(e["title"]),
			"summary": truncate(strOf(e["script"]), 220),
		})
	}
	planning["previousEpisodes"] = previousEpisodes
	out := map[string]any{}
	for k, v := range project {
		out[k] = v
	}
	out["episodeCount"] = batchCount
	out["outline"] = strOf(checkpoint["outline"])
	out["planning"] = planning
	return out
}

// checkpointOutline 对齐 checkpointOutline(project,previous,result)。
//
// 集数不再判死：ValidateResult 已经按项目集数截断多余分集，模型写少一集
// （实测 glm-5.3-flash 会偶发）时这里继续累计，由 GenerateOutline 循环补生成。
// 只有「返回 0 集」才算异常——由 ValidateResult 抛错。
func checkpointOutline(project map[string]any, previous map[string]any, result map[string]any) map[string]any {
	batch := outlineBatch(project, previous)
	batchCount := intOf(batch["episodeCount"])
	resultEpisodes := episodeSliceOf(result["episodes"])
	// 模型一次给多了：只取本批需要的数量，多出来的丢掉，避免集数越滚越多。
	if len(resultEpisodes) > batchCount {
		resultEpisodes = resultEpisodes[:batchCount]
	}
	prevEpisodes := episodeSliceOf(previous["episodes"])
	allEpisodes := make([]any, 0, len(prevEpisodes)+len(resultEpisodes))
	for _, e := range prevEpisodes {
		allEpisodes = append(allEpisodes, e)
	}
	for _, e := range resultEpisodes {
		allEpisodes = append(allEpisodes, e)
	}
	return map[string]any{
		"signature": outlineSignature(project),
		"total":     intOf(project["episodeCount"]),
		"outline": func() string {
			if previous != nil && strOf(previous["outline"]) != "" {
				return strOf(previous["outline"])
			}
			return strOf(result["outline"])
		}(),
		"episodes": allEpisodes,
	}
}

// outlineTopUpProject 构造「续写剩余集数」的 project 快照。
//
// 与 outlineBatch 的区别：它不校验 checkpoint 签名、也不按 4 集切批，
// 而是直接把 episodeCount 设成剩余集数，并带上已完成分集作为上下文，
// 用于模型少写了集数时补齐（≤4 集项目同样适用）。
func outlineTopUpProject(project map[string]any, done []map[string]any, outline string, remaining int) map[string]any {
	if remaining < 1 {
		remaining = 1
	}
	var previousEpisodes []map[string]any
	for i, e := range done {
		prev := map[string]any{
			"number":  i + 1,
			"title":   strOf(e["title"]),
			"summary": truncate(strOf(e["script"]), 220),
		}
		previousEpisodes = append(previousEpisodes, prev)
	}
	planning := map[string]any{
		"totalEpisodes":    intOf(project["episodeCount"]),
		"startEpisode":     len(done) + 1,
		"previousEpisodes": previousEpisodes,
	}
	out := map[string]any{}
	for k, v := range project {
		out[k] = v
	}
	out["episodeCount"] = remaining
	out["outline"] = outline
	out["planning"] = planning
	return out
}

// episodeSliceOf 兼容 []any 与 []map[string]any 两种形态。
func episodeSliceOf(v any) []map[string]any {
	if arr, ok := v.([]any); ok {
		var out []map[string]any
		for _, e := range arr {
			if em, ok := e.(map[string]any); ok {
				out = append(out, em)
			}
		}
		return out
	}
	if arr, ok := v.([]map[string]any); ok {
		return arr
	}
	return nil
}
