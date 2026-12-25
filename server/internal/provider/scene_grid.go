package provider

import (
	"maps"
	"slices"
	"strings"

	"qianfilm/internal/storage"
)

// The cell names are in the same row-major order as the scene grid prompt.
func SceneGridCell(count, index int) (cols, rows int, name string) {
	var labels []string
	switch count {
	case 3:
		cols, rows = 3, 1
		labels = []string{"左侧", "正前方", "右侧"}
	case 6:
		cols, rows = 3, 2
		labels = []string{"左前", "正前", "右前", "左后", "正后", "右后"}
	case 9:
		cols, rows = 3, 3
		labels = []string{"左后", "正后", "右后", "左侧", "俯视", "右侧", "左前", "正前", "右前"}
	case 12:
		cols, rows = 4, 3
		labels = []string{"左前平视", "正前平视", "右前平视", "正右平视", "右后平视", "正后平视", "左后平视", "正左平视", "正上方俯视", "左前高位俯视", "右后高位俯视", "正前低位仰视"}
	}
	if index < 0 || index >= len(labels) {
		return 0, 0, ""
	}
	return cols, rows, labels[index]
}

func sceneCellURL(shot map[string]any) string {
	cell, _ := shot["sceneCell"].(map[string]any)
	return storage.Canonical(strOf(cell["url"]))
}

func hasSceneCell(target map[string]any) bool {
	for _, shot := range stagingShots(target) {
		if sceneCellURL(shot) != "" {
			return true
		}
	}
	return false
}

// Old clients could pass the main scene image off as a grid. Ignore those
// crops on new requests while keeping the saved data for remote job retries.
func withoutMainImageSceneCrops(project, target map[string]any) map[string]any {
	if shots, ok := target["segmentShots"].([]any); ok && len(shots) > 0 {
		var clean []any
		for index, raw := range shots {
			shot, _ := raw.(map[string]any)
			if !sceneCellFromMainImage(project, shot) {
				continue
			}
			if clean == nil {
				clean = slices.Clone(shots)
			}
			child := maps.Clone(shot)
			delete(child, "sceneCell")
			clean[index] = child
		}
		if clean != nil {
			target = maps.Clone(target)
			target["segmentShots"] = clean
		}
	} else if sceneCellFromMainImage(project, target) {
		target = maps.Clone(target)
		delete(target, "sceneCell")
	}
	return target
}

// Strip retired sketch inputs from new video requests without changing saved
// shots or the inputs used to resume previously submitted provider tasks.
func withoutStagingSketch(shot map[string]any) map[string]any {
	clean := maps.Clone(shot)
	delete(clean, "stagingFusion")
	if staging, ok := shot["staging"].(map[string]any); ok {
		if entries, ok := staging["entries"].([]any); ok {
			stage := maps.Clone(staging)
			rows := slices.Clone(entries)
			for i, raw := range rows {
				if entry, ok := raw.(map[string]any); ok {
					row := maps.Clone(entry)
					for _, key := range []string{"x", "y", "path", "cameraX", "cameraY", "cameraPath"} {
						delete(row, key)
					}
					rows[i] = row
				}
			}
			stage["entries"] = rows
			clean["staging"] = stage
		}
	}
	if shots, ok := shot["segmentShots"].([]any); ok {
		children := slices.Clone(shots)
		for i, raw := range children {
			if child, ok := raw.(map[string]any); ok {
				children[i] = withoutStagingSketch(child)
			}
		}
		clean["segmentShots"] = children
	}
	return clean
}

func sceneCellFromMainImage(project, shot map[string]any) bool {
	cell, _ := shot["sceneCell"].(map[string]any)
	source := storage.Canonical(strOf(cell["gridUrl"]))
	if source == "" {
		return false
	}
	scene := lookAssetByID(project, strOf(cell["assetId"]))
	if source != storage.Canonical(strOf(scene["image"])) {
		return false
	}
	views, _ := scene["sceneViews"].(map[string]any)
	view := views[itoaStr(intOf(cell["count"]))]
	if entry, ok := view.(map[string]any); ok {
		view = entry["url"]
	}
	return source != storage.Canonical(strOf(view))
}

func sceneCellRefs(project, target map[string]any, placement scenePlacementMode) ([]map[string]any, bool) {
	var refs []map[string]any
	allSelected := true
	seen := map[string]bool{}
	for shotIndex, shot := range stagingShots(target) {
		// A fused overhead view replaces the camera-grid crop. Keep the full
		// scene image as the camera reference instead of a grid cell, even when
		// the saved fusion is stale and has to be regenerated.
		if shot["stagingFusion"] != nil {
			allSelected = false
			continue
		}
		stagingImage := stagingSceneImageFor(project, shot, placement)
		url := stagingImage.URL
		if url == "" {
			allSelected = false
			continue
		}
		if !seen[url] {
			seen[url] = true
			cell, _ := shot["sceneCell"].(map[string]any)
			_, _, label := SceneGridCell(intOf(cell["count"]), intOf(cell["index"]))
			id := strOf(cell["assetId"])
			name := strOf(lookAssetByID(project, id)["name"])
			if name == "" {
				name = "场景机位图"
			}
			if label != "" {
				name += " · " + label
			}
			refs = append(refs, map[string]any{
				"id": "scene-cell-" + url, "kind": "scene", "name": name,
				"image": url, "sceneCell": true, "sceneAssetId": id,
				"stagingImage": stagingImage,
			})
		}
		if stagingImage.BlockingURL != "" {
			refs = append(refs, map[string]any{
				"id": "blocking-map-" + stagingImage.BlockingURL, "kind": "blocking",
				"name":  "俯视调度图 · 子镜头" + itoaStr(shotIndex+1),
				"image": stagingImage.BlockingURL, "blockingMap": true,
				"blockingShot": shotIndex + 1, "stagingImage": stagingImage,
			})
		}
	}
	return refs, allSelected
}

