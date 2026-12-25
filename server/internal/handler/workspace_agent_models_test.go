package handler

import (
	"reflect"
	"testing"

	"qianfilm/internal/billing"
	"qianfilm/internal/provider"
)

func TestCanvasAgentModelOptionsFollowPackage(t *testing.T) {
	cfg := &provider.Config{
		TextModels: []string{"text-a", "text-b"}, ImageModels: []string{"image-a", "image-b"},
		SpeechModels: []string{"speech-a", "speech-b"},
	}
	ent := billing.DefaultEntitlements()
	ent.Models = billing.EntitlementModels{
		Text: []string{"text-b"}, Image: []string{"image-a"},
		Speech: []string{"speech-b"}, Video: []string{"video-b", "unavailable-video"},
	}
	videos := []string{"video-a", "video-b", "unavailable-video"}
	options := map[string][]string{"video-a": {"720p"}, "video-b": {"480p"}}
	want := map[string][]string{
		"text": {"text-b"}, "image": {"image-a"}, "speech": {"speech-b"}, "video": {"video-b"},
	}
	if got := canvasAgentModelOptions(cfg, ent, videos, options); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	ent.Features.Canvas = false
	for kind, models := range canvasAgentModelOptions(cfg, ent, videos, options) {
		if len(models) != 0 {
			t.Fatalf("canvas disabled: %s models still returned: %v", kind, models)
		}
	}
}
