package handler

import (
	"slices"
	"testing"

	"qianfilm/internal/billing"
	"qianfilm/internal/provider"
)

func TestWorkspaceModelsUseIndependentDefaultsAndRespectThePlan(t *testing.T) {
	base := &provider.Config{
		ImageModel: "site-image", ImageModels: []string{"site-image", "story-image", "canvas-image"},
		WorkspaceModels: map[string]map[string]provider.WorkspaceModelPolicy{
			"story":  {"image": {Model: "story-image", Models: []string{"story-image"}}},
			"canvas": {"image": {Model: "canvas-image", Models: []string{"canvas-image"}}},
		},
	}
	ent := billing.DefaultEntitlements()
	for scope, want := range map[string]string{"whole": "story-image", "episodic": "story-image", "canvas": "canvas-image"} {
		effective := generationConfig(base, ent, nil, scope)
		if effective.ImageModel != want || !slices.Equal(effective.ImageModels, []string{want}) {
			t.Fatalf("%s: unexpected model selection %q %v", scope, effective.ImageModel, effective.ImageModels)
		}
	}
	if base.ImageModel != "site-image" || len(base.ImageModels) != 3 {
		t.Fatal("mode selection changed the shared provider configuration")
	}
	ent.Models.Image = []string{"story-image"}
	target := map[string]any{"kind": "image", "model": "story-image"}
	input := map[string]any{"targets": []any{target}}
	canvas := generationConfig(base, ent, nil, "canvas")
	if canvas.ImageModel != "" || len(canvas.ImageModels) != 0 {
		t.Fatal("a plan with no allowed canvas models should not fall back to another mode")
	}
	if err := checkWorkspaceJobModels(canvas, "canvas", nil, "canvas-node", input); err == nil {
		t.Fatal("canvas accepted a model that is only enabled for one-click work")
	}
}

func TestEmptyVideoIntersectionCannotBecomeAnUnrestrictedDefault(t *testing.T) {
	base := &provider.Config{
		Mode: "demo", VideoModel: "video-a", VideoModels: []string{"video-a", "video-b"},
		WorkspaceModels: map[string]map[string]provider.WorkspaceModelPolicy{
			"canvas": {"video": {Model: "video-a", Models: []string{"video-a"}}},
		},
	}
	ent := billing.DefaultEntitlements()
	ent.Models.Video = []string{"video-b"}
	cfg := generationConfig(base, ent, nil, "canvas")
	cfg.VideoModel = "video-b"
	input := map[string]any{"targets": []any{map[string]any{"kind": "video"}}}
	if err := billing.CheckJobModels(ent, cfg, nil, "canvas-node", input); err == nil {
		t.Fatal("workspace constraints must still apply if no video models are granted")
	}
}

func TestClosingTheDefaultTextPlatformKeepsOtherModelsSelectable(t *testing.T) {
	base := &provider.Config{
		Mode: "live", TextModel: "yuanjet-text", TextModels: []string{"yuanjet-text", "beat-text"},
		BeatAPIKey: "fixture-key",
		ModelRoutes: map[string]provider.ModelPlatformRoutes{
			"text": {
				Platforms: map[string]provider.PlatformSettings{"yuanjet": {Enabled: false}},
				Bindings:  map[string]string{"yuanjet-text": "yuanjet", "beat-text": "beatapi"},
			},
		},
	}
	ent := billing.DefaultEntitlements()
	ent.Models.Text = []string{"yuanjet-text", "beat-text"}
	if effective := generationConfig(base, ent, nil, "story"); effective.TextModel != "beat-text" {
		t.Fatalf("default model was not moved to an active platform: %s", effective.TextModel)
	}
	if options := textModelOptions(base, ent, nil, "story"); !slices.Equal(options, []string{"beat-text"}) {
		t.Fatalf("unexpected text models after pausing one platform: %v", options)
	}
}

func TestPricingPreviewUsesTheActualPriceInTheSelectedWorkspace(t *testing.T) {
	const model = "cdance2.0-fast-0807"
	base := &provider.Config{Mode: "demo", VideoProvider: "seedance", VideoModel: model, VideoModels: []string{model}, VideoResolution: "720p"}
	pricing, err := billing.NormalizeScopedPricing(map[string]any{"rules": []any{
		map[string]any{"workspace": "story", "kind": "video", "model": model, "resolution": "720p", "creditsPerSecond": 5},
		map[string]any{"workspace": "canvas", "kind": "video", "model": model, "resolution": "720p", "creditsPerSecond": 8},
	}})
	if err != nil {
		t.Fatal(err)
	}
	feature := billing.PricingFeature{Kind: "video", ModelKind: "video"}
	ent := billing.DefaultEntitlements()
	for scope, want := range map[string]int{"whole": 75, "episodic": 75, "canvas": 120} {
		preview := generationPricingPreview(base, ent, pricing, feature, pricingPreviewInput{Workspace: scope, Seconds: 15, Resolution: "720p"})
		if preview["credits"] != want || preview["reason"] != nil {
			t.Fatalf("%s: expected %d credits, got %v", scope, want, preview)
		}
	}
	ent.Features.Canvas = false
	if preview := generationPricingPreview(base, ent, pricing, feature, pricingPreviewInput{Workspace: "canvas"}); preview["credits"] != nil || preview["reason"] == nil {
		t.Fatalf("preview quoted a disabled mode: %v", preview)
	}
}
