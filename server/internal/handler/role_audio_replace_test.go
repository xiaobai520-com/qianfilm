package handler

import (
	"encoding/json"
	"testing"

	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func TestReplaceAndRemoveRoleAudioUpdatesSegmentReferences(t *testing.T) {
	const seedURL = "/media/11111111111111111111111111111111.mp3"
	const oldURL = "/media/22222222222222222222222222222222.mp3"
	const newURL = "/media/33333333333333333333333333333333.wav"
	const preset = "speaker://zh_female_tianmeitaozi_uranus_bigtts"
	const model = "doubao-seedance-2-5-260628"
	for _, mode := range []string{"whole", "episodic"} {
		t.Run(mode, func(t *testing.T) {
			asset := &domain.Asset{
				ID: "actor", Name: "陈晓燕", Kind: "character", SeedAudioVoice: preset,
				Audio: oldURL, AudioName: "以前的音频",
				SpeechPreview:    map[string]any{"url": oldURL},
				SeedAudioPreview: map[string]any{"url": seedURL, "model": provider.SeedAudioModelID, "voiceId": preset},
			}
			update := func(sample string) {
				t.Helper()
				// Project PATCH uses the same helper; this also checks the library editor path.
				if err := applyAssetPatch(asset, map[string]json.RawMessage{"voiceSample": json.RawMessage(sample)}); err != nil {
					t.Fatal(err)
				}
			}
			refs := func() []provider.VideoPromptReference {
				t.Helper()
				project := projectToMap(&domain.Project{CreationMode: mode, Assets: []domain.Asset{*asset}})
				cfg := &provider.Config{VideoProvider: "seedance", VideoModel: model, VideoResolution: "720p"}
				shot := map[string]any{"duration": 5, "dialogue": "陈晓燕：我请客。", "generation": map[string]any{"mode": "text"}}
				preview, err := provider.VideoPromptForShot(project, shot, cfg)
				if err != nil {
					t.Fatal(err)
				}
				return preview.References
			}
			update(`{"url":"` + seedURL + `","name":"Seed-Audio 分段音色"}`)
			if asset.SeedAudioPreview == nil {
				t.Fatal("binding the existing result discarded its metadata")
			}
			update(`{"url":"` + newURL + `","name":"新角色声音.wav"}`)
			if asset.SeedAudioPreview != nil || asset.SpeechPreview != nil || asset.Audio != "" || asset.SeedAudioVoice != preset {
				t.Fatalf("replacement left an old audio source or changed the selected preset: %+v", asset)
			}
			if got := refs(); len(got) != 1 || got[0].URL != newURL {
				t.Fatalf("segment did not use the replacement: %+v", got)
			}
			update(`null`)
			if asset.VoiceSample != nil || asset.SeedAudioPreview != nil || asset.SpeechPreview != nil || asset.Audio != "" || asset.SeedAudioVoice != "" {
				t.Fatalf("removal left a playable audio source or binding: %+v", asset)
			}
			if got := refs(); len(got) != 0 {
				t.Fatalf("segment still displayed removed audio: %+v", got)
			}
		})
	}
}
