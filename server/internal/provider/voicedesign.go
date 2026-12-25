package provider

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
)

// VoiceDesign 一个「设计出来的音色」。
//
// 为什么不是简单的「从下拉里选一个」：
// 这条 TTS 通道（yuanjet 的 minimax 中转）只支持系统音色，没有
// /v1/voice_design、/v1/voice_clone 这类接口（实测 404），所以在服务商那侧
// 造不出全新的嗓子。能做到的是「造」在参数层：从 40 个系统音色里挑一个基底，
// 再用 pitch（半音）与 speed 塑形 —— 同一个基底，pitch 拉低 4 个半音就是
// 另一个年龄段的嗓子（实测 base 女声 pitch -9 → 140Hz，+9 → 390Hz）。
//
// 这三个参数一起存进角色的 speechVoice，配音、试听、导出全部按它合成。
type VoiceDesign struct {
	VoiceID string  `json:"voiceId"`
	Speed   float64 `json:"speed"`
	Pitch   float64 `json:"pitch"`
	Style   string  `json:"style"`
	Reason  string  `json:"reason"`
	// Voice 是 AI 写出来的「声音设定」原文（例：「沙哑、气声重的中年男声，
	// 语速慢，句尾往下压」）。它描述的是角色该有的嗓子，而 VoiceID 只是
	// 当前 TTS 通道能合成出来的最接近的基底 —— 两者要一起存：
	// 将来接入真正的声音设计模型时，这段文字就是直接的输入。
	Voice  string         `json:"voice,omitempty"`
	Model  string         `json:"model,omitempty"`
	Source string         `json:"source,omitempty"`
	Usage  map[string]any `json:"-"`
}

const VoiceDesignJob = "voice-design"
const VoiceSampleName = "AI 生成音色样本"
const VoiceSampleText = "你好，很高兴参演这部剧，让我们一起创造奇迹。"
const RoleVoiceBindingKey = "roleVoiceBinding"

type RoleVoiceBinding struct {
	ID    string
	Speed float64
	Pitch float64
}

// Signature lets a queued job detect a different voice selection before it
// spends credits or replaces the character's sample.
func (v RoleVoiceBinding) Signature() string {
	return fmt.Sprintf("%g/%g/%s", v.Speed, v.Pitch, v.ID)
}

func VoiceDesignCharacter(project map[string]any, assetID string) (map[string]any, error) {
	asset := lookAssetByID(project, assetID)
	if asset == nil || boolOf(asset["archived"]) {
		return nil, apperr.NotFound("角色不存在")
	}
	if strOf(asset["kind"]) != "character" {
		return nil, apperr.New("仅角色可以生成音色")
	}
	return asset, nil
}

func BoundRoleVoice(asset map[string]any, speechModel string) RoleVoiceBinding {
	voice := RoleVoiceBinding{Speed: 1}
	if IsSeedAudioModel(speechModel) {
		voice.ID = strings.TrimSpace(strOf(asset["seedAudioVoice"]))
		return voice
	}
	saved, _ := asset["speechVoice"].(map[string]any)
	voice.ID = strings.TrimSpace(strOf(saved["voiceId"]))
	if voice.ID != "" {
		if speed := floatOf(saved["speed"]); speed > 0 {
			voice.Speed = speed
		}
		voice.Pitch = floatOf(saved["pitch"])
	}
	return voice
}

func (c *Config) ValidateBoundRoleVoice(voice RoleVoiceBinding) error {
	c = c.ForModelPlatform("speech", c.SpeechModel)
	if IsSeedAudioModel(c.SpeechModel) {
		if !containsString(c.SeedAudioVoiceIDs(), voice.ID) {
			return apperr.Conflict("这个 Seed-Audio 音色未在后台配置，请重新选择")
		}
	} else if (c.SpeechProvider == BeatAPIProvider && !containsString(c.SpeechVoices, voice.ID)) || !speechVoiceAllowed(c, voice.ID) {
		return apperr.Conflict("所选音色在当前配音模型中不可用，请重新选择")
	}
	return c.AssertReady("speech")
}

// VoiceDesignRequest 设计音色要看的「人物资料 + 形象」。
//
// 图片本身不进模型：这条文本通道没有开视觉，硬塞图片地址只会得到一段
// 编出来的描述。形象由 VisualDescription（形象描述）承担 —— 它本来就是
// 出图时喂给绘图模型的那段话，年龄感、胖瘦、气质都在里面。
type VoiceDesignRequest struct {
	Name              string
	Gender            string
	Age               string
	Era               string
	Class             string
	Occupation        string
	Personality       []string
	Traits            []string
	Description       string
	VisualDescription string
	Accent            string
	Direction         string
	// Taken 同剧其他角色已经占用的音色，避免一屋子人一个嗓子。
	Taken []string
}

