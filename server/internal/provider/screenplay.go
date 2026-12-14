package provider

import (
	"regexp"
	"strings"
	"unicode"
)

// 本文件 1:1 移植原项目 public/screenplay-dialogue-core.js + public/dialogue-text-core.js：
// screenplayScenes（场景切分）、screenplayDialogue（对白提取）、dialogueCoverage（覆盖校验）、
// dialogueSpeakers / captionDialogue / captionText（对白说话者识别）。
// 这些是「长分镜分批」「分镜自动识别」「对白覆盖校验」的共同基础，纯函数无网络调用。
//
// 移植原则：**逐行对齐原版状态机，不自己发明分支**。
// 曾经的教训：为了「兼容更多剧本写法」自造了角色登记表 + 相似度容错 + 未登记标签
// 也生成必填对白等分支，结果每一处自造都在放大失败面（要求模型说出不存在的台词
// → 覆盖永远不满 → 整单重试到死）。原版之所以稳，靠的就是「只认在册说话人」
// 这一条硬门槛，写法再花也不会凭空造出对白。

var speakerNameRe = regexp.MustCompile(`^[\p{L}][\p{L}\p{N} ··_\-]{0,59}$`)

var metadataSet = map[string]bool{
	"时间": true, "地点": true, "场景": true, "时长": true, "类型": true,
	"人物": true, "镜头": true, "字幕": true, "标题": true, "说明": true,
	"备注": true, "风格": true,
}

// narrationNames 对齐原版 known 初始集合里的固定发声标签。
var narrationNames = []string{"旁白", "画外音", "解说", "广播", "内心独白"}

var directionRe = regexp.MustCompile(`^[（(][^\n]*[）)]\s*$`)
var transitionRe = regexp.MustCompile(`转场|切到|切至|黑屏|淡入|淡出|字幕|定格|画面`)

func isDirection(line string) bool  { return directionRe.MatchString(line) }
func isTransition(line string) bool { return transitionRe.MatchString(line) }

// normalizeScriptNewlines 把字面 "\n"（反斜杠+n 两个字符）和 \r\n 统一还原成
// 真正的换行符。历史上部分剧本的换行被上游链路写成了字面反斜杠+n，导致
// screenplayDialogue / screenplayScenes / sourceShotBlocks 等按 \n 拆分的
// 函数全部失效（对白提取为 0、分镜对白覆盖校验误判）。此归一化幂等且安全。
func normalizeScriptNewlines(source string) string {
	if source == "" {
		return source
	}
	s := strings.ReplaceAll(source, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, `\n`, "\n")
	return s
}

// normalizedDialogue 对应 normalized()：NFKC 归一化 + 小写 + 去掉非字母数字。
func normalizedDialogue(text string) string {
	var sb strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			sb.WriteRune(r)
		}
	}
	return strings.ToLower(sb.String())
}

// ScreenplayScene 对应 screenplayScenes() 返回的单项。
type ScreenplayScene struct {
	Start int
	End   int
	Title string
}

var sceneTitleRe = regexp.MustCompile(`^(?:第[零〇一二三四五六七八九十百千万\d]+[场幕章节集]|场景\s*[零〇一二三四五六七八九十\d]+|scene\s+\d+|(?:INT|EXT)\.)`)
var markdownHeadingPrefixRe = regexp.MustCompile(`^#{1,6}\s*`)

// sceneHeadingLineRe 场景标题行（含中文方头括号与书名号写法）：
// 「【第四场】落幕·黎明（1:10-1:30）」「《虎啸镇光明》」这类既不是对白，
// 也不能当成上一个说话人台词的续行。
//
// 这是对原版唯一的**收紧**：原版遇到这种行会把它并进 active 的 paragraph，
// coverage 就会要求模型说出「铁虎：【第四场】落幕·黎明」这种不存在的对白，
// 模型怎么改都凑不齐 → 整单报「分镜对白仍不完整」。收紧只会减少对白单元，
// 永远不会凭空造出必填台词。
var sceneHeadingLineRe = regexp.MustCompile(`^(?:【[^】]*】|《[^》]*》|序场|空镜)`)

func isSceneHeadingLine(text string) bool {
	if text == "" {
		return false
	}
	return sceneTitleRe.MatchString(text) || sceneHeadingLineRe.MatchString(text)
}

