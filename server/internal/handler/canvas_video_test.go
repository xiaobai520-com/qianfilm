package handler

import (
	"strings"
	"testing"

	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func TestCanvasMagiFrameValidationSkipsConnectedVoiceSample(t *testing.T) {
	video := canvas.Obj{"model": "magi-2", "videoMode": "frames", "prompt": "推近镜头。", "generateAudio": false}
	project := &domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "sample", Kind: "audio", Title: "角色音色", Data: canvas.Obj{"voiceCharacter": "苏晚"}},
			{ID: "video", Kind: "video", Data: video},
		},
		Edges: []domain.CanvasEdge{{From: "sample", To: "video"}},
	}}
	cfg := &provider.Config{
		Mode: "live", VideoProvider: "seedance", VideoAPIStyle: "sand",
		VideoModel: "magi-2", VideoResolution: "1080p", VideoBase: "https://api.sand.ai", VideoKey: "test-key",
	}
	input := map[string]any{"canvasNodeId": "video", "includeUpstream": true}
	if err := expandCanvasTargets(project, input); err != nil {
		t.Fatal(err)
	}
	targets := input["targets"].([]any)
	if len(targets) != 1 || targets[0].(map[string]any)[canvas.TargetNodeID] != "video" {
		t.Fatalf("frame generation must not enqueue an unused sample: %v", targets)
	}
	if err := validateJob(project, cfg, "canvas-node", input); err != nil {
		t.Fatalf("a linked voice sample must not block frame generation: %v", err)
	}
	if canvas.BlockedBy(*project.Canvas, "video", map[string]bool{"sample": true}) {
		t.Fatal("a failed sample must not block a frame-mode video")
	}

	video["prompt"] = "参考@角色音色。"
	if err := validateJob(project, cfg, "canvas-node", input); err == nil || !strings.Contains(err.Error(), "移除提示词中的 @音频引用") {
		t.Fatalf("a named audio input in frame mode needs an actionable error: %v", err)
	}
	video["prompt"], video["videoMode"] = "推近镜头。", "reference"
	if err := validateJob(project, cfg, "canvas-node", input); err != nil {
		t.Fatalf("Sand accepts audio references with output audio disabled: %v", err)
	}
}
