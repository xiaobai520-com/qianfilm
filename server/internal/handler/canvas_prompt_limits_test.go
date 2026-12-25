package handler

import (
	"errors"
	"strings"
	"testing"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/features"
)

func TestExpandCanvasTargetsAppliesPromptLimits(t *testing.T) {
	previous := features.Current()
	t.Cleanup(func() { features.Set(previous) })
	settings := previous
	settings.CanvasPromptLimits = features.CanvasPromptLimits{Video: 2, Image: 3, Audio: 4, Text: 5}
	features.Set(settings)

	for _, tc := range []struct {
		kind  string
		limit int
	}{{"video", 2}, {"image", 3}, {"audio", 4}, {"text", 5}} {
		t.Run(tc.kind, func(t *testing.T) {
			prompt := strings.Repeat("字", tc.limit-1) + "🎬"
			node := domain.CanvasNode{ID: tc.kind, Kind: tc.kind, Data: map[string]any{"prompt": prompt}}
			if tc.kind == "image" {
				template := "采用后台配置的人物形象构图"
				node.Data["characterTemplate"] = map[string]any{"prompt": template}
				node.Data["prompt"] = prompt + "\n" + template
			}
			project := &domain.Project{Canvas: &domain.Canvas{Nodes: []domain.CanvasNode{node}}}
			input := map[string]any{"canvasNodeId": node.ID}
			if err := expandCanvasTargets(project, input); err != nil {
				t.Fatalf("prompt at the limit should run: %v", err)
			}
			target := input["targets"].([]any)[0].(map[string]any)
			if target[canvas.TargetPromptLimit] != tc.limit {
				t.Fatalf("accepted limit was not saved to the target: %v", target)
			}

			node.Data["prompt"] = "字" + node.Data["prompt"].(string)
			// Running the whole board must reject an over-limit target as well.
			var appErr *apperr.AppError
			err := expandCanvasTargets(project, map[string]any{})
			if !errors.As(err, &appErr) || appErr.Code != canvas.PromptLimitExceeded {
				t.Fatalf("prompt above the limit should be rejected before enqueue: %v", err)
			}
		})
	}
}

func TestExpandCanvasTargetsLeavesLinkedTextAndUnconfiguredLimitsAlone(t *testing.T) {
	previous := features.Current()
	t.Cleanup(func() { features.Set(previous) })
	settings := previous
	settings.CanvasPromptLimits = features.CanvasPromptLimits{Image: 2}
	features.Set(settings)
	project := &domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "text", Kind: "text", Data: map[string]any{"prompt": "生成一段说明", "text": "这里是已经生成的长正文，不是生图节点手写的提示词。"}},
			{ID: "image", Kind: "image"},
		},
		Edges: []domain.CanvasEdge{{From: "text", To: "image", FromPort: "text", ToPort: "text"}},
	}}
	input := map[string]any{"canvasNodeIds": []any{"text", "image"}}
	if err := expandCanvasTargets(project, input); err != nil {
		t.Fatalf("linked text should not consume the local prompt window: %v", err)
	}
	targets := input["targets"].([]any)
	if targets[0].(map[string]any)[canvas.TargetPromptLimit] != nil || targets[1].(map[string]any)[canvas.TargetPromptLimit] != 2 {
		t.Fatalf("unexpected target limits: %v", targets)
	}
}