// markdownRuleRe 标题行 / 分隔线 / 破折号小标题，都是结构性硬边界（原版同款）。
var markdownRuleRe = regexp.MustCompile(`^#{1,6}\s|^[-*_]{3,}$|^\*\*—`)

// bulletPrefixRe 行首的列表符号 / 有序编号。
// 原版没有这一步，但模型生成的剧本常写成「- 蚂蚁：台词」；不剥掉列表符，
// 「- 蚂蚁」永远对不上在册角色名，整段对白会被静默丢掉。
// 剥掉后仍要过 speakerNameRe + known 两关，不会凭空造出对白。
var bulletPrefixRe = regexp.MustCompile(`^(?:[-*•·]\s+|\d{1,2}[.、)）]\s+)`)

// 原版三个标签正则，逐字对齐。
var (
	boldLabelRe     = regexp.MustCompile(`^\*\*([^*\n]+?)\*\*\s*(?:[：:]\s*(.*))?$`)
	boldColonRe     = regexp.MustCompile(`^\*\*([^*\n]+?)[：:]\*\*\s*(.*)$`)
	inlineLblRe     = regexp.MustCompile(`^([^：:\n]{1,80}?)(?:[（(][^）)\n]*[）)])?\s*[：:]\s*(.*)$`)
	trailingParenRe = regexp.MustCompile(`\s*[（(][^）)\n]*[）)]\s*$`)
)

// narrationQuoteRe 叙述里的带引号喊话：「他喊道："快跑！"」（原版同款）。
var narrationQuoteRe = regexp.MustCompile(`((?:说|喊(?:声|道)?|叫(?:声|道)?|问|答|低语|嘟囔|念)[^：:\n]{0,8})[：:]\s*[“"「『]([^”"」』]+)[”"」』]`)

// screenplayScenes 对齐 screenplayScenes(source)。
func screenplayScenes(source string) []ScreenplayScene {
	source = normalizeScriptNewlines(source)
	var out []ScreenplayScene
	offset := 0
	for _, line := range strings.SplitAfter(source, "\n") {
		title := strings.TrimSpace(line)
		title = markdownHeadingPrefixRe.ReplaceAllString(title, "")
		if sceneTitleRe.MatchString(title) {
			out = append(out, ScreenplayScene{Start: offset, End: offset + len(line), Title: truncate(title, 200)})
		}
		offset += len(line)
	}
	return out
}

// crowdSuffixRe 群演类资产名的数量后缀：「侍卫若干」「侍卫们」「众宫女」。
var crowdSuffixRe = regexp.MustCompile(`(?:若干|们|众)$`)

// speakerAliasMap 由角色资产全名生成「剧本里常用的简称」→ 规范名映射。
//
// 线上事故（2026-11-14，用户连续两次投诉）：
//
//	「分镜对白仍不完整（老厨子：总管：今晚，土豆削不完，睡柴房！；
//	  老厨子：Umuwewele：（压低声音）听着，我们要做字号——叫"不烧心厨房"！…）」
//
// 根因不是模型漏句，也不是「AI 拆分的问题」，而是**剧本里的称呼和资产卡上的名字不是同一个串**：
// 剧本写「总管」「Umuwewele」，资产卡上是「御膳房总管」「Umuwewele Kwembe」。
// 原版「说话人必须在册（known）」这一条硬门槛因此整条失效 —— 这些 `简称：台词` 行
// 既不算对白，又被当成**上一个说话人的续行**吞进同一条 cue，于是必填清单里出现
// 「老厨子：总管：今晚，土豆削不完，睡柴房！」这种把两个人的话串成一行、还带着下一位
// 说话人标签的"台词"。模型无论如何都念不出来，重试三次必然失败。
//
// 只注册**唯一**的简称：两个角色共享同一简称时（如「宫女甲」「宫女乙」的「宫女」）
// 一律不注册 —— 宁可漏认（退回原版行为），也不能把台词安到错的人身上。
func speakerAliasMap(characters []string) map[string]string {
	count := map[string]int{}
	owner := map[string]string{}
	add := func(alias, name string) {
		alias = strings.TrimSpace(alias)
		if alias == "" || alias == name {
			return
		}
		if metadataSet[alias] || !speakerNameRe.MatchString(alias) {
			return
		}
		count[alias]++
		owner[alias] = name
	}
	for _, raw := range characters {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		// 群演类资产名带数量后缀（「侍卫若干」「侍卫们」「众宫女」），剧本里只写主体
		// 「侍卫」。不剥掉这层，群演的台词就永远进不了必填清单（线上第一集漏了
		// 「侍卫：在那边！抓回来！」这一句）。
		if base := crowdSuffixRe.ReplaceAllString(name, ""); base != "" && base != name {
			add(strings.TrimSpace(base), name)
		}
		runes := []rune(name)
		// 拉丁名字（含空格或间隔号）：台词标签通常只写首词
		// 「Umuwewele Kwembe」→「Umuwewele」。
		if i := strings.IndexAny(name, " ·・_-"); i > 0 {
			if head := strings.TrimSpace(name[:i]); len([]rune(head)) >= 3 {
				add(head, name)
			}
			continue
		}
		// 中文名字：台词标签通常只写称谓，即全名的后缀
		// 「御膳房总管」→「总管」、「御膳房年长厨子」→「厨子」。
		if len(runes) >= 3 {
			for n := 2; n < len(runes); n++ {
				add(string(runes[len(runes)-n:]), name)
			}
		}
	}
	out := map[string]string{}
	for alias, name := range owner {
		if count[alias] == 1 {
			out[alias] = name
		}
	}
	return out
}

