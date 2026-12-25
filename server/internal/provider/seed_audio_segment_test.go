package provider

import (
	"strings"
	"testing"
)

func TestSegmentUsesSavedSeedAudioForStagingSpeaker(t *testing.T) {
	const seedVoice = "speaker://zh_female_tianmeitaozi_uranus_bigtts"
	const seedAudio = "https://example.com/chen-seed.mp3"
	asset := map[string]any{
		"id": "chen", "name": "陈晓燕", "kind": "character", "seedAudioVoice": seedVoice,
		"seedAudioPreview": map[string]any{"model": SeedAudioModelID, "voiceId": seedVoice, "url": seedAudio},
		"voiceSample":      map[string]any{"url": "https://example.com/legacy.mp3", "name": VoiceSampleName},
	}
	project := map[string]any{"assets": []any{asset}, "ratio": "16:9"}
	const model = "doubao-seedance-2-5-260628"
	shot := map[string]any{
		"description": "陈晓燕开口", "duration": float64(5), "generation": map[string]any{"model": model, "resolution": "720p", "mode": "text"},
		"segmentPlan": true, "segmentShots": []any{map[string]any{
			"staging": map[string]any{"speech": []any{map[string]any{"speakerId": "chen", "text": "我请客！"}}},
		}},
	}
	cfg := &Config{VideoProvider: "seedance", VideoModel: model, VideoResolution: "720p"}
	preview, err := VideoPromptForShot(project, shot, cfg)
	if err != nil || len(preview.References) != 1 || preview.References[0].URL != seedAudio || !strings.Contains(preview.Text, "音频1是角色「陈晓燕」") {
		t.Fatalf("missing Seed-Audio in segment preview: %+v, %v", preview, err)
	}
	body, err := VideoRequestBody(project, shot, cfg)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := body["content"].([]map[string]any)
	if len(content) != 2 || content[1]["role"] != "reference_audio" || content[1]["audio_url"].(map[string]any)["url"] != seedAudio {
		t.Fatalf("segment request did not use Seed-Audio as reference: %+v", body)
	}
	delete(asset, "seedAudioPreview")
	preview, err = VideoPromptForShot(project, shot, cfg)
	if err != nil || len(preview.References) != 1 || preview.References[0].URL != "" || !preview.References[0].PreviewOnly || !strings.Contains(preview.References[0].Name, "待生成样音") {
		t.Fatalf("an unrendered preset should be visible but must not use legacy audio: %+v, %v", preview, err)
	}
	asset["voiceSample"] = map[string]any{"url": seedAudio, "name": "Seed-Audio 分段音色"}
	if got := arkAssetAudioURL(asset); got != seedAudio {
		t.Fatalf("explicitly bound audio lost priority: %s", got)
	}
}
