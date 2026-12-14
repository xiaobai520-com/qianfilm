package provider

import (
	"log"
	"math"
	"regexp"
	"strings"
)

// 台词太长、一个镜头说不完一个分段时，替模型把这一镜按句拆开。
//
// 背景：单段视频最长 15 秒（plan.MaxSeconds），而对白朗读时长是按字数算的
// （dialogueSeconds：中文 4 字/秒 + 标点停顿）。一句 60 字以上的台词就超过 15 秒，
// 原来的代码在这里直接判死：
//
//	第 8 个子镜头的对白至少需要 17 秒，超过当前分段最长 15 秒；
//	请将长对白按句分镜或扩大分段范围，已有内容未修改
//
// 问题是：提示词里早就写了「长对白要按句拆镜头」，模型不一定照做；拆不动时
// 三次重试发出的是同样的请求，结果一模一样，整集白跑。而这件「按句分镜」的
// 事对代码来说完全可做——文案里让用户自己做的事，我们直接做掉：
// 按行、按句、必要时按字拆成多个子镜头，一句台词都不删，只在段内多切一刀。
//
// 拆出来的子镜头保留原镜的全部视觉信息（描述、机位、造型、入镜资产、时段、灯光），
// 出场安排按时间比例切到各自的子镜头里，分段起点整体后移。
func splitLongDialogueShots(shots []map[string]any, starts []int, maxSeconds int) ([]map[string]any, []int) {
	if maxSeconds < 1 {
		maxSeconds = 15
	}
	if len(shots) == 0 {
		return shots, starts
	}
	extra := make(map[int]int, 2) // 原 1 基下标 → 多出来的镜头数
	out := make([]map[string]any, 0, len(shots))
	for i, s := range shots {
		parts := splitShotDialogue(s, maxSeconds)
		out = append(out, parts...)
		if len(parts) > 1 {
			extra[i+1] = len(parts) - 1
		}
	}
	if len(extra) == 0 {
		return shots, starts
	}
	// 分段起点：被拆镜头之前的起点不动，之后的整体后移；正好落在被拆镜头上的
	// 起点仍指向它的第一个子镜头（分段边界不变）。
	shifted := make([]int, 0, len(starts))
	for _, v := range starts {
		add := 0
		for idx, k := range extra {
			if idx < v {
				add += k
			}
		}
		shifted = append(shifted, v+add)
	}
	log.Printf("[storyboard] 有 %d 个子镜头的对白超过单段 %d 秒，已按句拆成 %d 个镜头（台词全部保留）",
		len(extra), maxSeconds, len(out))
	return out, shifted
}

// splitShotDialogue 把一镜的对白拆成若干段，每段朗读时长不超过 maxSeconds。
// 不需要拆时原样返回（同一个 map，不改调用方数据）。
func splitShotDialogue(shot map[string]any, maxSeconds int) []map[string]any {
	text := strOf(shot["dialogue"])
	floor := dialogueSeconds(text)
	if floor <= maxSeconds {
		return []map[string]any{shot}
	}
	parts := dialogueParts(text, maxSeconds)
	if len(parts) < 2 {
		return []map[string]any{shot}
	}

	// 原始时长与各段台词时长的比例，用来把出场安排切到对应的时间窗。
	total := 0.0
	floors := make([]int, len(parts))
	for i, p := range parts {
		floors[i] = dialogueSeconds(p)
		total += float64(floors[i])
	}
	origSeconds := float64(shotSeconds(shot))
	if origSeconds < total {
		origSeconds = total
	}

	out := make([]map[string]any, 0, len(parts))
	acc := 0.0
	for i, text := range parts {
		d := floors[i]
		if d < 1 {
			d = 1
		}
		if d > maxSeconds {
			d = maxSeconds
		}
		from := origSeconds * acc / total
		acc += float64(floors[i])
		to := origSeconds * acc / total

		part := make(map[string]any, len(shot)+2)
		for k, v := range shot {
			part[k] = v
		}
		part["dialogue"] = text
		part["duration"] = d
		if i == 0 {
			// 第一段沿用原 id，后面几段换新 id（videoSegments 用 id 串分段，
			// 同一集里不能出现重复 id）。
			part["description"] = strOf(shot["description"])
		} else {
			part["id"] = newID()
			desc := strOf(shot["description"])
			if desc != "" {
				part["description"] = desc + "（同前镜头，对白接续）"
			}
		}
		if stage, ok := shot["staging"]; ok && stage != nil {
			if sliced := sliceStaging(stage, from, to); sliced != nil {
				part["staging"] = sliced
			}
		}
		out = append(out, part)
	}
	return out
}

