package handler

import (
	"testing"

	"qianfilm/internal/billing"
)

func TestApplyJobParallelismCapsBatchAndCanvas(t *testing.T) {
	ent := billing.Entitlements{Limits: billing.EntitlementLimits{
		ImageParallel: 4, VideoParallel: 2, CanvasParallel: 6,
	}}
	batch := map[string]any{
		"parallel": true,
		"targets": []any{
			map[string]any{"kind": "image"}, map[string]any{"kind": "image"},
		},
	}
	applyJobParallelism(ent, "batch", batch)
	if batch["parallelism"] != float64(4) {
		t.Fatalf("image batch parallelism = %v", batch["parallelism"])
	}
	video := map[string]any{
		"parallel": true,
		"targets": []any{
			map[string]any{"kind": "video"}, map[string]any{"kind": "video"},
		},
	}
	applyJobParallelism(ent, "batch", video)
	if video["parallelism"] != float64(2) {
		t.Fatalf("video batch parallelism = %v", video["parallelism"])
	}
	canvas := map[string]any{}
	applyJobParallelism(ent, "canvas-node", canvas)
	if canvas["parallelism"] != float64(6) {
		t.Fatalf("canvas parallelism = %v", canvas["parallelism"])
	}
}

func TestApplyJobParallelismKeepsLowerClientLimit(t *testing.T) {
	ent := billing.Entitlements{Limits: billing.EntitlementLimits{CanvasParallel: 6}}
	input := map[string]any{"parallelism": float64(2)}
	applyJobParallelism(ent, "canvas-node", input)
	if input["parallelism"] != float64(2) {
		t.Fatalf("client's lower parallelism was overwritten: %v", input["parallelism"])
	}
	input = map[string]any{"parallelism": float64(20)}
	applyJobParallelism(ent, "canvas-node", input)
	if input["parallelism"] != float64(6) {
		t.Fatalf("client's higher parallelism was not capped: %v", input["parallelism"])
	}
}

func TestApplyJobParallelismSkipsMixedBatch(t *testing.T) {
	ent := billing.Entitlements{Limits: billing.EntitlementLimits{ImageParallel: 4, VideoParallel: 2}}
	input := map[string]any{
		"parallel": true,
		"targets": []any{
			map[string]any{"kind": "image"}, map[string]any{"kind": "video"},
		},
	}
	applyJobParallelism(ent, "batch", input)
	if _, ok := input["parallelism"]; ok {
		t.Fatalf("mixed batch should stay serial, got %v", input["parallelism"])
	}
}
