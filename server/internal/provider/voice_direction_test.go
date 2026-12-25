package provider

import (
	"strings"
	"testing"
)

func TestVoiceDesignUsesExplicitDirection(t *testing.T) {
	const direction = "20岁女生，声音粗糙，豪爽"
	project := map[string]any{"assets": []any{map[string]any{
		"id": "role", "kind": "character", "name": "陈晓燕",
		"profile":     map[string]any{"gender": "女", "age": "青年（21岁）"},
		"description": "性格爽朗、自来熟。",
	}}}
	input := map[string]any{"assetId": "role", "voiceDirection": direction}
	request, err := VoiceDesignInput(project, input)
	if err != nil {
		t.Fatal(err)
	}
	userMessage := strOf(VoiceDesignMessages(request)[1]["content"])
	if !strings.Contains(userMessage, "【本次音色要求】\n"+direction) || !strings.Contains(userMessage, "20岁") || strings.Contains(userMessage, "21岁") {
		t.Fatalf("typed direction did not reach the model as a role constraint: %s", userMessage)
	}
	response := map[string]any{"voice": "女声，语速快，音色清亮", "pitch": 3, "speed": 1.2}
	withDirection := normalizeVoiceDesign(response, request)
	delete(input, "voiceDirection")
	defaultRequest, err := VoiceDesignInput(project, input)
	if err != nil {
		t.Fatal(err)
	}
	if baseline := normalizeVoiceDesign(response, defaultRequest); withDirection.Pitch >= baseline.Pitch {
		t.Fatalf("explicit roughness did not affect the selected voice adjustments: custom=%+v default=%+v", withDirection, baseline)
	}
	input["seedAudioPrompt"] = direction
	if _, err = VoiceDesignInput(project, input); err == nil {
		t.Fatal("Seed-Audio input must not silently go through traditional voice design")
	}
}
