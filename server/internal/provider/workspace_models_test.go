package provider

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestWorkspaceModelSettingsRoundTrip(t *testing.T) {
	data, err := NormalizeSettings(SettingsData{
		"storyModels":  map[string]any{"video": map[string]any{"model": "story-video", "models": []string{"story-video"}}},
		"canvasModels": map[string]any{"video": map[string]any{"model": "canvas-video", "models": []any{"canvas-video"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var saved SettingsData
	if err := json.Unmarshal(serialized, &saved); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{VideoModel: "global-video"}
	ApplySettings(cfg, saved)
	for mode, want := range map[string]string{"whole": "story-video", "episodic": "story-video", "canvas": "canvas-video"} {
		policy := cfg.WorkspaceModelPolicy(mode, "video")
		if policy.Model != want || !slices.Equal(policy.Models, []string{want}) {
			t.Fatalf("%s: workspace settings did not round-trip: %v", mode, policy)
		}
	}
	if cfg.VideoModel != "global-video" {
		t.Fatal("mode settings must preserve the global provider default")
	}
}
