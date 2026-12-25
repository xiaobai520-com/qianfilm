package provider

import (
	_ "embed"
	"strings"
)

// Official MiniMax system voice table. IDs and Voice Name are copied verbatim.
// https://platform.minimax.cn/docs/faq/system-voice-id.md
//
//go:embed minimax_system_voices.tsv
var miniMaxSystemVoiceTable string

var miniMaxSystemVoiceIDs, miniMaxSystemVoiceNames = loadMiniMaxSystemVoices()

func loadMiniMaxSystemVoices() ([]string, map[string]string) {
	var ids []string
	names := map[string]string{}
	for _, row := range strings.Split(strings.TrimSpace(miniMaxSystemVoiceTable), "\n") {
		id, name, ok := strings.Cut(row, "\t")
		if ok {
			ids = append(ids, id)
			names[id] = name
		}
	}
	return ids, names
}

func (c *Config) SpeechVoiceLabels() map[string]string {
	labels := make(map[string]string, len(miniMaxSystemVoiceNames)+len(seedAudioPresets))
	for id, name := range miniMaxSystemVoiceNames {
		labels[id] = name
	}
	for _, voice := range seedAudioPresets {
		labels[voice.ID] = voice.Name
	}
	for _, id := range c.SpeechVoices {
		if name := c.SpeechVoiceNames[id]; labels[id] == "" && name != "" {
			labels[id] = name
		}
	}
	return labels
}

// VoiceSpec 一个音色的「选角档案」。
//
// 为什么要有这张表：TTS 网关只认 voice_id 字符串，光看 id 谁也判断不出
// 「Chinese (Mandarin)_Stubborn_Friend」是男是女、什么年纪。AI 选音色、
// 前端下拉显示中文名、后台音色列表，全靠这里的一份元数据。
//
// 表内每个 id 都在 2026-11-19 用真实 TTS 请求逐个验证过可用（网关会回
// 2054 voice id not exist 的 id 一律不收）。加新 id 之前请先跑一次试听，
// 否则用户选到的是「点了没声音」的死音色。
type VoiceSpec struct {
	ID     string
	Name   string // 中文名（前端下拉直接用这个）
	Gender string // 男 / 女 / 童
	Age    string // 少年 / 青年 / 中年 / 老年 / 儿童
	Timbre string // 音色质感，给 AI 选角看
	Role   string // 适合的角色类型
}

