package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type beatAPITestTransport func(*http.Request) (*http.Response, error)

func (f beatAPITestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func beatAPIFixtureResponse(status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{}}
}

func TestBeatAPIUsesOfficialCatalogsAndHidesCredential(t *testing.T) {
	const key = "fixture-private-beatapi-key"
	client := &http.Client{Transport: beatAPITestTransport(func(req *http.Request) (*http.Response, error) {
		var payload string
		switch req.URL.String() {
		case BeatAPITextBase + "/models":
			if req.Header.Get("Authorization") != "Bearer "+key {
				t.Fatal("text model catalog must use the supplied credential")
			}
			payload = `{"data":[{"id":"chat-model","supported_endpoint_types":["openai"]},{"id":"MiniMax-H3-Fast","supported_endpoint_types":["openai"]},{"id":"doubao-seedance-2-6","supported_endpoint_types":["openai"]},{"id":"grok-imagine-video-1-5-preview","supported_endpoint_types":["openai"]},{"id":"claude-model","supported_endpoint_types":["openai","anthropic"]},{"id":"image-model","supported_endpoint_types":["openai","image-generation"]}]}`
		case BeatAPIMediaBase + "/text/models":
			if req.Header.Get("Authorization") != "" {
				t.Fatal("the public text catalog must not receive a credential")
			}
			payload = `{"data":{"data":[{"id":"chat-model","family":"gpt","endpoints":["openai"],"max_output_tokens":32768},{"id":"another-account-model","family":"gpt","endpoints":["openai"]},{"id":"claude-model","family":"claude","endpoints":["openai","anthropic"]}]}}`
		case BeatAPIMediaBase + "/media/models?media_type=video":
			if req.Header.Get("Authorization") != "" {
				t.Fatal("the public media catalog must not receive a credential")
			}
			payload = `{"data":{"object":"list","data":[{"id":"seedance-2.6","availability":"available"},{"id":"seedance-2.5","availability":"unavailable"},{"id":"unknown","availability":"available"}]}}`
		default:
			t.Fatalf("unexpected BeatAPI request: %s", req.URL)
		}
		return beatAPIFixtureResponse(http.StatusOK, []byte(payload)), nil
	})}
	for kind, expectedID := range map[string]string{"text": "chat-model", "video": "seedance-2.6"} {
		models, err := FetchBeatAPICatalog(context.Background(), client, key, kind)
		if err != nil || len(models) != 1 || models[0].ID != expectedID {
			t.Fatalf("%s catalog: %v, %v", kind, models, err)
		}
	}

	cfg := &Config{TextProvider: "compatible", TextBase: "https://old-gateway.example/v1", TextKey: "other-key"}
	ApplySettings(cfg, SettingsData{"beatapi": map[string]any{"key": key}})
	base, effectiveKey := cfg.TextEndpoint()
	if base != "https://old-gateway.example/v1" || effectiveKey != "other-key" {
		t.Fatal("saving the BeatAPI key must keep the current text service")
	}
	cfg.TextProvider = BeatAPIProvider
	base, effectiveKey = cfg.TextEndpoint()
	if base != BeatAPITextBase || effectiveKey != key {
		t.Fatal("BeatAPI text must use its own fixed endpoint and credential")
	}
	data, err := json.Marshal(SettingsView(cfg, 1))
	if err != nil || strings.Contains(string(data), key) || !strings.Contains(string(data), `"beatapi":{"keySet":true}`) {
		t.Fatal("the admin response must only show that the BeatAPI key is configured")
	}
}

