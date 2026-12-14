package billing

import "testing"

func TestEntitlementParallelismRoundTrip(t *testing.T) {
	raw := map[string]any{
		"limits": map[string]any{
			"imageParallel": 4, "videoParallel": 2, "canvasParallel": 6,
		},
	}
	ent := ParseEntitlements(raw)
	if ent.Limits.ImageParallel != 4 || ent.Limits.VideoParallel != 2 || ent.Limits.CanvasParallel != 6 {
		t.Fatalf("parallel limits not parsed: %+v", ent.Limits)
	}
	if !ent.Active() {
		t.Fatal("parallel limits should mark the plan as limited")
	}
	again := ParseEntitlements(EntitlementsMap(ent))
	if again.Limits != ent.Limits {
		t.Fatalf("parallel limits changed in round trip: %+v -> %+v", ent.Limits, again.Limits)
	}
}

func TestEntitlementParallelismClamped(t *testing.T) {
	ent := ParseEntitlements(map[string]any{
		"limits": map[string]any{"imageParallel": 999, "videoParallel": -3, "canvasParallel": 12},
	})
	if ent.Limits.ImageParallel != 100 || ent.Limits.VideoParallel != 0 || ent.Limits.CanvasParallel != 12 {
		t.Fatalf("parallel limits not clamped: %+v", ent.Limits)
	}
}
