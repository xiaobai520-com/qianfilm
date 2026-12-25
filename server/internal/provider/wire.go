package provider

import (
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
)

// 本文件 1:1 移植原项目 server/storyboard-wire.mjs：
// storyboardWire（资产目录 a1/a2 短 ID + 造型 a1-l1 映射）、
// compactStoryboardMessages（分镜生成的 system+user 紧凑消息）、
// decodeStoryboardWire（模型返回的 entries/speech/looks 紧凑数组解码回 assetId/appearanceSelections/staging）。
// 这是「分镜 AI 生成」的正确 prompt 契约与原项目完全一致的关键。

// wireCatalog 对应 storyboardWire() 返回的 catalog 单项。
type wireCatalogItem struct {
	ID          string
	Name        string
	Kind        string
	Description string
	Accent      string     `json:"accent,omitempty"`
	Looks       []wireLook `json:"looks,omitempty"`
}

type wireLook struct {
	ID          string
	Name        string
	Description string
}

// wireResolver 对应 storyboardWire() 的 asset/look 闭包。
type wireResolver struct {
	ids   map[string]string
	looks map[string]wireLookRef
	// lookNames 角色资产 id + 造型名 → 造型。模型经常直接把「退婚当日装」
	// 这种名字写进 look 字段，旧实现只认 a1-l1 / 真实 UUID，名字会被当成
	// 非法造型兜底成第一套 —— 用户看到的就是「换了装扮还是主形象」。
	lookNames map[string]wireLookRef
	// appearances 造型真实 id → 所属角色资产 id。原版 look() 允许模型直接回传
	// 造型真实 UUID（不一定用 a1-l1 别名），这里必须能校验归属，否则整批报
	// 「角色造型不存在」，分镜任务全废。
	appearances map[string]string
	// defaultLook 角色资产 id → 该角色第一套造型 id。模型把造型串到别的角色
	// （或编了个不存在的 a9-l1）时用它兜底，不再让整集重试到死。
	defaultLook map[string]string
}

type wireLookRef struct {
	assetID string
	id      string
}

func normalizeWireLookName(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(name))), "")
}

// buildWire 对齐 storyboardWire(project,episode)。
func buildWire(assets []map[string]any, episodeAssetIDs []string, creationMode string) (*wireResolver, []wireCatalogItem) {
	// shotAssetCatalog：过滤 voice/archived + 本集资产（canvas 模式不过滤）。
	episodeSet := map[string]bool{}
	for _, id := range episodeAssetIDs {
		episodeSet[id] = true
	}
	var catalog []map[string]any
	for _, a := range assets {
		if archived, _ := a["archived"].(bool); archived {
			continue
		}
		if strOf(a["kind"]) == "voice" {
			continue
		}
		if creationMode != "canvas" && len(episodeAssetIDs) > 0 && !episodeSet[strOf(a["id"])] {
			continue
		}
		catalog = append(catalog, a)
	}

	resolver := &wireResolver{
		ids:         map[string]string{},
		looks:       map[string]wireLookRef{},
		lookNames:   map[string]wireLookRef{},
		appearances: map[string]string{},
		defaultLook: map[string]string{},
	}
	items := make([]wireCatalogItem, 0, len(catalog))
	for i, a := range catalog {
		id := fmt.Sprintf("a%d", i+1)
		aid := strOf(a["id"])
		resolver.ids[id] = aid
		resolver.ids[aid] = aid
		item := wireCatalogItem{ID: id, Name: strOf(a["name"]), Kind: strOf(a["kind"]), Description: strOf(a["description"])}
		if strOf(a["kind"]) == "character" {
			item.Accent = assetAccent(a)
			looks := appearancesOf(a)
			for j, l := range looks {
				key := fmt.Sprintf("%s-l%d", id, j+1)
				lid := strOf(l["id"])
				resolver.looks[key] = wireLookRef{assetID: aid, id: lid}
				if lid != "" {
					resolver.appearances[lid] = aid
					if name := normalizeWireLookName(strOf(l["name"])); name != "" {
						resolver.lookNames[aid+"|"+name] = wireLookRef{assetID: aid, id: lid}
					}
					if resolver.defaultLook[aid] == "" {
						resolver.defaultLook[aid] = lid
					}
				}
				item.Looks = append(item.Looks, wireLook{ID: key, Name: strOf(l["name"]), Description: strOf(l["description"])})
			}
		}
		items = append(items, item)
	}
	return resolver, items
}