func TestBeatAPIVideoCatalogDrivesSavedCapabilitiesAndRequests(t *testing.T) {
	const catalog = `{"data":{"data":[
		{"id":"grok-imagine-video-1.5","media_type":"video","availability":"available","input_modes":["text","image","reference"],"input_schema":{"required":["model","prompt"],"properties":{"duration":{"minimum":1,"maximum":15},"images":{"maxItems":1},"reference_images":{"maxItems":7},"aspect_ratio":{"enum":["16:9","9:16"]},"resolution":{"enum":["480p","720p","1080p"]}}}},
		{"id":"kling-v3","media_type":"video","availability":"available","input_modes":["text","image","frames"],"input_schema":{"required":["model","prompt"],"properties":{"duration":{"minimum":3,"maximum":15},"images":{"maxItems":2},"resolution":{"enum":["std","pro"]},"sound":{"type":"boolean"}}}},
		{"id":"veo-3.1","media_type":"video","availability":"available","input_modes":["text","image","frames","reference"],"input_schema":{"required":["model","prompt"],"properties":{"images":{"maxItems":2},"reference_images":{"maxItems":3},"resolution":{"enum":["720p","1080p","4K"]},"aspect_ratio":{"enum":["16:9","9:16"]}}}},
		{"id":"pixverse-v7","media_type":"video","availability":"available","input_modes":["reference"],"input_schema":{"required":["model","prompt"],"properties":{"duration":{"minimum":4,"maximum":60},"reference_images":{"maxItems":30},"reference_videos":{"maxItems":5},"resolution":{"enum":["720p","2K"]},"generate_audio":{"type":"boolean"}}}},
		{"id":"not-a-compatible-task","media_type":"video","availability":"available","input_schema":{"required":["model","template_id"],"properties":{"duration":{"minimum":4,"maximum":8},"resolution":{"enum":["720p"]}}}}
	]}}`
	client := &http.Client{Transport: beatAPITestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != BeatAPIMediaBase+"/media/models?media_type=video" || req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected video catalog connection: %s", req.URL)
		}
		return beatAPIFixtureResponse(http.StatusOK, []byte(catalog)), nil
	})}
	ctx := context.Background()
	models, err := FetchBeatAPICatalog(ctx, client, "fixture-key", "video")
	if err != nil || len(models) != 4 || models[0].VideoCapability == nil || *models[0].VideoCapability.LastFrame {
		t.Fatalf("incorrect capabilities from official video catalog: %+v, %v", models, err)
	}
	data := SettingsData{
		"beatapi": map[string]any{"key": "fixture-key"},
		"video": map[string]any{"provider": BeatAPIProvider, "model": "kling-v3", "resolution": "720p",
			"models": []string{"grok-imagine-video-1.5", "kling-v3", "veo-3.1", "pixverse-v7"}},
	}
	cfg := &Config{}
	ApplySettings(cfg, data)
	if err := PrepareBeatAPIVideoSpecs(ctx, client, cfg, data); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded SettingsData
	if err := json.Unmarshal(raw, &reloaded); err != nil {
		t.Fatal(err)
	}
	cfg = &Config{}
	ApplySettings(cfg, reloaded)
	shot := func(id string, seconds int) map[string]any {
		return map[string]any{"canvasNode": true, "description": "A landscape with passing clouds", "duration": seconds,
			"generation": map[string]any{"mode": "text", "model": id, "resolution": "720p", "audio": false}}
	}
	p := map[string]any{"ratio": "16:9"}
	if body, err := videoRequest(p, shot("kling-v3", 5), cfg, scenePlacementCaption); err != nil || body["resolution"] != "std" || body["sound"] != false {
		t.Fatalf("Kling quality tier not translated: %v %v", body, err)
	}
	if body, err := videoRequest(p, shot("veo-3.1", 8), cfg, scenePlacementCaption); err != nil || body["duration"] != nil || body["quality"] != "fast" {
		t.Fatalf("Veo fixed-duration contract not respected: %v %v", body, err)
	}
	if _, err := videoRequest(p, shot("veo-3.1", 5), cfg, scenePlacementCaption); err == nil {
		t.Fatal("Veo must reject a duration that does not match the priced output")
	}
	if _, err := videoRequest(p, shot("pixverse-v7", 5), cfg, scenePlacementCaption); err == nil {
		t.Fatal("a reference-only model must reject text-only jobs")
	}
}

