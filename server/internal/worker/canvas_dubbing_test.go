package worker

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func TestCanvasVideoResultContainsDubbing(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	const voice = "11111111111111111111111111111111.wav"
	media := t.TempDir()
	if data, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=600:duration=1", filepath.Join(media, voice)).CombinedOutput(); err != nil {
		t.Fatalf("create voice: %v: %s", err, data)
	}
	executor := &Executor{RT: provider.NewRuntime(&provider.Config{Mode: "demo"}), MediaDir: media, FFmpeg: ffmpeg, FFprobe: ffprobe}
	result, err := executor.runCanvasVideo(context.Background(), nil, canvas.RunSpec{
		NodeID: "video", Model: "cdance2.0-0807", Duration: 4, Dubbing: []string{"/media/" + voice},
	})
	if err != nil {
		t.Fatal(err)
	}
	output, err := provider.MediaPath(str(result["video"]), media)
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := exec.Command(ffmpeg, "-v", "error", "-i", output, "-ss", "0.2", "-t", "0.2", "-map", "0:a:0", "-f", "s16le", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range pcm {
		if sample != 0 {
			return
		}
	}
	t.Fatal("video result had no audible dubbing")
}

func TestCanvasVideoUsesCharacterSamplesInsteadOfDubbing(t *testing.T) {
	const su = "/media/11111111111111111111111111111111.mp3"
	const lin = "/media/22222222222222222222222222222222.mp3"
	const line = "苏晚说「好久不见」，林深停了一秒才回应。"
	p := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "su", Kind: "audio", Data: canvas.Obj{"audioUrl": su, "voiceCharacter": "苏晚", "voiceId": "female-yujie"}},
			{ID: "lin", Kind: "audio", Data: canvas.Obj{"audioUrl": lin, "voiceCharacter": "林深", "readonly": true}},
			{ID: "image", Kind: "image", Data: canvas.Obj{"imageUrl": "/media/33333333333333333333333333333333.png"}},
			{ID: "first", Kind: "video", Data: canvas.Obj{"model": "magi-2", "prompt": "镜头时长9秒。" + line, "referenceAudios": []any{su}}},
			{ID: "second", Kind: "video", Data: canvas.Obj{"model": "magi-2", "prompt": "林深说「明天见」。"}},
		},
		Edges: []domain.CanvasEdge{
			{From: "lin", To: "first", FromPort: "out-audio"},
			{From: "su", To: "first", FromPort: "out-audio"},
			{From: "image", To: "first", FromPort: "out-image"},
			{From: "lin", To: "second", FromPort: "out-audio"},
		},
	}}
	sample, err := canvas.ResolveRun(&p, "su")
	if err != nil || sample.Text != provider.VoiceSampleText || sample.VoiceID != "female-yujie" {
		t.Fatalf("audio node did not produce the character's sample: %+v, %v", sample, err)
	}
	cfg := &provider.Config{VideoModel: "magi-2", VideoModels: []string{"magi-2"}, VideoAPIStyle: "sand", VideoResolution: "1080p"}
	for i, tc := range []struct {
		node, dialogue string
		urls, roles    []string
	}{
		{"first", line, []string{lin, su}, []string{"林深", "苏晚"}},
		{"second", "林深说「明天见」", []string{lin}, []string{"林深"}},
	} {
		spec, err := canvas.ResolveRun(&p, tc.node)
		if err != nil || len(spec.Dubbing) != 0 || len(spec.Audios) != 0 || len(spec.ReferenceAudios) != 0 {
			t.Fatalf("sample leaked into dubbing or generic references: %+v, %v", spec, err)
		}
		body, err := provider.VideoRequestBody(nil, canvasVideoShot(spec), cfg)
		if err != nil {
			t.Fatal(err)
		}
		parts := body["parts"].([]map[string]any)
		var urls []string
		for _, part := range parts {
			if part["type"] == "reference_audio" {
				urls = append(urls, part["audio"].(map[string]any)["url"].(string))
			}
		}
		prompt := parts[0]["text"].(string)
		if !slices.Equal(urls, tc.urls) || !strings.Contains(prompt, tc.dialogue) || !strings.Contains(prompt, "不复用样本台词") || strings.Contains(prompt, "参考音色与声音内容") {
			t.Fatalf("request %d did not preserve the dialogue and sample routing: %v, %s", i, urls, prompt)
		}
		for j, role := range tc.roles {
			if !strings.Contains(prompt, role+"声音参考：@音频"+string(rune('1'+j))) {
				t.Fatalf("wrong audio binding: %s", prompt)
			}
		}
		spec.GenerateAudio = false
		muted, err := provider.VideoRequestBody(nil, canvasVideoShot(spec), cfg)
		if err != nil || muted["generateAudio"] != false || !slices.EqualFunc(parts, muted["parts"].([]map[string]any), func(a, b map[string]any) bool {
			return a["type"] == b["type"]
		}) {
			t.Fatalf("muted Sand output should retain its reference inputs: %v, %v", muted, err)
		}
	}
	p.Canvas.Nodes[0].Data["audioUrl"] = ""
	if _, err := canvas.ResolveRun(&p, "first"); err == nil || !strings.Contains(err.Error(), "尚未生成或上传") {
		t.Fatalf("missing voice sample should fail before video submit: %v", err)
	}
}

