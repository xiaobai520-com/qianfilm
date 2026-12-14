package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// retryOnceTransport simulates a connection that fails before the request is
// written, then succeeds. The first failure must be retried because the
// provider never received the request.
type retryOnceTransport struct{ attempts int }

func (t *retryOnceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.attempts++
	if t.attempts == 1 {
		return nil, context.DeadlineExceeded
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"id":"ok"}`)),
		Request:    req,
	}, nil
}

func TestRequestRawRetriesWhenRequestWasNotSent(t *testing.T) {
	transport := &retryOnceTransport{}
	client := &http.Client{Transport: transport}
	data, _, err := RequestRaw(context.Background(), client, "https://example.test/v1/videos", "key",
		map[string]any{"model": "fixture"}, time.Second, 1024)
	if err != nil {
		t.Fatalf("request was not retried after a connect failure: %v", err)
	}
	if transport.attempts != 2 {
		t.Fatalf("expected one retry, got %d attempts", transport.attempts)
	}
	if string(data) != `{"id":"ok"}` {
		t.Fatalf("unexpected response body: %s", data)
	}
}

type alwaysFailTransport struct{ attempts int }

func (t *alwaysFailTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.attempts++
	return nil, errors.New("dial failed")
}

func TestRequestRawReportsUnsentRequest(t *testing.T) {
	transport := &alwaysFailTransport{}
	client := &http.Client{Transport: transport}
	_, _, err := RequestRaw(context.Background(), client, "https://example.test/v1/videos", "key",
		map[string]any{"model": "fixture"}, time.Second, 1024)
	if err == nil || !strings.Contains(err.Error(), "请求尚未发出") {
		t.Fatalf("an unsent request must say so instead of claiming a timeout: %v", err)
	}
	if transport.attempts != 2 {
		t.Fatalf("expected two attempts, got %d", transport.attempts)
	}
}