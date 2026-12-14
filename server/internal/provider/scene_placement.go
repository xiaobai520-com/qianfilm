package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"
	"os"
	"strings"

	"golang.org/x/image/draw"

	"qianfilm/internal/apperr"
	"qianfilm/internal/blockingmap"
	"qianfilm/internal/storage"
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

func blockingMapActors(footings []sceneFooting) []blockingmap.Actor {
	actors := make([]blockingmap.Actor, 0, len(footings))
	for _, footing := range footings {
		points := make([]blockingmap.Point, 0, len(footing.path))
		for _, point := range footing.path {
			points = append(points, blockingmap.Point{X: point.X, Y: point.Y})
		}
		if len(points) == 0 {
			points = []blockingmap.Point{{X: footing.X, Y: footing.Y}}
		}
		actors = append(actors, blockingmap.Actor{
			Name:  footing.Name,
			Color: footingRGBA(footing.Color),
			Path:  points,
		})
	}
	return actors
}

func footingRGBA(hex string) color.RGBA {
	var r, g, b uint8
	_, _ = fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b)
	return color.RGBA{R: r, G: g, B: b, A: 255}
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

// Prepare only the clean scene images attached to this request. Keep the full
// crop so the positions still refer to the same scene after input normalization.
// PrepareStagingBlockingMaps writes the diagrams referenced by a staging
// preview so the user can open the reference before spending a generation.
func PrepareStagingBlockingMaps(ctx context.Context, mediaDir string, project, shot map[string]any) error {
	for _, sub := range stagingShots(shot) {
		reference := stagingSceneImageFor(project, sub, scenePlacementCaption)
		if reference.BlockingURL == "" {
			continue
		}
		if err := writeBlockingMap(ctx, mediaDir, reference); err != nil {
			return err
		}
	}
	return nil
}

func prepareStagingSceneImages(ctx context.Context, mediaDir string, project, shot, body map[string]any) error {
	if !hasSceneCell(shot) {
		return nil
	}
	attached := map[string]bool{}
	for _, slot := range bodyImageSlots(body) {
		attached[slot.get()] = true
	}
	for _, sub := range stagingShots(shot) {
		reference := stagingSceneImageFor(project, sub, scenePlacementCaption)
		if reference.BlockingURL != "" && attached[reference.BlockingURL] {
			if err := writeBlockingMap(ctx, mediaDir, reference); err != nil {
				return err
			}
			delete(attached, reference.BlockingURL)
		}
		if len(reference.Footings) == 0 || !attached[reference.URL] {
			continue
		}
		if err := writeStagingSceneImage(ctx, mediaDir, reference); err != nil {
			return err
		}
		delete(attached, reference.URL)
	}
	return nil
}

func writeBlockingMap(ctx context.Context, mediaDir string, reference stagingSceneImage) error {
	dst, err := MediaPath(reference.BlockingURL, mediaDir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dst); err != nil || info.Size() == 0 {
		picture, err := blockingmap.Render(blockingmap.Options{
			Title:    "俯视调度图",
			Subtitle: "圆点为起点 · 方块为终点 · 连线为人物行进路线（坐标按当前机位画面 0-100%）",
			Actors:   blockingMapActors(reference.Footings),
		})
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(mediaDir, "blocking-map-*.jpg")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if _, err := tmp.Write(picture); err != nil {
			tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			if info, statErr := os.Stat(dst); statErr != nil || info.Size() == 0 {
				return err
			}
		}
	}
	if published := storage.Publish(ctx, dst, reference.BlockingURL, "image/jpeg"); storage.Default().Remote() && published == reference.BlockingURL {
		return apperr.WithStatus(http.StatusBadGateway, "无法上传俯视调度图，请稍后重试")
	}
	return nil
}

func writeStagingSceneImage(ctx context.Context, mediaDir string, reference stagingSceneImage) error {
	dst, err := MediaPath(reference.URL, mediaDir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dst); err != nil || info.Size() == 0 {
		if err := renderCleanSceneCrop(mediaDir, dst, reference.Original); err != nil {
			return err
		}
	}
	if published := storage.Publish(ctx, dst, reference.URL, "image/jpeg"); storage.Default().Remote() && published == reference.URL {
		return apperr.WithStatus(http.StatusBadGateway, "无法上传场景机位图，请稍后重试")
	}
	return nil
}

func renderCleanSceneCrop(mediaDir, dst, sourceURL string) error {
	source, err := MediaFile(sourceURL, mediaDir)
	if err != nil {
		return err
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	invalid := apperr.WithStatus(http.StatusUnprocessableEntity, "无法读取场景机位图，请重新选择场景机位")
	config, _, err := image.DecodeConfig(file)
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 6000 || config.Height > 6000 {
		return invalid
	}
	if _, err := file.Seek(0, 0); err != nil {
		return invalid
	}
	background, _, err := image.Decode(file)
	if err != nil {
		return invalid
	}

	scale := math.Min(1600/float64(max(config.Width, config.Height)), math.Max(1, 360/float64(min(config.Width, config.Height))))
	width := max(1, int(math.Round(float64(config.Width)*scale)))
	height := max(1, int(math.Round(float64(config.Height)*scale)))
	// Keep every original pixel in the frame when the source is outside Seedance's aspect range.
	canvasWidth := max(width, int(math.Ceil(float64(height)*seedanceImageMinAspect)))
	canvasHeight := max(height, int(math.Ceil(float64(width)/videoImageMaxAspect)))
	canvas := image.NewRGBA(image.Rect(0, 0, canvasWidth, canvasHeight))
	if width != canvasWidth || height != canvasHeight {
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.RGBA{R: 24, G: 26, B: 30, A: 255}), image.Point{}, draw.Src)
	}
	rect := image.Rect(0, 0, width, height).Add(image.Pt((canvasWidth-width)/2, (canvasHeight-height)/2))
	draw.CatmullRom.Scale(canvas, rect, background, background.Bounds(), draw.Src, nil)
	tmp, err := os.CreateTemp(mediaDir, "scene-placement-*.jpg")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = jpeg.Encode(tmp, canvas, &jpeg.Options{Quality: 93})
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		if info, statErr := os.Stat(dst); statErr != nil || info.Size() == 0 {
			return err
		}
	}
	return nil
}
