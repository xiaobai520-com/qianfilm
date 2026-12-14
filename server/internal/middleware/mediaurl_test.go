package middleware

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/storage"
)

type mediaURLTestDriver struct{ storage.Driver }

func (mediaURLTestDriver) Remote() bool                                                { return true }
func (mediaURLTestDriver) URL(key string) string                                       { return "https://cdn.example.test/media/" + key }
func (mediaURLTestDriver) Put(context.Context, string, io.Reader, int64, string) error { return nil }

func TestMediaURLStreamsMCPAcknowledgementBeforeHandlerReturns(t *testing.T) {
	previous := storage.Default()
	storage.SetDefault(mediaURLTestDriver{})
	t.Cleanup(func() { storage.SetDefault(previous) })
	const path = "/qianapi/integrations/bonnie/v1/mcp"
	const ack = "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/subscriptions/acknowledged\"}\n\n"
	const heartbeat = ":\n\n"
	recorder := httptest.NewRecorder()
	app := gin.New()
	app.Use(MediaPublicURL())
	app.POST(path, func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = c.Writer.Write([]byte(ack))
		c.Writer.Flush()
		if !recorder.Flushed || recorder.Body.String() != ack {
			t.Errorf("subscription open but no acknowledgement delivered: %q", recorder.Body.String())
		}
		_, _ = c.Writer.WriteString(heartbeat)
		c.Writer.Flush()
		if recorder.Body.String() != ack+heartbeat {
			t.Errorf("heartbeat delayed: %q", recorder.Body.String())
		}
	})
	app.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path, nil))
	if recorder.Body.String() != ack+heartbeat {
		t.Fatalf("event stream changed on close: %q", recorder.Body.String())
	}
}

func TestMediaURLRewriteDoesNotBufferDownloads(t *testing.T) {
	previous := storage.Default()
	storage.SetDefault(mediaURLTestDriver{})
	t.Cleanup(func() { storage.SetDefault(previous) })
	for _, path := range []string{"/qianapi/gallery/works/fixture/video", "/qianapi/app/download/fixture", "/qianapi/future-download"} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			app := gin.New()
			app.Use(MediaPublicURL())
			app.GET(path, func(c *gin.Context) {
				c.Header("Content-Type", "video/mp4")
				c.Header("Content-Range", "bytes 0-65535/999999")
				c.Status(http.StatusPartialContent)
				_, _ = c.Writer.Write([]byte(strings.Repeat("x", 65536)))
				if recorder.Body.Len() != 65536 {
					t.Fatal("download was buffered until handler completion")
				}
			})
			app.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
			if recorder.Code != http.StatusPartialContent || recorder.Header().Get("Content-Range") == "" {
				t.Fatal("range response was changed")
			}
		})
	}
	app := gin.New()
	app.Use(MediaPublicURL())
	app.GET("/json", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"url": "/media/fixture.png"}) })
	r := httptest.NewRecorder()
	app.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/json", nil))
	if !strings.Contains(r.Body.String(), "https://cdn.example.test/media/fixture.png") {
		t.Fatal("JSON media mapping stopped working")
	}
}