func (r *wireResolver) asset(id string) string {
	if v, ok := r.ids[id]; ok {
		return v
	}
	panicStatus(502, "分镜引用了本集以外的资产")
	return ""
}

func (r *wireResolver) look(id, role string) string {
	if ref, ok := r.looks[id]; ok {
		if ref.assetID != role {
			return r.fallbackLook(id, role)
		}
		return ref.id
	}
	// 模型直接回传造型名（如「退婚当日装」「相亲疲惫装」）也认：
	// 这是最常见的「明明有子形象却退回主形象」原因之一。
	if ref, ok := r.lookNames[role+"|"+normalizeWireLookName(id)]; ok {
		return ref.id
	}
	// 对齐原版兜底：模型有时直接回传造型的真实 id 而不是 a1-l1 别名，
	// 只要该造型属于这个角色就接受。
	if aid, ok := r.appearances[id]; ok {
		if aid != role {
			return r.fallbackLook(id, role)
		}
		return id
	}
	return r.fallbackLook(id, role)
}

// fallbackLook 模型把造型串到了别的角色、或编了一个不存在的 a9-l1 时，
// 退回该角色的第一套造型。
//
// 原版这里是 panicStatus（整集失败并重试 3 次）。实测 glm/kimi 都会偶发
// 「巨人 用了 铁虎 的造型」这种串号，一次串号就把整个分镜任务判死太脆了 ——
// 造型错了只是画面不够准，退回默认造型照样能出分镜。
func (r *wireResolver) fallbackLook(id, role string) string {
	if d := r.defaultLook[role]; d != "" {
		log.Printf("[wire] 造型 %q 不属于角色 %q，改用该角色默认造型兜底", id, role)
		return d
	}
	log.Printf("[wire] 造型 %q 无法归属角色 %q，且该角色没有可用造型，按无造型处理", id, role)
	return ""
}

// textShotPlan 对齐原版 providers.mjs 的 textShotPlan(project,episode,options,config)：
// 分批时把 options.storyboardLimits（本批 minSegments/maxSegments/maxShots）覆盖到整集 plan 上，
// 让提示词里的「子镜头不超过 N 个 / 允许 X–Y 个分段」与 checkpointStoryboard 的校验口径一致。
//
// 这是「本批镜头超过已规划范围」的直接根因：此前 generate.go 把批次限额算出来后又丢掉了
// （_ = batchOptions），提示词仍用整集 plan.MaxShots（如 180），而校验只允许该批额度（如 41），
// 模型按提示词正常发挥就会超限，整单任务直接失败。
func textShotPlan(plan ShotPlan, options map[string]any, batch bool) ShotPlan {
	if plan.Mode != "auto" {
		return plan
	}
	limits, ok := options["storyboardLimits"].(map[string]any)
	if !ok || limits == nil {
		return plan
	}
	maximumSegments := plan.MaxSegments
	maximumShots := plan.MaxShots
	if batch {
		// 原版：有 batchContext 时段数上限 40、镜头上限 120。
		maximumSegments = 40
		maximumShots = 120
	}
	minSeg := intOf(limits["minSegments"])
	maxSeg := intOf(limits["maxSegments"])
	maxShots := intOf(limits["maxShots"])
	// 越界时钳到合法区间而不是报错：钳小只会让提示更保守（校验用的仍是 chunk 限额），
	// 而报错会让整单任务因一个批次参数不合规而全废。
	//
	// 批模式下不能再把 minSeg 抬到整集的 plan.MinSegments：那等于要求「每一批
	// 都至少凑出整集的分段数」。一集 5 分钟 ⇒ plan.MinSegments=20，每批的分段
	// 要求就被顶成「允许 20–20 个分段 / 不超过 20 个镜头」，而这一批其实只有
	// 几十秒原文。模型按提示词发挥，单次响应直接上万 token → finish_reason=length。
	// 整集分段数由各批 segmentCount 之和 + 最后整集平衡保证，不需要每批重复达标。
	if !batch && minSeg < plan.MinSegments {
		minSeg = plan.MinSegments
	}
	if minSeg > maximumSegments {
		minSeg = maximumSegments
	}
	if maxSeg < minSeg {
		maxSeg = minSeg
	}
	if maxSeg > maximumSegments {
		maxSeg = maximumSegments
	}
	if maxShots < minSeg {
		maxShots = minSeg
	}
	if maxShots > maximumShots {
		maxShots = maximumShots
	}
	plan.MinSegments = minSeg
	plan.MaxSegments = maxSeg
	plan.MaxShots = maxShots
	return plan
}

