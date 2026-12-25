package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"qianfilm/internal/provider"
)

func TestSandStoryboardSegmentBindsTheRoleSampleInPreviewAndRequest(t *testing.T) {
	const sample = "https://media.example.invalid/lin-voice.mp3"
	const dialogue = "这个……怎么走呢。"
	const oldAudioLine = "音频1用于参考音色与声音内容。"
	const oldVoiceLine = "音频1：只参考角色「林小满」（参考图1）说话的音色。"
	const voiceLine = "林小满声音参考：@音频1"
	const header = "参考音频使用说明："
	character := map[string]any{
		"id": "role", "kind": "character", "name": "林小满", "image": "https://media.example.invalid/lin.png",
		"voiceSample": map[string]any{"url": sample, "name": "林小满样音"},
	}
	project := map[string]any{"ratio": "9:16", "assets": []any{
		character,
		map[string]any{"id": "station", "kind": "scene", "name": "广东某火车站出站口", "image": "https://media.example.invalid/station.png"},
		map[string]any{"id": "note", "kind": "prop", "name": "地址纸条", "image": "https://media.example.invalid/note.png"},
	}}
	group := []map[string]any{
		{"duration": 2.0, "description": "林小满走出站口。", "assetIds": []any{"role", "station", "note"}},
		{"duration": 2.0, "description": "她低头展开纸条。"},
		{"duration": 3.0, "description": "她左右张望。", "dialogue": "林小满：" + dialogue,
			"staging": map[string]any{"speech": []any{map[string]any{
				"speakerId": "role", "speaker": "林小满", "text": dialogue, "start": 0.6, "end": 2.4, "mode": "onscreen",
			}}}},
		{"duration": 2.0, "description": "她提箱走了几步。"},
		{"duration": 3.0, "description": "她捏紧手里的纸条。"},
	}
	shotIDs, shots := make([]any, 0, len(group)), make([]any, 0, len(group))
	for i, shot := range group {
		id := "shot-" + strconv.Itoa(i+1)
		shot["id"] = id
		shotIDs, shots = append(shotIDs, id), append(shots, shot)
	}
	episode := map[string]any{"shots": shots, "videoSegments": []any{shotIDs}}
	cfg := &provider.Config{Mode: "live", VideoProvider: "seedance", VideoAPIStyle: "sand", VideoModel: "magi-2",
		VideoResolution: "1080p", VideoBase: "https://api.sandai.cn", VideoKey: "test-key"}
	target, count := SegmentTargetForPrompt(project, episode, "shot-1", "shot-1", cfg)
	if count != len(group) {
		t.Fatalf("expected all five subshots, got %d", count)
	}
	preview, err := provider.VideoPromptForShot(project, target, cfg)
	if err != nil {
		t.Fatal(err)
	}
	body, err := provider.VideoRequestBody(project, target, cfg)
	if err != nil {
		t.Fatal(err)
	}
	parts, _ := body["parts"].([]map[string]any)
	var imageURLs []string
	var audioURLs []string
	for _, part := range parts {
		switch part["type"] {
		case "reference_image":
			imageURLs = append(imageURLs, str(part["image"].(map[string]any)["url"]))
		case "reference_audio":
			audioURLs = append(audioURLs, str(part["audio"].(map[string]any)["url"]))
		}
	}
	_, overridesEnhancement := body["enhancePrompt"]
	if len(parts) != 5 || len(imageURLs) != 3 || !slices.Equal(audioURLs, []string{sample}) || overridesEnhancement ||
		body["generateAudio"] != true || body["duration"] != 12 || body["aspectRatio"] != "9:16" {
		t.Fatalf("wrong MAGI-2 reference-mode request: %+v", body)
	}
	audioNotes, visualPrompt, _ := strings.Cut(preview.Text, "\n\n")
	if preview.Text != parts[0]["text"] || !strings.HasPrefix(audioNotes, header) ||
		!strings.Contains(audioNotes, "\n"+voiceLine+"\n") || strings.Contains(audioNotes, "参考图") ||
		!strings.Contains(visualPrompt, "参考图1是林小满") ||
		!strings.Contains(preview.Text, "4.6–6.4秒") || !strings.Contains(preview.Text, dialogue) ||
		!strings.Contains(preview.Text, "未明确指定配乐时，无背景音乐") || strings.Contains(preview.Text, oldAudioLine) {
		t.Fatalf("preview and request must bind the named speaker and retain the dialogue timing: %s", preview.Text)
	}
	if len(preview.References) != 4 || preview.References[3].Index != 1 || preview.References[3].Name != "林小满" || preview.References[3].URL != sample || preview.References[3].PreviewOnly {
		t.Fatalf("preview should label the same playable sample as the request: %+v", preview.References)
	}
	wantBody, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	submits := 0
	client := &http.Client{Transport: seedAudioTestTransport(func(r *http.Request) (*http.Response, error) {
		submits++
		if r.Method != http.MethodPost || r.URL.String() != cfg.VideoBase+"/v2/generations" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		wire, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(wire, wantBody) {
			t.Fatalf("the worker's submitted JSON differs from the previewed request: %s, %v", wire, err)
		}
		return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"test captured request"}}`))}, nil
	})}
	executor := &Executor{RT: provider.NewRuntime(cfg), Client: client, MediaDir: t.TempDir()}
	if _, err := executor.executeVideo(context.Background(), project, episode, map[string]any{"segmentId": "shot-1"}); err == nil || submits != 1 {
		t.Fatalf("expected one storyboard submission to the mock provider: %d, %v", submits, err)
	}

	// Saving a full prompt must not keep stale audio instructions or duplicate them.
	previousPrompt := strings.Replace(preview.Text, voiceLine, oldVoiceLine, 1) + "\n\n" + oldAudioLine
	target["direction"] = map[string]any{provider.PromptOverrideKey: previousPrompt}
	saved, err := provider.VideoPromptForShot(project, target, cfg)
	if err != nil || saved.Stale || strings.Count(saved.Text, header) != 1 || !strings.Contains(saved.Text, voiceLine) ||
		strings.Contains(saved.Text, oldAudioLine) || strings.Contains(saved.Text, oldVoiceLine) {
		t.Fatalf("saved prompt kept duplicated or stale audio notes: %+v, %v", saved, err)
	}
	delete(character, "voiceSample")
	removed, err := provider.VideoRequestBody(project, target, cfg)
	if err != nil {
		t.Fatal(err)
	}
	withoutSample, _ := removed["parts"].([]map[string]any)
	if len(withoutSample) != 4 || removed["enhancePrompt"] != nil || strings.Contains(str(withoutSample[0]["text"]), header) ||
		strings.Contains(str(withoutSample[0]["text"]), oldAudioLine) || !strings.Contains(str(withoutSample[0]["text"]), dialogue) {
		t.Fatalf("removing a role sample must keep the dialogue and clear its old audio binding: %+v", removed)
	}
}
