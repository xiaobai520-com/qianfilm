package provider

import (
	"strings"
	"testing"
)

func TestProjectCharacterImageTemplate(t *testing.T) {
	asset := map[string]any{"kind": "character", "name": "测试角色", "imageLayout": "turnaround"}
	defaultPrompt := ProjectCharacterPrompt(asset, nil, "", false)
	if !strings.Contains(defaultPrompt, "一行四格") {
		t.Fatal("existing projects must keep the four-panel default")
	}
	portrait := map[string]any{"characterTemplateId": "portrait"}
	if prompt := ProjectCharacterPrompt(asset, portrait, "", true); !strings.Contains(prompt, "单幅画面") || strings.Contains(prompt, "一行四格") {
		t.Fatalf("portrait selection did not override the main look layout: %s", prompt)
	}
}

func TestProjectCharacterTemplateOwnsComposition(t *testing.T) {
	asset := map[string]any{"kind": "character", "name": "林小满", "imageLayout": "turnaround"}
	official := map[string]any{
		"characterTemplateId":     "official",
		"characterTemplatePrompt": "生成一张左边正面照，右边三视图，三视图分别是：正面，侧面，后面，并且三视图不要带头",
	}
	prompt := ProjectCharacterPrompt(asset, official, "", true)
	if !strings.Contains(prompt, "三视图不要带头") {
		t.Fatalf("template instruction missing: %s", prompt)
	}
	for _, conflict := range []string{"一行四格", "面部特写", "都保留完整头部"} {
		if strings.Contains(prompt, conflict) {
			t.Fatalf("template prompt still contains built-in framing %q: %s", conflict, prompt)
		}
	}
	reference := AssetReferencePrompt(asset, "initial", 9, AssetReferenceOnly, "template", official["characterTemplatePrompt"].(string))
	if !strings.Contains(reference, "三视图不要带头") || strings.Contains(reference, "只有一行四格") {
		t.Fatalf("reference prompt ignored the template: %s", reference)
	}
}
