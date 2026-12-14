package provider

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

type videoPromptHeading struct {
	number int
	line   int
}

// 有编号的资产说明只处理模板行，用户另写的镜头正文和对白保留。
var videoRefLineRe = regexp.MustCompile(`^参考图\s*(\d+)\s*是\s*([^：:]+)[：:]`)

// Refresh template declarations when a saved prompt was edited before a camera
// crop changed. Explicit references written by the user still get validated.
func refreshSceneReferenceLines(refs []map[string]any, text string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	// A blocking-map reference can be inserted before the second scene, and a
	// changed camera crop also changes the cell name. Rebind the template scene
	// declarations by their order instead of trusting the old number or name.
	var scenes []int
	for i, ref := range refs {
		if boolOf(ref["sceneCell"]) {
			scenes = append(scenes, i)
		}
	}
	nextScene := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		match := videoRefLineRe.FindStringSubmatchIndex(line)
		if match != nil {
			switch line[match[1]:] {
			case stagingFusionReferenceDescription, stagingCameraReferenceDescription:
				// The subshot line below is rebound to the current media.
				continue
			case sceneCellReferenceDescription, sceneFootingReferenceDescription, legacyFootingReferenceDescription:
				if nextScene < len(scenes) {
					index := scenes[nextScene]
					nextScene++
					kept = append(kept, videoRefLine(index+1, refs[index]))
				}
				continue
			}
		}
		kept = append(kept, raw)
	}
	return strings.Join(kept, "\n")
}

func videoPromptHeadings(lines []string) []videoPromptHeading {
	var headings []videoPromptHeading
	for i, line := range lines {
		if match := promptSubShotRe.FindStringSubmatch(line); match != nil {
			number, _ := strconv.Atoi(match[1])
			headings = append(headings, videoPromptHeading{number, i})
		}
	}
	return headings
}

func firstFrameAssetIDs(project, shot map[string]any) map[string]bool {
	if !videoUsesFirstFrame(shotVideoMode(shot), shot) || strOf(shot["image"]) == "" {
		return nil
	}
	first := stagingShots(shot)[0]
	staging, _ := currentStaging(first)
	pictured := map[string]bool{}
	entries := stagingRows(staging, "entries")
	for _, entry := range entries {
		if floatOf(entry["start"]) <= 0 {
			pictured[strOf(entry["assetId"])] = true
		}
	}
	if len(entries) == 0 {
		for _, id := range resolvedAssetIDs(project, first) {
			pictured[id] = true
		}
	}
	return pictured
}

// compactSavedVideoPrompt updates the asset sections of prompts saved with the old template.
// The original draft stays in the project, and its shot descriptions and dialogue are kept.
func compactSavedVideoPrompt(project, shot map[string]any, refs []map[string]any, text string) string {
	pictured := map[string]bool{}
	for _, ref := range refs {
		pictured[strOf(ref["name"])] = true
	}
	frameAssets := firstFrameAssetIDs(project, shot)
	assetNames := map[string]bool{}
	for _, asset := range assetsOf(project) {
		name := strOf(asset["name"])
		assetNames[name] = true
		if frameAssets[strOf(asset["id"])] {
			pictured[name] = true
		}
	}
	if len(pictured) == 0 {
		return text
	}

	var out []string
	identityPrefix := ""
	inIdentity, skipProfile := false, false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "以下秒数均从本次视频分段0秒开始") {
			// 旧模板强制固定正面镜头，和子镜头各自的景别、运镜冲突。
			raw = strings.TrimSuffix(raw, "表情自然柔和，不得大幅摆头或夸张表情；机位固定不动（不推拉、不摇移、不切换、不改变景别与构图），人物保持上半身正面构图。")
			line = strings.TrimSpace(raw)
		}
		if match := videoRefLineRe.FindStringSubmatch(line); match != nil {
			n, _ := strconv.Atoi(match[1])
			if n > 0 && n <= len(refs) && strings.TrimSpace(match[2]) == strOf(refs[n-1]["name"]) {
				out = append(out, videoRefLine(n, refs[n-1]))
				inIdentity, skipProfile = false, true
				continue
			}
		}
		for _, prefix := range []string{"资产身份设定（仅供安排的时间区间使用，不代表全程出场）：", "本镜头资产设定：", "角色与场景设定（文字）："} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				identityPrefix, line = prefix, rest
				inIdentity, skipProfile = true, false
				break
			}
		}
		if skipProfile && (strings.HasPrefix(line, "设定期：") || strings.HasPrefix(line, "造型「")) {
			continue
		}
		skipProfile = false
		if inIdentity {
			name, _, hasColon := strings.Cut(line, "：")
			name = strings.TrimSpace(strings.SplitN(name, "（参考图", 2)[0])
			if hasColon && pictured[name] {
				skipProfile = true
				continue
			}
			if hasColon && assetNames[name] {
				out = append(out, identityPrefix+line)
				identityPrefix = ""
				continue
			}
			identityPrefix = ""
			inIdentity = false
		}
		out = append(out, raw)
	}
	return strings.Join(out, "\n")
}

