package canvas

import (
	"slices"
	"strings"
	"testing"

	"qianfilm/internal/domain"
)

func TestVideoSwitchAndMergeUseCurrentConnections(t *testing.T) {
	board := domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "a", Kind: "video", Title: "第一版", Data: map[string]any{"videoUrl": "/media/a.mp4", "prompt": "take A"}},
			{ID: "b", Kind: "video", Title: "第二版", Data: map[string]any{"videoUrl": "/media/b.mp4", "prompt": "take B"}},
			{ID: "pick", Kind: "video-switch", Data: map[string]any{"selectedVideoSource": "b", "videoUrl": "/media/old.mp4"}},
			{ID: "clip", Kind: "clip", Data: map[string]any{"videoUrl": "/media/clip.mp4", "clipStart": 0.5, "clipEnd": 2.0}},
			{ID: "merge", Kind: "merge", Data: map[string]any{
				"joinOrder": []string{"clip", "pick"},
				"joinClips": []any{
					map[string]any{"source": "clip", "start": 0.2, "end": 1.2, "speed": 2.0, "volume": 0.5},
					map[string]any{"source": "pick", "start": 0.0, "end": 0.0, "speed": 1.0, "volume": 1.0},
				},
			}},
		},
		Edges: []domain.CanvasEdge{
			{From: "a", To: "pick"}, {From: "b", To: "pick"}, {From: "a", To: "clip"},
			{From: "pick", To: "merge"}, {From: "clip", To: "merge"},
		},
	}
	p := &domain.Project{Canvas: &board}
	spec, err := ResolveRun(p, "merge")
	if err != nil || !slices.Equal(spec.Videos, []string{"/media/clip.mp4", "/media/b.mp4"}) {
		t.Fatalf("merge order and selected video: %v (%v)", spec.Videos, err)
	}
	if len(spec.JoinClips) != 2 || spec.JoinClips[0].Start != 0.2 || spec.JoinClips[0].End != 1.2 ||
		spec.JoinClips[0].Speed != 2 || spec.JoinClips[0].Volume != 0.5 || spec.JoinClips[1].Speed != 1 {
		t.Fatalf("merge clip settings were not aligned with the selected order: %+v", spec.JoinClips)
	}
	clip, err := ResolveRun(p, "clip")
	if err != nil || clip.ClipStart != 0.5 || clip.ClipEnd != 2 || !slices.Equal(clip.Videos, []string{"/media/a.mp4"}) {
		t.Fatalf("clip source and range: %+v (%v)", clip, err)
	}
	board.Nodes[1].Data["videoUrl"] = ""
	if _, err := ResolveRun(p, "merge"); err == nil {
		t.Fatal("merge silently omitted a pending video")
	}
	if BlockedBy(board, "pick", map[string]bool{"a": true}) || !BlockedBy(board, "pick", map[string]bool{"b": true}) {
		t.Fatal("switch must depend only on the selected input")
	}
	board.Edges = slices.Delete(board.Edges, 1, 2)
	spec, err = ResolveRun(p, "merge")
	if err != nil || !slices.Equal(spec.Videos, []string{"/media/clip.mp4", "/media/a.mp4"}) {
		t.Fatalf("switch fallback after disconnect: %v (%v)", spec.Videos, err)
	}
}

func TestScriptAndStyleOutputsFeedTheirDownstream(t *testing.T) {
	board := domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "script", Kind: "script", Data: map[string]any{"text": "林雨：开门。"}},
			{ID: "breakdown", Kind: "shot-breakdown", Data: map[string]any{"duration": 25.0, "model": "text-model"}},
			{ID: "look", Kind: "image", Data: map[string]any{"imageUrl": "/media/look.jpg", "readonly": true}},
			{ID: "style", Kind: "style", Data: map[string]any{"text": "低饱和暖色"}},
			{ID: "image", Kind: "image", Data: map[string]any{"prompt": "林雨打开门"}},
			{ID: "video", Kind: "video", Data: map[string]any{"prompt": "林雨打开门", "duration": 5.0}},
		},
		Edges: []domain.CanvasEdge{{From: "script", To: "breakdown"}, {From: "look", To: "style"}, {From: "style", To: "image"}, {From: "style", To: "video"}},
	}
	p := &domain.Project{Canvas: &board}
	spec, err := ResolveRun(p, "breakdown")
	if err != nil || spec.TaskKind != "text" || spec.Text != "林雨：开门。" || spec.Duration != 25 || spec.Model != "text-model" {
		t.Fatalf("breakdown result: %+v (%v)", spec, err)
	}
	spec, err = ResolveRun(p, "image")
	if err != nil || !slices.Equal(spec.Images, []string{"/media/look.jpg"}) || !strings.Contains(spec.Prompt, "低饱和暖色") || !strings.Contains(spec.Prompt, "参考图1仅作为风格参考") {
		t.Fatalf("style reference result: %+v (%v)", spec, err)
	}
	video, err := ResolveRun(p, "video")
	if err != nil || !slices.Equal(video.StyleImages, []string{"/media/look.jpg"}) || !strings.Contains(video.Prompt, "低饱和暖色") {
		t.Fatalf("style reference with a video prompt: %+v (%v)", video, err)
	}
}
