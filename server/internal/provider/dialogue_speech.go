package provider

import (
	"fmt"
	"regexp"
	"strings"
)

// 逐句台词（提示词渲染用）。
//
// 为什么要单独一层：提示词里「念什么」原本只取 shot.staging.speech，
// 而 staging 是「生成出场安排」那一刻的快照。用户改完镜头对白保存后，
// staging.speech 还是旧文本（界面只会提示「出场安排需要更新」），
// 于是——2026-11-14 用户带截图投诉——镜头对白写着
// 「林默（内心旁白）：我变成熊了？！真的假的啊」，
// 成片里却只念出「我变成熊了？！」，后半句「真的假的啊」一个字都没说。
//
// 现在的规则：**对白以 shot.dialogue 为准**。
//   1. staging.speech 与当前对白完全一致 → 沿用 staged 的时间轴（节奏最准）；
//   2. 不一致（被改过 / 根本没写 speech）→ 按当前对白逐句重建，时间按字数铺满镜头。
// 说话人、说话方式优先取对白里的「人名（括注）：」标签，取不到再回落到 staged。

type speechCue struct {
	Text      string
	Speaker   string
	SpeakerID string
	// Mode：onscreen / offscreen / narration
	Mode  string
	Start float64
	End   float64
}

// speechLabelRe 识别「林默：」「林默（内心旁白）：」「老周(OS)：」这类说话人标签。
var speechLabelRe = regexp.MustCompile(`^\s*([\p{L}][\p{L}\p{Zs}·_\-]{0,19})(?:[（(]([^）)\n]{0,20})[）)])?\s*[：:]\s*`)

// 括注里出现这些词就是旁白 / 画外音，不要求人物入镜开口。
var narrationHints = []string{"旁白", "内心", "独白", "心声", "默念"}
var offscreenHints = []string{"画外", "os", "v.o", "vo"}

// speechCuesForShot 决定这个镜头到底念哪几句。
//
// fallback 是本镜头 staging.speech 里已排好的台词（可能为空、可能是旧文本）。
func speechCuesForShot(project, shot map[string]any, fallback []speechCue, dur float64) []speechCue {
	raw := strOf(shot["dialogue"])
	lines, speakers, modes := parseDialogueLines(raw)
	if len(lines) == 0 {
		return fallback
	}

	// 一致就照 staging 的时间轴走（同一句话可能被 staging 拆成多条，按整段比）。
	if joinedSpeechFallback(fallback) == normalizeSpeech(strings.Join(lines, "")) && len(fallback) > 0 {
		return fallback
	}

	// 不一致：对白是用户刚改过的，必须按它念。
	if dur <= 0 {
		dur = float64(len(lines))
	}
	lengths := make([]int, len(lines))
	total := 0
	for i, l := range lines {
		n := len([]rune(l))
		if n == 0 {
			n = 1
		}
		lengths[i] = n
		total += n
	}

	// 说话人 / 说话方式：优先本行标签，其次 staged 的第一条，最后从资产名反查。
	baseSpeaker, baseID := "", ""
	for _, c := range fallback {
		if c.Speaker != "" {
			baseSpeaker, baseID = c.Speaker, c.SpeakerID
			break
		}
	}
	seen := map[string]speechCue{}
	for _, c := range fallback {
		if c.Speaker != "" {
			if _, ok := seen[c.Speaker]; !ok {
				seen[c.Speaker] = c
			}
		}
	}

	out := make([]speechCue, 0, len(lines))
	acc := 0
	for i, line := range lines {
		start := dur * float64(acc) / float64(total)
		acc += lengths[i]
		end := dur * float64(acc) / float64(total)
		cue := speechCue{Text: line, Mode: modes[i], Start: round3(start), End: round3(end)}
		if sp := speakers[i]; sp != "" {
			cue.Speaker = sp
			if prev, ok := seen[sp]; ok {
				cue.SpeakerID = prev.SpeakerID
			}
		}
		if cue.Speaker == "" {
			cue.Speaker, cue.SpeakerID = baseSpeaker, baseID
		}
		if cue.Speaker != "" && cue.SpeakerID == "" {
			cue.SpeakerID = assetIDByName(project, cue.Speaker)
		}
		out = append(out, cue)
	}
	return out
}

// stagedSpeechCues 把 staging.speech 转成统一结构。
func stagedSpeechCues(rows []map[string]any) []speechCue {
	out := make([]speechCue, 0, len(rows))
	for _, r := range rows {
		text := strOf(r["text"])
		if strings.TrimSpace(text) == "" {
			continue
		}
		out = append(out, speechCue{
			Text:      text,
			Speaker:   strOf(r["speaker"]),
			SpeakerID: strOf(r["speakerId"]),
			Mode:      strOf(r["mode"]),
			Start:     floatOf(r["start"]),
			End:       floatOf(r["end"]),
		})
	}
	return out
}