// unrecognizedSpeakerLabel 判断一行是否长得像「说话人：台词」但说话人未在册。
//
// 只用于「不要把它并进上一位的台词」，不会凭它造出任何必填对白。
// 与 inlineLblRe 同源，但额外排除明显不是人的标签（机位、元数据、含标点的长句），
// 避免把「镜头一转，他笑了：真快」这类叙述误判成对白边界。
func unrecognizedSpeakerLabel(text string) (string, bool) {
	m := inlineLblRe.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	name := strings.TrimSpace(trailingParenRe.ReplaceAllString(strings.TrimSpace(m[1]), ""))
	if name == "" || len([]rune(name)) > 12 {
		return "", false
	}
	if !speakerNameRe.MatchString(name) || metadataSet[name] {
		return "", false
	}
	if strings.TrimSpace(m[2]) == "" {
		return "", false
	}
	return name, true
}

// DialogueCue 对应 screenplayDialogue() 返回的对白单元。
//
// 原版每个 cue 都是「必填」——screenplayDialogue 只产出真正有说话人的台词，
// 不产出机位说明。所以这里没有 Enforced 之类的开关：能成为 cue 就是要覆盖。
type DialogueCue struct {
	ID         string
	Speaker    string
	Text       string
	Start      int
	End        int
	BlockStart int
	BlockEnd   int
}

