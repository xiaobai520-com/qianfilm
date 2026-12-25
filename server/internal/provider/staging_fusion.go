package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"qianfilm/internal/storage"
	"regexp"
	"strings"
)

func stagingFusionSignature(shot map[string]any) string {
	stage, _ := currentStaging(shot)
	entries := stagingRows(stage, "entries")
	data, _ := json.Marshal([]any{floatOf(shot["duration"]), entries})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func stagingFusionURL(shot map[string]any) string {
	fusion, _ := shot["stagingFusion"].(map[string]any)
	if fusion == nil || strOf(fusion["signature"]) != stagingFusionSignature(shot) {
		return ""
	}
	return storage.Canonical(strOf(fusion["url"]))
}

func stagingCameraCellURL(shot map[string]any) string {
	fusion, _ := shot["stagingFusion"].(map[string]any)
	if fusion == nil || strOf(fusion["signature"]) != stagingFusionSignature(shot) {
		return ""
	}
	cell, _ := fusion["cameraCell"].(map[string]any)
	return storage.Canonical(strOf(cell["url"]))
}

func stagingCameraSceneRefs(target map[string]any) []map[string]any {
	var refs []map[string]any
	for index, shot := range stagingShots(target) {
		url := stagingCameraCellURL(shot)
		if url == "" {
			continue
		}
		fusion, _ := shot["stagingFusion"].(map[string]any)
		refs = append(refs, map[string]any{
			"id": "staging-camera-scene-" + url, "kind": "scene", "name": "当前机位场景" + itoaStr(index+1),
			"image": url, "stagingCameraScene": true, "sceneAssetId": strOf(fusion["assetId"]),
		})
	}
	return refs
}

func stagingCameraURL(shot map[string]any) string {
	fusion, _ := shot["stagingFusion"].(map[string]any)
	if fusion == nil || strOf(fusion["signature"]) != stagingFusionSignature(shot) {
		return ""
	}
	return storage.Canonical(strOf(fusion["cameraUrl"]))
}

func hasStagingFusion(shot map[string]any) bool {
	for _, sub := range stagingShots(shot) {
		if stagingFusionURL(sub) != "" || stagingCameraURL(sub) != "" {
			return true
		}
	}
	return false
}

func hasStagingCamera(shot map[string]any) bool {
	for _, sub := range stagingShots(shot) {
		if stagingCameraURL(sub) != "" {
			return true
		}
	}
	return false
}

const stagingFusionReferenceDescription = "仅用作俯视人物调度参考，按图中人物的站位、相对距离和路线演出，成片镜头视角仍按分镜。"

const stagingCameraReferenceDescription = "当前机位的站位合成图，图中彩色人物标记表示人物脚底位置和所在侧；人物长相服装以角色参考图为准，位置照标记，不要换到柜台、吧台或桌椅的另一侧。"

func stagingFusionRefs(target map[string]any) []map[string]any {
	var refs []map[string]any
	for _, shot := range stagingShots(target) {
		fusion, _ := shot["stagingFusion"].(map[string]any)
		// Two views of one route can make the model adopt the overhead framing.
		// Give each shot only the placement reference that matches its camera.
		if url := stagingCameraURL(shot); url != "" {
			name := "当前机位站位参考"
			if boolOf(fusion["cameraAnimated"]) {
				name = "当前机位走位参考（动态 WebP）"
			}
			refs = append(refs, map[string]any{"id": "staging-camera-" + url, "kind": "staging-camera", "name": name, "image": url})
			continue
		}
		if url := stagingFusionURL(shot); url != "" {
			name := "俯视站位参考"
			if boolOf(fusion["animated"]) {
				name = "俯视走位参考（动态 WebP）"
			}
			refs = append(refs, map[string]any{"id": "staging-fusion-" + url, "kind": "staging-fusion", "name": name, "image": url})
		}
	}
	return refs
}

const stagingFusionPromptPrefix = "俯视站位与走向："

// The user's sketch is the authority for where a character starts and ends.
// These phrases are common leftovers in the shot prose and directly contradict
// a route that starts behind a counter. They are rewritten only for the prompt;
// the project data is left untouched.
var entrancePhraseRe = regexp.MustCompile(`(?:推门而入|推门进来|推门走进|从门外(?:走进|进来|走入)|从门口(?:走进|进来|走入)|从大门(?:走进|进来|走入)|走进(?:来|店|门)?|走入|进来|进门)`)

const stagingFusionPriority = "【最高优先级·人物站位与走位】人物出场位置、起始点和移动路线以对应镜头的站位参考和逐秒坐标为准。画面描述、动作或运镜中任何与草图冲突的进出场方向一律忽略，不得改变草图起点和终点。"

func sketchZone(x, y float64) string {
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
	return horizontal + depth
}

func sketchMovementPhrase(row map[string]any, cameraAnchored bool) string {
	if cameraAnchored {
		if len(posePath(row["cameraPath"])) >= 2 {
			return "沿当前机位的走位路线移动，到终点停住"
		}
		if row["cameraX"] != nil && row["cameraY"] != nil {
			return "站在当前机位图中标注的位置"
		}
		return "在场景中按出场安排活动"
	}
	if len(sceneEntryPath(row)) >= 2 || len(posePath(row["cameraPath"])) >= 2 {
		return "从参考图中标注的起点沿路线走到标注的终点"
	}
	if (row["x"] == nil || row["y"] == nil) && (row["cameraX"] == nil || row["cameraY"] == nil) {
		return ""
	}
	return "站在参考图中标注的位置"
}

func sketchNarrative(text string, row map[string]any, cameraAnchored bool) string {
	if row == nil {
		return text
	}
	phrase := sketchMovementPhrase(row, cameraAnchored)
	if phrase == "" {
		return text
	}
	return entrancePhraseRe.ReplaceAllString(text, phrase)
}

func sketchActionText(action string) string {
	cleaned := entrancePhraseRe.ReplaceAllString(action, "")
	cleaned = strings.TrimSpace(strings.Trim(cleaned, "，,；;。 "))
	if cleaned == "" {
		return "按站位草图移动"
	}
	return cleaned
}

func sketchCameraText(camera string) string {
	return entrancePhraseRe.ReplaceAllString(camera, "移动")
}

func firstStagedEntry(staging map[string]any, cameraAnchored bool) map[string]any {
	var fallback map[string]any
	for _, entry := range stagingRows(staging, "entries") {
		hasCamera := entry["cameraX"] != nil && entry["cameraY"] != nil || len(posePath(entry["cameraPath"])) >= 2
		hasOverhead := entry["x"] != nil && entry["y"] != nil || len(sceneEntryPath(entry)) >= 2
		if cameraAnchored && hasCamera {
			return entry
		}
		if fallback == nil && hasOverhead {
			fallback = entry
		}
	}
	return fallback
}

func stagingFusionPromptLine(shot map[string]any, refs []map[string]any) string {
	if stagingCameraURL(shot) != "" {
		return ""
	}
	url := stagingFusionURL(shot)
	if url == "" {
		return ""
	}
	for i, ref := range refs {
		if strOf(ref["kind"]) != "staging-fusion" || strOf(ref["image"]) != url {
			continue
		}
		fusion, _ := shot["stagingFusion"].(map[string]any)
		line := stagingFusionPromptPrefix + "本子镜头参照参考图" + itoaStr(i+1) + "中人物的起始站位、相对距离与场景地标。图上百分比是俯视平面位置，按分镜机位拍摄，成片不复刻俯视视角或示意元素。人物在整个镜头中保持参考图所示的地面区域和同一侧通道，不得横穿柜台、吧台、桌椅，也不得走到相邻的顾客区或通道另一侧；不要因为“前景/后景”把人物移到柜台外侧。"
		if boolOf(fusion["animated"]) {
			line += "按动态参考中人物的先后顺序和走向连续移动，到终点后保持站位。走位时镜头固定，不要漂移、不要缩放、不要换机位。"
		}
		return line
	}
	return ""
}

const stagingCameraPromptPrefix = "当前机位站位："
const stagingLockedCameraDirection = "固定机位，保持当前机位参考的构图和透视，人物走位期间不跟拍、不推拉、不摇移、不切镜"

func stagingCameraHasMovement(shot map[string]any) bool {
	fusion, _ := shot["stagingFusion"].(map[string]any)
	return boolOf(fusion["cameraAnimated"])
}

func stagingCameraPromptLine(shot map[string]any, refs []map[string]any) string {
	url := stagingCameraURL(shot)
	if url == "" {
		return ""
	}
	for i, ref := range refs {
		if strOf(ref["kind"]) != "staging-camera" || strOf(ref["image"]) != url {
			continue
		}
		line := stagingCameraPromptPrefix + "参考图" + itoaStr(i+1) + "是按当前机位合成的站位图。以每个彩色人形的底部作为脚底落点，保持人物与柜台等场景物体的相对位置和所在侧。长相服装以角色参考图为准，成片保持当前机位的透视、构图和空间关系，不要复刻人形标记。"
		if stagingCameraHasMovement(shot) {
			line += "沿当前机位参考中的路线在同侧通道连续移动，到终点后原地停住，保持到本子镜头结束。"
		}
		return line
	}
	return ""
}

func stagingPositionForShot(entry map[string]any) string {
	if path := posePath(entry["cameraPath"]); len(path) > 0 {
		return fmt.Sprintf("当前机位画面从左%s%%、从上%s%%的起点", trimFloat(path[0].X), trimFloat(path[0].Y))
	}
	if entry["cameraX"] != nil && entry["cameraY"] != nil {
		return fmt.Sprintf("当前机位画面从左%s%%、从上%s%%的落脚点", trimFloat(floatOf(entry["cameraX"])), trimFloat(floatOf(entry["cameraY"])))
	}
	return strOf(entry["position"])
}

func stagingPathForShot(offset float64, entry map[string]any, imageCoordinates, overheadFused, cameraAnchored bool) string {
	path := posePath(entry["cameraPath"])
	view := "当前机位画面"
	if len(path) < 2 {
		if cameraAnchored {
			return ""
		}
		if !overheadFused {
			return stagingPathInstruction(offset, entry, imageCoordinates)
		}
		path = sceneEntryPath(entry)
		view = "俯视图"
	}
	points := make([]string, 0, len(path))
	for index, point := range path {
		at := trimFloat(round3(offset + point.Time))
		position := fmt.Sprintf("%s从左%s%%、从上%s%%", view, trimFloat(point.X), trimFloat(point.Y))
		if index == 0 {
			points = append(points, at+"秒从"+position+"的起点出发")
		} else if index == len(path)-1 {
			points = append(points, at+"秒到"+position+"的终点")
		} else {
			points = append(points, at+"秒到"+position)
		}
	}
	if len(points) < 2 {
		return ""
	}
	return StagingRoutePrefix + strings.Join(points, "，然后")
}
