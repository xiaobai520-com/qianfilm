package provider

import (
	"strings"
	"testing"
)

func TestCharacterDialectReachesStoryboardAndVideoPrompts(t *testing.T) {
	asset := map[string]any{
		"id": "person", "kind": "character", "name": "小雨",
		"description": "在广东长大，现在住在深圳。", "traits": []any{"戴银戒指", "说湖南话"},
	}
	project := map[string]any{"assets": []any{asset}}
	_, catalog := buildWire(assetsOf(project), []string{"person"}, "whole")
	if len(catalog) != 1 || !strings.HasPrefix(catalog[0].Accent, "湖南方言") {
		t.Fatalf("storyboard lost the dialect from character traits: %#v", catalog)
	}
	shot := map[string]any{"staging": map[string]any{"speech": []any{map[string]any{"speakerId": "person"}}}}
	if line := accentLine(project, shot); !strings.Contains(line, "小雨：湖南方言") {
		t.Fatalf("video prompt lost the speaker's dialect: %q", line)
	}
	asset["accent"] = "长沙话"
	if got := assetAccent(asset); got != "长沙话" {
		t.Fatalf("explicit accent should take precedence: %q", got)
	}
	delete(asset, "accent")
	delete(asset, "traits")
	if got := assetAccent(asset); got != "" {
		t.Fatalf("a place name is not an accent: %q", got)
	}
}
