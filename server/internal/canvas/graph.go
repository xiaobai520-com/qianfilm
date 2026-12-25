package canvas

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

// ---------- 2 代节点图：连线即输入 ----------
//
// Tago 画布和旧卡片的本质区别只有一条：**连线决定输入**。
// 旧卡片只是「引用项目里的资产/镜头」，连线纯装饰，点生成还是按资产 id 走；
// 2 代节点自带提示词与结果，上游节点产出什么，下游就吃到什么。
//
// 这里把这条语义落成一份**可执行规格**（RunSpec），handler（校验/计价）和
// worker（真正调模型）共用同一份解析。分开各拼一套的后果很具体：
// 报价按一种提示词算 token、执行按另一种发请求，用户看到的价和实际消耗对不上。
//
// 一个刻意的取舍：画布节点**不写回资产/镜头**。它是独立产物，
// 只存在自己节点的 data 里。这样画布才能真正「自由」——
// 不往项目资产表里灌一堆只画过一次的草稿。

// RunSpec 一个画布节点的执行规格。
type RunSpec struct {
	NodeID   string `json:"nodeId"`
	NodeKind string `json:"nodeKind"` // text | image | imageEdit | video | audio | storyboard
	// TaskKind 是这个节点落到哪种生成能力上：image / video / speech / text。
	// 画布只有 6 种节点，但底层模型能力只有 4 类，计价和 worker 分派都按它走。
	TaskKind  string `json:"taskKind"`
	Operation string `json:"operation,omitempty"`

	Prompt string `json:"prompt"`
	Text   string `json:"text"`

	// PromptReverse 文本节点的「提示词反推」模式：把上游视频/图片交给
	// 视觉模型，反推出可直接用于视频生成的提示词。当前只支持 qwen4-max。
	PromptReverse bool     `json:"promptReverse,omitempty"`
	ReverseVideos []string `json:"reverseVideos,omitempty"`
	ReverseImages []string `json:"reverseImages,omitempty"`

	Duration               int     `json:"duration"`
	GenerateAudio          bool    `json:"generateAudio"`
	Model                  string  `json:"model"`
	Resolution             string  `json:"resolution"`
	Aspect                 string  `json:"aspect"`
	ImageSize              string  `json:"imageSize,omitempty"`
	ImageQuality           string  `json:"imageQuality,omitempty"`
	ImageReferenceRequired bool    `json:"imageReferenceRequired,omitempty"`
	ImageUpscale           bool    `json:"imageUpscale,omitempty"`
	VoiceID                string  `json:"voiceId"`
	Speed                  float64 `json:"speed"`
	// Pitch / Style 来自资产音色（AI 按资料生成声音时写进节点 data）。
	// 画布配音节点以前只认 voiceId + speed，pitch 写死 0，导致绑定的
	// 设计音色 pitch 不生效（音调对不上）。这里把 pitch / style 一并带下去。
	Pitch float64 `json:"pitch"`
	Style string  `json:"style"`

	// 上游输入（已按端口类型分好类）。
	Texts                   []string     `json:"texts,omitempty"`
	Images                  []string     `json:"images,omitempty"`
	Videos                  []string     `json:"videos,omitempty"`
	Audios                  []string     `json:"audios,omitempty"`
	Dubbing                 []string     `json:"dubbing,omitempty"`
	Mentions                []NamedMedia `json:"mentions,omitempty"`
	VoiceReferences         []NamedMedia `json:"voiceReferences,omitempty"` // all model audio inputs, with role bindings when present
	ExplicitAudioReferences bool         `json:"explicitAudioReferences,omitempty"`

	// 视频生成模式：
	//
	//	frames    首尾帧模式：FirstFrame 卡死开头，LastFrame 可选卡死结尾
	//	reference 参考图模式：可附带参考视频、音频；没有素材时只传提示词。
	VideoMode       string   `json:"videoMode,omitempty"`
	FirstFrame      string   `json:"firstFrame,omitempty"`
	LastFrame       string   `json:"lastFrame,omitempty"`
	ReferenceImages []string `json:"referenceImages,omitempty"`
	ReferenceVideos []string `json:"referenceVideos,omitempty"`
	ReferenceAudios []string `json:"referenceAudios,omitempty"`

	StyleImages       []string        `json:"styleImages,omitempty"`
	ClipStart         float64         `json:"clipStart,omitempty"`
	ClipEnd           float64         `json:"clipEnd,omitempty"`
	Transition        string          `json:"transition,omitempty"`
	TransitionLength  float64         `json:"transitionLength,omitempty"`
	JoinClips         []ClipSpec      `json:"joinClips,omitempty"`
	TimelineAudio     []TimelineAudio `json:"timelineAudio,omitempty"`
	TimelineAspect    string          `json:"timelineAspect,omitempty"`
	TimelineSubtitles []Obj           `json:"timelineSubtitles,omitempty"`
}

type TimelineAudio struct {
	URL string
	At  float64
	ClipSpec
}

type ClipSpec struct {
	Start     float64 `json:"start,omitempty"`
	End       float64 `json:"end,omitempty"`
	Speed     float64 `json:"speed,omitempty"`
	Volume    float64 `json:"volume,omitempty"`
	HoldStart float64 `json:"holdStart,omitempty"`
	HoldEnd   float64 `json:"holdEnd,omitempty"`
}

// FromMap 从项目 JSON（worker / billing 侧的 map 形态）里取出画布。
//
// handler 侧拿到的是 domain.Project，直接读 p.Canvas；
// worker / billing 侧只有 map，必须绕一次 JSON。两边必须解析出同一份结构，
// 否则「校验通过、执行时找不到节点」这种错会以最莫名其妙的方式出现。
func FromMap(project map[string]any) domain.Canvas {
	raw, err := json.Marshal(project["canvas"])
	if err != nil {
		return domain.Canvas{}
	}
	var board domain.Canvas
	if err := json.Unmarshal(raw, &board); err != nil {
		return domain.Canvas{}
	}
	return board
}

// FindNode 按 id 找节点（含子画布一层）。
func FindNode(board domain.Canvas, id string) *domain.CanvasNode {
	for i := range board.Nodes {
		if board.Nodes[i].ID == id {
			return &board.Nodes[i]
		}
	}
	for i := range board.Nodes {
		sub := board.Nodes[i].Subflow
		if sub == nil {
			continue
		}
		for j := range sub.Nodes {
			if sub.Nodes[j].ID == id {
				return &sub.Nodes[j]
			}
		}
	}
	return nil
}

// TaskKindOf 节点 kind → 底层生成能力。
//
// cover 与 image 同能力（都是出图，只是用途是整集封面）；
// timeline 不是「生成」而是「剪辑」，单列一类：它不烧模型、按 0 积分计价，
// 但要走 worker 的逐项推进，所以必须有一个非空的 TaskKind，
// 否则 plan.go 会把它当分组节点直接跳过（用户点「运行」按钮毫无反应）。
func TaskKindOf(nodeKind string) string {
	switch nodeKind {
	case "text", "shot-breakdown":
		return "text"
	case "image", "imageEdit", "storyboard", "cover":
		return "image"
	case "video":
		return "video"
	case "audio":
		return "speech"
	case "timeline", "clip":
		return "timeline"
	}
	return ""
}

// portType 把 out-image / in-text 这类端口标识还原成类型名。
func portType(port string) string {
	if strings.HasPrefix(port, "out-") {
		return port[4:]
	}
	if strings.HasPrefix(port, "in-") {
		return port[3:]
	}
	return port
}

// outPortOf 一个节点默认往哪个端口输出。
//
// 连线一般会带 fromPort，但老数据、以及「整节点连线」（1 代留下的）没有端口，
// 这时按 kind 的默认输出口判断，否则上游素材会整批丢掉。
func outPortOf(n domain.CanvasNode) string {
	if p, ok := NodePorts[n.Kind]; ok && len(p.Out) > 0 {
		return p.Out[0]
	}
	return ""
}

