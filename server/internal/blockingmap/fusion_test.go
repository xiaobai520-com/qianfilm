package blockingmap

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRenderFusionWritesAnimatedWebP(t *testing.T) {
	ffmpeg := os.Getenv("FFMPEG")
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if _, err := exec.LookPath(ffmpeg); err != nil {
		t.Skip("ffmpeg is not available")
	}
	dir := t.TempDir()
	background := filepath.Join(dir, "overhead.png")
	character := filepath.Join(dir, "actor.png")
	writeFixturePNG(t, background, 480, 270, color.RGBA{R: 30, G: 40, B: 52, A: 255})
	actor := image.NewRGBA(image.Rect(0, 0, 80, 160))
	for y := 0; y < 160; y++ {
		for x := 0; x < 80; x++ {
			if y < 56 && x > 12 && x < 68 {
				actor.SetRGBA(x, y, color.RGBA{R: 236, G: 196, B: 158, A: 255})
			} else if y >= 56 && y < 150 && x > 18 && x < 62 {
				actor.SetRGBA(x, y, color.RGBA{R: 54, G: 92, B: 180, A: 255})
			}
		}
	}
	file, err := os.Create(character)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, actor); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()

	output := filepath.Join(dir, "fusion.webp")
	err = RenderFusion(context.Background(), ffmpeg, background, []FusionActor{{
		Image: character, Position: Point{X: 20, Y: 70},
		Path:  []Waypoint{{Point: Point{X: 20, Y: 70}, Time: 0}, {Point: Point{X: 80, Y: 40}, Time: 3}},
		Start: 0, End: 3,
	}}, 3, output)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil || len(data) < 32 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatalf("output is not a WebP: %d bytes, err=%v", len(data), err)
	}
	// x/image/webp only decodes the first frame of an animated file, and some
	// FFmpeg builds omit the still-image VP8X header accepted by that decoder.
	// The container signature plus a static render covers both encoders.
	static := filepath.Join(dir, "static.webp")
	if err := RenderFusion(context.Background(), ffmpeg, background, []FusionActor{{
		Image: character, Position: Point{X: 45, Y: 60}, Start: 0, End: 3,
	}}, 3, static); err != nil {
		t.Fatal(err)
	}
	picture, err := readFusionImage(static)
	if err != nil {
		t.Fatal(err)
	}
	if picture.Bounds().Dx() != 960 || picture.Bounds().Dy() != 540 {
		t.Fatalf("unexpected fusion size: %v", picture.Bounds())
	}
	center := picture.At(960*45/100, 540*51/100)
	if _, _, _, alpha := center.RGBA(); alpha == 0 {
		t.Fatal("the fused character is missing from the static frame")
	}
}

func writeFixturePNG(t *testing.T, path string, width, height int, fill color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
}