var promptPositionRow = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?)\s*[–\-~—]\s*(\d+(?:\.\d+)?)\s*秒[，,]\s*(.+?)[，,]\s*位置[：:]\s*([^；;]*)(?:[；;]|$)`)
var promptTimedRow = regexp.MustCompile(`^\s*(\d+(?:\.\d+)?)\s*[–\-~—]\s*(\d+(?:\.\d+)?)\s*秒[，,]`)
var promptShotInterval = regexp.MustCompile(`(?:片段|分段)内\s*(\d+(?:\.\d+)?)\s*[–\-~—]\s*(\d+(?:\.\d+)?)\s*秒`)
var promptRouteTime = regexp.MustCompile(`\d+(?:\.\d+)?秒到`)
var promptSketchHeading = regexp.MustCompile(`^站位调整（子镜头(\d+)，以此站位为准）：$`)

func isScenePlacementLine(raw string) bool {
	line := strings.TrimSpace(raw)
	return strings.HasPrefix(line, footingCaptionPrefix) ||
		strings.HasPrefix(line, blockingMapPromptPrefix) ||
		strings.HasPrefix(line, stagingFusionPromptPrefix) ||
		strings.HasPrefix(line, stagingCameraPromptPrefix) ||
		(strings.HasPrefix(line, "场景：") && strings.Contains(line, sceneCellPromptAnchor))
}

func promptNumber(text string, start, end int) float64 {
	n, _ := strconv.ParseFloat(text[start:end], 64)
	return n
}

// Fit the structured time rows in an older saved prompt while keeping its prose.
func fitSavedShotTimeline(lines []string, heading []string, from, to float64) bool {
	duration := round3(to - from)
	if duration <= 0 {
		return false
	}
	oldFrom, span := from, duration
	changed := false
	if len(heading) > 0 {
		if m := promptShotInterval.FindStringSubmatchIndex(heading[0]); m != nil {
			oldFrom = promptNumber(heading[0], m[2], m[3])
			span = math.Max(duration, promptNumber(heading[0], m[4], m[5])-oldFrom)
			if oldFrom != from || promptNumber(heading[0], m[4], m[5]) != to {
				heading[0] = heading[0][:m[2]] + trimFloat(from) + "–" + trimFloat(to) + heading[0][m[5]:]
				changed = true
			}
		}
	}
	for _, line := range lines {
		if m := promptTimedRow.FindStringSubmatchIndex(line); m != nil {
			span = math.Max(span, promptNumber(line, m[4], m[5])-oldFrom)
		}
	}
	for i, line := range lines {
		m := promptTimedRow.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		oldStart := promptNumber(line, m[2], m[3])
		oldEnd := promptNumber(line, m[4], m[5])
		localStart, localEnd := stagingInterval(oldStart-oldFrom, oldEnd-oldFrom, duration/span, duration)
		start, end := round3(from+localStart), round3(from+localEnd)
		updated := line
		if oldStart != start || oldEnd != end {
			updated = line[:m[2]] + trimFloat(start) + "–" + trimFloat(end) + line[m[5]:]
		}
		if p := strings.Index(updated, StagingRoutePrefix); p >= 0 {
			updated = updated[:p] + promptRouteTime.ReplaceAllStringFunc(updated[p:], func(point string) string {
				at := promptNumber(point, 0, len(point)-len("秒到"))
				return trimFloat(round3(stagingPathTime(at, oldStart, oldEnd, start, end))) + "秒到"
			})
		}
		if line != updated {
			lines[i] = updated
			changed = true
		}
	}
	return changed
}

// applyVideoPromptPositions uses the saved sketch coordinates to select edited rows.
// Only the matching asset and time interval in the corresponding subshot can be replaced.
func applyVideoPromptPositions(project, target map[string]any, refs []map[string]any, text string, clean bool) string {
	shots := stagingShots(target)
	lines := strings.Split(text, "\n")
	headings := videoPromptHeadings(lines)
	if clean && len(headings) == 0 && len(shots) > 1 {
		// Prompts written without subshot headings may already have separate
		// placement sections from a previous save. Refresh those sections in place.
		for index, line := range lines {
			if match := promptSketchHeading.FindStringSubmatch(line); match != nil {
				number, _ := strconv.Atoi(match[1])
				headings = append(headings, videoPromptHeading{number: number, line: index})
			}
		}
	}
	refIndexes := stagingRefIndexes(refs)
	frameAssets := firstFrameAssetIDs(project, target)
	insertions := make(map[int][]string)
	removed := make(map[int]bool)
	changed := false
	positionChanged := false
	offset := 0.0
	for i, shot := range shots {
		from := offset
		offset = round3(offset + floatOf(shot["duration"]))
		staging, _ := currentStaging(shot)
		start, end := len(lines), len(lines)
		var heading []string
		if len(headings) == 0 && len(shots) == 1 {
			start = 0
		}
		for index, section := range headings {
			if section.number != i+1 {
				continue
			}
			start = section.line + 1
			heading = lines[start-1 : start]
			if index+1 < len(headings) {
				end = headings[index+1].line
			}
			break
		}
		if (len(headings) > 0 || len(shots) == 1) && fitSavedShotTimeline(lines[start:end], heading, from, offset) {
			changed = true
		}
		var additions []string
		scene, hasFootings := sceneCellLine(project, shot, refs, from)
		if clean {
			// Replace the generated scene and placement lines, preserving any scene
			// description typed by the user and the rest of the shot's prose.
			sceneIndex := start
			for index := start; index < end; index++ {
				if isScenePlacementLine(lines[index]) {
					removed[index] = true
					changed = true
				} else if strings.HasPrefix(strings.TrimSpace(lines[index]), "场景：") {
					sceneIndex = index + 1
				}
			}
			if scene != "" {
				if start < len(lines) || len(heading) > 0 {
					insertions[sceneIndex] = append(insertions[sceneIndex], scene)
				} else {
					additions = append(additions, scene)
				}
				changed = true
			}
		} else if scene != "" {
			sceneIndex := start
			for sceneIndex < end && !strings.HasPrefix(strings.TrimSpace(lines[sceneIndex]), "场景：") {
				sceneIndex++
			}
			switch {
			case sceneIndex < end:
				lines[sceneIndex] = scene
			case start < len(lines):
				insertions[start] = append(insertions[start], scene)
			default:
				additions = append(additions, scene)
			}
			changed = true
		}
		if diagram := blockingMapPromptLine(refs, i+1); diagram != "" {
			additions = append(additions, diagram)
			changed = true
		}
		fused := stagingFusionPromptLine(shot, refs)
		if fused != "" {
			additions = append(additions, fused)
			changed = true
		}
		cameraLine := stagingCameraPromptLine(shot, refs)
		cameraAnchored := cameraLine != ""
		if cameraAnchored {
			additions = append(additions, cameraLine)
			changed = true
			if len(heading) > 0 && stagingCameraHasMovement(shot) {
				if prefix, _, ok := strings.Cut(heading[0], "景别与运镜："); ok {
					heading[0] = prefix + "景别与运镜：" + stagingLockedCameraDirection + "。"
				}
			}
			entry := firstStagedEntry(staging, true)
			for index := start; index < end; index++ {
				if strings.HasPrefix(strings.TrimSpace(lines[index]), "画面：") {
					prose, dialogue, hasDialogue := strings.Cut(lines[index], "；对白：")
					lines[index] = sketchNarrative(prose, entry, true)
					if hasDialogue {
						lines[index] += "；对白：" + dialogue
					}
				}
			}
		}
		sketchOverride := fused != "" || cameraAnchored
		for _, entry := range stagingRows(staging, "entries") {
			position := stagingPositionForShot(entry)
			route := stagingPathForShot(from, entry, hasFootings, fused != "", cameraAnchored)
			hasFooting := (entry["x"] != nil && entry["y"] != nil) || (entry["cameraX"] != nil && entry["cameraY"] != nil)
			if (!hasFooting || position == "") && route == "" {
				continue
			}
			id := strOf(entry["assetId"])
			asset := lookAssetByID(project, id)
			name := strOf(asset["name"])
			if name == "" || boolOf(asset["archived"]) {
				continue
			}
			entryStart := round3(from + floatOf(entry["start"]))
			entryEnd := round3(from + floatOf(entry["end"]))
			if !replacePromptPosition(lines[start:end], name, entryStart, entryEnd, position, route, cameraAnchored) {
				label := stagingRefLabel(project, shot, id, refIndexes, frameAssets[id])
				additions = append(additions, stagingEntryLine(from, label, entry, route, sketchOverride))
			}
			changed = true
			positionChanged = true
		}
		if len(additions) > 0 {
			label := "站位调整（以此站位为准）："
			if start == len(lines) && len(shots) > 1 && len(heading) == 0 {
				label = "站位调整（子镜头" + itoaStr(i+1) + "，以此站位为准）："
			}
			if !clean || len(heading) == 0 || !promptSketchHeading.MatchString(heading[0]) {
				insertions[end] = append(insertions[end], label)
			}
			insertions[end] = append(insertions[end], additions...)
		}
	}
	if !changed {
		if hasStagingFusion(target) && !strings.Contains(text, stagingFusionPriority) {
			return stagingFusionPriority + "\n" + text
		}
		return text
	}
	out := make([]string, 0, len(lines)+len(insertions)+1)
	const positionPriority = "各子镜头的人物和道具站位，以逐秒位置安排为准。"
	if positionChanged && !strings.Contains(text, positionPriority) {
		out = append(out, positionPriority)
	}
	for i, line := range lines {
		out = append(out, insertions[i]...)
		if !removed[i] {
			out = append(out, line)
		}
	}
	out = append(out, insertions[len(lines)]...)
	result := strings.Join(out, "\n")
	if hasStagingFusion(target) && !strings.Contains(result, stagingFusionPriority) {
		result = stagingFusionPriority + "\n" + result
	}
	return result
}

func replacePromptPosition(lines []string, name string, start, end float64, position, route string, cleanAction bool) bool {
	for i, line := range lines {
		match := promptPositionRow.FindStringSubmatchIndex(line)
		if match == nil {
			continue
		}
		label := strings.TrimSpace(line[match[6]:match[7]])
		suffix := strings.TrimSpace(strings.TrimPrefix(label, name))
		if !strings.HasPrefix(label, name) || (suffix != "" && !strings.ContainsRune("（(·・", []rune(suffix)[0])) {
			continue
		}
		lineStart, _ := strconv.ParseFloat(line[match[2]:match[3]], 64)
		lineEnd, _ := strconv.ParseFloat(line[match[4]:match[5]], 64)
		if math.Abs(start-lineStart) > 0.001 || math.Abs(end-lineEnd) > 0.001 {
			continue
		}
		if position != "" {
			line = line[:match[8]] + position + line[match[9]:]
		}
		if previous, _, ok := strings.Cut(line, "；"+StagingRoutePrefix); ok {
			line = termPunct(previous)
		}
		if cleanAction {
			if prefix, tail, ok := strings.Cut(line, "；动作/用途："); ok {
				action, rest, hasRest := strings.Cut(tail, "；")
				if entrancePhraseRe.MatchString(action) {
					line = prefix + "；动作/用途：" + sketchActionText(action)
					if hasRest {
						line += "；" + rest
					} else {
						line = termPunct(line)
					}
				}
			}
		}
		if route != "" {
			line = strings.TrimSuffix(line, "。") + "；" + route + "。"
		}
		lines[i] = line
		return true
	}
	return false
}

// VideoPromptSection gets a subshot by its 1-based heading, or the whole text for a single shot.
func VideoPromptSection(text string, number, shotCount int) string {
	if shotCount <= 1 {
		return text
	}
	lines := strings.Split(text, "\n")
	headings := videoPromptHeadings(lines)
	for i, heading := range headings {
		if heading.number != number {
			continue
		}
		end := len(lines)
		if i+1 < len(headings) {
			end = headings[i+1].line
		}
		return strings.TrimSpace(strings.Join(lines[heading.line:end], "\n"))
	}
	label := "站位调整（子镜头" + itoaStr(number) + "，以此站位为准）："
	for i, line := range lines {
		if line == label {
			end := i + 1
			for end < len(lines) && (promptPositionRow.MatchString(lines[end]) || strings.HasPrefix(lines[end], "场景：") || isScenePlacementLine(lines[end])) {
				end++
			}
			return strings.Join(lines[i:end], "\n")
		}
	}
	return ""
}