// outputOf 取一个节点对外的产出值（按端口类型）。
//
// 注意 text 节点有两个字段：data.text 是内容本身，data.prompt 是「让 AI 写什么」。
// 对外输出的是 text（内容），不是 prompt —— 把 prompt 传给下游会让下游
// 照着指令再执行一遍，用户看到的是「串联了两个节点，结果重复了一遍指令」。
func outputOf(n domain.CanvasNode, port string) string {
	d := n.Data
	switch port {
	case "text":
		if s := dataStr(d, "text"); s != "" {
			return s
		}
		if n.Kind == "text" {
			return dataStr(d, "prompt")
		}
		return ""
	case "image":
		if s := dataStr(d, "imageUrl"); s != "" {
			return s
		}
		if s := dataStr(d, "url"); s != "" {
			return s
		}
		// 分镜节点的第一格当作图片输出，方便直接往下游视频连。
		if cells := dataList(d, "cells"); len(cells) > 0 {
			if m, ok := cells[0].(map[string]any); ok {
				return dataStr(m, "url")
			}
		}
		return ""
	case "video":
		return dataStr(d, "videoUrl")
	case "audio":
		return dataStr(d, "audioUrl")
	}
	return ""
}

// Upstream 收集某个节点的上游输入，按类型分组。
//
// 同一类型可能连了多条线（多张参考图、多段文本），顺序按 edges 数组顺序，
// 与前端渲染编号的顺序一致 —— 提示词里写「参考图1」时能对上请求体里的第 1 张。
func Upstream(board domain.Canvas, nodeID string) (texts, images, videos, audios []string) {
	nodes := map[string]domain.CanvasNode{}
	for _, n := range board.Nodes {
		nodes[n.ID] = n
	}
	task := TaskKindOf(nodes[nodeID].Kind)
	for _, e := range board.Edges {
		if e.To != nodeID {
			continue
		}
		from, ok := nodes[e.From]
		if !ok {
			continue
		}
		port := portType(e.FromPort)
		if port == "" {
			port = outPortOf(from)
		}
		val := connectedOutput(board, from, port, nil)
		if port == "text" && (task == "image" || task == "video") {
			// A text connection supplies its output, not the source node's prompt.
			val = dataStr(from.Data, "text")
		}
		if val == "" {
			continue
		}
		switch port {
		case "text":
			texts = append(texts, val)
		case "image":
			images = append(images, val)
		case "video":
			videos = append(videos, val)
		case "audio":
			audios = append(audios, val)
		}
	}
	return
}

// NamedMedia 一个带名字的上游素材。
//
// 名字来自两处：上游节点的标题（`data.label` / `node.Title`），以及节点自己
// 上传的参考素材（`data.refs`）。提示词里的 `@名字` 靠它匹配。
type NamedMedia struct {
	// Name 引用名 —— 用户在提示词里 @ 的那个词。
	Name string `json:"name"`
	// URL 可直接发给服务商的媒体地址。
	URL string `json:"url"`
	// Kind image | video | audio
	Kind string `json:"kind"`
	// From 来源：节点标题，或 upload（用户自己传的）。
	From string `json:"from"`
}

// nodeRefs 读节点自己上传的参考素材（`data.refs`）。
//
// 用户原话是「上游连着的，或者自己上传的，在里面加一个可以自己上传」——
// 所以提示词里的 @ 不能只认连线，还要认他临时传上来的那张。
//
// 存成数组而不是单个字段：同一次生成可能既传人物图又传场景图，
// 而且 @ 要能分别指代它们。
func nodeRefs(d map[string]any) []NamedMedia {
	var out []NamedMedia
	for _, raw := range dataList(d, "refs") {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := dataStr(m, "name")
		url := dataStr(m, "url")
		if name == "" || url == "" {
			continue
		}
		kind := dataStr(m, "kind")
		if kind != "video" && kind != "audio" {
			kind = "image"
		}
		out = append(out, NamedMedia{Name: name, URL: url, Kind: kind, From: "upload"})
	}
	return out
}

// upstreamNamed 收集上游素材，**带上名字**。
//
// 为什么不能直接用 Upstream()：它只回 URL，而 @ 引用要按名字匹配。
// 两条路各自维护会漂移，所以这里复用同一套「按边找端口取产物」的判定，
// 只是额外把节点标题带出来。
func upstreamNamed(board domain.Canvas, nodeID string, includePendingAudio bool) []NamedMedia {
	nodes := map[string]domain.CanvasNode{}
	for _, n := range board.Nodes {
		nodes[n.ID] = n
	}
	var out []NamedMedia
	for _, e := range board.Edges {
		if e.To != nodeID {
			continue
		}
		from, ok := nodes[e.From]
		if !ok {
			continue
		}
		port := portType(e.FromPort)
		if port == "" {
			port = outPortOf(from)
		}
		if port != "image" && port != "video" && port != "audio" {
			continue
		}
		val := connectedOutput(board, from, port, nil)
		if val == "" && !(includePendingAudio && port == "audio") {
			continue
		}
		name := strings.TrimSpace(from.Title)
		if name == "" {
			name = dataStr(from.Data, "label")
		}
		if name == "" {
			name = from.ID
		}
		out = append(out, NamedMedia{Name: name, URL: val, Kind: port, From: name})
	}
	// 和画布的 @ 菜单一样，按连线顺序为同名素材编号。
	reserved := make(map[string]bool, len(out))
	for _, item := range out {
		reserved[item.Name] = true
	}
	used := make(map[string]bool, len(out))
	seen := make(map[[2]string]bool, len(out))
	unique := out[:0]
	for _, item := range out {
		key := [2]string{item.Name, item.URL}
		if item.URL != "" && seen[key] {
			continue
		}
		seen[key] = true
		if used[item.Name] {
			for suffix := 2; ; suffix++ {
				name := fmt.Sprintf("%s (%d)", item.Name, suffix)
				if !used[name] && !reserved[name] {
					item.Name = name
					break
				}
			}
		}
		used[item.Name] = true
		unique = append(unique, item)
	}
	return unique
}

func canvasMaterials(board domain.Canvas, node domain.CanvasNode) []NamedMedia {
	return append(upstreamNamed(board, node.ID, node.Kind == "video" || node.Kind == "audio"), nodeRefs(node.Data)...)
}

func mergeMediaURLs(ordered, remaining []string) []string {
	for _, url := range remaining {
		ordered = appendUniqueURL(ordered, url)
	}
	return ordered
}

// GenerationInput 保留节点执行时用户配置的字段和素材名，供任务详情排查。
func GenerationInput(board domain.Canvas, nodeID string) map[string]any {
	node := FindNode(board, nodeID)
	if node == nil {
		return nil
	}
	settings := make(map[string]any, len(node.Data))
	for key, value := range node.Data {
		switch key {
		case "outputs", "runtime", "versions", "imageUrl", "videoUrl", "audioUrl":
			continue
		}
		settings[key] = value
	}
	return map[string]any{"nodeId": node.ID, "title": node.Title, "settings": settings, "materials": canvasMaterials(board, *node)}
}

