package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestVoiceDesignCreatesAndStoresReferenceSample(t *testing.T) {
	ffmpeg := os.Getenv("FFMPEG_PATH")
	if ffmpeg == "" {
		var err error
		ffmpeg, err = exec.LookPath("ffmpeg")
		if err != nil {
			t.Skip("ffmpeg is required to create the test audio")
		}
	}
	ctx := context.Background()
	audio, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.3", "-f", "mp3", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			payload, _ := json.Marshal(request["messages"])
			if !strings.Contains(string(payload), "声音沉静") {
				t.Error("character profile missing from design request")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"voice\":\"低沉平稳的女声\",\"speed\":1,\"pitch\":0,\"style\":\"沉稳\",\"reason\":\"咖啡师吐字清楚\"}"}}],"usage":{"prompt_tokens":200,"completion_tokens":30}}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/audio/speech") && request["input"] == provider.VoiceSampleText {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(audio)
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	base := upstream.URL + "/provider/v1"
	cfg := &provider.Config{Mode: "live", TextProvider: "compatible", TextModel: "text", TextKey: "test", TextBase: base, TextMaxTokens: 500,
		SpeechModel: "voice", SpeechKey: "test", SpeechBase: base, SpeechVoices: []string{"test-voice"}}
	executor := Executor{RT: provider.NewRuntime(cfg), Client: upstream.Client(), FFmpeg: ffmpeg, MediaDir: t.TempDir()}
	asset := map[string]any{"id": "actor", "kind": "character", "name": "小岚", "description": "咖啡师，声音沉静。"}
	project := map[string]any{"assets": []any{asset}}
	result, err := executor.Execute(ctx, &model.Job{Kind: provider.VoiceDesignJob}, project, map[string]any{"assetId": "actor"})
	if err != nil {
		t.Fatal(err)
	}
	if err := applyVoiceDesign(asset, result, "job"); err != nil {
		t.Fatal(err)
	}
	sample := asset["voiceSample"].(map[string]any)
	voice := asset["speechVoice"].(map[string]any)
	if _, err := provider.MediaFile(str(sample["url"]), executor.MediaDir); err != nil {
		t.Fatal(err)
	}
	if sample["name"] != provider.VoiceSampleName || voice["voice"] != "低沉平稳的女声" || floatOf(result["usage"].(map[string]any)["prompt_tokens"]) != 200 {
		t.Fatalf("voice sample or usage missing from result: %#v", result)
	}
}
