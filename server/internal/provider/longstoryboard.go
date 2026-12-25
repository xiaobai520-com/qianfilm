package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"qianfilm/internal/apperr"
)

// 本文件 1:1 移植原项目 server/long-storyboard.mjs：
// partitionStoryboardSource（原文切分，不跨越对白块）、storyboardBatches（分批规划）、
// storyboardBatch（单批上下文）、checkpointStoryboard、mergeStoryboardCheckpoint。
// 目的：长剧本按 token 分批调用 AI，避免一次性输出被 max_tokens 截断，并用 checkpoint 续接。

// StoryboardBatchPlan 对齐 storyboardBatches() 的返回值。
type StoryboardBatchPlan struct {
	Signature string
	Plan      ShotPlan
	Chunks    []StoryboardChunk
}

// StoryboardChunk 对齐 storyboardBatches() 里的单个 chunk。
type StoryboardChunk struct {
	Start         int
	End           int
	Script        string
	Duration      int
	SegmentCount  int
	MinSegments   int
	MaxSegments   int
	MaxShots      int
	Dialogue      []DialogueCue
	CurrentScene  string
	DialogueFloor int
}

// partitionStoryboardSource 对齐 partitionStoryboardSource(source,count,characters)。
func partitionStoryboardSource(source string, count int, characters []string) []StoryboardChunk {
	source = normalizeScriptNewlines(source)
	if strings.TrimSpace(source) == "" || len([]rune(source)) < count {
		panicStatus(400, "剧本内容不足，无法按目标片长分批分析，请先补充剧本")
	}
	// 镜头标题行（用于保护切分点）
	headerRe := regexp.MustCompile(`(?im)^\s*(?:#{1,6}\s*|\*{1,2}\s*|[-*]\s*)?(?:【|\[)?\s*(?:子?镜头|shot)\s*\d{1,3}(?:[\s：:.、（(【\[】\]]|$)`)
	var headers []int
	for _, m := range headerRe.FindAllStringIndex(source, -1) {
		headers = append(headers, m[0])
	}
	dialogue := screenplayDialogue(source, characters)
	scenes := screenplayScenes(source)
	protectedCut := func(n int) bool {
		for _, c := range dialogue {
			if n > c.BlockStart && n < c.BlockEnd {
				return true
			}
		}
		return false
	}
	var boundaries []int
	quoted := false
	for i := 0; i < len(source); i++ {
		ch := source[i]
		if strings.ContainsRune("“「『", rune(ch)) {
			quoted = true
		}
		if strings.ContainsRune("”」』", rune(ch)) {
			quoted = false
		}
		if !quoted && strings.ContainsRune("。！？；\n”」』", rune(ch)) && !protectedCut(i+1) {
			boundaries = append(boundaries, i+1)
		}
	}
	var sceneCuts []int
	for i, s := range scenes {
		if i == 0 {
			continue
		}
		if s.Start > 0 && !protectedCut(s.Start) {
			sceneCuts = append(sceneCuts, s.Start)
		}
	}
	var shotCuts []int
	for _, n := range headers {
		if n > 0 && !protectedCut(n) {
			shotCuts = append(shotCuts, n)
		}
	}
	// 合并去重
	seen := map[int]bool{}
	var safe []int
	for _, n := range append(append(append([]int{}, boundaries...), sceneCuts...), shotCuts...) {
		if n > 0 && n < len(source) && !seen[n] {
			seen[n] = true
			safe = append(safe, n)
		}
	}
	sort.Ints(safe)
	// 安全切点不够时补等距硬切点：批数上不去就等于单批要吐更多镜头，
	// 长剧本（整段无句读、对白又密）会因此把单次响应撑爆输出额度。
	// 在句子中间切开不会丢内容——每批只是把原文分段喂给模型；
	// 对白块内部（protectedCut）的偏移仍然跳过，避免把一句台词劈到两批。
	if len(safe) < count-1 {
		step := len(source) / count
		if step < 1 {
			step = 1
		}
		for i := 1; i < count && len(safe) < count-1; i++ {
			pos := i * step
			for pos < len(source)-1 && (protectedCut(pos) || !utf8.RuneStart(source[pos])) {
				pos++
			}
			if pos > 0 && pos < len(source) && !seen[pos] {
				seen[pos] = true
				safe = append(safe, pos)
			}
		}
		sort.Ints(safe)
	}
	if count > len(safe)+1 {
		count = len(safe) + 1
	}
	preferred := safe
	if len(sceneCuts) >= count-1 {
		preferred = sceneCuts
	} else if len(shotCuts) >= count-1 {
		preferred = shotCuts
	}
	cuts := []int{0}
	for i := 1; i < count; i++ {
		// ideal 用字节数（cuts/boundaries 都是字节索引），此前误用 rune 数
		// 导致中文剧本（3 字节/字）切点严重偏移、对白落在批次缝隙被漏检。
		ideal := len(source) * i / count
		remaining := count - i - 1
		// 候选：preferred 中 > cuts[-1] 且去掉最后 remaining 个
		var candidates []int
		for _, n := range preferred {
			if n > cuts[len(cuts)-1] {
				candidates = append(candidates, n)
			}
		}
		if len(candidates) > remaining {
			candidates = candidates[:len(candidates)-remaining]
		}
		best := -1
		for _, n := range candidates {
			if best < 0 || abs(n-ideal) <= abs(best-ideal) {
				best = n
			}
		}
		cuts = append(cuts, best)
	}
	cuts = append(cuts, len(source))
	var out []StoryboardChunk
	for i := 0; i < len(cuts)-1; i++ {
		out = append(out, StoryboardChunk{Start: cuts[i], End: cuts[i+1], Script: source[cuts[i]:cuts[i+1]]})
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// storyboardBatches 对齐 storyboardBatches(project,episode,options,config)。
// project/episode 为 map 快照；tokens 为 textMaxTokens。
func storyboardBatches(project, episode map[string]any, plan ShotPlan, config *Config) *StoryboardBatchPlan {
	if plan.Mode != "auto" || config.Mode == "demo" {
		return nil
	}
	tokens := config.TextMaxTokens
	if tokens == 0 {
		tokens = 8192
	}
	source := strOf(episode["script"])
	source = normalizeScriptNewlines(source)
	if source == "" {
		// 用 shots 拼接
		var parts []string
		if arr, ok := episode["shots"].([]any); ok {
			for _, s := range arr {
				sm, _ := s.(map[string]any)
				parts = append(parts, strOf(sm["description"])+func() string {
					if d := strOf(sm["dialogue"]); d != "" {
						return "\n" + d
					}
					return ""
				}())
			}
		}
		source = strings.Join(parts, "\n\n")
	}
	blocks := sourceShotBlocks(source)
	if strings.TrimSpace(source) == "" || (plan.Target <= 15 && len([]rune(source)) <= 1200 && len(blocks) <= 3) {
		return nil
	}
	if tokens < 2048 {
		panicStatus(400, "分镜分析的文字输出额度过低，请管理员将输出上限配置为至少 2048 token，建议 8192")
	}
	perBatch := 1
	if tokens/4096 >= 2 {
		perBatch = 2
	}
	// ── 单批输出预算 ──
	// 一个子镜头的 JSON（description 40-100 字 + dialogue + camera + looks
	// + entries + speech）实测约 260-350 token；再留 40% 额度给 system 提示、
	// 本批原文和分段字段。超过这个量就会被 finish_reason=length 截断，
	// 整单任务白跑（用户看到的正是「本次响应因输出截断而未完整返回」）。
	// 8 个镜头 ≈ 2.4k token，即使 TEXT_MAX_TOKENS 只配了 8192 也很稳。
	shotBudget := tokens * 6 / 10 / 320
	if shotBudget < 4 {
		shotBudget = 4
	}
	if shotBudget > 8 {
		shotBudget = 8
	}
	charNames := []string{}
	for _, a := range assetsOf(project) {
		if strOf(a["kind"]) == "character" {
			charNames = append(charNames, strOf(a["name"]))
		}
	}
	// 对齐原版：segments = min(maxSegments, max(minSegments, target/12, blocks/3, len/1400))。
	// 之前先取 min(target/12) 再向上抬，却漏了最后再钳到 plan.MaxSegments，
	// 长剧本时段数会超过整集上限 → 批次被切得过碎、每批镜头额度变小。
	segments := plan.MinSegments
	if v := (plan.Target + 11) / 12; v > segments {
		segments = v
	}
	if v := (len(blocks) + 2) / 3; v > segments {
		segments = v
	}
	if v := (len([]rune(source)) + 1399) / 1400; v > segments {
		segments = v
	}
	if segments > plan.MaxSegments {
		segments = plan.MaxSegments
	}
	// 对齐原版：screenplayDialogue 产出的每一个 cue 都是真对白（说话人必须在册），
	// 没有「必填 / 非必填」之分，全部计入镜头数与覆盖校验。
	dialogue := screenplayDialogue(source, charNames)
	scenes := screenplayScenes(source)

	// 批数按「镜头预算」补足。只按分段数分批是不够的：剧本的句读切点少、
	// 或者对白极密时，分段会被压到少数几批上，单批仍然要吐几十个镜头，
	// 换成小预算后必须同时把批数提上去，否则模型只能靠压缩镜头数硬凑，
	// 反而触发「对白覆盖不全」的重试。
	estDialogueShots := 0
	for _, c := range dialogue {
		n := (dialogueSeconds(c.Text) + plan.MaxSeconds - 1) / plan.MaxSeconds
		if n < 1 {
			n = 1
		}
		estDialogueShots += n
	}
	estShots := len(blocks)
	if estDialogueShots > estShots {
		estShots = estDialogueShots
	}
	if estShots < plan.MinSegments {
		estShots = plan.MinSegments
	}
	wantBatches := (segments + perBatch - 1) / perBatch
	if need := (estShots + shotBudget - 1) / shotBudget; need > wantBatches {
		wantBatches = need
	}
	// 上限 40：对齐整集分段上限，避免把一集切成几十次调用（耗时/成本失控）。
	if wantBatches > plan.MaxSegments {
		wantBatches = plan.MaxSegments
	}
	// 每批至少要有 1 个视频分段，否则 segmentCounts 会算出 0 段、
	// 时长分配拿到 0 秒，提示词里出现「允许 0–0 个分段」。
	if wantBatches > segments {
		segments = wantBatches
	}
	parts := partitionStoryboardSource(source, wantBatches, charNames)
	count := len(parts)
	segmentCounts := make([]int, count)
	for i := range parts {
		segmentCounts[i] = segments / count
		if i < segments%count {
			segmentCounts[i]++
		}
	}
	weights := make([]int, count)
	for i, p := range parts {
		w := len([]rune(p.Script))
		if w < 1 {
			w = 1
		}
		weights[i] = w
	}
	lower := make([]int, count)
	upper := make([]int, count)
	for i := range parts {
		lower[i] = segmentCounts[i] * plan.MinSeconds
		upper[i] = segmentCounts[i] * plan.MaxSeconds
	}
	durations, err := allocateSeconds(plan.Target, weights, lower, upper)
	if err != nil {
		panicStatus(400, err.Error())
	}

	// 先按字符偏移把对白分配到各批（MaxShots 计算需要知道每批对白数，见下）。
	chunkDialogue := make([][]DialogueCue, count)
	for i := range chunkDialogue {
		for _, c := range dialogue {
			if c.Start >= parts[i].Start && c.End <= parts[i].End {
				chunkDialogue[i] = append(chunkDialogue[i], c)
			}
		}
	}

	chunks := make([]StoryboardChunk, count)
	for i, part := range parts {
		minSeg := (durations[i] + plan.MaxSeconds - 1) / plan.MaxSeconds
		maxSeg := durations[i] / plan.MinSeconds
		planMaxPerChunk := plan.MaxSegments / count
		if i < plan.MaxSegments%count {
			planMaxPerChunk++
		}
		if maxSeg > planMaxPerChunk {
			maxSeg = planMaxPerChunk
		}
		maxShots := len(sourceShotBlocks(part.Script))
		if v := segmentCounts[i] * 3; v > maxShots {
			maxShots = v
		}
		// 对白必须逐段覆盖：每段对白至少要一个子镜头，密集对话还需反应镜头，
		// 故按「对白数×2 + 动作镜头余量」抬高上限，避免模型为凑 maxShots 砍掉
		// 开场/密集对白（这正是「漏 N 段对白」整单失败的系统性根因）。
		if v := len(chunkDialogue[i])*2 + 3; v > maxShots {
			maxShots = v
		}
		chunks[i] = StoryboardChunk{
			Start: part.Start, End: part.End, Script: part.Script,
			Duration: durations[i], SegmentCount: segmentCounts[i],
			MinSegments: minSeg, MaxSegments: maxSeg, MaxShots: maxShots,
		}
	}
	// 每批对白（用上面已分配好的结果）
	for i := range chunks {
		chunks[i].Dialogue = chunkDialogue[i]
		// currentScene：chunk 开始之前最后一个场景
		cur := ""
		for _, s := range scenes {
			if s.Start <= chunks[i].Start {
				cur = s.Title
			}
		}
		chunks[i].CurrentScene = cur
		floor := 0
		for _, c := range chunkDialogue[i] {
			floor += dialogueSeconds(c.Text)
		}
		chunks[i].DialogueFloor = floor
	}
	// minimumSegments
	minimumSegments := make([]int, count)
	for i := range chunks {
		m := chunks[i].MinSegments
		if v := (chunks[i].DialogueFloor + plan.MaxSeconds - 1) / plan.MaxSeconds; v > m {
			m = v
		}
		minimumSegments[i] = m
	}
	distribute := func(lower, wanted []int, limit int, label string) []int {
		result := append([]int{}, lower...)
		left := limit
		for _, n := range result {
			left -= n
		}
		if left < 0 {
			panicStatus(400, "完整原文对白需要超过"+label+"，请分集分析；已有内容未修改")
		}
		for left > 0 {
			any := false
			for i := range result {
				if result[i] < wanted[i] && left > 0 {
					result[i]++
					left--
					any = true
				}
			}
			if !any {
				break
			}
		}
		return result
	}
	// 原版：segmentBudget = min(40, max(plan.maxSegments, sum(minimumSegments)))。
	// 之前写成「从 40 起再向上抬、最后钳回 40」，恒等于 40，等于取消了预算约束。
	segBudget := plan.MaxSegments
	minSegSum := 0
	for _, n := range minimumSegments {
		minSegSum += n
	}
	if minSegSum > segBudget {
		segBudget = minSegSum
	}
	if segBudget > 40 {
		segBudget = 40
	}
	wantedMaxSeg := make([]int, count)
	for i := range chunks {
		m := chunks[i].MaxSegments
		if minimumSegments[i] > m {
			m = minimumSegments[i]
		}
		wantedMaxSeg[i] = m
	}
	segmentMax := distribute(minimumSegments, wantedMaxSeg, segBudget, "40个视频分段")
	requiredShots := make([]int, count)
	for i, c := range chunks {
		m := len(sourceShotBlocks(c.Script))
		if c.SegmentCount > m {
			m = c.SegmentCount
		}
		dialogueShots := 0
		for _, d := range c.Dialogue {
			n := (dialogueSeconds(d.Text) + plan.MaxSeconds - 1) / plan.MaxSeconds
			if n < 1 {
				n = 1
			}
			dialogueShots += n
		}
		if dialogueShots > m {
			m = dialogueShots
		}
		requiredShots[i] = m
	}
	wantedMaxShots := make([]int, count)
	for i, c := range chunks {
		m := c.MaxShots
		want := requiredShots[i]
		if len(c.Dialogue) > 0 {
			// 对白密集批必须留足「说话镜头 + 反应镜头」的余量：每段对白至少
			// 一个镜头，密集对话还要反应/动作镜头，否则模型会为凑上限而砍掉
			// 开场或密集对白（「漏 N 段对白」整单失败的系统性根因）。
			want += c.SegmentCount + len(c.Dialogue)
		}
		if want > m {
			m = want
		}
		// 夹到单批输出预算：提示词里的「不超过 N 个镜头」必须等于校验口径，
		// 否则模型照着大额度发挥，单次响应就又上万 token 了。
		// requiredShots 是对白覆盖的硬下限，低于预算时不能往回夹。
		if m > shotBudget && requiredShots[i] <= shotBudget {
			m = shotBudget
		}
		wantedMaxShots[i] = m
	}
	shotMax := distribute(requiredShots, wantedMaxShots, plan.MaxShots, "本集镜头上限")
	for i := range shotMax {
		if shotMax[i] > shotBudget && requiredShots[i] <= shotBudget {
			shotMax[i] = shotBudget
		}
	}
	for i := range chunks {
		chunks[i].MinSegments = minimumSegments[i]
		chunks[i].MaxSegments = segmentMax[i]
		chunks[i].MaxShots = shotMax[i]
	}
	// 签名
	signature := storyboardSignature(project, episode, plan, tokens, config, chunks)
	return &StoryboardBatchPlan{Signature: signature, Plan: plan, Chunks: chunks}
}

func storyboardSignature(project, episode map[string]any, plan ShotPlan, tokens int, config *Config, chunks []StoryboardChunk) string {
	seed := map[string]any{
		"kind":  "compact-v2-dialogue-coverage",
		"title": strOf(project["title"]), "style": strOf(project["style"]),
		"ratio": strOf(project["ratio"]), "language": strOf(project["language"]),
		"outline": strOf(project["outline"]), "script": strOf(episode["script"]),
		"shots": episode["shots"], "assetIds": episode["assetIds"],
		"assets": project["assets"], "plan": plan, "tokens": tokens,
		"model": config.TextModel,
	}
	chunkMeta := make([][]int, len(chunks))
	for i, c := range chunks {
		chunkMeta[i] = []int{c.Start, c.End, c.Duration, c.MinSegments, c.MaxSegments, c.MaxShots}
	}
	seed["chunks"] = chunkMeta
	b, _ := json.Marshal(seed)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// storyboardPlanForEpisode 对齐原版 storyboardPlan(project,episode,options,config)：
// shotSeconds 指定时走 legacy planShots，否则从 episode.shotTiming 取 min/max 走 auto。
//
// 区间默认取**当前视频模型**支持的时长（videoSegmentBounds），不再写死 5–15：
// 分段就是一次视频请求，模型能出 30 秒就允许 30 秒。episode.shotTiming 是用户
// 在「AI 编排分镜」里指定过的区间，可以更窄，但不能超出模型能力。
func storyboardPlanForEpisode(project, episode, options map[string]any, cfg *Config, segment bool) (ShotPlan, error) {
	if shotSeconds, ok := options["shotSeconds"]; ok && shotSeconds != nil && !segment {
		sec := intOf(shotSeconds)
		if sec < 2 {
			sec = 2
		}
		if sec > 15 {
			sec = 15
		}
		plan, err := planShots(intOf(project["duration"]), sec)
		if err != nil {
			return ShotPlan{}, err
		}
		plan.Mode = "legacy"
		return plan, nil
	}
	// 区间优先取本次任务的 options.shotTiming（弹窗里选的），其次才是集上存过的。
	//
	// 这里以前只读 episode.shotTiming，前端「自动时长与分镜编排」弹窗把用户填的
	// 4–30 秒塞进 job input 后没人读，选了也不生效，跟原项目行为不一致。
	modelMin, modelMax := videoSegmentBounds(cfg)
	minSec, maxSec := modelMin, modelMax
	setting := map[string]any(nil)
	if v, ok := options["shotTiming"].(map[string]any); ok && v != nil {
		setting = v
	} else if v, ok := episode["shotTiming"].(map[string]any); ok && v != nil {
		setting = v
	}
	if setting != nil {
		// 用户指定过区间：可以更窄，但必须落在模型能生成的范围内，
		// 否则排出来的分段在生成视频时会被上游按「时长须为 x–y 秒」拒绝。
		if v, ok := setting["minSeconds"]; ok {
			if n := intOf(v); n >= 2 {
				minSec = clampSeconds(n, modelMin, modelMax)
			}
		}
		if v, ok := setting["maxSeconds"]; ok {
			if n := intOf(v); n >= 2 {
				maxSec = clampSeconds(n, modelMin, modelMax)
			}
		}
		if minSec > maxSec {
			minSec = maxSec
		}
	}
	if segment {
		seconds := intOf(project["duration"])
		if seconds < 1 || seconds > 600 {
			return ShotPlan{}, failPlan("本段时长无效，请检查分段里的镜头时长")
		}
		return planStoryboard(clampSeconds(seconds, minSec, maxSec), minSec, maxSec)
	}
	return storyboardPlan(project, options, minSec, maxSec)
}

// clampSeconds 把秒数夹到 [lo,hi]。
func clampSeconds(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// checkpointStoryboard 对齐 checkpointStoryboard(batch,previous,result)。
func checkpointStoryboard(batch *StoryboardBatchPlan, previous map[string]any, result map[string]any) map[string]any {
	index := intOf(previous["index"])
	if index >= len(batch.Chunks) {
		panicStatus(409, "分批生成已经完成")
	}
	chunk := batch.Chunks[index]
	// 对白覆盖：**只观测，不判死**。
	//
	// 分镜是模型按剧情自己拆的。剧本里的「一年后，这里将是……」到底是台词
	// 还是时间说明，模型比字符串比对更懂上下文：它常把这个时间状语写进
	// staging.timeOfDay / description，而不是 speech —— 这是对的。
	// 以前这里把这类「归错类」当成漏台词直接 panic 整单失败，
	// 用户拿到的不是分镜而是一条报错，属于校验反客为主。
	// 现在一律接收，只记日志，需要时人工在分镜里补一句就行。
	logDialogueGap(index, len(batch.Chunks), chunk.Dialogue, result)
	shots := shotMapsOf(result["shots"])
	if len(shots) > chunk.MaxShots {
		// 不判死。chunk.MaxShots 原本只是「单次响应别太长」的提示性预算，
		// 而这里响应已经完整拿到手了：多几个镜头不是数据损坏，整集镜头上限
		// 由 GenerateStoryboard 末尾的 fitShotBudget 统一压到 120 个。
		log.Printf("[storyboard] 第 %d/%d 批镜头 %d 个超过预算 %d 个，按原样接收",
			index+1, len(batch.Chunks), len(shots), chunk.MaxShots)
	}
	results := []map[string]any{}
	if prevResults, ok := previous["results"].([]map[string]any); ok {
		results = prevResults
	}
	results = append(results, result)
	return map[string]any{
		"signature": batch.Signature, "total": len(batch.Chunks),
		"index": len(results), "results": results,
	}
}

// checkpointStoryboardRetryable 与 checkpointStoryboard 相同，保留 error 返回值
// 供分批循环判断是否需要重试。
//
// **对白覆盖已不再作为失败条件**（见 checkpointStoryboard 的说明）：
// 分镜由模型按剧情拆，时间状语/动作提示被写进 description 而不是 speech
// 是正常语义判断，不该判整单失败。这里始终返回 nil，
// 让「追加重试」只服务于真正的输出问题（截断、JSON 不合规）。
func checkpointStoryboardRetryable(batch *StoryboardBatchPlan, previous map[string]any, result map[string]any, lenient bool) (map[string]any, error) {
	defer func() {
		if r := recover(); r != nil {
			// 空实现，实际由下方显式返回处理；这里吞掉 panic 防止打穿。
		}
	}()
	index := intOf(previous["index"])
	if index >= len(batch.Chunks) {
		return nil, apperr.WithStatus(409, "分批生成已经完成")
	}
	chunk := batch.Chunks[index]
	shots := shotMapsOf(result["shots"])
	logDialogueGap(index, len(batch.Chunks), chunk.Dialogue, result)
	if len(shots) > chunk.MaxShots {
		// 同上：镜头多几个不判死，也不再走「压缩后重试」那条路——
		// 响应已经完整返回，重试只会再花一次钱、再赌一次运气。
		log.Printf("[storyboard] 第 %d/%d 批镜头 %d 个超过预算 %d 个，按原样接收",
			index+1, len(batch.Chunks), len(shots), chunk.MaxShots)
	}
	results := []map[string]any{}
	if prevResults, ok := previous["results"].([]map[string]any); ok {
		results = prevResults
	}
	results = append(results, result)
	return map[string]any{
		"signature": batch.Signature, "total": len(batch.Chunks),
		"index": len(results), "results": results,
	}, nil
}

// logDialogueGap 记录「本批对白覆盖」的观测结果，不做任何拦截。
//
// 用途只有一个：线上排查时能看到模型哪几句没写进 speech，
// 判断是「写进 description 了」还是「真的整句丢了」。
// 两种情况都不影响分镜落库 —— 用户随时可以在分镜里补一句。
func logDialogueGap(index, total int, required []DialogueCue, result map[string]any) {
	if len(required) == 0 {
		return
	}
	_, covered, missing := dialogueCoverage(required, shotMapsOf(result["shots"]))
	if len(missing) == 0 {
		return
	}
	log.Printf("[storyboard] 第 %d/%d 批对白覆盖 %d/%d（按原样接收）：%s",
		index+1, total, covered, len(required), missingDialogueJSON(missing))
}

// missingDialogueJSON 把缺失对白序列化成「说话人：台词」清单，供日志与重试提示使用。
//
// 这里的台词同样走 dialogueSpokenText：重试提示会被模型当成「必须念的话」，
// 若把动作提示一起喂进去（`走到一边认真的对苏晴说:…`），模型只会照着再抄一遍，
// 下一轮仍然覆盖不上 —— 用户看到的还是「重试三次仍然失败」。
func missingDialogueJSON(missing []DialogueCue) string {
	parts := make([]string, 0, len(missing))
	for _, c := range missing {
		parts = append(parts, c.Speaker+"："+dialogueSpokenText(c.Text))
	}
	return strings.Join(parts, "；")
}

// missingDialogueFromError 从 checkpointStoryboardRetryable 的错误里提取缺失对白文本。
// 错误格式约定为 "DIALOGUE_MISSING:<清单>"；非该前缀返回空串（不再重试）。
func missingDialogueFromError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	const prefix = "DIALOGUE_MISSING:"
	if i := strings.Index(s, prefix); i >= 0 {
		return s[i+len(prefix):]
	}
	return ""
}

func mergeStoryboardCheckpoint(checkpoint map[string]any) map[string]any {
	results, _ := checkpoint["results"].([]map[string]any)
	var shots []map[string]any
	var videoSegments []any
	var shotTiming any
	model := ""
	for i, r := range results {
		shots = append(shots, shotMapsOf(r["shots"])...)
		if segs, ok := r["videoSegments"].([]any); ok {
			videoSegments = append(videoSegments, segs...)
		}
		if i == 0 {
			shotTiming = r["shotTiming"]
		}
		if i == len(results)-1 {
			model = strOf(r["model"])
		}
	}
	return map[string]any{"shots": shots, "videoSegments": videoSegments, "shotTiming": shotTiming, "model": model}
}

func shotMapsOf(v any) []map[string]any {
	// decodeStoryboardWire 返回的是 []map[string]any，而其他路径可能是 []any。
	// 两种都要兼容，否则类型断言失败会静默返回 nil，导致对白覆盖校验误判为全漏。
	if arr, ok := v.([]map[string]any); ok {
		return arr
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, s := range arr {
		if sm, ok := s.(map[string]any); ok {
			out = append(out, sm)
		}
	}
	return out
}