// parseDialogueLines 把对白按**行**拆成台词（一行一条，行内标点不再切）。
//
// 为什么不在「；。！？」处也切：切碎之后模型会当成多条独立旁白，
// 2026-11-14 实测「林默（内心旁白）：冷静！重启思路，我服了啊」被切成
// 「冷静！」+「重启思路，我服了啊」两条，成片里只念出「冷静！重启思路」，
// 尾句被吞。整行一次给，模型才按一句话读完。
// （字幕侧仍按句切，那是逐条显示，见 render.splitAfterPunct。）
func parseDialogueLines(raw string) ([]string, []string, []string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.TrimSpace(raw) == "" {
		return nil, nil, nil
	}
	var lines, speakers, modes []string
	prevSpeaker, prevMode := "", ""
	for _, chunk := range strings.Split(raw, "\n") {
		text, speaker, mode := "", "", "onscreen"
		if m := speechLabelRe.FindStringSubmatch(chunk); m != nil {
			speaker = strings.TrimSpace(m[1])
			text = strings.TrimSpace(chunk[len(m[0]):])
			if text == "" {
				// 冒号后面是空的：说明这不是标签，原样保留
				speaker, text = "", strings.TrimSpace(chunk)
			} else {
				mode = speechModeOf(m[2])
				// 括注没写、但标签本身就是「旁白 / 画外音 / 解说」时，按旁白处理。
				// 漏了这一步，`旁白：中国人能飞` 会渲染成「旁白画内说话」——
				// 等于让模型给一个不存在的人配口型，成片里还会和角色台词重复念一遍。
				if mode == "onscreen" {
					if m2 := speechSpeakerModeOf(speaker); m2 != "" {
						mode = m2
					}
				}
			}
		} else {
			text = strings.TrimSpace(chunk)
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		// 没有标签的续行沿用上一行的说话人与说话方式，
		// 否则同一个人接着说的后半句会被当成「画内说话」。
		if speaker == "" && prevSpeaker != "" {
			speaker, mode = prevSpeaker, prevMode
		}
		prevSpeaker, prevMode = speaker, mode
		lines = append(lines, text)
		speakers = append(speakers, speaker)
		modes = append(modes, mode)
	}
	return lines, speakers, modes
}

// speechSpeakerModeOf 由「说话人标签本身」判断说话方式（旁白 / 画外音…）。
// 返回空串表示标签没透露方式，保持调用方的默认值。
func speechSpeakerModeOf(speaker string) string {
	s := strings.ToLower(strings.TrimSpace(speaker))
	if s == "" {
		return ""
	}
	for _, k := range []string{"旁白", "解说", "画外音", "画外"} {
		if strings.Contains(s, k) {
			return "narration"
		}
	}
	for _, k := range []string{"内心", "独白", "心声"} {
		if strings.Contains(s, k) {
			return "offscreen"
		}
	}
	return ""
}

// splitNarrationDialogue 把对白拆成「角色台词」和「旁白台词」两部分。
//
// 【为什么必须拆】以前整段对白原样塞进「角色对白：“…”」，用户写的
// `旁白：中国人能飞` 就变成了「角色对白：“旁白：中国人能飞…”」——
// 模型既看到 staging 里那条旁白，又看到角色对白里同样的字，于是同一句念两遍，
// 还把旁白当成了要张口的人物。台词内容一个字都不能丢，只换措辞。
func splitNarrationDialogue(raw string) (character, narration string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.TrimSpace(raw) == "" {
		return "", ""
	}
	var chars, narrs []string
	for _, chunk := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(chunk)
		if line == "" {
			continue
		}
		if m := speechLabelRe.FindStringSubmatch(line); m != nil && strings.TrimSpace(line[len(m[0]):]) != "" {
			if speechSpeakerModeOf(strings.TrimSpace(m[1])) == "narration" {
				narrs = append(narrs, line)
				continue
			}
		}
		chars = append(chars, line)
	}
	return strings.Join(chars, "\n"), strings.Join(narrs, "\n")
}

// 画布配音节点的文本清洗：
//   - 有引号台词时只取引号里的内容（「都市短剧风配音，男声冷峻…逐句：『…』」
//     这种导演说明 + 多角色台词的写法，TTS 会把说明和说话人标签一起念出来）；
//   - 没有引号但有多行「角色：台词」时剥掉说话人标签和括号舞台提示；
//   - 单行普通文本原样保留（用户就是想让 TTS 念这一句）。
//
// 不改写、不润色台词本身，只剥非朗读内容。
var (
	speechQuoteRe = regexp.MustCompile(`[「『“"]([^」』”"]+)[」』”"]`)
	speechStageRe = regexp.MustCompile(`[（(【\[][^）)】\]]*[）)】\]]`)
)

