package provider

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestCanvasUpscalePreservesSourceAspect(t *testing.T) {
	binary := os.Getenv("REAL_ESRGAN_PATH")
	if binary == "" {
		t.Skip("set REAL_ESRGAN_PATH to run local Vulkan inference")
	}
	dir := t.TempDir()
	const name = "33333333333333333333333333333333.png"
	source := filepath.Join(dir, name)
	picture := image.NewNRGBA(image.Rect(0, 0, 90, 160))
	draw.Draw(picture, picture.Bounds(), image.NewUniform(color.NRGBA{R: 180, G: 90, B: 15, A: 255}), image.Point{}, draw.Src)
	var original bytes.Buffer
	if err := png.Encode(&original, picture); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, original.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	// No cloud model, API key or image gateway is configured.
	result, err := UpscaleCanvasImage(context.Background(), &Config{RealESRGANPath: binary}, "/media/"+name, dir)
	if err != nil {
		t.Fatal(err)
	}
	if result["model"] != RealESRGANModel || result["source"] != "local" || result["url"] == "/media/"+name {
		t.Fatalf("expected a separate local result: %v", result)
	}
	output, err := os.ReadFile(filepath.Join(dir, filepath.Base(strOf(result["url"]))))
	if err != nil {
		t.Fatal(err)
	}
	upscaled, err := png.DecodeConfig(bytes.NewReader(output))
	if err != nil || upscaled.Width != 360 || upscaled.Height != 640 {
		t.Fatalf("expected 360×640, got %d×%d: %v", upscaled.Width, upscaled.Height, err)
	}
	unchanged, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(unchanged, original.Bytes()) {
		t.Fatalf("original was changed: %v", err)
	}
}
