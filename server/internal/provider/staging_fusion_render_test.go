package provider

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"qianfilm/internal/domain"
)

func TestRenderShotStagingFusionWritesWebP(t *testing.T) {
	ffmpeg := os.Getenv("FFMPEG")
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if _, err := exec.LookPath(ffmpeg); err != nil {
		t.Skip("ffmpeg is not available")
	}
	dir := t.TempDir()
	background := filepath.Join(dir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png")
	character := filepath.Join(dir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.png")
	writeSolidPNG(t, background, 640, 360, color.RGBA{R: 44, G: 58, B: 76, A: 255})
	writeSolidPNG(t, character, 120, 240, color.RGBA{R: 80, G: 130, B: 210, A: 255})

	project := &domain.Project{
		ID: "p", Ratio: "16:9",
		Assets: []domain.Asset{
			{ID: "scene", Kind: "scene", Name: "湖岸", Image: "/media/" + filepath.Base(background)},
			{ID: "actor", Kind: "character", Name: "卡皮巴拉", Image: "/media/" + filepath.Base(character)},
		},
	}
	shot := &domain.Shot{
		ID: "s", Duration: 4, AssetIDs: []string{"scene", "actor"},
		Staging: &domain.Staging{Entries: []domain.StagingEntry{{
			AssetID: "actor", Start: 0, End: 4, X: floatPtr(10), Y: floatPtr(70), Position: "左侧",
			Path: []domain.StagingPathPoint{{X: 10, Y: 70, Time: 0}, {X: 70, Y: 40, Time: 4}},
		}}},
	}
	fusion, err := RenderShotStagingFusion(context.Background(), project, shot, "/media/"+filepath.Base(background), "", dir, ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	if !fusion.Animated || fusion.URL == "" || len(fusion.Signature) != 64 || fusion.Background != "/media/"+filepath.Base(background) {
		t.Fatalf("unexpected fusion result: %+v", fusion)
	}
	path := filepath.Join(dir, filepath.Base(fusion.URL))
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 32 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatalf("fusion output is not a WebP: %d bytes, %v", len(data), err)
	}
}

func writeSolidPNG(t *testing.T, path string, width, height int, fill color.RGBA) {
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

func floatPtr(v float64) *float64 { return &v }