// voiceCatalog 普通话音色库，按「男 → 女 → 童」排列。
var voiceCatalog = []VoiceSpec{
	// —— 男 ——
	{ID: "male-qn-qingse", Name: "清朗青年", Gender: "男", Age: "青年", Timbre: "清亮干净", Role: "校园、都市青年"},
	{ID: "male-qn-jingying", Name: "精英男声", Gender: "男", Age: "青年", Timbre: "沉稳克制", Role: "总裁、医生、职场精英"},
	{ID: "male-qn-badao", Name: "霸道男声", Gender: "男", Age: "青年", Timbre: "低硬压迫", Role: "强攻、反派、上位者"},
	{ID: "male-qn-daxuesheng", Name: "大学生", Gender: "男", Age: "青年", Timbre: "阳光随意", Role: "学生、弟弟、同事"},
	{ID: "junlang_nanyou", Name: "俊朗男友", Gender: "男", Age: "青年", Timbre: "温和磁性", Role: "甜宠男主、恋人"},
	{ID: "chunzhen_xuedi", Name: "纯真学弟", Gender: "男", Age: "少年", Timbre: "干净稚气", Role: "学弟、少年男主"},
	{ID: "lengdan_xiongzhang", Name: "冷淡学长", Gender: "男", Age: "青年", Timbre: "冷淡略哑", Role: "高冷学长、寡言角色"},
	{ID: "badao_shaoye", Name: "霸道少爷", Gender: "男", Age: "青年", Timbre: "张扬张扬", Role: "富家少爷、纨绔"},
	{ID: "Chinese (Mandarin)_Gentleman", Name: "绅士", Gender: "男", Age: "中年", Timbre: "温文低沉", Role: "绅士、体面上司、长辈"},
	{ID: "Chinese (Mandarin)_Gentle_Youth", Name: "温润青年", Gender: "男", Age: "青年", Timbre: "温柔柔和", Role: "温柔男主、医生、教师"},
	{ID: "Chinese (Mandarin)_Unrestrained_Young_Man", Name: "不羁青年", Gender: "男", Age: "青年", Timbre: "散漫带痞", Role: "痞帅、浪子、混混"},
	{ID: "Chinese (Mandarin)_Southern_Young_Man", Name: "南方青年", Gender: "男", Age: "青年", Timbre: "软糯南方口音", Role: "南方小城角色"},
	{ID: "Chinese (Mandarin)_Male_Announcer", Name: "男播音", Gender: "男", Age: "中年", Timbre: "字正腔圆", Role: "旁白、公告、解说"},
	{ID: "Chinese (Mandarin)_News_Anchor", Name: "新闻主播", Gender: "男", Age: "中年", Timbre: "播音腔", Role: "新闻、纪录片旁白"},
	{ID: "Chinese (Mandarin)_Reliable_Executive", Name: "稳重高管", Gender: "男", Age: "中年", Timbre: "低沉可信", Role: "总裁、领导、律师"},
	{ID: "Chinese (Mandarin)_Stubborn_Friend", Name: "倔强兄弟", Gender: "男", Age: "青年", Timbre: "直愣带冲", Role: "兄弟、热血配角"},
	{ID: "Chinese (Mandarin)_Sincere_Adult", Name: "朴实成年", Gender: "男", Age: "中年", Timbre: "朴实真诚", Role: "父亲、普通人"},
	{ID: "Chinese (Mandarin)_Humorous_Elder", Name: "幽默长辈", Gender: "男", Age: "老年", Timbre: "沙哑带笑", Role: "爷爷、老顽童"},

	// —— 女 ——
	{ID: "female-yujie", Name: "御姐女声", Gender: "女", Age: "中年", Timbre: "成熟有气场", Role: "女上司、御姐、母亲"},
	{ID: "female-shaonv", Name: "少女音色", Gender: "女", Age: "少年", Timbre: "清甜", Role: "少女、妹妹"},
	{ID: "female-chengshu", Name: "成熟女性", Gender: "女", Age: "中年", Timbre: "温润沉稳", Role: "妻子、母亲、职场"},
	{ID: "female-tianmei", Name: "甜美女性", Gender: "女", Age: "青年", Timbre: "甜软", Role: "甜妹、恋爱线"},
	{ID: "qiaopi_mengmei", Name: "俏皮萌妹", Gender: "女", Age: "青年", Timbre: "俏皮灵动", Role: "活泼女主、古灵精怪"},
	{ID: "wumei_yujie", Name: "妩媚御姐", Gender: "女", Age: "中年", Timbre: "妩媚撩人", Role: "女强人、魅惑角色"},
	{ID: "tianxin_xiaoling", Name: "甜心小玲", Gender: "女", Age: "少年", Timbre: "甜脆", Role: "邻家妹妹、小女生"},
	{ID: "diadia_xuemei", Name: "嗲嗲学妹", Gender: "女", Age: "少年", Timbre: "嗲声撒娇", Role: "学妹、娇气角色"},
	{ID: "Chinese (Mandarin)_Warm_Girl", Name: "温柔女孩", Gender: "女", Age: "青年", Timbre: "温柔治愈", Role: "治愈系女主"},
	{ID: "Chinese (Mandarin)_Sweet_Lady", Name: "甜美女士", Gender: "女", Age: "青年", Timbre: "甜而不腻", Role: "甜宠女主、恋爱线"},
	{ID: "Chinese (Mandarin)_Soft_Girl", Name: "轻柔女孩", Gender: "女", Age: "青年", Timbre: "轻软柔弱", Role: "楚楚可怜、柔弱角色"},
	{ID: "Chinese (Mandarin)_Mature_Woman", Name: "成熟女性", Gender: "女", Age: "中年", Timbre: "沉稳从容", Role: "母亲、职场中层"},
	{ID: "Chinese (Mandarin)_Wise_Women", Name: "知性女性", Gender: "女", Age: "中年", Timbre: "知性冷静", Role: "律师、医生、知识女性"},
	{ID: "Chinese (Mandarin)_IntellectualGirl", Name: "文艺少女", Gender: "女", Age: "青年", Timbre: "文静清透", Role: "学生、文艺青年"},
	{ID: "Chinese (Mandarin)_Cute_Spirit", Name: "俏皮精灵", Gender: "女", Age: "少年", Timbre: "灵动跳脱", Role: "古灵精怪、元气少女"},
	{ID: "Chinese (Mandarin)_Warm_Bestie", Name: "贴心闺蜜", Gender: "女", Age: "青年", Timbre: "亲近自然", Role: "闺蜜、朋友、同事"},
	{ID: "Chinese (Mandarin)_Crisp_Girl", Name: "清脆少女", Gender: "女", Age: "少年", Timbre: "清脆亮", Role: "元气女主、学生"},
	{ID: "Chinese (Mandarin)_Kind-hearted_Antie", Name: "热心阿姨", Gender: "女", Age: "中年", Timbre: "热络唠叨、粗粝大嗓", Role: "邻居、阿姨、市井角色、家庭主妇"},
	{ID: "Chinese (Mandarin)_Gentle_Senior", Name: "慈祥长辈", Gender: "女", Age: "老年", Timbre: "慢而慈祥", Role: "奶奶、外婆"},

	// —— 童 ——
	{ID: "clever_boy", Name: "机灵男童", Gender: "童", Age: "儿童", Timbre: "机灵清脆", Role: "男童"},
	{ID: "cute_boy", Name: "可爱男童", Gender: "童", Age: "儿童", Timbre: "奶声奶气", Role: "男童"},
	{ID: "lovely_girl", Name: "萌萌女童", Gender: "童", Age: "儿童", Timbre: "奶甜", Role: "女童"},
}