const voiceDesignSystem = `你是影视剧的配音导演，负责给角色写一份「声音设定」，像给配音演员做角色阐释。

最重要的一条：先读人物简介和形象描述，从这个人的年龄、职业、经历、性格、
身体条件里**推导**出他/她的嗓子应该是什么样。不要一上来就想「我该挑哪个现成音色」。
人物资料里明确写出的性别和年龄是硬约束。例如「女性，中年，约50岁」不能输出
「少女/年轻女孩」；「粗糙、沙哑、大嗓门」等声音特征必须原样体现在 voice 里。

输出五个字段：
1. voice：用一段话描述这把嗓子（性别、大致年龄、音高偏高还是偏低、音色质感、
   语速习惯、有没有气声/沙哑/鼻音/口音等特征）。要具体到这个角色，不要写
   「温柔好听」这种谁都能套的话。60 字以内。
2. pitch：-6 到 6 之间的整数，单位是半音。0 表示不调整。往负数是更低沉、更年长，
   往正数是更亮、更年轻。这是用来把基底音色往人物设定上"掰"的旋钮，
   不是用来改性别的。
3. speed：0.8 到 1.2 之间，保留一位小数。沉稳/疲惫的人偏慢，急躁/年轻的人偏快。
4. style：四个字到十个字，概括这个嗓子给人的直接听感（例："沙哑疲惫的中年男声"）。
5. reason：40 字以内，把这个声音和人设的因果关系讲清楚
   （例："镇上开了二十年货车，长期吸烟，嗓子里有磨砂感"）。

职业、年龄、经历会直接决定声音，请真的用上：
- 常年抽烟/熬夜/工地干活 → 沙哑、气声重、偏低沉；
- 教师/播音/律师 → 吐字清楚、共鸣靠前；
- 十几岁 → 音高偏高、语速偏快、气息浅；
- 重病/虚弱 → 音量小、句尾散；
- 方言区 → 可以带轻微口音特征。

只输出 JSON，不要解释。格式：
{"voice":"...","pitch":0,"speed":1.0,"style":"...","reason":"..."}`

// voicePitchLimit AI 能调的半音范围。
//
// 卡在 ±4 是有原因的：pitch 是真实的半音移调，±9 就已经把女声变成男声
// （实测 390Hz → 140Hz），再大就成了变声器效果。±4 只够改年龄感与亮度，
// 这是「同一个演员不同状态」的量级，而不是「换了个物种」。
const voicePitchLimit = 4

func VoiceDesignInput(project, jobInput map[string]any) (VoiceDesignRequest, error) {
	if jobInput["seedAudioPrompt"] != nil || jobInput["seedAudioRefs"] != nil {
		return VoiceDesignRequest{}, apperr.Conflict("本次输入用于 Seed-Audio，请重新选择 Seed-Audio 后提交；未改用传统配音生成")
	}
	assetID := strOf(jobInput["assetId"])
	direction, err := apperr.Text(strOf(jobInput["voiceDirection"]), "本次音色要求", 1500, false)
	if err != nil {
		return VoiceDesignRequest{}, err
	}
	a, err := VoiceDesignCharacter(project, assetID)
	if err != nil {
		return VoiceDesignRequest{}, err
	}
	profile, _ := a["profile"].(map[string]any)
	input := VoiceDesignRequest{
		Name: strOf(a["name"]), Gender: strOf(profile["gender"]), Age: strOf(profile["age"]),
		Era: strOf(profile["era"]), Class: strOf(profile["class"]), Occupation: strOf(profile["occupation"]),
		Description: strOf(a["description"]), VisualDescription: strOf(a["visualDescription"]),
		Personality: stringsOfAny(a["personality"]), Traits: stringsOfAny(a["traits"]), Accent: assetAccent(a),
		Direction: direction,
	}
	if age := ageNumberBeforeSui(direction); age > 0 {
		input.Age = normalizeAge(itoaStr(age))
	}
	if err := validateVoiceDesignInput(input); err != nil {
		return VoiceDesignRequest{}, err
	}
	for _, other := range assetsOf(project) {
		if strOf(other["id"]) == assetID || strOf(other["kind"]) != "character" || boolOf(other["archived"]) {
			continue
		}
		voice, _ := other["speechVoice"].(map[string]any)
		if id := strings.TrimSpace(strOf(voice["voiceId"])); id != "" && !containsString(input.Taken, id) {
			input.Taken = append(input.Taken, id)
		}
	}
	return input, nil
}

func validateVoiceDesignInput(req VoiceDesignRequest) error {
	if strings.TrimSpace(req.Direction) == "" && strings.TrimSpace(req.Description) == "" && strings.TrimSpace(req.VisualDescription) == "" &&
		strings.TrimSpace(req.Occupation) == "" && len(req.Personality) == 0 {
		return apperr.New("请先填写角色简介或形象描述，再生成音色")
	}
	return nil
}

func VoiceDesignMessages(req VoiceDesignRequest) []map[string]any {
	return []map[string]any{
		{"role": "system", "content": voiceDesignSystem},
		{"role": "user", "content": voiceDesignUser(req)},
	}
}

// DesignVoice 按人物资料和形象描述设计音色。
func DesignVoice(ctx context.Context, client *http.Client, cfg *Config, req VoiceDesignRequest) (VoiceDesign, error) {
	fallback := fallbackVoiceDesign(req)
	if cfg == nil || cfg.Mode == "demo" {
		fallback.Source = "demo"
		return fallback, nil
	}
	if err := cfg.AssertReady("text"); err != nil {
		return VoiceDesign{}, err
	}
	if err := validateVoiceDesignInput(req); err != nil {
		return VoiceDesign{}, err
	}

	body := TextBody(cfg, VoiceDesignMessages(req), false)
	resp, err := RequestChatCompletions(ctx, client, cfg, body)
	if err != nil {
		return VoiceDesign{}, err
	}
	choices, _ := resp["choices"].([]any)
	if len(choices) == 0 {
		return VoiceDesign{}, apperr.WithStatus(502, "模型服务返回缺少 choices，请核查服务商调用记录")
	}
	completion, _ := choices[0].(map[string]any)
	message, _ := completion["message"].(map[string]any)
	content, _ := message["content"].(string)
	if strings.TrimSpace(content) == "" {
		return VoiceDesign{}, apperr.WithStatus(502, "模型返回空内容，请稍后重试")
	}
	parsed, err := parseStructuredJSON(content)
	if err != nil {
		// 模型给了半截/带解释的文字时不让整个操作失败：退回到按性别挑的默认值，
		// 用户还能在下拉里自己改。这里只记来源，错误不上抛。
		fallback.Source = "fallback"
		fallback.Model = cfg.TextModel
		return fallback, nil
	}
	out := normalizeVoiceDesign(parsed, req)
	cfg = cfg.ForModelPlatform("speech", cfg.SpeechModel)
	if cfg.SpeechProvider == BeatAPIProvider && !containsString(cfg.SpeechVoices, out.VoiceID) {
		// Seed TTS uses its own presets. The generated description is sent as
		// its voice instruction rather than trying to synthesize a MiniMax ID.
		for _, id := range cfg.SpeechVoices {
			out.VoiceID = id
			if !containsString(req.Taken, id) {
				break
			}
		}
	}
	out.Model = cfg.TextModel
	out.Source = "live"
	out.Usage, _ = resp["usage"].(map[string]any)
	return out, nil
}

