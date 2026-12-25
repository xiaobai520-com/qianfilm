package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type requestTransport func(*http.Request) (*http.Response, error)

func (f requestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestGenerationPostDoesNotRetryTransportError(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: requestTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("connection closed before response")
	})}
	_, _, err := RequestRaw(context.Background(), client, "https://provider.example/generate", "", map[string]any{}, time.Second, 1024)
	if err == nil || calls != 1 {
		t.Fatalf("expected a single failed generation request, got %d calls, error %v", calls, err)
	}
}

func TestChatCompletionsDoesNotRetryRejectedParameters(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unsupported response_format", http.StatusBadRequest)
	}))
	defer server.Close()
	_, err := RequestChatCompletions(context.Background(), server.Client(), &Config{TextBase: server.URL, TextTimeout: 2},
		map[string]any{"response_format": map[string]string{"type": "json_object"}})
	if err == nil || calls.Load() != 1 {
		t.Fatalf("expected a single rejected chat request, got %d calls, error %v", calls.Load(), err)
	}
}
