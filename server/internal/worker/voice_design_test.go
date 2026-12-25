package worker

import (
	"context"
	"encoding/json"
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

func TestVoiceDesignHonorsTheSavedVoiceBeforeDescription(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " required to verify a playable sample")
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.mp3")
	if output, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", path).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v %s", err, output)
	}
	mp3, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const (
		selected  = "female-yujie"
		direction = "换成一个低沉沙哑的男声"
	)
	for _, hasBinding := range []bool{true, false} {
		name := "without binding uses description"
		if hasBinding {
			name = "selected voice skips text design"
		}
		t.Run(name, func(t *testing.T) {
			textCalls, speechCalls := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch req.URL.Path {
				case "/v1/chat/completions":
					textCalls++
					messages, _ := json.Marshal(body["messages"])
					if hasBinding || !strings.Contains(string(messages), direction) {
						t.Errorf("unexpected voice design prompt: %s", messages)
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"voice\":\"低沉沙哑的男声\",\"speed\":1,\"pitch\":-2}"}}]}`))
				case "/v1/audio/speech":
					speechCalls++
					if body["input"] != provider.VoiceSampleText || (hasBinding && (body["voice"] != selected || body["speed"] != 1.1)) {
						t.Errorf("synthesis did not use the selected settings: %+v", body)
					}
					w.Header().Set("Content-Type", "audio/mpeg")
					_, _ = w.Write(mp3)
				default:
					t.Errorf("unexpected provider request: %s", req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()
			cfg := &provider.Config{Mode: "live", SpeechBase: upstream.URL + "/v1", SpeechKey: "speech-fixture", SpeechModel: "minimax-fixture", SpeechVoices: []string{selected}}
			asset := map[string]any{"id": "actor", "kind": "character", "name": "角色"}
			if hasBinding {
				asset["speechVoice"] = map[string]any{"voiceId": selected, "speed": 1.1}
			} else {
				cfg.TextBase, cfg.TextKey, cfg.TextModel = upstream.URL+"/v1", "text-fixture", "text-fixture"
			}
			project := map[string]any{"assets": []any{asset}}
			input := map[string]any{"assetId": "actor", "voiceDirection": direction, provider.RoleVoiceBindingKey: provider.BoundRoleVoice(asset, cfg.SpeechModel).Signature()}
			e := &Executor{RT: provider.NewRuntime(cfg), Client: upstream.Client(), MediaDir: dir}
			result, err := e.Execute(context.Background(), &model.Job{Kind: provider.VoiceDesignJob}, project, input)
			if err != nil {
				t.Fatal(err)
			}
			if speechCalls != 1 || (hasBinding && textCalls != 0) || (!hasBinding && textCalls != 1) {
				t.Fatalf("text calls=%d, speech calls=%d", textCalls, speechCalls)
			}
			if err := applyVoiceDesign(asset, result, "job"); err != nil {
				t.Fatal(err)
			}
			preview := asset["speechPreview"].(map[string]any)
			if hasBinding && (preview["voiceId"] != selected || asset["voiceHistory"] != nil) {
				t.Fatalf("synthesizing the preset changed its design or history: %+v", asset)
			}
			if !hasBinding && (preview["voiceId"] == "" || preview["voiceId"] == selected || asset["voiceHistory"] == nil) {
				t.Fatalf("the unbound role did not receive the newly designed voice: %+v", asset)
			}
			if hasBinding {
				asset["speechVoice"] = map[string]any{"voiceId": "male-qn-jingying", "speed": 1.0}
				if err := applyVoiceDesign(asset, result, "job"); err == nil || provider.BoundRoleVoice(asset, cfg.SpeechModel).ID != "male-qn-jingying" {
					t.Fatal("a stale result must not change the newly selected voice")
				}
			}
		})
	}
}

func TestSelectedSeedRoleVoiceIgnoresConflictingPromptAndReferences(t *testing.T) {
	const selected = "speaker://zh_female_tianmeitaozi_uranus_bigtts"
	const conflictingPrompt = "请用另一个低沉的男声音色"
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		called = true
		var payload struct {
			Content []struct {
				Text  string
				Audio struct{ URL string } `json:"audio_url"`
			}
		}
		if json.NewDecoder(req.Body).Decode(&payload) != nil || len(payload.Content) != 2 || payload.Content[1].Audio.URL != selected ||
			strings.Contains(payload.Content[0].Text, conflictingPrompt) || !strings.Contains(payload.Content[0].Text, provider.VoiceSampleText) {
			t.Errorf("Seed-Audio did not receive only the selected voice and neutral sample text: %+v", payload)
		}
		_, _ = w.Write([]byte(`{"content":{"audios":[]}}`))
	}))
	defer upstream.Close()
	cfg := &provider.Config{Mode: "live", SpeechBase: upstream.URL + "/v1", SpeechKey: "test-key", SpeechModel: provider.SeedAudioModelID}
	e := &Executor{RT: provider.NewRuntime(cfg), Client: upstream.Client(), MediaDir: t.TempDir()}
	asset := map[string]any{"id": "actor", "kind": "character", "seedAudioVoice": selected}
	_, err := e.Execute(context.Background(), &model.Job{Kind: provider.VoiceDesignJob}, map[string]any{"assets": []any{asset}}, map[string]any{
		"assetId": "actor", "seedAudioPrompt": conflictingPrompt,
		"seedAudioRefs": map[string]any{"audio": []any{"https://example.test/conflicting.wav"}},
	})
	if !called || err == nil || !strings.Contains(err.Error(), "未返回单条生成音频") {
		t.Fatalf("expected a fixed-voice request and controlled result error: %v", err)
	}
}
