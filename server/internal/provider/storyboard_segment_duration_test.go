package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestReidentifyFourSecondSegmentWithoutReplanningEpisode(t *testing.T) {
	cfg := &Config{
		Mode: "live", TextProvider: "compatible", TextBase: "https://example.com/v1", TextKey: "test", TextModel: "test-text",
		VideoProvider: "seedance", VideoModel: "doubao-seedance-2-5-260628", TextMaxTokens: 8192,
	}
	const prompt = "四秒内门口有人挥手"
	project := map[string]any{"duration": 180, "creationMode": "whole"}
	prior := map[string]any{"id": "prior", "description": "上一段", "duration": 4, "video": "/media/previous.mp4"}
	next := map[string]any{"id": "next", "description": "下一段", "duration": 4, "video": "/media/next.mp4"}
	next2 := map[string]any{"id": "next2", "description": "下一段第二镜", "duration": 2}
	episode := map[string]any{
		"shots":         []any{prior, map[string]any{"id": "short", "description": "旧的四秒分镜", "duration": 4}, next, next2},
		"videoSegments": []any{[]any{"prior"}, []any{"next", "next2"}},
	}
	calls := 0
	client := &http.Client{Transport: generationTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), prompt) || !strings.Contains(string(body), "4 秒") {
			t.Fatalf("scoped prompt or duration changed: %s", body)
		}
		content := `{"shots":[{"description":"在门口自然挥手","duration":4}],"segmentStarts":[1]}`
		response, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(response)))}, nil
	})}
	options := map[string]any{"promptSource": prompt, "shotTiming": map[string]any{"minSeconds": 4, "maxSeconds": 15}}
	result, err := GenerateStoryboardSegment(context.Background(), client, cfg, project, episode, options, &SegmentScope{ShotIDs: []string{"short"}})
	if err != nil || calls != 1 {
		t.Fatalf("short segment did not reach the model: %v (%d calls)", err, calls)
	}
	shots := shotMapsOf(result["shots"])
	if len(shots) != 4 || shots[1]["id"] == "short" || intOf(shots[1]["duration"]) != 4 || shots[0]["video"] != prior["video"] || shots[2]["video"] != next["video"] {
		t.Fatalf("segment length changed or neighboring footage was lost: %+v", shots)
	}
	segments, _ := result["videoSegments"].([]any)
	if len(segments) != 3 || len(segments[2].([]any)) != 2 {
		t.Fatalf("neighboring segment was split: %+v", segments)
	}
	shortEpisode := map[string]any{"duration": 4}
	if _, err := GenerateStoryboard(context.Background(), client, cfg, "shots", shortEpisode, episode, options); err == nil || !strings.Contains(err.Error(), "单集目标时长须为 5–600 秒") || calls != 1 {
		t.Fatalf("whole-episode duration validation changed: %v (%d calls)", err, calls)
	}
}

func TestReidentifyHonorsSegmentModelAndKeepsFittedGroups(t *testing.T) {
	const savedModel = "doubao-seedance-2-5-260628"
	cfg := &Config{
		Mode: "live", TextProvider: "compatible", TextBase: "https://example.com/v1", TextKey: "test", TextModel: "test-text",
		VideoProvider: "seedance", VideoModel: "cdance2.5-0807", VideoResolution: "720p", TextMaxTokens: 8192,
	}
	project := map[string]any{"duration": 180, "creationMode": "episodic"}
	episode := map[string]any{
		"shots": []any{
			map[string]any{"id": "replace", "description": "待重识别", "duration": 16, "generation": map[string]any{"model": savedModel, "resolution": "720p"}},
			map[string]any{"id": "neighbor", "description": "不参与重排", "duration": 8, "video": "/media/neighbor.mp4"},
		},
		"videoSegments": []any{[]any{"replace"}, []any{"neighbor"}},
	}
	line := strings.Repeat("山风吹过树梢我们站在门前静静等待", 3)
	client := &http.Client{Transport: generationTestTransport(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "每段子镜头时长之和在4–15秒内") {
			t.Fatalf("did not send the requested duration bounds: %s", body)
		}
		content, err := json.Marshal(map[string]any{
			"shots": []any{
				map[string]any{"description": "门前的中景", "dialogue": line, "duration": 12},
				map[string]any{"description": "切到门外的反打", "dialogue": line, "duration": 12},
			},
			"segmentStarts": []int{1, 2},
		})
		if err != nil {
			t.Fatal(err)
		}
		response, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(response)))}, nil
	})}
	options := map[string]any{"promptSource": "门前对话，分两段", "shotTiming": map[string]any{"minSeconds": 4, "maxSeconds": 15}}
	result, err := GenerateStoryboardSegment(context.Background(), client, cfg, project, episode, options, &SegmentScope{ShotIDs: []string{"replace"}})
	if err != nil {
		t.Fatal(err)
	}
	shots := shotMapsOf(result["shots"])
	segments := result["videoSegments"].([]any)
	if len(segments) != 3 || strOf(segments[2].([]any)[0]) != "neighbor" || strOf(shots[len(shots)-1]["video"]) != "/media/neighbor.mp4" {
		t.Fatalf("replacement groups were collapsed or neighboring segment changed: %+v", segments)
	}
	durations := map[string]int{}
	for _, shot := range shots[:len(shots)-1] {
		generation, _ := shot["generation"].(map[string]any)
		if strOf(generation["model"]) != savedModel {
			t.Fatalf("segment lost its saved model: %+v", generation)
		}
		durations[strOf(shot["id"])] = intOf(shot["duration"])
	}
	for _, raw := range segments[:2] {
		var seconds int
		for _, id := range raw.([]any) {
			seconds += durations[strOf(id)]
		}
		if seconds < 4 || seconds > 15 {
			t.Fatalf("segment escaped requested bounds: %d seconds", seconds)
		}
	}
}