// mentionedNames 按出现顺序取出提示词里被 @ 引用的名字。
//
// 结束符是空白或常见标点：用户既会写 `@人物形象图 站在门口`，也会写
// `以@人物形象图为准`，还要避免把中文句号、逗号吃进名字里。
//
// 同一个名字引用两次只算一次 —— 排序看的是「谁被提到」而不是提了几遍。
// mentionedNames 按出现顺序取出提示词里被 @ 引用的名字。
//
// `known` 传「画布上真有的名字」，会**先按它做最长匹配**再退回按空白/标点截断。
//
// 为什么必须有这个前置匹配：节点标题和上传的文件名里带空格是常事
// ——「红衣 少女」「白模 正视图」「hero shot 01」。只按空格截断的话，
// `@红衣 少女` 会被切成「红衣」，而真实名字是「红衣 少女」，
// 于是 @ 静默失效（用户看到的是「我明明 @ 了它，首帧却没换」）。
//
// 按长度降序匹配还顺带解决前缀包含：「人物」和「人物形象图」两个节点都在时，
// `@人物形象图` 不能被「人物」抢走。
func mentionedNames(prompt string, known ...string) []string {
	if !strings.ContainsAny(prompt, "@＠") {
		return nil
	}
	// 已知名字按字符数降序 —— 长的优先，避免短的前缀抢走长名字。
	sorted := make([]string, 0, len(known))
	for _, k := range known {
		if k = strings.TrimSpace(k); k != "" {
			sorted = append(sorted, k)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return len([]rune(sorted[i])) > len([]rune(sorted[j]))
	})

	var out []string
	seen := map[string]bool{}
	runes := []rune(prompt)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' && runes[i] != '＠' {
			continue
		}
		// 1) 优先按已知名字匹配（能吃掉名字里的空格）
		rest := string(runes[i+1:])
		matched := ""
		for _, k := range sorted {
			if strings.HasPrefix(rest, k) {
				matched = k
				break
			}
		}
		if matched != "" {
			if !seen[matched] {
				seen[matched] = true
				out = append(out, matched)
			}
			i += len([]rune(matched))
			continue
		}
		// 2) 没有已知名字可匹配：按空白/标点截断（英文名、@ 到不存在的名字等）
		j := i + 1
		for j < len(runes) && !isMentionStop(runes[j]) {
			j++
		}
		name := strings.TrimSpace(string(runes[i+1 : j]))
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		i = j - 1
	}
	return out
}

// isMentionStop @名字 的终止字符。
func isMentionStop(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '　':
		return true
	}
	switch r {
	case ',', '.', ';', ':', '!', '?', '、', '。', '，', '；', '：', '！', '？',
		'）', ')', '】', ']', '」', '』', '》', '>', '<', '/', '\\', '"', '\'', '“', '”':
		return true
	}
	return false
}

// byMention 按提示词顺序排列已绑定的 @ 素材，其余素材保持原顺序。
func byMention(prompt string, items []NamedMedia) (ordered, matched []NamedMedia) {
	if len(items) == 0 {
		return nil, nil
	}
	// 把候选名字交给解析器：名字里带空格（「红衣 少女」）也能整体命中。
	known := make([]string, 0, len(items))
	for _, it := range items {
		known = append(known, it.Name)
	}
	hit := map[string]bool{}
	for _, name := range mentionedNames(prompt, known...) {
		for _, it := range items {
			if it.Name != name {
				continue
			}
			matched = append(matched, it)
			if !hit[it.URL] {
				hit[it.URL] = true
				ordered = append(ordered, it)
			}
			break
		}
	}
	for _, it := range items {
		if !hit[it.URL] {
			hit[it.URL] = true
			ordered = append(ordered, it)
		}
	}
	return ordered, matched
}

// incomingCount 目标节点上接了某种类型的几条线。
//
// 为什么数线而不是数「有值的上游产物」：入队阶段（整图执行）上游视频还没生成，
// Upstream 会返回空值。此时若按产物数判断，用户刚连好的合成节点会被判成
// 「一条都没接」，整图执行直接被拦住。
func incomingCount(board domain.Canvas, nodeID, port string) int {
	nodes := map[string]domain.CanvasNode{}
	for _, n := range board.Nodes {
		nodes[n.ID] = n
	}
	count := 0
	for _, e := range board.Edges {
		if e.To != nodeID {
			continue
		}
		from, ok := nodes[e.From]
		if !ok {
			continue
		}
		p := portType(e.FromPort)
		if p == "" {
			p = outPortOf(from)
		}
		if p == port {
			count++
		}
	}
	return count
}

// upstreamForPrompt 拼上游文本，并剔除「用户已经手动同步进提示词」的那部分。
//
// 为什么需要这一步：画布节点卡片上有「用上游文本填充提示词」按钮，点过之后
// 上游正文就被写进了本节点的 data.prompt（用户要的是界面上看得见）。
// 执行时 ResolveRun 又会把上游正文再拼一遍，结果是同一段文字在提示词里出现两次。
// 模型对重复文本很敏感——参考图节点会把它当成「两个不同的场景描述」。
//
// 只在**本节点提示词确实整段包含它**时才剔除：用户可能只摘了其中一句，
// 这时剩下的部分仍然要作为参考文本传下去。
func upstreamForPrompt(ownPrompt string, texts []string) string {
	var kept []string
	for _, t := range texts {
		v := strings.TrimSpace(t)
		if v == "" {
			continue
		}
		if ownPrompt != "" && strings.Contains(ownPrompt, v) {
			continue
		}
		kept = append(kept, v)
	}
	return strings.Join(kept, "\n\n")
}

// CheckRunnable 只校验**节点自身**是否具备运行条件，不看上游素材是否已经生成。
//
// 入队时用它、执行时用 ResolveRun（严格版），两者的差别是刻意的：
// 「一次跑整张图」里下游节点的上游图还没出，此时 strict 校验会把整个任务拦在入队阶段。
// 真正缺素材要到执行那一刻才算错——那时上游已经跑完，缺就是真缺。
func CheckRunnable(p *domain.Project, nodeID string) error {
	if p == nil || p.Canvas == nil {
		return fail("画布不存在", 404)
	}
	node := FindNode(*p.Canvas, nodeID)
	if node == nil {
		return fail("画布节点不存在，可能已被删除，请刷新画布", 404)
	}
	if node.Kind == "" {
		return fail("这是旧版卡片，请新建节点后再运行", 409)
	}
	task := TaskKindOf(node.Kind)
	if task == "" {
		return fail("分组节点不能直接运行", 409)
	}
	d := node.Data
	if dataBool(d, "readonly", false) {
		return fail("素材节点不能直接运行", 409)
	}
	switch task {
	case "image":
		if dataStr(d, "imageUpscaleSource") != "" {
			break
		}
		// 提示词可以完全来自上游文本节点。
		//
		// 用户的实际用法就是「先写文本、把文本连到图片」——这种情况下图片节点自己的
		// prompt 是空的，执行时 ResolveRun 会用上游正文补上（`if spec.Prompt == ""`）。
		// 这里若只判 data.prompt，就会在执行之前把他拦死在入队阶段，表现为
		// 「我已经把文本连到图片了，它还说我没有提示词」。
		//
		// 必须数**连线**而不是数上游已生成的正文：入队那一刻上游往往还没跑，
		// Upstream 会返回空值（与 merge 的 incomingCount 是同一个理由）。
		if dataStr(d, "prompt") == "" && incomingCount(*p.Canvas, node.ID, "text") == 0 {
			if node.Kind == "imageEdit" {
				return fail("图片编辑节点需要写清楚要改什么", 409)
			}
			return fail("这个图片节点还没有提示词：写一句画面描述，或连接文本节点的输出", 409)
		}
	case "video":
		if dataStr(d, "prompt") == "" && incomingCount(*p.Canvas, node.ID, "text") == 0 {
			return fail("这个视频节点还没有提示词：写一句画面描述，或连接文本节点的输出", 409)
		}
		// 这里只做「有没有填时长」的兜底；上限按模型能力走
		// cfg.ValidateVideoDuration（HappyWan 可到 45 秒，Muse 30 秒，
		// 其它模型 15 秒）。写死 30 会把 HappyWan 的 31–45 秒节点
		// 拦在入队阶段，用户看到的就是「后台配了 45 秒，跑任务只让 1–30」。
		if dur := dataInt(d, "duration", 5); dur < 1 {
			return fail("视频时长必须大于 0 秒", 409)
		}
	case "speech":
		// 【2026-11-25 用户要求恢复】配音节点不再停用。
		//
		// 上一轮（2026-11-20）为了「成片只保留视频模型原声、不做后期配音」把
		// 整类节点禁掉了。但那是**成片混音**的取舍，不该连带砍掉「我就想单独
		// 生成一段配音/旁白」这个基本能力 —— 用户明确说「音频为什么不能生成节点，
		// 不要停用」。
		//
		// 现在的分工：
		//   - 音频节点 = 独立的 TTS 产出。想单独要一条声音就用它，能播、能连下游。
		//   - 视频节点的声音 = 仍由视频模型自带（CustomVoiceEnabled 只管
		//     「视频这条片子要不要后期补配音」，与音频节点无关）。
		// 两者互不影响，这也是用户原话的语义（他要求的是「节点别停用」，
		// 不是「让视频也走合成配音」）。
		// 真正的可运行性检验放在 ResolveRun 里（要台词、要音色）。
	case "text":
		if node.Kind == "shot-breakdown" {
			if incomingCount(*p.Canvas, node.ID, "text") == 0 {
				return fail("请先连接一个有正文的脚本或文本节点", 409)
			}
			if duration := dataInt(d, "duration", 30); duration < 5 || duration > 600 {
				return fail("分镜目标时长须为 5–600 秒", 409)
			}
			break
		}
		if promptReverse(d) {
			// 反推模式的输入是视频/图片，不要求用户先写提示词。
			if incomingCount(*p.Canvas, node.ID, "video") == 0 && incomingCount(*p.Canvas, node.ID, "image") == 0 {
				return fail("提示词反推需要先把视频或图片节点连到文本节点左边", 409)
			}
			break
		}
		if dataStr(d, "prompt") == "" {
			return fail("文本节点还没有提示词，先写清楚要 AI 写什么", 409)
		}
	case "timeline", "clip":
		count := incomingCount(*p.Canvas, node.ID, "video")
		if node.Kind == "clip" && count != 1 {
			return fail("视频剪辑节点需要连接一段视频", 409)
		}
		if count == 0 || count > 40 {
			return fail("时间线需连接 1–40 段视频", 409)
		}
		if node.Kind == "clip" {
			start, _ := d["clipStart"].(float64)
			end, _ := d["clipEnd"].(float64)
			if start < 0 || end < 0 || end > 0 && end-start < 0.09999 {
				return fail("剪辑入点须大于等于 0，出点需比入点至少晚 0.1 秒", 409)
			}
		}
	}
	return nil
}

