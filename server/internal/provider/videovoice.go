package provider

import "strings"

// 人声分工：决定一条视频里的人声由谁负责。
//
// 用户口径（2026-11-19）：
//
//	「没有绑定声音就是自动配音，有绑定声音就用绑定的声音」
//	「一镜里林晚绑定了、周明轩没绑，那就林晚读绑定的，周明轩由模型配音」
//
// 【2026-11-19 第二次修正 —— 口型】早先为了让绑定角色不被模型念，把他们的台词
// 从提示词里整段删掉。结果是：声音补上了，**画面里那个人嘴不动**（用户原话
// 「就只有林晚的配音说了戒指还你，但是林晚嘴巴都没有说话」）。
// 原因很直接：视频模型只会演它读到的内容，台词不在提示词里，它就不会做说话动作。
//
// 所以现在的原则反转：
//   - 台词**全部**写进提示词，让模型把每个人的说话口型和表演都演出来；
//   - 模型真的开口出声（audio=true），时间点与口型天然对齐；
//   - 绑定角色的嗓子由我们接管：全绑定镜整条原声压 0 只留配音；
//     混合镜在配音的时间窗里把原声 duck 到 0，窗外的原声（未绑角色）保留。
//
// 也就是说：模型负责「演」，我们负责「声」。两者用时间窗对齐，不再靠删台词。
const (
	VoiceSourceModel = "model" // 整条视频交给视频模型
	VoiceSourceBound = "bound" // 整条视频交给配音（全部说话人都绑了音色）
)

// CustomVoiceEnabled 是否启用「自定义音色 + 后期配音合成」这条链路。
//
// 【2026-11-20 用户要求】「把自定义音色都先去掉，就先使用视频模型自己的声音，不要合成声音」
//
// 关掉之后：
//   - RouteShotVoice 恒为「全部交给视频模型」，因此 ApplyVoiceSource 不会再把 audio
//     写成 true 以外的任何东西、也不会有 TTS 分支（BoundVoiceLines 返回空）；
//   - worker.autoDubbing 因为拿不到 bound 台词直接返回 nil，不再调语音模型、
//     不再生成 previewVideo、不再 duck 原声；
//   - 导出时 render.DubTiming 不再取任何 clip，成片音轨就是模型原声。
//
// 与前端 config/studio.ts::voiceDesignEnabled 是同一个开关的两端：前端管入口，
// 后端管兜底。历史项目里仍然存在 speechVoice 绑定数据，不改数据、只改路由，
// 将来要恢复只需把这里改回 true。
//
// 用 var 而不是 const 是为了让测试能临时打开它去验证「开关打开时的旧行为」——
// 关掉之后那些断言全部失效，但代码路径还在，不能因此把用例删掉。
var CustomVoiceEnabled = false

// VoiceRoute 是一条视频的人声分工。
type VoiceRoute struct {
	Model bool // 视频模型要不要出声
	TTS   bool // 有没有台词要交给配音合成
}

// Mixed 混合镜：两种嗓子都要，模型只念没绑音色的人。
func (r VoiceRoute) Mixed() bool { return r.Model && r.TTS }

// RouteShotVoice 返回这一条视频（单镜或整段）的人声分工。
func RouteShotVoice(project, episode, shot map[string]any) VoiceRoute {
	if !CustomVoiceEnabled {
		// 自定义音色关闭：整条都交给视频模型，不存在要 TTS 的台词。
		// 这也是「历史数据里还绑着音色」时唯一不会漏的地方 —— 路由在这里统一兜住。
		return VoiceRoute{Model: true}
	}
	return routeShotVoice(project, shot, narrationBound(episode))
}

// ShotVoiceSource 保留旧的两个取值口径，只用于日志与「整条是否静音」的判断。
//
//	全部说话人都绑了音色 → bound（模型完全不出声）
//	其余（含混合镜）      → model（模型要出声）
func ShotVoiceSource(project, episode, shot map[string]any) string {
	if RouteShotVoice(project, episode, shot).Model {
		return VoiceSourceModel
	}
	return VoiceSourceBound
}

