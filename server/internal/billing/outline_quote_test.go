package billing

import (
	"encoding/json"
	"testing"

	"qianfilm/internal/provider"
)

func TestOutlineQuoteBillsInternalBatchesAsOneItem(t *testing.T) {
	cfg := &provider.Config{TextModel: "fixture", TextMaxTokens: 1000}
	pricing := map[string]any{"rules": []any{map[string]any{
		"kind": "outline", "model": "fixture", "creditsPerCall": 3,
		"inputPerThousand": 1, "outputPerThousand": 2,
	}}}
	quote, err := QuoteJob(pricing, cfg, map[string]any{
		"id": "outline-project", "creationMode": "whole", "episodeCount": float64(8),
		"episodes": []any{},
	}, "outline", map[string]any{"kind": "outline"})
	if err != nil {
		t.Fatal(err)
	}
	items, _ := quote["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("outline exposed %d billable items: %+v", len(items), items)
	}
	item, _ := items[0].(map[string]any)
	if intVal(item["batches"]) != 2 || intVal(item["creditsPerCall"]) != 6 {
		t.Fatalf("outline batches were not consolidated: %+v", item)
	}
	if intVal(quote["total"]) != intVal(item["credits"]) {
		t.Fatalf("quote total does not match its single item: %+v", quote)
	}
}

func TestBonnieJobChargeUsesCombinedOutlineUsage(t *testing.T) {
	quote, _ := json.Marshal([]any{map[string]any{
		"index": 0, "kind": "outline", "credits": 100, "creditsPerCall": 6,
		"tokenPricing": map[string]any{"inputPerThousand": 1, "outputPerThousand": 2},
	}})
	input, _ := json.Marshal(map[string]any{"results": []any{map[string]any{
		"usage": map[string]any{"prompt_tokens": 400, "completion_tokens": 600},
	}}})
	charge, err := BonnieJobCharge("outline", "completed", string(quote), string(input))
	if err != nil || charge != 8 {
		t.Fatalf("outline charge = %d, %v; want one combined charge of 8", charge, err)
	}
}
