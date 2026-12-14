package provider

import (
	"strings"
	"unicode"
)

// 本文件解决「同一角色在同一场戏里衣服/发型乱变」的根因：
//
// 分镜模型给每个镜头选的 look 经常是角色的第一套造型（initial），
// 而角色后面新增的造型说明里已经写好了「适用于咖啡馆上午相亲场次」这类
// 场次/地点线索。模型没有稳定地按这些线索选，导致：
//   - 咖啡馆戏里林晚穿的是「退婚当日装」；
//   - 同一分段里不同镜头选到不同造型，段内参考图合并时又只取第一镜的；
//   - 文字里是 A 套衣服、参考图是 B 套，模型到底跟哪套都不对。
//
// 这里做一个确定性的兜底：从镜头画面 + staging 的时段/灯光里匹配造型说明的
// 「适用于/适合……」短语，必要时纠正模型的选择。只处理自动镜头；用户手动
// 选过参考资产（referenceAssetIds 非 null）时完全尊重用户。

// lookCueText 取造型说明里「适用于/适合」后面的场次短语。
// 没有这个标记时退回整段说明（很多老数据只有服装描述，没有场次）。
func lookCueText(desc string) string {
	desc = strings.TrimSpace(desc)
	for _, marker := range []string{"适用于", "适合"} {
		if i := strings.Index(desc, marker); i >= 0 {
			cue := desc[i+len(marker):]
			// 「适用于咖啡馆上午相亲场次,图片16：9」——图片参数不是场次信息。
			if j := strings.Index(cue, "图片"); j >= 0 {
				cue = cue[:j]
			}
			return strings.TrimSpace(cue)
		}
	}
	return desc
}

// normalizeLookText 去掉空白和标点，只保留可比较的字符（按 rune）。
func normalizeLookText(s string) []rune {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '，', '。', '；', ';', '、', ',', '：', ':', '（', '）', '(', ')',
			'【', '】', '[', ']', '“', '”', '"', '\'', '·', '-', '—', '…', '/', '\\':
			continue
		}
		b.WriteRune(r)
	}
	return []rune(b.String())
}

// longestCommonSubstringLen 求最长公共子串长度（按 rune，O(n*m)）。
// 造型说明只有几十字、镜头上下文一两百字，这个开销可以忽略。
func longestCommonSubstringLen(a, b []rune) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	prev := make([]int, len(b)+1)
	best := 0
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > best {
					best = cur[j]
				}
			}
		}
		prev = cur
	}
	return best
}

// lookCueScore 造型场次短语与镜头上下文的匹配分。
// 用最长公共子串的平方：命中「咖啡馆」比命中「上午」更有区分度，
// 而只命中「场次」这种泛词时上下文里通常也不会出现。
func lookCueScore(desc, context string) int {
	cue := normalizeLookText(lookCueText(desc))
	ctx := normalizeLookText(context)
	if len(cue) < 2 || len(ctx) < 2 {
		return 0
	}
	n := longestCommonSubstringLen(cue, ctx)
	if n < 2 {
		return 0
	}
	return n * n
}

// shotLookContext 取用于造型匹配的镜头上下文。
// 地点经常只写在 staging.lighting 里（「咖啡馆自然窗光」），
// 而 description 只有动作；只看 description 会系统性漏掉换装点。
func shotLookContext(shot map[string]any) string {
	if shot == nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(strOf(shot["description"]))
	appendStaging := func(st map[string]any) {
		if st == nil {
			return
		}
		sb.WriteString("\n")
		sb.WriteString(strOf(st["timeOfDay"]))
		sb.WriteString(" ")
		sb.WriteString(strOf(st["lighting"]))
	}
	if st, ok := shot["staging"].(map[string]any); ok {
		appendStaging(st)
	}
	if segs, ok := shot["segmentShots"].([]any); ok {
		for _, raw := range segs {
			sm, _ := raw.(map[string]any)
			if sm == nil {
				continue
			}
			sb.WriteString("\n")
			sb.WriteString(strOf(sm["description"]))
			if st, ok := sm["staging"].(map[string]any); ok {
				appendStaging(st)
			}
		}
	}
	return sb.String()
}

func lookHasImage(look map[string]any) bool {
	return strings.TrimSpace(strOf(look["image"])) != ""
}

func lookAssetByID(project map[string]any, assetID string) map[string]any {
	for _, a := range assetsOf(project) {
		if strOf(a["id"]) == assetID {
			return a
		}
	}
	return nil
}

