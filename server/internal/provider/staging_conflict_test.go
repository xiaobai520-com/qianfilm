package provider

import (
	"strings"
	"testing"
)

func TestFusionOverridesConflictingEntranceProse(t *testing.T) {
	project := map[string]any{"ratio": "16:9", "assets": []any{
		map[string]any{"id": "scene", "kind": "scene", "name": "咖啡馆", "image": "/media/scene.jpg"},
		map[string]any{"id": "aunt", "kind": "character", "name": "大妈", "image": "/media/actor.jpg"},
	}}
	shot := map[string]any{
		"duration": 4.0, "assetIds": []any{"scene", "aunt"},
		"description": "清晨吧台，大妈推门而入，嗓门洪亮地朝吧台喊话点单。",
		"camera":      "跟拍大妈进门后切吧台方向",
		"staging": map[string]any{"entries": []any{map[string]any{
			"assetId": "aunt", "start": 0.0, "end": 4.0, "x": 24.6, "y": 32.1, "position": "画面左侧后景",
			"action": "推门而入，洪亮喊话点单",
			"path": []any{
				map[string]any{"x": 24.6, "y": 32.1, "time": 0.0},
				map[string]any{"x": 20.6, "y": 80.9, "time": 4.0},
			},
		}}},
	}
	shot["stagingFusion"] = map[string]any{
		"assetId": "scene", "background": "/media/overhead.jpg",
		"url": "/media/fusion.webp", "animated": true, "signature": stagingFusionSignature(shot),
	}
	refs, err := referenceAssets(project, shot, scenePlacementCaption)
	if err != nil {
		t.Fatal(err)
	}
	prompt, _ := videoShotPrompt(project, shot, refs, scenePlacementCaption)
	body := strings.Replace(prompt, stagingFusionPriority, "", 1)
	if strings.Contains(body, "推门而入") || strings.Contains(body, "进门后") {
		t.Fatalf("conflicting entrance prose survived:\n%s", prompt)
	}
	if !strings.Contains(prompt, "【最高优先级·人物站位与走位】") ||
		!strings.Contains(prompt, "从参考图中标注的起点沿路线走到标注的终点") ||
		!strings.Contains(prompt, "动作/用途：洪亮喊话点单") {
		t.Fatalf("sketch override was not applied:\n%s", prompt)
	}
}
