package provider

import (
	"log"
	"strings"
)

// maxEpisodeShots 本集镜头数的产品上限。
//
// 必须和手工编辑接口的「本集最多 120 个镜头」保持一致（handler/shot.go、
// handler/editor.go、handler/canvas.go）：AI 生成的分镜最终落到同一套编辑、
// 批量生成和导出链路里，超过这个数的分镜在界面上既改不动也导不出。
const maxEpisodeShots = 120

// fitShotBudget 把镜头数压到 limit 以内，并同步修正分段起点。
//
// 为什么是「合并」而不是「报错」：模型多给几个镜头不是数据损坏。
// 提示词给的是本批预算（shotBudget 常见 4–8 个），模型偶尔多给一两个；
// 更关键的是 normalizeStoryboardResult 的自动拆镜会在这个数之上再放大一次——
// 也就是说「超限」经常是我们自己的拆镜造成的，却回头去判模型的罪。
// 以前的写法是直接 fail「镜头结果须包含 1–120 个镜头」：用户看到的上限
// （120）和真实上限（8）毫无关系，重试三次仍然失败，整集白跑。
//
// 合并只动版面，不删内容：描述拼接、对白按行拼接、入镜资产取并集、
// 出场安排/对白时间轴按前一镜的时长整体平移，任何一句台词都不会丢。
//
// 压不下去时（每对相邻镜头加起来都超过单段时长上限，或者第二镜正好是
// 分段起点）按原样返回：宁可多几个镜头，也不要把已经生成好的内容丢掉。
// 调用方拿到 changed=false 时不要因此判死任务。
func fitShotBudget(shots []map[string]any, starts []int, limit, maxSeconds int) ([]map[string]any, []int, bool) {
	if limit < 1 || len(shots) <= limit {
		return shots, starts, false
	}
	if maxSeconds < 1 {
		maxSeconds = 15
	}
	out := make([]map[string]any, len(shots))
	copy(out, shots)
	cur := append([]int{}, starts...)
	changed := false
	for len(out) > limit {
		best := -1
		bestCost := 0
		for i := 0; i+1 < len(out); i++ {
			// 不跨分段合并：第二镜是分段起点时跳过。跨段合并会把两段视频内容
			// 揉进一个分段请求，模型侧的画面连续性也没法保证。
			if intIn(cur, i+2) {
				continue
			}
			da, db := shotSeconds(out[i]), shotSeconds(out[i+1])
			if da+db > maxSeconds {
				continue
			}
			// 合并后这一镜的对白朗读时长必须仍装得进单段上限，否则 finalize
			// 会以「对白至少需要 N 秒」失败——那是我们合并出来的错，不该让用户背。
			floor := shotFloor(out[i]) + shotFloor(out[i+1])
			if floor+1 > maxSeconds {
				continue
			}
			// 优先合并对白最少的一对，把对白密集的镜头留给模型原本的切分。
			if best < 0 || floor < bestCost {
				best, bestCost = i, floor
			}
		}
		if best < 0 {
			break
		}
		out[best] = mergeShotPair(out[best], out[best+1], maxSeconds)
		out = append(out[:best+1], out[best+2:]...)
		cur = shiftStarts(cur, best+2)
		changed = true
	}
	if changed {
		log.Printf("[storyboard] 镜头数超过上限 %d，已合并相邻镜头到 %d 个（对白与入镜资产全部保留）",
			limit, len(out))
	}
	if len(out) > limit {
		log.Printf("[storyboard] 镜头数仍有 %d 个，超过上限 %d；已无安全的合并组合，按原样继续（不判死）",
			len(out), limit)
	}
	return out, cur, changed
}

// shotSeconds 返回镜头的估计时长（秒），下限 1 秒。
func shotSeconds(shot map[string]any) int {
	d := intOf(shot["duration"])
	if d < 1 {
		d = 1
	}
	return d
}

// shotFloor 返回该镜对白的朗读底线秒数。
func shotFloor(shot map[string]any) int {
	return dialogueSeconds(strOf(shot["dialogue"]))
}

// shiftStarts 删掉下标 removed（1 基）并把其后的分段起点整体前移一位。
// 调用方保证不合并分段起点，所以正常情况下不会命中 s==removed 的分支。
func shiftStarts(starts []int, removed int) []int {
	out := make([]int, 0, len(starts))
	for _, s := range starts {
		if s == removed {
			continue
		}
		if s > removed {
			s--
		}
		out = append(out, s)
	}
	return out
}

