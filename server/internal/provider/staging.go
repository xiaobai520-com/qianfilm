package provider

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"qianfilm/internal/domain"
)

// 本文件移植 public/staging-core.js 中「视频提示词」需要的那一部分：
// stagingSource / stagingStatus / currentStaging / stagingAssetName / stagingPrompt。
//
// 为什么必须有它：原版镜头级提示词靠 stagingPrompt 把「第几秒到第几秒、谁在哪、
// 说了什么话」逐行写进 prompt，视频模型才可能把台词念出来。v2 早先把这一段整块
// 漏了（只拼了对白标签），结果分段视频的脚本与对白根本没进提示词 ——
// 模型看到的是一句「无对白。」，自然一句也不念。
//
// 原版还 export 了 validateStaging（写入口的强校验）。这里不搬：v2 的写入口
// （handler/staging.go）有自己的校验，提示词链路重复强校验只会在存量数据上
// 抛错并把「能生成」变成「不许生成」。

// shotAssetText 对齐 shot-assets-core.js 的 shotAssetText。
func shotAssetText(shot map[string]any) string {
	return jsonText([]any{strOf(shot["description"]), strOf(shot["dialogue"]), strOf(shot["camera"])})
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// stagingSource 对齐 stagingSource(shot)：把「会影响出场安排有效性的输入」拍成快照。
func stagingSource(shot map[string]any) string {
	var ids []string
	if raw, ok := shot["referenceAssetIds"]; ok && raw != nil {
		ids = stringSliceOf(raw)
	} else if assoc, ok := shot["assetAssociations"].(map[string]any); ok {
		ids = stringSliceOf(assoc["ids"])
	}
	sort.Strings(ids)
	if ids == nil {
		ids = []string{}
	}

	type pair struct{ k, v string }
	var sels []pair
	if m, ok := shot["appearanceSelections"].(map[string]any); ok {
		for k, v := range m {
			sels = append(sels, pair{k, strOf(v)})
		}
	}
	sort.Slice(sels, func(i, j int) bool { return sels[i].k < sels[j].k })
	pairs := make([]any, 0, len(sels))
	for _, s := range sels {
		pairs = append(pairs, []any{s.k, s.v})
	}

	return jsonText([]any{shotAssetText(shot), floatOf(shot["duration"]), ids, pairs})
}

const (
	stagingMissing = "missing"
	stagingStale   = "stale"
	stagingReady   = "ready"
)

// stagingStatus 对齐 stagingStatus(shot)。
func stagingStatus(shot map[string]any) string {
	st, ok := shot["staging"].(map[string]any)
	if !ok || st == nil {
		return stagingMissing
	}
	if strOf(st["text"]) != stagingSource(shot) {
		return stagingStale
	}
	return stagingReady
}

// currentStaging 取本镜头的出场安排。
//
// 有意偏离原版的一处：原版在 stagingStatus==='stale' 时直接 fail
// （「镜头或参考造型已修改，请更新出场安排后再生成」）。这里不 fail ——
// staging.text 是写入那一刻的快照，存量大把数据没写 text，或者 description
// 事后被润色过一个字，严格比对会把「完全能生成」判成「不许生成」。
// 时间轴与逐句对白仍然是最接近真实的安排，照它生成远好过让用户卡死。
//
// **但时间轴越界必须裁掉，这是 2026-11-14 用户反复投诉的真正根因**：
// 「参考图和视频里的人物不一样」。真实项目 40 个镜头里有 24 个的 staging
// end 超过了镜头自身 duration（例如 duration=3 的镜头写着 0–6 秒、duration=1
// 写着 3–8 秒）。原因是改镜头时长时没人按比例缩放 staging（原版
// storyboard-plan-core.js:63 会调 resizeStaging），而写入时也不校验。
// 把这些越界时间原样写进提示词，模型收到的是「这一镜 4 秒，但有个人从第 0 秒
// 演到第 6 秒、另一个人演到第 8 秒」—— 时间轴自相矛盾，模型只能自己重新
// 安排谁在哪个区间出现，于是参考图对应的人被挤掉或换成别人。
// 这里按镜头时长等比裁剪（缩到区间内，而不是丢弃），提示词就自洽了。
func currentStaging(shot map[string]any) (map[string]any, bool) {
	st, ok := shot["staging"].(map[string]any)
	if !ok || st == nil {
		return nil, false
	}
	dur := floatOf(shot["duration"])
	return resizeStagingMap(st, dur, dur), true
}

func stagingInterval(start, end, scale, duration float64) (float64, float64) {
	if scale != 1 {
		start, end = round3(start*scale), round3(end*scale)
	}
	start = math.Max(0, math.Min(duration, start))
	end = math.Max(0, math.Min(duration, end))
	if end <= start {
		end = math.Min(duration, start+0.1)
		if end == start {
			start = math.Max(0, end-0.1)
		}
	}
	return start, end
}

// Keep the route within its actor's appearance interval when either end moves.
func stagingPathTime(at, oldStart, oldEnd, start, end float64) float64 {
	if oldEnd <= oldStart || (oldStart == start && oldEnd == end) {
		return math.Max(start, math.Min(end, at))
	}
	progress := math.Max(0, math.Min(1, (at-oldStart)/(oldEnd-oldStart)))
	return math.Min(end, start+progress*(end-start))
}

func ResizeStagingDomain(st *domain.Staging, from, to float64) {
	if st == nil || from <= 0 || to <= 0 {
		return
	}
	span := from
	for _, entry := range st.Entries {
		span = math.Max(span, math.Max(entry.Start, entry.End))
	}
	for _, cue := range st.Speech {
		span = math.Max(span, math.Max(cue.Start, cue.End))
	}
	scale := to / span
	for i := range st.Entries {
		entry := &st.Entries[i]
		oldStart, oldEnd := entry.Start, entry.End
		entry.Start, entry.End = stagingInterval(oldStart, oldEnd, scale, to)
		entry.Path = retimeStagingPath(entry.Path, oldStart, oldEnd, entry.Start, entry.End)
		entry.CameraPath = retimeStagingPath(entry.CameraPath, oldStart, oldEnd, entry.Start, entry.End)
	}
	for i := range st.Speech {
		cue := &st.Speech[i]
		cue.Start, cue.End = stagingInterval(cue.Start, cue.End, scale, to)
	}
	st.Duration = to
}

func retimeStagingPath(points []domain.StagingPathPoint, oldStart, oldEnd, start, end float64) []domain.StagingPathPoint {
	var path []domain.StagingPathPoint
	for _, point := range points {
		point.Time = stagingPathTime(point.Time, oldStart, oldEnd, start, end)
		if len(path) == 0 || point.Time > path[len(path)-1].Time {
			path = append(path, point)
		}
	}
	if len(path) < 2 {
		return nil
	}
	return path
}

// resizeStagingMap also handles wire rows before the worker's JSON round trip.
// Return new rows so prompt previews never modify the project snapshot.
func resizeStagingMap(st map[string]any, from, to float64) map[string]any {
	if st == nil || from <= 0 || to <= 0 {
		return st
	}
	keys := []string{"entries", "speech"}
	span := from
	for _, key := range keys {
		for _, row := range stagingRows(st, key) {
			span = math.Max(span, math.Max(floatOf(row["start"]), floatOf(row["end"])))
		}
	}
	return retimeStagingMap(st, to/span, to)
}

func retimeStagingMap(st map[string]any, scale, duration float64) map[string]any {
	out := make(map[string]any, len(st))
	for key, value := range st {
		out[key] = value
	}
	for _, key := range []string{"entries", "speech"} {
		rows := stagingRows(st, key)
		if len(rows) == 0 {
			continue
		}
		updated := make([]any, 0, len(rows))
		for _, row := range rows {
			copyRow := make(map[string]any, len(row))
			for k, v := range row {
				copyRow[k] = v
			}
			oldStart, oldEnd := floatOf(row["start"]), floatOf(row["end"])
			start, end := stagingInterval(oldStart, oldEnd, scale, duration)
			copyRow["start"], copyRow["end"] = start, end
			for _, field := range []string{"path", "cameraPath"} {
				points := stagingRows(row, field)
				if len(points) == 0 {
					continue
				}
				path := make([]any, 0, len(points))
				previous := math.Inf(-1)
				for _, point := range points {
					at := stagingPathTime(floatOf(point["time"]), oldStart, oldEnd, start, end)
					if at > previous {
						path = append(path, map[string]any{"x": point["x"], "y": point["y"], "time": at})
						previous = at
					}
				}
				delete(copyRow, field)
				if len(path) >= 2 {
					copyRow[field] = path
				}
			}
			updated = append(updated, copyRow)
		}
		out[key] = updated
	}
	out["duration"] = duration
	return out
}

// stagingAssetName 对齐 stagingAssetName(project,shot,id)：资产名 + 造型名。
func stagingAssetName(project, shot map[string]any, id string) string {
	var asset map[string]any
	for _, a := range assetsOf(project) {
		if strOf(a["id"]) == id {
			asset = a
			break
		}
	}
	if asset == nil {
		return ""
	}
	name := strOf(asset["name"])
	lookID := ""
	if sels, ok := shot["appearanceSelections"].(map[string]any); ok {
		lookID = strOf(sels[id])
	}
	if lookID == "" {
		lookID = strOf(asset["activeAppearanceId"])
	}
	if lookID == "" {
		lookID = "initial"
	}
	for _, l := range appearancesOf(asset) {
		if strOf(l["id"]) == lookID {
			if ln := strOf(l["name"]); ln != "" {
				return name + " · " + ln
			}
			break
		}
	}
	return name
}

// stripLookLocation 摘掉造型描述尾部的「适用于 XX 场景 / 适用第 N 场…」。
//
// 造型说明是**写这一套服装/发型**时顺手写下的适用场景，它跟着角色资产生命
// 周期走，完全不看当前镜头在哪儿拍。真实数据里苏晴的「通勤便装」写着
// 「适用于苏家客厅及路边街道场景」，而这段戏其实在咖啡厅 —— 提示词里那句
// 「适用于苏家客厅」与场景参考图直接打架，模型很容易把它当成"本镜头的房间"。
//
// 线上还有两种写法，早先的正则（要求出现「场景」二字）漏掉了：
//
//	· 「适用第二场御膳房削土豆、第三至五场创业烤香蕉。」   —— 只写场次 + 地点
//	· 「适用第五场夜访不烧心厨房。」                       —— 同上
//
// 漏掉的后果和上面一样：分镜在别的场景，提示词里却挂着「御膳房」。
// 现在按「适用/用于 + 场次或场景」识别，整段摘掉，造型本身的服装/发型一字不动。
func stripLookLocation(desc string) string {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return ""
	}
	if !lookLocationRe.MatchString(desc) {
		return desc
	}
	out := lookLocationRe.ReplaceAllString(desc, "")
	// 摘完可能在句尾留下孤立的标点或空白，收一下。
	out = strings.TrimSpace(out)
	out = strings.Trim(out, "，,；;、 ")
	if strings.HasSuffix(out, "。") && strings.HasSuffix(strings.TrimSuffix(out, "。"), "，") {
		out = strings.TrimSuffix(out, "。")
		out = strings.TrimSuffix(out, "，") + "。"
	}
	return out
}