// BestLookForShot 按镜头画面/时段/灯光给角色挑最匹配的一套造型。
// 返回空串表示没有可判断的造型；调用方应回落到 shotLookFallback / activeAppearance。
func BestLookForShot(project, shot map[string]any, assetID string) string {
	asset := lookAssetByID(project, assetID)
	if asset == nil || strOf(asset["kind"]) != "character" {
		return ""
	}
	looks := appearancesOf(asset)
	if len(looks) == 0 {
		return ""
	}
	current := ""
	if sels, ok := shot["appearanceSelections"].(map[string]any); ok {
		current = strOf(sels[assetID])
	}
	ctx := shotLookContext(shot)
	bestID := ""
	bestScore := 0
	currentScore := 0
	for _, l := range looks {
		id := strOf(l["id"])
		if id == "" {
			continue
		}
		// 没有图的造型不能当参考图用：自动选择时跳过，除非它就是用户/模型
		// 当前选中的那套。否则 BestLook 会把「躲债便装」这种还没出图的造型
		// 选进来，selectedReferences 又因为 image 为空把它丢掉，成片里这个
		// 角色一张参考图都没有 —— 用户看到的就是「脸和衣服都锁不住」。
		hasImage := lookHasImage(l)
		if !hasImage && id != current {
			continue
		}
		score := lookCueScore(strOf(l["description"]), ctx)
		if !hasImage {
			score = 0
		}
		if id == current {
			currentScore = score
		}
		if score > bestScore {
			bestScore = score
			bestID = id
		}
	}
	if bestScore == 0 {
		return current
	}
	// 当前造型本身也有明确场次匹配、且不弱于最佳的一半时保持模型/用户的选择。
	// 这条避免「两个造型都写了同一场次」时来回改。
	if current != "" && currentScore*2 >= bestScore {
		return current
	}
	return bestID
}

// BestLookForShots 给同一分段里的一个角色选一套统一造型。
// 段内每个镜头都参与打分，避免「第 1 镜便装、第 3 镜礼服」造成同一段视频里
// 衣服跳变；没有场次线索时沿用段内出现最多的模型选择。
func BestLookForShots(project map[string]any, shots []map[string]any, assetID string) string {
	asset := lookAssetByID(project, assetID)
	if asset == nil || strOf(asset["kind"]) != "character" {
		return ""
	}
	looks := appearancesOf(asset)
	if len(looks) == 0 {
		return ""
	}
	totals := map[string]int{}
	votes := map[string]int{}
	order := make([]string, 0, len(looks))
	imageByID := map[string]bool{}
	for _, l := range looks {
		if id := strOf(l["id"]); id != "" {
			order = append(order, id)
			imageByID[id] = lookHasImage(l)
		}
	}
	for _, shot := range shots {
		ctx := shotLookContext(shot)
		for _, l := range looks {
			id := strOf(l["id"])
			if id != "" && imageByID[id] {
				totals[id] += lookCueScore(strOf(l["description"]), ctx)
			}
		}
		if sels, ok := shot["appearanceSelections"].(map[string]any); ok {
			if id := strOf(sels[assetID]); id != "" && imageByID[id] {
				votes[id]++
			}
		}
	}
	bestID := ""
	bestScore := 0
	for _, id := range order {
		if totals[id] > bestScore {
			bestScore = totals[id]
			bestID = id
		}
	}
	if bestScore > 0 {
		return bestID
	}
	bestVote := 0
	for _, id := range order {
		if votes[id] > bestVote {
			bestVote = votes[id]
			bestID = id
		}
	}
	if bestVote > 0 {
		return bestID
	}
	return ""
}

// EffectiveLookID 单个镜头的有效造型解析：
//   - 手动选择（referenceAssetIds 非 null）以用户选择为准；
//   - 自动镜头按场次匹配；当前造型也有明确匹配时保持不动；
//   - 没有场次线索时沿用邻近镜头造型，最后才回落到角色当前造型。
func EffectiveLookID(project, shot map[string]any, assetID string) string {
	lookID := ""
	if sels, ok := shot["appearanceSelections"].(map[string]any); ok {
		lookID = strOf(sels[assetID])
	}
	if refs, ok := shot["referenceAssetIds"]; ok && refs != nil && lookID != "" {
		// 手动选过参考资产且明确选了造型：完全尊重用户。
		// 但补充人物可能没有造型选择（lookID 为空），继续走下面的兜底，
		// 否则会退回角色卡的 activeAppearance，跨集会穿错衣服。
		return lookID
	}
	if lookID == "" {
		lookID = shotLookFallback(project, shot, assetID)
	}
	if best := BestLookForShot(project, shot, assetID); best != "" {
		lookID = best
	}
	return lookID
}