// ApplyVoiceSource 按分工把 audio 写进 shot.generation。
//
//   - 有说话人绑了音色 → audio=true。**必须让模型开口**：它不开口，画面里
//     那个人就没有说话口型，后期再补声音也是「有声音、嘴不动」。
//     绑定角色的嗓子随后由原声 duck + 配音轨接管（见 autodub.go）。
//   - 没有要配音的说话人（全都没绑 / 没台词）→ 不动请求体，保持原行为。
//
// 这里不再出现 audio=false：静音原声是混音阶段的事，不该靠「让模型闭嘴」实现。
//
// 【2026-11-20 自定义音色关闭时】必须**反过来**把显式的 audio=false 解开：
// 声音完全依赖模型，历史数据里可能留着 audio=false（当年「让模型闭嘴、后期补配音」
// 那套留下的脏值），不覆盖回来这条视频就彻底没人声了 —— 用户听到的是「没声音」，
// 而不是「模型自己的声音」。
//
// 注意这里只在**已经写了 audio=false** 时才改成 true，不会给没配 generation 的镜头
// 凭空造一个：默认行为本来就是模型出声，多写一个空 generation 反而会干扰指纹比对。
func ApplyVoiceSource(project, episode, shot map[string]any) {
	if !CustomVoiceEnabled {
		unfreezeModelAudio(shot)
		return
	}
	route := RouteShotVoice(project, episode, shot)
	if !route.TTS {
		return
	}
	forceModelAudio(shot)
}

// forceModelAudio 把 shot.generation.audio 置为 true（没有 generation 时建一个）。
func forceModelAudio(shot map[string]any) {
	gen, _ := shot["generation"].(map[string]any)
	if gen == nil {
		gen = map[string]any{}
		shot["generation"] = gen
	}
	gen["audio"] = true
}

// unfreezeModelAudio 只在 audio 被显式关掉时打开，其余情况不碰请求体。
func unfreezeModelAudio(shot map[string]any) {
	gen, _ := shot["generation"].(map[string]any)
	if gen == nil {
		return
	}
	if v, ok := gen["audio"].(bool); ok && !v {
		gen["audio"] = true
	}
}

// ModelDialogue 返回应当写进提示词的台词。
//
// 【不要再剔除绑定角色的台词】台词就是口型的唯一来源。以前这里把绑定角色的
// 句子删掉，模型不知道他要说话，成片里那个人就全程闭着嘴。现在原样返回，
// 由混音阶段用「原声 duck + 配音轨」解决双重人声。
func ModelDialogue(project, shot map[string]any) string {
	return mergedDialogue(shot)
}

// mixedVoiceShot 供提示词层判断「这条视频里有没有人声需要后期替换」。
func mixedVoiceShot(project, shot map[string]any) bool {
	if !CustomVoiceEnabled {
		return false
	}
	return routeShotVoice(project, shot, false).TTS
}

// dropBoundCues 历史上用来剔除「由配音负责」的台词。
//
// 现在**不再剔除**：剔除等于告诉模型这个人不说话，画面上他就不开口。
// 保留这个函数只为不打断调用点，行为是原样返回。
func dropBoundCues(project map[string]any, cues []speechCue) []speechCue {
	return cues
}

// cueVoiceBound 这一句的说话人是否绑了音色（旁白在提示词层拿不到 episode，按未绑处理）。
func cueVoiceBound(project map[string]any, cue speechCue) bool {
	if cue.SpeakerID != "" {
		return characterIDVoiceBound(project, cue.SpeakerID)
	}
	if cue.Speaker == "" || isNarratorName(cue.Speaker) {
		return false
	}
	return characterVoiceBound(project, cue.Speaker)
}

// routeShotVoice 是分工判定的唯一实现。
//
// 判定顺序（宁可保守地判「模型」，也不要误把用户的声音关掉）：
//  1. 没台词 → 模型（环境声、拟声都归它）；
//  2. 解析出说话人 → 逐个看绑没绑音色：绑了的进配音组，没绑的进模型组；
//  3. 解析不出说话人（纯文本、没有「名字：」前缀）→ 项目里存在绑定音色的角色
//     就算 TTS，否则交给模型（与改版前一致，避免退化）。
func routeShotVoice(project, shot map[string]any, narratorBound bool) VoiceRoute {
	dialogue := mergedDialogue(shot)
	if dialogue == "" {
		return VoiceRoute{Model: true}
	}

	speakers := dialogueSpeakers(map[string]any{"dialogue": dialogue})
	if len(speakers) == 0 {
		if anyBoundCharacter(project) || narratorBound {
			return VoiceRoute{TTS: true}
		}
		return VoiceRoute{Model: true}
	}
	var bound, unbound int
	for _, name := range speakers {
		if isNarratorName(name) {
			if narratorBound {
				bound++
			} else {
				unbound++
			}
			continue
		}
		if characterVoiceBound(project, name) {
			bound++
		} else {
			unbound++
		}
	}
	return VoiceRoute{Model: unbound > 0, TTS: bound > 0}
}