// voiceDesignUser 拼出用户消息：只给人物资料，不给固定音色清单。
//
// 为什么把音色库从提示词里拿掉（用户 2026-11-19 的要求）：
//
//	「ai 按资料生成不是按照下拉的哪些固定的声音啊，是按照角色资料里面的简介来生成的」
//
// 旧提示词把 40 个候选音色整张表塞给模型，并要求 voiceId 只能从中选 ——
// 那本质上是「让 AI 帮你点下拉框」，生成出来的永远是那 40 把嗓子里的一个，
// 而且模型会先看音色表再看人设，判断被表带跑。
//
// 现在改成：只给人物资料，让模型**先写这把嗓子该是什么样**（voice 描述），
// 再给 pitch/speed 这类后续要交给合成器的塑形参数。
// 具体落到哪个基底音色，由 voiceBaseFor() 在代码里做「描述 → 最接近的可用音色」
// 的匹配，模型不参与选 id，也就不会编造不存在的 id。
func voiceDesignUser(req VoiceDesignRequest) string {
	var b strings.Builder
	b.WriteString("【角色资料】\n姓名：")
	b.WriteString(strings.TrimSpace(req.Name))
	field := func(label, value string) {
		if v := strings.TrimSpace(value); v != "" {
			b.WriteString("\n" + label + "：" + v)
		}
	}
	field("性别", req.Gender)
	field("年龄", req.Age)
	field("时代", req.Era)
	field("阶层", req.Class)
	field("职业/身份", req.Occupation)
	if len(req.Personality) > 0 {
		field("性格", strings.Join(req.Personality, "、"))
	}
	if len(req.Traits) > 0 {
		field("辨识特征", strings.Join(req.Traits, "、"))
	}
	field("口音", req.Accent)
	if req.Accent != "" {
		b.WriteString("\n以以上角色口音为准，不根据场景所在地或其它角色替换方言。")
	}
	field("人物简介", oneLine(req.Description, 800))
	field("形象描述", oneLine(req.VisualDescription, 400))
	if req.Direction != "" {
		b.WriteString("\n\n【本次音色要求】\n")
		b.WriteString(req.Direction)
		b.WriteString("\n优先保留这里明确指定的声音质感、表达方式与发音；人物资料只补充没有指定的细节。不要朗读音色要求。")
	}

	if len(req.Taken) > 0 {
		b.WriteString("\n\n【同一部剧里其它角色已有的声音特征（要区分开，别撞嗓子）】\n")
		for _, id := range req.Taken {
			if spec, ok := VoiceSpecOf(id); ok {
				b.WriteString(fmt.Sprintf("- %s（%s，%s）\n", spec.Name, spec.Gender, spec.Timbre))
				continue
			}
			b.WriteString("- " + id + "\n")
		}
	}

	b.WriteString("\n请根据上面这个人的资料，写出他/她的声音设定，只输出 JSON。")
	return b.String()
}

// wantGender 角色资料的性别（资料没写就从名字/描述里猜）。
func wantGender(req VoiceDesignRequest) string {
	if g := normalizeGender(req.Gender); g != "" {
		return g
	}
	return normalizeGender(req.Name + " " + req.Description + " " + req.VisualDescription)
}

