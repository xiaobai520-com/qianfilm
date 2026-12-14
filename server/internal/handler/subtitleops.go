package handler

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
)

// 本文件移植原项目 public/subtitle-core.js 的纯函数 + editor-core.js 的
// apply-transcript / split-dialogue / import-srt 三个操作，补齐 v2 字幕编辑器
// 里「按原声识别字幕 → 采用 / 按对白分句 / 导入 SRT」的完整链路。

// subtitleSource 对齐 subtitle-analysis-core.js：本地媒体身份 + 裁剪指纹。
func subtitleSource(shot *domain.Shot) string {
	b, _ := json.Marshal([]any{shot.Video, shot.SourceStart, shot.Duration})
	return string(b)
}

// shotDialogueText 取镜头的对白原始文本（供 captionDialogue/captionText 使用）。
func shotDialogueText(shot *domain.Shot) string { return shot.Dialogue }

var dialogueLabelRe = regexp.MustCompile(`^\s*([^：:，,]{1,20})[：:]\s*`)

func validDialogueName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	// 排除常见的旁白/画外音/环境词（对齐原版 validDialogueName 语义）。
	lower := strings.ToLower(name)
	for _, banned := range []string{"旁白", "画外", "os", "vo", "off", "voice", "音效", "环境", "字幕", "说明"} {
		if strings.Contains(lower, banned) {
			return false
		}
	}
	return true
}

// dialogueSpeakersForShot 提取对白里出现的说话人（用于去除人名标签）。
func dialogueSpeakersForShot(shot *domain.Shot) []string {
	var names []string
	for _, line := range strings.Split(shot.Dialogue, "\n") {
		if m := dialogueLabelRe.FindStringSubmatch(line); m != nil {
			n := strings.TrimSpace(m[1])
			if n != "" && validDialogueName(n) {
				names = append(names, n)
			}
		}
	}
	return names
}

// splitAfterPunct 在句末标点（\n；;。！？!?）后切分，保留标点。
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