func CleanSpeechText(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return text
	}
	if matches := speechQuoteRe.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		quotes := make([]string, 0, len(matches))
		for _, m := range matches {
			if q := strings.TrimSpace(m[1]); q != "" {
				quotes = append(quotes, q)
			}
		}
		if len(quotes) > 0 {
			return strings.Join(quotes, "\n")
		}
	}
	lines := strings.Split(text, "\n")
	hasLabel := false
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if loc := speechLabelRe.FindStringIndex(line); loc != nil && loc[0] == 0 {
			line = strings.TrimSpace(line[loc[1]:])
			hasLabel = true
		}
		line = strings.TrimSpace(speechStageRe.ReplaceAllString(line, ""))
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	if hasLabel && len(cleaned) > 0 {
		return strings.Join(cleaned, "\n")
	}
	return text
}

// stripSpeechLabels 去掉「旁白：」「画外音：」这类标签，只留要念的字。
func stripSpeechLabels(raw string) string {
	var out []string
	for _, chunk := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(chunk)
		if line == "" {
			continue
		}
		if m := speechLabelRe.FindStringSubmatch(line); m != nil {
			if rest := strings.TrimSpace(line[len(m[0]):]); rest != "" {
				line = rest
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, " ")
}

// speechModeOf 由括注判断说话方式。
func speechModeOf(hint string) string {
	h := strings.ToLower(strings.TrimSpace(hint))
	if h == "" {
		return "onscreen"
	}
	for _, k := range narrationHints {
		if strings.Contains(h, k) {
			return "narration"
		}
	}
	for _, k := range offscreenHints {
		if strings.Contains(h, k) {
			return "offscreen"
		}
	}
	return "onscreen"
}

// joinedSpeechFallback 把 staged 台词拼成一个可比较的串。
func joinedSpeechFallback(cues []speechCue) string {
	var sb strings.Builder
	for _, c := range cues {
		sb.WriteString(c.Text)
	}
	return normalizeSpeech(sb.String())
}

// normalizeSpeech 去掉标点、空白与引号，只留「说了哪些字」用于比对。
func normalizeSpeech(s string) string {
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			sb.WriteRune(r)
		case r > 127 && !strings.ContainsRune("，。！？；：、“”‘’（）《》…—·【】「」『』", r):
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// assetIDByName 用资产名反查 id（对白里写的是人名，提示词里要挂参考图编号）。
func assetIDByName(project map[string]any, name string) string {
	name = strings.TrimSpace(name)
	if name == "" || project == nil {
		return ""
	}
	assets, _ := project["assets"].([]any)
	for _, raw := range assets {
		a, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(strOf(a["name"])) == name {
			return strOf(a["id"])
		}
	}
	return ""
}

// speechCompletionHint 给「念台词」加一条硬约束。
//
// 2026-11-14 实测（同一份提示词、cdance2.0-fast）：
// 镜头对白「林默（内心旁白）：冷静！重启思路，我服了啊」，
// 从成片里抠音轨做能量统计，第一镜只有两段人声
// （2.06–2.38s「冷静」、3.58–4.76s 约 1 秒的一串音节），
// 12 个字正常要 2.7 秒左右 —— 模型把尾句「我服了啊」自己砍了。
//
// 光有时间轴它不当回事，得把「全文 + 必须逐字念完」明写一遍：
// 全文放在一句连续的指令里，模型才会当成一句话读，而不是按时间轴拆成碎片。
func speechCompletionHint(cues []speechCue, dur float64) string {
	if len(cues) == 0 {
		return ""
	}
	texts := make([]string, 0, len(cues))
	runes := 0
	for _, c := range cues {
		// 剧本里手写的台词常带重复标点（「…那可太好了。。」）。逐字念的要求
		// 不能因为标点叠写就变成「念两遍停两下」，这里只折叠标点、不动文字。
		texts = append(texts, tidyPunct(strings.TrimSpace(c.Text)))
		runes += len([]rune(c.Text))
	}
	// 引号后面不再补句号：台词原文如果带句号，补出来就是「…太好了。」。
	// 原文不带句号时整句读起来也还能接受，而补错标点会直接影响断句。
	hint := "本镜台词全文：「" + strings.Join(texts, "；") +
		"」。必须逐字完整念出：一个字都不能省略、概括、改写或截断，" +
		"也不要把台词变成画面文字；宁可语速略快，也不要少字。"
	if dur > 0 && float64(runes)/dur > 4.5 {
		hint += fmt.Sprintf("本镜台词较密（约 %d 字 / %s 秒），请压缩停顿、语速略快，仍要念完每个字。",
			runes, trimFloat(round3(dur)))
	}
	return hint
}