// compactStoryboardMessages 对齐 compactStoryboardMessages(project,episode,plan,kind)。
// project 需包含 storyboardContext（批次上下文）；episode 为当前批次的 episode 快照。
func compactStoryboardMessages(project map[string]any, episode map[string]any, plan ShotPlan, kind string) []map[string]any {
	episodeAssets := stringSliceOf(episode["assetIds"])
	_, catalog := buildWire(assetsOf(project), episodeAssets, strOf(project["creationMode"]))

	requiredDialogue := []DialogueCue{}
	if ctx, ok := project["storyboardContext"].(map[string]any); ok {
		if rd, ok := ctx["requiredDialogue"].([]DialogueCue); ok {
			requiredDialogue = rd
		}
	}
	if len(requiredDialogue) == 0 {
		charNames := []string{}
		for _, a := range assetsOf(project) {
			if strOf(a["kind"]) == "character" {
				charNames = append(charNames, strOf(a["name"]))
			}
		}
		requiredDialogue = screenplayDialogue(strOf(episode["script"]), charNames)
	}

	system := `你是影视分镜师。只处理用户给的当前 episode.script，返回一个完整合法 JSON 对象，不输出代码块或分析过程。结构示例：{"shots":[{"description":"本镜头唯一画面","dialogue":"角色：原对白；无对白为空字符串","duration":4,"camera":"景别和运镜","looks":[{"asset":"a1","look":"a1-l1"}],"timeOfDay":"剧情时段","lighting":"灯光","entries":[{"asset":"a1","start":0,"end":4,"position":"画面左侧","action":"人物动作"}],"speech":[{"asset":"a1","speaker":"角色姓名","mode":"onscreen","start":1,"end":3,"text":"原对白"}]}],"segmentStarts":[1]}。` +
		fmt.Sprintf(`当前批次参考片长 %d 秒（不是硬截止，全部批次结束后统一平衡整集时长），全部子镜头不超过 %d 个。只返回 shots 数组，按动作主体、说话与反应、视线和景别自动切成独立子镜头；每镜 duration 为1–%d的整数，不机械平均、不重复动作。segmentStarts 是每个视频分段起始镜头的1基序号，第一项为1；允许%d–%d个分段，每段子镜头时长之和在%d–%d秒内。不要把多个拍摄镜头合写进一个描述。换场景、时间或同一角色换造型时开始新段。`,
			plan.Target, plan.MaxShots, plan.MaxSeconds, plan.MinSegments, plan.MaxSegments, plan.MinSeconds, plan.MaxSeconds) +
		`若提供sourceShotLabels，须按原文顺序覆盖每个独立镜头，可细化，不能遗漏或把多个镜头合成一条描述。` +
		`资产目录中的 accent 是该角色明确的口音或方言要求，按说话人匹配；不能由场景所在地推断或改成其他方言，保留原对白文字。` +
		`requiredDialogue是当前批次原文里的对白行，供你判断剧情，不是逐字复制任务。请按剧情需要决定哪些字是念出来的台词：句首的时间状语（「一年后」「三天后」「次日」）通常是画面或字幕信息，写进 timeOfDay/description 更合适，不必强行塞进 speech；真正的台词须写进 dialogue 及 speech，可按原句拆入多个子镜头，不改写、不只保留摘要、不省略整场。说话人冒号之后的动作提示（「走到一边对苏晴说:」）属于表演说明，不是台词。对白的动作括注不是说话文字。batchContext.currentScene仅提供场景连续性背景，不生成相邻批次内容。参考片长不足时按完整对白延长，不得压快语速或删句凑片长。` +
		`每个视频分段内所有子镜头的入镜资产合计最多8项，不是每镜各8项；超过时在子镜头边界开始新段，不丢弃资产。同一分段同一人物仅使用同一造型。` +
		`使用所给简短资产ID，不写UUID或另造ID。entries/looks/speech 的每一项都是**具名对象**：字段名固定、不可改名、不可省略（没有内容就写空字符串），**禁止写成位置数组**（如 ["a1",0,4,"左侧","笑"]）——位置数组只要漏一项，后面所有字段都会错位。` +
		`entries 每项固定5个字段 {asset,start,end,position,action}；它是唯一的入镜清单，只列本镜头实际可见资产。所有秒数从本子镜头0秒起，在duration内；同资产再次出现可列多个不重叠区间。` +
		`looks 每项固定2个字段 {asset,look}，必须覆盖 entries 里每个实际入镜角色，不能漏；look 只能填该角色 appearances 里给出的 id 或 name，不能另造。` +
		`选造型必须按本镜的场次/时间，从该角色 appearances 的 description 里找「适用于…」最匹配的一套；咖啡馆上午就选适用于咖啡馆上午的造型，海边婚礼就选适用于海边婚礼的造型，不能因为 initial 是第一套就永远选它；同一场景/分段内同一角色只能一套造型，有换装剧情才在新段换；不要默认选第一套。` +
		`speech 每项固定6个字段 {asset,speaker,mode,start,end,text}，mode 取 onscreen/offscreen/narration；asset 为说话者角色ID或空字符串。画内对白的角色必须在整个说话区间入镜。说话区间不重叠，无对白speech为[]，不要漏写。不同说话者的dialogue按一行一人书写；单人台词内部的冒号不代表换说话人。双人同框不切镜时在camera明确写一镜到底或固定双人中景。dialogue与speech必须是同一组原对白，不新增、删减或加速对白。按每秒约4个汉字估计自然语速，长对白按原句及说话者变化拆成多个子镜头，不能把超出分段容量的台词压进短镜头；时长不足时优先保全内容。画外音不要求角色入镜。description控制40–100字，描述本镜动作，不重复外观资料。场景、服装、道具与灯光保持当前剧本的连续性。`
	if strOf(project["storyboardSource"]) == "prompt" {
		system += `【本次任务性质】episode.script 不是原始剧本，而是用户逐段确认过的最终画面提示词（含“参考图N、无对白、画面比例、子镜头”等制作约束）。请把它当作唯一事实来源重新拆分整集分镜：保留其中写明的动作、台词、场景、时段、灯光与参考图顺序，不要回退到旧镜头分法，也不要把“参考图N”当成剧情人物名。`
	}
	if isStoryWorkspace(strOf(project["creationMode"])) || isStoryWorkspace(strOf(project["storyboardWorkspace"])) {
		system += "\n" + storyContentGuidance
	}

	ctx, _ := project["storyboardContext"].(map[string]any)
	batch := 1
	total := 1
	currentScene := ""
	dialogueFloor := 0
	if ctx != nil {
		batch = intOf(ctx["batch"])
		if batch == 0 {
			batch = 1
		}
		total = intOf(ctx["total"])
		if total == 0 {
			total = 1
		}
		currentScene = strOf(ctx["currentScene"])
		dialogueFloor = intOf(ctx["dialogueFloor"])
	}

	type rdItem struct {
		ID      string `json:"id"`
		Speaker string `json:"speaker"`
		Text    string `json:"text"`
	}
	rd := make([]rdItem, 0, len(requiredDialogue))
	for _, c := range requiredDialogue {
		// 交给模型的台词必须是「真正要念出来的那句话」。
		//
		// 剧本里极常见的写法是把动作提示写在冒号后面：
		//   `陆沉:走到一边认真的对苏晴说:我需要一个妻子应付家里…`
		// 原样塞进 requiredDialogue 并叮嘱「逐字原样分配」，等于要求模型把
		// 「走到一边认真的对苏晴说」念出来 —— 它做不到，于是 dialogueCoverage
		// 判漏、重试三次、用户看到「分镜对白仍不完整」。
		//
		// 归一化放在**发请求之前**（而不是校验时才放宽），模型拿到的就是干净台词，
		// 生成出来的 dialogue/speech 自然也干净，两侧口径一致。
		text := dialogueSpokenText(c.Text)
		rd = append(rd, rdItem{ID: c.ID, Speaker: c.Speaker, Text: text})
	}
	labels := []string{}
	for _, b := range sourceShotBlocks(strOf(episode["script"])) {
		labels = append(labels, b.Label)
	}

	userObj := map[string]any{
		"title": strOf(project["title"]),
		"style": strOf(project["style"]),
		"ratio": strOf(project["ratio"]),
		"dialogueLanguage": func() string {
			if v := strOf(project["language"]); v != "" {
				return v
			}
			return "自动"
		}(),
		"prompt":           "",
		"duration":         plan.Target,
		"shotPlan":         plan,
		"batchContext":     map[string]any{"batch": batch, "total": total, "currentScene": currentScene, "dialogueFloor": dialogueFloor},
		"requiredDialogue": rd,
		"sourceShotLabels": labels,
		"episode":          map[string]any{"title": strOf(episode["title"]), "script": strOf(episode["script"])},
		"assets":           catalog,
	}
	if kind == "shot-layout" {
		shots := stringSliceOf(episode["shots"])
		_ = shots
		var currentShots []map[string]any
		if arr, ok := episode["shots"].([]any); ok {
			for _, s := range arr {
				if sm, ok := s.(map[string]any); ok {
					currentShots = append(currentShots, map[string]any{
						"description": strOf(sm["description"]),
						"dialogue":    strOf(sm["dialogue"]),
						"camera":      strOf(sm["camera"]),
						"duration":    sm["duration"],
					})
				}
			}
		}
		userObj["currentShots"] = currentShots
		userObj["task"] = "重编排当前范围内的原有分镜，保留其事件与对白，不新增主线。"
	}

	return []map[string]any{
		{"role": "system", "content": system},
		{"role": "user", "content": mustJSON(userObj)},
	}
}