// captionTextForShot 对齐 captionText(text,shot)：去除对白里的「人名：」标签。
func captionTextForShot(text string, shot *domain.Shot) string {
	names := map[string]bool{}
	for _, n := range dialogueSpeakersForShot(shot) {
		names[n] = true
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

// captionDialogueForShot 对齐 captionDialogue(shot)：去标签后的对白文本。
func captionDialogueForShot(shot *domain.Shot) string {
	return captionTextForShot(shot.Dialogue, shot)
}

// splitDialogue 对齐 splitDialogue(shot)：按句末标点把对白拆成多条字幕，
// 时长按字符占比分配。
func splitDialogue(shot *domain.Shot) ([]any, error) {
	text := captionDialogueForShot(shot)
	re := regexp.MustCompile(`[^。！？!?\n]+[。！？!?]?`)
	chunks := re.FindAllString(text, -1)
	if len(chunks) == 0 {
		return nil, apperr.New("没有可拆分的对白")
	}
	if len(chunks) > 50 {
		return nil, apperr.New("对白超过 50 句，请手动调整")
	}
	total := 0
	for _, c := range chunks {
		total += len([]rune(c))
	}
	if total == 0 {
		return nil, apperr.New("对白为空")
	}
	var out []any
	time := 0.0
	for i, c := range chunks {
		start := time
		if i == len(chunks)-1 {
			time = shot.Duration
		} else {
			time = round3(time + shot.Duration*float64(len([]rune(c)))/float64(total))
		}
		out = append(out, map[string]any{
			"text": strings.TrimSpace(c), "start": round3(start),
			"end": round3(time), "hidden": false,
		})
	}
	return out, nil
}

// parseSrt 对齐 parseSrt(text,offset)：解析 SRT 文本。
func parseSrt(text string, offset float64) ([]map[string]any, error) {
	if len([]rune(text)) > 1000000 {
		return nil, apperr.New("SRT 文件不能超过 100 万字")
	}
	if math.IsNaN(offset) || math.Abs(offset) > 600 {
		return nil, apperr.New("字幕偏移须在 -600–600 秒之间")
	}
	source := strings.TrimPrefix(text, "\uFEFF")
	source = strings.ReplaceAll(source, "\r\n", "\n")
	source = strings.ReplaceAll(source, "\r", "\n")
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, apperr.New("SRT 内容为空")
	}
	stampRe := regexp.MustCompile(`^(\d{1,2}):([0-5]\d):([0-5]\d)[,.](\d{3})$`)
	stamp := func(s string) (float64, bool) {
		m := stampRe.FindStringSubmatch(s)
		if m == nil {
			return 0, false
		}
		h := atoiF(m[1])
		mi := atoiF(m[2])
		se := atoiF(m[3])
		ms := atoiF(m[4])
		return h*3600 + mi*60 + se + ms/1000, true
	}
	blocks := regexp.MustCompile(`\n[ \t]*\n`).Split(source, -1)
	if len(blocks) > 1000 {
		return nil, apperr.New("单次最多导入 1000 条字幕")
	}
	var out []map[string]any
	for i, block := range blocks {
		lines := strings.Split(block, "\n")
		if len(lines) > 0 && regexp.MustCompile(`^\d+$`).MatchString(lines[0]) {
			lines = lines[1:]
		}
		if len(lines) == 0 {
			continue
		}
		arrowRe := regexp.MustCompile(`^\s*(\S+)\s+-->\s+(\S+)\s*$`)
		m := arrowRe.FindStringSubmatch(lines[0])
		if m == nil {
			return nil, apperr.New("第 " + itoaI(i+1) + " 条字幕时间格式错误")
		}
		value := strings.TrimSpace(strings.Join(lines[1:], "\n"))
		start, ok1 := stamp(m[1])
		end, ok2 := stamp(m[2])
		if !ok1 || !ok2 {
			return nil, apperr.New("SRT 时间格式应为 00:00:01,000")
		}
		start = round3(start + offset)
		end = round3(end + offset)
		if value == "" || len([]rune(value)) > 1000 || start < 0 || end <= start {
			return nil, apperr.New("第 " + itoaI(i+1) + " 条字幕文字或时间无效")
		}
		out = append(out, map[string]any{"text": value, "start": start, "end": end, "hidden": false})
	}
	return out, nil
}

// importSrt 对齐 importSrt(shots,text,offset)：按本集时间轴拆分字幕到各镜头。
func importSrt(e *domain.Episode, text string, offset float64) error {
	if len(e.Shots) == 0 {
		return apperr.New("请先添加镜头")
	}
	cues, err := parseSrt(text, offset)
	if err != nil {
		return err
	}
	frames := compositionFrames(e)
	total := 0.0
	if len(frames) > 0 {
		total = frames[len(frames)-1].end
	}
	for _, c := range cues {
		if c["end"].(float64) > total {
			return apperr.New("字幕超出本集 " + trimZero(total) + " 秒，请调整偏移或镜头时长")
		}
	}
	// 先全部校验通过再写回，保证原子性。
	type mapped struct {
		shot *domain.Shot
		cues []any
	}
	var results []mapped
	for i, f := range frames {
		left := round3(f.start + f.overlap/2)
		right := f.end
		if i+1 < len(frames) {
			right = round3(f.end - frames[i+1].overlap/2)
		}
		var picked []any
		for _, c := range cues {
			cs := c["start"].(float64)
			ce := c["end"].(float64)
			if ce > left && cs < right {
				picked = append(picked, map[string]any{
					"text":   c["text"],
					"start":  round3(math.Max(cs, left) - f.start),
					"end":    round3(math.Min(ce, right) - f.start),
					"hidden": false,
				})
			}
		}
		validated, err := validateCuesCues(picked, f.shot.Duration)
		if err != nil {
			return err
		}
		results = append(results, mapped{shot: f.shot, cues: validated})
	}
	for _, r := range results {
		r.shot.Subtitles = r.cues
		r.shot.Subtitle = nil
	}
	return nil
}

// applyTranscript 对齐 editor-core apply-transcript：把 ASR 识别结果采用为字幕。
func applyTranscript(shot *domain.Shot) error {
	m, ok := shot.SubtitleAnalysis.(map[string]any)
	if !ok || m == nil {
		return apperr.New("请先完成人声识别")
	}
	if source, _ := m["source"].(string); source != subtitleSource(shot) {
		return apperr.New("视频或裁剪范围已变化，请重新识别人声")
	}
	cuesRaw, ok := m["cues"].([]any)
	if !ok {
		// JSON 反序列化后可能仍是 []any
		if raw, ok2 := m["cues"]; ok2 {
			cuesRaw, _ = raw.([]any)
		}
	}
	cues, err := validateCuesCues(cuesRaw, shot.Duration)
	if err != nil {
		return err
	}
	shot.Subtitles = cues
	shot.Subtitle = nil
	return nil
}

// cleanCaptionSpeakers 对齐 cleanCaptionSpeakers(shot)：去除字幕里的人名标签。
func cleanCaptionSpeakers(shot *domain.Shot) error {
	var cues []any
	if len(shot.Subtitles) > 0 {
		for _, c := range shot.Subtitles {
			if cm, ok := c.(map[string]any); ok {
				cues = append(cues, map[string]any{
					"text":   captionTextForShot(strOf(cm["text"]), shot),
					"start":  cm["start"],
					"end":    cm["end"],
					"hidden": cm["hidden"] == true,
				})
			}
		}
	} else if cm, ok := shot.Subtitle.(map[string]any); ok {
		cues = append(cues, map[string]any{
			"text":   captionTextForShot(strOf(cm["text"]), shot),
			"start":  cm["start"],
			"end":    cm["end"],
			"hidden": cm["hidden"] == true,
		})
	}
	validated, err := validateCuesCues(cues, shot.Duration)
	if err != nil {
		return err
	}
	shot.Subtitles = validated
	shot.Subtitle = nil
	return nil
}

// ---- 辅助 ----

type compFrame struct {
	shot    *domain.Shot
	start   float64
	end     float64
	overlap float64
}

// compositionFrames 对齐 compositionTimeline(shots)：计算各镜头在本集时间轴的位置与重叠。
func compositionFrames(e *domain.Episode) []compFrame {
	var frames []compFrame
	at := 0.0
	for i := range e.Shots {
		shot := &e.Shots[i]
		overlap := transitionOverlap(shot.Transition, shot.Duration)
		start := at
		at += shot.Duration
		end := at
		if i > 0 {
			start = round3(start - frames[i-1].overlap/2)
		}
		frames = append(frames, compFrame{shot: shot, start: start, end: end, overlap: overlap})
	}
	return frames
}

// transitionOverlap 对齐 timeline-core 的转场重叠计算（简化为常见转场类型）。
func transitionOverlap(transition any, duration float64) float64 {
	m, ok := transition.(map[string]any)
	if !ok {
		return 0
	}
	typ := strOf(m["type"])
	if typ == "" || typ == "cut" {
		return 0
	}
	if v, ok := m["duration"].(float64); ok && v > 0 {
		return math.Min(v, duration)
	}
	return 0
}

// validateCuesCues 校验 []any 形态的字幕（复用 editor.go 的 validateCues 逻辑）。
func validateCuesCues(cues []any, duration float64) ([]any, error) {
	if len(cues) > 50 {
		return nil, apperr.New("每个镜头最多 50 条字幕")
	}
	out := make([]any, 0, len(cues))
	prevEnd := 0.0
	for _, raw := range cues {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, apperr.New("字幕格式无效")
		}
		text := strOf(m["text"])
		if text == "" || len([]rune(text)) > 1000 {
			return nil, apperr.New("字幕文本无效")
		}
		start := numOr(m["start"], -1)
		end := numOr(m["end"], -1)
		if start < 0 || end <= start || start < prevEnd-0.001 || end > duration+0.001 {
			return nil, apperr.New("字幕时间须在 0–" + trimZero(duration) + " 秒内，结束晚于开始且不重叠")
		}
		prevEnd = end
		out = append(out, map[string]any{
			"text": strings.TrimSpace(text), "start": round3(start),
			"end": round3(end), "hidden": m["hidden"] == true,
		})
	}
	return out, nil
}

func atoiF(s string) float64 {
	var n float64
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + float64(c-'0')
	}
	return n
}

func itoaI(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func trimZero(v float64) string {
	s := strings.TrimRight(strings.TrimRight(strconvF(v), "0"), ".")
	if s == "" {
		return "0"
	}
	return s
}

func strconvF(v float64) string {
	return strconv.FormatFloat(v, 'f', 6, 64)
}
