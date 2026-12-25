package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestBonnieAudioUsesQuotedSpeechOrSeedAudioModel(t *testing.T) {
	for _, test := range []struct{ model, endpoint string }{
		{"fixture-tts", "/v1/audio/speech"},
		{provider.SeedAudioModelID, "/v1/contents/generations"},
	} {
		t.Run(test.model, func(t *testing.T) {
			request := make(chan map[string]any, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if r.Method != http.MethodPost || r.URL.Path != test.endpoint || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("unexpected audio model endpoint or payload")
				}
				request <- body
				// No audio is synthesized or downloaded in this test.
				http.Error(w, "mock audio service", http.StatusBadRequest)
			}))
			defer upstream.Close()
			cfg := &provider.Config{Mode: "live", SpeechModel: "site-default", SpeechBase: upstream.URL + "/v1",
				SpeechKey: "fixture-key", SpeechVoices: []string{provider.DefaultSpeechVoice()}}
			exec := &Executor{RT: provider.NewRuntime(cfg), Client: upstream.Client(), MediaDir: t.TempDir()}
			input := map[string]any{"models": map[string]any{"speech": test.model}, "speechText": "配音测试", "voiceId": provider.DefaultSpeechVoice()}
			if provider.IsSeedAudioModel(test.model) {
				input["seedAudioPrompt"] = "Seed-Audio 测试"
				input["voiceId"] = ""
			}
			if _, err := exec.Execute(context.Background(), &model.Job{Kind: model.JobBonnieAudio}, nil, input); err == nil {
				t.Fatal("mock failure was not returned")
			}
			select {
			case body := <-request:
				if body["model"] != test.model {
					t.Fatalf("worker did not use quoted audio model: %v", body)
				}
				if provider.IsSeedAudioModel(test.model) {
					content, _ := body["content"].([]any)
					if len(content) != 1 || content[0].(map[string]any)["text"] != "Seed-Audio 测试" {
						t.Fatalf("Seed-Audio prompt was not sent: %v", body)
					}
				} else if body["input"] != "配音测试" {
					t.Fatalf("speech text was not sent: %v", body)
				}
			default:
				t.Fatal("audio job never called the model")
			}
		})
	}
}