// decodeStoryboardWire 对齐 decodeStoryboardWire(result,project,episode)。
//
// 与原项目唯一的区别：`rows()` 不再要求「每行列数严格相等」。
// 原版 storyboard-wire.mjs 里 `value.some(v=>v.length!==size)` 直接 throw，
// 模型只要多写一列、少写一列、或把行写成对象，整单任务就死在
// 「角色造型格式无效 / 资产出场安排格式无效」——而这是纯格式问题，
// 跟剧本、跟模型能力都没关系。这里改成尽量还原（见 wireRows）。
func decodeStoryboardWire(result map[string]any, project map[string]any, episode map[string]any) map[string]any {
	rawShots, _ := result["shots"].([]any)
	hasEntries := false
	for _, s := range rawShots {
		if sm, ok := s.(map[string]any); ok {
			if _, ok := sm["entries"]; ok {
				hasEntries = true
				break
			}
		}
	}
	if !hasEntries {
		return result
	}
	episodeAssets := stringSliceOf(episode["assetIds"])
	resolver, _ := buildWire(assetsOf(project), episodeAssets, strOf(project["creationMode"]))

	shots := make([]map[string]any, 0, len(rawShots))
	for _, s := range rawShots {
		sm, _ := s.(map[string]any)
		entries := wireRows(sm["entries"], wireEntriesCols, false)
		entryList := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			id := strOf(e[0])
			if id == "" {
				log.Printf("[storyboard] 资产出场安排有一行缺少资产ID，已跳过")
				continue
			}
			entryList = append(entryList, map[string]any{
				"assetId":  resolver.asset(id),
				"start":    floatOf(e[1]),
				"end":      floatOf(e[2]),
				"position": strOf(e[3]),
				"action":   strOf(e[4]),
			})
		}
		speechVal := sm["speech"]
		if speechVal == nil && strings.TrimSpace(strOf(sm["dialogue"])) == "" {
			speechVal = []any{}
		}
		// 无台词也要写 []，不能是 nil：nil 序列化成 null，前端
		// staging.speech.length 会直接炸。
		speechList := []map[string]any{}
		if speechVal != nil {
			speechRows := wireRows(speechVal, wireSpeechCols, false)
			for _, c := range speechRows {
				text := strOf(c[5])
				if strings.TrimSpace(text) == "" {
					// 空台词行会让 dialogue/speech 对不上，直接丢。
					continue
				}
				speakerID := ""
				if strOf(c[0]) != "" {
					speakerID = resolver.asset(strOf(c[0]))
				}
				speechList = append(speechList, map[string]any{
					"speakerId": speakerID,
					"speaker":   strOf(c[1]),
					"mode":      strOf(c[2]),
					"start":     floatOf(c[3]),
					"end":       floatOf(c[4]),
					"text":      text,
				})
			}
		}
		selected := map[string]any{}
		if looksVal, ok := sm["looks"]; ok {
			// looks 允许写成数组行，也允许写成 {"a1":"a1-l1"} 这种整体对象。
			lookRows := wireRows(looksVal, wireLooksCols, true)
			for _, l := range lookRows {
				role, look := wireCellValue(l[0]), wireCellValue(l[1])
				if role == "" || look == "" {
					log.Printf("[storyboard] 角色造型有一行缺少角色或造型，已跳过：%v", l)
					continue
				}
				id := resolver.asset(role)
				if _, exists := selected[id]; exists {
					// 同一个角色给了两个造型：模型自相矛盾。保留第一个并记日志，
					// 不再整单失败（换造型本来就该分成不同镜头）。
					log.Printf("[storyboard] 角色 %s 在同一镜里给了多个造型，保留 %v", role, selected[id])
					continue
				}
				selected[id] = resolver.look(look, id)
			}
		}
		// assetIds 从 entries 去重
		seenID := map[string]bool{}
		assetIDs := []string{}
		for _, e := range entryList {
			id := strOf(e["assetId"])
			if id != "" && !seenID[id] {
				seenID[id] = true
				assetIDs = append(assetIDs, id)
			}
		}
		decoded := map[string]any{}
		for k, v := range sm {
			decoded[k] = v
		}
		// 对齐原版 providers.mjs 的 shots.map：每镜必须拿到服务端生成的 id。
		// 漏了这一步，shots 落库后没有 id，videoSegments 会被写成 [["","",""],…]，
		// 前端既点不了镜头、也无法生成视频（worker 只会回「分镜不存在」）。
		if strOf(decoded["id"]) == "" {
			decoded["id"] = newID()
		}
		if _, ok := decoded["video"]; !ok {
			decoded["video"] = ""
		}
		if _, ok := decoded["image"]; !ok {
			decoded["image"] = ""
		}
		decoded["assetIds"] = assetIDs
		decoded["staging"] = map[string]any{
			"timeOfDay": strOf(sm["timeOfDay"]),
			"lighting":  strOf(sm["lighting"]),
			"entries":   entryList,
			"speech":    speechList,
		}
		// 模型经常漏 looks 或偷懒写 initial。这里用同一套场次/地点线索
		// 做确定性补选：只在有图的造型里挑，避免选中「还没出图」的子形象
		// 导致参考图列表里这个角色一张图都没有。
		for _, id := range assetIDs {
			asset := lookAssetByID(project, id)
			if asset == nil || strOf(asset["kind"]) != "character" {
				continue
			}
			if best := BestLookForShot(project, decoded, id); best != "" {
				selected[id] = best
			}
		}
		decoded["appearanceSelections"] = selected
		shots = append(shots, decoded)
	}
	out := map[string]any{}
	for k, v := range result {
		out[k] = v
	}
	out["shots"] = shots
	return out
}

