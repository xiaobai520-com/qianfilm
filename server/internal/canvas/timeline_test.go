package canvas

import (
	"testing"

	"qianfilm/internal/domain"
)

func TestResolveTimelineUsesEditedTracks(t *testing.T) {
	project := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "video", Kind: "video", Data: Obj{"videoUrl": "/media/11111111111111111111111111111111.mp4"}},
			{ID: "unused", Kind: "video"},
			{ID: "audio", Kind: "audio", Data: Obj{"audioUrl": "/media/22222222222222222222222222222222.wav"}},
			{ID: "edit", Kind: "timeline", Data: Obj{"timeline": Obj{
				"video": []any{Obj{"source": "video", "end": 1.0}, Obj{"source": "video", "start": 2.0, "holdStart": 0.25, "holdEnd": 0.75}},
				"audio": []any{Obj{"source": "audio", "at": 0.75, "volume": 0.5}},
			}}},
		},
		Edges: []domain.CanvasEdge{
			{From: "video", To: "edit", FromPort: "out-video", ToPort: "in-in"},
			{From: "unused", To: "edit", FromPort: "out-video", ToPort: "in-in"},
			{From: "audio", To: "edit", FromPort: "out-audio", ToPort: "in-in"},
		},
	}}
	spec, err := ResolveRun(&project, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Videos) != 2 || spec.Videos[0] != spec.Videos[1] || len(spec.JoinClips) != 2 || spec.JoinClips[0].End != 1 || spec.JoinClips[1].Start != 2 {
		t.Fatalf("split video clips were not preserved: %+v", spec)
	}
	if spec.JoinClips[1].HoldStart != 0.25 || spec.JoinClips[1].HoldEnd != 0.75 {
		t.Fatalf("video hold durations were not preserved: %+v", spec.JoinClips[1])
	}
	if len(spec.TimelineAudio) != 1 || spec.TimelineAudio[0].At != 0.75 || spec.TimelineAudio[0].Volume != 0.5 {
		t.Fatalf("audio placement was not preserved: %+v", spec.TimelineAudio)
	}
}
