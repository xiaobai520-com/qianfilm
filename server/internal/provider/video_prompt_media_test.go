package provider

import (
	"strings"
	"testing"
)

func TestVideoPromptPreviewsSubmittedMedia(t *testing.T) {
	for _, model := range []string{"cdance2.5-0807", "doubao-seedance-2-5-260628"} {
		t.Run(model, func(t *testing.T) {
			project := map[string]any{"ratio": "16:9", "assets": []any{map[string]any{
				"id": "actor", "kind": "character", "name": "小岚", "image": "/media/actor.jpg",
				"voiceSample": map[string]any{"url": "/media/actor.mp3"},
			}}}
			shot := map[string]any{
				"duration": 6, "assetIds": []any{"actor"}, "description": "小岚走向吧台", "camera": "跟拍",
				"generation":     map[string]any{"mode": "video-reference"},
				"referenceVideo": map[string]any{"url": "/media/movement.mp4"},
				"narration":      map[string]any{"url": "/media/narrator.mp3"},
			}
			cfg := &Config{Mode: "live", VideoProvider: "seedance", VideoModel: model, VideoResolution: "720p", VideoReferenceEnabled: true}
			body, err := VideoRequestBody(project, shot, cfg)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := VideoPromptForShot(project, shot, cfg)
			if err != nil {
				t.Fatal(err)
			}
			content := body["content"].([]map[string]any)
			if preview.Text != content[0]["text"] || len(preview.References) != len(content)-1 ||
				!strings.Contains(preview.Text, "参考视频1") || !strings.Contains(preview.Text, "音频1是角色「小岚」") {
				t.Fatalf("preview does not match the video request: %+v", preview)
			}
			counts := map[string]int{}
			for _, item := range content[1:] {
				mediaType := strings.TrimPrefix(strOf(item["role"]), "reference_")
				counts[mediaType]++
				url := item[mediaType+"_url"].(map[string]any)["url"]
				found := false
				for _, ref := range preview.References {
					if ref.MediaType == mediaType && ref.Index == counts[mediaType] && ref.URL == url {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("missing preview for %s %d (%s)", mediaType, counts[mediaType], url)
				}
			}
		})
	}
}
