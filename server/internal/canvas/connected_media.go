package canvas

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"qianfilm/internal/domain"
	"qianfilm/internal/storage"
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

// VideoAudioReferences resolves model audio inputs for validation before upstream
// jobs finish generating their samples.
func VideoAudioReferences(board domain.Canvas, nodeID string) ([]NamedMedia, error) {
	node := FindNode(board, nodeID)
	if node == nil {
		return nil, nil
	}
	prompt := dataStr(node.Data, "prompt")
	if prompt == "" {
		texts, _, _, _ := Upstream(board, nodeID)
		prompt = upstreamForPrompt("", texts)
	}
	_, matched := byMention(prompt, canvasMaterials(board, *node))
	return videoAudioReferences(board, *node, audioMentions(matched))
}

// VideoHasReferenceVisuals also counts pending upstream media for job validation.
func VideoHasReferenceVisuals(board domain.Canvas, nodeID string) (images, videos bool) {
	node := FindNode(board, nodeID)
	if node == nil {
		return false, false
	}
	images = len(dataStringList(node.Data, "referenceImages")) > 0 || len(mediaInputs(board, nodeID, "image")) > 0
	videos = len(dataStringList(node.Data, "referenceVideos")) > 0 || len(mediaInputs(board, nodeID, "video")) > 0
	for _, ref := range nodeRefs(node.Data) {
		images = images || ref.Kind == "image"
		videos = videos || ref.Kind == "video"
	}
	return images, videos
}

func isVideoDubbingSource(source *domain.CanvasNode) bool {
	return source != nil && TaskKindOf(source.Kind) == "speech" &&
		!dataBool(source.Data, "readonly", false) && dataStr(source.Data, "voiceCharacter") == ""
}

func audioReferenceKey(ref string) string {
	if strings.HasPrefix(ref, "/media/") {
		if separator := strings.IndexAny(ref, "?#"); separator >= 0 {
			return ref[:separator]
		}
		return ref
	}
	if parsed, err := url.Parse(ref); err == nil && parsed.Host != "" && (parsed.Scheme == "https" || parsed.Scheme == "http") {
		if key := storage.Canonical(parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()); strings.HasPrefix(key, "/media/") {
			return key
		}
	}
	return ref
}

func audioMentions(mentions []NamedMedia) []NamedMedia {
	var audio []NamedMedia
	seen := map[string]bool{}
	for _, ref := range mentions {
		if ref.Kind != "audio" {
			continue
		}
		key := audioReferenceKey(ref.URL)
		if key == "" || !seen[key] {
			audio = append(audio, ref)
			seen[key] = true
		}
	}
	return audio
}

func videoAudioReferences(board domain.Canvas, node domain.CanvasNode, selected []NamedMedia) ([]NamedMedia, error) {
	if dataStr(node.Data, "videoMode") == "frames" {
		if len(selected) > 0 {
			return nil, fail("首尾帧模式不支持参考音频，请移除提示词中的 @音频引用。", 409)
		}
		return nil, nil
	}
	refs, err := voiceReferences(board, node.ID, selected)
	if err != nil || len(selected) > 0 {
		return refs, err
	}

	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		seen[audioReferenceKey(ref.URL)] = true
	}
	add := func(url string) {
		key := audioReferenceKey(url)
		if key != "" && !seen[key] {
			seen[key] = true
			refs = append(refs, NamedMedia{URL: url, Kind: "audio-reference"})
		}
	}
	if picked := dataStringList(node.Data, "referenceAudios"); len(picked) > 0 {
		for _, url := range picked {
			add(url)
		}
		return refs, nil
	}
	for _, ref := range nodeRefs(node.Data) {
		if ref.Kind == "audio" {
			add(ref.URL)
		}
	}
	for _, edge := range mediaInputs(board, node.ID, "audio") {
		source := FindNode(board, edge.From)
		if source != nil && !isVideoDubbingSource(source) {
			url := connectedOutput(board, *source, "audio", nil)
			if url == "" && dataStr(source.Data, "voiceCharacter") == "" {
				refs = append(refs, NamedMedia{Name: source.Title, Kind: "audio-reference", From: source.ID})
			} else {
				add(url)
			}
		}
	}
	return refs, nil
}