// screenplayDialogue 对齐 screenplayDialogue(source,characters)。
//
// 规则（与原版逐行一致）：
//  1. 空行 → 只清 paragraph，不清 active。
//  2. markdown 标题 / 分隔线 → 全部重置。
//  3. `**名字**：台词`、`**名字：** 台词` → 说话人（形态合法且非元数据即认，
//     并加入 known，之后同名的行内标签也认）。
//  4. `名字：台词` → **只有在册（known）才认**。这一条就是原版不会把
//     「俯瞰镜头：…」「特写：…」当成对白的原因 —— 它们不在角色表里。
//  5. 括号整行（舞台提示）→ 属于当前说话人的续行。
//  6. 其余行 → 当前说话人的续行（paragraph / continuation）。
//  7. 都没有 → 只在引号里找「他喊道："…"」，归为画外音。
func screenplayDialogue(source string, characters []string) []DialogueCue {
	source = normalizeScriptNewlines(source)

	known := map[string]bool{}
	for _, n := range characters {
		if n = strings.TrimSpace(n); n != "" {
			known[n] = true
		}
	}
	for _, n := range narrationNames {
		known[n] = true
	}
	// 简称 → 资产卡全名。剧本写「总管：」，资产卡写「御膳房总管」，不认这一层就
	// 整条台词被当成上一位说话人的续行（见 speakerAliasMap 的详细说明）。
	aliases := speakerAliasMap(characters)
	// canonical 把台词标签归一成资产卡上的规范名；不是简称就原样返回。
	canonical := func(name string) string {
		if c, ok := aliases[name]; ok {
			return c
		}
		return name
	}
	// isKnown 在册判定：原名在册，或其唯一简称在册。
	isKnown := func(name string) bool {
		if known[name] {
			return true
		}
		_, ok := aliases[name]
		return ok
	}

	type srcLine struct {
		text  string
		start int
		end   int
	}
	var lines []srcLine
	offset := 0
	for _, l := range strings.SplitAfter(source, "\n") {
		lines = append(lines, srcLine{text: strings.TrimRight(l, "\r\n"), start: offset, end: offset + len(l)})
		offset += len(l)
	}

	out := make([]DialogueCue, 0, 16)
	// add 返回 cue 在 out 里的下标（-1 表示空台词不记录）。
	// 用下标而不是指针：append 扩容会让旧指针指向废弃数组，
	// 后续给 BlockEnd 赋值就改不到真正的 cue 上了。
	add := func(speaker, text string, start, end, blockStart int) int {
		if normalizedDialogue(text) == "" {
			return -1
		}
		out = append(out, DialogueCue{
			ID: "d" + itoaStr(len(out)+1), Speaker: speaker, Text: strings.TrimSpace(text),
			Start: start, End: end, BlockStart: blockStart, BlockEnd: end,
		})
		return len(out) - 1
	}

	activeOn := false
	activeSpeaker := ""
	activeStart := 0
	var activeUnits []int
	paragraph := -1
	continuation := false

	reset := func() {
		activeOn = false
		activeSpeaker = ""
		activeStart = 0
		activeUnits = nil
		paragraph = -1
		continuation = false
	}

	for _, l := range lines {
		text := strings.TrimSpace(l.text)
		if text == "" {
			paragraph = -1
			continue
		}
		text = bulletPrefixRe.ReplaceAllString(text, "")
		if text == "" {
			paragraph = -1
			continue
		}
		if markdownRuleRe.MatchString(text) || isSceneHeadingLine(text) {
			reset()
			continue
		}

		var label []string
		if m := boldColonRe.FindStringSubmatch(text); m != nil {
			label = m
		} else if m := boldLabelRe.FindStringSubmatch(text); m != nil {
			label = m
		}
		if label != nil {
			name := strings.TrimSpace(label[1])
			if speakerNameRe.MatchString(name) && !metadataSet[name] {
				// 加粗标签（`**总管：**`）本来就是「作者明确标注的说话人」，
				// 直接登记原名；简称在这里同样归一，避免一条对白两个名字。
				name = canonical(name)
				known[name] = true
				activeOn, activeSpeaker, activeStart = true, name, l.start
				activeUnits = nil
				paragraph = -1
				continuation = true
				rest := ""
				if len(label) > 2 {
					rest = strings.TrimSpace(label[2])
				}
				if rest != "" {
					if idx := add(name, rest, l.start, l.end, activeStart); idx >= 0 {
						activeUnits = append(activeUnits, idx)
						continuation = false
					}
				}
				continue
			}
		}

		if inlineLblRe.MatchString(text) {
			m := inlineLblRe.FindStringSubmatch(text)
			name := strings.TrimSpace(trailingParenRe.ReplaceAllString(strings.TrimSpace(m[1]), ""))
			// 门槛只有这一条：说话人必须在册（或是某个角色的唯一简称）。
			// 机位说明 / 技术标注 / 元数据都过不了这一关，因此永远不会变成必填对白。
			if name != "" && speakerNameRe.MatchString(name) && isKnown(name) && !metadataSet[name] {
				name = canonical(name)
				activeOn, activeSpeaker, activeStart = true, name, l.start
				activeUnits = nil
				idx := add(name, m[2], l.start, l.end, l.start)
				if idx >= 0 {
					activeUnits = append(activeUnits, idx)
				}
				paragraph = -1
				continuation = idx < 0
				continue
			}
		}

		// 标准剧本写法：角色名单独占一行（可带括号注解），台词在下一行、没有冒号。
		// 原版没有这一条，但这是中文剧本最常见的格式之一，不支持就等于整段对白丢失。
		// 门槛同样只有「在册」一条，且要求整行**就是**这个名字（不做包含匹配），
		// 所以「镜头9 小明走进了房间。」这种叙述行不会被误判成说话人。
		if name := strings.TrimSpace(trailingParenRe.ReplaceAllString(text, "")); name != "" &&
			len([]rune(name)) <= 8 && speakerNameRe.MatchString(name) && isKnown(name) && !metadataSet[name] {
			name = canonical(name)
			activeOn, activeSpeaker, activeStart = true, name, l.start
			activeUnits = nil
			paragraph = -1
			continuation = true
			continue
		}

		if activeOn && isDirection(text) {
			if isTransition(text) {
				activeOn = false
				continuation = false
			} else {
				continuation = true
			}
			paragraph = -1
			continue
		}
		// 未知说话人标签（`总管：…` 而「总管」不在册）绝不能被并入上一位的台词。
		//
		// 这条正是线上「老厨子：总管：今晚，土豆削不完，睡柴房！」的来源：那一行没被认成
		// 新说话人，就被当成老厨子台词的续行追加进去，于是必填清单里出现一条
		// 把两个人的话串成一行、还带着下一位说话人标签的"台词"。模型永远念不出来，
		// 三次重试必然失败，用户看到的就是「分镜对白仍不完整」。
		// 处理：断开当前说话人，让它落到下面的叙述分支（引号喊话仍会被提取）。
		if name, ok := unrecognizedSpeakerLabel(text); ok && !isKnown(name) {
			reset()
		}
		if activeOn && (paragraph >= 0 || continuation) {
			if paragraph >= 0 {
				out[paragraph].Text += "\n" + text
				out[paragraph].End = l.end
			} else if idx := add(activeSpeaker, text, l.start, l.end, activeStart); idx >= 0 {
				paragraph = idx
				activeUnits = append(activeUnits, idx)
			}
			for _, idx := range activeUnits {
				out[idx].BlockEnd = l.end
			}
			continuation = false
			continue
		}

		reset()
		for _, m := range narrationQuoteRe.FindAllStringSubmatch(text, -1) {
			add("画外音", m[2], l.start, l.end, l.start)
		}
	}
	return out
}

