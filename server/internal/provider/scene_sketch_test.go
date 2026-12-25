package provider

import "testing"

func TestWithoutStagingSketchRetainsOrdinaryShotSettings(t *testing.T) {
	entry := map[string]any{"x": 25, "cameraPath": []any{1, 2}, "position": "画面左侧"}
	shot := map[string]any{
		"stagingFusion": map[string]any{"url": "/media/old.webp"}, "sceneCell": map[string]any{"index": 2},
		"staging": map[string]any{"lighting": "暖光", "entries": []any{entry}},
	}
	clean := withoutStagingSketch(map[string]any{"segmentShots": []any{shot}})
	sub := clean["segmentShots"].([]any)[0].(map[string]any)
	stage := sub["staging"].(map[string]any)
	row := stage["entries"].([]any)[0].(map[string]any)
	if sub["stagingFusion"] != nil || row["x"] != nil || row["cameraPath"] != nil || sub["sceneCell"] == nil || stage["lighting"] != "暖光" || row["position"] != "画面左侧" {
		t.Fatalf("unexpected video shot after removing sketch: %v", sub)
	}
	if shot["stagingFusion"] == nil || entry["x"] != 25 {
		t.Fatal("changed the original shot used by previously submitted tasks")
	}
}
