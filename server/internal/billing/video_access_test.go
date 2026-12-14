package billing

import (
	"slices"
	"testing"

	"qianfilm/internal/provider"
)

func TestVideoAccessMatchesPlanAndWorkspacePrice(t *testing.T) {
	cfg := provider.Config{VideoModel: "cdance2.5-0807", VideoResolution: "1080p", VideoModels: []string{"cdance2.5-0807", "minimax-h3"}}
	plan := DefaultEntitlements()
	plan.Models.Video = []string{"cdance2.5-0807"}
	plan.Features.MaxResolution = "720p"
	pricing := map[string]any{"rules": []any{
		map[string]any{"kind": "video", "model": cfg.VideoModel, "workspace": "story", "resolution": "720p", "creditsPerSecond": 2},
		map[string]any{"kind": "video", "model": cfg.VideoModel, "workspace": "canvas", "resolution": "1080p", "creditsPerSecond": 2},
		map[string]any{"kind": "video", "model": "minimax-h3", "resolution": "768p", "creditsPerSecond": 2},
	}}
	story := VideoOptions(pricing, plan, &cfg, "story")
	canvas := VideoOptions(pricing, plan, &cfg, "canvas")
	if len(story) != 1 || !slices.Equal(story[cfg.VideoModel], []string{"720p"}) || len(canvas) != 0 {
		t.Fatalf("unexpected options for plan: story %v, canvas %v", story, canvas)
	}
	UsePricedVideoDefaults(pricing, plan, &cfg, "story")
	if cfg.VideoResolution != "720p" {
		t.Fatalf("default must be one of the allowed and priced options: %v", cfg.VideoResolution)
	}
	admin := VideoOptions(nil, DefaultEntitlements(), &cfg, "story")
	if len(admin) != 2 || !slices.Contains(admin["cdance2.5-0807"], "1080p") {
		t.Fatalf("expected enabled model choices for admins: %v", admin)
	}
}

func TestMultiplePlanModelsKeepLegacyDefaultAndAuthorizeEachChoice(t *testing.T) {
	plan := ParseEntitlements(map[string]any{"models": map[string]any{
		"text": "legacy-text", "image": []any{"first-image", "second-image"}, "speech": []string{"first-voice", "second-voice"},
	}})
	cfg := EffectiveConfig(plan, &provider.Config{TextModel: "global-text", ImageModel: "global-image", SpeechModel: "global-voice"})
	if cfg.TextModel != "legacy-text" || cfg.ImageModel != "first-image" || cfg.SpeechModel != "first-voice" {
		t.Fatalf("saved order or legacy single model was lost: %s %s %s", cfg.TextModel, cfg.ImageModel, cfg.SpeechModel)
	}
	input := map[string]any{"targets": []any{
		map[string]any{"kind": "image", "model": "second-image"},
		map[string]any{"kind": "speech", "model": "second-voice"},
	}}
	if err := CheckJobModels(plan, cfg, nil, "canvas-node", input); err != nil {
		t.Fatalf("authorized alternate models are not usable: %v", err)
	}
	input = map[string]any{"targets": []any{map[string]any{"kind": "speech", "model": "global-voice"}}}
	if err := CheckJobModels(plan, cfg, nil, "canvas-node", input); err == nil {
		t.Fatal("a model outside the plan reached generation")
	}
	quote, err := QuoteJob(map[string]any{"rules": []any{
		map[string]any{"kind": "speech", "model": "second-voice", "creditsPerCall": 15},
	}}, cfg, nil, "canvas-node", map[string]any{"targets": []any{map[string]any{"kind": "speech", "model": "second-voice"}}})
	if err != nil || intVal(quote["total"]) != 15 {
		t.Fatalf("the selected audio model determines the quote: %v, %v", quote, err)
	}
}