// voiceCandidates 选出可以交给模型挑的音色。
//
// 为什么不把 40 个音色全丢给模型、事后再纠正：模型按「御姐」这个语义挑中的
// 多半是中年嗓（female-yujie / wumei_yujie），落到 normalize 里会被年龄规则否掉，
// 然后只能按名字哈希兜底 —— 26 岁的公司负责人被配成「俏皮萌妹」，理由却写着
// 「御姐声偏年轻化一档」。听感上就是「AI 生成的音色根本不像这个人」。
//
// 所以先按性别 + 年龄档筛，让模型在合法集合里做语义选择，它的选择才留得住。
// 同档为空才放宽到相邻档，再不行才退回同性别全部。
func voiceCandidates(gender, age string) []VoiceSpec {
	band := ageBand(age)
	pick := func(strict bool) []VoiceSpec {
		out := make([]VoiceSpec, 0, len(voiceCatalog))
		for _, v := range voiceCatalog {
			if gender != "" && v.Gender != gender {
				continue
			}
			if !voiceAgeOK(band, v.Age, strict) {
				continue
			}
			out = append(out, v)
		}
		return out
	}
	if out := pick(true); len(out) > 0 {
		return out
	}
	if out := pick(false); len(out) > 0 {
		return out
	}
	if gender != "" {
		out := make([]VoiceSpec, 0, len(voiceCatalog))
		for _, v := range voiceCatalog {
			if v.Gender == gender {
				out = append(out, v)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return CatalogVoices()
}

// oneLine 把多行简介压成一行，避免模型把换行当成分段指令。
func oneLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", " ")), " ")
	return truncate(s, limit)
}

// normalizeVoiceDesign 把模型输出的「声音设定」落成可合成的一套参数。
//
// 三类毛病都要兜住：
//
//	① voiceId 编造 / 抄错大小写 → 不看它，一律由 voiceBaseFor 重新匹配；
//	② 性别不符（资料写男，写出来的声音像女）→ 换回同性别基底；
//	③ pitch / speed 超区间 → 夹到边界，不让合成端再拒绝一次。
//
// 关键变化（2026-11-19）：模型不再挑 voiceId。它写的是 voice 描述，
// 落库的 voiceId 由代码按描述 + 资料挑最接近的可用基底。这样既满足
// 「按人物简介生成」的要求，又不会因为模型编了个不存在的 id 而合成失败。
func normalizeVoiceDesign(in map[string]any, req VoiceDesignRequest) VoiceDesign {
	want := wantGender(req)
	exclude := make([]string, 0, len(req.Taken))
	for _, id := range req.Taken {
		exclude = append(exclude, strings.TrimSpace(id))
	}

	desc := strings.TrimSpace(strOf(in["voice"]))
	// 兼容旧格式：模型若仍回了 voiceId，就把它的音色档案当作描述的一部分参考。
	legacyID := strings.TrimSpace(strOf(in["voiceId"]))
	// 年龄原文为空时退回称谓推断，否则下面的年龄档约束全部失效（见 ageHonorificBand）。
	age := effectiveAge(req)
	// 结构化资料为空时，简介仍然是用户明确写下的硬约束，不能只拿模型
	// 返回的短描述做选角，否则「中年、粗糙」很容易被模型压缩成「女性声音」。
	clues := voiceClues(req, desc)

	id := voiceBaseFor(want, age, clues, exclude, req.Name, req.Accent)
	if id == "" {
		id = pickVoiceFor(want, age, exclude, req.Name)
	}
	// 旧格式显式给了合法 id、且没给 voice 描述时，尊重它 —— 但三条硬约束照样得满足：
	// 性别必须一致、年龄必须同档、不能和同剧别人撞嗓子。
	//
	// 这三条不是「保守」，每一条都对应过一次真实投诉：
	//   性别不符 → 女主是男声；
	//   年龄不符 → 26 岁公司负责人配成阿姨嗓；
	//   撞嗓子   → 一屋子人一个声音。
	// 所以即使是「尊重模型」，也只在不违反这三条的前提下尊重。
	if desc == "" && legacyID != "" {
		if spec, ok := VoiceSpecOf(legacyID); ok {
			genderOK := want == "" || spec.Gender == want
			ageOK := voiceAgeOK(ageBand(age), spec.Age, true)
			if genderOK && ageOK && !containsString(exclude, legacyID) && !mismatchedRegionalVoice(spec, req.Accent) {
				id = legacyID
			}
		}
	}

	// 窗口要带 desc：人物设定本身就低的青年/少年，允许往下压两个半音
	// （否则「低沉」只写在描述里，合成出来还是清亮嗓）。
	lo, hi := pitchWindowFor(age, clues)
	out := VoiceDesign{
		VoiceID: id,
		// 语速区间保持 0.85–1.15。这是「设计」阶段的塑形范围：
		// 再快/再慢应该由配音台或自动对齐去调，不该在设计音色时就固化一个极端值。
		Speed:  clampFloat(floatOf(in["speed"]), 0.85, 1.15),
		Pitch:  math.Round(clampFloat(floatOf(in["pitch"]), lo, hi)),
		Style:  limitField(strOf(in["style"]), 60),
		Reason: limitField(strOf(in["reason"]), 120),
		Voice:  limitField(desc, 120),
	}
	// ── 关键：把「描述」翻译成基底音色做不出来的那部分差异 ──
	//
	// 这一段是「按简介生成音色」真正生效的地方。举例：
	//   资料写「镇上开了二十年货车，长期吸烟」，模型写 voice=「沙哑、低沉」。
	//   音色库里没有沙哑男声，只能选最接近的低沉基底（男播音/稳重高管），
	//   而这两个基底都比这个 45 岁司机**亮**。那就把 pitch 往下压 2~3 个半音，
	//   让「低沉」这个特征真的落到声音上，而不是只写在一段没人听的说明里。
	//
	// 同理，模型说「语速快」而基底是中速的，就把 speed 往上拉。
	// 只有用户/资料确实这么描述时才动，避免把每个角色都调成怪声。
	adjustDesignByVoice(&out, clues, req)
	return out
}

// voiceClues 保留模型短描述之外的原始人物资料，给确定性的选角规则使用。
// 模型负责写人话，代码负责守住用户明确写出的性别、年龄和声音特征。
func voiceClues(req VoiceDesignRequest, modelVoice string) string {
	parts := []string{
		req.Direction,
		modelVoice,
		req.Gender,
		req.Age,
		req.Occupation,
		req.Description,
		req.VisualDescription,
		req.Accent,
		strings.Join(req.Personality, "、"),
		strings.Join(req.Traits, "、"),
	}
	return strings.Join(parts, " ")
}

// adjustDesignByVoice 按声音描述里的具体特征微调 pitch / speed。
//
// 只叠加「基底明显做不到」的特征，且幅度受 pitchWindow 限制 ——
// 不能因为一句「低沉」就把 26 岁的女主角配成阿姨嗓。
func adjustDesignByVoice(out *VoiceDesign, desc string, req VoiceDesignRequest) {
	if strings.TrimSpace(desc) == "" {
		return
	}
	lo, hi := pitchWindowFor(effectiveAge(req), desc)
	d := desc

	// 沙哑 / 磨砂 / 气声 / 烟嗓 → 往下压，让年龄感和粗糙感出来
	if hitAny(d, "沙哑", "磨砂", "气声", "烟嗓", "粗糙", "沧桑", "哑") {
		out.Pitch -= 2
	}
	// 低沉 / 厚重 / 浑厚 / 胸腔共鸣 → 往下压
	if hitAny(d, "低沉", "厚重", "浑厚", "胸腔", "低音", "偏低") {
		out.Pitch -= 1
	}
	// 清亮 / 干净 / 高亢 / 尖锐 → 往上抬
	if hitAny(d, "清亮", "干净", "高亢", "尖", "亮", "脆") {
		if !hitAny(req.Direction, "沙哑", "粗糙", "粗粝", "磨砂", "烟嗓") || hitAny(req.Direction, "高亢", "高音", "音高偏高") {
			out.Pitch += 1
		}
	}
	// 疲惫 / 虚弱 / 气息不足 → 往上抬一点（气声重的人实际基频偏软偏薄）
	if hitAny(d, "疲惫", "虚弱", "气不足", "有气无力", "病态") {
		out.Pitch += 1
	}
	out.Pitch = math.Round(clampFloat(out.Pitch, lo, hi))

	// 语速：描述里明说快/慢时覆盖模型给的 speed（描述比数字更贴人物）。
	//
	// 快慢必须互斥判定：模型经常在一句话里同时写「语速偏快」和「很少拖腔」，
	// 旧写法两条规则都命中，后者（顺手把语速压到 0.92）反而覆盖了前者。
	// 现在「有明确快」就不看慢，反之亦然。
	fastHit := hitAny(d, "语速快", "语速偏快", "快语速", "急促", "连珠", "语速轻快", "偏快")
	slowHit := hitAny(d, "语速慢", "语速偏慢", "缓慢", "慢条斯理", "语速拖", "偏慢")
	switch {
	case fastHit && !slowHit:
		out.Speed = math.Max(out.Speed, 1.1)
	case slowHit && !fastHit:
		out.Speed = math.Min(out.Speed, 0.92)
	}
	out.Speed = clampFloat(out.Speed, 0.8, 1.2)
	out.Speed = math.Round(out.Speed*10) / 10

	// 说明字段拼上「声音设定」原文，用户在界面上看到的就是 AI 对这个人的判断，
	// 而不是一串音色 id。
	if out.Style == "" && desc != "" {
		out.Style = limitField(desc, 60)
	}
}

// hitAny 判断描述里是否**肯定地**提到某个特征。
//
// 为什么不能只看 strings.Contains：模型的「声音设定」写得像人话，否定句非常常见。
//   - 周明轩：…透着讥诮的冷笑感，**不带任何**沙哑或气声。
//   - 林晚：尾音收得紧，**很少**拖腔。
//
// 旧写法把这两句都当成「沙哑」「拖腔」的肯定描述，结果一个本该干净的少年嗓
// 被压了两个半音、一个语速偏快的女主被拖成 0.9 倍速 —— 音色设计在这类描述上
// 会产生完全相反的效果，而界面上只看得到一段「看起来很对」的说明文字。
//
// 判定规则：关键词出现时，看它**前面**一小段里有没有否定词。否定词离得越近越可信，
// 所以只回看 8 个字；跨逗号的否定不算（「不是南方人，但口音很重」这种要先断句）。
func hitAny(s string, words ...string) bool {
	clauses := clauseSplit(s)
	for _, c := range clauses {
		for _, w := range words {
			if positiveMention(c, w) {
				return true
			}
		}
	}
	return false
}

// clauseSplit 按标点把小句切开，让「不是A，但B」这类句子里的否定不外溢到后半句。
func clauseSplit(s string) []string {
	var out []string
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '，', ',', '。', '；', ';', '、', '！', '!', '？', '?', '\n':
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	if len(out) == 0 {
		out = append(out, s)
	}
	return out
}

// 否定词表。单字「不/没/无/别/非」在中文里几乎只做否定，可以直接用；
// 「少/轻/弱」只在固定结构里才是否定（「很少拖腔」是，「少年感」不是），
// 所以它们以词组形式出现，不做裸字匹配。
var negationWords = []string{
	"不带", "不显", "不太", "不够", "不是", "不要", "不具", "没有", "毫无",
	"无任何", "并无", "并不", "并非", "绝不", "从不", "别太", "极少", "很少",
	// 不放单字「非」：它会把「非常粗糙」误判成否定；「并非」等完整词组已在上面覆盖。
	"不", "没", "无", "别", "勿",
}

// positiveMention 关键词是否被「肯定地」提到（前面 8 个字里没有否定词）。
//
// 同一小句里可能多次出现（「沙哑……不沙哑」），所以逐处检查，只要有一处是肯定的就算命中。
func positiveMention(clause, word string) bool {
	from := 0 // 字节偏移
	for {
		if from >= len(clause) {
			return false
		}
		i := strings.Index(clause[from:], word)
		if i < 0 {
			return false
		}
		abs := from + i
		head := []rune(clause[:abs])
		start := 0
		if len(head) > 8 {
			start = len(head) - 8
		}
		if !hasNegation(string(head[start:])) {
			return true
		}
		from = abs + len(word)
	}
}

func hasNegation(win string) bool {
	for _, n := range negationWords {
		if strings.Contains(win, n) {
			return true
		}
	}
	return false
}

// voiceBaseFor 按「性别 + 年龄 + 声音描述」在音色库里挑最接近的基底。
//
// 打分思路（近似优先，不做语义大模型调用）：
//   - 性别不符直接淘汰（这条永远不允许被语义相似度盖过）；
//   - 年龄档一致 +3，相邻 +1，差两档以上 -2；
//   - 描述里的关键词命中音色档案的 Timbre/Role 就加分（沙哑/低沉/温柔/清亮…）；
//   - 与同剧其他角色重复的**先排除**（该档还有空位时绝不复用），全占满了才退回。
//
// 同分时用名字哈希决定，保证同一个角色每次得到同一个基底 ——
// 用户重新点一次「AI 生成音色」，不能换一把完全不相关的嗓子。
func voiceBaseFor(gender, age, desc string, taken []string, seed, accent string) string {
	band := ageBand(age)
	words := voiceKeywordHits(desc)
	order := map[string]int{"儿童": 0, "少年": 1, "青年": 2, "中年": 3, "老年": 4}

	// 撞嗓优先于相似度：只要同性别、同年龄档里还有没被占用的音色，就**不碰**已占用的。
	//
	// 旧写法统一扣 5 分，但描述关键词每命中一项就 +2、且一组同义词会整体命中
	// （「低沉/厚重/浑厚」能一次吃到 3 个词 = +6），5 分根本压不住 ——
	// 实测周明轩和顾之行（同剧两个青年男角色）被分到同一个 male-qn-qingse。
	//
	// 这里改成先挑「没被占用」的那一档，只有该档位为空才退回全量候选。
	// 宁可音色档案没那么贴，也不能两个人一个嗓子：观众分不清是谁在说话。
	byTaken := func(list []VoiceSpec) []VoiceSpec {
		var ok, dup []VoiceSpec
		for _, v := range list {
			if containsString(taken, v.ID) {
				dup = append(dup, v)
			} else {
				ok = append(ok, v)
			}
		}
		if len(ok) > 0 {
			return ok
		}
		return dup
	}

	var pool []VoiceSpec
	for _, v := range voiceCatalog {
		if (gender != "" && v.Gender != gender) || mismatchedRegionalVoice(v, accent) {
			continue
		}
		// 年龄档先做**硬筛选**，再谈相似度。
		//
		// 不能只靠打分：中年音色如果命中更多描述关键词，分数会盖过同档的
		// 青年音色，26 岁的角色就被配成阿姨嗓 —— 这条历史上被投诉过。
		// 硬筛之后相似度只在合法集合里排序，永远不会越档。
		//
		// 合法集合 = 同档；同档为空才放宽到相邻一档（宁可稍老/稍嫩，也不能没有）。
		if !voiceAgeOK(band, v.Age, true) {
			continue
		}
		pool = append(pool, v)
	}
	if len(pool) == 0 && band != "" {
		for _, v := range voiceCatalog {
			if (gender != "" && v.Gender != gender) || mismatchedRegionalVoice(v, accent) {
				continue
			}
			if !voiceAgeOK(band, v.Age, false) {
				continue
			}
			pool = append(pool, v)
		}
	}
	if len(pool) == 0 {
		return ""
	}
	pool = byTaken(pool)

	type scored struct {
		id    string
		score int
	}
	var cands []scored
	for _, v := range pool {
		s := 0
		if band != "" {
			switch {
			case v.Age == band:
				s += 3
			default:
				a, ok1 := order[band]
				b, ok2 := order[v.Age]
				if ok1 && ok2 {
					d := a - b
					if d < 0 {
						d = -d
					}
					if d == 1 {
						s += 1
					}
				}
			}
		}
		blob := v.Timbre + " " + v.Role + " " + v.Name
		for _, w := range words {
			if strings.Contains(blob, w) {
				s += 2
			}
		}
		s += voicePenalty(v, desc)
		cands = append(cands, scored{id: v.ID, score: s})
	}
	if len(cands) == 0 {
		return ""
	}
	best := cands[0].score
	for _, c := range cands {
		if c.score > best {
			best = c.score
		}
	}
	var bestPool []string
	for _, c := range cands {
		if c.score == best {
			bestPool = append(bestPool, c.id)
		}
	}
	if len(bestPool) == 0 {
		return ""
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed + gender + age + desc))
	return bestPool[int(h.Sum32())%len(bestPool)]
}

func mismatchedRegionalVoice(v VoiceSpec, accent string) bool {
	// The generic southern preset does not promise any particular dialect.
	return strings.Contains(v.Role, "南方") && accent != "" &&
		!strings.Contains(accent, "南方口音") && !strings.HasPrefix(accent, "浓重口音")
}

// voiceKeywordHits 从声音描述里抽出会影响音色档案匹配的关键词。
//
// 必须做同义扩展，否则匹配等于没做。实测例子：AI 写周明轩「偏低沉的青年男声」，
// 而音色库里低沉对应的档案是「低硬压迫」—— 一字不差匹配的话「低沉」命中 0 项，
// 一堆音色并列同分，最后按哈希随机选中了「软糯南方口音」，
// 给一个豪门继承人配了南方小镇口音。这不是随机性问题，是词表覆盖问题。
//
// 所以每个语义位给一组同义词，任意命中即算该位命中。
//
// 命中判定必须走 hitAny 而不是 strings.Contains：描述里「不带任何沙哑或气声」
// 这种否定句同样含「沙哑」，按裸包含会把「干净嗓音」送进沙哑音色的打分池。
func voiceKeywordHits(desc string) []string {
	// 语义位 → 同义词组（组内任一命中，就把整组词都算作「该位命中」，
	// 这样下游拿整组词去和音色档案比，才能对上档案里实际写的那个词）
	groups := map[string][]string{
		"低沉": {"低沉", "低硬", "压迫", "浑厚", "厚重", "偏低"},
		"沙哑": {"沙哑", "略哑", "磨砂", "烟嗓", "粗糙", "粗粝", "大嗓门", "沧桑", "哑"},
		"温柔": {"温柔", "温和", "柔和", "温情"},
		"清亮": {"清亮", "干净", "清透", "脆", "亮"},
		"冷淡": {"冷淡", "冷", "倨傲", "高冷", "疏离"},
		"痞":  {"痞", "散漫", "不羁", "浪子"},
		"磁性": {"磁性", "共鸣"},
		"成熟": {"成熟", "沉稳", "从容", "老练"},
		"甜":  {"甜", "软糯", "嗲"},
		"稚气": {"稚气", "少年", "奶", "萌", "清甜"},
		"播音": {"播音", "字正腔圆", "吐字清晰", "清晰"},
		"知性": {"知性", "理性", "文静", "冷静"},
		"总裁": {"总裁", "精英", "高管", "少东", "继承人", "上位者", "掌权"},
		"市井": {"市井", "泼辣", "刻薄", "势利", "唠叨", "家庭主妇", "蛮横"},
	}
	var out []string
	for _, syns := range groups {
		if hitAny(desc, syns...) {
			out = append(out, syns...)
		}
	}
	return out
}

// voicePenalty 音色档案里那些「只在特定人物身上成立」的强标签。
//
// 「软糯南方口音」听感上是非常具体的南方小城印象，把它配给北方豪门继承人
// 是明显错配 —— 但它在关键词打分里只是「青年」+3 并列第一，就会被随机抽中。
// 这类音色必须**有条件才能用**：描述里真的提到口音/地域才加分，没提到就减分。
func voicePenalty(v VoiceSpec, desc string) int {
	if strings.Contains(v.Timbre, "口音") || strings.Contains(v.Role, "南方") {
		if hitAny(desc, "南方", "口音", "方言", "软糯", "吴语", "粤语") {
			return 0
		}
		return -4
	}
	// 播音腔：只有明确需要「字正腔圆/播音/新闻」时才用，
	// 否则日常角色配播音腔会很出戏。
	if strings.Contains(v.Timbre, "字正腔圆") || strings.Contains(v.Role, "旁白") ||
		strings.Contains(v.Role, "新闻") || strings.Contains(v.Role, "公告") {
		if hitAny(desc, "播音", "字正腔圆", "新闻", "播报", "旁白", "解说") {
			return 0
		}
		return -3
	}
	return 0
}

// fallbackVoiceDesign 完全没有模型可用时的兜底：按性别 + 年龄挑一个没被占用的音色。
func fallbackVoiceDesign(req VoiceDesignRequest) VoiceDesign {
	want := normalizeGender(req.Gender)
	if want == "" {
		want = normalizeGender(req.Name + " " + req.Description + " " + req.VisualDescription)
	}
	return VoiceDesign{
		VoiceID: pickVoiceFor(want, effectiveAge(req), req.Taken, req.Name),
		Speed:   1,
		Pitch:   0,
		Style:   "默认音色（未启用 AI 设计）",
		Reason:  "",
	}
}

// pitchWindow 不同年龄段允许的音调区间。
//
// 为什么要按年龄卡方向：pitch 是真实的半音移调，往下调会让声音更老。
// 26 岁的女主角配成负音调，听感直接奔四十岁去 —— 用户说的是「公司负责人」，
// 不是「女总裁她妈」。青年/少年只允许往亮里调，中老年才允许往下压。
func pitchWindow(age string) (float64, float64) {
	return pitchWindowFor(age, "")
}

// pitchWindowFor 在按年龄卡的基础上，允许「人物设定本身就低」的角色往下走一点。
//
// 实测问题（2026-11-19）：周明轩 28 岁豪门继承人，AI 写「偏低沉、胸腔共鸣足」，
// 但青年档把 pitch 夹在 0~3，结果这把嗓子一点都不沉 —— 描述和声音脱节，
// 用户听到的还是个清亮青年。
//
// 规则：只有描述里明确写了低沉/沙哑/成熟/沧桑这类「这个人本来就低」的特征，
// 才把青年/少年的下限放宽到 -2。放开是有限度的：-2 个半音只是「沉一点」，
// 远不足以把 28 岁变成 45 岁，也不会重演「26 岁配成阿姨嗓」那次的事故。
// 没有这类描述时窗口照旧是 0~3。
func pitchWindowFor(age, desc string) (float64, float64) {
	band := ageBand(age)
	switch band {
	case "儿童", "少年", "青年":
		if hitAny(desc, "低沉", "低硬", "沙哑", "磨砂", "沧桑", "成熟", "稳重", "厚重", "胸腔") {
			return -2, 3
		}
		return 0, 3
	case "中年":
		return -2, 2
	case "老年":
		return -voicePitchLimit, 0
	}
	// 年龄完全查不到（资料没写、称谓也推不出来）。
	//
	// 不能退回 ±4 的「全自由」：那等于把年龄约束整个关掉，顾之行那种
	// 「青年男声」的描述会被压到 -4，听感是四十岁往上。这里给一个中间档的
	// 保守区间 —— 既允许「低沉」落到声音上，也不至于把年轻人配老。
	return -2, 2
}

// voiceAgeOK 音色的年龄档和角色是否对得上。
//
// strict=false 时放宽到相邻一档（青年可用中年嗓），只在严格条件下
// 一个候选都没有时才用 —— 宁可稍微老一点，也不能因为筛选过严直接失败。
func voiceAgeOK(charBand, voiceAge string, strict bool) bool {
	if charBand == "" {
		return true
	}
	if voiceAge == charBand {
		return true
	}
	if strict {
		return false
	}
	order := map[string]int{"儿童": 0, "少年": 1, "青年": 2, "中年": 3, "老年": 4}
	a, ok1 := order[charBand]
	b, ok2 := order[voiceAge]
	if !ok1 || !ok2 {
		return true
	}
	d := a - b
	if d < 0 {
		d = -d
	}
	return d <= 1
}

// pickVoiceFor 从音色库里挑一个：先按性别，再按年龄接近度，最后避开已占用的。
//
// 兜底路径（模型没回、id 编造）也走这里，所以必须**确定性**：
// 同一个角色每次得到同一个音色，不能随机 —— 否则用户重新生成一次，
// 同一个角色的嗓子就变了。用名字的哈希做同分时的轮换。
func pickVoiceFor(gender, age string, taken []string, seed string) string {
	band := ageBand(age)
	cands := make([]VoiceSpec, 0, len(voiceCatalog))
	collect := func(strict bool) []VoiceSpec {
		out := make([]VoiceSpec, 0, len(voiceCatalog))
		for _, v := range voiceCatalog {
			if gender != "" && v.Gender != gender {
				continue
			}
			if !voiceAgeOK(band, v.Age, strict) {
				continue
			}
			if containsString(taken, v.ID) {
				continue
			}
			out = append(out, v)
		}
		return out
	}
	cands = collect(true)
	if len(cands) == 0 {
		cands = collect(false)
	}
	if len(cands) == 0 {
		// 全被占用了：退回同性别里按名字哈希轮换，也好过一个都选不出来。
		for _, v := range voiceCatalog {
			if gender == "" || v.Gender == gender {
				cands = append(cands, v)
			}
		}
	}
	if len(cands) == 0 {
		cands = CatalogVoices()
	}
	pool := cands
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed + gender + age))
	return pool[int(h.Sum32())%len(pool)].ID
}

