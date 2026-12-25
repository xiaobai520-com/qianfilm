package canvas

import (
	"slices"
	"strings"
	"testing"

	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func TestSeedAudioCanvasKeepsDirectionAndHonorsNamedReference(t *testing.T) {
	const chosen = "/media/11111111111111111111111111111111.mp3"
	const other = "/media/22222222222222222222222222222222.mp3"
	const prompt = "先播放轻柔配乐，接着以 @苏晚样音 的音色说道：‘好久不见。’"
	p := &domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "chosen", Title: "苏晚样音", Kind: "audio", Data: Obj{"audioUrl": chosen}},
			{ID: "other", Title: "未选样音", Kind: "audio", Data: Obj{"audioUrl": other}},
			{ID: "audio", Kind: "audio", Data: Obj{"prompt": prompt}},
		},
		Edges: []domain.CanvasEdge{
			{From: "other", To: "audio", FromPort: "out-audio"},
			{From: "chosen", To: "audio", FromPort: "out-audio"},
		},
	}}
	spec, err := ResolveRunWithSpeechModel(p, "audio", provider.SeedAudioModelID)
	if err != nil || !slices.Equal(spec.Audios, []string{chosen}) || spec.Text != strings.Replace(prompt, "@苏晚样音", "@音频1", 1) {
		t.Fatalf("Seed-Audio should retain directions and only send the named source: %+v, %v", spec, err)
	}
}

func TestSeedAudioCanvasUsesUpstreamTextAndVideo(t *testing.T) {
	const text = "生成落雨、脚步声和低声对白。"
	const video = "/media/11111111111111111111111111111111.mp4"
	p := &domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "text", Kind: "text", Data: Obj{"text": text}},
			{ID: "video", Kind: "video", Data: Obj{"videoUrl": video}},
			{ID: "audio", Kind: "audio", Data: Obj{"speechModel": provider.SeedAudioModelID}},
		},
		Edges: []domain.CanvasEdge{
			{From: "text", To: "audio", FromPort: "out-text"},
			{From: "video", To: "audio", FromPort: "out-video"},
		},
	}}
	spec, err := ResolveRunWithSpeechModel(p, "audio", provider.SeedAudioModelID)
	if err != nil || spec.Text != text || !slices.Equal(spec.Videos, []string{video}) {
		t.Fatalf("upstream text and video should reach audio generation: %+v, %v", spec, err)
	}
	p.Canvas.Nodes[2].Data["text"] = "旧台词"
	p.Canvas.Nodes[2].Data["prompt"] = "现在只生成环境声"
	spec, err = ResolveRunWithSpeechModel(p, "audio", provider.SeedAudioModelID)
	if err != nil || spec.Text != "现在只生成环境声" {
		t.Fatalf("current prompt should not be replaced by legacy text: %+v, %v", spec, err)
	}
}
