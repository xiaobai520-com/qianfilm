package canvas

import (
	"slices"
	"strings"
	"testing"

	"qianfilm/internal/domain"
)

func TestReferenceSheetUsesPresetWording(t *testing.T) {
	const reference = "/media/11111111111111111111111111111111.png"
	const faceBody = "生成一张左边正面照，右边三视图，三视图分别是：正面，侧面，后面并且三视图不要带头"
	const profile = "展示全身三视图及正脸、侧脸、发型、衣物、鞋子特写"
	const expressions = expressionGridPrompt
	for _, test := range []struct{ saved, want string }{
		{faceBody, faceBody}, {profile, profile}, {expressions, expressions},
		{"展示九种不同的面部表情", expressions},
		{"展示无面部细节全身三视图与清晰正脸特写", faceBody},
		{"生成脸身分离角色板：左侧为独立的正脸特写，右侧为同一角色全身正面立绘。", faceBody},
	} {
		project := domain.Project{Canvas: &domain.Canvas{
			Nodes: []domain.CanvasNode{
				{ID: "source", Kind: "image", Title: "参考图", Data: Obj{"readonly": true, "imageUrl": reference, "prompt": "保留所有视图的头部"}},
				{ID: "board", Kind: "image", Data: Obj{"prompt": "@参考图 保留紫色服装\n" + test.saved}},
			},
			Edges: []domain.CanvasEdge{{From: "source", To: "board", FromPort: "out-image", ToPort: "in-in"}},
		}}
		spec, err := ResolveRun(&project, "board")
		if err != nil {
			t.Fatal(err)
		}
		if len(spec.Images) != 1 || spec.Images[0] != reference {
			t.Fatalf("reference image not forwarded: %v", spec.Images)
		}
		if want := "@参考图 保留紫色服装\n" + test.want; spec.Prompt != want {
			t.Errorf("expected exact preset wording %q, got %q", want, spec.Prompt)
		}
		for _, conflict := range []string{"不要并排拼接", "五官一律照参考图", "保留所有视图的头部", "右侧为同一角色全身正面立绘"} {
			if strings.Contains(spec.Prompt, conflict) {
				t.Errorf("conflicting instruction %q in %q", conflict, spec.Prompt)
			}
		}
	}
}

func TestGenerationReferencesDoNotInheritPrompts(t *testing.T) {
	const own = "将@视频生成 · 0:04.2的服装换成@图片生成，背景改成粉橙色城市街景"
	const old = "保持背景不变，按三视图排版"
	const textOutput = "一行明确连接的文本正文"
	const textPrompt = "写一段背景描述"
	const frame = "/media/frame.png"
	const clothes = "/media/clothes.png"
	for _, kind := range []string{"image", "imageEdit", "video"} {
		t.Run(kind, func(t *testing.T) {
			target := Obj{"prompt": own, "refs": []any{Obj{"name": "视频生成 · 0:04.2", "url": frame, "kind": "image"}}}
			text := Obj{"text": textOutput, "prompt": textPrompt}
			project := domain.Project{Canvas: &domain.Canvas{
				Nodes: []domain.CanvasNode{
					{ID: "clothes", Kind: "image", Title: "图片生成", Data: Obj{"imageUrl": clothes, "prompt": old}},
					{ID: "text", Kind: "text", Data: text},
					{ID: "target", Kind: kind, Data: target},
				},
				Edges: []domain.CanvasEdge{
					{From: "clothes", To: "target", FromPort: "out-image", ToPort: "in-in"},
					{From: "text", To: "target", FromPort: "out-text", ToPort: "in-in"},
				},
			}}
			spec, err := ResolveRun(&project, "target")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(spec.Prompt, own) || strings.Contains(spec.Prompt, old) || strings.Contains(spec.Prompt, textOutput) || strings.Contains(spec.Prompt, textPrompt) {
				t.Fatalf("unexpected prompt: %q", spec.Prompt)
			}
			if !slices.Equal(spec.Images, []string{frame, clothes}) {
				t.Fatalf("reference media was lost or reordered: %v", spec.Images)
			}
			delete(target, "prompt")
			spec, err = ResolveRun(&project, "target")
			if err != nil || !strings.Contains(spec.Prompt, textOutput) || strings.Contains(spec.Prompt, old) {
				t.Fatalf("the connected text output should supply a blank prompt: %q (%v)", spec.Prompt, err)
			}
			delete(text, "text")
			if _, err := ResolveRun(&project, "target"); err == nil {
				t.Fatal("an upstream prompt is not a generated text output")
			}
			project.Canvas.Edges = project.Canvas.Edges[:1]
			if err := CheckRunnable(&project, "target"); err == nil {
				t.Fatal("a media reference is not a prompt")
			}
		})
	}
}