// ageBand 把「青年（20岁）」「8岁」「中年」这类写法归到一个年龄段。
func ageBand(age string) string {
	age = strings.TrimSpace(age)
	// normalizeAge 会把 46~60 岁写成「中老年（xx岁）」；音色库没有
	// 「中老年」档，按中年处理才能继续命中成熟女性/阿姨等基底。
	if strings.Contains(age, "中老年") {
		return "中年"
	}
	for _, band := range []string{"儿童", "少年", "青年", "中年", "老年"} {
		if strings.Contains(age, band) {
			return band
		}
	}
	if n := firstInt(age); n > 0 {
		switch {
		case n < 12:
			return "儿童"
		case n < 18:
			return "少年"
		case n < 35:
			return "青年"
		case n < 55:
			return "中年"
		default:
			return "老年"
		}
	}
	return ""
}

// ageHonorificBand 从称谓里读年龄档。
//
// 为什么要从称谓猜：老项目（2026-11 之前建的）资产上没有 Profile.Age 字段，
// 请求进来是空串。空档位会让 pitchWindowFor 落到 ±9 的兜底区间、让
// voiceBaseFor 跳过年龄硬筛选 —— 实测后果是「青年男声」的角色被压了 4 个半音
// （听感直接奔四十岁），同剧两个青年男角色还被分到同一个基底。
//
// 称谓是比数字更可靠的信号：「奶奶」「老太太」不可能 26 岁，
// 「少年」「姑娘」也不会是 50 岁。只认不会歧义的词，拿不准就返回空。
func ageHonorificBand(req VoiceDesignRequest) string {
	blob := req.Name + " " + req.Occupation + " " + req.Description
	switch {
	case strings.Contains(blob, "奶奶") || strings.Contains(blob, "姥姥") ||
		strings.Contains(blob, "老太太") || strings.Contains(blob, "老太") ||
		strings.Contains(blob, "爷爷") || strings.Contains(blob, "外公") ||
		strings.Contains(blob, "外婆") || strings.Contains(blob, "老人家"):
		return "老年"
	case strings.Contains(blob, "少年") || strings.Contains(blob, "少女") ||
		strings.Contains(blob, "小男孩") || strings.Contains(blob, "小女孩") ||
		strings.Contains(blob, "初中生") || strings.Contains(blob, "高中生"):
		return "少年"
	case strings.Contains(blob, "儿童") || strings.Contains(blob, "孩子"):
		return "儿童"
	}
	return ""
}

