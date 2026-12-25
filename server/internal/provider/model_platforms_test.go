package provider

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRequestsUseThePlatformBoundToEachModel(t *testing.T) {
	const text, image, audio = "test-text", "doubao-seedream-5.0-pro", "minimax-speech-2.8-hd"
	cfg := &Config{
		Mode: "live", BeatAPIKey: "beat-test-key", SpeechVoices: []string{DefaultSpeechVoice()},
		TextProvider: "compatible", TextBase: "https://old.example.invalid/v1", TextKey: "old-text-key",
		ImageProvider: "seedream", ImageBase: "https://old.example.invalid/v1", ImageKey: "old-image-key",
		SpeechBase: "https://old.example.invalid/v1", SpeechKey: "old-audio-key",
		ModelRoutes: map[string]ModelPlatformRoutes{
			"text": {
				Platforms: map[string]PlatformSettings{"yuanjet": {Enabled: true, Base: "https://text.example.invalid/v1", Key: "text-key"}},
				Bindings:  map[string]string{text: "yuanjet", "beat-text": BeatAPIProvider},
			},
			"image": {
				Platforms: map[string]PlatformSettings{"yuanjet": {Enabled: true, Base: "https://image.example.invalid/v1", Key: "image-key"}},
				Bindings:  map[string]string{image: "yuanjet", "nano-banana-2": BeatAPIProvider},
			},
			"speech": {
				Platforms: map[string]PlatformSettings{
					"yuanjet":    {Enabled: true, Base: "https://speech.example.invalid/v1", Key: "speech-key"},
					"seed-audio": {Enabled: true, Base: "https://ark.example.invalid/api/v3", Key: "ark-key"},
				},
				Bindings: map[string]string{audio: "yuanjet", beatAPISpeechModel: BeatAPIProvider, SeedAudioModelID: "seed-audio"},
			},
		},
	}
	for _, tt := range []struct{ kind, model, endpoint, key string }{
		{"text", text, "https://text.example.invalid/v1/chat/completions", "text-key"},
		{"text", "beat-text", BeatAPITextBase + "/chat/completions", "beat-test-key"},
		{"image", image, "https://image.example.invalid/v1/images/generations", "image-key"},
		{"image", "nano-banana-2", BeatAPIMediaBase + "/images/tasks", "beat-test-key"},
		{"speech", audio, "https://speech.example.invalid/v1/audio/speech", "speech-key"},
		{"speech", beatAPISpeechModel, BeatAPIMediaBase + "/audios/tasks", "beat-test-key"},
		{"speech", SeedAudioModelID, "https://ark.example.invalid/api/v3/contents/generations", "ark-key"},
	} {
		t.Run(tt.model, func(t *testing.T) {
			ctx := context.Background()
			selected := *cfg
			calls := 0
			client := &http.Client{Transport: videoRouteTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.String() != tt.endpoint || r.Header.Get("Authorization") != "Bearer "+tt.key {
					t.Fatalf("request used the wrong platform: %s %s", r.Method, r.URL)
				}
				// End the mock call before producing image or audio output.
				return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"fixture"}}`))}, nil
			})}
			var err error
			switch tt.kind {
			case "text":
				selected.TextModel = tt.model
				_, err = RequestChatCompletions(ctx, client, &selected, TextBody(&selected, nil, false))
			case "image":
				selected.ImageModel = tt.model
				_, err = GenerateImage(ctx, client, &selected, "character", "fixture", "Test portrait", nil, t.TempDir())
			case "speech":
				selected.SpeechModel = tt.model
				_, err = GenerateSpeech(ctx, client, &selected, "", t.TempDir(), "Test line", DefaultSpeechVoice(), 1, 0)
			}
			if err == nil || calls != 1 {
				t.Fatalf("expected one mock request to the bound platform; got %d: %v", calls, err)
			}
		})
	}
	cfg.ModelRoutes["image"].Platforms["yuanjet"] = PlatformSettings{Enabled: false}
	cfg.ImageModel = image
	client := &http.Client{Transport: videoRouteTransport(func(r *http.Request) (*http.Response, error) {
		t.Fatal("disabled platform sent an image request")
		return nil, nil
	})}
	_, err := GenerateImage(context.Background(), client, cfg, "character", "fixture", "Test portrait", nil, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "已关闭") || !cfg.ModelPlatformAvailable("text", text) || !cfg.ModelPlatformAvailable("speech", audio) {
		t.Fatalf("image switch should stop only image requests on that platform: %v", err)
	}
}

func TestSubmittedImageKeepsItsBeatAPIAdapterAfterRebinding(t *testing.T) {
	const model = "nano-banana-2"
	cfg := &Config{ImageModel: model, BeatAPIKey: "beat-test-key", ModelRoutes: map[string]ModelPlatformRoutes{
		"image": {
			Platforms: map[string]PlatformSettings{BeatAPIProvider: {Enabled: false}},
			Bindings:  map[string]string{model: "yuanjet"},
		},
	}}
	ctx := WithBeatAPIJobOptions(context.Background(), "image", VideoOptions{Resume: map[string]any{"id": "old-image-task"}})
	run := cfg.mediaRunConfig(ctx, "image", model, "image")
	if run.ImageProvider != BeatAPIProvider || run.CheckModelPlatform("image", model) != nil || cfg.ModelPlatformFor("image", model) != "yuanjet" {
		t.Fatal("an existing request must keep its asynchronous adapter without changing new bindings")
	}
}