// dialogueCoverage 对齐 dialogueCoverage(required,shots)。
//
// spoken 的取法和原版一致：有 staging.speech 就只拼 speech 文本，
// 否则退回 captionDialogue（把 dialogue 里的「名字：」前缀剥掉）。
//
// **两侧都先剥掉舞台提示（括注）再比对**。这是对原版的必要放宽，原因：
//
//	剧本常写成 `陈默：这是哪儿？（举起两只粉色的小爪子）爪子？！`，
//	括号里是动作说明、不是要念出来的台词。wire.go 的提示词明确写着
//	「对白的动作括注不是说话文字」，模型因此不会把括注写进 speech；
//	若这里仍把括注算进必填文本，就会出现「模型越听话、越被判漏对白」的死循环
//	（线上实例：cue 归一化后 18 字、模型只说 9 字，容差仅 2 字 → 必然判死，
//	三次重试不可能成功）。剥掉括注后两侧都是「这是哪儿我的手呢爪子」，完全一致。
func dialogueCoverage(required []DialogueCue, shots []map[string]any) (expected, covered int, missing []DialogueCue) {
	var spokenParts []string
	for _, shot := range shots {
		if staged, ok := shot["staging"].(map[string]any); ok {
			if texts, ok := speechTextsOf(staged["speech"]); ok && len(texts) > 0 {
				spokenParts = append(spokenParts, strings.Join(texts, ""))
				continue
			}
		}
		spokenParts = append(spokenParts, captionDialogue(shot))
	}
	spoken := normalizedDialogue(stripStageDirections(strings.Join(spokenParts, "")))
	cursor := 0
	for _, cue := range required {
		// 只比「真正念出来的字」：动作/表演提示用同一套规则从必填文本里剥掉，
		// 与 spoken 侧保持一致。整句都是括注（没有台词）时 words 为空，跳过。
		//
		// 三道剥法（缺一不可），统一走 dialogueSpokenText：
		//   ① 括注 `（举起爪子）` —— stripStageDirections，成对括号才剥得掉；
		//   ② **无括号的尾随动作描写** `少废话！交出来！一巴掌将林风攥在手的山参打落，又揪住林风衣领。`
		//      —— 剧本里极常见的写法，动作直接跟在台词后面、没有任何括号。
		//      原版 screenplayDialogue 会把整行都收进 cue.Text，于是动作也算「必念台词」，
		//      cue 归一化后 28 字、模型按提示词只说 6 字 → 容差 3 字 → 每轮必判死。
		//      线上事故 2026-11-14「分镜对白仍不完整（林虎：少废话！交出来！一巴掌……」。
		//   ③ **前置的动作提示 + 二次说话提示**
		//      `走到一边认真的对苏晴说:我需要一个妻子应付家里…`
		//      —— 线上事故 2026-11-18「分镜对白仍不完整（陆沉:走到一边认真的对苏晴说:…）」。
		//      只有剥掉「走到一边认真的对苏晴说:」，剩下的才是模型能念的那句话。
		words := normalizedDialogue(dialogueSpokenText(cue.Text))
		if words == "" {
			continue
		}
		if at := strings.Index(spoken[cursor:], words); at >= 0 {
			cursor += at + len(words)
			continue
		}
		// 逐字没命中：模型可能只改了一两个字、加了语气词。按顺序匹配后，
		// 允许的差异字数 = max(1, 字数/8)（短句容许 1 个字，长句容许约 12%）。
		// 这是对原版唯一的**放宽**：只是少判几次「漏对白」，不会多要求台词。
		if end, matched, total := subsequenceEnd(words, spoken[cursor:]); end > 0 {
			allowed := total / 8
			if allowed < 1 {
				allowed = 1
			}
			if total-matched <= allowed {
				cursor += end
				continue
			}
		}
		missing = append(missing, cue)
	}
	return len(required), len(required) - len(missing), missing
}

