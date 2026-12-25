package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestImageSubmissionGatePreventsUpstreamCall(t *testing.T) {
	var called atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer upstream.Close()
	cfg := &Config{Mode: "live", ImageProvider: "compatible", ImageBase: upstream.URL, ImageKey: "test", ImageModel: "gpt-image-1"}
	cancelled := errors.New("job cancelled before submission")
	ctx := WithImageSubmission(context.Background(), func(context.Context) error { return cancelled })
	_, err := GenerateCanvasImage(ctx, upstream.Client(), cfg, "character", "test", "test prompt", nil, t.TempDir(), CanvasImageSettings{})
	if !errors.Is(err, cancelled) || called.Load() {
		t.Fatalf("expected rejection before the image request, got %v (upstream called: %t)", err, called.Load())
	}
	_, _ = GenerateCanvasImage(context.Background(), upstream.Client(), cfg, "character", "test", "test prompt", nil, t.TempDir(), CanvasImageSettings{})
	if !called.Load() {
		t.Fatal("image provider was not reached without a submission gate")
	}
}
