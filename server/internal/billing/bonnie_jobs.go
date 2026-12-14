package billing

import (
	"encoding/json"
	"fmt"

	"qianfilm/internal/canvas"
)

// BonnieJobCharge settles against the accepted quote using worker-written results.
// A partially successful batch only pays for results that were saved.
func BonnieJobCharge(kind, status, quoteJSON, inputJSON string) (int, error) {
	var items []map[string]any
	if err := json.Unmarshal([]byte(quoteJSON), &items); err != nil {
		return 0, fmt.Errorf("无效的共享积分报价快照: %w", err)
	}
	input := dataOf(inputJSON)
	results, _ := input["results"].([]any)
	targets, _ := input["targets"].([]any)
	completed := status == "completed"
	charge := 0
	for _, item := range items {
		index := intVal(item["index"])
		paid := completed
		if kind == "batch" || kind == "canvas-node" {
			if index < 0 || index >= len(targets) {
				continue
			}
			target, _ := targets[index].(map[string]any)
			paid = target["done"] == true || target[canvas.TargetStatus] == "completed"
		}
		if !paid {
			continue
		}
		credits := intVal(item["credits"])
		if pricing, ok := item["tokenPricing"].(map[string]any); ok && pricing != nil {
			usageIndex := index
			if kind == "canvas-node" {
				usageIndex = -1
				for i, raw := range results {
					result, _ := raw.(map[string]any)
					if result["nodeId"] == item["nodeId"] {
						usageIndex = i
						break
					}
				}
			}
			if usageIndex >= 0 && usageIndex < len(results) {
				result, _ := results[usageIndex].(map[string]any)
				usage, _ := result["usage"].(map[string]any)
				if usage["prompt_tokens"] != nil && usage["completion_tokens"] != nil {
					inputTokens, outputTokens := intVal(usage["prompt_tokens"]), intVal(usage["completion_tokens"])
					if inputTokens >= 0 && outputTokens >= 0 {
						actual := intVal(item["creditsPerCall"]) + (inputTokens*intVal(pricing["inputPerThousand"])+outputTokens*intVal(pricing["outputPerThousand"])+999)/1000
						credits = min(credits, actual)
					}
				}
			}
		}
		charge += credits
	}
	return charge, nil
}