// wireColumns 描述一类紧凑行的列定义：几列、叫什么、每列可接受的字段名。
type wireColumns struct {
	size  int
	label string
	names [][]string
}

var (
	wireEntriesCols = wireColumns{size: 5, label: "资产出场安排", names: [][]string{
		{"asset", "assetId", "id", "role", "characterId"},
		{"start", "from", "startSeconds"},
		{"end", "to", "endSeconds"},
		{"position", "place", "location"},
		{"action", "desc", "description"},
	}}
	wireSpeechCols = wireColumns{size: 6, label: "对白时间安排", names: [][]string{
		{"asset", "speakerId", "assetId", "id", "role"},
		{"speaker", "name"},
		{"mode", "type"},
		{"start", "from", "startSeconds"},
		{"end", "to", "endSeconds"},
		{"text", "line", "content"},
	}}
	wireLooksCols = wireColumns{size: 2, label: "角色造型", names: [][]string{
		{"asset", "assetId", "role", "id", "characterId"},
		{"look", "lookId", "appearanceId", "appearance", "form"},
	}}
)

// wireRows 把模型返回的「行列表」整理成 [][]any。
//
// 模型对不同剧本的输出形状会漂移——这不是剧本的问题，是格式的问题：
//
//	[["a1","a1-l1"]]                  标准
//	[["a1","a1-l1","铁虎"]]           多写一列
//	[["a1"]]                          少写一列
//	[{"role":"a1","look":"a1-l1"}]    行写成对象
//	["a1","a1-l1"]                    漏了外层数组
//	{"a1":"a1-l1"}                    整体写成对象（仅 objectMap=true）
//
// 原版 storyboard-wire.mjs 要求「列数严格相等」，上面任何一种都直接
// throw「角色造型格式无效 / 资产出场安排格式无效」，整个任务白跑。
// 这里统一尽量还原；单行实在认不出就记日志跳过，不判死任务。
func wireRows(value any, cols wireColumns, objectMap bool) [][]any {
	if value == nil {
		return nil
	}
	if arr, ok := value.([]any); ok {
		// 整块就是一行（模型漏了外层数组）：可直接当单行用。
		if len(arr) == cols.size && !wireHasContainer(arr) {
			if cells, ok := wireRowCells(arr, cols); ok {
				return [][]any{cells}
			}
		}
		out := make([][]any, 0, len(arr))
		for _, v := range arr {
			cells, ok := wireRowCells(v, cols)
			if !ok {
				log.Printf("[storyboard] %s 有一行无法识别，已跳过：%s", cols.label, wireSnippet(v))
				continue
			}
			out = append(out, cells)
		}
		return out
	}
	if m, ok := value.(map[string]any); ok && objectMap && cols.size >= 2 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([][]any, 0, len(m))
		for _, k := range keys {
			out = append(out, []any{k, m[k]})
		}
		return out
	}
	panicStatus(502, cols.label+"格式无效（期望数组，实际 "+wireSnippet(value)+"）")
	return nil
}