const (
	sceneCellPromptAnchor             = "）。本子镜头以这张单格图为场景与机位依据，人物站位及走位坐标以该图画面为准。"
	sceneCellReferenceDescription     = "已选定的单格场景机位，按对应子镜头使用。建筑、陈设与空间关系照图。"
	sceneFootingReferenceDescription  = "单格场景机位，建筑、陈设与空间关系照图。每位角色的双脚按对应子镜头的人物站位说明落在指定表面。"
	legacyFootingReferenceDescription = "仅用于对应子镜头的场景构图和人物落脚点。圆点标示实际踩踏的表面，成片不保留圆点。"
)

func sceneCellLine(project, shot map[string]any, refs []map[string]any, offset float64) (string, bool) {
	if camera := stagingCameraCellURL(shot); camera != "" {
		for i, ref := range refs {
			if boolOf(ref["stagingCameraScene"]) && strOf(ref["image"]) == camera {
				return "场景：" + strOf(ref["name"]) + "（照参考图" + itoaStr(i+1) + sceneCellPromptAnchor, false
			}
		}
	}
	source := sceneCellURL(shot)
	if source == "" {
		return "", false
	}
	var plain string
	for i, ref := range refs {
		view, ok := ref["stagingImage"].(stagingSceneImage)
		if !ok || view.Original != source {
			continue
		}
		image := stagingSceneImageFor(project, shot, view.Mode)
		url := strOf(ref["image"])
		if url != image.URL && url != image.Original {
			continue
		}
		line := "场景：" + strOf(ref["name"]) + "（照参考图" + itoaStr(i+1) + sceneCellPromptAnchor
		if url == image.URL {
			if image.Mode == scenePlacementDots {
				return line + image.legacyFootingPrompt(offset), len(image.Footings) > 0
			}
			if caption := image.footingCaption(offset, stagingRefIndexes(refs)); caption != "" {
				return line + "\n" + caption, true
			}
			return line, false
		}
		plain = line
	}
	return plain, false
}

// SceneViewPrompt describes the same rows and columns used by the scene reference preview.
func SceneViewPrompt(count int) string {
	if count == 1 {
		return "输出一张横向 16:9 的单幅场景空镜，选用能看清空间布局和主要陈设的代表性机位。画面连续完整，不分格、不拼图、不出现人物、文字、边框或水印。"
	}
	layout, angles := sceneViewLayout(count)
	return "输出一张横向 16:9 场景机位设定图，严格等分为" + layout + "，每一行从左到右放置指定机位：" + angles +
		"先确定同一处场景的平面布局，再从这些不同的机位拍摄。各格保持建筑结构、陈设的相对位置、材质、颜色、比例和光线一致，不增删家具、不镜像翻转、不重复机位。" +
		"每格都是完整的场景空镜，透视自然；不出现人物、动物、文字、编号、水印、粗边框或拼入参考图原件。"
}

func SceneViewAngleSummary(count int) string {
	_, angles := sceneViewLayout(count)
	return angles
}

func sceneViewLayout(count int) (string, string) {
	layout := "3 行 3 列"
	angles := "第一行：左后、正后、右后；第二行：正左、正上方俯视、正右；第三行：左前、正前、右前。"
	switch count {
	case 3:
		layout = "1 行 3 列"
		angles = "从左到右：左侧、正前、右侧。"
	case 6:
		layout = "2 行 3 列"
		angles = "第一行：左前、正前、右前；第二行：左后、正后、右后。"
	case 12:
		layout = "3 行 4 列"
		angles = "第一行：左前平视、正前平视、右前平视、正右平视；第二行：右后平视、正后平视、左后平视、正左平视；第三行：正上方垂直俯视、左前高位斜俯、右后高位斜俯、正前低机位仰视。"
	}
	return layout, angles
}

func ProjectSceneGridPrompt(asset, project map[string]any, count int) string {
	var lines []string
	if style := strOf(project["style"]); style != "" {
		lines = append(lines, "画风："+style+"。")
	}
	lines = append(lines, joinProfile(strOf(asset["name"]), propImageDescription(asset), ""))
	if strOf(asset["image"]) != "" {
		lines = append(lines, "沿用参考图中的空间布局和陈设。若参考图是宫格，只取其中的场景设定，按本次指定的机位和版式重新绘制。")
	}
	lines = append(lines, strOf(asset["imagePrompt"]), SceneViewPrompt(count))
	return strings.Join(compactStrings(lines), "\n")
}

func SceneOverheadPrompt(asset, project map[string]any) string {
	return strings.Join(compactStrings([]string{
		"场景：" + joinProfile(strOf(asset["name"]), propImageDescription(asset), ""),
		strOf(asset["imagePrompt"]),
		"画风：" + strOf(project["style"]),
		"生成一张横向 16:9 的单幅场景俯视空镜，镜头在场景正上方垂直向下，以正交视角显示完整可走动区域。若参考图是多机位设定表，从中还原同一个空间，保持出入口、家具、障碍物和地面材质的相对位置。不增删或镜像翻转场景结构。室内去掉挡住地面的屋顶和顶棚。画面中不要出现人物、文字、宫格、边框、箭头或水印。",
	}), "\n")
}