// ResolveRun 把一个 2 代节点解析成可执行规格。
//
// p 提供节点所在的画布与项目素材。
// 画布节点可以引用项目资产（从素材面板拖进来），这类节点的 data 里存 assetId。
// 资产图必须转成 /media 路径，否则 provider 侧内联不到图、模型就按文字凭空画。
func ResolveRun(p *domain.Project, nodeID string) (RunSpec, error) {
	return ResolveRunWithSpeechModel(p, nodeID, "")
}

func ResolveRunWithSpeechModel(p *domain.Project, nodeID, speechModel string) (RunSpec, error) {
	if err := CheckRunnable(p, nodeID); err != nil {
		return RunSpec{}, err
	}
	board := *p.Canvas
	node := FindNode(board, nodeID)
	if node == nil {
		return RunSpec{}, fail("画布节点不存在，可能已被删除，请刷新画布", 404)
	}
	task := TaskKindOf(node.Kind)

	d := node.Data
	spec := specOf(*node, task)
	if task == "speech" && speechModel != "" {
		spec.Model = speechModel
	}

	if spec.ImageUpscale {
		reference := dataStr(d, "imageUpscaleSource")
		if reference == "" {
			// Old in-place upscale nodes add the selected image to their references.
			for _, ref := range nodeRefs(d) {
				if ref.Kind == "image" && ref.Name == "当前图片" {
					reference = ref.URL
				}
			}
		}
		if reference == "" {
			_, images, _, _ := Upstream(board, nodeID)
			if len(images) > 0 {
				reference = images[0]
			}
		}
		if reference == "" {
			return RunSpec{}, fail("高清放大需要连接一张原图", 409)
		}
		spec.Images = []string{reference}
		return spec, nil
	}

	spec.Texts, spec.Images, spec.Videos, spec.Audios = Upstream(board, nodeID)
	upstreamText := upstreamForPrompt(spec.Prompt, spec.Texts)
	var styleNotes []string
	if node.Kind == "video" || node.Kind == "image" || node.Kind == "imageEdit" {
		spec.StyleImages, styleNotes = connectedStyles(board, node.ID)
		prompt := spec.Prompt
		if prompt == "" {
			prompt = upstreamText
		}
		ordered, matched := byMention(prompt, canvasMaterials(board, *node))
		spec.Mentions = matched
		// 视频节点上显式添加的附件也是输入，即使用户没有在正文里提到它们。
		if len(matched) > 0 || node.Kind == "video" {
			var images, videos, audios []string
			for _, it := range ordered {
				if it.URL == "" {
					continue
				}
				switch it.Kind {
				case "video":
					videos = append(videos, it.URL)
				case "audio":
					if task != "video" {
						audios = append(audios, it.URL)
					}
				default:
					images = append(images, it.URL)
				}
			}
			spec.Images = mergeMediaURLs(images, spec.Images)
			spec.Videos = mergeMediaURLs(videos, spec.Videos)
			spec.Audios = mergeMediaURLs(audios, spec.Audios)
		}
	}
	// 素材图片节点自己带的图才算输入。
	//
	// 生成型图片节点执行完也会把产物写进同一个 data.imageUrl；如果这里不区分，
	// 第二次生成就会把上一张产物当成参考图发给模型，变成「参考上一张再画」，
	// 而不是按用户当前的提示词重新生成。只有 readonly 的素材节点保留这条兼容，
	// 生成型节点一律只认上游连线 / 手动添加的 data.refs。
	if own := dataStr(d, "imageUrl"); own != "" && node.Kind == "image" &&
		dataBool(d, "readonly", false) && len(spec.Images) == 0 {
		spec.Images = append(spec.Images, own)
	}

	switch task {
	case "image":
		if dataStr(d, "aiImageStage") == "scene" {
			// The character-to-scene edge schedules the scene after its cast is
			// established. Character images are style references, not subjects.
			for _, edge := range board.Edges {
				if edge.To != nodeID || (edge.FromPort != "" && portType(edge.FromPort) != "image") {
					continue
				}
				source := FindNode(board, edge.From)
				if source != nil && dataStr(source.Data, "aiImageStage") == "character" {
					spec.StyleImages = appendUniqueURL(spec.StyleImages, connectedOutput(board, *source, "image", nil))
				}
			}
		}
		// These editors pin the image the user saw, even if an upstream result changes.
		if source := orStr(dataStr(d, "imageAngleSource"), dataStr(d, "imageElementSource")); source != "" {
			spec.Images = []string{source}
			spec.StyleImages = nil
			upstreamText = ""
		}
		if spec.Prompt == "" {
			spec.Prompt = upstreamText
		}
		if spec.Prompt == "" {
			if node.Kind == "imageEdit" {
				return RunSpec{}, fail("图片编辑节点需要写清楚要改什么", 409)
			}
			return RunSpec{}, fail("这个图片节点还没有提示词：写一句画面描述，或连接文本节点的输出", 409)
		}
		if node.Kind == "imageEdit" {
			if len(spec.Images) == 0 {
				return RunSpec{}, fail("图片编辑节点需要连一张图片作为编辑对象", 409)
			}
			spec.Prompt = composeImageEditPrompt(spec)
		} else if !spec.ImageReferenceRequired {
			template, _ := d["characterTemplate"].(map[string]any)
			custom := dataStr(template, "prompt")
			customSelected := custom != "" && (spec.Prompt == custom || strings.HasSuffix(spec.Prompt, "\n"+custom))
			if presetPrompt, ok := referenceSheetPrompt(spec.Prompt); ok && !customSelected {
				spec.Prompt = presetPrompt
			} else if !customSelected {
				spec.Prompt = composeImagePrompt(spec)
			}
		}
		if spec.Aspect != "" {
			spec.Prompt += "\n画面比例 " + spec.Aspect + "。"
		}
		if spec.ImageSize != "" {
			spec.Prompt += "\n输出尺寸 " + strings.ReplaceAll(spec.ImageSize, "x", "×") + " 像素。"
		}
		spec.Prompt += StyleReferenceNote(spec.Images, spec.StyleImages)
	case "video":
		selectedAudio := audioMentions(spec.Mentions)
		spec.ExplicitAudioReferences = len(selectedAudio) > 0
		var err error
		spec.VoiceReferences, err = videoAudioReferences(board, *node, selectedAudio)
		if err != nil {
			return RunSpec{}, err
		}
		if spec.ExplicitAudioReferences {
			for i, ref := range spec.Mentions {
				if ref.Kind == "audio" && ref.URL != "" {
					key := audioReferenceKey(ref.URL)
					if index := slices.IndexFunc(spec.VoiceReferences, func(audio NamedMedia) bool { return audioReferenceKey(audio.URL) == key }); index >= 0 {
						spec.Mentions[i].URL = spec.VoiceReferences[index].URL
					}
				}
			}
		}
		referenceURLs := make(map[string]bool, len(spec.VoiceReferences))
		for _, ref := range spec.VoiceReferences {
			if ref.URL == "" {
				if spec.ExplicitAudioReferences || ref.Kind == "audio-reference" {
					label := "参考音频"
					if ref.Name != "" {
						label += "「" + ref.Name + "」"
					}
					return RunSpec{}, fail(label+"尚未生成或上传", 409)
				}
				return RunSpec{}, fail("角色「"+ref.Name+"」的音色样本尚未生成或上传", 409)
			}
			referenceURLs[audioReferenceKey(ref.URL)] = true
		}
		spec.Audios, spec.ReferenceAudios = nil, nil
		if !spec.ExplicitAudioReferences {
			for _, edge := range mediaInputs(board, nodeID, "audio") {
				source := FindNode(board, edge.From)
				if !isVideoDubbingSource(source) {
					continue
				}
				if url := connectedOutput(board, *source, "audio", nil); url != "" && !referenceURLs[audioReferenceKey(url)] {
					spec.Dubbing = appendUniqueURL(spec.Dubbing, url)
				}
			}
		}
		if spec.Prompt == "" {
			spec.Prompt = upstreamText
		}
		if spec.Prompt == "" {
			return RunSpec{}, fail("这个视频节点还没有提示词：写一句画面描述，或连接文本节点的输出", 409)
		}
		if style := upstreamForPrompt(spec.Prompt, styleNotes); style != "" {
			spec.Prompt += "\n" + style
		}
		// 采用 SpecOf 读取的节点时长，报价与执行使用同一个已设置的值。
		// 模型上限由 provider 侧按 cfg.VideoModelCapability 校验，这里不再
		// 写死 30 秒 —— 否则 HappyWan 45 秒的节点在入队/执行时都会被误杀。
		if spec.Duration < 1 {
			return RunSpec{}, fail("视频时长必须大于 0 秒", 409)
		}
	case "speech":
		if provider.IsSeedAudioModel(spec.Model) && strings.TrimSpace(spec.Prompt) != "" {
			spec.Text = strings.TrimSpace(spec.Prompt)
		}
		if dataStr(d, "voiceCharacter") != "" && spec.Text == "" && spec.Prompt == "" {
			spec.Text = provider.VoiceSampleText
		}
		// 【2026-11-25 修复】台词可能写在 prompt 里，不是 text 里。
		//
		// 画布上「音频生成」节点的输入框接的是 `PromptPanel`，它绑的是
		// `data.prompt`（全画布统一：文本/图片/视频节点的提示词都在 prompt）。
		// 但这里以前只读 `data.text` —— 用户在节点里明明写了台词，
		// 点生成却报「配音节点需要一段台词」，看着像节点坏了。
		// 而 `data.text` 只有老版 audio 节点或 worker 回写才会写。
		//
		// 优先级：text（老字段，worker 回写过就是正文）→ prompt（节点输入框）
		//        → 上游文本（文本节点连过来的台词）。
		if strings.TrimSpace(spec.Text) == "" {
			spec.Text = strings.TrimSpace(spec.Prompt)
		}
		if strings.TrimSpace(spec.Text) == "" {
			spec.Text = upstreamText
			upstreamText = ""
		}
		if strings.TrimSpace(spec.Text) == "" {
			if provider.IsSeedAudioModel(spec.Model) {
				return RunSpec{}, fail("Seed-Audio 需要生成提示词，例如要生成的对白、环境声、配乐或音效；也可以连接有正文的文本节点", 409)
			}
			return RunSpec{}, fail("配音节点需要一段台词，可以自己写，也可以把文本节点连到左边", 409)
		}
		if provider.IsSeedAudioModel(spec.Model) {
			if len([]rune(spec.Text)) > 10000 {
				return RunSpec{}, fail("Seed-Audio 提示词不能超过 10000 个字符", 409)
			}
			for _, ref := range nodeRefs(d) {
				switch ref.Kind {
				case "audio":
					spec.Audios = appendUniqueURL(spec.Audios, ref.URL)
				case "video":
					spec.Videos = appendUniqueURL(spec.Videos, ref.URL)
				case "image":
					spec.Images = appendUniqueURL(spec.Images, ref.URL)
				}
			}
			_, matched := byMention(spec.Text, canvasMaterials(board, *node))
			if selected := audioMentions(matched); len(selected) > 0 {
				spec.Audios = nil
				numberByName := make(map[string]string, len(selected))
				for _, ref := range selected {
					if ref.URL == "" {
						return RunSpec{}, fail("参考音频「"+ref.Name+"」尚未生成或上传", 409)
					}
					spec.Audios = append(spec.Audios, ref.URL)
					numberByName[ref.Name] = fmt.Sprintf("@音频%d", len(spec.Audios))
				}
				sort.SliceStable(selected, func(i, j int) bool { return len(selected[i].Name) > len(selected[j].Name) })
				aliases := make([]string, 0, len(selected)*2)
				for _, ref := range selected {
					aliases = append(aliases, "@"+ref.Name, numberByName[ref.Name])
				}
				spec.Text = strings.NewReplacer(aliases...).Replace(spec.Text)
			}
			break
		}
		// 只念真正要念的台词：有引号时取引号内容，剥掉「男声冷峻…」这类
		// 导演说明和「角色：」标签；否则 TTS 会把整段说明一起读出来。
		spec.Text = provider.CleanSpeechText(spec.Text)
		if len([]rune(spec.Text)) > 1000 {
			return RunSpec{}, fail("单次配音最多 1000 个字符，请拆成两个节点", 409)
		}
		// 【2026-11-25 恢复】音色为空时补一个默认音色。
		//
		// 以前这里留空是有意的：语音链路整体停用，`runCanvasSpeech` 看到空音色
		// 就返回空 audioUrl，等于「什么都不做」。现在节点恢复了，空音色必须落到
		// 一个真实可用的音色上，否则 GenerateSpeech 会报「请选择已配置的配音音色」——
		// 而用户根本没看到过音色选项（画布节点上没有音色下拉），
		// 这种报错等于把节点重新废掉。
		//
		// 用内置音色库的第一个（男声·沉稳），保证开箱即用；
		// 用户在节点里显式填了 voiceId 就尊重他的选择，这里不覆盖。
		if strings.TrimSpace(spec.VoiceID) == "" {
			spec.VoiceID = provider.DefaultSpeechVoice()
		}
	case "text":
		if node.Kind == "shot-breakdown" {
			spec.Text = strings.Join(spec.Texts, "\n\n")
			if spec.Text == "" || len([]rune(spec.Text)) > 20000 {
				return RunSpec{}, fail("请连接有正文的脚本或文本节点，总长度最多 20000 字", 409)
			}
			break
		}
		if spec.PromptReverse {
			// 反推是强制模型：老节点没写 model 时直接补 qwen4-max，
			// 避免 worker 拿全局文本模型（例如 gemini）把任务拒掉。
			if spec.Model == "" {
				spec.Model = provider.CanvasPromptReverseModel
			}
			if spec.Model != provider.CanvasPromptReverseModel {
				return RunSpec{}, fail("提示词反推目前仅支持 qwen4-max，其它模型仍在灰度中", 409)
			}
			if strings.TrimSpace(spec.Prompt) == "" {
				spec.Prompt = "请观察参考视频（或图片），反推出可直接用于视频生成的详细提示词。"
			}
			ordered, matched := byMention(spec.Prompt, canvasMaterials(board, *node))
			media := ordered
			if len(matched) > 0 {
				// 用户 @ 了具体资源时只反推这些资源，避免把整条上游链都塞给模型。
				media = matched
			}
			seen := map[string]bool{}
			for _, item := range media {
				if item.URL == "" || seen[item.URL] {
					continue
				}
				seen[item.URL] = true
				switch item.Kind {
				case "video":
					spec.ReverseVideos = append(spec.ReverseVideos, item.URL)
				case "image":
					spec.ReverseImages = append(spec.ReverseImages, item.URL)
				}
			}
			if len(spec.ReverseVideos) == 0 {
				spec.ReverseVideos = append(spec.ReverseVideos, spec.Videos...)
			}
			if len(spec.ReverseImages) == 0 {
				spec.ReverseImages = append(spec.ReverseImages, spec.Images...)
			}
			if len(spec.ReverseVideos) == 0 && len(spec.ReverseImages) == 0 {
				return RunSpec{}, fail("提示词反推需要连接视频或图片节点", 409)
			}
			break
		}
		if spec.Prompt == "" {
			return RunSpec{}, fail("文本节点还没有提示词，先写清楚要 AI 写什么", 409)
		}
		spec.Prompt = composeTextPrompt(spec, upstreamText)
	case "timeline", "clip":
		if node.Kind == "timeline" {
			spec.TimelineAspect = dataStr(d, "timelineAspect")
			if cues, ok := d["timelineSubtitles"].([]any); ok {
				for _, raw := range cues {
					if cue, ok := raw.(Obj); ok {
						spec.TimelineSubtitles = append(spec.TimelineSubtitles, cue)
					}
				}
			}
		}
		if tracks, ok := d["timeline"].(map[string]any); node.Kind == "timeline" && ok {
			// The generic upstream scan includes every connected source once.
			// An edited timeline uses its own order and can repeat or omit sources.
			spec.Videos = nil
			spec.Audios = nil
			if err := resolveTimeline(board, *node, tracks, &spec); err != nil {
				return RunSpec{}, err
			}
			break
		}
		videos, err := editVideoInputs(board, *node)
		if err != nil {
			return RunSpec{}, err
		}
		spec.Videos = videos
		spec.ClipStart = dataFloat(d, "clipStart", 0)
		spec.ClipEnd = dataFloat(d, "clipEnd", 0)
		spec.Transition = dataStr(d, "joinTransition")
		spec.TransitionLength = dataFloat(d, "joinOverlap", 0.5)
		order, _ := editVideoOrder(board, *node)
		spec.JoinClips = mergeClipSpecs(d, order)
	}
	return spec, nil
}