func wireHasContainer(arr []any) bool {
	for _, v := range arr {
		switch v.(type) {
		case []any, map[string]any:
			return true
		}
	}
	return false
}

// wireRowCells 把一行（数组 / 对象 / 分隔符字符串）整理成固定列数。
// 多列截断、缺列留空、对象按候选字段名取值。
func wireRowCells(v any, cols wireColumns) ([]any, bool) {
	cells := make([]any, cols.size)
	switch row := v.(type) {
	case []any:
		for i := 0; i < cols.size && i < len(row); i++ {
			cells[i] = row[i]
		}
		for i := len(row); i < cols.size; i++ {
			cells[i] = ""
		}
		return cells, true
	case map[string]any:
		for i := 0; i < cols.size; i++ {
			var val any
			if i < len(cols.names) {
				for _, name := range cols.names[i] {
					if found, ok := row[name]; ok && found != nil {
						val = found
						break
					}
				}
			}
			if val == nil {
				val = ""
			}
			cells[i] = val
		}
		return cells, true
	case string:
		parts := wireCellSplitRe.Split(strings.TrimSpace(row), -1)
		if len(parts) < 2 && cols.size == 2 {
			// 「a1:a1-l1」这种两列的字符串行，用冒号分。
			parts = strings.Split(strings.TrimSpace(row), ":")
			if len(parts) < 2 {
				parts = strings.Split(strings.TrimSpace(row), "：")
			}
		}
		if len(parts) < 2 {
			return nil, false
		}
		for i := 0; i < cols.size && i < len(parts); i++ {
			cells[i] = strings.TrimSpace(parts[i])
		}
		for i := len(parts); i < cols.size; i++ {
			cells[i] = ""
		}
		return cells, true
	}
	return nil, false
}

