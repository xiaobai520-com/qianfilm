package handler

import "testing"

func TestTimelineMediaCatalogRequiresMatchingMediaKind(t *testing.T) {
	for _, tc := range []struct {
		kind, media string
		valid       bool
	}{
		{"music", "/media/11111111-1111-1111-1111-111111111111.mp3", true},
		{"subtitle-image", "/media/11111111-1111-1111-1111-111111111111.png", true},
		{"music", "/media/11111111-1111-1111-1111-111111111111.png", false},
		{"subtitle-image", "/media/11111111-1111-1111-1111-111111111111.wav", false},
		{"music", "https://example.invalid/untracked.wav", false},
	} {
		_, err := (canvasTemplateInput{Kind: tc.kind, Name: "Fixture", Image: tc.media, Cover: "/media/22222222-2222-2222-2222-222222222222.webp"}).template()
		if (err == nil) != tc.valid {
			t.Errorf("%s with %s: expected valid=%v, got %v", tc.kind, tc.media, tc.valid, err)
		}
	}
	if _, err := (canvasTemplateInput{Kind: "music", Name: "No cover", Image: "/media/11111111-1111-1111-1111-111111111111.mp3"}).template(); err == nil {
		t.Fatal("accepted music without a cover")
	}
}

func TestSceneRuleTemplateRequiresConfiguredLayout(t *testing.T) {
	in := canvasTemplateInput{Kind: "scene-rule", Name: "Night interior", Prompt: "Use warm light", Image: "/media/11111111-1111-1111-1111-111111111111.webp"}
	if _, err := in.template(); err == nil {
		t.Fatal("accepted scene rule without layout")
	}
	in.SceneGridCount = 6
	row, err := in.template()
	if err != nil || row.SceneGridCount != 6 || row.Prompt != in.Prompt {
		t.Fatalf("configured rule not retained: %+v, %v", row, err)
	}
}
