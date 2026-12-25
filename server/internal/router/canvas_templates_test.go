package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"qianfilm/internal/apipath"
)

func TestCanvasTemplateRoutesReachAuthentication(t *testing.T) {
	router := New(Deps{})
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/admin/canvas-templates?kind=character"},
		{http.MethodPost, "/admin/canvas-templates"},
		{http.MethodPost, "/admin/canvas-templates/upload"},
		{http.MethodDelete, "/admin/canvas-templates/sample?kind=shot"},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(route.method, apipath.Prefix+route.path, nil))
		if response.Code != http.StatusUnauthorized {
			t.Errorf("%s %s returned %d, expected authentication: %s", route.method, route.path, response.Code, response.Body.String())
		}
	}
}
