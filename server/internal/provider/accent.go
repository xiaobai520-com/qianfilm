package provider

import (
	"regexp"
	"strings"
)

// 口音提升（accent promotion）。
//
// 为什么需要这个文件：
//   角色资产里写了「非洲口音浓重」，但那句话躺在资产描述的第 20 个字之后，
//   而视频模型的提示词结构是「资产身份设定 / 时间轴 / 逐句对白 / 对白语言」。
//   实测把口音埋进那句人物简介里，模型基本无视 —— 它只按「对白语言：自动」
//   用标准普通话念出台词文本。这就是用户反馈「剧本明明写了口音浓重，
//   生成出来一点口音都没有」的直接原因。
//
// 做法：把口音从「人物简介里的一个形容词」提升成
//   1) 一段**前置**的「【最高优先级·口音】」指令（排在第 2 行，紧跟 head）；
//   2) 每一句台词的括注（谁、什么口音、怎么念）。
// 这两处都是模型真正会当指令执行的位置。
//
// 【r65】三条实测结论，改代码前务必先读：
//   - 口音段必须前置。放在时间轴之后就等于「人物背景」，模型照样念标准普通话
//     （2026-11-14 黑玉双珠：提示词里 4 处提到「非洲口音」，成片仍是标准普通话）。
//   - 「对白语言：自动」必须被替换。它等于告诉模型「按你默认方式说中文」，
//     一句语言指令能压过后面所有口音描写。见 accentLanguageLine。
//   - 取角色**不能只遍历 associatedAssets**。真实项目 83 镜的
//     assetAssociations.ids 全为空，演员只在 staging.speech[].speakerId 里 ——
//     那样 accentLine 恒为空串，口音从头到尾没进过提示词。见 accentSpeakers。
//
// 优先级：资产显式 accent 字段 > 从描述里识别 > 无（不注入，别乱加口音）。

// accentRule 一类口音的识别与改写。
type accentRule struct {
	re   *regexp.Regexp
	text string
}

// accentRules 按「越具体越靠前」排列：先认出具体地域口音，再退回泛化描述。
// 顺序不能乱 —— 「东北口音」也会命中「口音」泛化规则，先匹配到具体那条才算有用。
var accentRules = []accentRule{
	{regexp.MustCompile(`非洲口音|非裔口音|黑人(?:男子|口音)|非洲腔`),
		"非洲口音（中文发音生硬，元音拖长、辅音吞掉，声调大面积走音，句尾常以“嗯”“呃”收住）"},
	{regexp.MustCompile(`印度口音|印度腔`),
		"印度口音（中文卷舌过重、t/d 音发成卷舌、语速偏快且句尾上扬）"},
	{regexp.MustCompile(`日本口音|日式中文|日本腔`),
		"日本口音（中文声调平板，长音拖得久，r/l 不分，句尾常带“呢”“的啦”）"},
	{regexp.MustCompile(`俄罗斯口音|俄式中文|俄国腔`),
		"俄罗斯口音（中文喉音重，辅音硬，语调下压，词与词之间停顿明显）"},
	{regexp.MustCompile(`东北(?:口音|话|腔)`),
		"东北口音（翘舌音发成平舌音，句尾上扬，爱带“啥”“咋”“整”“贼”）"},
	{regexp.MustCompile(`四川(?:口音|话|腔)|重庆(?:口音|话|腔)|川渝口音`),
		"川渝口音（n/l 不分，平翘舌不分，句尾带“嘛”“咯”“噻”，语调软而拖）"},
	{regexp.MustCompile(`广东(?:话|口音|腔)|广州(?:话|口音|腔)|广普|粤语|两广口音|港(?:式口音|腔)|香港口音`),
		"两广/港式口音（平翘舌不分，句尾带“啦”“嘅”“㖞”，语调平且重音后置）"},
	{regexp.MustCompile(`台湾腔|台灣腔|台(?:式|湾)口音`),
		"台湾腔（语调软糯上扬，句尾加“啦”“喔”“耶”，儿化极少）"},
	{regexp.MustCompile(`上海(?:口音|话|腔)|沪语口音`),
		"上海口音（尖团音重，语速快，句尾带“伐”“勒”，语调起伏大）"},
	{regexp.MustCompile(`河南(?:口音|话|腔)`),
		"河南口音（声调下沉，句尾带“嘞”“中”“咋着”，平舌音重）"},
	{regexp.MustCompile(`陕西(?:口音|话|腔)|西安(?:口音|话|腔)|西北口音`),
		"西北口音（语调高亢直硬，句尾带“咧”“咋”“嘛”，咬字重）"},
	{regexp.MustCompile(`山东(?:口音|话|腔)`),
		"山东口音（平翘舌混，句尾带“呗”“哈”，语调往下砸）"},
	{regexp.MustCompile(`长沙话`), "长沙话（按长沙本地方言发音，不改成粤语或普通话）"},
	{regexp.MustCompile(`湖南话|湖南方言|湘语`), "湖南方言（保持角色的湖南本地发音，不改成粤语或普通话）"},
	{regexp.MustCompile(`湖南(?:口音|腔)|长沙(?:口音|腔)|湘(?:音|腔)`),
		"湖南口音（用带湖南口音的普通话，不使用粤语发音）"},
	{regexp.MustCompile(`天津(?:口音|话|腔)`),
		"天津口音（语调滑而俏，句尾带“嘛呢”“甭”“介”，轻声多）"},
	{regexp.MustCompile(`武汉话|武汉口音`), "按角色设定使用武汉话或武汉口音，保持本地发音"},
	{regexp.MustCompile(`闽南语|闽南话`), "闽南语（使用闽南语发音，保留台词原文）"},
	{regexp.MustCompile(`客家话|客家语`), "客家话（使用客家话发音，保留台词原文）"},
	{regexp.MustCompile(`潮汕话|潮州话`), "潮汕话（使用角色设定的潮汕本地发音）"},
	{regexp.MustCompile(`香(?:港|港)口音|南洋口音|马(?:来|来西亚)口音|新加坡口音`),
		"南洋口音（中文语调平，句尾带“啦”“咧”“嘛”，语速偏慢）"},
}

