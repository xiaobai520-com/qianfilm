package billing

import (
	"encoding/json"
	"testing"

	"qianfilm/internal/canvas"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

func testPricing(t *testing.T, rows ...map[string]any) map[string]any {
	t.Helper()
	pricing, err := NormalizePricing(map[string]any{"rules": rows})
	if err != nil {
		t.Fatal(err)
	}
	return pricing
}

func TestVoiceDesignQuotesOnlySynthesisForABoundVoice(t *testing.T) {
	pricing := testPricing(t,
		map[string]any{"kind": provider.VoiceDesignJob, "model": "text-fixture", "workspace": "whole", "creditsPerCall": 11},
		map[string]any{"kind": "voice-design-sample", "model": "speech-fixture", "workspace": "whole", "creditsPerCall": 7},
	)
	cfg := &provider.Config{TextModel: "text-fixture", SpeechModel: "speech-fixture"}
	asset := map[string]any{"id": "actor", "kind": "character", "speechVoice": map[string]any{"voiceId": "female-yujie", "speed": 1}}
	project := map[string]any{"creationMode": "whole", "assets": []any{asset}}
	input := map[string]any{"assetId": "actor", "voiceDirection": "低沉的男声"}
	for _, want := range []int{7, 18} {
		quote, err := QuoteJob(pricing, cfg, project, provider.VoiceDesignJob, input)
		if err != nil || intVal(quote["total"]) != want {
			t.Fatalf("expected %d credits, got %v, %v", want, quote, err)
		}
		delete(asset, "speechVoice")
	}
}

func TestPricingByCreationModeAndModel(t *testing.T) {
	legacy := map[string]any{"kind": "image", "model": "image-a", "workspace": "story", "creditsPerCall": 25}
	whole := map[string]any{"kind": "character-image", "model": "image-a", "workspace": "whole", "creditsPerCall": 14, "exactModel": true}
	episodic := map[string]any{"kind": "character-image", "model": "image-a", "workspace": "episodic", "creditsPerCall": 34, "exactModel": true}
	uniform := map[string]any{"kind": "character-image", "model": "*", "workspace": "episodic", "creditsPerCall": 8, "flatRate": true}
	withUniform := testPricing(t, legacy, whole, episodic, uniform)
	withoutUniform := testPricing(t, legacy, whole, episodic)
	for _, test := range []struct {
		name, mode, model, asset string
		price                    map[string]any
		want                     int
	}{
		{"whole uses its own price", "whole", "image-a", "actor", withUniform, 14},
		{"episodic uniform overrides saved model price", "episodic", "image-a", "actor", withUniform, 8},
		{"episodic uniform covers a newly added model", "episodic", "image-b", "actor", withUniform, 8},
		{"model price restored", "episodic", "image-a", "actor", withoutUniform, 34},
		{"another model still uses the legacy rate", "episodic", "image-b", "actor", withoutUniform, 25},
		{"scene image unaffected by character price", "episodic", "image-a", "location", withUniform, 25},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := map[string]any{"creationMode": test.mode, "assets": []any{
				map[string]any{"id": "actor", "kind": "character"},
				map[string]any{"id": "location", "kind": "scene"},
			}}
			quote, err := QuoteJob(test.price, &provider.Config{ImageModel: test.model}, project, "image", map[string]any{"assetId": test.asset})
			if err != nil || intVal(quote["total"]) != test.want {
				t.Fatalf("expected %d credits, got %v, %v", test.want, quote, err)
			}
		})
	}
}

func TestCanvasImageAngleSettlesAgainstItsOwnAcceptedQuote(t *testing.T) {
	project := map[string]any{"creationMode": "canvas", "canvas": map[string]any{"nodes": []any{
		map[string]any{"id": "plain", "kind": "image", "data": map[string]any{"prompt": "portrait", "model": "image-a"}},
		map[string]any{"id": "angle", "kind": "image", "data": map[string]any{"prompt": "reverse shot", "imageAngleSource": "/media/ref.png", "model": "image-b"}},
	}}}
	targets, err := canvas.RunTargetsOpts(project, []string{"plain", "angle"}, false)
	if err != nil {
		t.Fatal(err)
	}
	pricing := testPricing(t,
		map[string]any{"kind": "image", "model": "*", "workspace": "canvas", "creditsPerCall": 12},
		map[string]any{"kind": "image-angle", "model": "image-b", "workspace": "canvas", "creditsPerCall": 7, "flatRate": true},
	)
	input := map[string]any{"targets": []any{targets[0], targets[1]}}
	quote, err := QuoteJob(pricing, &provider.Config{}, project, "canvas-node", input)
	if err != nil || intVal(quote["total"]) != 19 {
		t.Fatalf("expected separate prices for normal and angle generation, got %v, %v", quote, err)
	}
	targets[0][canvas.TargetStatus] = "failed"
	targets[1][canvas.TargetStatus] = "completed"
	items, _ := json.Marshal(quote["items"])
	result, _ := json.Marshal(input)
	charge, err := BonnieJobCharge("canvas-node", "failed", string(items), string(result))
	if err != nil || charge != 7 {
		t.Fatalf("only the saved output should settle at its accepted price, got %d, %v", charge, err)
	}
}

