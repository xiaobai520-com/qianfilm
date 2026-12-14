package worker

import (
	"encoding/json"
	"slices"
	"testing"

	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func TestRecognitionUsesTheSelectedScriptInWholeMode(t *testing.T) {
	first := provider.TextEpisode{ID: "first", Title: "上集", Script: "林雨在旧仓库。"}
	second := provider.TextEpisode{ID: "second", Title: "本集", Script: "林雨在河边。"}
	project := provider.TextProject{CreationMode: "whole", Prompt: first.Script, Outline: first.Script, Episodes: []provider.TextEpisode{first, second},
		Assets: []provider.TextAsset{{ID: "actor", Name: "林雨", Kind: "character"}}}
	messages := provider.TextMessages("assets", project, second, nil)
	var body struct {
		Episode map[string]string `json:"episode"`
		Assets  []map[string]any  `json:"assets"`
	}
	content := messages[1]["content"].(string)
	if err := json.Unmarshal([]byte(content), &body); err != nil {
		t.Fatal(err)
	}
	if body.Episode["script"] != second.Script || len(body.Assets) != 1 || body.Assets[0]["id"] != "actor" {
		t.Fatalf("recognition did not receive the selected script and reuse candidates: %s", content)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &fields); err != nil || fields["episodes"] != nil || fields["outline"] != nil || fields["prompt"] != nil {
		t.Fatalf("recognition received text outside of the selected episode: %s (%v)", content, err)
	}
}

func TestRecognitionReplacesOldLinksAndPreservesTheRecognizedSet(t *testing.T) {
	var episode map[string]any
	if err := json.Unmarshal([]byte(`{
	  "script":"林雨在河边。",
	  "assetIds":["old","manual"],"recognizedAssetIds":["old"],"manualAssetIds":["manual"],
	  "shots":[{"referenceAssetIds":["shot"]}]
	}`), &episode); err != nil {
		t.Fatal(err)
	}
	assets := []domain.Asset{
		{ID: "old", Kind: "scene", Name: "旧仓库"},
		{ID: "manual", Kind: "prop", Name: "手动添加"},
		{ID: "shot", Kind: "scene", Name: "镜头内使用"},
		{ID: "actor", Kind: "character", Name: "林雨"},
		{ID: "river", Kind: "scene", Name: "河岸"},
	}
	used, recognized, err := recognizedEpisodeAssetIDs(episode, assets, []string{"actor", "river"})
	if err != nil || !slices.Equal(used, []string{"manual", "shot", "actor", "river"}) || !slices.Equal(recognized, []string{"actor", "river"}) {
		t.Fatalf("unexpected episode result: used=%v recognized=%v error=%v", used, recognized, err)
	}
	updated := domain.Episode{AssetIDs: used, RecognizedAssetIDs: &recognized, ManualAssetIDs: []string{"manual"}}
	if visible := updated.AssetIDsInUse(assets); !slices.Equal(visible, []string{"manual", "actor", "river"}) {
		t.Fatalf("removing the shot should remove its exclusive asset: %v", visible)
	}
}