// dialogueParts 把一段对白拆成「每段都不超过 maxSeconds」的若干段。
//
// 优先级：整行 → 句子 → 按字硬拆。台词里的说话人前缀（「陈默：」）会补到
// 后续每一段前面，否则拆完之后没人知道是谁在说。
func dialogueParts(text string, maxSeconds int) []string {
	if dialogueSeconds(text) <= maxSeconds {
		return []string{text}
	}
	var pieces []string
	for _, line := range splitLines(text) {
		if dialogueSeconds(line) <= maxSeconds {
			pieces = append(pieces, line)
			continue
		}
		pieces = append(pieces, splitDialogueLine(line, maxSeconds)...)
	}
	if len(pieces) == 0 {
		return []string{text}
	}

	// 贪心装箱：能合就合，合起来超过上限就另起一段。
	out := make([]string, 0, len(pieces))
	var cur []string
	for _, p := range pieces {
		if len(cur) > 0 {
			try := append(append([]string{}, cur...), p)
			if dialogueSeconds(strings.Join(try, "\n")) <= maxSeconds {
				cur = try
				continue
			}
			out = append(out, strings.Join(cur, "\n"))
		}
		cur = []string{p}
	}
	if len(cur) > 0 {
		out = append(out, strings.Join(cur, "\n"))
	}
	return out
}

// splitDialogueLine 拆一行台词：先按句子，单句仍超长就按字硬拆；
// 第二段起补上说话人前缀。
func splitDialogueLine(line string, maxSeconds int) []string {
	speaker := ""
	if m := speakerPrefixRe.FindStringSubmatch(line); len(m) > 1 {
		speaker = strings.TrimSpace(m[1])
		if !strings.HasSuffix(speaker, "：") && !strings.HasSuffix(speaker, ":") {
			speaker += "："
		}
	}
	var out []string
	for _, sentence := range sentenceChunkRe.FindAllString(line, -1) {
		sentence = strings.TrimSpace(sentence)
		if sentence == "" {
			continue
		}
		if dialogueSeconds(sentence) <= maxSeconds {
			out = append(out, sentence)
			continue
		}
		out = append(out, hardSplitRunes(sentence, maxSeconds)...)
	}
	if len(out) == 0 {
		out = hardSplitRunes(line, maxSeconds)
	}
	for i := 1; i < len(out); i++ {
		if speaker != "" && !speakerPrefixRe.MatchString(out[i]) {
			out[i] = speaker + out[i]
		}
	}
	return out
}

// hardSplitRunes 一个句子里没有一个标点（或单句本身超长）时的兜底：
// 找到「朗读时长仍不超过上限」的最长前缀切一刀，直到全部切完。
func hardSplitRunes(text string, maxSeconds int) []string {
	r := []rune(text)
	var out []string
	for len(r) > 0 {
		if dialogueSeconds(string(r)) <= maxSeconds {
			out = append(out, string(r))
			break
		}
		// 每秒 4 个汉字，所以最多取 4*maxSeconds 个字；再往下缩到时长达标为止。
		n := 4*maxSeconds + 8
		if n > len(r) {
			n = len(r)
		}
		for n > 1 && dialogueSeconds(string(r[:n])) > maxSeconds {
			n--
		}
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return out
}

var (
	// 说话人前缀：「陈默：」「旁白:」
	speakerPrefixRe = regexp.MustCompile(`^\s*([^：:\n]{1,30}[：:])`)
	// 按句切分，保留句末标点
	sentenceChunkRe = regexp.MustCompile(`[^。！？!?；;…]+[。！？!?；;…]*`)
)

// sliceStaging 把出场安排（entries / speech 的时间轴）切到 [from,to) 窗口，
// 平移到从 0 开始。用于把一镜拆成多镜后，各自的出场与台词时间对齐。
func sliceStaging(stage any, from, to float64) map[string]any {
	sm, _ := stage.(map[string]any)
	if sm == nil || to <= from {
		return nil
	}
	out := make(map[string]any, len(sm)+1)
	for k, v := range sm {
		out[k] = v
	}
	for _, key := range []string{"entries", "speech"} {
		rows := rowsOfAny(sm[key])
		kept := make([]any, 0, len(rows))
		for _, row := range rows {
			start := floatOf(row["start"])
			end := floatOf(row["end"])
			if end <= from || start >= to {
				continue
			}
			cp := make(map[string]any, len(row))
			for k, v := range row {
				cp[k] = v
			}
			cp["start"] = round3(math.Max(start, from) - from)
			cp["end"] = round3(math.Min(end, to) - from)
			kept = append(kept, cp)
		}
		out[key] = kept
	}
	out["duration"] = round3(to - from)
	return out
}

// rowsOfAny 把 []any / []map[string]any 统一成 []map[string]any。
func rowsOfAny(v any) []map[string]any {
	switch arr := v.(type) {
	case []map[string]any:
		return arr
	case []any:
		out := make([]map[string]any, 0, len(arr))
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}