const expressionGridPrompt = "将同一角色的九种不同面部表情排成严格的 3 行 × 3 列九宫格，每行 3 格，共 9 个等大的独立格子。每格只放一张正脸特写，保持角色、机位和构图一致。不要排成一横排，不要画全身。"
const faceBodyBoardPrompt = "生成一张左边正面照，右边三视图，三视图分别是：正面，侧面，后面并且三视图不要带头"

// Reference sheets keep the preset's wording instead of adding general image
// instructions such as forbidding panels. Recognize previously saved versions.
func referenceSheetPrompt(prompt string) (string, bool) {
	for _, preset := range []struct {
		text   string
		legacy []string
	}{
		{faceBodyBoardPrompt, []string{
			"展示无面部细节全身三视图与清晰正脸特写",
			"生成一张脸身分离角色板。左侧是一张清晰的正面头像：",
			"生成一张脸身分离角色板：左侧是一张清晰的正脸特写，",
			"生成脸身分离角色板：左侧为独立的正脸特写，",
		}},
		{"展示全身三视图及正脸、侧脸、发型、衣物、鞋子特写", []string{"生成专业角色档案卡，展示全身主立绘、正脸头像、背面造型和关键配饰细节。"}},
		{expressionGridPrompt, []string{"生成同一角色的 3×3 表情九宫格，依次展示"}},
	} {
		if strings.HasSuffix(prompt, preset.text) {
			return prompt, true
		}
		if preset.text == expressionGridPrompt && strings.HasSuffix(prompt, "展示九种不同的面部表情") {
			return strings.TrimSuffix(prompt, "展示九种不同的面部表情") + preset.text, true
		}
		for _, prefix := range preset.legacy {
			before, _, found := strings.Cut(prompt, prefix)
			if found {
				return strings.TrimSpace(before + preset.text), true
			}
		}
	}
	return "", false
}

