package handler

import (
	"testing"

	"qianfilm/internal/domain"
)

func TestSceneRuleGateCoversSingleAndMixedBatch(t *testing.T) {
	scene := map[string]any{"kind": "image", "assetId": "scene"}
	character := map[string]any{"kind": "image", "assetId": "character"}
	project := &domain.Project{Assets: []domain.Asset{{ID: "scene", Kind: "scene"}, {ID: "character", Kind: "character"}}}
	for _, mode := range []string{"whole", "episodic", "canvas"} {
		project.CreationMode = mode
		for _, input := range []struct {
			kind     string
			body     map[string]any
			hasScene bool
		}{
			{"image", scene, true},
			{"batch", map[string]any{"targets": []any{character, scene}}, true},
			{"batch", map[string]any{"targets": []any{character}}, false},
			{"shot-image", scene, false},
		} {
			want := input.hasScene && mode != "canvas"
			if err := guardProjectSceneImages(nil, project, input.kind, input.body); (err != nil) != want {
				t.Errorf("mode=%s kind=%s body=%v, want blocked=%v, got %v", mode, input.kind, input.body, want, err)
			}
		}
	}
}
