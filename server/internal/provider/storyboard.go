package provider

import (
	"fmt"
	"log"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
)

// 本文件 1:1 移植原项目 shot-plan-core.js + storyboard-plan-core.js 的纯函数：
// planShots / dialogueSeconds / contentSeconds / allocateSeconds /
// finalizeStoryboard / demoPlannedShots / demoStoryboard / storyboardPlan。
// 这些是「分镜时长规划」的核心数值算法，live 模式下用于把模型返回的子镜头
// 时长按对白底线与相对节奏校准到目标片长，demo 模式下用于生成本地演示分镜。

// ShotPlan 对齐 planShots() 的返回值。
type ShotPlan struct {
	Mode        string
	Target      int
	Preferred   int
	Count       int
	Durations   []int
	MinSeconds  int
	MaxSeconds  int
	MinSegments int
	MaxSegments int
	MaxShots    int
	Model       string
}

func failPlan(msg string) error {
	// 必须返回 AppError：这些都是可直接展示给用户的中文原因。之前用 fmt.Errorf，
	// worker 只做类型断言认不出，统一被兜底成「任务执行失败，请检查服务配置后重试。」，
	// 真正的失败原因（分段超限/对白过长/时长不足）全部丢失，排查时完全看不到线索。
	return apperr.WithStatus(502, msg)
}

// planShots 对齐 planShots(target,preferred)。
func planShots(target, preferred int) (ShotPlan, error) {
	if target < 5 || target > 600 {
		return ShotPlan{}, failPlan("单集目标时长须为 5–600 秒")
	}
	if preferred < 2 || preferred > 15 {
		return ShotPlan{}, failPlan("单镜头目标时长须为 2–15 秒")
	}
	count := min(40, (target+preferred-1)/preferred, target/2)
	base := target / count
	extra := target % count
	durations := make([]int, count)
	for i := 0; i < count; i++ {
		durations[i] = base
		if i < extra {
			durations[i]++
		}
	}
	return ShotPlan{Mode: "legacy", Target: target, Preferred: preferred, Count: count, Durations: durations}, nil
}

// storyboardPlan 对齐 storyboardPlan()（auto 模式时长规划）。
// bounds 为 [min,max]，由 video-model-core 决定；这里传入已解析的范围。
func storyboardPlan(project map[string]any, options map[string]any, boundsMin, boundsMax int) (ShotPlan, error) {
	target := intOf(project["duration"])
	if target < 5 || target > 600 {
		return ShotPlan{}, failPlan("单集目标时长须为 5–600 秒")
	}
	return planStoryboard(target, boundsMin, boundsMax)
}

func planStoryboard(target, boundsMin, boundsMax int) (ShotPlan, error) {
	minSeconds := boundsMin
	if minSeconds < 2 {
		minSeconds = 2
	}
	// 分段上限跟视频模型走，不再写死 15 秒：
	// 一个分段就是一次视频生成请求，模型支持多长就能排多长（Seedance 2.5 是 4–30 秒）。
	// 以前这里 min(15,…) 把 30 秒的模型也压到 15 秒，一句 17 秒的长对白就因为
	// 「超过当前分段最长 15 秒」整集判死——限制是我们自己加的，不是模型的要求。
	maxSeconds := boundsMax
	if maxSeconds < minSeconds {
		maxSeconds = minSeconds
	}
	if maxSeconds > 60 {
		maxSeconds = 60
	}
	minSegments := (target + maxSeconds - 1) / maxSeconds
	maxSegments := min(40, target/minSeconds)
	if minSegments > maxSegments {
		return ShotPlan{}, failPlan("当前分段范围无法覆盖目标片长，请扩大范围或调整目标")
	}
	return ShotPlan{
		Mode: "auto", Target: target,
		MinSeconds: minSeconds, MaxSeconds: maxSeconds,
		MinSegments: minSegments, MaxSegments: maxSegments,
		MaxShots: min(200, target*2),
	}, nil
}

// dialogueSeconds 对齐 dialogueSeconds(dialogue)：按中文每秒4字、英文每秒2.5词、
// 标点停顿0.15秒估算对白朗读时长。
func dialogueSeconds(dialogue string) int {
	text := dialogue
	text = dialogueSpeakerRe.ReplaceAllString(text, "")
	text = dialogueParenRe.ReplaceAllString(text, "")
	han := hanCount(text)
	words := wordCount(text)
	pauses := len(pauseRe.FindAllString(text, -1))
	if han == 0 && words == 0 {
		return 1
	}
	v := math.Ceil(float64(han)/4 + float64(words)/2.5 + float64(pauses)*0.15 + 1)
	return max(1, int(v))
}

