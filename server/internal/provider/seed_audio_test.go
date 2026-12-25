package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSeedAudioGeneratesAndSavesMP3(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is needed to make a test MP3")
	}
	if _, err := exec.LookPath(cfgFFprobe()); err != nil {
		t.Skip("ffprobe is needed to validate the result")
	}
	mediaDir := t.TempDir()
	fixture := filepath.Join(mediaDir, "fixture.mp3")
	if output, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=500:duration=1", fixture).CombinedOutput(); err != nil {
		t.Fatalf("prepare fixture: %v %s", err, output)
	}
	mp3, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	const prompt = "先播放轻柔背景音乐，然后人物用 @音频1 的音色说：好久不见。"
	const endpoint = "https://ark.cn-beijing.volces.com/api/v3/contents/generations"
	const resultURL = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/Audio/result.mp3"
	requests := 0
	client := &http.Client{Transport: generationTestTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		switch req.URL.String() {
		case endpoint:
			var body struct {
				Model        string
				OutputFormat string `json:"output_format"`
				Content      []map[string]any
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer test-seed-key" || body.Model != SeedAudioModelID ||
				body.OutputFormat != "mp3" || len(body.Content) != 2 || body.Content[0]["text"] != prompt ||
				body.Content[1]["role"] != "reference_audio" || body.Content[1]["audio_url"].(map[string]any)["url"] != "speaker://voice-demo" {
				t.Fatalf("unexpected Ark request: %+v", body)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"content":{"audios":[{"url":"` + resultURL + `"}]},"usage":{"duration_ms":1000}}`))}, nil
		case resultURL:
			if req.Method != http.MethodGet || req.Header.Get("Authorization") != "" {
				t.Fatal("result download must be a credential-free GET")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(mp3)))}, nil
		default:
			t.Fatalf("unexpected request URL: %s", req.URL)
			return nil, nil
		}
	})}
	cfg := &Config{Mode: "live", SpeechModel: SeedAudioModelID, SpeechBase: "https://ark.cn-beijing.volces.com/api/v3", SpeechKey: "test-seed-key"}
	if !cfg.SpeechReady() {
		t.Fatalf("dedicated Seed-Audio config was not considered ready: %v", cfg.SpeechIssues())
	}
	result, err := GenerateSpeech(context.Background(), client, cfg, "", mediaDir, prompt, "speaker://voice-demo", 1, 0)
	if err != nil || requests != 2 {
		t.Fatalf("generation failed: requests=%d %v", requests, err)
	}
	file, err := MediaPath(strOf(result["url"]), mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || !isMP3(data) {
		t.Fatalf("generated MP3 was not saved: %v", err)
	}
}

func TestSeedAudioReferenceModesUseDocumentedRoles(t *testing.T) {
	const image = "https://media.example/portrait.png"
	const sound = "https://media.example/voice.wav"
	const video = "https://media.example/scene.mp4"
	for _, tt := range []struct {
		name  string
		refs  SeedAudioReferences
		roles []string
	}{
		{"text", SeedAudioReferences{}, nil},
		{"image", SeedAudioReferences{Images: []string{image}}, []string{"reference_image"}},
		{"audio", SeedAudioReferences{Audio: []string{sound}}, []string{"reference_audio"}},
		{"video", SeedAudioReferences{Videos: []string{video}}, []string{"reference_video"}},
		{"video-and-audio", SeedAudioReferences{Videos: []string{video}, Audio: []string{sound}}, []string{"reference_audio", "reference_video"}},
		{"invalid-mixed-image", SeedAudioReferences{Images: []string{image}, Audio: []string{sound}}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			client := &http.Client{Transport: generationTestTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				var body struct{ Content []map[string]any }
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if len(body.Content) == 0 || body.Content[0]["type"] != "text" {
					t.Fatalf("missing text part: %+v", body)
				}
				var roles []string
				for _, part := range body.Content[1:] {
					roles = append(roles, strOf(part["role"]))
				}
				if !slices.Equal(roles, tt.roles) {
					t.Fatalf("got roles %v, want %v", roles, tt.roles)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"content":{"audios":[]}}`))}, nil
			})}
			cfg := &Config{Mode: "live", SpeechModel: SeedAudioModelID, SpeechBase: "https://ark.cn-beijing.volces.com", SpeechKey: "test"}
			_, err := GenerateSeedAudio(context.Background(), client, cfg, t.TempDir(), "生成雨声和人物对白", "", 1, 0, tt.refs)
			if tt.name == "invalid-mixed-image" {
				if requests != 0 || err == nil || !strings.Contains(err.Error(), "单独接收") {
					t.Fatalf("invalid combination reached upstream: %d %v", requests, err)
				}
			} else if requests != 1 || err == nil || !strings.Contains(err.Error(), "未返回单条") {
				t.Fatalf("native request not reached: %d %v", requests, err)
			}
		})
	}
}

