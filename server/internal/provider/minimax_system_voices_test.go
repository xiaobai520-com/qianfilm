package provider

import (
	"slices"
	"testing"
)

func TestMiniMaxOfficialVoiceIDsAndNames(t *testing.T) {
	if len(miniMaxSystemVoiceIDs) != 327 {
		t.Fatalf("official catalog has %d voices", len(miniMaxSystemVoiceIDs))
	}
	cfg := &Config{SpeechVoices: MergeCatalogVoices(nil), SpeechVoiceNames: map[string]string{"male-qn-qingse": "本地别名"}}
	labels := cfg.SpeechVoiceLabels()
	for id, want := range map[string]string{"male-qn-qingse": "青涩青年音色", "French_Female_News Anchor": "Patient Female Presenter", "Cantonese_ProfessionalHost (F)": "专业女主持"} {
		if labels[id] != want || !VoiceInCatalog(id) || !slices.Contains(cfg.SpeechVoices, id) {
			t.Fatalf("missing official ID or name %q: %q", id, labels[id])
		}
	}
}
