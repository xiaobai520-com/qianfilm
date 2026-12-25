package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGenerateCanvasAngleNeedsReference(t *testing.T) {
	dir := t.TempDir()
	filename := "11111111111111111111111111111111.png"
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filename), picture.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(picture.Bytes())
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/images/edits" || body["n"] != float64(1) || body["prompt"] != "从背面拍摄" {
			t.Errorf("unexpected angle image request: path=%s n=%v prompt=%v", r.URL.Path, body["n"], body["prompt"])
		}
		images, _ := body["images"].([]any)
		if len(images) != 1 {
			t.Errorf("expected one reference image, got %d", len(images))
		} else if first, _ := images[0].(map[string]any); !strings.HasSuffix(strOf(first["image_url"]), encoded) {
			t.Error("reference pixels were not sent to the model")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": encoded}}})
	}))
	defer model.Close()
	cfg := &Config{Mode: "live", ImageProvider: "compatible", ImageModel: "gpt-image-1", ImageBase: model.URL, ImageKey: "test"}
	settings := CanvasImageSettings{RequireReference: true}
	generate := func(reference string) (map[string]any, error) {
		return GenerateCanvasImage(context.Background(), model.Client(), cfg, "character", "angle", "从背面拍摄", []string{reference}, dir, settings)
	}
	if _, err := generate("/media/22222222222222222222222222222222.png"); err == nil || calls.Load() != 0 {
		t.Fatalf("missing reference must not reach the model: calls=%d error=%v", calls.Load(), err)
	}
	result, err := generate("/media/" + filename)
	if err != nil || calls.Load() != 1 {
		t.Fatalf("expected exactly one generation: calls=%d error=%v", calls.Load(), err)
	}
	output, err := os.ReadFile(filepath.Join(dir, filepath.Base(strOf(result["url"]))))
	if err != nil || !bytes.Equal(output, picture.Bytes()) {
		t.Fatalf("generated image was not saved: %v", err)
	}
}