// lookLocationRe 命中跟随造型卡走的「适用场景 / 适用第 N 场」说明。
//
// 必须要求出现「场景」或「第…场」，否则会把「这套盔甲适用于近身搏斗」
// 这类真的在描述服装的话也摘掉。
var lookLocationRe = regexp.MustCompile(
	`[；;，,]?\s*(?:适用|用于)(?:于)?[^。；;]{0,40}?(?:第[一二三四五六七八九十零〇两\d]+场|场景)[^。；;]*[。；;]?`)

// sceneReferenceNames 取本段参考图里的场景资产名（不含造型后缀）。
//
// 只从 refs 取，不看 shot 的 assetIds：refs 就是**真正发给模型的那几张图**，
// 提示词里的地点约束必须与请求体一致 —— 提示词说「以咖啡厅参考图为准」、
// 请求体里却没有那张图，等于让模型照一张不存在的图。
func sceneReferenceNames(project map[string]any, refs []map[string]any) []string {
	var out []string
	for _, a := range refs {
		if strOf(a["kind"]) != "scene" {
			continue
		}
		if n := strings.TrimSpace(strOf(a["name"])); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// locationConflict 把 staging 照明文案里与场景参考图冲突的**地点词**剔掉，保留打光描述。
//
// 真实故障（2026-11-18，项目 2c6ab41c… 第二集分段5）：
// 该段参考图挂的是「咖啡厅」，staging 却写着
// 「客厅昏黄灯光，门口透进冷光」—— 这是第一集「苏家客厅」那套灯光的残影。
// 提示词里「客厅」紧跟在逐秒时间轴后面，位置比「参考图2是咖啡厅」更靠后、
// 也更像"本镜头现场说明"，模型优先照它，把背景画成了室内房间。
//
// 处理口径：**只摘掉地点名词，不动打光本身**。
// 「客厅昏黄灯光，门口透进冷光」→「昏黄灯光，门口透进冷光」。
// 为什么不是整句丢掉：昏黄/冷光/侧光这些正是布光信息，丢了画面就没有光比；
// 而地点已经由场景参考图 + 前置场景锚定负责，文字再说一遍只会打架。
//
// 只在「本段确实挂了场景参考图」时生效：没有场景图时文字就是唯一依据，
// 那时地点词必须留着，否则模型不知道人在哪。
func locationConflict(lighting string, sceneNames []string) string {
	lighting = strings.TrimSpace(lighting)
	if lighting == "" || len(sceneNames) == 0 {
		return lighting
	}
	// 本段已经明确出现的地点词：保留（那是正确的）。
	known := false
	for _, n := range sceneNames {
		if strings.Contains(lighting, n) {
			known = true
			break
		}
	}
	if known {
		return lighting
	}
	// 逐个场景资产名做冲突判定：场景名（苏家客厅 / 医院病房 / 咖啡厅）与
	// staging 里的地点词只要能构成包含关系，就说明是同一个地方，不算冲突。
	//
	// 注意：这里**不能**把场景名截成单字后缀（"咖啡厅"→"厅"）再比对 ——
	// "厅" 是"客厅""大厅""病房"的公共字，截短之后"客厅"会被误判成
	// "与咖啡厅匹配"，整条摘词逻辑就静默失效（本次修复的第一版就是这个错）。
	var strip []string
	for _, n := range sceneNames {
		strip = append(strip, n)
	}
	// 常见误串地点：都是"室内空间"类名词。列成白名单而不是泛匹配，
	// 避免把「街道」「车内」这种正常词误伤。
	rooms := []string{"客厅", "卧室", "病房", "办公室", "厨房", "书房", "餐厅", "大堂", "走廊", "阳台"}
	// 先按逗号切子句，剔除含冲突地点词的子句，再把剩下的拼回去。
	subs := splitByComma(lighting)
	kept := make([]string, 0, len(subs))
	for _, sub := range subs {
		if containsAnyRoom(sub, strip, rooms) {
			// 子句里还有打光信息时只摘地点词，不整句丢。
			if cleaned := stripRoomWords(sub, strip, rooms); cleaned != "" {
				kept = append(kept, cleaned)
			}
			continue
		}
		kept = append(kept, sub)
	}
	out := strings.Join(kept, "，")
	// 全被摘空时退回原值：宁可留着地点词让前置场景锚定去压，
	// 也不能给模型一个空的「灯光：」。
	if strings.TrimSpace(out) == "" {
		return lighting
	}
	return out
}

// containsAnyRoom 判断子句里是否出现了与本段场景不符的地点词。
func containsAnyRoom(s string, sceneStems, rooms []string) bool {
	for _, r := range rooms {
		if !strings.Contains(s, r) {
			continue
		}
		// 该地点词与本段某个场景名互相包含（"病房" vs "医院病房"）→ 是同一个地方。
		match := false
		for _, st := range sceneStems {
			if strings.Contains(st, r) {
				match = true
				break
			}
		}
		if !match {
			return true
		}
	}
	return false
}

// stripRoomWords 从子句里摘掉冲突地点词，保留其余打光信息。
func stripRoomWords(s string, sceneStems, rooms []string) string {
	for _, r := range rooms {
		if !strings.Contains(s, r) {
			continue
		}
		match := false
		for _, st := range sceneStems {
			if strings.Contains(st, r) {
				match = true
				break
			}
		}
		if !match {
			s = strings.ReplaceAll(s, r, "")
		}
	}
	return strings.TrimSpace(s)
}

// sceneLine 产出「场景：」独立行，对齐用户截图里那种「时间 / 场景 / 画面 / 声音」
// 四段式分镜写法。
//
// 为什么必须单列一行：以前地点只出现在「灯光：客厅昏黄灯光」这种词组里，模型
// 不会把它读成「这个镜头在哪儿」。2026-11-18 的真实故障（项目 2c6ab41c… 第二集
// 分段5）就是参考图挂的是咖啡厅、背景却画成了室内房间 —— 地点信息必须有独立、
// 显式、带参考图编号的一行，模型才肯把它当硬约束。
//
// 两种来源：
//  1. 本段挂了场景参考图 → 「场景：咖啡厅（照参考图3）。」编号与请求体一致；
//  2. 没挂场景参考图 → 从镜头描述里认出地点（病床/病房/医院…），
//     写成「场景：病房（按文字设定，本段无场景参考图）。」
//     认不出来就**不输出这一行**：宁可让模型按参考图与剧情感知，
//     也不能瞎猜一个地点写进提示词（瞎猜的代价就是画错房间）。
func sceneLine(project, shot, staging map[string]any, refs []map[string]any) string {
	var matched []string
	var names []string
	var cameraNames []string
	ids := resolvedAssetIDs(project, shot)
	for i, a := range refs {
		if strOf(a["kind"]) != "scene" || boolOf(a["sceneCell"]) {
			continue
		}
		n := strings.TrimSpace(strOf(a["name"]))
		if n == "" {
			continue
		}
		line := n + "（照参考图" + itoaStr(i+1) + "）"
		if boolOf(a["stagingCameraScene"]) {
			cameraNames = append(cameraNames, line)
			continue
		}
		names = append(names, line)
		if containsStr(ids, strOf(a["id"])) {
			matched = append(matched, line)
		}
	}
	if len(matched) > 0 && (len(cameraNames) > 0 || len(matched) < len(names)) {
		return "场景：" + strings.Join(matched, "、") + "；本子镜头保持该场景的空间和陈设。"
	}
	if len(names) == 0 {
		names = cameraNames
	}
	if len(names) > 0 {
		// 场景参考图是最高优先级依据，地点词与灯光里残留别的地点无关。
		return "场景：" + strings.Join(names, "、") + "；本段所有子镜头都在这个地点，不换场。"
	}
	place := scenePlaceFromText(strOf(shot["description"]) + " " + strOf(shot["dialogue"]))
	if place == "" {
		return ""
	}
	return "场景：" + place + "（按本子镜头剧情设定，本段无场景参考图，请按此地点构建空间，不要换成别的房间）。"
}

// scenePlaceFromText 从叙事文本里认地点。
//
// 只认**明确写出来的地点/标志物**，不做推理：写「病床边」就算病房，
// 只写「他抬头看她」就不猜地点（宁可留空让参考图说话）。
func scenePlaceFromText(text string) string {
	for _, cue := range scenePlaceCues {
		for _, w := range cue.words {
			if strings.Contains(text, w) {
				return cue.place
			}
		}
	}
	return ""
}

type scenePlaceCue struct {
	place string
	words []string
}

// scenePlaceCues 地点词表：键是写进提示词的地点名，值是叙事里可能出现的标志物。
// 按「先具体后宽泛」排列 —— 命中「病床」比命中「医院」更贴本镜头。
var scenePlaceCues = []scenePlaceCue{
	{"医院病房", []string{"病床", "病房", "输液", "住院部", "护士站"}},
	{"咖啡厅", []string{"咖啡厅", "咖啡馆", "吧台", "卡座", "咖啡杯"}},
	{"客厅", []string{"客厅", "沙发", "茶几"}},
	{"卧室", []string{"卧室", "双人床", "床头柜"}},
	{"办公室", []string{"办公室", "办公桌", "工位", "文件柜"}},
	{"餐厅", []string{"餐厅", "餐桌", "包厢"}},
	{"走廊", []string{"走廊", "过道"}},
	{"街道", []string{"街道", "路边", "巷", "马路"}},
	{"车内", []string{"车内", "副驾", "后座", "车厢"}},
}

// tidyPunct 折叠重复的同类标点。
//
// 剧本里的 description / dialogue 常常自带句号，提示词再补一个就成了
// 「…离开的方向。。」「…那可太好了。。」。这不只是难看：视频模型逐字读
// 台词时，重复标点会让它把停顿读成结巴或吞掉半句。
//
// 只折叠「同类标点连写」，**不动句尾** —— 台词原文的标点是用户的稿子，
// 去掉就等于改了台词（「这枚铜钱不简单。」不能变成「这枚铜钱不简单」）。
// 句尾补不补由 termPunct 决定。
func tidyPunct(s string) string {
	s = strings.TrimSpace(s)
	for {
		prev := s
		// 只折叠「同一类标点连写」，不跨类合并 —— ？！、！？ 是两种语气
		// 叠用，属于用户写法，必须原样留着。
		//
		// 省略号**不在此列**：中文省略号本身就是「……」（两个 …），
		// 折叠它等于把标准写法改坏。
		for _, ch := range []string{"。", "，", "；", "：", "、", "？", "！"} {
			s = strings.ReplaceAll(s, ch+ch, ch)
		}
		if s == prev {
			return s
		}
	}
}

// termPunct 保证句尾只有一个终止标点：已带就不再补。
func termPunct(s string) string {
	s = tidyPunct(s)
	if s == "" {
		return ""
	}
	r := []rune(s)
	if strings.ContainsRune("。；;！？!?…", r[len(r)-1]) {
		return s
	}
	return s + "。"
}

func stagingShots(target map[string]any) []map[string]any {
	segs, _ := target["segmentShots"].([]any)
	shots := make([]map[string]any, 0, len(segs))
	for _, raw := range segs {
		if shot, ok := raw.(map[string]any); ok {
			shots = append(shots, shot)
		}
	}
	if len(shots) == 0 {
		return []map[string]any{target}
	}
	return shots
}

func stagingRefIndexes(refs []map[string]any) map[string]int {
	indexes := make(map[string]int, len(refs))
	for i, a := range refs {
		indexes[strOf(a["id"])] = i
	}
	return indexes
}

func stagingRefLabel(project, shot map[string]any, id string, indexes map[string]int, frameRef bool) string {
	name := stagingAssetName(project, shot, id)
	if name == "" {
		return ""
	}
	if i, ok := indexes[id]; ok {
		return name + "（参考图" + itoaStr(i+1) + "）"
	}
	if frameRef {
		return name + "（首帧）"
	}
	return name + "（文字设定）"
}

func stagingEntryLine(offset float64, label string, row map[string]any, route string, sketchOverride bool) string {
	action := strOf(row["action"])
	if sketchOverride {
		action = sketchActionText(action)
	}
	line := fmt.Sprintf("%s–%s秒，%s，位置：%s；动作/用途：%s",
		trimFloat(round3(offset+floatOf(row["start"]))),
		trimFloat(round3(offset+floatOf(row["end"]))),
		normalizeProfileKeys(label),
		normalizeProfileKeys(stagingPositionForShot(row)),
		normalizeProfileKeys(action))
	if route != "" {
		line += "；" + route
	}
	if sketchOverride {
		if note := strings.TrimSpace(strOf(row["placementNote"])); note != "" {
			line += "；站位说明：" + note
		}
	}
	return line + "。"
}

// stagingPathInstruction serializes hand-drawn keyframes into explicit model instructions.
// Time is relative to the shot and offset converts it to the containing segment timeline.
const StagingRoutePrefix = "走位路线（按时间顺序连续移动，不要瞬间换位）："

const blockingMapPromptPrefix = "俯视调度图："

func blockingMapPromptLine(refs []map[string]any, shotIndex int) string {
	for i, ref := range refs {
		if !boolOf(ref["blockingMap"]) || intOf(ref["blockingShot"]) != shotIndex {
			continue
		}
		return blockingMapPromptPrefix + "参考图" + itoaStr(i+1) + "只用于确认本子镜头人物的起点、终点和行进路线，视角仍以场景参考图和分镜机位为准，不要采用俯视视角；成片不出现这张图里的网格、箭头、文字或标记。人物移动时镜头固定：不要漂移、不要缩放、不要换机位，人物比例保持不变，不要瞬移。"
	}
	return ""
}

func stagingHasMovement(shots []map[string]any) bool {
	for _, shot := range shots {
		staging, _ := currentStaging(shot)
		for _, entry := range stagingRows(staging, "entries") {
			if len(stagingRows(entry, "path")) >= 2 || len(stagingRows(entry, "cameraPath")) >= 2 {
				return true
			}
		}
	}
	return false
}

func stagingPathInstruction(offset float64, row map[string]any, imageCoordinates bool) string {
	path, _ := row["path"].([]any)
	if len(path) < 2 {
		return ""
	}
	points := make([]string, 0, len(path))
	var firstX, firstY, lastX, lastY float64
	for index, raw := range path {
		point, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		x, y := floatOf(point["x"]), floatOf(point["y"])
		at := round3(offset + floatOf(point["time"]))
		if index == 0 {
			firstX, firstY = x, y
		}
		lastX, lastY = x, y
		if imageCoordinates {
			switch {
			case index == 0:
				points = append(points, fmt.Sprintf("%s秒从画面从左%.1f%%、从上%.1f%%的起点出发", trimFloat(at), x, y))
			case index == len(path)-1:
				points = append(points, fmt.Sprintf("%s秒到画面从左%.1f%%、从上%.1f%%的终点", trimFloat(at), x, y))
			default:
				points = append(points, fmt.Sprintf("%s秒到画面从左%.1f%%、从上%.1f%%", trimFloat(at), x, y))
			}
			continue
		}
		horizontal := "画面中央"
		if x < 33 {
			horizontal = "画面左侧"
		} else if x > 67 {
			horizontal = "画面右侧"
		}
		depth := "中景"
		if y < 33 {
			depth = "后景"
		} else if y > 67 {
			depth = "前景"
		}
		points = append(points, fmt.Sprintf("%s秒到%s%s（横向%.1f%%、距机位前沿%.1f%%）",
			trimFloat(at), horizontal, depth, x, 100-y))
	}
	if len(points) < 2 {
		return ""
	}
	route := StagingRoutePrefix + strings.Join(points, "，然后")
	if imageCoordinates {
		route += fmt.Sprintf("。人物从画面从左%.1f%%、从上%.1f%%的位置，沿连线连续走到从左%.1f%%、从上%.1f%%的位置；不要瞬移、不要漂移。移动时镜头固定：不要缩放、不要换机位，人物比例保持不变。", firstX, firstY, lastX, lastY)
	} else {
		route += "。人物沿路线连续移动，不要瞬间换位。"
	}
	return route
}

// stagingPrompt 生成逐秒时间轴、出场及对白。
func stagingPrompt(project, target map[string]any, refs []map[string]any, frameAssets map[string]bool, details func(map[string]any) string) string {
	shots := stagingShots(target)
	refIdx := stagingRefIndexes(refs)
	// 本段场景资产名（咖啡厅 / 医院病房 / 苏家客厅…）。用来挡住 staging 里
	// 从别的集串过来的地点词 —— 见 locationConflict 的注释。
	sceneNames := sceneReferenceNames(project, refs)

	offset := 0.0
	anyFused := false
	lines := make([]string, 0, len(shots)*4)
	for index, shot := range shots {
		from := offset
		offset = round3(offset + floatOf(shot["duration"]))
		staging, staged := currentStaging(shot)
		name := func(id string) string {
			return stagingRefLabel(project, shot, id, refIdx, frameAssets[id])
		}

		fused := stagingFusionPromptLine(shot, refs)
		cameraLine := stagingCameraPromptLine(shot, refs)
		cameraAnchored := cameraLine != ""
		sketchOverride := fused != "" || cameraAnchored
		camera := strOf(shot["camera"])
		if cameraAnchored && stagingCameraHasMovement(shot) {
			camera = stagingLockedCameraDirection
		} else if sketchOverride {
			camera = sketchCameraText(camera)
		}
		lines = append(lines, fmt.Sprintf("子镜头%d，片段内%s–%s秒，景别与运镜：%s。",
			index+1, trimFloat(from), trimFloat(offset), camera))
		selectedScene, hasFootings := sceneCellLine(project, shot, refs, from)
		if !staged && selectedScene != "" {
			lines = append(lines, selectedScene)
		}
		if diagram := blockingMapPromptLine(refs, index+1); diagram != "" {
			lines = append(lines, diagram)
		}
		if fused != "" {
			anyFused = true
			lines = append(lines, fused)
		}
		if cameraLine != "" {
			anyFused = true
			lines = append(lines, cameraLine)
		}

		if staged {
			if v := strOf(staging["timeOfDay"]); v != "" {
				lines = append(lines, "剧情时段："+v+"。")
			}
			// 场景行：用户截图里那种"时间 / 场景 / 画面 / 声音"四段式写法，
			// 场景是独立一行、并且点名它对应哪张参考图。
			//
			// 原来的写法里地点只出现在「灯光：客厅昏黄灯光」这种词组中间，
			// 模型不一定把它读成"这是在哪儿"。真实故障（2026-11-18 分段5）
			// 就是背景画成了房间而不是参考图的咖啡厅。
			// 现在把场景单列一行，并写清「照参考图N」—— 与前置的场景锚定互相印证。
			if selectedScene == "" {
				selectedScene = sceneLine(project, shot, staging, refs)
			}
			if selectedScene != "" {
				lines = append(lines, selectedScene)
			}
			if v := strOf(staging["lighting"]); v != "" {
				lines = append(lines, "灯光："+locationConflict(v, sceneNames)+"。")
			}
			for _, e := range stagingRows(staging, "entries") {
				if label := name(strOf(e["assetId"])); label != "" {
					route := stagingPathForShot(from, e, hasFootings, fused != "", cameraAnchored)
					lines = append(lines, stagingEntryLine(from, label, e, route, sketchOverride))
				}
			}
			// 台词以 shot.dialogue 为准：staging.speech 只是「出场安排生成那一刻」的快照，
			// 用户改完对白它不会自动更新。以前直接念 staging.speech，结果
			// 「林默（内心旁白）：我变成熊了？！真的假的啊」只念出了前半句。
			// speechCuesForShot 会比对当前对白，一致才用 staging 的时间轴，
			// 不一致就按新对白逐句重建（时间按字数铺满本镜）。
			speech := speechCuesForShot(project, shot, stagedSpeechCues(stagingRows(staging, "speech")), round3(offset-from))
			// 台词一律保留：模型要靠它演出口型。绑了音色的角色只是嗓子被后期替换。
			for _, cue := range speech {
				// 旁白 / 画外音写成括注：说话人本身可能就叫「旁白」，
				// 再用「旁白、不要求人物入镜」当后缀会拼成「旁白旁白、…」这种句子。
				mode := map[string]string{
					"onscreen":  "画内说话",
					"offscreen": "（画外音，只出声、不要求入镜）",
					"narration": "（画外音，不要求入镜）",
				}[cue.Mode]
				if mode == "" {
					mode = "画内说话"
				}
				// 说话人写法：有 speakerId 时用「造型化资产名」一次说清（林越 · 初始造型），
				// 不要重复成「林越（林越 · 初始造型（文字设定））」—— 原版的
				// `${cue.speaker}（${name(cue.speakerId)}）` 在同一角色时会自套娃，
				// 模型容易被这层括号绕晕，反倒不肯把台词分给正确的人。
				speaker := cue.Speaker
				if id := cue.SpeakerID; id != "" {
					if assetName := stagingAssetName(project, shot, id); assetName != "" {
						speaker = assetName
					}
					if n, hasRef := refIdx[id]; hasRef {
						speaker += fmt.Sprintf("（参考图%d）", n+1)
					} else if frameAssets[id] {
						speaker += "（首帧）"
					} else {
						speaker += "（文字设定）"
					}
				}
				// 说话人带上口音括注：只写一行「口音与发音」时，模型常常把它
				// 当成人物背景而仍用标准普通话念；落到每一句台词旁边才真正生效。
				if acc := assetAccentByID(project, cue.SpeakerID); acc != "" {
					speaker += "（" + accentShort(acc) + "）"
				}
				lines = append(lines, fmt.Sprintf("%s–%s秒，%s%s：“%s”",
					trimFloat(round3(from+cue.Start)),
					trimFloat(round3(from+cue.End)),
					normalizeProfileKeys(speaker), mode, termPunct(cue.Text)))
			}
			if len(speech) == 0 {
				lines = append(lines, "该子镜头无对白。")
			} else if hint := speechCompletionHint(speech, round3(offset-from)); hint != "" {
				lines = append(lines, hint)
			}
		} else {
			ids := resolvedAssetIDs(project, shot)
			names := make([]string, 0, len(ids))
			for _, id := range ids {
				if label := name(id); label != "" {
					names = append(names, label)
				}
			}
			joined := strings.Join(names, "、")
			if joined == "" {
				joined = "按画面描述，不额外加入资产"
			}
			lines = append(lines, "本子镜头出场资产："+joined+"。")
			lines = append(lines, "旧镜头尚无细化的资产出场安排，以该子镜头画面与对白描述为准。")
		}

		// 时间轴末尾的「画面」也是叙事原文，同样要把「中年男子」这类年龄锚点换掉。
		// 这一行的权重不低：它紧跟在逐秒动作之后，模型容易把它当人物出场说明。
		hasCharRef := false
		for _, a := range refs {
			if strOf(a["kind"]) == "character" {
				hasCharRef = true
				break
			}
		}
		narrative := narrativeAppearanceFree(strOf(shot["description"]), hasCharRef)
		if sketchOverride {
			narrative = sketchNarrative(narrative, firstStagedEntry(staging, cameraAnchored), cameraAnchored)
		}
		desc := "画面：" + narrative
		if d := strOf(shot["dialogue"]); d != "" && !staged {
			desc += "；对白：" + d
		}
		lines = append(lines, termPunct(desc))

		if details != nil {
			if extra := details(shot); extra != "" {
				lines = append(lines, extra)
			}
		}
	}

	head := "以下秒数均从本次视频分段0秒开始，独立于整片播放位置。每项资产只在安排的区间入镜，其他时段不得因其参考图被附上而提前出现。" +
		"画面内不得出现任何文字、字幕条、对话框、水印或文字排版；台词只用声音（或画内人物开口）表现，不要渲染成画面上的文字。"
	head += "按各子镜头的景别和运镜拍摄，人物和道具站位以逐秒位置安排为准。"
	if anyFused {
		head = stagingFusionPriority + head
	}
	if stagingHasMovement(shots) {
		head += "人物走位期间镜头固定：不要漂移、不要缩放、不要换机位；人物按画面百分比坐标连续移动，身材比例不变，不要瞬移。"
	}
	return strings.Join(append([]string{head}, lines...), "\n")
}

// hasAnyCharacter 本段参考图里有没有角色（没有角色就不必约束人脸）。
func hasAnyCharacter(refs []map[string]any) bool {
	for _, a := range refs {
		if strOf(a["kind"]) == "character" {
			return true
		}
	}
	return false
}
