package canvas

import (
	"slices"
	"strings"
	"testing"

	"qianfilm/internal/domain"
)

func TestCanvasVideoSeparatesLinkedDubbingFromReferences(t *testing.T) {
	const voice = "/media/11111111111111111111111111111111.mp3"
	const sample = "/media/22222222222222222222222222222222.mp3"
	p := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "voice", Kind: "audio", Data: Obj{"audioUrl": voice}},
			{ID: "sample", Kind: "audio", Data: Obj{"audioUrl": sample, "readonly": true}},
			{ID: "video", Kind: "video", Data: Obj{"prompt": "人物说话", "generateAudio": false}},
		},
		Edges: []domain.CanvasEdge{
			{From: "voice", To: "video", FromPort: "out-audio"},
			{From: "sample", To: "video", FromPort: "out-audio"},
		},
	}}
	spec, err := ResolveRun(&p, "video")
	if err != nil || !slices.Equal(spec.Dubbing, []string{voice}) || len(spec.VoiceReferences) != 1 || spec.VoiceReferences[0].URL != sample || spec.GenerateAudio {
		t.Fatalf("unexpected spec: %+v, err: %v", spec, err)
	}
	p.Canvas.Nodes[2].Data["referenceAudios"] = []any{"https://media.example.invalid" + voice + "?signature=test"}
	spec, err = ResolveRun(&p, "video")
	if err != nil || len(spec.Dubbing) != 0 || len(spec.VoiceReferences) != 1 || audioReferenceKey(spec.VoiceReferences[0].URL) != voice {
		t.Fatalf("an upstream dub selected in reference settings must become a model input: %+v, %v", spec, err)
	}
	delete(p.Canvas.Nodes[2].Data, "referenceAudios")
	delete(p.Canvas.Nodes[1].Data, "audioUrl")
	if _, err := ResolveRun(&p, "video"); err == nil || !strings.Contains(err.Error(), "参考音频尚未生成或上传") {
		t.Fatalf("a connected blank audio material must not silently become text-to-video: %v", err)
	}
}
