package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qianfilm/internal/handler"
)

func TestBonnieDramaOnlyRegistersMCP(t *testing.T) {
	engine := New(Deps{BonnieDrama: &handler.BonnieDramaHandler{}})
	const prefix = "/qianapi/integrations/bonnie/v1"
	found := false
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, prefix+"/") {
			continue
		}
		if route.Path != prefix+"/mcp" {
			t.Errorf("unexpected Bonnie integration route %s %s", route.Method, route.Path)
		}
		if route.Path == prefix+"/mcp" && route.Method == http.MethodPost {
			found = true
		}
	}
	if !found {
		t.Fatal("Bonnie MCP route is not registered")
	}
	// The endpoint exists but has no signing key in this fixture, so an
	// unauthenticated request must be refused rather than falling through to
	// the SPA or a 404.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, prefix+"/mcp", nil)
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusUnauthorized {
		t.Fatalf("unexpected unauthenticated MCP response: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, prefix+"/drama/one-click/quote", nil)
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("retired plugin response: %d %s", rec.Code, rec.Body)
	}
}
