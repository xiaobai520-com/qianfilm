package canvas

import (
	"fmt"
	"slices"
	"strings"

	"qianfilm/internal/domain"
)

func mediaInputs(board domain.Canvas, nodeID, port string) []domain.CanvasEdge {
	var inputs []domain.CanvasEdge
	for _, edge := range board.Edges {
		if edge.To != nodeID {
			continue
		}
		actualPort := portType(edge.FromPort)
		if actualPort == "" {
			if source := FindNode(board, edge.From); source != nil {
				actualPort = outPortOf(*source)
			}
		}
		if actualPort == port {
			inputs = append(inputs, edge)
		}
	}
	return inputs
}

func switchSource(board domain.Canvas, node domain.CanvasNode) string {
	inputs := mediaInputs(board, node.ID, "video")
	selected := dataStr(node.Data, "selectedVideoSource")
	for _, edge := range inputs {
		if edge.From == selected {
			return selected
		}
	}
	if len(inputs) > 0 {
		return inputs[0].From
	}
	return ""
}

// connectedOutput resolves pass-through nodes against the current graph. A switch
// never retains an URL after its selected source changes or is removed.
func connectedOutput(board domain.Canvas, node domain.CanvasNode, port string, seen map[string]bool) string {
	var sourceID string
	switch {
	case node.Kind == "video-switch" && port == "video":
		sourceID = switchSource(board, node)
	case node.Kind == "style" && port == "image" && outputOf(node, port) == "":
		if inputs := mediaInputs(board, node.ID, port); len(inputs) > 0 {
			sourceID = inputs[0].From
		}
	default:
		return outputOf(node, port)
	}
	if sourceID == "" || sourceID == node.ID || seen[sourceID] {
		return ""
	}
	source := FindNode(board, sourceID)
	if source == nil {
		return ""
	}
	if seen == nil {
		seen = make(map[string]bool)
	}
	seen[node.ID] = true
	return connectedOutput(board, *source, port, seen)
}

func connectedStyles(board domain.Canvas, nodeID string) (images, notes []string) {
	for _, edge := range board.Edges {
		if edge.To != nodeID {
			continue
		}
		source := FindNode(board, edge.From)
		if source == nil || source.Kind != "style" {
			continue
		}
		if text := outputOf(*source, "text"); text != "" && !slices.Contains(notes, text) {
			notes = append(notes, text)
		}
		if portType(edge.FromPort) != "text" {
			images = appendUniqueURL(images, connectedOutput(board, *source, "image", nil))
		}
	}
	return images, notes
}

func StyleReferenceNote(images, styles []string) string {
	var refs []string
	for i, url := range images {
		if slices.Contains(styles, url) {
			refs = append(refs, fmt.Sprintf("参考图%d", i+1))
		}
	}
	if len(refs) == 0 {
		return ""
	}
	return "\n" + strings.Join(refs, "、") + "仅作为风格参考，借鉴其中的色彩、光线、材质和画风。主体身份、场景和动作按正文及其他参考素材。"
}

func editVideoOrder(board domain.Canvas, node domain.CanvasNode) ([]string, error) {
	inputs := mediaInputs(board, node.ID, "video")
	bySource := make(map[string]bool, len(inputs))
	for _, edge := range inputs {
		bySource[edge.From] = true
	}
	var order []string
	for _, id := range dataStringList(node.Data, "joinOrder") {
		if bySource[id] && !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	for _, edge := range inputs {
		if !slices.Contains(order, edge.From) {
			order = append(order, edge.From)
		}
	}
	return order, nil
}

func editVideoInputs(board domain.Canvas, node domain.CanvasNode) ([]string, error) {
	order, err := editVideoOrder(board, node)
	if err != nil {
		return nil, err
	}
	videos := make([]string, 0, len(order))
	for _, id := range order {
		if source := FindNode(board, id); source != nil {
			if url := connectedOutput(board, *source, "video", nil); url != "" {
				videos = append(videos, url)
				continue
			}
			return nil, fail("视频尚未就绪："+source.Title, 409)
		}
		return nil, fail("视频来源已不存在，请检查画布连线", 409)
	}
	return videos, nil
}

func mergeClipSpecs(data map[string]any, order []string) []ClipSpec {
	raw, _ := data["joinClips"].([]any)
	bySource := make(map[string]ClipSpec, len(raw))
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		source := dataStr(entry, "source")
		if source == "" {
			continue
		}
		speed := dataFloat(entry, "speed", 1)
		if speed == 0 {
			speed = 1
		}
		volume := dataFloat(entry, "volume", 1)
		bySource[source] = ClipSpec{
			Start: dataFloat(entry, "start", 0), End: dataFloat(entry, "end", 0),
			Speed: speed, Volume: volume,
		}
	}
	out := make([]ClipSpec, len(order))
	for i, id := range order {
		clip, ok := bySource[id]
		if !ok {
			clip = ClipSpec{Speed: 1, Volume: 1}
		}
		out[i] = clip
	}
	return out
}
