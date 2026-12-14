package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/bonnie"
)

func TestBonnieLoginPackagedAppOrigin(t *testing.T) {
	client, err := bonnie.New(bonnie.Config{BaseURL: "https://iam.example.test", ClientID: "fixture", ClientSecret: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewAuthHandler(nil, true)
	handler.SetBonnie(client)
	gin.SetMode(gin.TestMode)
	app := gin.New()
	app.Use(apperr.Recovery())
	app.POST("/auth/bonnie/login", handler.BonnieLogin)

	for _, tc := range []struct {
		name    string
		origin  string
		referer string
		client  string
		token   string
		status  int
	}{
		{"app file origin", "null", "file:///android_asset/www/index.html", "", "1", http.StatusBadRequest},
		{"app localhost origin", "http://localhost:8080", "", "", "1", http.StatusBadRequest},
		{"app client header", "https://unrelated.example.test", "https://unrelated.example.test", "app", "1", http.StatusBadRequest},
		{"browser null origin without token", "null", "file:///tmp/sandbox.html", "", "", http.StatusForbidden},
		{"browser unrelated with token", "https://unrelated.example.test", "", "", "1", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/auth/bonnie/login", strings.NewReader(`{"password":"fixture"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Sec-Fetch-Site", "cross-site")
			request.Header.Set("Origin", tc.origin)
			request.Header.Set("Referer", tc.referer)
			request.Header.Set("X-Qianfilm-Token-Auth", tc.token)
			if tc.client != "" {
				request.Header.Set("X-Qianfilm-Client", tc.client)
			}
			response := httptest.NewRecorder()
			app.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("got %d, want %d: %s", response.Code, tc.status, response.Body)
			}
		})
	}
}

func TestBonnieLoginMiniProgramOrigin(t *testing.T) {
	const weChat = "https://servicewechat.com"
	const frame = weChat + "/wx-fixture/349/page-frame.html"
	t.Setenv("WECHAT_MINI_APP_ID", "wx-fixture")
	client, err := bonnie.New(bonnie.Config{BaseURL: "https://iam.example.test", ClientID: "fixture", ClientSecret: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewAuthHandler(nil, true)
	handler.SetBonnie(client)
	gin.SetMode(gin.TestMode)
	app := gin.New()
	app.Use(apperr.Recovery())
	app.POST("/auth/bonnie/login", handler.BonnieLogin)

	for _, tc := range []struct {
		name     string
		site     string
		origin   string
		referer  string
		token    string
		mimeType string
		status   int
	}{
		{"WeChat frame", "cross-site", weChat, frame, "1", "application/json", http.StatusBadRequest},
		{"WeChat without frame referer", "cross-site", weChat, "", "1", "application/json", http.StatusBadRequest},
		{"WeChat native without referer", "cross-site", "", "", "1", "application/json", http.StatusBadRequest},
		{"WeChat native", "cross-site", "", frame, "1", "application/json; charset=utf-8", http.StatusBadRequest},
		{"same-origin Web", "same-origin", "https://qianfilm.example.test", "", "", "application/json", http.StatusBadRequest},
		{"different mini program", "cross-site", weChat, weChat + "/wx-other/349/page-frame.html", "1", "application/json", http.StatusForbidden},
		{"unrelated browser origin", "cross-site", "https://unrelated.example.test", frame, "1", "application/json", http.StatusForbidden},
		{"similar host", "cross-site", "", "https://servicewechat.com.example.test/wx-fixture/349/page-frame.html", "1", "application/json", http.StatusForbidden},
		{"wrong path", "cross-site", weChat, weChat + "/wx-fixture/349/extra/page-frame.html", "1", "application/json", http.StatusForbidden},
		{"no token request", "cross-site", weChat, frame, "", "application/json", http.StatusForbidden},
		{"non-JSON content", "cross-site", weChat, frame, "1", "text/plain", http.StatusUnsupportedMediaType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An invalid phone reaches field validation without contacting Bonnie or writing a session.
			request := httptest.NewRequest(http.MethodPost, "/auth/bonnie/login", strings.NewReader(`{"password":"fixture"}`))
			request.Header.Set("Content-Type", tc.mimeType)
			request.Header.Set("Sec-Fetch-Site", tc.site)
			request.Header.Set("Origin", tc.origin)
			request.Header.Set("Referer", tc.referer)
			request.Header.Set("X-Qianfilm-Token-Auth", tc.token)
			response := httptest.NewRecorder()
			app.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("got %d, want %d: %s", response.Code, tc.status, response.Body)
			}
		})
	}
}
