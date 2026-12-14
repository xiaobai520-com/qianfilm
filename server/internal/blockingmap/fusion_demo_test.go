package blockingmap

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// FUSION_DEMO=/path/to/background.png go test ./internal/blockingmap -run TestFusionDemo -v
func TestFusionDemo(t *testing.T) {
	background := os.Getenv("FUSION_DEMO")
	output := os.Getenv("FUSION_DEMO_OUT")
	if background == "" || output == "" {
		t.Skip("FUSION_DEMO not set")
	}
	dir := t.TempDir()
	actor := filepath.Join(dir, "actor.png")
	img := image.NewRGBA(image.Rect(0, 0, 120, 260))
	skin := color.RGBA{R: 226, G: 188, B: 154, A: 255}
	shirt := color.RGBA{R: 46, G: 92, B: 170, A: 255}
	pants := color.RGBA{R: 38, G: 42, B: 52, A: 255}
	for y := 0; y < 260; y++ {
		for x := 0; x < 120; x++ {
			switch {
			case y < 52 && x > 38 && x < 82:
				img.SetRGBA(x, y, skin)
			case y < 88 && x > 34 && x < 86:
				img.SetRGBA(x, y, skin)
			case y >= 88 && y < 188 && x > 22 && x < 98:
				img.SetRGBA(x, y, shirt)
			case y >= 188 && y < 252 && x > 34 && x < 86:
				img.SetRGBA(x, y, pants)
			}
		}
	}
	file, err := os.Create(actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
	err = RenderFusion(context.Background(), os.Getenv("FFMPEG"), background, []FusionActor{
		{Image: actor, Position: Point{X: 18, Y: 70}, Start: 0, End: 4,
			Path: []Waypoint{{Point: Point{X: 18, Y: 70}, Time: 0}, {Point: Point{X: 48, Y: 58}, Time: 2}, {Point: Point{X: 82, Y: 44}, Time: 4}}},
	}, 4, output)
	if err != nil {
		t.Fatal(err)
	}
}
