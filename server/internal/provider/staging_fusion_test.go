package provider

import (
	"strings"
	"testing"
)

func TestStagingFusionReplacesGridCropAndAnchorsPrompt(t *testing.T) {
	project := map[string]any{"ratio": "16:9", "assets": []any{
		map[string]any{"id": "scene", "kind": "scene", "name": "湖岸", "image": "/media/scene.jpg"},
		map[string]any{"id": "actor", "kind": "character", "name": "卡皮巴拉", "image": "/media/actor.jpg"},
	}}
	shot := map[string]any{
		"duration": 4.0, "assetIds": []any{"scene", "actor"},
		"description": "卡皮巴拉从岸边走到石阶",
		"sceneCell":   map[string]any{"assetId": "scene", "count": 9, "index": 4, "url": "/media/grid-crop.jpg", "gridUrl": "/media/grid.jpg"},
		"staging": map[string]any{"entries": []any{map[string]any{
			"assetId": "actor", "start": 0.0, "end": 4.0, "x": 10.0, "y": 70.0, "position": "左侧",
			"path": []any{map[string]any{"x": 10.0, "y": 70.0, "time": 0.0}, map[string]any{"x": 70.0, "y": 40.0, "time": 4.0}},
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
	var fusionIndex = -1
	for i, ref := range refs {
		if strOf(ref["kind"]) == "staging-fusion" {
			fusionIndex = i + 1
		}
		if boolOf(ref["sceneCell"]) {
			t.Fatalf("grid crop should be skipped when a fusion exists: %+v", ref)
		}
	}
	if fusionIndex == 0 {
		t.Fatalf("fusion reference is missing: %+v", refs)
	}
	prompt, _ := videoShotPrompt(project, shot, refs, scenePlacementCaption)
	if !strings.Contains(prompt, "俯视站位与走向：本子镜头参照参考图"+itoaStr(fusionIndex)) ||
		!strings.Contains(prompt, "按动态参考中人物的先后顺序和走向连续移动") ||
		!strings.Contains(prompt, "0秒从俯视图从左10%、从上70%的起点出发") ||
		!strings.Contains(prompt, "4秒到俯视图从左70%、从上40%的终点") {
		t.Fatalf("fusion prompt was not assembled:\n%s", prompt)
	}
	if strings.Contains(prompt, "场景机位图") || strings.Contains(prompt, "原图落脚点") {
		t.Fatalf("old grid/crop prompt leaked into the fusion prompt:\n%s", prompt)
	}
}

func TestCameraRouteKeepsOnePerspectiveInVideoRequest(t *testing.T) {
	const overhead = "/media/overhead-route.webp"
	const camera = "/media/camera-route.webp"
	const scene = "/media/selected-angle.jpg"
	project := map[string]any{"ratio": "16:9", "assets": []any{
		map[string]any{"id": "scene", "kind": "scene", "name": "咖啡馆店内", "image": "/media/grid.jpg"},
		map[string]any{"id": "actor", "kind": "character", "name": "大妈", "image": "/media/actor.jpg"},
		map[string]any{"id": "barista", "kind": "character", "name": "阿乐", "image": "/media/barista.jpg"},
	}}
	shot := map[string]any{
		"duration": 4.0, "assetIds": []any{"scene", "actor", "barista"},
		"description": "大妈推门而入，高声点单", "camera": "中景，跟拍大妈进门后切吧台方向",
		"staging": map[string]any{"entries": []any{
			map[string]any{
				"assetId": "actor", "start": 0.0, "end": 4.0, "action": "推门而入，高声点单",
				"cameraPath": []any{map[string]any{"x": 26.0, "y": 41.0, "time": 0.0}, map[string]any{"x": 21.0, "y": 76.0, "time": 4.0}},
			},
			map[string]any{
				"assetId": "barista", "start": 0.0, "end": 4.0, "cameraX": 19.0, "cameraY": 88.0,
				"path": []any{map[string]any{"x": 50.0, "y": 32.0, "time": 0.0}, map[string]any{"x": 55.0, "y": 65.0, "time": 4.0}},
			},
		}},
	}
	shot["stagingFusion"] = map[string]any{
		"url": overhead, "animated": true, "cameraUrl": camera, "cameraAnimated": true,
		"cameraCell": map[string]any{"url": scene}, "signature": stagingFusionSignature(shot),
	}
	second := map[string]any{"duration": 4.0, "assetIds": []any{"scene", "barista"}, "camera": "吧台后近景"}
	target := map[string]any{"duration": 8.0, "assetIds": []any{"scene", "actor", "barista"}, "segmentPlan": true, "segmentShots": []any{shot, second}}
	cfg := &Config{Mode: "live", VideoProvider: "seedance", VideoModel: "doubao-seedance-2-5-flash-261115", VideoResolution: "720p"}

	for _, saved := range []bool{false, true} {
		if saved {
			target["direction"] = map[string]any{PromptOverrideKey: strings.Join([]string{
				"子镜头1，片段内0–4秒，景别与运镜：跟拍大妈进门后切吧台方向。",
				"0–4秒，大妈，位置：门口；动作/用途：推门而入，高声点单。",
				"画面：大妈推门而入，高声点单；对白：“一杯美式。”",
				"子镜头2，片段内4–8秒，景别与运镜：吧台后近景。",
			}, "\n")}
		}
		body, err := VideoRequestBody(project, target, cfg)
		if err != nil {
			t.Fatal(err)
		}
		gateway, err := yuanjetVideoRequest(body)
		if err != nil {
			t.Fatal(err)
		}
		content := gateway["metadata"].(map[string]any)["content"].([]map[string]any)
		hasCamera, hasScene := false, false
		for _, item := range content {
			url := strOf(item["image_url"].(map[string]any)["url"])
			if url == overhead {
				t.Fatal("the camera shot also sent the overhead sketch")
			}
			hasCamera = hasCamera || url == camera
			hasScene = hasScene || url == scene
		}
		if !hasCamera || !hasScene {
			t.Fatalf("camera and scene references are required: %v", content)
		}
		prompt := strOf(gateway["prompt"])
		if !strings.Contains(prompt, "子镜头1，片段内0–4秒，景别与运镜：固定机位") ||
			!strings.Contains(prompt, "动作/用途：高声点单") || !strings.Contains(prompt, sceneCellPromptAnchor) ||
			strings.Contains(prompt, "推门而入") || strings.Contains(prompt, "跟拍大妈") || strings.Contains(prompt, "俯视图从左") ||
			strings.Contains(prompt, stagingFusionPromptPrefix) ||
			!strings.Contains(prompt, "4秒到当前机位画面从左21%、从上76%的终点") ||
			!strings.Contains(prompt, "子镜头2，片段内4–8秒，景别与运镜：吧台后近景") {
			t.Fatalf("conflicting prompt, saved=%v:\n%s", saved, prompt)
		}
		if saved && !strings.Contains(prompt, "对白：“一杯美式。”") {
			t.Fatalf("saved dialogue was changed: %s", prompt)
		}
	}
}