func TestCanvasMagiFramesKeepFrameInputsAndDirectDubbing(t *testing.T) {
	const first = "/media/11111111111111111111111111111111.png"
	const last = "/media/22222222222222222222222222222222.png"
	const sample = "/media/33333333333333333333333333333333.mp3"
	const dubbing = "/media/44444444444444444444444444444444.mp3"
	const prompt = "人物转身走向窗边。"
	project := &domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "role", Kind: "audio", Data: canvas.Obj{"voiceCharacter": "苏晚", "audioUrl": sample}},
			{ID: "dubbing", Kind: "audio", Data: canvas.Obj{"audioUrl": dubbing}},
			{ID: "video", Kind: "video", Data: canvas.Obj{
				"model": "magi-2", "videoMode": "frames", "prompt": prompt, "firstFrame": first, "lastFrame": last,
				"generateAudio": false, "referenceAudios": []any{sample},
			}},
		},
		Edges: []domain.CanvasEdge{
			{From: "role", To: "video", FromPort: "out-audio"},
			{From: "dubbing", To: "video", FromPort: "out-audio"},
		},
	}}
	spec, err := canvas.ResolveRun(project, "video")
	if err != nil || !slices.Equal(spec.Dubbing, []string{dubbing}) ||
		len(spec.VoiceReferences)+len(spec.Audios)+len(spec.ReferenceAudios) != 0 {
		t.Fatalf("expected only direct dubbing and no model audio references: %+v, %v", spec, err)
	}
	cfg := &provider.Config{
		VideoModel: "magi-2", VideoResolution: "1080p", VideoAPIStyle: "sand", VideoBase: "https://api.sand.ai",
	}
	body, err := provider.VideoRequestBody(nil, canvasVideoShot(spec), cfg)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := body["content"].([]map[string]any)
	if body["generate_audio"] != false || len(content) != 3 || content[0]["text"] != prompt {
		t.Fatalf("request must keep audio off and include only the prompt and two frames: %+v", body)
	}
	for i, frame := range []struct{ role, url string }{{"first_frame", first}, {"last_frame", last}} {
		item := content[i+1]
		image, _ := item["image_url"].(map[string]any)
		if item["type"] != "image_url" || item["role"] != frame.role || image["url"] != frame.url {
			t.Fatalf("incorrect frame at position %d: %+v", i, item)
		}
	}
}

func TestCanvasVideoAudioMentionIsExclusiveModelReference(t *testing.T) {
	const chosen = "/media/11111111111111111111111111111111.mp3"
	const other = "/media/22222222222222222222222222222222.mp3"
	const bound = "/media/33333333333333333333333333333333.mp3"
	video := canvas.Obj{
		"model": "magi-2", "prompt": "镜头时长8秒。参考@所选声音，角色按镜头对白说话。",
		"referenceAudios": []any{other, bound},
	}
	source := canvas.Obj{"audioUrl": chosen}
	p := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "chosen", Kind: "audio", Title: "所选声音", Data: source},
			{ID: "other", Kind: "audio", Title: "另一条配音", Data: canvas.Obj{"audioUrl": other}},
			{ID: "bound", Kind: "audio", Title: "林深音色", Data: canvas.Obj{"voiceCharacter": "林深", "audioUrl": bound, "readonly": true}},
			{ID: "video", Kind: "video", Data: video},
		},
		Edges: []domain.CanvasEdge{
			{From: "other", To: "video", FromPort: "out-audio"},
			{From: "chosen", To: "video", FromPort: "out-audio"},
			{From: "bound", To: "video", FromPort: "out-audio"},
		},
	}}
	cfg := &provider.Config{VideoModel: "magi-2", VideoModels: []string{"magi-2"}, VideoAPIStyle: "sand", VideoResolution: "1080p"}
	spec, err := canvas.ResolveRun(&p, "video")
	if err != nil || !spec.ExplicitAudioReferences || len(spec.Dubbing)+len(spec.Audios)+len(spec.ReferenceAudios) != 0 || len(spec.VoiceReferences) != 1 {
		t.Fatalf("the @ selection must exclude direct dubbing and every other audio reference: %+v, %v", spec, err)
	}
	body, err := provider.VideoRequestBody(nil, canvasVideoShot(spec), cfg)
	if err != nil {
		t.Fatal(err)
	}
	parts := body["parts"].([]map[string]any)
	if len(parts) != 2 || parts[1]["type"] != "reference_audio" || parts[1]["audio"].(map[string]any)["url"] != chosen {
		t.Fatalf("only the explicitly selected sample should reach the model: %+v", parts)
	}
	prompt := parts[0]["text"].(string)
	if !strings.Contains(prompt, "参考@音频1，角色按镜头对白说话") || strings.Contains(prompt, "@所选声音") ||
		!strings.Contains(prompt, "不要播放或混入样本原声") || strings.Contains(prompt, "声线、节奏或声音特征") {
		t.Fatalf("incorrect reference instruction in video request: %s", prompt)
	}
	delete(source, "audioUrl")
	if _, err := canvas.ResolveRun(&p, "video"); err == nil || !strings.Contains(err.Error(), "参考音频「所选声音」尚未生成或上传") {
		t.Fatalf("a pending selected sample must not fall back to direct dubbing: %v", err)
	}
	video["videoMode"] = "frames"
	if _, err := canvas.ResolveRun(&p, "video"); err == nil || !strings.Contains(err.Error(), "移除提示词中的 @音频引用") {
		t.Fatalf("an explicit reference must not be silently ignored in frame mode: %v", err)
	}
}