// composeImagePrompt 保留节点提示词，仅补充参考图说明。
func composeImagePrompt(spec RunSpec) string {
	parts := []string{spec.Prompt}
	if slices.ContainsFunc(spec.Images, func(url string) bool { return !slices.Contains(spec.StyleImages, url) }) {
		parts = append(parts, "参考图已经给出的部分：脸型、五官一律照参考图，不要另行发挥；"+
			"发型、发色、肤色、服饰、配饰、体型、年龄等一切以文字描述为准，描述里没提到的才保持和参考图一致。")
	}
	if len(spec.Images) > 0 {
		parts = append(parts, "单幅画面，只画一个场景，不要并排拼接、不要把多张参考图的视角拼进同一张图，也不要复刻参考图的排版。")
	}
	return strings.Join(parts, "\n")
}

// composeImageEditPrompt 图片编辑：以上游图为底做局部修改。
//
// 编辑和生成的区别只有一句——「未提及的部分保持不变」。
// 少了这句，模型会把整张图重画一遍，用户看到的是「我只想改个背景，
// 结果人物长相也变了」。
func composeImageEditPrompt(spec RunSpec) string {
	var parts []string
	parts = append(parts, "以提供的图片为原图进行编辑，只修改下面描述的部分。")
	parts = append(parts, "画面中未提及的人物长相、服装、构图、光线与背景一律保持原样，不要重绘整张图。")
	parts = append(parts, "编辑要求："+spec.Prompt)
	return strings.Join(parts, "\n")
}

// composeTextPrompt 文本节点提示词：给指令 + 上游素材当上下文。
func composeTextPrompt(spec RunSpec, upstreamText string) string {
	var parts []string
	parts = append(parts, spec.Prompt)
	if upstreamText != "" {
		parts = append(parts, "可用素材：\n"+upstreamText)
	}
	return strings.Join(parts, "\n")
}

// SpecOf 只读节点自身的配置，不解析上游、不组装提示词。
//
// 用途是**入队计价与进度展示**：那一刻上游节点还没出结果，用 ResolveRun 会直接
// 因为「缺上游素材」被判死。计价按节点自己写的提示词与时长算，执行时再用最新
// 项目重新 ResolveRun —— 两者共用同一份字段填充逻辑（下方 specOf），
// 避免「报价按 A 提示词、执行按 B 提示词」这种对不上账的情况。
func SpecOf(p *domain.Project, nodeID string) (RunSpec, error) {
	if p == nil || p.Canvas == nil {
		return RunSpec{}, fail("画布不存在", 404)
	}
	node := FindNode(*p.Canvas, nodeID)
	if node == nil {
		return RunSpec{}, fail("画布节点不存在，可能已被删除，请刷新画布", 404)
	}
	if node.Kind == "" {
		return RunSpec{}, fail("这是旧版卡片，请新建节点后再运行", 409)
	}
	task := TaskKindOf(node.Kind)
	if task == "" {
		return RunSpec{}, fail("分组节点不能直接运行", 409)
	}
	if dataBool(node.Data, "readonly", false) {
		return RunSpec{}, fail("素材节点不能直接运行", 409)
	}
	return specOf(*node, task), nil
}