func voiceReferences(board domain.Canvas, nodeID string, selected []NamedMedia) ([]NamedMedia, error) {
	var refs []NamedMedia
	roles := map[string]string{}
	urls := map[string]string{}
	selectedURLs := map[string]bool{}
	for _, sample := range selected {
		if sample.URL != "" {
			selectedURLs[audioReferenceKey(sample.URL)] = true
		}
	}
	for _, edge := range mediaInputs(board, nodeID, "audio") {
		source := FindNode(board, edge.From)
		if source == nil || TaskKindOf(source.Kind) != "speech" {
			continue
		}
		name := dataStr(source.Data, "voiceCharacter")
		if name == "" {
			continue
		}
		url := connectedOutput(board, *source, "audio", nil)
		key := audioReferenceKey(url)
		if len(selected) > 0 && !selectedURLs[key] {
			continue
		}
		if len([]rune(name)) > 80 || strings.ContainsAny(name, "\r\n") {
			return nil, fail("角色音色参考需要一个有效的角色名", 409)
		}
		if previous, exists := roles[name]; exists {
			if previous != source.ID {
				return nil, fail("角色「"+name+"」只能绑定一个音色样本", 409)
			}
			continue
		}
		if other := urls[key]; key != "" && other != "" {
			return nil, fail("角色「"+other+"」和「"+name+"」不能使用同一段音色样本", 409)
		}
		roles[name] = source.ID
		urls[key] = name
		refs = append(refs, NamedMedia{Name: name, URL: url, Kind: "audio", From: source.ID})
	}
	if len(selected) > 0 {
		ordered := make([]NamedMedia, 0, len(selected))
		for _, sample := range selected {
			key := audioReferenceKey(sample.URL)
			if index := slices.IndexFunc(refs, func(ref NamedMedia) bool { return audioReferenceKey(ref.URL) == key }); index >= 0 {
				role := refs[index]
				role.URL = sample.URL
				ordered = append(ordered, role)
			} else {
				sample.Kind = "audio-mention"
				ordered = append(ordered, sample)
			}
		}
		return ordered, nil
	}
	return refs, nil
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

func resolveTimeline(board domain.Canvas, node domain.CanvasNode, tracks Obj, spec *RunSpec) error {
	for _, kind := range []string{"video", "audio"} {
		clips, _ := tracks[kind].([]any)
		if len(clips) > 40 || kind == "video" && len(clips) == 0 {
			return fail("请在时间线放入 1–40 段视频，音频最多 40 段", 409)
		}
		connected := make(map[string]bool)
		for _, edge := range mediaInputs(board, node.ID, kind) {
			connected[edge.From] = true
		}
		for _, raw := range clips {
			clip, _ := raw.(map[string]any)
			id := dataStr(clip, "source")
			source := FindNode(board, id)
			if !connected[id] || source == nil {
				return fail("时间线片段来源已断开，请检查连线", 409)
			}
			url := connectedOutput(board, *source, kind, nil)
			if url == "" {
				return fail("时间线素材尚未就绪："+source.Title, 409)
			}
			edit := ClipSpec{Start: dataFloat(clip, "start", 0), End: dataFloat(clip, "end", 0), Speed: dataFloat(clip, "speed", 1), Volume: dataFloat(clip, "volume", 1)}
			if kind == "video" {
				edit.HoldStart = dataFloat(clip, "holdStart", 0)
				edit.HoldEnd = dataFloat(clip, "holdEnd", 0)
				spec.Videos = append(spec.Videos, url)
				spec.JoinClips = append(spec.JoinClips, edit)
			} else {
				at := dataFloat(clip, "at", 0)
				if at < 0 || at >= 600 {
					return fail("音频位置超出时间线范围", 409)
				}
				spec.TimelineAudio = append(spec.TimelineAudio, TimelineAudio{URL: url, At: at, ClipSpec: edit})
			}
		}
	}
	return nil
}