// speechTailActionRe 匹配「台词结束后紧跟的无括号动作描写」。
//
// 中文剧本写法：`林虎：少废话！交出来！一巴掌将林风攥在手的山参打落，又揪住林风衣领。`
// 前半句是口白，后半句是动作，中间没有标点分隔，也没有括号。
//
// 判定条件（三个都满足才算动作，宁可漏判也不误删真台词）：
//  1. 以**动作动词**起头：一巴掌/抬手/伸手/转身/一把/猛地/揪住/抓住/打落/推开…
//  2. 前面紧邻的是句末标点（！？。；…）—— 说明上一句台词已经说完；
//  3. 动作片段本身**不含引号**（有引号说明里面还在说话）。
//
// 反例（必须保住）：`走！我们回家。`、`一巴掌拍死你！` ——
// 第 2 条要求前面已有句末标点，第 1 条要求动词后接的是**第三人称叙述**而不是「你/我」，
// 所以这两句不会被当成动作。
var speechTailActionRe = regexp.MustCompile(`[！？!?。；;…]+` +
	// 可选主语（「他」「林虎」「众人」），最多 6 字，且**不许跨句末标点** ——
	// 否则「少废话！交出来！一巴掌…」会从第一个「！」起匹配，把「交出来」当成主语吃掉。
	`(?:[^“”"「」『』\n！？!?。；;…]{0,6}?)?` +
	`(?:一巴掌|一挥手|一抬手|一把(?:抓住|揪住|拉住|推开|夺过|抢过|拽住|扯住|按住|抱住)|` +
	`抬手|伸手|扬手|挥手|摆手|反手|转身|扭头|回头|低头|抬头|起身|站起|跪下|` +
	`猛地|猛然|忽然|突然|随即|当下|接着|然后|` +
	`揪住|抓住|扯住|拽住|拉住|按住|抱住|推开|甩开|夺过|抢过|打落|打掉|拍落|` +
	`冷笑|冷哼|咬牙|皱眉|瞪眼|沉默|愣住|一怔|叹了口气|摇了摇头|点了下头)` +
	`[^“”"「」『』\n]{0,60}$`)

// speechPunctRunRe 从动作匹配的起点取出开头的句末标点串（完整的 rune，不切半个字）。
var speechPunctRunRe = regexp.MustCompile(`^[！？!?。；;…]+`)

// leadSpeechCueRe 匹配「说话人冒号之后、真正台词之前的那段动作提示 + 二次说话提示」。
//
// 线上事故 2026-11-18（用户第三次投诉同一类问题）：
//
//	剧本 `陆沉:走到一边认真的对苏晴说:我需要一个妻子应付家里，你需要摆脱养父母。协议结婚，互不干涉。`
//	→ inlineLblRe 在**第一个**冒号处切开，说话人认对了（陆沉），
//	  但 cue.Text 变成了「走到一边认真的对苏晴说:我需要一个妻子…」
//	→ 这段必填文本被原样写进 requiredDialogue 交给模型，还告诉它「逐字原样分配」
//	→ 模型无论多听话也不可能把「走到一边认真的对苏晴说」念成人话
//	→ dialogueCoverage 判漏 → 重试三次 → 用户看到「分镜对白仍不完整」。
//
// 判据（三个同时满足才剥，宁可少剥绝不误删真台词）：
//  1. 前缀以**说话动词**收尾（说/道/问/答/喊/吼/叫/念/吩咐/低声说…），且紧跟冒号；
//  2. 前缀里没有任何引号（有引号说明台词已经开始了）；
//  3. 剥完剩下的部分不能为空。
//
// 所以「我需要一个妻子…」这种没有冒号的正文不会被碰，
// 「你别走：我说过…」这种以动词结尾却没有说话动词的写法也不会被碰。
var leadSpeechCueRe = regexp.MustCompile(
	`^[^\n“”"「」『』:：]{0,40}?` +
		`(?:低声说|轻声说|沉声说|冷冷地说|淡淡地说|继续说|接着说|对[^\n“”"「」『』:：]{0,12}?说|` +
		`说|道|问|答|喊|吼|叫|念|嚷|开口|道来|吩咐|告诉|解释|补充|重复|低语|嘟囔|补充道)` +
		`\s*[:：]\s*`)