// specOf 把节点的 data 摊平成执行规格（不含上游素材与最终提示词）。
func specOf(node domain.CanvasNode, task string) RunSpec {
	d := node.Data
	upscale := task == "image" && (dataStr(d, "imageUpscaleSource") != "" ||
		dataStr(d, "imageEditMode") == "upscale" && dataStr(d, "prompt") == provider.LegacyCanvasUpscalePrompt)
	aspect := dataStr(d, "aspect")
	if _, exists := d["ratio"].(string); exists {
		aspect = dataStr(d, "ratio")
	}
	if provider.ImageSizeForRatio(aspect) == "" {
		aspect = ""
	}
	var imageSize string
	if task == "image" {
		imageSize = provider.ImageOutputSize(dataStr(d, "size"))
		if imageSize != "" && !provider.ImageSizeMatchesRatio(imageSize, aspect) {
			aspect = ""
		}
	}
	duration := dataInt(d, "duration", 5)
	if task == "video" {
		if seconds := VideoPromptDuration(dataStr(d, "prompt")); seconds > 0 && seconds == float64(int(seconds)) {
			duration = int(seconds)
		}
	}
	if node.Kind == "shot-breakdown" {
		duration = dataInt(d, "duration", 30)
	}
	spec := RunSpec{
		NodeID:                 node.ID,
		NodeKind:               node.Kind,
		TaskKind:               task,
		Prompt:                 dataStr(d, "prompt"),
		Text:                   dataStr(d, "text"),
		PromptReverse:          promptReverse(d),
		Duration:               duration,
		GenerateAudio:          dataBool(d, "generateAudio", true),
		Model:                  dataStr(d, "model"),
		Resolution:             dataStr(d, "resolution"),
		Aspect:                 aspect,
		ImageSize:              imageSize,
		ImageQuality:           dataStr(d, "quality"),
		ImageReferenceRequired: task == "image" && (dataStr(d, "imageAngleSource") != "" || dataStr(d, "imageElementSource") != ""),
		ImageUpscale:           upscale,
		VoiceID:                dataStr(d, "voiceId"),
		Speed:                  dataFloat(d, "speed", 1),
		Pitch:                  dataFloat(d, "pitch", 0),
		Style:                  dataStr(d, "style"),

		VideoMode:       dataStr(d, "videoMode"),
		FirstFrame:      dataStr(d, "firstFrame"),
		LastFrame:       dataStr(d, "lastFrame"),
		ReferenceImages: dataStringList(d, "referenceImages"),
		ReferenceVideos: dataStringList(d, "referenceVideos"),
		ReferenceAudios: dataStringList(d, "referenceAudios"),
	}
	if upscale {
		spec.Model = provider.RealESRGANModel
		spec.Prompt, spec.Aspect, spec.ImageSize, spec.ImageQuality = "", "", "", ""
	} else if spec.ImageReferenceRequired {
		// The operation has its own model; inherited quality tiers may be incompatible.
		spec.ImageQuality = ""
	}
	if spec.Speed <= 0 {
		spec.Speed = 1
	}
	if task == "speech" {
		// Older audio nodes could carry a text-model ID in the generic field.
		spec.Model = dataStr(d, "speechModel")
	}
	if task == "video" && spec.VideoMode != "frames" {
		// 未设置和旧版 auto 节点默认使用参考图。
		spec.VideoMode = "reference"
	}
	spec.Operation = nodeOperation(node, spec)
	return spec
}

