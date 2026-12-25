package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

type seedAudioTestTransport func(*http.Request) (*http.Response, error)

func (transport seedAudioTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestProjectSeedAudioGenerationSavesPlayableResult(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " required to test playable media")
		}
	}
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.wav")
	if output, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", fixture).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, output)
	}
	wav, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	const dialogue = "走，今天我请客，咱们好好吃一顿！"
	for _, mode := range []string{"whole", "episodic"} {
		t.Run(mode, func(t *testing.T) {
			cfg := &provider.Config{Mode: "live", SpeechBase: "https://ark.cn-beijing.volces.com/api/v3", SpeechKey: "shared-speech-key", SpeechModel: "minimax-speech-2.8-hd"}
			audioURL := "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/audio.wav"
			client := &http.Client{Transport: seedAudioTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() == audioURL {
					if r.Header.Get("Authorization") != "" {
						t.Fatal("generation key leaked to the file download")
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(wav))}, nil
				}
				var body struct {
					Model   string
					Content []map[string]any
				}
				if r.URL.Path != "/api/v3/contents/generations" || r.Header.Get("Authorization") != "Bearer shared-speech-key" || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Fatalf("not the shared Seed-Audio HTTP request: %s", r.URL)
				}
				if body.Model != provider.SeedAudioModelID || len(body.Content) != 3 || body.Content[0]["text"] != dialogue || body.Content[1]["role"] != "reference_audio" || body.Content[2]["role"] != "reference_video" {
					t.Fatalf("unexpected project audio prompt and references: %+v", body.Content)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"content":{"audios":[{"url":"` + audioURL + `"}]}}`))}, nil
			})}
			asset := map[string]any{"id": "role", "kind": "character", "name": "角色"}
			project := map[string]any{"creationMode": mode, "assets": []any{asset}}
			e := &Executor{RT: provider.NewRuntime(cfg), Client: client, MediaDir: dir}
			result, err := e.Execute(context.Background(), &model.Job{Kind: provider.VoiceDesignJob}, project, map[string]any{
				"assetId": "role", "models": map[string]any{"speech": provider.SeedAudioModelID}, "seedAudioPrompt": dialogue, "seedAudioRefs": map[string]any{
					"audio": []any{"https://example.com/sea.wav"}, "video": []any{"https://example.com/coast.mp4"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := applyVoiceDesign(asset, result, "job"); err != nil {
				t.Fatal(err)
			}
			preview := asset["seedAudioPreview"].(map[string]any)
			path, err := provider.MediaPath(str(preview["url"]), dir)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(actual, wav) || asset["voiceSample"] != nil {
				t.Fatalf("audio was not saved or replaced role reference: %+v %v", asset, err)
			}
		})
	}
}

func TestSeedAudioCharacterPreviewUsesRelayAndOfficialVoice(t *testing.T) {
	const official = "speaker://zh_female_tianmeitaozi_uranus_bigtts"
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var payload struct {
			Model   string
			Content []struct {
				Text  string
				Role  string
				Audio struct{ URL string } `json:"audio_url"`
			}
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/contents/generations" || r.Header.Get("Authorization") != "Bearer relay-key" || json.NewDecoder(r.Body).Decode(&payload) != nil {
			t.Error("role preview did not reach the relay's native route")
		}
		if payload.Model != provider.SeedAudioModelID || len(payload.Content) != 2 ||
			!strings.Contains(payload.Content[0].Text, "湖南方言") || !strings.Contains(payload.Content[0].Text, "@音频1") ||
			payload.Content[1].Role != "reference_audio" || payload.Content[1].Audio.URL != official {
			t.Errorf("unexpected character audio payload: %+v", payload)
		}
		_, _ = w.Write([]byte(`{"content":{"audios":[]}}`))
	}))
	defer upstream.Close()
	cfg := &provider.Config{Mode: "live", SpeechBase: upstream.URL + "/v1", SpeechKey: "relay-key", SpeechModel: "minimax-speech-2.8-hd", SpeechGatewayModel: "relay-legacy-alias"}
	e := &Executor{RT: provider.NewRuntime(cfg), Client: upstream.Client(), MediaDir: t.TempDir()}
	project := map[string]any{"assets": []any{map[string]any{
		"id": "role", "kind": "character", "name": "小雨", "traits": []any{"说湖南话"}, "seedAudioVoice": official,
		"speechVoice": map[string]any{"voiceId": "female-yujie"},
	}}}
	_, err := e.Execute(context.Background(), &model.Job{Kind: "speech"}, project, map[string]any{
		"assetId": "role", "preview": true, "speechText": "今天是个好日子。", "models": map[string]any{"speech": provider.SeedAudioModelID},
	})
	if requests != 1 || err == nil || !strings.Contains(err.Error(), "未返回单条生成音频") {
		t.Fatalf("expected one native request and a controlled result error: requests=%d, err=%v", requests, err)
	}
}

func TestSeedAudioDesignPreservesLegacyVoice(t *testing.T) {
	legacy := map[string]any{"voiceId": "female-yujie"}
	asset := map[string]any{"kind": "character", "speechVoice": legacy}
	if err := applyVoiceDesign(asset, map[string]any{
		"voice": map[string]any{"voiceId": "male-qn-qingse", "voice": "湖南口音的自然声线"},
		"url":   "/media/seed.mp3", "speechModel": provider.SeedAudioModelID,
	}, "job"); err != nil {
		t.Fatal(err)
	}
	preview, _ := asset["seedAudioPreview"].(map[string]any)
	if asset["speechVoice"].(map[string]any)["voiceId"] != "female-yujie" || preview["url"] != "/media/seed.mp3" {
		t.Fatalf("Seed-Audio overwrote legacy binding or failed to store its sample: %+v", asset)
	}
}
