// Package render 对应原版成片合成（worker.mjs renderEpisode）的纯计算层。
//
// 之所以独立成一个包而非复用 handler 包的 domain 版实现，是因为
// handler 包 import worker 包（handler/job.go 引用 worker.Worker），
// 而 worker 侧执行合成时拿到的 project/episode 是 JSON 快照解出的
// map[string]any，无法反向依赖 handler。这里把合成所需的时间轴、字幕、
// 配音排布、导出设置全部以 map 形态重新落地，字段形状与原版一致。
package render

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
)

// roundTime 对齐 timeline-core.js roundTime：毫秒精度四舍五入。
func roundTime(v float64) float64 { return math.Round(v*1000) / 1000 }

// Frame 合成时间轴的一帧（一个镜头在成片中的位置）。
type Frame struct {
	Shot       map[string]any
	Index      int
	Start      float64
	End        float64
	Overlap    float64
	Transition string
}

// transitionSettings 对齐 timeline-core.js：cut/fade/wipeleft 三种转场。
func transitionSettings(raw any) (string, float64, error) {
	m, _ := raw.(map[string]any)
	if m == nil {
		return "cut", 0, nil
	}
	typ, _ := m["type"].(string)
	if typ == "" {
		typ = "cut"
	}
	duration := 0.0
	if typ != "cut" {
		duration = numOr(m["duration"], 0.5)
	}
	if typ != "cut" && typ != "fade" && typ != "wipeleft" {
		return "", 0, apperr.New("转场须为硬切、叠化或左擦除，时长 0.1–2 秒")
	}
	if typ != "cut" && (duration < 0.1 || duration > 2) {
		return "", 0, apperr.New("转场须为硬切、叠化或左擦除，时长 0.1–2 秒")
	}
	return typ, roundTime(duration), nil
}

// CompositionTimeline 对齐 timeline-core.js compositionTimeline：
// 按镜头时长与转场 overlap 计算每帧的绝对起止。
func CompositionTimeline(shots []map[string]any) []Frame {
	frames := make([]Frame, 0, len(shots))
	end := 0.0
	for i, shot := range shots {
		transition := "cut"
		overlap := 0.0
		if i > 0 {
			prev := shots[i-1]
			typ, dur, err := transitionSettings(prev["transition"])
			if err != nil {
				// 数据已在入队校验时兜住；这里降级为硬切避免合成中断。
				typ, dur = "cut", 0
			}
			if typ != "cut" {
				overlap = roundTime(math.Min(dur, math.Min(shotDur(prev)/2, shotDur(shot)/2)))
			}
			if overlap > 0 {
				transition = typ
			}
		}
		start := roundTime(end - overlap)
		end = roundTime(start + shotDur(shot))
		frames = append(frames, Frame{Shot: shot, Index: i, Start: start, End: end, Overlap: overlap, Transition: transition})
	}
	return frames
}

func shotDur(shot map[string]any) float64 { return numOr(shot["duration"], 0) }

// ---- 对白说话人标签清洗（对齐 dialogue-text-core.js） ----
//
// 分镜识别产出的 shot.dialogue 形如「沈小满：姐，声音小一点……」。
// 这些「人名：」是剧本元数据，不该出现在成片字幕里。
// 原版在 cuesFor 的兜底分支里调用了 captionDialogue(shot)；v2 早期漏了这一步，
// 于是画面上直接烧出「旁白：」「沈小满：」——这就是「字幕带人名」的来源。

// dialogueLabelRe 对齐 /^\s*([\p{L}][\p{L}\p{Zs}·_-]{0,29}?)(?:[（(][^）)\n]{0,20}[）)])?\s*[：:]\s*/u
// 识别「人名：」以及带括注的「人名（低声）：」。
var dialogueLabelRe = regexp.MustCompile(`^\s*([\p{L}][\p{L}\p{Zs}·_-]{0,29}?)(?:[（(][^）)\n]{0,20}[）)])?\s*[：:]\s*`)

// punctRunRe 对齐 split(/[\n；;。！？!?]+/u)：按标点「整段」切分。
var punctRunRe = regexp.MustCompile(`[\n；;。！？!?]+`)

