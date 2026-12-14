package provider

import (
	"fmt"
	"log"
	"math"
	"regexp"
	"sort"
	"strings"
)

// 本文件 1:1 移植原项目 server/storyboard-recognition.mjs + storyboard-segments.mjs：
// sourceShotBlocks（原文镜头块切分）、normalizeStoryboardResult（AI 结果规范化/复合镜头拆解）、
// timedDialogueShots（按对白说话者自动拆子镜头）、refineStoryboardStarts（按入镜资产/造型变化调整分段）。
// 核心职责：AI 返回「把多个镜头写进一个描述」「长分段合并为一镜」时自动识别并拆解，
// 不额外调用模型、不虚构时长。

// ShotBlock 对应 sourceShotBlocks() 返回的原文镜头块。
type ShotBlock struct {
	Label string
	Text  string
}

var shotBlockLabelRe = regexp.MustCompile(`(?im)^\s*(?:#{1,6}\s*|\*{1,2}\s*|[-*]\s*)?(?:【|\[)?\s*(?:子?镜头|shot)\s*([0-9]{1,3})([\s：:.、（(【\[】\]]|$)`)

// sourceShotBlocks 对齐 sourceShotBlocks(script)。
func sourceShotBlocks(script string) []ShotBlock {
	script = normalizeScriptNewlines(script)
	lines := strings.Split(script, "\n")
	var blocks []ShotBlock
	var current *ShotBlock
	for _, line := range lines {
		if m := shotBlockLabelRe.FindStringSubmatch(line); m != nil {
			blocks = append(blocks, ShotBlock{Label: strings.TrimSpace(line[:len(m[0])-len(m[2])]), Text: line})
			current = &blocks[len(blocks)-1]
		} else if current != nil {
			current.Text += "\n" + line
		}
	}
	out := make([]ShotBlock, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, ShotBlock{Label: b.Label, Text: truncate(b.Text, 4000)})
	}
	return out
}

// continuous 对齐 continuous(shot,episode)：判断是否为一镜到底/连续镜头。
func continuousShot(shot map[string]any, episodeScript string) bool {
	camera := strOf(shot["camera"]) + " " + strOf(shot["description"])
	if regexp.MustCompile(`一镜到底|不切镜|连续(?:长)?镜头|连续横移|固定双人|双人同框`).MatchString(camera) {
		return true
	}
	if len(sourceShotBlocks(episodeScript)) <= 1 && regexp.MustCompile(`一镜到底|不切镜|连续长镜头`).MatchString(episodeScript) {
		return true
	}
	return false
}