// dialogueLineSpeaker 取一行台词里的说话人名（识别不了返回空）。
func dialogueLineSpeaker(line string) string {
	m := speechLabelRe.FindStringSubmatch(strings.ReplaceAll(line, "\r", ""))
	if m == nil {
		return ""
	}
	if strings.TrimSpace(line[len(m[0]):]) == "" {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// mergedDialogue 合并这条视频的全部台词（分段镜头的台词在 segmentShots 里）。
func mergedDialogue(shot map[string]any) string {
	if d := strings.TrimSpace(strOf(shot["dialogue"])); d != "" {
		return d
	}
	var b strings.Builder
	for _, sub := range segmentShots(shot) {
		if d := strings.TrimSpace(strOf(sub["dialogue"])); d != "" {
			b.WriteString(d)
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func anyBoundCharacter(project map[string]any) bool {
	assets, _ := project["assets"].([]any)
	for _, raw := range assets {
		a, ok := raw.(map[string]any)
		if !ok || strOf(a["kind"]) != "character" || boolOf(a["archived"]) {
			continue
		}
		if voiceBound(a) {
			return true
		}
	}
	return false
}

func characterVoiceBound(project map[string]any, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	assets, _ := project["assets"].([]any)
	for _, raw := range assets {
		a, ok := raw.(map[string]any)
		if !ok || strOf(a["kind"]) != "character" || boolOf(a["archived"]) {
			continue
		}
		if strings.TrimSpace(strOf(a["name"])) == name && voiceBound(a) {
			return true
		}
	}
	return false
}

func characterIDVoiceBound(project map[string]any, id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	assets, _ := project["assets"].([]any)
	for _, raw := range assets {
		a, ok := raw.(map[string]any)
		if !ok || strOf(a["kind"]) != "character" || boolOf(a["archived"]) {
			continue
		}
		if strOf(a["id"]) == id && voiceBound(a) {
			return true
		}
	}
	return false
}

func voiceBound(asset map[string]any) bool {
	v, _ := asset["speechVoice"].(map[string]any)
	if v == nil {
		return false
	}
	return strings.TrimSpace(strOf(v["voiceId"])) != ""
}

func narrationBound(episode map[string]any) bool {
	if episode == nil {
		return false
	}
	v, _ := episode["narrationVoice"].(map[string]any)
	if v == nil {
		return false
	}
	return strings.TrimSpace(strOf(v["voiceId"])) != ""
}

func isNarratorName(name string) bool {
	switch strings.TrimSpace(name) {
	case "旁白", "画外音", "解说", "narrator", "Narrator":
		return true
	}
	return false
}

// segmentShots 取分段合成镜头里的子镜头（单镜头没有这个字段）。
func segmentShots(shot map[string]any) []map[string]any {
	raw, _ := shot["segmentShots"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func segmentHasDialogue(shot map[string]any) bool {
	return mergedDialogue(shot) != ""
}

func segmentDialogue(shot map[string]any) string {
	return mergedDialogue(shot)
}

// BoundVoiceLine 一条视频里必须由配音（TTS）念出来的台词。
//
// 视频模型的请求体只有整条音轨的开关，没有「指定音色」；绑了音色的角色
// 台词一律从提示词里剔除，靠这里列出来的句子在后期补声。
type BoundVoiceLine struct {
	ShotID  string  // 所属子镜头 id；单镜时就是 shot 自己的 id
	Speaker string  // 说话人名（与资产卡同名）
	Text    string  // 去掉「名字：」前缀的纯台词
	VoiceID string  // 资产卡上绑定的音色
	Speed   float64 // 资产卡上的语速
	// Pitch 音调（半音）。AI 按人物资料设计的音色会带 ±4 以内的移调，
	// 少了它，同一个基底音色配出来还是原调，等于「AI 生成没生效」。
	Pitch float64
	Order int // 在所属子镜头内的第几句（0 起）
	// Start 这句在子镜头内的起点（秒），来自 staging 的时间轴。
	// 配音必须贴着这个点进来，否则画面里人已经开口了、声音才姗姗来迟。
	// -1 表示时间轴缺失（台词刚被用户改过），由调用方自己排。
	Start float64
	End   float64
}

// BoundVoiceLines 按时间顺序列出这条视频里「说话人绑了音色」的台词。
//
// 【自定义音色关闭时恒为空】2026-11-20 用户要求不再合成声音。这里返回空切片，
// 下游 worker.autoDubbing 第一行就 `len(bound)==0` 直接返回 nil，
// 于是不会调用语音模型、不写 dubbing、不生成 previewVideo、不 duck 原声。
func BoundVoiceLines(project map[string]any, shot map[string]any) []BoundVoiceLine {
	if !CustomVoiceEnabled {
		return nil
	}
	subs := segmentShots(shot)
	if len(subs) == 0 {
		subs = []map[string]any{shot}
	}
	var out []BoundVoiceLine
	for _, sub := range subs {
		dialogue := strings.TrimSpace(strOf(sub["dialogue"]))
		if dialogue == "" {
			continue
		}
		shotID := strOf(sub["id"])
		// 这个子镜头的逐句时间轴：让每句配音落在画面里那个人真正开口的时刻。
		cues := subSpeechCues(project, sub, floatOf(sub["duration"]))
		cueIdx := 0
		order := 0
		for _, raw := range strings.Split(strings.ReplaceAll(dialogue, "\r", ""), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			name := dialogueLineSpeaker(line)
			if name == "" {
				continue
			}
			binding := characterVoice(project, name)
			if binding.VoiceID == "" {
				continue
			}
			text := line
			if m := speechLabelRe.FindStringSubmatch(line); m != nil {
				text = strings.TrimSpace(line[len(m[0]):])
			}
			if text == "" {
				continue
			}
			start, end := -1.0, -1.0
			for cueIdx < len(cues) {
				c := cues[cueIdx]
				cueIdx++
				if strings.TrimSpace(c.Speaker) == name {
					start, end = c.Start, c.End
					break
				}
			}
			out = append(out, BoundVoiceLine{
				ShotID: shotID, Speaker: name, Text: text,
				VoiceID: binding.VoiceID, Speed: binding.Speed, Pitch: binding.Pitch, Order: order,
				Start: start, End: end,
			})
			order++
		}
	}
	return out
}

// subSpeechCues 取子镜头自己的逐句时间轴（staging.speech 校准到当前对白）。
func subSpeechCues(project, sub map[string]any, dur float64) []speechCue {
	staging, _ := currentStaging(sub)
	return speechCuesForShot(project, sub, stagedSpeechCues(stagingRows(staging, "speech")), dur)
}

// ModelDialogueLines 返回子镜头里应该写进提示词的台词。
//
// 与 ModelDialogue 一样：**不再剔除**绑定角色的句子。台词是口型的来源，
// 删掉就等于让这个角色在画面里闭着嘴（用户 2026-11-19 的投诉）。
// 声音的归属改由混音阶段决定：全绑定压原声，混合镜在配音时间窗 duck 原声。
func ModelDialogueLines(project map[string]any, sub map[string]any) string {
	return strings.TrimSpace(strOf(sub["dialogue"]))
}

// CharacterIDByName 按名字取角色资产 id（找不到返回空串）。
//
// 自动配音写回 dubbing.lines 时要带 speakerId，前端配音台靠它显示角色名。
func CharacterIDByName(project map[string]any, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	assets, _ := project["assets"].([]any)
	for _, raw := range assets {
		a, ok := raw.(map[string]any)
		if !ok || strOf(a["kind"]) != "character" || boolOf(a["archived"]) {
			continue
		}
		if strings.TrimSpace(strOf(a["name"])) == name {
			return strOf(a["id"])
		}
	}
	return ""
}

// voiceBinding 角色绑定的整套声音参数。
type voiceBinding struct {
	VoiceID string
	Speed   float64
	Pitch   float64
}

// characterVoice 取角色绑定的音色、语速与音调（没绑返回零值）。
func characterVoice(project map[string]any, name string) voiceBinding {
	name = strings.TrimSpace(name)
	if name == "" {
		return voiceBinding{}
	}
	assets, _ := project["assets"].([]any)
	for _, raw := range assets {
		a, ok := raw.(map[string]any)
		if !ok || strOf(a["kind"]) != "character" || boolOf(a["archived"]) {
			continue
		}
		if strings.TrimSpace(strOf(a["name"])) != name {
			continue
		}
		v, _ := a["speechVoice"].(map[string]any)
		if v == nil {
			return voiceBinding{}
		}
		speed := floatOf(v["speed"])
		if speed <= 0 {
			speed = 1
		}
		return voiceBinding{
			VoiceID: strings.TrimSpace(strOf(v["voiceId"])),
			Speed:   speed,
			Pitch:   floatOf(v["pitch"]),
		}
	}
	return voiceBinding{}
}