// labelName 取标签里的人名，非标签或非法名返回空串（对齐 valid()）。
func labelName(chunk string) string {
	m := dialogueLabelRe.FindStringSubmatch(chunk)
	if m == nil {
		return ""
	}
	name := strings.TrimSpace(m[1])
	switch strings.ToLower(name) {
	case "", "http", "https", "ftp", "mailto":
		return ""
	}
	return name
}

// dialogueSpeakers 对齐 dialogueSpeakers(shot)：优先取 staging.speech 的 speaker，
// 为空时回落到「对白里出现过的标签名」。
func dialogueSpeakers(shot map[string]any) []string {
	if staging, ok := shot["staging"].(map[string]any); ok {
		if speech, ok := staging["speech"].([]any); ok {
			var out []string
			seen := map[string]bool{}
			for _, raw := range speech {
				cm, _ := raw.(map[string]any)
				if cm == nil {
					continue
				}
				name := strings.TrimSpace(strOf(cm["speaker"]))
				if name != "" && !seen[name] {
					seen[name] = true
					out = append(out, name)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	dialogue := strOf(shot["dialogue"])
	var out []string
	seen := map[string]bool{}
	for _, chunk := range punctRunRe.Split(dialogue, -1) {
		if name := labelName(chunk); name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// splitAfterPunct 对齐 split(/(?<=[\n；;。！？!?])/u)：在标点之后切开并保留标点。
// RE2 不支持向后断言，所以手写一轮 rune 扫描。
//
// 连续句末标点要并成一次断句：「我变成熊了？！」曾经被切成「我变成熊了？」+「！」，
// 屏幕上就那么单独闪一个叹号当一条字幕。换行仍然是硬断句。
func splitAfterPunct(text string) []string {
	const breaks = "\n；;。！？!?"
	runes := []rune(text)
	var out []string
	var cur strings.Builder
	for i, r := range runes {
		cur.WriteRune(r)
		if !strings.ContainsRune(breaks, r) {
			continue
		}
		if r != '\n' && i+1 < len(runes) && strings.ContainsRune(breaks, runes[i+1]) {
			continue
		}
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// captionText 对齐 captionText(text,shot)：把「已知说话人 + 冒号」前缀从每一行剥掉。
// 只剥在册的名字，避免误伤「注意：小心」这种正文。
func captionText(text string, shot map[string]any) string {
	names := map[string]bool{}
	for _, n := range dialogueSpeakers(shot) {
		names[n] = true
	}
	dialogue := strOf(shot["dialogue"])
	for _, line := range strings.Split(strings.ReplaceAll(dialogue, "\r\n", "\n"), "\n") {
		if name := labelName(line); name != "" {
			names[name] = true
		}
	}
	var sb strings.Builder
	for _, line := range splitAfterPunct(text) {
		if m := dialogueLabelRe.FindStringSubmatch(line); m != nil && names[strings.TrimSpace(m[1])] {
			sb.WriteString(line[len(m[0]):])
		} else {
			sb.WriteString(line)
		}
	}
	return strings.TrimSpace(sb.String())
}

// captionDialogue 对齐 captionDialogue(shot)：去标签后的对白文本。
func captionDialogue(shot map[string]any) string {
	return captionText(strOf(shot["dialogue"]), shot)
}

// Cue 一条字幕。
type Cue struct {
	Text   string
	Start  float64
	End    float64
	Hidden bool
}

// dialogueLines 把对白拆成一条条独立字幕。
//
// 为什么不能直接用 captionText：它按 splitAfterPunct 切开后又无条件拼回去，
// 片段之间连空格都不加。一个镜头里有多句对白时，烧出来就是
// 「Again? The three of you again!Open the gate. Or I'll open it myself.」
// 这样一整坨，从头显示到尾，和语音节奏完全对不上——看起来就是「字幕和说的不是一回事」。
// 这里保留切分结果，每句单独成条。
func dialogueLines(shot map[string]any) []string {
	names := map[string]bool{}
	for _, n := range dialogueSpeakers(shot) {
		names[n] = true
	}
	dialogue := strings.ReplaceAll(strOf(shot["dialogue"]), "\r\n", "\n")
	for _, line := range strings.Split(dialogue, "\n") {
		if name := labelName(line); name != "" {
			names[name] = true
		}
	}
	var out []string
	for _, chunk := range splitAfterPunct(dialogue) {
		if m := dialogueLabelRe.FindStringSubmatch(chunk); m != nil && names[strings.TrimSpace(m[1])] {
			chunk = chunk[len(m[0]):]
		}
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		out = append(out, chunk)
	}
	return out
}

// distributeCues 把多句对白按字符数比例铺满整段时长。
//
// 拿不到语音的真实逐句时间（那需要 ASR 或 TTS 元数据），按字数分配是最接近的估算：
// 短句停留短、长句停留长。总比「整段文字从头挂到尾」强得多。
func distributeCues(lines []string, duration float64) []Cue {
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
	if total == 0 || duration <= 0 {
		return nil
	}
	cues := make([]Cue, 0, len(lines))
	acc := 0
	for i, l := range lines {
		start := duration * float64(acc) / float64(total)
		acc += lengths[i]
		end := duration * float64(acc) / float64(total)
		cues = append(cues, Cue{Text: l, Start: start, End: end})
	}
	return cues
}

// cuesFor 对齐 subtitle-core.js cuesFor：优先 subtitles 数组，其次 subtitle
// 单条，最后用镜头对白兜底。
//
// 兜底必须清洗「人物：」标签（分镜识别的产物），不清洗就会把「旁白：」
// 「沈小满：」直接烧进画面；同时多句对白要按句拆条（dialogueLines），
// 不能拼成一整坨从头挂到尾——那样字幕节奏和语音完全对不上。
// 原版 subtitle-core.js:16 写的是单条 captionDialogue(shot)，v2 在此基础上补了按句拆分。
func cuesFor(shot map[string]any) []Cue {
	duration := shotDur(shot)
	var raw []any
	if subs, ok := shot["subtitles"].([]any); ok && subs != nil {
		raw = subs
	} else if sub, ok := shot["subtitle"].(map[string]any); ok && sub != nil {
		raw = []any{sub}
	} else {
		// 没有显式字幕时按句拆：多句对白要一段一段出现，不能整段糊在画面上。
		lines := dialogueLines(shot)
		if len(lines) == 0 {
			return nil
		}
		if len(lines) == 1 {
			return []Cue{{Text: lines[0], Start: 0, End: duration, Hidden: false}}
		}
		return distributeCues(lines, duration)
	}
	out := make([]Cue, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		start := math.Min(numOr(m["start"], 0), duration)
		end := math.Min(numOr(m["end"], duration), duration)
		if end <= start {
			continue
		}
		out = append(out, Cue{Text: strOf(m["text"]), Start: start, End: end, Hidden: m["hidden"] == true})
	}
	return out
}

// CompositionCues 对齐 subtitle-core.js compositionCues：字幕时间轴
// 叠加到合成帧上（考虑转场 overlap 裁边）。
func CompositionCues(shots []map[string]any) []Cue {
	frames := CompositionTimeline(shots)
	var cues []Cue
	for i, f := range frames {
		right := f.End
		if i+1 < len(frames) {
			right -= frames[i+1].Overlap / 2
		}
		for _, c := range cuesFor(f.Shot) {
			if c.Hidden || strings.TrimSpace(c.Text) == "" {
				continue
			}
			start := roundTime(math.Max(f.Start+c.Start, f.Start+f.Overlap/2))
			end := roundTime(math.Min(f.Start+c.End, right))
			if end > start {
				cues = append(cues, Cue{Text: c.Text, Start: start, End: end})
			}
		}
	}
	sort.Slice(cues, func(i, j int) bool { return cues[i].Start < cues[j].Start })
	return cues
}

// SubtitleSrt 对齐 editor-core.js subtitleSrt：成片字幕 SRT 文本。
func SubtitleSrt(shots []map[string]any) string {
	var sb strings.Builder
	for i, c := range CompositionCues(shots) {
		sb.WriteString(fmt.Sprintf("%d\n%s --> %s\n%s\n\n", i+1, srtStamp(c.Start), srtStamp(c.End), strings.TrimSpace(strings.ReplaceAll(c.Text, "\r", ""))))
	}
	return sb.String()
}

func srtStamp(seconds float64) string {
	ms := int(math.Max(0, math.Round(seconds*1000)))
	h, m, s := ms/3600000, (ms/60000)%60, (ms/1000)%60
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms%1000)
}

// assStamp ASS 时间戳 H:MM:SS.CC（百分秒）。
func assStamp(seconds float64) string {
	cs := int(math.Max(0, math.Round(seconds*100)))
	return fmt.Sprintf("%d:%02d:%05.2f", cs/360000, (cs/6000)%60, float64(cs%6000)/100)
}

// SubtitleFontName 烧字幕用的字体名。
//
// 为什么不能写死「Noto Sans CJK SC」：2026-11-14 用户截图反馈成片字幕全是「▯▯▯」方块、
// 引号却正常 —— 这是典型的「字体里没有中文字形」。硬编码 Noto 在那台机器上不存在
// （Windows 没装，精简 Linux 也没装 fonts-noto-cjk），libass 只能落到一个只有拉丁字形的
// 字体，汉字全变豆腐块，标点符号反而是有的。
//
// 优先级：
//  1. SUBTITLE_FONT 环境变量（显式指定，最终裁决）；
//  2. 随包里带了字体（fonts/qianfilm-sans.ttf）→ 用它的族名 SourceHanSansCN，
//     这样完全不依赖服务器装没装中文字体；
//  3. 按平台给一个「大概率存在」的中文字体。
func SubtitleFontName() string {
	if v := strings.TrimSpace(os.Getenv("SUBTITLE_FONT")); v != "" {
		return v
	}
	// 字体目录里有内置字体（外部 fonts/ 或二进制里释放出来的）就用它，族名固定。
	if hasNamedFont(SubtitleFontsDir()) {
		return subtitleFontName
	}
	switch runtime.GOOS {
	case "windows":
		return "Microsoft YaHei"
	case "darwin":
		return "PingFang SC"
	default:
		return "Noto Sans CJK SC"
	}
}

// SubtitleFontsDir 返回 libass 额外的字体目录（ass 滤镜的 fontsdir）。
//
// 顺序：
//  1. SUBTITLE_FONTS_DIR 环境变量（最终裁决）；
//  2. 工作目录下的 fonts/（本地开发常见）；
//  3. 可执行文件同级的 fonts/（部署时把字体丢在 api 旁边）；
//  4. 都没有 → 把 go:embed 进二进制的字体释放到临时目录，用它。
//
// 第 4 步是保底：哪怕部署时忘了拷 fonts/，烧出来的字幕也不会变豆腐块。
// 返回空串表示不指定，libass 只用系统字体。
func SubtitleFontsDir() string {
	if v := strings.TrimSpace(os.Getenv("SUBTITLE_FONTS_DIR")); v != "" {
		return v
	}
	candidates := []string{"fonts"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "fonts"))
	}
	for _, dir := range candidates {
		if hasNamedFont(dir) || hasFontFile(dir) {
			return dir
		}
	}
	return bundledFontDir()
}

// hasFontFile 判断目录里是否真的有字体文件（只看一层，够用）。
func hasFontFile(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".ttf", ".otf", ".ttc":
			return true
		}
	}
	return false
}

// AssForShots 对齐 delivery-core.js assForShots：字幕烧录用 ASS。
func AssForShots(shots []map[string]any, width, height int, settings map[string]any) string {
	style, _ := settings["subtitleStyle"].(map[string]any)
	position := strOf(style["position"])
	if position == "" {
		position = "bottom"
	}
	color := strOf(style["color"])
	if color == "" {
		color = "#ffffff"
	}
	size := numOr(style["size"], 32)
	background := style["background"] == true
	alignment := map[string]int{"top": 8, "middle": 5, "bottom": 2}[position]
	alignment += map[string]int{"left": -1, "right": 1}[strOf(style["align"])]
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Script Info]\nScriptType: v4.00+\nPlayResX: %d\nPlayResY: %d\nWrapStyle: 0\n", width, height)
	fontSize := int(math.Round(math.Min(float64(width), float64(height)) * size / 720))
	borderStyle := 1
	outline, shadow := 2.0, 1.0
	outlineColor := assColor("#101010", 0)
	backColor := assColor("#000000", 128)
	margin := numOr(style["margin"], float64(height)*0.045*720/float64(min(width, height)))
	margin = math.Round(margin * float64(min(width, height)) / 720)
	if custom, ok := style["outline"].(bool); ok && !custom {
		outline, shadow = 0, 0
	}
	if c := strOf(style["outlineColor"]); c != "" {
		outlineColor = assColor(c, 0)
	}
	if background {
		borderStyle = 3
		outline = 2
		bg := strOf(style["backgroundColor"])
		if bg == "" {
			bg = "#101010"
		}
		outlineColor = assColor(bg, int(math.Round(255*(1-numOr(style["backgroundOpacity"], 100)/100))))
		if _, custom := style["backgroundOpacity"]; custom {
			shadow = 0
		}
	}
	fmt.Fprintf(&sb, "[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(&sb, "Style: Default,%s,%d,%s,&H00FFFFFF,%s,%s,0,0,0,0,100,100,0,0,%d,%g,%g,%d,36,36,%d,1\n",
		SubtitleFontName(), fontSize, assColor(color, 0), outlineColor, backColor, borderStyle, outline, shadow, alignment, int(margin))
	sb.WriteString("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	shadowTags := ""
	if background == false && style["outline"] != false {
		_, hasX := style["shadowX"]
		_, hasY := style["shadowY"]
		_, hasBlur := style["shadowBlur"]
		if hasX || hasY || hasBlur {
			scale := float64(min(width, height)) / 720
			shadowTags = fmt.Sprintf(`{\xshad%.2f\yshad%.2f\blur%.2f}`,
				numOr(style["shadowX"], 1)*scale, numOr(style["shadowY"], 1)*scale, numOr(style["shadowBlur"], 0)*scale)
		}
	}
	for _, c := range CompositionCues(shots) {
		text := strings.TrimSpace(c.Text)
		text = strings.ReplaceAll(text, "\\", "＼")
		text = strings.ReplaceAll(text, "{", "｛")
		text = strings.ReplaceAll(text, "}", "｝")
		text = strings.ReplaceAll(text, "\r", "")
		text = strings.ReplaceAll(text, "\n", "\\N")
		fmt.Fprintf(&sb, "Dialogue: 0,%s,%s,Default,,0,0,0,,%s%s\n", assStamp(c.Start), assStamp(c.End), shadowTags, text)
	}
	return sb.String()
}

func assColor(color string, transparency int) string {
	if !subtitleColorRe.MatchString(color) {
		color = "#ffffff"
	}
	hex := strings.TrimPrefix(color, "#")
	return fmt.Sprintf("&H%02X%s%s%s", transparency, hex[4:6], hex[2:4], hex[:2])
}

var subtitleColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// NormalizeSubtitleStyle is shared by the settings endpoint and the renderer.
func NormalizeSubtitleStyle(raw any) (map[string]any, error) {
	input, _ := raw.(map[string]any)
	color := strOf(input["color"])
	if color == "" {
		color = "#ffffff"
	}
	position := strOf(input["position"])
	if position == "" {
		position = "bottom"
	}
	if !subtitleColorRe.MatchString(color) || (position != "top" && position != "middle" && position != "bottom") {
		return nil, apperr.New("字幕样式无效")
	}
	size, err := boundedNumber(numOr(input["size"], 32), "字幕字号", 18, 72)
	if err != nil {
		return nil, err
	}
	style := map[string]any{
		"size": size, "color": strings.ToLower(color), "position": position, "background": input["background"] == true,
	}
	if align := strOf(input["align"]); align != "" {
		if align != "left" && align != "center" && align != "right" {
			return nil, apperr.New("字幕对齐方式无效")
		}
		style["align"] = align
	}
	if outline, ok := input["outline"].(bool); ok {
		style["outline"] = outline
	}
	for _, field := range []string{"backgroundColor", "outlineColor"} {
		if value := strOf(input[field]); value != "" {
			if !subtitleColorRe.MatchString(value) {
				return nil, apperr.New("字幕样式无效")
			}
			style[field] = strings.ToLower(value)
		}
	}
	for _, field := range []struct {
		key, label string
		min, max   float64
	}{
		{"backgroundOpacity", "字幕背景不透明度", 0, 100},
		{"margin", "字幕边距", 0, 400},
		{"shadowX", "字幕阴影水平偏移", -20, 20},
		{"shadowY", "字幕阴影垂直偏移", -20, 20},
		{"shadowBlur", "字幕阴影模糊", 0, 10},
	} {
		if value, ok := input[field.key].(float64); ok {
			value, err := boundedNumber(value, field.label, field.min, field.max)
			if err != nil {
				return nil, err
			}
			style[field.key] = value
		}
	}
	return style, nil
}

// ---- 配音排布（map 版，对齐 dubbing-core.js dubTiming） ----

// DubClip 一句已生成配音在镜头内的排布。
type DubClip struct {
	Line     map[string]any
	Version  map[string]any
	Start    float64
	Duration float64
	End      float64
}

// DubIssue 配音问题。
type DubIssue struct {
	LineID  string
	Type    string
	Message string
}

// 音色 id 允许空格与括号：内置音色库（provider/voicecatalog.go）里的
// 「Chinese (Mandarin)_Warm_Girl」就是这种写法，用原来的 `^[-\\w]{1,100}$`
// 会在导出时被判非法，成片直接导不出来。
var voiceIDRe = regexp.MustCompile(`^[\w \-.()（）]{1,100}$`)

// voiceSettings 对齐 dubbing-core.js voiceSettings。
func voiceSettings(value any) (map[string]any, error) {
	if value == nil {
		return nil, nil
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil, apperr.New("请选择配音音色")
	}
	voiceID, _ := m["voiceId"].(string)
	voiceID = strings.TrimSpace(voiceID)
	if !voiceIDRe.MatchString(voiceID) {
		return nil, apperr.New("请选择配音音色")
	}
	speed := numOr(m["speed"], 1)
	if speed < 0.5 || speed > 2 {
		return nil, apperr.New("语速须在 0.5–2 之间")
	}
	out := map[string]any{"voiceId": voiceID, "speed": speed}
	// pitch 也要带上：混音本身不用它（音调在 TTS 合成时已经烘进音频），
	// 但配音版本靠这份 map 做指纹比对，丢了 pitch 会导致「改了音调不重配」。
	if pitch := numOr(m["pitch"], 0); pitch != 0 {
		out["pitch"] = pitch
	}
	if style := strOf(m["style"]); style != "" {
		out["style"] = style
	}
	return out, nil
}

// lineVoice 对齐 dubbing-core.js lineVoice。
func lineVoice(project, episode, line map[string]any) (map[string]any, error) {
	speakerID, _ := line["speakerId"].(string)
	var actor map[string]any
	if speakerID != "" {
		assets, _ := project["assets"].([]any)
		for _, a := range assets {
			am, _ := a.(map[string]any)
			if am["id"] == speakerID && am["kind"] == "character" && am["archived"] != true {
				actor = am
				break
			}
		}
		if actor == nil {
			return nil, apperr.New("配音角色不存在或已归档")
		}
	}
	var voice any
	if vo, ok := line["voiceOverride"]; ok && vo != nil {
		voice = vo
	} else if actor != nil && actor["speechVoice"] != nil {
		voice = actor["speechVoice"]
	} else if speakerID == "" && episode["narrationVoice"] != nil {
		voice = episode["narrationVoice"]
	}
	if voice == nil {
		if speakerID != "" {
			return nil, apperr.New("请先保存角色的配音音色")
		}
		return nil, apperr.New("请先保存旁白音色")
	}
	return voiceSettings(voice)
}

// speechFingerprint 对齐 speechFingerprint()。
func speechFingerprint(line, voice map[string]any) string {
	speakerID, _ := line["speakerId"].(string)
	text, _ := line["text"].(string)
	// 与 handler 侧同源：pitch 非零时插在 speed 与 text 之间。
	// 少这一项，「只调音调」在导出时会被判成「没变化」，把旧配音当成新的用。
	parts := []any{speakerID, voice["voiceId"], voice["speed"]}
	if pitch := numOr(voice["pitch"], 0); pitch != 0 {
		parts = append(parts, pitch)
	}
	parts = append(parts, text)
	raw, _ := json.Marshal(parts)
	return string(raw)
}

// activeDub 对齐 activeDub()。
func activeDub(line map[string]any) map[string]any {
	versions, _ := line["versions"].([]any)
	activeID, _ := line["activeVersion"].(string)
	for _, v := range versions {
		if vm, ok := v.(map[string]any); ok && vm["id"] == activeID {
			return vm
		}
	}
	return nil
}

// DubTiming 对齐 dubTiming()：台词排布与问题清单（map 版）。
//
// 【自定义音色关闭时恒为空】2026-11-20 用户要求不再合成声音。
// 老项目的 dubbing.lines 还留在数据里（含已生成的配音版本），如果这里照旧返回
// clip，导出阶段 buildShotArgs 会把它们混进成片 —— 用户听到的还是那把后期嗓子，
// 与「只用模型自带声音」直接矛盾。所以开关关闭时这里直接返回空，
// 成片音轨就是视频原声，也不需要 AssertDubbingReady 再去校验配音完整性。
func DubTiming(project, episode, shot map[string]any) ([]DubClip, []DubIssue, float64) {
	if !provider.CustomVoiceEnabled {
		return nil, nil, 0
	}
	dub, _ := shot["dubbing"].(map[string]any)
	var lines []any
	if dub != nil {
		lines, _ = dub["lines"].([]any)
	}
	if dub != nil && dub["enabled"] == false {
		return nil, nil, 0
	}
	var clips []DubClip
	var issues []DubIssue
	for _, raw := range lines {
		line, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		lineID, _ := line["id"].(string)
		if line["enabled"] == false {
			continue
		}
		voice, err := lineVoice(project, episode, line)
		if err != nil {
			issues = append(issues, DubIssue{LineID: lineID, Type: "voice", Message: err.Error()})
		}
		version := activeDub(line)
		if version == nil {
			issues = append(issues, DubIssue{LineID: lineID, Type: "missing", Message: "台词尚未生成配音"})
			continue
		}
		if voice != nil {
			if fp, _ := version["fingerprint"].(string); fp != "" && fp != speechFingerprint(line, voice) {
				issues = append(issues, DubIssue{LineID: lineID, Type: "stale", Message: "台词或音色已修改，请重新生成或选择匹配版本"})
			}
		}
		start := numOr(line["start"], 0)
		vdur := numOr(version["duration"], 0)
		rate := numOr(line["playbackRate"], 0)
		if rate == 0 {
			rate = 1
		}
		end := start + vdur/rate
		if end > shotDur(shot)+0.025 {
			issues = append(issues, DubIssue{LineID: lineID, Type: "overflow", Message: "配音超出镜头时长"})
		}
		clips = append(clips, DubClip{Line: line, Version: version, Start: start, Duration: vdur / rate, End: end})
	}
	ordered := append([]DubClip(nil), clips...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Start < ordered[j].Start })
	previousEnd := 0.0
	for _, c := range ordered {
		if c.Start < previousEnd-0.025 {
			id, _ := c.Line["id"].(string)
			issues = append(issues, DubIssue{LineID: id, Type: "overlap", Message: "台词时间重叠，请调整起点或顺序排列"})
		}
		if c.End > previousEnd {
			previousEnd = c.End
		}
	}
	end := 0.0
	for _, c := range clips {
		if c.End > end {
			end = c.End
		}
	}
	return clips, issues, end
}

// AssertDubbingReady 对齐 dubbing.mjs assertDubbingReady。
func AssertDubbingReady(project, episode map[string]any) error {
	shots, _ := episode["shots"].([]any)
	for i, raw := range shots {
		shot, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		_, issues, _ := DubTiming(project, episode, shot)
		if len(issues) > 0 {
			return apperr.WithStatus(409, fmt.Sprintf("镜头 %d：%s，请在角色配音中处理", i+1, issues[0].Message))
		}
	}
	return nil
}

// ---- 导出设置（map 版，对齐 delivery-core.js deliverySettings） ----

var mediaAudioRe = regexp.MustCompile(`^/media/[a-f0-9-]{36}\.(mp3|wav)$`)

// DeliverySettings 对齐 deliverySettings()。返回 nil 表示参数无效（已由调用方校验兜底）。
func DeliverySettings(raw any) (map[string]any, error) {
	value, _ := raw.(map[string]any)
	if value == nil {
		value = map[string]any{}
	}
	resolution := numOr(value["resolution"], 720)
	if resolution != 720 && resolution != 1080 && resolution != 1440 && resolution != 2160 {
		return nil, apperr.New("导出格式无效")
	}
	subtitleMode, _ := value["subtitleMode"].(string)
	if subtitleMode == "" {
		// 默认烧进画面：预览里看得到字幕，成片就该有字幕。
		// 独立 SRT 仍然会一并导出，但普通用户拿到 .srt 往往打不开也用不上。
		subtitleMode = "burn"
	}
	if subtitleMode != "sidecar" && subtitleMode != "burn" {
		return nil, apperr.New("导出格式无效")
	}
	style, err := NormalizeSubtitleStyle(value["subtitleStyle"])
	if err != nil {
		return nil, err
	}
	ov, err := boundedNumber(numOr(value["originalVolume"], 1), "原声响度", 0, 2)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"resolution":     resolution,
		"subtitleMode":   subtitleMode,
		"originalVolume": ov,
		"subtitleStyle":  style,
	}
	for _, kind := range []string{"voice", "music"} {
		t, _ := value[kind].(map[string]any)
		if t == nil {
			continue
		}
		u, _ := t["url"].(string)
		if u == "" {
			continue
		}
		if !mediaAudioRe.MatchString(u) {
			return nil, apperr.New("音频地址无效")
		}
		vol := 1.0
		if kind == "music" {
			vol = 0.2
		}
		start, err := boundedNumber(numOr(t["start"], 0), "音频起点", 0, 600)
		if err != nil {
			return nil, err
		}
		sourceStart, err := boundedNumber(numOr(t["sourceStart"], 0), "音频素材起点", 0, 600)
		if err != nil {
			return nil, err
		}
		duration, err := boundedNumber(numOr(t["duration"], 0), "音频截取长度", 0, 600)
		if err != nil {
			return nil, err
		}
		fadeIn, err := boundedNumber(numOr(t["fadeIn"], 0), "音频淡入", 0, 10)
		if err != nil {
			return nil, err
		}
		fadeOut, err := boundedNumber(numOr(t["fadeOut"], 0), "音频淡出", 0, 10)
		if err != nil {
			return nil, err
		}
		volume, err := boundedNumber(numOr(t["volume"], vol), "音频响度", 0, 2)
		if err != nil {
			return nil, err
		}
		name := strOf(t["name"])
		if len([]rune(name)) > 120 {
			name = string([]rune(name)[:120])
		}
		if name == "" {
			name = "音频"
		}
		out[kind] = map[string]any{
			"url": u, "name": name, "start": start, "sourceStart": sourceStart,
			"duration": duration, "fadeIn": fadeIn, "fadeOut": fadeOut,
			"volume": volume, "loop": kind == "music" && t["loop"] == true,
		}
	}
	return out, nil
}

func boundedNumber(v float64, label string, min, max float64) (float64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < min || v > max {
		return 0, apperr.New(fmt.Sprintf("%s须在 %g–%g 之间", label, min, max))
	}
	return math.Round(v*1000) / 1000, nil
}

func numOr(v any, fallback float64) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return fallback
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}