// cameraCuts 对齐 cameraCuts(shot)。
func cameraCuts(shot map[string]any) bool {
	return regexp.MustCompile(`(?:切至|切到|反打|分别(?:特写|近景))`).MatchString(strOf(shot["description"]) + " " + strOf(shot["camera"]))
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// stagingRows 读 staging 里的 entries / speech 列表。
//
// 必须同时吃 []map[string]any 和 []any：decodeStoryboardWire 构造的是前者，
// 落库回读（JSON 反序列化）是后者。早先这里断言成 []any，对前者恒为 false，
// 于是 speech/entries 一律被当成 0 段 —— 自动拆镜彻底失效，能拆的镜头也拆不动，
// 接着被「未拆解复合镜头和对话反应」判死，模型重试三次仍必然失败
// （日志里表现为「时间轴 0 段、入镜 0 项」，但模型其实给了完整时间轴）。
func stagingRows(stage map[string]any, key string) []map[string]any {
	if stage == nil {
		return nil
	}
	switch arr := stage[key].(type) {
	case []map[string]any:
		return arr
	case []any:
		out := make([]map[string]any, 0, len(arr))
		for _, v := range arr {
			if vm, ok := v.(map[string]any); ok {
				out = append(out, vm)
			}
		}
		return out
	}
	return nil
}

// timedDialogueShots 对齐 timedDialogueShots(shot)：按对白说话者变化自动拆分子镜头。
func timedDialogueShots(shot map[string]any) []map[string]any {
	stage, _ := shot["staging"].(map[string]any)
	if stage == nil {
		return nil
	}
	speech := stagingRows(stage, "speech")
	entries := stagingRows(stage, "entries")
	duration, _ := shot["duration"].(float64)
	if duration == 0 {
		if d, ok := shot["duration"].(int); ok {
			duration = float64(d)
		}
	}
	if len(speech) < 2 || len(entries) == 0 || math.Floor(duration) != duration || duration <= 0 {
		return nil
	}
	// 校验 speech 区间合法且不重叠、对白文字完整对应。
	speechTexts := ""
	for i, cm := range speech {
		start := floatOf(cm["start"])
		end := floatOf(cm["end"])
		if !isFiniteNum(start) || !isFiniteNum(end) || start < 0 || end <= start || end > duration {
			return nil
		}
		if i > 0 {
			if start < floatOf(speech[i-1]["end"]) {
				return nil
			}
		}
		speechTexts += strOf(cm["text"])
	}
	if !dialogueTextMatches(speechTexts, strOf(shot["dialogue"])) {
		return nil
	}
	// 找说话者变化点。
	var cuts []float64
	for i := 1; i < len(speech); i++ {
		prev := speech[i-1]
		cur := speech[i]
		if strOf(prev["speaker"]) != strOf(cur["speaker"]) {
			at := math.Ceil(floatOf(prev["end"]))
			if at >= 1 && at < duration && at <= floatOf(cur["start"]) {
				cuts = append(cuts, at)
			} else {
				return nil
			}
		}
	}
	if len(cuts) == 0 {
		return nil
	}
	limits := append([]float64{0}, dedupFloat(cuts)...)
	limits = append(limits, duration)
	clip := func(values []map[string]any, from, to float64) []map[string]any {
		var out []map[string]any
		for _, vm := range values {
			end := floatOf(vm["end"])
			start := floatOf(vm["start"])
			if end > from && start < to {
				out = append(out, map[string]any{
					"assetId": vm["assetId"], "speaker": vm["speaker"],
					"mode": vm["mode"], "text": vm["text"],
					"position": vm["position"], "action": vm["action"],
					"start": round3(math.Max(from, start) - from),
					"end":   round3(math.Min(to, end) - from),
				})
			}
		}
		return out
	}
	var result []map[string]any
	for i := 0; i < len(limits)-1; i++ {
		from, to := limits[i], limits[i+1]
		spoken := clip(speech, from, to)
		visible := clip(entries, from, to)
		var speakers []string
		seen := map[string]bool{}
		for _, s := range spoken {
			name := strOf(s["speaker"])
			if name != "" && !seen[name] {
				seen[name] = true
				speakers = append(speakers, name)
			}
		}
		var actions []string
		for _, v := range visible {
			actions = append(actions, strOf(v["position"])+"："+strOf(v["action"]))
		}
		var ids []string
		seenID := map[string]bool{}
		for _, v := range visible {
			id := strOf(v["assetId"])
			if id != "" && !seenID[id] {
				seenID[id] = true
				ids = append(ids, id)
			}
		}
		// dialogue：一行一人
		var dl []string
		for _, s := range spoken {
			speaker := strOf(s["speaker"])
			text := strOf(s["text"])
			if speaker != "" {
				dl = append(dl, speaker+"："+text)
			} else {
				dl = append(dl, text)
			}
		}
		// appearanceSelections 过滤只保留入镜角色
		sel := map[string]any{}
		if raw, ok := shot["appearanceSelections"].(map[string]any); ok {
			for k, v := range raw {
				if containsStr(ids, k) {
					sel[k] = v
				}
			}
		}
		sub := map[string]any{}
		for k, v := range shot {
			sub[k] = v
		}
		sub["duration"] = round3(to - from)
		sub["description"] = truncate(strings.Join(speakers, "、")+"在原场景中说话。"+strings.Join(actions, "；"), 4000)
		sub["camera"] = "对话分镜，保持原场景和角色造型"
		sub["dialogue"] = strings.Join(dl, "\n")
		sub["assetIds"] = ids
		sub["appearanceSelections"] = sel
		sub["staging"] = map[string]any{"entries": visible, "speech": spoken}
		// 拆出来的子镜头必须有各自的 id（第 1 个沿用原 id）。
		//
		// 早先这里是原 shot 整份拷贝，id 一起被复制，于是一镜拆成 N 个之后
		// 全集出现 N 个同 id 镜头。finalizeStoryboard 直接拿 s["id"] 拼
		// videoSegments，写出来的就是 [a,a,a,a]；随后：
		//   - 前端 segmentGroups 用 find(id) 解析，4 次都命中第 1 镜 →
		//     3s × 4 = 12s 的假时长；
		//   - 后端 workerSegmentGroup 按 id 去重后连续性校验必然失败 →
		//     该段作废、回落「一镜一段」→ 只提交第 1 镜的 3 秒，服务商报
		//     「AI 视频时长须为 4–15 秒」。
		// 对照 shotsplit.go 的 splitShotDialogue，那边一直有 part["id"]=newID()。
		if len(result) > 0 {
			sub["id"] = newID()
		}
		result = append(result, sub)
	}
	return result
}

// dialogueTextMatches 判断 speech 时间轴里拼起来的台词与镜头的 dialogue 文本是否对得上。
//
// 原版是逐字比较（dialogueWords 相等才允许拆分）。线上这条太容易挡死人：模型经常在
// dialogue 里多写「（低吼）」「（画外）」这类括注，或者把两句合成一行、改掉一两个语气词，
// 于是时间轴明明完整、拆分信息齐全，却因为几个字对不上而拆不动，最后被判「模型未拆解
// 复合镜头和对话反应，已有分镜未修改」整集失败。
//
// 所以依次放宽：去掉括注后逐字相等 → 互相包含 → 顺序覆盖率 ≥90%。
// 时间轴本身的合法性（区间、不重叠、切点落在说话人变化处）仍在上面单独校验，
// 这里只判断「文字是不是同一句话」，不会因此放出错误的切点。
func dialogueTextMatches(speechTexts, dialogue string) bool {
	speech := dialogueWords(stripStageDirections(speechTexts))
	spoken := dialogueWords(stripStageDirections(dialogue))
	if speech == "" || spoken == "" {
		return false
	}
	if speech == spoken {
		return true
	}
	if strings.Contains(spoken, speech) || strings.Contains(speech, spoken) {
		return true
	}
	return subsequenceCoverage(speech, spoken) >= 0.9 || subsequenceCoverage(spoken, speech) >= 0.9
}

var stageDirectionRe = regexp.MustCompile(`[（(【\[][^）)】\]]{0,40}[）)】\]]`)

// stripStageDirections 去掉「（冷笑）」「(画外)」这类表演提示。
func stripStageDirections(text string) string {
	return stageDirectionRe.ReplaceAllString(text, "")
}

// subsequenceCoverage needle 的字符按顺序出现在 hay 里的比例，用来容忍少量改写。
func subsequenceCoverage(needle, hay string) float64 {
	ra, rb := []rune(needle), []rune(hay)
	if len(ra) == 0 {
		return 1
	}
	j := 0
	for i := 0; i < len(rb) && j < len(ra); i++ {
		if rb[i] == ra[j] {
			j++
		}
	}
	return float64(j) / float64(len(ra))
}

// shotSplitShape 说清一个镜头「为什么拆不开」，既回灌给模型（它据此能自己修好），
// 也方便线上日志定位。只描述事实，不做判断。
func shotSplitShape(shot map[string]any) string {
	stage, _ := shot["staging"].(map[string]any)
	speech := stagingRows(stage, "speech")
	entries := stagingRows(stage, "entries")
	speakers := dialogueSpeakers(shot)
	names := "无"
	if len(speakers) > 0 {
		names = strings.Join(speakers, "、")
	}
	var reasons []string
	if len(speech) < 2 {
		reasons = append(reasons, "对白时间安排不足 2 段")
	}
	if len(entries) == 0 {
		reasons = append(reasons, "入镜安排为空")
	}
	if d := floatOf(shot["duration"]); math.Floor(d) != d {
		reasons = append(reasons, "duration 不是整数")
	}
	if cameraCuts(shot) && len(speakers) <= 1 {
		reasons = append(reasons, "描述里有切镜但只有 1 个说话人")
	}
	tail := ""
	if len(reasons) > 0 {
		tail = "；" + strings.Join(reasons, "、")
	}
	return fmt.Sprintf("说话人 %s，时间轴 %d 段、入镜 %d 项%s", names, len(speech), len(entries), tail)
}

func dedupFloat(v []float64) []float64 {
	seen := map[float64]bool{}
	var out []float64
	for _, x := range v {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func isFiniteNum(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// normalizeStoryboardResult 对齐 normalizeStoryboardResult(result,plan,episode)。
// 处理嵌套 segments 协议、拆解复合镜头、校验遗漏原文镜头。
func normalizeStoryboardResult(result map[string]any, plan ShotPlan, episode map[string]any) map[string]any {
	return normalizeStoryboardResultMode(result, plan, episode, false)
}

// storyboardQualityIssue 「质量类」校验不通过时的统一出口。
//
// 这类问题（镜头没拆细、描述里塞了多个镜头、少了一两个原文镜头）不是结构错误，
// 判死会让整集重试 3 次后失败（线上稳定复现的「模型未拆解复合镜头和对话反应」）。
// 所以：常规轮次仍然 panic → 回灌提示词让模型改进；**最后一次重试**（lenient=true）
// 只记日志放行，保证用户至少拿到一份可编辑的分镜。
func storyboardQualityIssue(lenient bool, msg string) {
	if lenient {
		log.Printf("[storyboard] 质量检查未通过但放行：%s", msg)
		return
	}
	panicStatus(502, msg)
}

func normalizeStoryboardResultMode(result map[string]any, plan ShotPlan, episode map[string]any, lenient bool) map[string]any {
	if plan.Mode == "legacy" {
		return result
	}
	output := result
	episodeScript := strOf(episode["script"])
	if segments, ok := result["segments"].([]any); ok {
		if len(segments) == 0 || len(segments) > 40 {
			panicStatus(502, "模型未返回有效的视频分段")
		}
		var shots []map[string]any
		var segmentStarts []int
		for _, seg := range segments {
			segm, _ := seg.(map[string]any)
			segShots, _ := segm["shots"].([]any)
			if len(segShots) == 0 || len(segShots) > 12 {
				panicStatus(502, "模型未返回分段内的独立镜头")
			}
			continuousFlag, _ := segm["continuous"].(bool)
			if len(segShots) == 1 {
				shot0, _ := segShots[0].(map[string]any)
				long := floatOf(shot0["duration"]) >= 8 && !continuousFlag && !continuousShot(shot0, episodeScript)
				if long && timedDialogueShots(shot0) == nil {
					// 拆镜算法只按「说话人变化」找切点。整镜只有一个说话人时不存在
					// 任何合法切点，模型无论怎么改都过不了这两条校验，重试三次必然失败
					// （线上「第 N 镜 8.0s，说话人只有一个人」就是这么卡死的）。
					// 所以单说话人长镜放行，只记日志；多说话人却给不出时间轴的继续判死。
					if len(dialogueSpeakers(shot0)) <= 1 {
						log.Printf("[storyboard] 单说话人长镜无法按说话人拆分，放行：%s", shotSplitShape(shot0))
					} else {
						panicStatus(502, "模型将长分段合并为一个镜头，未完成自动识别；已有分镜未修改")
					}
				}
				if long && len(dialogueSpeakers(shot0)) > 1 && timedDialogueShots(shot0) == nil {
					panicStatus(502, "模型未拆解不同说话者及反应镜头，已有分镜未修改")
				}
			}
			if continuousFlag {
				if reason, _ := segm["reason"].(string); strings.TrimSpace(reason) == "" {
					panicStatus(502, "连续长镜头缺少内容依据")
				}
			}
			segmentStarts = append(segmentStarts, len(shots)+1)
			for _, s := range segShots {
				if sm, ok := s.(map[string]any); ok {
					shots = append(shots, sm)
				}
			}
		}
		output = map[string]any{}
		for k, v := range result {
			output[k] = v
		}
		output["shots"] = shots
		output["segmentStarts"] = segmentStarts
	}
	// 注意：这里不能用 `output["shots"].([]any)` 断言。decodeStoryboardWire 产出的是
	// []map[string]any，断言失败会直接 return，让整个 normalize（拆分复合镜头、重算
	// segmentStarts）静默失效——模型给的分段起点没被重新映射，随后 finalizeStoryboard
	// 就报「模型未返回有效的视频分段起点，本次未覆盖已有镜头」，整单任务失败。
	rawShots := shotMapsOf(output["shots"])
	if len(rawShots) == 0 {
		return output
	}
	var expanded []map[string]any
	var starts []int
	segStarts := intSliceOf(output["segmentStarts"])
	for i, sm := range rawShots {
		if intIn(segStarts, i+1) {
			starts = append(starts, len(expanded)+1)
		}
		var split []map[string]any
		if !continuousShot(sm, episodeScript) && (cameraCuts(sm) || len(dialogueSpeakers(sm)) > 1) {
			split = timedDialogueShots(sm)
		}
		if split != nil {
			expanded = append(expanded, split...)
		} else {
			expanded = append(expanded, sm)
		}
	}
	output["shots"] = expanded
	if _, ok := output["segmentStarts"]; ok {
		output["segmentStarts"] = starts
	}
	blocks := sourceShotBlocks(episodeScript)
	if len(blocks) > len(expanded) {
		storyboardQualityIssue(lenient, "模型遗漏了原文中的独立镜头，已有分镜未修改")
	}
	for _, shot := range expanded {
		if len(sourceShotBlocks(strOf(shot["description"]))) > 1 ||
			regexp.MustCompile(`(?:^|[；;\n])\s*镜头\s*\d+[^\n]{0,100}(?:切至|切到|[；;]\s*镜头\s*\d+)`).MatchString(strOf(shot["description"])) {
			storyboardQualityIssue(lenient, "模型把多个镜头写进一个描述，未完成自动识别；已有分镜未修改")
			break
		}
	}
	if _, ok := result["segments"]; !ok {
		// 注意这里必须用**重算后**的 starts 而不是原始 segStarts：
		// starts 指向 expanded 里的位置，segStarts 指向 rawShots 里的位置。
		// 上面只要有镜头被拆开，两者就对不上，检查会去看错误的那一镜，
		// 于是明明已经拆好的批次反而被判「未拆解复合镜头」（线上随机失败）。
		for i, start := range starts {
			if start < 1 || start > len(expanded) {
				continue
			}
			end := len(expanded) + 1
			if i+1 < len(starts) {
				end = starts[i+1]
			}
			shot := expanded[start-1]
			if end-start == 1 && floatOf(shot["duration"]) >= 8 && !continuousShot(shot, episodeScript) && (cameraCuts(shot) || len(dialogueSpeakers(shot)) > 1) {
				// 与分段路径同一条规则：拆镜算法只按说话人变化找切点，整镜只有
				// 一个说话人时根本没有合法切点。这种镜头判死等于让模型重试三次
				// 后必然失败（用户看到的「第 23 镜 8.0s，说话人 林小满，时间轴…」
				// 就是它）。单说话人放行并记日志，多说话人才继续要求补时间轴。
				if timedDialogueShots(shot) == nil && len(dialogueSpeakers(shot)) <= 1 {
					log.Printf("[storyboard] 单说话人镜头无法按说话人拆分，放行（第 %d 镜 %.1fs，%s）",
						start, floatOf(shot["duration"]), shotSplitShape(shot))
					continue
				}
				storyboardQualityIssue(lenient, fmt.Sprintf(
					"模型未拆解复合镜头和对话反应，已有分镜未修改（第 %d 镜 %.1fs，%s；请把这一镜按说话人拆成多个子镜头，每个子镜头 duration 取整、各自的 speech 逐段分配，切点落在说话人变化处）",
					start, floatOf(shot["duration"]), shotSplitShape(shot)))
				break
			}
		}
	}
	return output
}

// refineStoryboardStarts 对齐 refineStoryboardStarts(project,shots,starts)：
// 只在 AI 提议的分段边界上细化，不丢弃引用、不合并刻意场景/换装边界。
func refineStoryboardStarts(project map[string]any, shots []map[string]any, starts []int) []int {
	if len(starts) == 0 || starts[0] != 1 {
		return starts
	}
	for i, n := range starts {
		if n < 1 || n > len(shots) || (i > 0 && n <= starts[i-1]) {
			return starts
		}
	}
	boundaries := map[int]bool{}
	for _, n := range starts {
		boundaries[n] = true
	}
	refs := map[string]bool{}
	looks := map[string]string{}
	for i, shot := range shots {
		ids := resolvedAssetIDs(project, shot)
		if len(ids) > 8 {
			panicStatus(502, "一个子镜头包含超过 8 项入镜资产，无法安全生成；已有分镜未修改")
		}
		if boundaries[i+1] {
			refs = map[string]bool{}
			looks = map[string]string{}
		}
		selected, _ := shot["appearanceSelections"].(map[string]any)
		merged := map[string]bool{}
		for k := range refs {
			merged[k] = true
		}
		for _, id := range ids {
			merged[id] = true
		}
		if len(merged) > 8 {
			boundaries[i+1] = true
			refs = map[string]bool{}
			looks = map[string]string{}
		}
		for id, look := range selected {
			lookStr := strOf(look)
			if prev, ok := looks[id]; ok && prev != lookStr {
				boundaries[i+1] = true
				refs = map[string]bool{}
				looks = map[string]string{}
				break
			}
		}
		for _, id := range ids {
			refs[id] = true
		}
		for id, look := range selected {
			looks[id] = strOf(look)
		}
	}
	var out []int
	for n := range boundaries {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// panicStatus 用 panic 携带状态码，由上层 recover 转成 AppError。
// 与 apperr 解耦，避免循环依赖；这里只用于「已有分镜未修改」的校验失败。
type statusError struct {
	status  int
	message string
}

func (e *statusError) Error() string { return e.message }

func panicStatus(status int, message string) {
	panic(&statusError{status: status, message: message})
}

func intSliceOf(v any) []int {
	if arr, ok := v.([]int); ok {
		return arr
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []int
	for _, x := range arr {
		out = append(out, intOf(x))
	}
	return out
}

func intIn(list []int, n int) bool {
	for _, v := range list {
		if v == n {
			return true
		}
	}
	return false
}