// mergeShotPair 把相邻的两个子镜头合并成一个，时长上限 maxSeconds。
// a 的字段优先（机位、时段、灯光、造型都保留先出现的那份），只把 b 里
// 「多了才补」的信息接在后面。
func mergeShotPair(a, b map[string]any, maxSeconds int) map[string]any {
	out := make(map[string]any, len(a)+4)
	for k, v := range a {
		out[k] = v
	}
	da, db := shotSeconds(a), shotSeconds(b)
	total := da + db
	if total > maxSeconds {
		total = maxSeconds
	}
	out["duration"] = total
	out["description"] = joinShotText(strOf(a["description"]), strOf(b["description"]), "；", 2000)
	out["dialogue"] = joinShotText(strOf(a["dialogue"]), strOf(b["dialogue"]), "\n", 4000)
	if ids := unionIDs(stringsOfAny(a["assetIds"]), stringsOfAny(b["assetIds"])); len(ids) > 0 {
		out["assetIds"] = ids
	}
	if looks := mergeLookMaps(a["appearanceSelections"], b["appearanceSelections"]); looks != nil {
		out["appearanceSelections"] = looks
	}
	if st, ok := mergeStaging(a["staging"], b["staging"], da, total); ok {
		out["staging"] = st
	}
	if strOf(out["timeOfDay"]) == "" {
		out["timeOfDay"] = strOf(b["timeOfDay"])
	}
	if strOf(out["lighting"]) == "" {
		out["lighting"] = strOf(b["lighting"])
	}
	return out
}

// joinShotText 拼接两段文本。完全相同（模型在相邻镜里复述了同一句）时不重复拼。
func joinShotText(a, b, sep string, maxLen int) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return truncate(b, maxLen)
	case b == "":
		return truncate(a, maxLen)
	case strings.Contains(a, b):
		return truncate(a, maxLen)
	case strings.Contains(b, a):
		return truncate(b, maxLen)
	}
	return truncate(a+sep+b, maxLen)
}

// stringsOfAny 读取 id 列表：decode 出来的是 []string，JSON 反序列化的是 []any，
// 两种都要认（stringSliceOf 只认 []any，合并时会把资产 id 整片丢掉）。
func stringsOfAny(v any) []string {
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, x := range arr {
			out = append(out, strOf(x))
		}
		return out
	}
	return nil
}

// unionIDs 去重合并两组 id，保持出现顺序。
func unionIDs(a, b []string) []any {
	seen := map[string]bool{}
	out := make([]any, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, id := range list {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// mergeLookMaps 合并造型选择：同一角色两套造型时保留 a（先出现）的那套。
func mergeLookMaps(a, b any) map[string]any {
	am, _ := a.(map[string]any)
	bm, _ := b.(map[string]any)
	if len(am) == 0 && len(bm) == 0 {
		return nil
	}
	out := make(map[string]any, len(am)+len(bm))
	for k, v := range bm {
		out[k] = v
	}
	for k, v := range am {
		out[k] = v
	}
	return out
}

// mergeStaging 合并出场安排：b 的时间轴整体后移 shift 秒，并夹到 total 秒内。
func mergeStaging(a, b any, shift, total int) (map[string]any, bool) {
	am, _ := a.(map[string]any)
	bm, _ := b.(map[string]any)
	if am == nil && bm == nil {
		return nil, false
	}
	out := make(map[string]any, len(am)+2)
	for k, v := range am {
		out[k] = v
	}
	if strOf(out["timeOfDay"]) == "" {
		out["timeOfDay"] = strOf(bm["timeOfDay"])
	}
	if strOf(out["lighting"]) == "" {
		out["lighting"] = strOf(bm["lighting"])
	}
	entries := append(timedRowsOf(am["entries"], 0, total), timedRowsOf(bm["entries"], shift, total)...)
	speech := append(timedRowsOf(am["speech"], 0, total), timedRowsOf(bm["speech"], shift, total)...)
	out["entries"] = entries
	out["speech"] = speech
	return out, true
}

// timedRowsOf 复制一份带 start/end 的行，并把时间整体后移 shift 秒、夹到 total 内。
func timedRowsOf(v any, shift, total int) []map[string]any {
	var items []map[string]any
	switch arr := v.(type) {
	case []map[string]any:
		items = arr
	case []any:
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				items = append(items, m)
			}
		}
	}
	out := make([]map[string]any, 0, len(items))
	limit := float64(total)
	for _, item := range items {
		row := make(map[string]any, len(item))
		for k, val := range item {
			row[k] = val
		}
		if _, ok := row["start"]; ok {
			row["start"] = round3(clampFloat(floatOf(row["start"])+float64(shift), 0, limit))
		}
		if _, ok := row["end"]; ok {
			row["end"] = round3(clampFloat(floatOf(row["end"])+float64(shift), 0, limit))
		}
		out = append(out, row)
	}
	return out
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
