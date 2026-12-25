package canvas

import (
	"testing"

	"qianfilm/internal/domain"
)

func TestVideoPromptDuration(t *testing.T) {
	for prompt, want := range map[string]float64{
		"做个二十秒的视频，开头停留3秒":                                        20,
		"时长：２０s，镜头缓缓推进":                                          20,
		"Create a 20-second clip, hold for 3 seconds at the end": 20,
		"半分钟，镜头跟着人物":                                             30,
		"时长0.5分钟，窗外下雨":                                           30,
		"屋里很安静。20秒":                                              20,
		"0–5秒进门，5秒到10秒推近":                                        0,
		"第5秒切到远景":                                                0,
		"停留3秒再继续":                                                0,
		"视频时长 7.5 秒":                                             7.5,
	} {
		if got := VideoPromptDuration(prompt); got != want {
			t.Errorf("%q: got %g, want %g", prompt, got, want)
		}
	}
}

func TestVideoPromptDurationDrivesCanvasSpec(t *testing.T) {
	node := domain.CanvasNode{Kind: "video", Data: Obj{"prompt": "生成20秒视频", "duration": 5}}
	if got := specOf(node, "video").Duration; got != 20 {
		t.Fatalf("quote and execution must use prompt duration: got %d", got)
	}
	node.Data["prompt"] = "0–5秒进门，5–10秒推近"
	if got := specOf(node, "video").Duration; got != 5 {
		t.Fatalf("timeline cues should keep the manual duration: got %d", got)
	}
}