// accentGenericRe 泛化兜底：只说了「有口音」但没说是哪儿。
// 命中时给一句可执行的发音指令，而不是原样重复「口音浓重」四个字。
var accentGenericRe = regexp.MustCompile(`口音(?:很|极|非常|特别)?(?:浓重|重|明显|很重)|浓重口音|发音不标准|(?:说|讲)(?:的)?中文(?:很|不)?(?:生硬|不标准)|(?:带|有)(?:点|些)?(?:口音|腔)`)

// accentCleanRe 描述里夹带的、跟发音无关的语气词，识别时先剥掉，避免误判。
// 例：「爱造词，自称口头禅“不烧心”」里的「腔」不算口音线索。

// assetAccent 返回该角色应被念成的口音指令；没有口音线索时返回空串。
//
// 显式 accent 字段优先：那是用户在资产面板里明确填的，不该被描述里的
// 旧措辞覆盖（描述可能还留着「口音浓重」，但用户已经改成「东北口音」）。
func assetAccent(asset map[string]any) string {
	if strOf(asset["kind"]) != "character" {
		return ""
	}
	if explicit := strings.TrimSpace(strOf(asset["accent"])); explicit != "" {
		return explicit
	}
	for _, trait := range stringsOfAny(asset["traits"]) {
		if rule, ok := matchAccentRule(trait); ok {
			return rule
		}
		if dialect := explicitDialect.FindStringSubmatch(trait); len(dialect) > 1 {
			return dialect[1]
		}
	}
	if rule, ok := matchAccentRule(strOf(asset["description"])); ok {
		return rule
	}
	return ""
}

func VoiceDesignAccent(asset map[string]any) string { return assetAccent(asset) }

var explicitDialect = regexp.MustCompile(`(?:说|讲|使用|对白为|台词用)\s*([\p{Han}]{2,8}(?:方言|口音)|[\p{Han}]{2,4}话)`)

// matchAccentRule 在文本里找第一条具体地域口音，找不到再看泛化措辞。
func matchAccentRule(text string) (string, bool) {
	for _, r := range accentRules {
		if r.re.MatchString(text) {
			return r.text, true
		}
	}
	if accentGenericRe.MatchString(text) {
		return "浓重口音（中文发音不标准：声调走音、个别字咬不准，语速比常人稍慢，句子中间有明显的口音停顿）", true
	}
	return "", false
}

// assetAccentByID 按资产 id 取口音（stagingPrompt 的说话人 cue 用）。
func assetAccentByID(project map[string]any, id string) string {
	if id == "" {
		return ""
	}
	for _, a := range assetsOf(project) {
		if strOf(a["id"]) == id {
			return assetAccent(a)
		}
	}
	return ""
}

// accentShort 把长版口音说明压成「短版」，给逐句台词的括注用。
// 每句台词后面挂 60 个字的发音细则会污染时间轴，模型反而更难读；
// 这里只留 5 到 12 个字的标签，细则留给独立的「口音与发音」段。
func accentShort(full string) string {
	if i := strings.IndexAny(full, "（("); i > 0 {
		return strings.TrimSpace(full[:i])
	}
	return truncate(strings.TrimSpace(full), 20)
}

