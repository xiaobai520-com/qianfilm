package story

import (
	"crypto/rand"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

// 1:1 移植原项目 public/story-core.js，纯文本创作工具，无浏览器/数据库依赖。
// 字符串均按 rune 处理（等价 JS 的 UTF-16 语义），中文正确性优先。

const (
	BookLimit        = 1000000
	ChapterLimit     = 500
	ChapterTextLimit = 50000
)

type Obj = map[string]any
type Arr = []any

var TemplateFields = []string{"主角", "场景", "冲突", "结局"}

// headingRe 对齐 JS：/^(?:第[〇零一二三四五六七八九十百千万两\d０-９]+[章节回卷部篇]|(?:chapter|part|book)\s+[\dIVXLCDM]+(?:\s|[.:：-]|$)|(?:序章|楔子|前言|尾声|后记|终章)(?:\s|[：:、.．-]|$))/iu
var headingRe = regexp.MustCompile(`^(?:第[〇零一二三四五六七八九十百千万两\d０-９]+[章节回卷部篇]|(?:[cC]hapter|[pP]art|[bB]ook)\s+[\dIVXLCDM]+(?:\s|[.:：-]|$)|(?:序章|楔子|前言|尾声|后记|终章)(?:\s|[：:、.．-]|$))`)

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 32)
	for i, v := range b {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&15]
	}
	return string(out)
}

func nowStr() string { return time.Now().UTC().Format(time.RFC3339) }

func fail(msg string, status ...int) error {
	s := 400
	if len(status) > 0 {
		s = status[0]
	}
	return apperr.WithStatus(s, msg)
}

// string 对齐 JS 的 string(value,label,max,required)
func str(value, label string, max int, required bool) (string, error) {
	if len([]rune(value)) > max {
		return "", fail(label + "无效或超过 " + itoa(max) + " 字")
	}
	if required && strings.TrimSpace(value) == "" {
		return "", fail(label + "无效或超过 " + itoa(max) + " 字")
	}
	return strings.TrimSpace(value), nil
}

func pick(v string, values []string, label string) (string, error) {
	for _, x := range values {
		if v == x {
			return v, nil
		}
	}
	return "", fail(label + "无效")
}