// Order 返回画布节点的拓扑执行顺序（只排序，不解析提示词与上游素材）。
//
// 与 PlanGraph 的分工，也是这次改造的关键约束：
//   - 入队：Order + SpecOf + CheckRunnable，得到「这次要跑哪几个节点」并据此计价；
//   - 执行：每跑完一个节点就用**最新项目**重新 ResolveRun，因为上游结果刚写回，
//     入队那一刻解析出的提示词已经过期。
//
// 两处必须共用同一份排序，否则会出现「报价按 5 个节点、实际跑 7 个」的错账。
func Order(board domain.Canvas, nodeIDs []string) ([]string, error) {
	nodes := map[string]domain.CanvasNode{}
	for _, n := range board.Nodes {
		if n.Kind != "" {
			nodes[n.ID] = n
		}
	}
	if len(nodes) == 0 {
		return nil, fail("画布里还没有可运行的节点", 409)
	}
	selected := nodeIDs
	if len(selected) == 0 {
		// 整图执行：按画布里的声明顺序起头，排序结果才是稳定的（map 遍历不保证顺序）。
		for _, n := range board.Nodes {
			if n.Kind != "" {
				selected = append(selected, n.ID)
			}
		}
	}
	seen := map[string]bool{}
	visiting := map[string]bool{}
	var ordered []string
	edges := executionEdges(board)
	var visit func(id string) error
	visit = func(id string) error {
		if visiting[id] {
			return fail("画布存在循环依赖，请移除形成环路的连线", 409)
		}
		if seen[id] {
			return nil
		}
		visiting[id] = true
		// 上游必须存在且在画布里才递归；引用了已删除节点的连线忽略。
		for _, e := range edges {
			if e.To != id {
				continue
			}
			if _, ok := nodes[e.From]; ok {
				if err := visit(e.From); err != nil {
					return err
				}
			}
		}
		delete(visiting, id)
		seen[id] = true
		ordered = append(ordered, id)
		return nil
	}
	for _, id := range selected {
		if _, ok := nodes[id]; !ok {
			return nil, fail("选中的节点不在当前画布中", 409)
		}
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// 只规划**能跑**的节点：文本合并不烧模型的部分跳过。
// 循环依赖直接报错——画布的循环没有语义，跑到一半才发现会白烧钱。
func PlanGraph(p *domain.Project, nodeIDs []string) ([]RunSpec, error) {
	if p == nil || p.Canvas == nil {
		return nil, fail("画布不存在", 404)
	}
	ordered, err := Order(*p.Canvas, nodeIDs)
	if err != nil {
		return nil, err
	}
	var out []RunSpec
	skipped := 0
	for _, id := range ordered {
		spec, err := ResolveRun(p, id)
		if err != nil {
			// 上游没准备好（比如图片还没生成）不算致命：跳过它，
			// 它的下游会一并失败并被跳过 —— 一次报错比逐条互相阻塞更容易看懂。
			skipped++
			continue
		}
		out = append(out, spec)
	}
	if len(out) == 0 {
		msg := "画布里的节点都还没准备好运行"
		if skipped > 0 {
			msg = "选中的节点缺少提示词或上游素材，请先补齐提示词"
		}
		return nil, fail(msg, 409)
	}
	return out, nil
}

// appendUniqueURL 把非空 URL 追加到列表末尾（已存在则不重复）。
func appendUniqueURL(list []string, url string) []string {
	url = strings.TrimSpace(url)
	if url == "" {
		return list
	}
	for _, item := range list {
		if item == url {
			return list
		}
	}
	return append(list, url)
}

// ---------- data 读取小工具 ----------

func dataStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

// dataStringList 读字符串数组。画布节点来自前端 JSON，元素通常是 string，
// 但历史数据里也可能出现 []any；两种都收，空白项丢弃。
func dataStringList(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case []string:
		for _, item := range v {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func dataBool(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	if v, ok := m[key].(bool); ok {
		return v
	}
	return def
}

// promptReverse 文本节点是否处于「提示词反推」模式。
// 兼容旧字段 promptReverse 与新字段 textMode，前端只写 textMode。
func promptReverse(m map[string]any) bool {
	return dataBool(m, "promptReverse", false) || dataStr(m, "textMode") == "reverse"
}

func dataInt(m map[string]any, key string, def int) int {
	if m == nil {
		return def
	}
	switch v := m[key].(type) {
	case float64:
		if v > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return def
}

func dataFloat(m map[string]any, key string, def float64) float64 {
	if m == nil {
		return def
	}
	switch v := m[key].(type) {
	case float64:
		if v > 0 {
			return v
		}
	case int:
		if v > 0 {
			return float64(v)
		}
	}
	return def
}

func dataList(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	l, _ := m[key].([]any)
	return l
}

// trimFloatStr 5 → "5"，5.5 → "5.5"（99 保留整数形态，别写成 99.000000）。
func trimFloatStr(n float64) string {
	return strconv.FormatFloat(n, 'f', -1, 64)
}

// ---------- map 形态适配 ----------
//
// handler 拿到的是 domain.Project，billing / worker 只有 map[string]any。
// 这些包装让三条链路共用同一份解析，而不是各写一套「从 map 里抠节点」。

// ProjectFromMap 把项目 JSON 还原成 domain.Project。
//
// 这里**不做** canvas.Normalize：保存时已经规范化过，执行时再规范化会把
// 运行中的节点 data 重新洗一遍（尤其是 status/result 这类运行态字段），
// 一旦有租户数据撞上校验规则，任务会在执行阶段莫名其妙失败。
func ProjectFromMap(project map[string]any) (*domain.Project, error) {
	if project == nil {
		return nil, fail("项目不存在", 404)
	}
	raw, err := json.Marshal(project)
	if err != nil {
		return nil, fail("项目数据损坏", 500)
	}
	var p domain.Project
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fail("项目数据损坏", 500)
	}
	return &p, nil
}

// CheckRunnableFromMap 见 CheckRunnable。
func CheckRunnableFromMap(project map[string]any, nodeID string) error {
	p, err := ProjectFromMap(project)
	if err != nil {
		return err
	}
	return CheckRunnable(p, nodeID)
}

// SpecOfFromMap 见 SpecOf。
func SpecOfFromMap(project map[string]any, nodeID string) (RunSpec, error) {
	p, err := ProjectFromMap(project)
	if err != nil {
		return RunSpec{}, err
	}
	return SpecOf(p, nodeID)
}

// ResolveRunFromMap 见 ResolveRun。
func ResolveRunFromMap(project map[string]any, nodeID string) (RunSpec, error) {
	p, err := ProjectFromMap(project)
	if err != nil {
		return RunSpec{}, err
	}
	return ResolveRun(p, nodeID)
}

// OrderFromMap 见 Order。
func OrderFromMap(project map[string]any, nodeIDs []string) ([]string, error) {
	board := FromMap(project)
	return Order(board, nodeIDs)
}

// OrderOnly 只对**传入的节点集合**内部排序，不把上游链拉进来。
//
// 用途：画布上「运行选中节点」的语义是「只跑这几格」。Order 会把上游一并纳入
// （整图执行需要），于是重跑一个视频节点会顺手重出它的文本节点与图片节点，
// 用户白花钱、上游结果还被换掉。
//
// 集合内部的先后仍然按连线排：同时选中「图片 + 视频」时视频必须等图片出完。
// 循环依赖只在选中集合内部检测 —— 上游有环但不参与本次执行时，不该拦人。
func OrderOnly(board domain.Canvas, nodeIDs []string) ([]string, error) {
	if len(nodeIDs) == 0 {
		// 空集合就是整图，退回 Order 的语义。
		return Order(board, nil)
	}
	nodes := map[string]domain.CanvasNode{}
	for _, n := range board.Nodes {
		if n.Kind != "" {
			nodes[n.ID] = n
		}
	}
	selected := map[string]bool{}
	for _, id := range nodeIDs {
		if _, ok := nodes[id]; !ok {
			return nil, fail("选中的节点不在当前画布中", 409)
		}
		selected[id] = true
	}
	seen := map[string]bool{}
	visiting := map[string]bool{}
	var ordered []string
	edges := executionEdges(board)
	var visit func(id string) error
	visit = func(id string) error {
		if visiting[id] {
			return fail("选中的节点之间存在循环依赖，请移除形成环路的连线", 409)
		}
		if seen[id] {
			return nil
		}
		visiting[id] = true
		for _, e := range edges {
			if e.To != id || !selected[e.From] {
				continue
			}
			if err := visit(e.From); err != nil {
				return err
			}
		}
		delete(visiting, id)
		seen[id] = true
		ordered = append(ordered, id)
		return nil
	}
	for _, id := range nodeIDs {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// TargetDependencies 返回本次 target 集合内部的直接上游依赖。
//
// 只统计「上游也在本次执行清单里」的边：选中单个下游节点时上游不重跑，
// 它的产出直接取画布当前值，不属于本次依赖。并发调度按这份表判断
// 哪些节点可以立刻开跑、哪些必须等上游写回。
func TargetDependencies(project map[string]any, nodeIDs []string) map[string][]string {
	board := FromMap(project)
	inSet := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		inSet[id] = true
	}
	out := make(map[string][]string)
	seen := make(map[string]map[string]bool)
	for _, edge := range executionEdges(board) {
		if !inSet[edge.To] || !inSet[edge.From] {
			continue
		}
		if seen[edge.To] == nil {
			seen[edge.To] = map[string]bool{}
		}
		if seen[edge.To][edge.From] {
			continue
		}
		seen[edge.To][edge.From] = true
		out[edge.To] = append(out[edge.To], edge.From)
	}
	return out
}

// BlockedBy 判断某个节点的**任一上游祖先**是否在 failed 集合里。
//
// 用于「一个节点失败后要不要继续跑剩下的」：画布常常是几条互不相干的分支，
// 第 3 个节点挂了不该把另外 7 个能跑的节点一起拖死；
// 但它的下游必须跳过 —— 上游产出永远不会出现，硬跑必然失败且照样收钱。
func BlockedBy(board domain.Canvas, nodeID string, failed map[string]bool) bool {
	if len(failed) == 0 {
		return false
	}
	incoming := map[string][]string{}
	for _, e := range executionEdges(board) {
		incoming[e.To] = append(incoming[e.To], e.From)
	}
	seen := map[string]bool{}
	var walk func(id string) bool
	walk = func(id string) bool {
		// seen 防环：画布保存时已经拦过循环依赖，但历史数据可能带环，
		// 这里再兜一层，否则任务推进会直接卡死在递归里。
		if seen[id] {
			return false
		}
		seen[id] = true
		for _, up := range incoming[id] {
			if failed[up] {
				return true
			}
			if walk(up) {
				return true
			}
		}
		return false
	}
	return walk(nodeID)
}

func switchInputs(board domain.Canvas) map[string]string {
	selected := make(map[string]string)
	for _, node := range board.Nodes {
		if node.Kind == "video-switch" {
			selected[node.ID] = switchSource(board, node)
		}
	}
	return selected
}

func executionEdges(board domain.Canvas) []domain.CanvasEdge {
	selectedVideo := switchInputs(board)
	frames := map[string]bool{}
	for _, node := range board.Nodes {
		if node.Kind == "video" && dataStr(node.Data, "videoMode") == "frames" {
			frames[node.ID] = true
		}
	}
	if len(frames) == 0 && len(selectedVideo) == 0 {
		return board.Edges
	}
	nodes := make(map[string]*domain.CanvasNode, len(board.Nodes))
	for i := range board.Nodes {
		nodes[board.Nodes[i].ID] = &board.Nodes[i]
	}
	edges := make([]domain.CanvasEdge, 0, len(board.Edges))
	for _, edge := range board.Edges {
		if source, switched := selectedVideo[edge.To]; switched && source != edge.From {
			continue
		}
		if frames[edge.To] {
			source := nodes[edge.From]
			port := portType(edge.FromPort)
			if port == "" && source != nil {
				port = outPortOf(*source)
			}
			// Reference audio is dormant in frame mode. Direct dubbing is still
			// a real dependency because it is mixed into the generated video.
			if port == "audio" && !isVideoDubbingSource(source) {
				continue
			}
		}
		edges = append(edges, edge)
	}
	return edges
}

// Descendants 返回 nodeID 的全部下游节点（多层，按发现顺序）。
//
// 用途：一个节点失败后，它的整条下游都拿不到输入，前端不能继续显示「排队中」。
// 画布上「这条分支挂了」和「这个节点还没轮到」必须能分开看。
func Descendants(board domain.Canvas, nodeID string) []string {
	outgoing := map[string][]string{}
	for _, e := range board.Edges {
		outgoing[e.From] = append(outgoing[e.From], e.To)
	}
	seen := map[string]bool{nodeID: true}
	var out []string
	queue := append([]string{}, outgoing[nodeID]...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		queue = append(queue, outgoing[id]...)
	}
	return out
}

// DescendantsFromMap 见 Descendants。
func DescendantsFromMap(project map[string]any, nodeID string) []string {
	return Descendants(FromMap(project), nodeID)
}
