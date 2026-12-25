package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"strings"
)

type sceneFooting struct {
	Name    string  `json:"name"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Color   string  `json:"color"`
	Note    string  `json:"note,omitempty"`
	assetID string
	start   float64
	end     float64
	path    []scenePathPoint
	cameraX float64
	cameraY float64
	hasCam  bool
	camPath []scenePathPoint
}

type scenePathPoint struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Time float64 `json:"time"`
}

type scenePlacementMode uint8

const (
	scenePlacementOriginal scenePlacementMode = iota
	scenePlacementDots                        // Only reconstructs the fingerprint of tasks submitted with marked images.
	scenePlacementCaption
)

const footingCaptionPrefix = "本子镜头人物站位（坐标按场景画面计算，不含补边）："

type stagingSceneImage struct {
	Original    string
	URL         string
	BlockingURL string
	Footings    []sceneFooting
	Mode        scenePlacementMode
}

var footingColors = []struct {
	name string
	fill color.RGBA
}{
	{"蓝色", color.RGBA{R: 0x4f, G: 0x8c, B: 0xff, A: 255}},
	{"橙色", color.RGBA{R: 0xff, G: 0x95, B: 0x2c, A: 255}},
	{"绿色", color.RGBA{R: 0x28, G: 0xdb, B: 0x79, A: 255}},
	{"紫红色", color.RGBA{R: 0xea, G: 0x79, B: 0xf9, A: 255}},
	{"黄色", color.RGBA{R: 0xff, G: 0xe0, B: 0x52, A: 255}},
	{"青色", color.RGBA{R: 0x40, G: 0xe1, B: 0xed, A: 255}},
	{"粉色", color.RGBA{R: 0xff, G: 0x70, B: 0x95, A: 255}},
	{"浅紫色", color.RGBA{R: 0xbd, G: 0x9a, B: 0xff, A: 255}},
}

func stagingSceneImageFor(project, shot map[string]any, mode scenePlacementMode) stagingSceneImage {
	source := sceneCellURL(shot)
	reference := stagingSceneImage{Original: source, URL: source, Mode: mode}
	if source == "" || mode == scenePlacementOriginal {
		return reference
	}
	staging, _ := currentStaging(shot)
	for _, entry := range stagingRows(staging, "entries") {
		id := strOf(entry["assetId"])
		asset := lookAssetByID(project, id)
		if strOf(asset["kind"]) != "character" || boolOf(asset["archived"]) {
			continue
		}
		path := sceneEntryPath(entry)
		point := entry
		if len(path) >= 2 {
			point = map[string]any{"x": path[0].X, "y": path[0].Y}
		}
		x, y := floatOf(point["x"]), floatOf(point["y"])
		if point["x"] == nil || point["y"] == nil || math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 100 || y < 0 || y > 100 {
			continue
		}
		fill := footingColors[len(reference.Footings)%len(footingColors)].fill
		footing := sceneFooting{
			Name: strOf(asset["name"]), X: x, Y: y, Color: fmt.Sprintf("#%02x%02x%02x", fill.R, fill.G, fill.B),
			Note:    clipText(strings.Join(strings.Fields(strOf(entry["placementNote"])), " "), 100),
			assetID: id,
			start:   floatOf(entry["start"]), end: floatOf(entry["end"]),
			path: path,
		}
		if camX, camY := floatOf(entry["cameraX"]), floatOf(entry["cameraY"]); entry["cameraX"] != nil && entry["cameraY"] != nil &&
			camX >= 0 && camX <= 100 && camY >= 0 && camY <= 100 {
			footing.cameraX, footing.cameraY, footing.hasCam = camX, camY, true
		}
		footing.camPath = posePath(entry["cameraPath"])
		reference.Footings = append(reference.Footings, footing)
	}
	if len(reference.Footings) > 0 {
		// Keep the same reference grouping as before, but never reuse a marked file.
		version := "scene-placement-clean-v1"
		if mode == scenePlacementDots {
			version = "scene-footings-v1"
		}
		reference.URL = scenePlacementImageKey(version, source, reference.Footings)
		// A fused overhead reference already carries the positions and the route;
		// do not spend another reference slot on the schematic map.
		if mode == scenePlacementCaption && hasSceneMovement(reference.Footings) && !hasStagingFusion(shot) {
			reference.BlockingURL = blockingMapKey(source, reference.Footings)
		}
	}
	return reference
}

func sceneEntryPath(entry map[string]any) []scenePathPoint {
	return posePath(entry["path"])
}

func posePath(raw any) []scenePathPoint {
	var rows []map[string]any
	switch values := raw.(type) {
	case []map[string]any:
		rows = values
	case []any:
		for _, value := range values {
			if row, ok := value.(map[string]any); ok {
				rows = append(rows, row)
			}
		}
	}
	if len(rows) < 2 {
		return nil
	}
	points := make([]scenePathPoint, 0, len(rows))
	for _, row := range rows {
		x, y := floatOf(row["x"]), floatOf(row["y"])
		if row["x"] == nil || row["y"] == nil || math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 100 || y < 0 || y > 100 {
			return nil
		}
		points = append(points, scenePathPoint{X: x, Y: y, Time: floatOf(row["time"])})
	}
	return points
}

func hasSceneMovement(footings []sceneFooting) bool {
	for _, footing := range footings {
		if len(footing.path) >= 2 {
			return true
		}
	}
	return false
}

func blockingMapKey(source string, footings []sceneFooting) string {
	type keyFooting struct {
		Name  string           `json:"name"`
		X     float64          `json:"x"`
		Y     float64          `json:"y"`
		Color string           `json:"color"`
		Note  string           `json:"note,omitempty"`
		Path  []scenePathPoint `json:"path,omitempty"`
	}
	keyFootings := make([]keyFooting, 0, len(footings))
	for _, footing := range footings {
		keyFootings = append(keyFootings, keyFooting{
			Name: footing.Name, X: footing.X, Y: footing.Y, Color: footing.Color, Note: footing.Note, Path: footing.path,
		})
	}
	payload, _ := json.Marshal(struct {
		Source   string       `json:"source"`
		Footings []keyFooting `json:"footings"`
	}{Source: source, Footings: keyFootings})
	key := sha256.Sum256([]byte("blocking-map-v1\n" + string(payload)))
	return fmt.Sprintf("/media/%x.jpg", key[:16])
}

func scenePlacementImageKey(version, source string, footings []sceneFooting) string {
	payload, _ := json.Marshal(footings)
	key := sha256.Sum256([]byte(version + "\n" + source + "\n" + string(payload)))
	return fmt.Sprintf("/media/%x.jpg", key[:16])
}

func (reference stagingSceneImage) footingCaption(offset float64, indexes map[string]int) string {
	if len(reference.Footings) == 0 {
		return ""
	}
	positions := make([]string, 0, len(reference.Footings))
	for _, footing := range reference.Footings {
		name := "「" + footing.Name + "」"
		if index, hasRef := indexes[footing.assetID]; hasRef {
			name += "（外形照参考图" + itoaStr(index+1) + "）"
		}
		position := fmt.Sprintf("%s–%s秒，%s入镜时的双脚落点在场景图从左%s%%、从上%s%%的位置",
			trimFloat(round3(offset+footing.start)), trimFloat(round3(offset+footing.end)), name, trimFloat(footing.X), trimFloat(footing.Y))
		if footing.Note != "" {
			position += "，落脚表面与细节：" + strings.TrimRight(footing.Note, "。；;")
		}
		positions = append(positions, position)
	}
	return footingCaptionPrefix + strings.Join(positions, "；") +
		"。以指定落点和落脚表面为准，镜头移动时保持人物的实际空间位置。沿指定路线走位。" +
		"成片不显示定位标记、姓名标签、引导线或草图界面。"
}

func (reference stagingSceneImage) legacyFootingPrompt(offset float64) string {
	if len(reference.Footings) == 0 {
		return ""
	}
	positions := make([]string, 0, len(reference.Footings))
	for i, footing := range reference.Footings {
		position := fmt.Sprintf("%s–%s秒，%s出场时双脚踩在%s圆点处（原图从左%s%%、从上%s%%）",
			trimFloat(round3(offset+footing.start)), trimFloat(round3(offset+footing.end)), footing.Name,
			footingColors[i%len(footingColors)].name, trimFloat(footing.X), trimFloat(footing.Y))
		if footing.Note != "" {
			position += "，" + strings.TrimRight(footing.Note, "。；;")
		}
		positions = append(positions, position)
	}
	return strings.Join(positions, "；") + "。以落脚点说明和圆点所在表面为实际站位，优先于其他位置描述。站在岸面、石阶或栈道时保持双脚踩实该处，避免进入相邻水面。沿指定路线移动，无走位时留在落点所在区域，镜头运动不改变实际站位。成片不显示圆点。"
}