// wireCellValue 把单元格取值成字符串。允许单元格本身是对象
// （模型写 [["a1",{"id":"a1-l1"}]] 这种），按常见字段名取。
func wireCellValue(v any) string {
	if m, ok := v.(map[string]any); ok {
		for _, k := range []string{"id", "assetId", "lookId", "appearanceId", "name", "value"} {
			if s := strings.TrimSpace(strOf(m[k])); s != "" {
				return s
			}
		}
		return ""
	}
	return strings.TrimSpace(strOf(v))
}

// wireCellSplitRe 行被写成字符串时的分隔符：「a1:左侧:笑」「a1, 4, 8, 左侧, 笑」。
var wireCellSplitRe = regexp.MustCompile(`[,，;；|、\t]+`)

// wireSnippet 把认不出的值截一小段放进错误文案，让重试提示词能指出模型错在哪。
func wireSnippet(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return clipText(fmt.Sprintf("%v", v), 120)
	}
	return clipText(string(b), 120)
}

// ---- 辅助 ----

func assetsOf(project map[string]any) []map[string]any {
	raw, _ := project["assets"].([]any)
	var out []map[string]any
	for _, a := range raw {
		if am, ok := a.(map[string]any); ok {
			out = append(out, am)
		}
	}
	return out
}

func stringSliceOf(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		out = append(out, strOf(x))
	}
	return out
}

// marshalPlan 确保 ShotPlan 可序列化（用于 mustJSON）。
func (p ShotPlan) MarshalJSON() ([]byte, error) {
	type alias struct {
		Mode        string `json:"mode"`
		Target      int    `json:"target"`
		Preferred   int    `json:"preferred,omitempty"`
		Count       int    `json:"count,omitempty"`
		MinSeconds  int    `json:"minSeconds"`
		MaxSeconds  int    `json:"maxSeconds"`
		MinSegments int    `json:"minSegments"`
		MaxSegments int    `json:"maxSegments"`
		MaxShots    int    `json:"maxShots"`
		Model       string `json:"model,omitempty"`
	}
	return json.Marshal(alias{
		Mode: p.Mode, Target: p.Target, Preferred: p.Preferred, Count: p.Count,
		MinSeconds: p.MinSeconds, MaxSeconds: p.MaxSeconds,
		MinSegments: p.MinSegments, MaxSegments: p.MaxSegments,
		MaxShots: p.MaxShots, Model: p.Model,
	})
}