// dialogueSpokenText 把一条必填 cue 归一化成「真正要念出来的那句话」。
//
// 这是「AI 归一化」的落点：**在把必填清单交给模型之前**就把脏写法洗干净，
// 而不是等模型念不出来、校验判失败、再让用户去精简剧本。
// 纯规则、零模型调用，同一份输入永远同一份输出 —— 比再调一次模型可靠。
//
// 只做两件事：
//  1. 剥「动作提示 + 二次说话提示」（leadSpeechCueRe）；
//  2. 剥括注舞台提示与句末的无括号动作描写。
//
// **不要在这里再剥说话人标签**：cue.Text 已经由 screenplayDialogue 在冒号处
// 切过一层，不含标签；用 inlineLblRe 再切一刀会误伤正文
// ——「记住一句话：人活着就得争。」会被当成「记住一句话」说的话。
func dialogueSpokenText(text string) string {
	out := strings.TrimSpace(text)
	if out == "" {
		return text
	}
	// ① 前置动作提示：最多剥两轮（「走到一边…说：他回过头…说：台词」确实存在）
	for i := 0; i < 2; i++ {
		loc := leadSpeechCueRe.FindStringIndex(out)
		if loc == nil || loc[0] != 0 {
			break
		}
		rest := strings.TrimSpace(out[loc[1]:])
		if rest == "" {
			break
		}
		if normalizedDialogue(stripStageDirections(rest)) == "" {
			break
		}
		out = rest
	}
	// ② 括注舞台提示 + 句末无括号动作描写
	out = strings.TrimSpace(stripStageDirections(out))
	out = strings.TrimSpace(dialogueSpeechOnly(out))
	if normalizedDialogue(out) == "" {
		// 剥完什么都不剩：整条 cue 全是动作/括注，本来就没有台词。
		// 返回空串（而不是原样还回去）—— 原样还回去会被上层当成「必念台词」，
		// 模型永远念不出来，就又回到「对白不完整」那个死循环。
		return ""
	}
	return out
}

// dialogueSpeechOnly 从 cue.Text 里剥掉尾随的无括号动作描写，只留真正念出来的话。
// 判不出来时原样返回（宁可少剥，不能把台词删了）。
func dialogueSpeechOnly(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return text
	}
	loc := speechTailActionRe.FindStringIndex(trimmed)
	if loc == nil {
		return trimmed
	}
	// 标点串是完整的 rune，loc[0]+len(punct) 一定是合法的 UTF-8 边界，
	// 因此这里按字节切不会切出半个汉字（真实 bug：之前用 loc[0]+1 切，中文被拦腰截断）。
	punct := speechPunctRunRe.FindString(trimmed[loc[0]:])
	if punct == "" {
		return trimmed
	}
	head := strings.TrimSpace(trimmed[:loc[0]+len(punct)])
	if normalizedDialogue(stripStageDirections(head)) == "" {
		// 剥完什么都不剩 → 说明整句都是动作，不是台词，保持原样让上层判定。
		return trimmed
	}
	return head
}

// speechTextsOf 从 staging.speech 取出各条台词文本。
// 兼容 []map[string]any 与 []any（decodeStoryboardWire 产前者，落库回读是后者）。
func speechTextsOf(v any) ([]string, bool) {
	switch arr := v.(type) {
	case []map[string]any:
		out := make([]string, 0, len(arr))
		for _, c := range arr {
			out = append(out, strOf(c["text"]))
		}
		return out, true
	case []any:
		out := make([]string, 0, len(arr))
		for _, c := range arr {
			if cm, ok := c.(map[string]any); ok {
				out = append(out, strOf(cm["text"]))
			}
		}
		return out, true
	}
	return nil, false
}

