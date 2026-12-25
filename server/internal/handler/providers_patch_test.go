package handler

import (
	"testing"

	"qianfilm/internal/provider"
)

func TestMergeProviderPatchPreservesUnspecifiedSettings(t *testing.T) {
	saved := provider.SettingsData{
		"text":  map[string]any{"model": "old", "key": "existing-key", "base": "https://example.com"},
		"video": map[string]any{"model": "video-model"},
	}
	updated := mergeProviderPatch(saved, provider.SettingsData{"text": map[string]any{"model": "new", "base": ""}})
	text := updated["text"].(map[string]any)
	if text["model"] != "new" || text["key"] != "existing-key" || text["base"] != "" || updated["video"].(map[string]any)["model"] != "video-model" {
		t.Fatal("partial update did not preserve omitted fields and explicit clear")
	}
	if saved["text"].(map[string]any)["model"] != "old" {
		t.Fatal("merged patch mutated original settings")
	}
}
