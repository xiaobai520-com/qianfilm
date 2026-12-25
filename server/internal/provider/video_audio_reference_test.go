package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanvasAudioReferenceUsesTheSelectedPlatformContract(t *testing.T) {
	const sample = "https://media.example.invalid/voice.wav"
	for _, tc := range []struct {
		name, model, style, resolution, label string
		beatAPI                               bool
	}{
		{"Sand", "magi-2", "sand", "1080p", "@音频1", false},
		{"Ark", "doubao-seedance-2-5-flash-261115", "native", "720p", "音频1", false},
		{"Yuanjet Ark", "doubao-seedance-2-5-260628", "yuanjet", "720p", "音频1", false},
		{"Yuanjet cdance", "cdance2.5-0807", "yuanjet", "720p", "音频1", false},
		{"Yuanjet MiniMax", "minimax-h3", "yuanjet", "768p", "音频1", false},
		{"DashScope HappyWan", "happywan", "native", "720p", "@音频1", false},
		{"BeatAPI MAGI", "magi-2", "native", "1080p", "@audio1", true},
		{"BeatAPI Muse", "muse-video-2", "native", "720p", "@Audio1", true},
		{"BeatAPI Seedance", "seedance-2.6", "native", "720p", "@audio1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{VideoModel: tc.model, VideoProvider: "seedance", VideoAPIStyle: tc.style, VideoResolution: tc.resolution}
			if tc.beatAPI {
				cfg.VideoProvider, cfg.BeatAPIKey = BeatAPIProvider, "test-key"
			}
			shot := map[string]any{
				"canvasNode": true, "description": "使用＠声音素材的音色。", "duration": 5.0,
				"generation":            map[string]any{"mode": "reference", "audio": false},
				"canvasVoiceReferences": []map[string]any{{"kind": "audio-mention", "name": "声音素材", "url": sample}},
				"canvasAudioNames":      map[string]string{"声音素材": sample},
			}
			body, err := VideoRequestBody(nil, shot, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if tc.style == "yuanjet" {
				body, err = yuanjetVideoRequestWithConfig(body, cfg)
				if err != nil {
					t.Fatal(err)
				}
			}
			slots := bodyAudioSlots(body)
			if len(slots) != 1 || slots[0].get() != sample {
				t.Fatalf("audio-only reference was missing or duplicated: %+v", body)
			}
			var prompt string
			var audio any
			switch {
			case tc.beatAPI:
				prompt, audio = strOf(body["prompt"]), body["generate_audio"]
				if urls := stringsOfAny(body["reference_audios"]); len(urls) != 1 || urls[0] != sample {
					t.Fatalf("wrong BeatAPI audio field: %+v", body)
				}
			case tc.style == "sand":
				prompt, audio = strOf(shotMapsOf(body["parts"])[0]["text"]), body["generateAudio"]
			case tc.model == "happywan":
				input := body["input"].(map[string]any)
				parameters := body["parameters"].(map[string]any)
				prompt, audio = strOf(input["prompt"]), parameters["audio"]
				if parameters["reference_task_type"] != "reference" {
					t.Fatalf("HappyWan did not select reference mode: %+v", parameters)
				}
			default:
				prompt, audio = strOf(body["prompt"]), body["generate_audio"]
				if content := shotMapsOf(body["content"]); len(content) > 0 {
					prompt = strOf(content[0]["text"])
				}
				if tc.model == "minimax-h3" {
					audio = true // this existing gateway lane always generates audio
				}
			}
			if !strings.Contains(prompt, "使用"+tc.label+"的音色。") || strings.Contains(prompt, "＠声音素材") ||
				audio != (tc.model == "minimax-h3") {
				t.Fatalf("wrong prompt binding or output audio setting: %v, %s", audio, prompt)
			}
		})
	}
}

func TestLocalVideoAudioFollowsTheAdaptersSupportedTransport(t *testing.T) {
	const name = "11111111111111111111111111111111.wav"
	const ref = "/media/" + name
	mediaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaDir, name), []byte("RIFF\x08\x00\x00\x00WAVEdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"happywan", "doubao-seedance-2-5-260628"} {
		cfg := &Config{VideoModel: model, VideoProvider: "seedance", VideoAPIStyle: "native", VideoResolution: "720p"}
		shot := map[string]any{
			"canvasNode": true, "description": "人物说话。", "duration": 5.0,
			"generation":            map[string]any{"mode": "reference"},
			"canvasVoiceReferences": []map[string]any{{"kind": "audio-reference", "url": ref}},
		}
		body, err := VideoRequestBody(nil, shot, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := prepareVideoAudio(context.Background(), body, mediaDir, false); err == nil {
			t.Fatal("a URL-only adapter must reject a private audio path before submitting")
		}
		if err := prepareVideoAudio(context.Background(), body, mediaDir, true); err != nil {
			t.Fatal(err)
		}
		if slots := bodyAudioSlots(body); len(slots) != 1 || !strings.HasPrefix(slots[0].get(), "data:audio/wav;base64,") {
			t.Fatalf("local WAV was not attached inline for %s: %+v", model, body)
		}
	}
}

func TestCanvasAudioReferenceHonorsVisualRequirementsAndDisabledRoutes(t *testing.T) {
	const sample = "https://media.example.invalid/voice.wav"
	for _, tc := range []struct {
		model, provider, style, resolution, want string
	}{
		{"doubao-seedance-2-0-260128", "seedance", "native", "720p", "参考图或一段参考视频"},
		{"seedance-2.5-flash", BeatAPIProvider, "native", "720p", "至少一张参考图或一段参考视频"},
		{"minimax-h3", BeatAPIProvider, "native", "768p", "至少一张参考图或一段参考视频"},
		{"magi-2", "seedance", "yuanjet", "1080p", "不支持参考音频"},
		{"wan2.7-t2v", "dashscope", "native", "720p", "不支持参考音频"},
	} {
		t.Run(tc.provider+"/"+tc.model, func(t *testing.T) {
			cfg := &Config{VideoModel: tc.model, VideoProvider: tc.provider, VideoAPIStyle: tc.style, VideoResolution: tc.resolution, BeatAPIKey: "test-key"}
			shot := map[string]any{
				"canvasNode": true, "description": "角色开口。", "duration": 5.0,
				"generation":            map[string]any{"mode": "reference"},
				"canvasVoiceReferences": []map[string]any{{"kind": "audio-reference", "url": sample}},
			}
			if _, err := VideoRequestBody(nil, shot, cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted error %q before submission, got %v", tc.want, err)
			}
			if cfg.VideoModelAllowsReference(tc.model, "audio") {
				shot["referenceImages"] = []string{"https://media.example.invalid/image.png"}
				if _, err := VideoRequestBody(nil, shot, cfg); err != nil {
					t.Fatalf("the same sample with a visual reference should work: %v", err)
				}
			}
		})
	}
}