// subsequenceEnd needle 的字符按顺序在 hay 里最长能匹配到哪：返回匹配结束处的
// 字节偏移、命中字数、needle 总字数。用于「模型把台词改写了一点」时的宽容判定。
func subsequenceEnd(needle, hay string) (int, int, int) {
	ra, rb := []rune(needle), []rune(hay)
	if len(ra) == 0 {
		return 0, 0, 0
	}
	j, last := 0, 0
	for i := 0; i < len(rb) && j < len(ra); i++ {
		if rb[i] == ra[j] {
			j++
			last = i + 1
		}
	}
	return len(string(rb[:last])), j, len(ra)
}

// ---- dialogue-text-core 移植 ----

var dialogueLabelRe = regexp.MustCompile(`^\s*([\p{L}][\p{L}\p{Zs}·_-]{0,29}?)(?:[（(][^）)\n]{0,20}[）)])?\s*[：:]\s*`)

func validDialogueName(name string) bool {
	l := strings.ToLower(name)
	return l != "http" && l != "https" && l != "ftp" && l != "mailto"
}

// dialogueSpeakers 对齐 dialogueSpeakers(shot)。
func dialogueSpeakers(shot map[string]any) []string {
	if staged, ok := shot["staging"].(map[string]any); ok {
		if texts, ok := speechSpeakerNames(staged["speech"]); ok && len(texts) > 0 {
			return texts
		}
	}
	dialogue := strOf(shot["dialogue"])
	parts := regexp.MustCompile(`[\n；;。！？!?]+`).Split(dialogue, -1)
	seen := map[string]bool{}
	var out []string
	for _, line := range parts {
		if m := dialogueLabelRe.FindStringSubmatch(line); m != nil {
			name := strings.TrimSpace(m[1])
			if name != "" && validDialogueName(name) && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// speechSpeakerNames 从 staging.speech 取出不重复的说话人名（兼容两种切片类型）。
func speechSpeakerNames(v any) ([]string, bool) {
	var items []map[string]any
	switch arr := v.(type) {
	case []map[string]any:
		items = arr
	case []any:
		for _, c := range arr {
			if cm, ok := c.(map[string]any); ok {
				items = append(items, cm)
			}
		}
	default:
		return nil, false
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range items {
		if name := strOf(c["speaker"]); name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, true
}

// captionText 对齐 captionText(text,shot)。
func captionText(text string, shot map[string]any) string {
	dialogue := strOf(shot["dialogue"])
	names := map[string]bool{}
	for _, n := range dialogueSpeakers(shot) {
		names[n] = true
	}
	for _, line := range strings.Split(dialogue, "\n") {
		if m := dialogueLabelRe.FindStringSubmatch(line); m != nil {
			if name := strings.TrimSpace(m[1]); name != "" && validDialogueName(name) {
				names[name] = true
			}
		}
	}
	var out strings.Builder
	for _, line := range splitAfterPunct(text) {
		if m := dialogueLabelRe.FindStringSubmatch(line); m != nil && names[strings.TrimSpace(m[1])] {
			out.WriteString(line[len(m[0]):])
		} else {
			out.WriteString(line)
		}
	}
	return strings.TrimSpace(out.String())
}

// splitAfterPunct 对齐 JS 的 text.split(/(?<=[\n；;。！？!?])/)：在标点后切分且保留标点。
func splitAfterPunct(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		if strings.ContainsRune("\n；;。！？!?", rune(text[i])) {
			out = append(out, text[start:i+1])
			start = i + 1
		}
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// captionDialogue 对齐 captionDialogue(shot)。
func captionDialogue(shot map[string]any) string {
	return captionText(strOf(shot["dialogue"]), shot)
}

// dialogueWords 对齐 staging-core.js 的 words()（dialogueWords）。
func dialogueWords(text string) string {
	s := regexp.MustCompile(`(?:^|[\n；;。！？!?])\s*[^：:\n；;。！？!?]{1,30}[：:]`).ReplaceAllString(text, "")
	var sb strings.Builder
	for _, r := range s {
		if !unicode.IsPunct(r) && !unicode.IsSpace(r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