func TestCanvasRealESRGANUsesUpscalePricing(t *testing.T) {
	oldCanvasPrice := map[string]any{"kind": "image-upscale", "model": "previous-image-model", "workspace": "canvas", "creditsPerCall": 7, "exactModel": true}
	oldImagePrice := map[string]any{"kind": "image", "model": "default-image-model", "workspace": "canvas", "creditsPerCall": 10, "exactModel": true}
	localPrice := map[string]any{"kind": "image-upscale", "model": provider.RealESRGANModel, "workspace": "canvas", "creditsPerCall": 3}
	uniform := map[string]any{"kind": "image-upscale", "model": "*", "workspace": "canvas", "creditsPerCall": 0, "flatRate": true}
	input := map[string]any{"targets": []any{map[string]any{
		canvas.TargetNodeID: "upscale", canvas.TargetTaskKind: "image",
		canvas.TargetOperation: "image-upscale", canvas.TargetModel: provider.RealESRGANModel,
	}}}
	for _, test := range []struct {
		name  string
		rules []map[string]any
		want  int
	}{
		{"legacy image price", []map[string]any{oldImagePrice}, 10},
		{"legacy upscale price", []map[string]any{oldImagePrice, oldCanvasPrice}, 7},
		{"local model price", []map[string]any{oldCanvasPrice, localPrice}, 3},
		{"uniform zero price", []map[string]any{oldCanvasPrice, localPrice, uniform}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			quote, err := QuoteJob(testPricing(t, test.rules...), &provider.Config{ImageModel: "default-image-model"},
				map[string]any{"creationMode": "canvas"}, "canvas-node", input)
			if err != nil || intVal(quote["total"]) != test.want {
				t.Fatalf("expected %d credits, got %v, %v", test.want, quote, err)
			}
			item := quote["items"].([]any)[0].(map[string]any)
			if item["model"] != provider.RealESRGANModel {
				t.Fatalf("quote should identify the actual local model: %v", item)
			}
		})
	}
}

func TestFixedOutlinePriceDoesNotMultiplyByInternalBatches(t *testing.T) {
	legacy := map[string]any{"kind": "outline", "model": "text-a", "workspace": "story", "creditsPerCall": 2}
	flat := map[string]any{"kind": "outline", "model": "*", "workspace": "whole", "creditsPerCall": 11, "flatRate": true}
	pricing := testPricing(t, legacy, flat)
	for mode, want := range map[string]int{"whole": 11, "episodic": 6} {
		quote, err := QuoteJob(pricing, &provider.Config{TextModel: "text-a"}, map[string]any{"creationMode": mode, "episodeCount": 9}, "outline", nil)
		if err != nil || intVal(quote["total"]) != want {
			t.Fatalf("%s: expected %d credits, got %v, %v", mode, want, quote, err)
		}
	}
}

func TestVideoPricingKeepsResolutionAndReferenceRates(t *testing.T) {
	legacy := map[string]any{"kind": "video", "model": "video-a", "resolution": "720p", "creditsPerSecond": 5, "creditsPerInputSecond": 3}
	flat := map[string]any{"kind": "video", "model": "*", "workspace": "episodic", "creditsPerCall": 9, "flatRate": true}
	pricing := testPricing(t, legacy, flat)
	shot := map[string]any{
		"id": "shot", "duration": 6.5,
		"generation":     map[string]any{"model": "video-a", "resolution": "720p", "mode": "video-reference"},
		"referenceVideo": map[string]any{"duration": 4},
	}
	episodes := []any{map[string]any{"id": "ep", "shots": []any{shot}}}
	for mode, want := range map[string]int{"whole": 47, "episodic": 9} {
		quote, err := QuoteJob(pricing, &provider.Config{}, map[string]any{"creationMode": mode, "episodes": episodes}, "video",
			map[string]any{"episodeId": "ep", "shotId": "shot"})
		if err != nil || intVal(quote["total"]) != want {
			t.Fatalf("%s: expected %d credits, got %v, %v", mode, want, quote, err)
		}
	}
}