func TestAIShortDramaUsesSeparateImageStages(t *testing.T) {
	const person = "/media/11111111111111111111111111111111.png"
	const location = "/media/22222222222222222222222222222222.png"
	const frame = "/media/33333333333333333333333333333333.png"
	p := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "script", Kind: "text", Data: Obj{"prompt": "生成剧本"}},
			{ID: "character", Kind: "image", Data: Obj{"aiImageStage": "character", "prompt": "角色小林", "imageUrl": person}},
			{ID: "scene", Kind: "image", Data: Obj{"aiImageStage": "scene", "prompt": "空无一人的车站", "imageUrl": location}},
			{ID: "storyboard", Kind: "image", Data: Obj{"aiImageStage": "storyboard", "prompt": "小林站在雨夜车站，双手插在衣兜里", "imageUrl": frame}},
			{ID: "video", Kind: "video", Data: Obj{"prompt": "小林抬头看向路灯"}},
		},
		Edges: []domain.CanvasEdge{
			{From: "script", To: "character", FromPort: "out-text"},
			{From: "character", To: "scene", FromPort: "out-image"},
			{From: "character", To: "storyboard", FromPort: "out-image"},
			{From: "scene", To: "storyboard", FromPort: "out-image"},
			{From: "storyboard", To: "video", FromPort: "out-image"},
		},
	}}
	order, err := Order(*p.Canvas, []string{"video"})
	if err != nil || !slices.Equal(order, []string{"script", "character", "scene", "storyboard", "video"}) {
		t.Fatalf("unexpected production order: %v, %v", order, err)
	}
	scene, err := ResolveRun(&p, "scene")
	if err != nil || !slices.Equal(scene.StyleImages, []string{person}) ||
		strings.Contains(scene.Prompt, "脸型、五官一律照参考图") || !strings.Contains(scene.Prompt, "仅作为风格参考") {
		t.Fatalf("scene should use the character image for style only: %+v, %v", scene, err)
	}
	storyboard, err := ResolveRun(&p, "storyboard")
	if err != nil || !slices.Equal(storyboard.Images, []string{person, location}) || len(storyboard.StyleImages) != 0 {
		t.Fatalf("storyboard should receive both the character and scene image: %+v, %v", storyboard, err)
	}
	video, err := ResolveRun(&p, "video")
	if err != nil || !slices.Equal(video.Images, []string{frame}) {
		t.Fatalf("video should use only the storyboard as its visual reference: %+v, %v", video, err)
	}
}

func TestManagedCharacterTemplateKeepsItsLayout(t *testing.T) {
	const prompt = "人物穿白色西装。\n左侧画场景特写，右侧并排放全身三视图。"
	p := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "ref", Kind: "image", Data: Obj{"imageUrl": "/media/11111111111111111111111111111111.png"}},
			{ID: "image", Kind: "image", Data: Obj{"prompt": prompt, "characterTemplate": map[string]any{"prompt": "左侧画场景特写，右侧并排放全身三视图。"}}},
		},
		Edges: []domain.CanvasEdge{{From: "ref", To: "image", FromPort: "out-image"}},
	}}
	spec, err := ResolveRun(&p, "image")
	if err != nil || spec.Prompt != prompt || len(spec.Images) != 1 {
		t.Fatalf("managed character sheet should keep its requested layout: %q, %v", spec.Prompt, err)
	}
}