// effectiveAge 角色资料的年龄原文；空的时候退回称谓推断。
func effectiveAge(req VoiceDesignRequest) string {
	if strings.TrimSpace(req.Age) != "" {
		return req.Age
	}
	text := strings.Join([]string{req.Name, req.Occupation, req.Description, req.VisualDescription}, " ")
	// 简介里的「中年」「约50岁」和结构化年龄同样是用户输入，优先使用。
	if band := ageBand(text); band != "" {
		if n := ageNumberBeforeSui(text); n > 0 {
			return normalizeAge(itoaStr(n))
		}
		return band
	}
	if n := ageNumberBeforeSui(text); n > 0 {
		return normalizeAge(itoaStr(n))
	}
	return ageHonorificBand(req)
}

// ageNumberBeforeSui 只读取「50岁」这类明确年龄，不会把简介中的其它数字
// （例如「三个孩子」）误当成角色年龄。
func ageNumberBeforeSui(text string) int {
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if runes[i] < '0' || runes[i] > '9' {
			continue
		}
		n := 0
		for i < len(runes) && runes[i] >= '0' && runes[i] <= '9' {
			n = n*10 + int(runes[i]-'0')
			i++
		}
		for i < len(runes) && (runes[i] == ' ' || runes[i] == '　') {
			i++
		}
		if i < len(runes) && runes[i] == '岁' && n > 0 && n <= 130 {
			return n
		}
	}
	return 0
}

// firstInt 取字符串里第一段数字（「（20岁）」→ 20）；没有返回 0。
func firstInt(s string) int {
	n, inNum := 0, false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n = n*10 + int(r-'0')
			inNum = true
			continue
		}
		if inNum {
			return n
		}
	}
	return n
}

// clampFloat 复用 shotfit.go 里的实现（同一个包，别重复定义）。