func TestBeatAPIImageUploadsAndResumesWithoutSubmittingTwice(t *testing.T) {
	const (
		key      = "fixture-key"
		name     = "11111111111111111111111111111111.png"
		taskID   = "task_fixture_uploaded_image"
		inputURL = "https://files.beatapi.io/u/test.png"
	)
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0}
	mediaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaDir, name), png, 0600); err != nil {
		t.Fatal(err)
	}
	resultURL := "https://media.beatapi.io/outputs/fixture.png"
	completed := []byte(`{"data":{"id":"` + taskID + `","status":"succeeded","output":{"media":[{"type":"image","url":"` + resultURL + `"}]}}}`)
	var uploads, submits, polls, downloads, guards int
	client := &http.Client{Transport: beatAPITestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api-asia.beatapi.io" && req.Header.Get("Authorization") != "Bearer "+key {
			t.Fatal("BeatAPI API request is missing its key")
		}
		switch req.URL.String() {
		case BeatAPIMediaBase + "/files":
			uploads++
			data, err := io.ReadAll(req.Body)
			if err != nil || req.Method != http.MethodPost || req.ContentLength != int64(len(png)) || req.Header.Get("Content-Type") != "image/png" || !bytes.Equal(data, png) {
				t.Fatal("incorrect protected reference upload")
			}
			return beatAPIFixtureResponse(http.StatusCreated, []byte(`{"data":{"url":"`+inputURL+`"}}`)), nil
		case BeatAPIMediaBase + "/images/tasks":
			submits++
			var body struct {
				Images []string `json:"images"`
				Ratio  string   `json:"aspect_ratio"`
				Size   string   `json:"resolution"`
			}
			if json.NewDecoder(req.Body).Decode(&body) != nil || req.Header.Get("Idempotency-Key") != "job-fixture" || !slices.Equal(body.Images, []string{inputURL}) || body.Ratio != "9:16" || body.Size != "2K" {
				t.Fatalf("incorrect image submission: %+v", body)
			}
			return beatAPIFixtureResponse(http.StatusCreated, completed), nil
		case BeatAPIMediaBase + "/tasks/" + taskID:
			polls++
			return beatAPIFixtureResponse(http.StatusOK, completed), nil
		case resultURL:
			downloads++
			if req.Header.Get("Authorization") != "" {
				t.Fatal("media download must never forward the API key")
			}
			return beatAPIFixtureResponse(http.StatusOK, png), nil
		default:
			t.Fatalf("unexpected BeatAPI request: %s", req.URL)
			return nil, nil
		}
	})}

	cfg := &Config{Mode: "live", BeatAPIKey: key, ImageProvider: BeatAPIProvider, ImageModel: "nano-banana-2"}
	var checkpoint map[string]any
	ctx := WithImageSubmission(context.Background(), func(context.Context) error { guards++; return nil })
	generate := func(options VideoOptions) {
		t.Helper()
		result, err := GenerateCanvasImage(WithBeatAPIJobOptions(ctx, "image", options), client, cfg, "image", "fixture", "A landscape", []string{"/media/" + name}, mediaDir, CanvasImageSettings{Aspect: "9:16", Quality: "2K"})
		if err != nil || result["remoteTaskId"] != taskID || !strings.HasSuffix(strOf(result["url"]), ".png") {
			t.Fatalf("image generation: %v, %v", result, err)
		}
	}
	generate(VideoOptions{IdempotencyKey: "job-fixture", OnCreated: func(remote map[string]any) { checkpoint = remote }})
	if RemoteTaskID(checkpoint) != taskID || strOf(checkpoint["fingerprint"]) == "" {
		t.Fatal("each accepted media task must save a checkpoint")
	}
	generate(VideoOptions{IdempotencyKey: "job-fixture", Resume: checkpoint})
	if uploads != 1 || submits != 1 || guards != 1 || polls != 1 || downloads != 2 {
		t.Fatalf("resume repeated a write: uploads=%d submits=%d guards=%d polls=%d downloads=%d", uploads, submits, guards, polls, downloads)
	}
}

func TestBeatAPIVideoFramesAndSpeech(t *testing.T) {
	const model = "seedance-2.6"
	cfg := &Config{BeatAPIKey: "fixture-key", VideoProvider: BeatAPIProvider, VideoModel: model, VideoModels: []string{model}, VideoResolution: "720p"}
	project := map[string]any{"ratio": "9:16"}
	shot := map[string]any{
		"description": "A runner crosses the finish line", "duration": float64(6),
		"image": "https://example.test/first.png", "lastFrame": "https://example.test/last.png",
		"generation": map[string]any{"mode": "frames", "model": model, "audio": false},
	}
	body, err := videoRequest(project, shot, cfg, scenePlacementCaption)
	if err != nil || !slices.Equal(stringsOfAny(body["images"]), []string{"https://example.test/first.png", "https://example.test/last.png"}) || body["aspect_ratio"] != nil || body["generate_audio"] != false || body["resolution"] != "720p" {
		t.Fatalf("first/last-frame request: %v, %v", body, err)
	}
	if err := cfg.ValidateVideoSelection(model, "480p"); err == nil {
		t.Fatal("Seedance 2.6 cannot be quoted for an unsupported resolution")
	}
	client := &http.Client{Transport: beatAPITestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/audios/tasks" {
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body["model"] != beatAPISpeechModel || body["voice"] != "tina_zh" || body["prompt"] != "测试台词" {
				t.Fatalf("incorrect speech request: %v, %v", body, err)
			}
			return beatAPIFixtureResponse(http.StatusCreated, []byte(`{"data":{"id":"task_voice","status":"succeeded","output":{"url":"https://media.beatapi.io/voice.mp3"}}}`)), nil
		}
		if req.URL.String() == "https://media.beatapi.io/voice.mp3" {
			return beatAPIFixtureResponse(http.StatusOK, []byte("ID3fixture")), nil
		}
		t.Fatalf("unexpected BeatAPI request: %s", req.URL)
		return nil, nil
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cfg.SpeechProvider, cfg.SpeechModel, cfg.SpeechVoices = BeatAPIProvider, beatAPISpeechModel, []string{"tina_zh"}
	data, err := requestBeatAPISpeech(ctx, client, cfg, t.TempDir(), "测试台词", DefaultSpeechVoice(), 1, 0)
	if err != nil || !isMP3(data) {
		t.Fatalf("speech result: %v", err)
	}
}