func TestLegacyDefaultBecomesIndependentPricesWithoutLosingOverrides(t *testing.T) {
	legacy := map[string]any{"kind": "video", "model": "*", "creditsPerSecond": 5, "creditsPerInputSecond": 3}
	storyOverride := map[string]any{"kind": "video", "workspace": "story", "model": "video-a", "creditsPerSecond": 8}
	canvasOverride := map[string]any{"kind": "video", "workspace": "canvas", "model": "video-a", "creditsPerSecond": 12}
	pricing := testPricing(t, legacy, storyOverride, canvasOverride)
	for _, raw := range RulesOf(pricing) {
		rule := raw.(map[string]any)
		if strOf(rule["workspace"]) == "" {
			t.Fatalf("unscoped price survived migration: %v", rule)
		}
	}
	for workspace, want := range map[string]int{"story": 8, "whole": 8, "episodic": 8, "canvas": 12} {
		if price := VideoPriceRule(pricing, "video-a", "720p", workspace); intVal(price["creditsPerSecond"]) != want {
			t.Fatalf("%s: expected original override %d, got %v", workspace, want, price)
		}
	}
	canvasRate := VideoPriceRule(pricing, "video-b", "720p", "canvas")
	canvasRate["creditsPerSecond"] = 13
	storyRate := VideoPriceRule(pricing, "video-b", "720p", "whole")
	if intVal(storyRate["creditsPerSecond"]) != 5 || intVal(storyRate["creditsPerInputSecond"]) != 3 {
		t.Fatalf("canvas change affected one-click pricing: %v", storyRate)
	}
	if _, err := NormalizeScopedPricing(map[string]any{"rules": []any{legacy}}); err == nil {
		t.Fatal("new unscoped prices must be rejected")
	}
	if price := VideoPriceRule(testPricing(t, storyOverride), "video-a", "720p", "canvas"); price != nil {
		t.Fatalf("canvas must not borrow a one-click price: %v", price)
	}
}

func TestEpisodeVideoModelUsedForUnconfiguredSegment(t *testing.T) {
	const selected = "doubao-seedance-2-5-260628"
	const fallback = "cdance2.5-0807"
	cfg := &provider.Config{VideoProvider: "seedance", VideoModel: fallback, VideoModels: []string{fallback, selected}, VideoResolution: "720p"}
	shot := map[string]any{"id": "head", "duration": 5.0, "description": "人物走进房间", "generation": map[string]any{"mode": "text"}}
	episode := map[string]any{"id": "ep", "shots": []any{shot}, "videoSegments": []any{[]any{"head"}}, "generation": map[string]any{"model": selected, "resolution": "720p"}}
	project := map[string]any{"creationMode": "episodic", "episodes": []any{episode}}
	input := map[string]any{"episodeId": "ep", "shotId": "head", "segmentId": "head"}
	pricing := testPricing(t,
		map[string]any{"kind": "video", "model": selected, "resolution": "720p", "creditsPerSecond": 5},
		map[string]any{"kind": "video", "model": fallback, "resolution": "720p", "creditsPerSecond": 1},
	)
	quote, err := QuoteJob(pricing, cfg, project, "video", input)
	if err != nil || intVal(quote["total"]) != 25 {
		t.Fatalf("quote did not use saved episode model: %+v, %v", quote, err)
	}
	target, _ := worker.SegmentTargetForPrompt(project, episode, "head", "head", cfg)
	request, err := provider.VideoRequestBody(project, target, cfg)
	if err != nil || request["model"] != selected {
		t.Fatalf("segment did not use saved episode model: %+v, %v", request, err)
	}
	shot["generation"].(map[string]any)["model"] = fallback
	quote, err = QuoteJob(pricing, cfg, project, "video", input)
	if err != nil || intVal(quote["total"]) != 5 {
		t.Fatalf("saved shot override was overwritten: %+v, %v", quote, err)
	}
}
