package canvas

import (
	"strings"
	"testing"

	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func TestResolveImageAngleKeepsSelectedReference(t *testing.T) {
	const selected = "/media/11111111111111111111111111111111.png"
	const replacement = "/media/22222222222222222222222222222222.png"
	project := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "original", Kind: "image", Data: Obj{"readonly": true, "imageUrl": replacement}},
			{ID: "angle", Kind: "image", Data: Obj{"imageAngleSource": selected, "prompt": "从正后方拍摄，水平环绕 180°"}},
		},
		Edges: []domain.CanvasEdge{{From: "original", To: "angle", FromPort: "out-image", ToPort: "in-in"}},
	}}
	spec, err := ResolveRun(&project, "angle")
	if err != nil {
		t.Fatal(err)
	}
	if !spec.ImageReferenceRequired || len(spec.Images) != 1 || spec.Images[0] != selected || !strings.Contains(spec.Prompt, "180°") {
		t.Fatalf("unexpected angle run: %+v", spec)
	}
}

func TestResolveImageUpscaleUsesOnlySelectedImage(t *testing.T) {
	const selected = "/media/11111111111111111111111111111111.png"
	project := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "source", Kind: "image", Data: Obj{"readonly": true, "imageUrl": "/media/22222222222222222222222222222222.png"}},
			{ID: "upscale", Kind: "image", Data: Obj{"imageUpscaleSource": selected, "aspect": "16:9", "size": "1280x720"}},
		},
		Edges: []domain.CanvasEdge{{From: "source", To: "upscale", FromPort: "out-image", ToPort: "in-in"}},
	}}
	spec, err := ResolveRun(&project, "upscale")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Operation != "image-upscale" || !spec.ImageUpscale || spec.ImageReferenceRequired || spec.Model != provider.RealESRGANModel ||
		len(spec.Images) != 1 || spec.Images[0] != selected || spec.Aspect != "" || spec.ImageSize != "" || spec.Prompt != "" {
		t.Fatalf("unexpected upscale run: %+v", spec)
	}
}

func TestElementEditUsesItsOwnInstructionAndSelectedImage(t *testing.T) {
	const selected = "/media/11111111111111111111111111111111.png"
	const instruction = "只改变选区内人物的五官"
	project := domain.Project{Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "input", Kind: "text", Data: Obj{"text": "上游应保持五官不变"}},
			{ID: "edit", Kind: "image", Data: Obj{"imageElementSource": selected, "prompt": instruction}},
		},
		Edges: []domain.CanvasEdge{{From: "input", To: "edit", FromPort: "out-text", ToPort: "in-in"}},
	}}
	spec, err := ResolveRun(&project, "edit")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Prompt != instruction || spec.Operation != "image-edit" || !spec.ImageReferenceRequired ||
		len(spec.Images) != 1 || spec.Images[0] != selected {
		t.Fatalf("unexpected element edit: %+v", spec)
	}
}

func TestLegacyGridStillRunsAsImageGeneration(t *testing.T) {
	node := domain.CanvasNode{ID: "grid", Kind: "image", Data: Obj{
		"imageEditMode": "upscale", "prompt": "把这张图按 3×3 宫格重新排版", "model": "image-a",
	}}
	spec := specOf(node, "image")
	if spec.ImageUpscale || spec.Model != "image-a" || spec.Operation != "image-upscale" || spec.Prompt == "" {
		t.Fatalf("legacy grid settings must still use the picture model and original price category: %+v", spec)
	}
}