var dialogueSpeakerRe = regexp.MustCompile(`(?:^|[\n；;])\s*[^：:\n；;]{1,30}[：:]`)
var dialogueParenRe = regexp.MustCompile(`[（(][^）)]*[）)]`)
var pauseRe = regexp.MustCompile(`[，。！？；,.!?;]`)

func hanCount(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			n++
		}
	}
	return n
}

func wordCount(s string) int {
	return len(wordRe.FindAllString(s, -1))
}

var wordRe = regexp.MustCompile(`[a-zA-Z]+(?:'[a-zA-Z]+)?`)

// contentSeconds 对齐 contentSeconds(shot)：按动作词/标点/景别估算内容时长。
func contentSeconds(shot map[string]any) int {
	desc := strOf(shot["description"])
	actions := len(actionRe.FindAllString(desc, -1))
	camera := strOf(shot["camera"])
	puncts := len(sentencePunctRe.FindAllString(desc, -1))
	extra := 0
	if regexp.MustCompile(`特写|沉默|停顿|凝视`).MatchString(camera + " " + desc) {
		extra = 1
	}
	v := 2 + float64(actions)*1.3 + math.Min(3, float64(puncts))*0.5 + float64(extra)
	d := dialogueSeconds(strOf(shot["dialogue"]))
	if int(v) < d {
		return d
	}
	return int(math.Round(v))
}

var actionRe = regexp.MustCompile(`走|跑|起身|转身|打开|关闭|拿起|放下|接过|递给|坐下|穿过|推开|抬头|低头|望向|转向|举起|落下`)
var sentencePunctRe = regexp.MustCompile(`[，。；]`)

// allocateSeconds 对齐 allocateSeconds()：带权有界分配（二分逼近 + 余数按小数优先）。
func allocateSeconds(total int, weights []int, lower, upper []int) ([]int, error) {
	lowerSum := 0
	upperSum := 0
	for i := range lower {
		lowerSum += lower[i]
		upperSum += upper[i]
	}
	if lowerSum > total || upperSum < total {
		return nil, failPlan("对白和动作所需时长超出当前规划，请调整片长或分段范围")
	}
	clamp := func(n float64, i int) float64 {
		if n < float64(lower[i]) {
			return float64(lower[i])
		}
		if n > float64(upper[i]) {
			return float64(upper[i])
		}
		return n
	}
	maxUpper := 0
	for i := range upper {
		ui := upper[i]
		if weights[i] > 0 {
			r := int(math.Ceil(float64(ui) / float64(weights[i])))
			if r > maxUpper {
				maxUpper = r
			}
		}
	}
	lo, hi := 0.0, float64(maxUpper)+1
	for n := 0; n < 80; n++ {
		mid := (lo + hi) / 2
		s := 0.0
		for i, w := range weights {
			s += clamp(float64(w)*mid, i)
		}
		if s > float64(total) {
			hi = mid
		} else {
			lo = mid
		}
	}
	values := make([]float64, len(weights))
	result := make([]int, len(weights))
	sum := 0
	for i, w := range weights {
		values[i] = clamp(float64(w)*(lo+hi)/2, i)
		result[i] = int(math.Floor(values[i]))
		sum += result[i]
	}
	left := total - sum
	type item struct {
		i int
		f float64
	}
	order := make([]item, len(weights))
	for i := range weights {
		order[i] = item{i: i, f: values[i] - math.Floor(values[i])}
	}
	sort.SliceStable(order, func(a, b int) bool {
		if order[a].f != order[b].f {
			return order[a].f > order[b].f
		}
		return order[a].i < order[b].i
	})
	for left > 0 {
		moved := false
		for _, it := range order {
			if result[it.i] < upper[it.i] && left > 0 {
				result[it.i]++
				left--
				moved = true
			}
		}
		if !moved {
			return nil, failPlan("无法分配镜头时长")
		}
	}
	return result, nil
}

