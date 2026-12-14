package billing

import (
	"slices"
	"testing"

	"qianfilm/internal/provider"
)

func TestCanvasTextOptionsMatchQuoteForPlanModels(t *testing.T) {
	pricing := map[string]any{"rules": []any{
		map[string]any{"kind": "rewrite", "model": "standard", "workspace": "canvas", "creditsPerCall": 10},
		map[string]any{"kind": "rewrite", "model": "special", "workspace": "canvas", "creditsPerCall": 15},
	}}
	planModels := []string{"new-model", "special"}
	if options := TextModelOptions(pricing, planModels, "canvas"); !slices.Equal(options, planModels) {
		t.Fatalf("canvas hid an authorized text model: %v", options)
	}
	input := map[string]any{"targets": []any{
		map[string]any{"kind": "text", "model": "new-model"}, map[string]any{"kind": "text", "model": "special"},
	}}
	quote, err := QuoteJob(pricing, &provider.Config{TextModel: "standard"}, nil, "canvas-node", input)
	if err != nil {
		t.Fatal(err)
	}
	items := quote["items"].([]any)
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	if first["model"] != "new-model" || first["pricedAs"] != "standard" || second["model"] != "special" || intVal(quote["total"]) != 25 {
		t.Fatalf("text pricing did not keep model selection and rate precedence: %v", items)
	}
}