// accentLine 组装「口音与发音：」段。没有角色带口音时返回空串，
// 保证普通项目提示词一个字都不多。
func accentLine(project map[string]any, shot map[string]any) string {
	var parts []string
	seen := map[string]bool{}
	for _, a := range accentSpeakers(project, shot) {
		name := strOf(a["name"])
		if name == "" || seen[name] {
			continue
		}
		acc := assetAccent(a)
		if acc == "" {
			continue
		}
		seen[name] = true
		parts = append(parts, name+"："+acc)
	}
	if len(parts) == 0 {
		return ""
	}
	return "口音与发音（必须照此念台词，这是对声音的硬性要求，不是人物背景）：" +
		strings.Join(parts, "；") +
		"。念台词时全程保持该口音，不要中途变回标准普通话。"
}

// accentSpeakers 返回本镜真正要说话的角色资产（口音判定的唯一入口）。
//
// 为什么不直接遍历 associatedAssets：
//
//	真实项目（黑玉双珠，2026-11-14）83 个镜头的 assetAssociations.ids **全为空**，
//	资产只出现在 staging.entries[].assetId 与 staging.speech[].speakerId 里。
//	只用 associatedAssets 会让 accentLine 恒为空串 —— 角色卡上写着「非洲口音浓重」，
//	提示词里却一句口音都没有，成片自然是一口标准普通话。
//	这正是用户「为什么他都没有口音」的直接原因。
//
// 顺序：先按出场顺序取「有台词的人」（speech.speakerId），再补「画面里出现的人」，
// 保证提示词里的介绍顺序和观众听到的顺序一致。
func accentSpeakers(project map[string]any, shot map[string]any) []map[string]any {
	byID := map[string]map[string]any{}
	for _, a := range eligibleAssets(project) {
		if strOf(a["kind"]) == "character" {
			byID[strOf(a["id"])] = a
		}
	}
	var out []map[string]any
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		if a, ok := byID[id]; ok {
			seen[id] = true
			out = append(out, a)
		}
	}
	// 1) 说话人优先（本镜真正开口的人）。
	for _, cue := range speechCuesOf(shot) {
		add(strOf(cue["speakerId"]))
	}
	// 2) 补齐画面里出场、但本镜没台词的人（他会出现在下一秒的镜头里）。
	for _, a := range associatedAssets(project, shot) {
		add(strOf(a["id"]))
	}
	// 3) staging 里点名的角色。
	for _, e := range stagingRowsOf(shot, "entries") {
		add(strOf(e["assetId"]))
	}
	return out
}

// speechCuesOf 收集本镜（含分段子镜头）的全部台词 cue。
func speechCuesOf(shot map[string]any) []map[string]any {
	var out []map[string]any
	collect := func(m map[string]any) {
		out = append(out, stagingRows(m, "speech")...)
	}
	if st, ok := shot["staging"].(map[string]any); ok && st != nil {
		collect(st)
	}
	if subs, ok := shot["segmentShots"].([]any); ok {
		for _, s := range subs {
			sm, _ := s.(map[string]any)
			if sm == nil {
				continue
			}
			if st, ok := sm["staging"].(map[string]any); ok && st != nil {
				collect(st)
			}
		}
	}
	return out
}

// stagingRowsOf 取 staging 的某一类行（entries / speech），含分段子镜头。
func stagingRowsOf(shot map[string]any, key string) []map[string]any {
	var out []map[string]any
	if st, ok := shot["staging"].(map[string]any); ok && st != nil {
		out = append(out, stagingRows(st, key)...)
	}
	if subs, ok := shot["segmentShots"].([]any); ok {
		for _, s := range subs {
			sm, _ := s.(map[string]any)
			if sm == nil {
				continue
			}
			if st, ok := sm["staging"].(map[string]any); ok && st != nil {
				out = append(out, stagingRows(st, key)...)
			}
		}
	}
	return out
}

// accentLanguageLine 口音存在时，把「对白语言：自动」换成有指向的写法。
//
// 原样注入「对白语言：自动」是本条投诉的第二个成因：模型把「自动」理解成
// 「按你默认的方式说中文」，于是全程标准普通话，把后面那句口音指令盖过去了。
// 这里改成「中文（XX 的台词必须带下列口音）」，语言与口音不再互相打架。
//
// 返回值**不含**「对白语言：」前缀，由调用方统一拼（这里曾多写一遍，
// 变成「对白语言：对白语言：中文…。。」）。
func accentLanguageLine(language string, project map[string]any, shot map[string]any) string {
	lang := language
	if lang == "" || lang == "自动" {
		lang = "中文"
	}
	var names []string
	for _, a := range accentSpeakers(project, shot) {
		if assetAccent(a) != "" {
			if n := strOf(a["name"]); n != "" {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		if language == "" {
			return "自动，沿用故事语言"
		}
		return strings.TrimSuffix(language, "。")
	}
	return lang + "（" + strings.Join(names, "、") +
		"按各自标注的方言或口音发音，角色设定优先于本剧默认语言；其余角色沿用默认语言）"
}