// demoPlannedShots 对齐 demoPlannedShots()（legacy 模式演示分镜）。
func demoPlannedShots(episodeScript, episodeTitle string, plan ShotPlan) []map[string]any {
	lines := splitLines(episodeScript)
	explicit := filterShotLines(lines)
	parts := explicit
	if len(parts) == 0 {
		parts = lines
	}
	cameras := []string{"全景 · 建立环境", "中景 · 跟随行动", "近景 · 情绪细节"}
	shots := make([]map[string]any, 0, len(plan.Durations))
	for i, duration := range plan.Durations {
		idx := 0
		if len(parts) > 0 {
			idx = min(len(parts)-1, i*len(parts)/len(plan.Durations))
		}
		part := episodeTitle
		if len(parts) > 0 {
			part = parts[idx]
		}
		dialogue := regexpMatch(part, `[“"]([^”"]+)[”"]`, "")
		shots = append(shots, map[string]any{
			"description": truncate(fmt.Sprintf("【演示分镜 %d/%d，请完善动作】%s", i+1, len(plan.Durations), part), 4000),
			"dialogue":    truncate(dialogue, 1000),
			"duration":    duration,
			"camera":      cameras[i%3],
		})
	}
	return shots
}

// demoStoryboard 对齐 demoStoryboard()（auto 模式演示分镜）。
func demoStoryboard(episodeScript, episodeTitle string, plan ShotPlan, newID func() string) []map[string]any {
	parts := splitLines(episodeScript)
	count := min(40, plan.Target, max(plan.MinSegments, (plan.Target+5)/6, min(len(parts), 40)))
	spoken := map[string]bool{}
	cameras := []string{"远景", "中景跟拍", "表情特写"}
	shots := make([]map[string]any, 0, count)
	for i := 0; i < count; i++ {
		idx := 0
		if len(parts) > 0 {
			idx = min(len(parts)-1, i*len(parts)/count)
		}
		part := episodeTitle
		if len(parts) > 0 {
			part = parts[idx]
		}
		dialogue := ""
		if !spoken[part] {
			dialogue = truncate(regexpMatch(part, `[“"「]([^”"」]+)[”"」]`, ""), 1000)
			spoken[part] = true
		}
		camera := cameras[i%3]
		d := contentSeconds(map[string]any{"description": part, "dialogue": dialogue, "camera": camera})
		if d < 1 {
			d = 1
		}
		if d > plan.MaxSeconds {
			d = plan.MaxSeconds
		}
		shots = append(shots, map[string]any{
			"id":          newID(),
			"description": truncate(fmt.Sprintf("【演示子镜头 %d，请核对】%s", i+1, part), 4000),
			"dialogue":    dialogue,
			"camera":      camera,
			"duration":    d,
		})
	}
	return shots
}

// ---- 辅助 ----

// ResizeStaging retimes the stage to match the new shot duration.
func ResizeStaging(shot map[string]any, from, to float64) {
	if stage, ok := shot["staging"].(map[string]any); ok {
		shot["staging"] = resizeStagingMap(stage, from, to)
	}
}

