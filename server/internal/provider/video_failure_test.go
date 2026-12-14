package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestYuanjetVideoPreparesSmallSceneReferenceAndReportsFailure(t *testing.T) {
	ffmpeg := os.Getenv("FFMPEG_PATH")
	if ffmpeg == "" {
		var err error
		ffmpeg, err = exec.LookPath("ffmpeg")
		if err != nil {
			t.Skip("FFmpeg is required to verify the resized reference")
		}
	}
	const fileName = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.jpg"
	const taskID = "task_fixture"
	const key = "fixture-model-key"
	const model = "cdance2.0-fast-0807"
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewRGBA(image.Rect(0, 0, 474, 266)), nil); err != nil {
		t.Fatal(err)
	}
	mediaDir := t.TempDir()
	imagePath := filepath.Join(mediaDir, fileName)
	if err := os.WriteFile(imagePath, original.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var submits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /videos":
			submits.Add(1)
			var request struct {
				Content []struct {
					Role  string `json:"role"`
					Image struct {
						URL string `json:"url"`
					} `json:"image_url"`
				} `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Content) != 2 {
				t.Errorf("decode video request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			ref := request.Content[1]
			_, encoded, _ := strings.Cut(ref.Image.URL, ",")
			imageBytes, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || ref.Role != "reference_image" {
				t.Errorf("expected one valid reference_image, role=%s, error=%v", ref.Role, err)
			}
			config, _, err := image.DecodeConfig(bytes.NewReader(imageBytes))
			if err != nil || config.Width != 535 || config.Height != 300 {
				t.Errorf("expected the proportionally resized 535 × 300 reference, got %d × %d (%v)", config.Width, config.Height, err)
			}
			_, _ = io.WriteString(w, `{"id":"`+taskID+`"}`)
		case "GET /videos/" + taskID:
			_, _ = io.WriteString(w, `{"status":"failed","error":{"code":"InputImageInvalid","message":"reference image was rejected; Bearer `+key+` https://media.example.test/image.jpg?signature=private"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	cfg := &Config{VideoBase: upstream.URL, VideoKey: key, VideoTimeout: 5000, VideoPollMs: 1}
	native := map[string]any{"model": model, "content": []map[string]any{
		{"type": "text", "text": "fixture"},
		{"type": "image_url", "image_url": map[string]any{"url": "/media/" + fileName}, "role": "reference_image"},
	}}
	var remote any
	for attempt := range 2 {
		_, err := generateYuanjet(context.Background(), upstream.Client(), cfg, ffmpeg, mediaDir, native, model, "fixture-output", VideoOptions{
			Resume: remote,
			OnCreated: func(created map[string]any) {
				if attempt != 0 {
					t.Error("retry submitted another provider job")
				}
				remote = created
			},
		})
		if err == nil || !strings.Contains(err.Error(), "InputImageInvalid") || !strings.Contains(err.Error(), taskID) ||
			!strings.Contains(err.Error(), "reference image was rejected") || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "signature=private") {
			t.Fatalf("expected sanitized provider failure details, got %v", err)
		}
	}
	if submits.Load() != 1 {
		t.Fatalf("provider submissions: %d, want 1", submits.Load())
	}
	if saved, err := os.ReadFile(imagePath); err != nil || !bytes.Equal(saved, original.Bytes()) {
		t.Fatal("the original standing reference should keep its saved pixels")
	}
}
