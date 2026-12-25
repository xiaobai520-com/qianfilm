package provider

import "testing"

func TestRuntimeKeepsNewerSavedSettings(t *testing.T) {
	initial := &Config{TextModel: "env-default"}
	saved := &Config{TextModel: "saved-model"}
	runtime := NewRuntime(initial)
	runtime.SetSaved(saved, 8)
	runtime.SetSaved(initial, 7)
	runtime.SetSaved(initial, 8)
	if runtime.Get() != saved {
		t.Fatal("a stale refresh replaced the saved settings")
	}
}
