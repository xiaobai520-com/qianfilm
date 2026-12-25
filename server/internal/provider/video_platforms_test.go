package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qianfilm/internal/storage"
)

type videoRouteTransport func(*http.Request) (*http.Response, error)

func (transport videoRouteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

// Use the configured CDN URL builder without making a real storage request.
type sandAudioFixtureStorage struct{ storage.Driver }

func (sandAudioFixtureStorage) Put(context.Context, string, io.Reader, int64, string) error {
	return nil
}

func (sandAudioFixtureStorage) Fetch(context.Context, string, string) error {
	return os.ErrNotExist
}

func TestVideoSubmissionFollowsTheModelPlatform(t *testing.T) {
	const seed, magi, beat = "cdance2.5-0807", "magi-2", "seedance-2"
	cfg := &Config{
		Mode: "live", VideoModel: seed, VideoModels: []string{seed, magi, beat}, VideoResolution: "720p",
		VideoProvider: "seedance", VideoBase: "https://legacy.example.invalid", VideoKey: "legacy-key",
		BeatAPIKey: "beat-key",
		VideoPlatforms: map[string]VideoPlatformSettings{
			"yuanjet": {Enabled: true, Base: "https://yuanjet.example.invalid/v1", Key: "yuan-key"},
			"sand":    {Enabled: true, Base: "https://sand.example.invalid", Key: "sand-key"},
		},
		VideoModelEndpoints: map[string]VideoEndpoint{
			seed: {Platform: "yuanjet"}, magi: {Platform: "sand"}, beat: {Platform: BeatAPIProvider},
		},
	}
	for _, test := range []struct{ model, resolution, url, key string }{
		{magi, "1080p", "https://sand.example.invalid/v2/generations", "sand-key"},
		{seed, "720p", "https://yuanjet.example.invalid/v1/videos", "yuan-key"},
		{beat, "720p", BeatAPIMediaBase + "/videos/tasks", "beat-key"},
	} {
		t.Run(test.model, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: videoRouteTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.String() != test.url || r.Header.Get("Authorization") != "Bearer "+test.key {
					t.Fatalf("misrouted %s request: %s %s", test.model, r.Method, r.URL)
				}
				return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"fixture"}}`))}, nil
			})}
			shot := map[string]any{"duration": 5.0, "description": "Fixture", "generation": map[string]any{
				"model": test.model, "resolution": test.resolution, "mode": "text",
			}}
			_, err := GenerateVideo(context.Background(), client, cfg, "", t.TempDir(), map[string]any{"ratio": "16:9"}, shot)
			if calls != 1 || err == nil {
				t.Fatalf("expected one submit to the bound platform, got %d, %v", calls, err)
			}
		})
	}
	cfg.VideoPlatforms["sand"] = VideoPlatformSettings{Base: "https://sand.example.invalid", Key: "sand-key"}
	client := &http.Client{Transport: videoRouteTransport(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("a disabled platform attempted a request to %s", r.URL)
		return nil, nil
	})}
	_, err := GenerateVideo(context.Background(), client, cfg, "", t.TempDir(), nil, map[string]any{"generation": map[string]any{"model": magi}})
	if err == nil || !strings.Contains(err.Error(), "Sand.ai") || cfg.VideoModelEnabled(magi) || !cfg.VideoModelEnabled(seed) {
		t.Fatalf("a disabled platform should hide and block only its own models: %v", err)
	}
}

func TestVideoResumeKeepsTheOriginalPlatform(t *testing.T) {
	cfg := &Config{
		VideoModelEndpoints: map[string]VideoEndpoint{"magi-2": {Platform: "yuanjet"}},
		VideoPlatforms: map[string]VideoPlatformSettings{
			"sand": {Enabled: false, Base: "https://sand.example.invalid", Key: "sand-key"},
		},
	}
	resume := map[string]any{"id": "sand-task", "videoPlatform": "sand", "videoPlatformBound": true}
	run, err := videoRunConfig(cfg, "magi-2", resume)
	if err != nil || run.VideoPlatformFor("magi-2") != "sand" || run.VideoKey != "sand-key" || run.CheckVideoPlatform("magi-2") != nil {
		t.Fatalf("original task could not resume on the original platform: %v", err)
	}
	if cfg.VideoPlatformFor("magi-2") != "yuanjet" {
		t.Fatal("resuming a task changed the binding for future jobs")
	}
}

func TestSandCanvasFramesSubmitAndResumeOnTheSameAPI(t *testing.T) {
	const base = "https://api.sandai.cn"
	const arkTasks = "/compatible/ark/api/v3/contents/generations/tasks"
	const first = "asset://101"
	const last = "https://media.example.invalid/tail.png"
	cfg := &Config{
		Mode: "live", VideoProvider: "seedance", VideoAPIStyle: "sand", VideoModel: "magi-2",
		VideoBase: base, VideoKey: "sand-test-key", VideoResolution: "1080p", VideoTimeout: 1000, VideoPollMs: 1,
	}
	shot := map[string]any{
		"canvasNode": true, "image": first, "lastFrame": last, "description": "Camera pans right.", "duration": 5.0,
		"generation": map[string]any{"mode": "frames", "audio": false},
	}
	var calls []string
	client := &http.Client{Transport: videoRouteTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Host == "api.sandai.cn" && r.Header.Get("Authorization") != "Bearer sand-test-key" {
			t.Fatal("the frame API must use the existing Sand key")
		}
		var body string
		switch r.URL.String() {
		case base + arkTasks:
			var request struct {
				Content []struct {
					Image map[string]string `json:"image_url"`
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			if len(request.Content) != 3 || request.Content[1].Image["url"] != first || request.Content[2].Image["url"] != last {
				t.Fatalf("Sand asset IDs and public frame URLs should pass through: %+v", request)
			}
			body = `{"id":"100"}`
		case base + arkTasks + "/100":
			body = `{"id":"100","status":"succeeded","content":{"video_url":"https://media.example.invalid/out.mp4"}}`
		case base + "/v2/generations/99":
			body = `{"id":"99","status":"succeeded","output":{"videoUrl":"https://media.example.invalid/out.mp4"}}`
		case "https://media.example.invalid/out.mp4":
			body = "\x00\x00\x00\x10ftypisom"
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	ctx, mediaDir := context.Background(), t.TempDir()
	var checkpoint map[string]any
	result, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{
		OnCreated: func(remote map[string]any) { checkpoint = remote },
	})
	if err != nil || result["generatedAudio"] != false || result["remoteTaskId"] != "100" || checkpoint["sandArkFrames"] != true {
		t.Fatalf("frame generation did not preserve the audio setting or API checkpoint: %v, %v, %v", result, checkpoint, err)
	}
	if _, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{Resume: checkpoint}); err != nil {
		t.Fatalf("resume the Ark frame task: %v", err)
	}
	legacyBody, err := videoRequestForRoute(nil, shot, cfg, scenePlacementCaption, sandVideoRoute{})
	if err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{"id": "99", "fingerprint": GenerationFingerprint(base, legacyBody), "scenePlacementVersion": int(scenePlacementCaption)}
	if _, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{Resume: legacy}); err != nil {
		t.Fatalf("resume the older Sand task on its original API: %v", err)
	}
	want := []string{
		"POST " + arkTasks, "GET " + arkTasks + "/100", "GET /out.mp4",
		"GET " + arkTasks + "/100", "GET /out.mp4",
		"GET /v2/generations/99", "GET /out.mp4",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("unexpected submission or polling sequence: %v", calls)
	}
}

func TestSandMagiUsesBothCanvasAudioSamplesWithOriginalDirections(t *testing.T) {
	const base = "https://api.sand.ai"
	const publicBase = "https://media.example.invalid"
	const localName = "11111111111111111111111111111111.wav"
	const cdnName = "22222222222222222222222222222222.mp3"
	const localAsset = "asset://9223372036854775806"
	const cdnAsset = "asset://9223372036854775807"
	mediaDir := t.TempDir()
	// The transport verifies the multipart contract; no audio is generated here.
	fixtures := map[string]string{localName: "sample for 陈晓燕", cdnName: "sample for 林小满"}
	for name, content := range fixtures {
		if err := os.WriteFile(filepath.Join(mediaDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := storage.FromConfig(storage.Config{
		Kind: "cos", Endpoint: "cos.ap-guangzhou.myqcloud.com", Bucket: "test-bucket",
		AccessKeyID: "test", AccessKeySecret: "test", PublicBase: publicBase,
	})
	if err != nil {
		t.Fatal(err)
	}
	previous := storage.Default()
	t.Cleanup(func() { storage.SetDefault(previous) })
	storage.SetDefault(sandAudioFixtureStorage{Driver: store})
	cfg := &Config{
		Mode: "live", VideoProvider: "seedance", VideoAPIStyle: "sand", VideoModel: "magi-2",
		VideoBase: base, VideoKey: "sand-test-key", VideoResolution: "1080p", VideoTimeout: 1000, VideoPollMs: 1,
	}
	const dialogue = "0–6 秒陈晓燕说：“妹子，你也找地方？”\n6–14 秒林小满回答：“嗯，我也刚到。”"
	const directions = "图片1参考开场构图。陈晓燕声音参考音频1，林小满声音参考音频2。"
	cdnAudio := storage.RemoteURL("/media/" + cdnName)
	if cdnAudio == "" || !strings.HasPrefix(cdnAudio, publicBase+"/") {
		t.Fatal("the fixture must use the configured media CDN")
	}
	shot := map[string]any{
		"canvasNode": true, "description": directions + "\n" + dialogue, "duration": 14.0,
		"generation":      map[string]any{"mode": "reference", "audio": true},
		"referenceImages": []string{"https://example.invalid/still.png"},
		"canvasVoiceReferences": []map[string]any{
			{"kind": "audio-mention", "name": "素材一", "url": "/media/" + localName},
			{"kind": "audio", "name": "林小满", "url": cdnAudio},
		},
	}
	var calls []string
	client := &http.Client{Transport: videoRouteTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Host == "api.sand.ai" && r.Header.Get("Authorization") != "Bearer sand-test-key" {
			t.Fatal("the asset and generation endpoints must use the same Sand account")
		}
		status, reply := http.StatusOK, ""
		switch r.URL.String() {
		case base + "/v1/assets":
			reader, err := r.MultipartReader()
			if err != nil {
				t.Fatal(err)
			}
			part, err := reader.NextPart()
			if err != nil || part.FormName() != "file" || fixtures[part.FileName()] == "" {
				t.Fatalf("invalid upload part: %v, %v", part, err)
			}
			data, err := io.ReadAll(part)
			if err != nil || string(data) != fixtures[part.FileName()] {
				t.Fatalf("unexpected file upload: %q, %v", data, err)
			}
			if _, err := reader.NextPart(); err != io.EOF {
				t.Fatalf("expected exactly one multipart field: %v", err)
			}
			reply = `{"id":9223372036854775806}`
			if part.FileName() == cdnName {
				reply = `{"id":9223372036854775807}`
			}
		case base + "/v2/generations":
			var body struct {
				Model         string
				GenerateAudio *bool
				EnhancePrompt *bool
				Parts         []map[string]any
				Duration      int
				AspectRatio   string
				Resolution    string
			}
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Model != "magi-2" || body.GenerateAudio == nil || !*body.GenerateAudio || body.EnhancePrompt != nil ||
				len(body.Parts) != 4 || body.Duration != 14 || body.AspectRatio != "16:9" || body.Resolution != "1080p" || body.Parts[1]["type"] != "reference_image" {
				t.Fatalf("incorrect Sand request: %+v", body)
			}
			for i, asset := range []string{localAsset, cdnAsset} {
				part := body.Parts[i+2]
				audio, _ := part["audio"].(map[string]any)
				if part["type"] != "reference_audio" || len(part) != 2 || audio["url"] != asset || len(audio) != 1 {
					t.Fatalf("audio IDs must preserve upload order and decimal precision: %+v", part)
				}
			}
			prompt := strOf(body.Parts[0]["text"])
			if !strings.Contains(prompt, directions+"\n"+dialogue) || !strings.Contains(prompt, "林小满声音参考：@音频2") ||
				strings.Contains(prompt, "声线、节奏或声音特征") {
				t.Fatalf("the requested speaker/voice bindings must survive unchanged: %s", prompt)
			}
			status, reply = http.StatusAccepted, `{"id":"101"}`
		case base + "/v2/generations/101":
			reply = `{"id":"101","status":"succeeded","output":{"videoUrl":"https://media.example.invalid/out.mp4"}}`
		case "https://media.example.invalid/out.mp4":
			reply = "\x00\x00\x00\x10ftypisom"
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	ctx := context.Background()
	var checkpoint map[string]any
	result, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{
		OnCreated: func(remote map[string]any) { checkpoint = remote },
	})
	if err != nil || result["generatedAudio"] != true || checkpoint["sandNamedAudioReferences"] != true || checkpoint["sandDefaultPromptEnhancement"] != true {
		t.Fatalf("generation did not save the audio request version: %v, %v, %v", result, checkpoint, err)
	}
	if _, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{Resume: checkpoint}); err != nil {
		t.Fatalf("resume the new audio request: %v", err)
	}
	previousBody, err := videoRequestForRoute(nil, shot, cfg, scenePlacementCaption, sandVideoRoute{
		audioPrompt: sandAudioNamedReferences, resumeWithoutEnhancement: true,
	})
	if err != nil || previousBody["enhancePrompt"] != false {
		t.Fatalf("could not reconstruct the request with enhancement disabled: %v, %v", previousBody, err)
	}
	previousCheckpoint := map[string]any{"id": "101", "fingerprint": GenerationFingerprint(base, previousBody),
		"scenePlacementVersion": int(scenePlacementCaption), "sandAudioReferencePrompt": true, "sandNamedAudioReferences": true}
	if _, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{Resume: previousCheckpoint}); err != nil {
		t.Fatalf("resume the previous request with enhancement disabled: %v", err)
	}
	descriptiveBody, err := videoRequestForRoute(nil, shot, cfg, scenePlacementCaption, sandVideoRoute{
		audioPrompt: sandAudioDescriptiveNotes, resumeWithoutEnhancement: true,
	})
	if err != nil || descriptiveBody["enhancePrompt"] != false {
		t.Fatalf("could not reconstruct the earlier descriptive request: %v, %v", descriptiveBody, err)
	}
	descriptiveCheckpoint := map[string]any{"id": "101", "fingerprint": GenerationFingerprint(base, descriptiveBody),
		"scenePlacementVersion": int(scenePlacementCaption), "sandAudioReferencePrompt": true}
	if _, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{Resume: descriptiveCheckpoint}); err != nil {
		t.Fatalf("resume the descriptive audio request: %v", err)
	}
	oldBody, err := videoRequestForRoute(nil, shot, cfg, scenePlacementCaption, sandVideoRoute{audioPrompt: sandAudioGenericSummary})
	if err != nil || oldBody["enhancePrompt"] != nil {
		t.Fatalf("could not reconstruct the earlier request for comparison: %v, %v", oldBody, err)
	}
	oldCheckpoint := map[string]any{"id": "101", "fingerprint": GenerationFingerprint(base, oldBody), "scenePlacementVersion": int(scenePlacementCaption)}
	if _, err := GenerateVideo(ctx, client, cfg, "", mediaDir, nil, shot, VideoOptions{Resume: oldCheckpoint}); err != nil {
		t.Fatalf("resume the previous audio request: %v", err)
	}
	if !slices.Equal(calls, []string{
		"POST /v1/assets", "POST /v1/assets", "POST /v2/generations", "GET /v2/generations/101", "GET /out.mp4",
		"GET /v2/generations/101", "GET /out.mp4", "GET /v2/generations/101", "GET /out.mp4",
		"GET /v2/generations/101", "GET /out.mp4", "GET /v2/generations/101", "GET /out.mp4",
	}) {
		t.Fatalf("new and previous tasks must resume without uploading or submitting again: %v", calls)
	}
}
