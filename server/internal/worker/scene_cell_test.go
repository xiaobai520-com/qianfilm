package worker

import (
	"encoding/json"
	"strings"
	"testing"

	"qianfilm/internal/provider"
)

func TestSegmentUsesEachShotsCropAndLocalTiming(t *testing.T) {
	var project map[string]any
	err := json.Unmarshal([]byte(`{
  "ratio":"16:9",
  "assets":[{"id":"scene","kind":"scene","name":"咖啡馆","image":"/media/scene.jpg"},{"id":"actor","kind":"character","name":"小岚"}],
  "episodes":[{"id":"episode","shots":[
    {"id":"a","description":"小岚走向吧台","duration":4,"image":"/media/first.jpg","assetIds":["scene","actor"],"generation":{"mode":"frames"},
     "sceneViews":["/media/grid.jpg"],"sceneCell":{"assetId":"scene","index":4,"count":9,"url":"/media/view-a.jpg"},
     "staging":{"entries":[{"assetId":"actor","start":0,"end":5,"position":"左侧","path":[{"time":0,"x":10,"y":50},{"time":5,"x":60,"y":50}]}]}},
    {"id":"b","description":"小岚停下","duration":4,"assetIds":["scene","actor"],
     "sceneCell":{"assetId":"scene","index":7,"count":9,"url":"/media/view-b.jpg"},
     "staging":{"entries":[{"assetId":"actor","start":0,"end":5,"position":"中央"}]}}
  ],"videoSegments":[["a","b"]]}]
}`), &project)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &provider.Config{Mode: "live", VideoProvider: "seedance", VideoModel: "cdance2.0-fast-0807", VideoResolution: "720p"}
	target, _ := SegmentTargetForPrompt(project, FindEpisodeForPrompt(project, "episode"), "a", "a", cfg)
	request, err := provider.VideoRequestBody(project, target, cfg)
	if err != nil {
		t.Fatal(err)
	}
	content := request["content"].([]map[string]any)
	if len(content) != 4 {
		t.Fatalf("expected two numbered crop references and one blocking map, got %#v", content)
	}
	prompt := content[0]["text"].(string)
	preview, err := provider.VideoPromptForShot(project, target, cfg)
	if err != nil || preview.Text != prompt || len(preview.References) != 3 {
		t.Fatalf("staging preview did not match the request after choosing the crops: %+v (%v)", preview, err)
	}
	mapRef := preview.References[1]
	if mapRef.Kind != "blocking" || mapRef.URL == "" || content[2]["image_url"].(map[string]any)["url"] != mapRef.URL {
		t.Fatalf("blocking map did not match the request: %+v", mapRef)
	}
	firstRef, secondRef := preview.References[0], preview.References[2]
	if firstRef.URL != "/media/view-a.jpg" || firstRef.AssetID == "scene-cell-"+firstRef.URL ||
		len(firstRef.Footings) != 1 || firstRef.Footings[0].X != 10 || firstRef.Footings[0].Y != 50 {
		t.Fatalf("first shot lost the route's initial foot placement: %+v", firstRef)
	}
	if secondRef.URL != "/media/view-b.jpg" || secondRef.AssetID != "scene-cell-"+secondRef.URL || len(secondRef.Footings) != 0 {
		t.Fatalf("the second shot should still use its unmarked crop: %+v", secondRef)
	}
	first := provider.VideoPromptSection(prompt, 1, 2)
	second := provider.VideoPromptSection(prompt, 2, 2)
	if !strings.Contains(first, "俯视（照参考图1）") || !strings.Contains(first, "0–4秒，小岚") ||
		!strings.Contains(first, "4秒到画面从左60.0%、从上50.0%的终点") || strings.Contains(first, "5秒到") ||
		!strings.Contains(first, "俯视调度图：参考图2") {
		t.Fatalf("unexpected first shot prompt\n%s", first)
	}
	if !strings.Contains(second, "正前（照参考图3）") || !strings.Contains(second, "4–8秒，小岚") {
		t.Fatalf("unexpected second shot prompt\n%s", second)
	}
}