// CatalogVoices 返回音色库副本（调用方可能排序/过滤，别让它改到全局）。
func CatalogVoices() []VoiceSpec {
	out := make([]VoiceSpec, len(voiceCatalog))
	copy(out, voiceCatalog)
	return out
}

// CatalogVoiceIDs 只要 id，用于合并进配置里的可用音色白名单。
func CatalogVoiceIDs() []string {
	out := make([]string, 0, len(voiceCatalog))
	for _, v := range voiceCatalog {
		out = append(out, v.ID)
	}
	return out
}

// VoiceInCatalog 判断 id 是否在音色库里。
func VoiceInCatalog(id string) bool {
	if miniMaxSystemVoiceNames[id] != "" {
		return true
	}
	_, ok := VoiceSpecOf(id)
	return ok
}

// DefaultSpeechVoice 返回「不指定音色时用哪个」。
//
// 【2026-11-25】画布音频节点恢复后需要这个：节点卡片上没有音色下拉框，
// 用户写完台词直接点生成。若把空音色原样交给 GenerateSpeech，
// 会被白名单校验拦成「请选择已配置的配音音色」—— 而界面上根本没地方选，
// 等于把刚恢复的节点又废掉一次。
//
// 取库里的第一个（男声·清朗青年）：中性、通用，适合默认旁白。
// 音色库理论上有被清空的可能，那就退到一个写死的 id 兜底，绝不返回空串
// （返回空串等于又回到「什么都不做」）。
func DefaultSpeechVoice() string {
	if len(voiceCatalog) > 0 && strings.TrimSpace(voiceCatalog[0].ID) != "" {
		return voiceCatalog[0].ID
	}
	return "male-qn-qingse"
}

// VoiceSpecOf 按 id 取档案。
func VoiceSpecOf(id string) (VoiceSpec, bool) {
	id = strings.TrimSpace(id)
	for _, v := range voiceCatalog {
		if v.ID == id {
			return v, true
		}
	}
	return VoiceSpec{}, false
}

// MergeCatalogVoices 把内置音色库并进配置里的音色白名单。
//
// 后台「音色」那栏是逗号分隔的 textarea，运营只会填几个常用的。
// 只认这份白名单的话，AI 就算从更大的库里挑出了更贴合角色的音色，
// 也会在 GenerateSpeech 的校验里被拦成「请选择已配置的配音音色」。
// 所以：环境变量里的排在前面（运营自定义的优先），内置库补在后面去重。
func MergeCatalogVoices(list []string) []string {
	seen := make(map[string]bool, len(list)+len(miniMaxSystemVoiceIDs))
	out := make([]string, 0, len(list)+len(miniMaxSystemVoiceIDs))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range list {
		add(id)
	}
	for _, id := range miniMaxSystemVoiceIDs {
		add(id)
	}
	for _, v := range voiceCatalog {
		add(v.ID)
	}
	return out
}
