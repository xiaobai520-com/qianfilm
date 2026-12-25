package provider

import "testing"

func TestProjectVideoModelInheritance(t *testing.T) {
	project := map[string]any{"videoModel": "homepage"}
	episode := map[string]any{"generation": map[string]any{"model": "episode", "resolution": "720p"}}
	shot := map[string]any{"generation": map[string]any{"model": "shot"}}
	for _, tc := range []struct {
		episode, shot     map[string]any
		model, resolution string
	}{
		{nil, nil, "homepage", ""},
		{episode, nil, "episode", "720p"},
		{episode, shot, "shot", ""},
	} {
		settings := ShotVideoSettings(project, tc.episode, tc.shot)
		if strOf(settings["model"]) != tc.model || strOf(settings["resolution"]) != tc.resolution {
			t.Fatalf("got settings %v, want model %q resolution %q", settings, tc.model, tc.resolution)
		}
	}
}