func TestLocalSeedAudioVideoLinkExpiresWithTask(t *testing.T) {
	dir := t.TempDir()
	const filename = "11111111111111111111111111111111.mp4"
	if err := os.WriteFile(filepath.Join(dir, filename), []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	link, err := seedAudioReferenceURL(ctx, &Config{PublicOrigin: "https://qianfilm.example"}, "/media/"+filename, "video", dir)
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Base(link)
	get := func(token string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, link, nil)
		req.Header.Set("Range", "bytes=0-1")
		ServeSeedAudioReference(res, req, token)
		return res
	}
	if res := get(token); res.Code != http.StatusPartialContent || res.Body.String() != "vi" {
		t.Fatalf("range response: %d %s", res.Code, res.Body.String())
	}
	if res := get("unissued"); res.Code != http.StatusNotFound {
		t.Fatalf("unissued token returned %d", res.Code)
	}
	cancel()
	if res := get(token); res.Code != http.StatusNotFound {
		t.Fatalf("revoked token returned %d", res.Code)
	}
}

func TestSeedAudioUsesSharedSpeechConnection(t *testing.T) {
	cfg := &Config{
		SpeechModel: SeedAudioModelID, SpeechBase: "https://gateway.example/v1", SpeechKey: "old-key",
		SeedAudioBase: "https://ark.cn-beijing.volces.com/api/v3",
	}
	endpoint, key, err := cfg.seedAudioEndpoint()
	if err != nil || endpoint != "https://gateway.example/v1/contents/generations" || key != "old-key" {
		t.Fatalf("Seed-Audio did not use the shared speech connection: %s %v", endpoint, err)
	}
}

func TestYuanjetSeedAudioUsesNativePathAndExistingCredentials(t *testing.T) {
	const origin = "https://api.yuanjet.com"
	const native = origin + "/api/v3/contents/generations"
	for _, base := range []string{origin, origin + "/v1/", origin + "/v1/models", origin + "/v1/audio/speech", origin + "/v1/contents/generations", native} {
		cfg := &Config{SpeechModel: SeedAudioModelID, SpeechBase: base, SpeechKey: "relay-key"}
		endpoint, key, err := cfg.seedAudioEndpoint()
		if err != nil || endpoint != native || key != cfg.SpeechKey || cfg.SpeechBase != base {
			t.Fatalf("wrong native endpoint for %s: %s (%v)", base, endpoint, err)
		}
	}
	const custom = origin + "/custom/contents/generations"
	cfg := &Config{SpeechBase: custom, SpeechKey: "relay-key"}
	if endpoint, _, err := cfg.seedAudioEndpoint(); err != nil || endpoint != custom {
		t.Fatalf("explicit nonstandard path was overridden: %s (%v)", endpoint, err)
	}
	if got := SpeechAPIBase(origin + "/v1"); got != origin+"/v1" {
		t.Fatalf("ordinary TTS prefix was changed: %s", got)
	}
}