func integer(v int, min, max int, label string) (int, error) {
	if v >= min && v <= max {
		return v, nil
	}
	return 0, fail(label + "无效")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [24]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func normalizeText(value string) (string, error) {
	s, err := str(value, "正文", BookLimit, true)
	if err != nil {
		return "", err
	}
	s = strings.TrimPrefix(s, "\uFEFF")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u0000", "")
	return s, nil
}

func isHeading(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	return len([]rune(t)) <= 80 && headingRe.MatchString(t)
}

// chunks 把长文本按 max 切块，尽量在换行处断，避开 emoji 中间。
func chunks(text string, max int) []string {
	var result []string
	rest := strings.TrimSpace(text)
	runes := []rune(rest)
	for len(runes) > max {
		cut := max
		// 在 max 之前找最后一个换行（用字节索引换算回 rune 太麻烦，这里按 rune 简化：向上找换行）
		// 对齐 JS：rest.lastIndexOf('\n', max)，cut<max/2 时回退为 max
		lastNL := -1
		for i := max - 1; i >= 0; i-- {
			if runes[i] == '\n' {
				lastNL = i
				break
			}
		}
		if lastNL >= max/2 {
			cut = lastNL
		} else {
			cut = max
		}
		result = append(result, strings.TrimSpace(string(runes[:cut])))
		runes = []rune(strings.TrimSpace(string(runes[cut:])))
	}
	if len(runes) > 0 {
		result = append(result, string(runes))
	}
	return result
}

// SplitNovel 分章。opts 含 mode/targetLength，返回 {chapters, detected, totalCharacters}。
func SplitNovel(value string, opts Obj, uid func() string) (Obj, error) {
	text, err := normalizeText(value)
	if err != nil {
		return nil, err
	}
	mode, _ := opts["mode"].(string)
	if mode == "" {
		mode = "headings"
	}
	if _, err := pick(mode, []string{"headings", "length"}, "分章方式"); err != nil {
		return nil, err
	}
	tl := intNum(opts["targetLength"], 8000)
	if _, err := integer(tl, 500, 30000, "目标章节字数"); err != nil {
		return nil, err
	}

	var sections []Obj
	if mode == "headings" {
		title := "序言"
		var lines []string
		for _, line := range strings.Split(text, "\n") {
			if isHeading(line) {
				joined := strings.TrimSpace(strings.Join(lines, "\n"))
				if joined != "" {
					sections = append(sections, Obj{"title": title, "text": joined})
				} else if title != "序言" {
					sections = append(sections, Obj{"title": title, "text": ""})
				}
				title = strings.TrimSpace(line)
				lines = nil
			} else {
				lines = append(lines, line)
			}
		}
		joined := strings.TrimSpace(strings.Join(lines, "\n"))
		if joined != "" || title != "序言" {
			sections = append(sections, Obj{"title": title, "text": joined})
		}
	}

	detected := false
	if mode == "headings" {
		for _, s := range sections {
			if t, _ := s["title"].(string); isHeading(t) {
				detected = true
				break
			}
		}
	}
	if !detected {
		sections = []Obj{{"title": "正文", "text": text}}
	}

	var chapters Arr
	for _, s := range sections {
		title, _ := s["title"].(string)
		content, _ := s["text"].(string)
		limit := tl
		if detected {
			limit = ChapterTextLimit
		}
		var pieces []string
		if len([]rune(content)) > limit {
			pieces = chunks(content, tl)
		} else {
			pieces = []string{content}
		}
		for j, piece := range pieces {
			t := title
			if detected && len(pieces) > 1 {
				t = title + " · " + itoa(j+1)
			} else if !detected {
				t = "第 " + itoa(j+1) + " 章"
			}
			if len([]rune(t)) > 80 {
				t = string([]rune(t)[:80])
			}
			chapters = append(chapters, Obj{"id": uid(), "title": t, "text": piece})
		}
	}
	if len(chapters) > ChapterLimit {
		return nil, fail("分章超过 " + itoa(ChapterLimit) + " 章，请增加目标字数或分卷导入")
	}
	total := 0
	for _, c := range chapters {
		cm := c.(Obj)
		txt, _ := cm["text"].(string)
		total += len([]rune(txt))
	}
	return Obj{"chapters": chapters, "detected": detected, "totalCharacters": total}, nil
}

func validateChapters(value any, uid func() string, preserveIDs bool) (Arr, error) {
	arr, ok := value.([]any)
	if !ok || len(arr) < 1 || len(arr) > ChapterLimit {
		return nil, fail("章节数量须为 1–500")
	}
	seen := map[string]bool{}
	chapters := make(Arr, 0, len(arr))
	for _, raw := range arr {
		m, ok := raw.(Obj)
		if !ok {
			return nil, fail("章节数据无效")
		}
		id := uid()
		if preserveIDs {
			id, _ = m["id"].(string)
		}
		if seen[id] {
			return nil, fail("章节编号重复")
		}
		seen[id] = true
		title, err := str(strOf(m["title"]), "章节标题", 80, true)
		if err != nil {
			return nil, err
		}
		text, err := str(strOf(m["text"]), "章节正文", ChapterTextLimit, false)
		if err != nil {
			return nil, err
		}
		chapters = append(chapters, Obj{"id": id, "title": title, "text": text})
	}
	total := 0
	for _, c := range chapters {
		cm := c.(Obj)
		total += len([]rune(cm["title"].(string))) + len([]rune(cm["text"].(string)))
	}
	if total > BookLimit {
		return nil, fail("小说全文最多 100 万字")
	}
	return chapters, nil
}

// NewBook 新建小说（body 含 title/text/mode/targetLength/sourceName 或 backup）。
func NewBook(body Obj, uid func() string) (Obj, error) {
	timestamp := nowStr()
	backup, hasBackup := body["backup"].(Obj)
	var chapters Arr
	var title, sourceName string
	if hasBackup {
		if backup["format"] != "tago-novel-book" || intNum(backup["version"], 0) != 1 {
			return nil, fail("不是支持的小说库备份")
		}
		chaptersRaw, _ := backup["chapters"].(Arr)
		var err error
		chapters, err = validateChapters(chaptersRaw, uid, false)
		if err != nil {
			return nil, err
		}
		title = strOf(body["title"])
		if title == "" {
			title = strOf(backup["title"])
		}
		sourceName = strOf(body["sourceName"])
		if sourceName == "" {
			sourceName = "粘贴文本"
		}
	} else {
		split, err := SplitNovel(strOf(body["text"]), body, uid)
		if err != nil {
			return nil, err
		}
		chaptersRaw, _ := split["chapters"].(Arr)
		var err2 error
		chapters, err2 = validateChapters(chaptersRaw, uid, true)
		if err2 != nil {
			return nil, err2
		}
		title = strOf(body["title"])
		sourceName = strOf(body["sourceName"])
		if sourceName == "" {
			sourceName = "粘贴文本"
		}
	}
	t, err := str(title, "书名", 80, true)
	if err != nil {
		return nil, err
	}
	sn, err := str(sourceName, "来源名称", 120, true)
	if err != nil {
		return nil, err
	}
	return Obj{
		"id": uid(), "title": t, "sourceName": sn, "chapters": chapters,
		"revision": 1, "archived": false, "createdAt": timestamp, "updatedAt": timestamp,
	}, nil
}

// EditBook 编辑小说（archive/rename/edit/split/merge/move/remove）。
func EditBook(book Obj, body Obj, uid func() string) error {
	action := strOf(body["action"])
	if action == "archive" {
		archived, ok := body["archived"].(bool)
		if !ok {
			return fail("归档状态无效")
		}
		book["archived"] = archived
		return nil
	}
	if b, _ := book["archived"].(bool); b {
		return fail("请先恢复小说")
	}
	if action == "rename" {
		title, err := str(strOf(body["title"]), "书名", 80, true)
		if err != nil {
			return err
		}
		book["title"] = title
		return nil
	}
	chapters, _ := book["chapters"].(Arr)
	chapterID := strOf(body["chapterId"])
	index := -1
	for i, c := range chapters {
		if cm, ok := c.(Obj); ok && cm["id"] == chapterID {
			index = i
			break
		}
	}
	if index < 0 {
		return fail("章节不存在", 404)
	}
	chapter := chapters[index].(Obj)

	switch action {
	case "edit":
		title, err := str(strOf(body["title"]), "章节标题", 80, true)
		if err != nil {
			return err
		}
		text, err := str(strOf(body["text"]), "章节正文", ChapterTextLimit, false)
		if err != nil {
			return err
		}
		chapter["title"] = title
		chapter["text"] = text
	case "split":
		text, _ := chapter["text"].(string)
		runes := []rune(text)
		at := intNum(body["offset"], 0)
		if at < 1 || at > len(runes)-1 {
			return fail("拆分位置无效")
		}
		head := strings.TrimSpace(string(runes[:at]))
		tail := strings.TrimSpace(string(runes[at:]))
		if head == "" || tail == "" {
			return fail("拆分后两章均须有正文")
		}
		chapter["text"] = head
		title, _ := chapter["title"].(string)
		newTitle := title + " · 续"
		if len([]rune(newTitle)) > 80 {
			newTitle = string([]rune(newTitle)[:80])
		}
		newChapter := Obj{"id": uid(), "title": newTitle, "text": tail}
		chapters = append(chapters[:index+1], append(Arr{newChapter}, chapters[index+1:]...)...)
		book["chapters"] = chapters
	case "merge":
		if index+1 >= len(chapters) {
			return fail("已经是最后一章")
		}
		next := chapters[index+1].(Obj)
		nextTitle, _ := next["title"].(string)
		nextText, _ := next["text"].(string)
		curText, _ := chapter["text"].(string)
		merged := curText + "\n\n" + nextTitle + "\n" + nextText
		m, err := str(merged, "合并正文", ChapterTextLimit, false)
		if err != nil {
			return err
		}
		chapter["text"] = m
		chapters = append(chapters[:index+1], chapters[index+2:]...)
		book["chapters"] = chapters
	case "move":
		dir := intNum(body["direction"], 0)
		if dir != -1 && dir != 1 {
			return fail("移动方向无效")
		}
		target := index + dir
		if target < 0 || target >= len(chapters) {
			return fail("已到章节边界")
		}
		chapters[index], chapters[target] = chapters[target], chapters[index]
	case "remove":
		if len(chapters) == 1 {
			return fail("至少保留一章")
		}
		chapters = append(chapters[:index], chapters[index+1:]...)
		book["chapters"] = chapters
	default:
		return fail("章节操作无效")
	}
	// 重新校验
	validated, err := validateChapters(chapters, uid, true)
	if err != nil {
		return err
	}
	book["chapters"] = validated
	return nil
}

func BookSummary(b Obj) Obj {
	chapters, _ := b["chapters"].(Arr)
	total := 0
	for _, c := range chapters {
		if cm, ok := c.(Obj); ok {
			txt, _ := cm["text"].(string)
			total += len([]rune(txt))
		}
	}
	return Obj{
		"id": b["id"], "title": b["title"], "sourceName": b["sourceName"],
		"revision": b["revision"], "archived": b["archived"], "updatedAt": b["updatedAt"],
		"chapterCount": len(chapters), "characters": total,
	}
}

func BookBackup(b Obj) Obj {
	chapters, _ := b["chapters"].(Arr)
	out := make(Arr, 0, len(chapters))
	for _, c := range chapters {
		if cm, ok := c.(Obj); ok {
			out = append(out, Obj{"title": cm["title"], "text": cm["text"]})
		}
	}
	return Obj{"format": "tago-novel-book", "version": 1, "title": b["title"], "chapters": out}
}

func TemplateSettings(b Obj) (Obj, error) {
	style := strOf(b["style"])
	if style == "" {
		style = "2D 简笔画"
	}
	s, err := str(style, "画风", 100, true)
	if err != nil {
		return nil, err
	}
	ratio := strOf(b["ratio"])
	if ratio == "" {
		ratio = "16:9"
	}
	r, err := pick(ratio, []string{"16:9", "9:16", "1:1"}, "比例")
	if err != nil {
		return nil, err
	}
	d := intNum(b["duration"], 60)
	du, err := integer(d, 5, 600, "时长")
	if err != nil {
		return nil, err
	}
	lang := strOf(b["language"])
	if lang == "" {
		lang = "中文"
	}
	l, err := pick(lang, []string{"自动", "中文", "英语", "日语", "韩语", "西班牙语"}, "语言")
	if err != nil {
		return nil, err
	}
	return Obj{"style": s, "ratio": r, "duration": du, "language": l}, nil
}

// BookProject 从所选章节生成项目（返回可导入的项目对象）。
func BookProject(book Obj, body Obj, uid func() string) (Obj, error) {
	if b, _ := book["archived"].(bool); b {
		return nil, fail("请先恢复小说")
	}
	idsRaw, _ := body["chapterIds"].(Arr)
	if len(idsRaw) < 1 || len(idsRaw) > 120 {
		return nil, fail("每个项目选择 1–120 章")
	}
	ids := make([]string, 0, len(idsRaw))
	seen := map[string]bool{}
	for _, v := range idsRaw {
		s := strOf(v)
		if seen[s] {
			return nil, fail("每个项目选择 1–120 章")
		}
		seen[s] = true
		ids = append(ids, s)
	}
	chapters, _ := book["chapters"].(Arr)
	byID := map[string]Obj{}
	for _, c := range chapters {
		if cm, ok := c.(Obj); ok {
			byID[strOf(cm["id"])] = cm
		}
	}
	var selected []Obj
	for _, id := range ids {
		c, ok := byID[id]
		if !ok {
			return nil, fail("选择的章节不存在")
		}
		selected = append(selected, c)
	}
	for _, c := range selected {
		if strings.TrimSpace(strOf(c["text"])) == "" {
			return nil, fail("请先补充空章节正文")
		}
	}
	bookTitle, _ := book["title"].(string)
	var whole strings.Builder
	var parts []string
	for _, c := range selected {
		parts = append(parts, strOf(c["title"])+"\n"+strOf(c["text"]))
	}
	whole.WriteString(strings.Join(parts, "\n\n"))
	wholeStr := whole.String()
	var prompt string
	if len([]rune(wholeStr)) <= 50000 {
		prompt = wholeStr
	} else {
		var b2 strings.Builder
		b2.WriteString("《" + bookTitle + "》章节项目。完整正文保存在各集剧本中，请逐集改编。\n")
		for i, c := range selected {
			b2.WriteString(itoa(i+1) + ". " + strOf(c["title"]) + "\n")
		}
		b2.WriteString("\n开篇参考：\n" + string([]rune(strOf(selected[0]["text"]))[:minInt(8000, len([]rune(strOf(selected[0]["text"]))))]))
		prompt = string([]rune(b2.String())[:minInt(50000, len([]rune(b2.String())))])
	}
	settings, err := TemplateSettings(body)
	if err != nil {
		return nil, err
	}
	title := strOf(body["title"])
	if title == "" {
		title = bookTitle
	}
	t, err := str(title, "项目名称", 80, true)
	if err != nil {
		return nil, err
	}
	timestamp := nowStr()

	var outlineB strings.Builder
	outlineB.WriteString("《" + bookTitle + "》章节改编\n\n")
	for i, c := range selected {
		outlineB.WriteString(itoa(i+1) + ". " + strOf(c["title"]) + "\n")
	}
	outlineB.WriteString("\n各集当前保存原文章节，请使用“改编为剧本”或手动编辑，再确认剧本与资产。")

	episodes := make(Arr, 0, len(selected))
	for _, c := range selected {
		episodes = append(episodes, Obj{
			"id": uid(), "title": strOf(c["title"]), "script": strOf(c["text"]),
			"scriptConfirmed": false, "assetsConfirmed": false, "assetIds": Arr{},
			"shots": Arr{}, "export": nil,
		})
	}

	return Obj{
		"id": uid(), "title": t, "prompt": prompt, "inputMode": "novel",
		"style": settings["style"], "ratio": settings["ratio"], "duration": settings["duration"], "language": settings["language"],
		"creationMode": "whole", "episodeCount": len(selected),
		"outline": outlineB.String(), "outlineConfirmed": false,
		"episodes": episodes, "assets": Arr{}, "revision": 1, "archived": false,
		"createdAt": timestamp, "updatedAt": timestamp,
	}, nil
}

func NewTemplate(body Obj, uid func() string) (Obj, error) {
	timestamp := nowStr()
	prompt, err := str(strOf(body["prompt"]), "模板内容", 50000, true)
	if err != nil {
		return nil, err
	}
	tokenRe := regexp.MustCompile(`\{\{([^{}]+)\}\}`)
	for _, m := range tokenRe.FindAllStringSubmatch(prompt, -1) {
		ok := false
		for _, f := range TemplateFields {
			if m[1] == f {
				ok = true
				break
			}
		}
		if !ok {
			return nil, fail("模板仅支持 {{主角}}、{{场景}}、{{冲突}}、{{结局}}")
		}
	}
	name, err := str(strOf(body["name"]), "模板名称", 80, true)
	if err != nil {
		return nil, err
	}
	description, err := str(strOf(body["description"]), "说明", 240, false)
	if err != nil {
		return nil, err
	}
	inputMode := strOf(body["inputMode"])
	if inputMode == "" {
		inputMode = "idea"
	}
	im, err := pick(inputMode, []string{"idea", "novel", "adapt", "script"}, "创作类型")
	if err != nil {
		return nil, err
	}
	settings, err := TemplateSettings(body)
	if err != nil {
		return nil, err
	}
	defaults := Obj{}
	defaultsRaw, _ := body["defaults"].(Obj)
	for _, k := range TemplateFields {
		v, err := str(strOf(defaultsRaw[k]), "模板默认值", 500, false)
		if err != nil {
			return nil, err
		}
		defaults[k] = v
	}
	archived := false
	if a, ok := body["archived"].(bool); ok {
		archived = a
	}
	return Obj{
		"id": uid(), "name": name, "description": description, "prompt": prompt,
		"inputMode": im, "style": settings["style"], "ratio": settings["ratio"],
		"duration": settings["duration"], "language": settings["language"],
		"defaults": defaults, "revision": 1, "archived": archived,
		"createdAt": timestamp, "updatedAt": timestamp,
	}, nil
}

func BuiltinTemplates() Arr {
	rows := [][4]string{
		{"warm", "温情治愈", "以一个日常行动完成情绪转变。", "温情短剧。主角：{{主角}}。场景：{{场景}}。困境：{{冲突}}。结局：{{结局}}。用具体行动表达情绪，克制对白，避免说教。"},
		{"mystery", "悬疑反转", "线索、误导与合理反转。", "悬疑短剧。主角：{{主角}}。场景：{{场景}}。谜题：{{冲突}}。真相：{{结局}}。提前埋下可回看的线索，反转须有因果依据。"},
		{"comedy", "轻喜剧", "建立期待，再用行动制造反差。", "轻喜剧。主角：{{主角}}。场景：{{场景}}。麻烦：{{冲突}}。收尾：{{结局}}。三段式升级，以人物行动制造反差，不依赖冒犯或刻板印象。"},
		{"science", "知识科普", "用问题、演示、结论解释概念。", "知识短片。讲述者：{{主角}}。演示环境：{{场景}}。要解释的问题：{{冲突}}。观众应记住：{{结局}}。区分事实、比喻和不确定结论，不编造数据来源。"},
		{"brand", "产品故事", "从使用场景展示具体价值。", "产品故事短片。使用者：{{主角}}。使用环境：{{场景}}。实际问题：{{冲突}}。体验结果：{{结局}}。用可观察的动作和前后变化讲述，不编造功效或客户评价。"},
		{"adapt", "小说改编", "保留人物与因果，转换为可拍摄场景。", "小说改编策划。核心人物：{{主角}}。主要场景：{{场景}}。主线冲突：{{冲突}}。本集结局：{{结局}}。将心理描述转成动作、画面和必要对白，保持原有人物关系。"},
	}
	settings, _ := TemplateSettings(Obj{})
	out := make(Arr, 0, len(rows))
	for _, r := range rows {
		out = append(out, Obj{
			"id": "builtin-" + r[0], "name": r[1], "description": r[2], "prompt": r[3],
			"inputMode": "idea", "style": settings["style"], "ratio": settings["ratio"],
			"duration": settings["duration"], "language": settings["language"],
			"defaults": Obj{"主角": "小林", "场景": "雨后的小院", "冲突": "一次计划外的小麻烦", "结局": "主角迈出一个具体的小步"},
			"builtin":  true, "revision": 1, "archived": false,
		})
	}
	return out
}

func ApplyTemplate(template Obj, values Obj) (Obj, error) {
	prompt := strOf(template["prompt"])
	defaults, _ := template["defaults"].(Obj)
	tokenRe := regexp.MustCompile(`\{\{([^{}]+)\}\}`)
	var b strings.Builder
	last := 0
	for _, m := range tokenRe.FindAllStringSubmatchIndex(prompt, -1) {
		b.WriteString(prompt[last:m[0]])
		key := prompt[m[2]:m[3]]
		v := strOf(values[key])
		if v == "" {
			v = strOf(defaults[key])
		}
		val, err := str(v, key, 500, false)
		if err != nil {
			return nil, err
		}
		b.WriteString(val)
		last = m[1]
	}
	b.WriteString(prompt[last:])
	outPrompt := b.String()
	if len([]rune(outPrompt)) > 50000 {
		return nil, fail("套用后文本超过 5 万字")
	}
	settings, err := TemplateSettings(template)
	if err != nil {
		return nil, err
	}
	return Obj{
		"title": template["name"], "prompt": outPrompt, "inputMode": template["inputMode"],
		"style": settings["style"], "ratio": settings["ratio"],
		"duration": settings["duration"], "language": settings["language"],
		"creationMode": "whole", "episodeCount": 1,
	}, nil
}

// ---------- 小工具 ----------

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func intNum(v any, def int) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return def
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