// finalizeStoryboard 对齐 finalizeStoryboard(shots,starts,plan,{source,flexible,deferBudget})：
// 把模型返回的子镜头时长按对白底线与分段容量校准，输出 videoSegments 与 shotTiming。
//
// deferBudget 对应原版的分批用法：某一批只是整集的一段，它的目标片长只是估计值，
// 精确预算要留给整集那次统一平衡，否则每批都会因为「本批时长凑不满整集目标」而误判失败。
func finalizeStoryboard(shots []map[string]any, starts []int, plan ShotPlan, flexible, deferBudget bool) ([]map[string]any, [][]string, map[string]any, error) {
	if len(shots) == 0 {
		return nil, nil, nil, failPlan("模型没有返回任何镜头，本次未修改项目；请确认本集剧本内容后重试")
	}
	// 镜头数「多了」不判死。
	//
	// 这里原来写的是 `len(shots) > plan.MaxShots` → 「镜头结果须包含 1–120 个镜头」。
	// 两个问题：提示词给的其实是**本批**预算（常见 4–8 个），报出来的 120 和真实
	// 上限毫无关系，用户看到这句话完全无从下手；而且 normalize 的自动拆镜经常在
	// 模型给的镜头数之上再放大一次，等于我们拆出来的镜头反过来判模型的罪。
	// 一份已经完整返回、结构合法的分镜，不该因为多了一两个镜头就整集白跑：
	// 超出的部分由调用方用 fitShotBudget 合并到本集上限，合并只动版面、不丢对白。
	if len(shots) > plan.MaxShots {
		log.Printf("[storyboard] 镜头数 %d 超过规划上限 %d，按原样接收（时长与分段仍按对白底线校准）",
			len(shots), plan.MaxShots)
	}
	if len(starts) == 0 || starts[0] != 1 {
		return nil, nil, nil, failPlan("模型未返回有效的视频分段起点，本次未覆盖已有镜头")
	}
	for i, v := range starts {
		if v < 1 || v > len(shots) || (i > 0 && v <= starts[i-1]) {
			return nil, nil, nil, failPlan("模型未返回有效的视频分段起点，本次未覆盖已有镜头")
		}
	}
	maxSeconds := plan.MaxSeconds
	if maxSeconds < 1 {
		maxSeconds = 15
	}
	// 单个子镜头的对白朗读时长超过单段上限（常见：一句 60+ 字要 17 秒，而单段 15 秒）。
	//
	// 以前这里直接判死，让用户「按句分镜」——可提示词里本来就要求模型这么做，
	// 模型没照做时重试三次发的是同样的请求，整集白跑。按句拆镜头是纯机械操作，
	// 代码替它做：一句台词不删，只在段内多切一刀，分段起点整体后移。
	shots, starts = splitLongDialogueShots(shots, starts, maxSeconds)
	// 分组
	var groups [][]map[string]any
	for i, start := range starts {
		end := len(shots) + 1
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		groups = append(groups, shots[start-1:end-1])
	}
	if !flexible && (len(groups) < plan.MinSegments || len(groups) > plan.MaxSegments) {
		return nil, nil, nil, failPlan("模型的分段数量无法覆盖目标片长，本次未覆盖已有镜头")
	}
	estimates := make([]int, len(shots))
	clamped := 0
	for i, s := range shots {
		d := intOf(s["duration"])
		if d < 1 {
			d = 1
		}
		if d > maxSeconds {
			d = maxSeconds
			clamped++
		}
		estimates[i] = d
	}
	if clamped > 0 {
		// 时长只是「相对节奏」的权重，最终会被 allocateSeconds 按对白底线重新
		// 分配到 MinSeconds–MaxSeconds 区间；模型写了 20 秒不该让整批重试到死。
		log.Printf("[storyboard] %d 个子镜头时长超出 %d 秒上限，已按上限折算继续", clamped, maxSeconds)
	}
	heuristic := make([]int, len(shots))
	uniformEstimates := true
	firstEstimate := estimates[0]
	firstHeuristic := -1
	for i, s := range shots {
		h := contentSeconds(s)
		heuristic[i] = h
		if estimates[i] != firstEstimate {
			uniformEstimates = false
		}
		if i == 0 {
			firstHeuristic = h
		} else if h != firstHeuristic {
			// heuristic 是否也 uniform 由下面判断
		}
	}
	heuristicUniform := true
	for _, h := range heuristic[1:] {
		if h != heuristic[0] {
			heuristicUniform = false
		}
	}
	uniform := uniformEstimates && !heuristicUniform
	weights := estimates
	if uniform {
		weights = heuristic
	}
	floors := make([]int, len(shots))
	for i, s := range shots {
		floors[i] = dialogueSeconds(strOf(s["dialogue"]))
	}
	if flexible {
		var newGroups [][]map[string]any
		offset := 0
		for _, group := range groups {
			var parts [][]map[string]any
			var current []map[string]any
			seconds := 0
			for _, shot := range group {
				floor := floors[offset]
				offset++
				if floor > plan.MaxSeconds {
					return nil, nil, nil, failPlan("第 " + itoaStr(offset) + " 个子镜头的对白至少需要 " + itoaStr(floor) + " 秒，超过当前分段最长 " + itoaStr(plan.MaxSeconds) + " 秒；请将长对白按句分镜或扩大分段范围，已有内容未修改")
				}
				if len(current) > 0 && seconds+floor > plan.MaxSeconds {
					parts = append(parts, current)
					current = nil
					seconds = 0
				}
				current = append(current, shot)
				seconds += floor
			}
			if len(current) > 0 {
				parts = append(parts, current)
			}
			newGroups = append(newGroups, parts...)
		}
		groups = newGroups
		if !deferBudget {
			if len(groups)*plan.MaxSeconds < plan.Target {
				for len(groups)*plan.MaxSeconds < plan.Target {
					best := -1
					for i, g := range groups {
						if len(g) > 1 && (best < 0 || len(g) > len(groups[best])) {
							best = i
						}
					}
					if best < 0 {
						break
					}
					group := groups[best]
					cut := (len(group) + 1) / 2
					groups = append(groups[:best], append([][]map[string]any{group[:cut], group[cut:]}, groups[best+1:]...)...)
				}
			}
		}
		if len(groups) > 40 {
			return nil, nil, nil, failPlan("完整对白与场景需要超过 40 个视频分段，请按分集继续；已有内容未修改")
		}
	}
	offset := 0
	groupMin := make([]int, len(groups))
	for i, g := range groups {
		floor := plan.MinSeconds
		floorsSum := 0
		for range g {
			floorsSum += floors[offset]
			offset++
		}
		if floorsSum > floor {
			floor = floorsSum
		}
		groupMin[i] = floor
	}
	for _, n := range groupMin {
		if n > plan.MaxSeconds {
			return nil, nil, nil, failPlan("一个分段内的对白过长，请拆句、增加分段或扩大时长范围")
		}
	}
	offset = 0
	groupWeights := make([]int, len(groups))
	for i, g := range groups {
		w := 0
		for range g {
			w += weights[offset]
			offset++
		}
		groupWeights[i] = w
	}
	minimum := 0
	for _, n := range groupMin {
		minimum += n
	}
	capacity := len(groups) * plan.MaxSeconds
	target := plan.Target
	if flexible {
		estimatesSum := 0
		for _, e := range estimates {
			estimatesSum += e
		}
		// 对齐原版：flexible 且 deferBudget 时只取「对白底线」与「容量内估计值」的较大者，
		// 不拿整集 plan.Target 去要求某一批；否则分批的每一批都会因凑不满整集片长而失败。
		if deferBudget {
			target = max(minimum, min(capacity, estimatesSum))
		} else {
			target = max(plan.Target, minimum)
		}
		// 只在「对白底线本身就超过容量」时才算失败；模型估计值偏大属于正常，
		// 交给 allocateSeconds 压进容量即可，不能因此判整单失败。
		if target > capacity {
			return nil, nil, nil, failPlan("已有 " + itoaStr(len(shots)) + " 个子镜头最多覆盖 " + itoaStr(capacity) + " 秒，未达到目标 " + itoaStr(plan.Target) + " 秒；请补充故事内容，已有内容未修改")
		}
	}
	groupDurations, err := allocateSeconds(target, groupWeights, groupMin, repeatInt(plan.MaxSeconds, len(groups)))
	if err != nil {
		return nil, nil, nil, err
	}
	offset = 0
	for i, g := range groups {
		subWeights := make([]int, len(g))
		subFloors := make([]int, len(g))
		for j := range g {
			subWeights[j] = weights[offset+j]
			subFloors[j] = floors[offset+j]
		}
		durations, err := allocateSeconds(groupDurations[i], subWeights, subFloors, repeatInt(plan.MaxSeconds, len(g)))
		if err != nil {
			return nil, nil, nil, err
		}
		for j, s := range g {
			index := offset + j
			s["duration"] = durations[j]
			ResizeStaging(s, float64(estimates[index]), float64(durations[j]))
			s["timing"] = map[string]any{
				"version": 1, "source": "ai", "estimatedSeconds": estimates[index],
				"dialogueFloor": floors[index], "plannedSeconds": durations[j],
				"reason": truncate(strOf(s["pacingReason"]), 200),
			}
			delete(s, "pacingReason")
		}
		offset += len(g)
	}
	var videoSegments [][]string
	for _, g := range groups {
		var ids []string
		for _, s := range g {
			ids = append(ids, strOf(s["id"]))
		}
		videoSegments = append(videoSegments, ids)
	}
	shotTiming := map[string]any{
		"mode": "auto", "minSeconds": plan.MinSeconds, "maxSeconds": plan.MaxSeconds, "model": plan.Model,
	}
	return shots, videoSegments, shotTiming, nil
}

func repeatInt(v, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func filterShotLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if regexp.MustCompile(`^镜头\s*\d`).MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

// intOf 把 any 转成 int。
//
// 除了 JSON 反序列化的 float64，还要认模型偶发写成字符串的数字（"5"、"5s"、
// "5秒"）：输出的结构完全合法，只是类型漂移。以前这种漂移会一路变成 0，
// 最后以「模型的子镜头时长超出分段范围」判死整批分镜，重试三次都一样。
func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case float32:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(s, "秒"), "s"))
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f)
		}
	}
	return 0
}

func min(nums ...int) int {
	m := nums[0]
	for _, n := range nums[1:] {
		if n < m {
			m = n
		}
	}
	return m
}

func max(nums ...int) int {
	m := nums[0]
	for _, n := range nums[1:] {
		if n > m {
			m = n
		}
	}
	return m
}
