package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/db"
	"qianfilm/internal/model"
)

func TestCanvasTemplateAdminAndActiveListMySQL(t *testing.T) {
	dsn := os.Getenv("QIANFILM_PROVIDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set QIANFILM_PROVIDER_TEST_MYSQL_DSN for temporary-table integration tests")
	}
	gdb, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	for _, ddl := range []string{
		`CREATE TEMPORARY TABLE canvas_templates (id VARCHAR(36) PRIMARY KEY, kind VARCHAR(16), name VARCHAR(100), description VARCHAR(240), image VARCHAR(1024), cover VARCHAR(1024), scene_grid_count INT NOT NULL DEFAULT 0, prompt TEXT, sort_order INT, enabled BOOL, created_at DATETIME(6), updated_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE system_admin_audit (id VARCHAR(36) PRIMARY KEY, actor VARCHAR(36), action VARCHAR(64), target VARCHAR(36), created_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE users (id VARCHAR(36) PRIMARY KEY, avatar VARCHAR(200))`,
		`CREATE TEMPORARY TABLE follows (follower_id VARCHAR(36), followee_id VARCHAR(36))`,
		`CREATE TEMPORARY TABLE gallery_works (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), owner_name VARCHAR(100), project_id VARCHAR(36), episode_id VARCHAR(36), title VARCHAR(100), description TEXT, script TEXT, cover VARCHAR(200), video VARCHAR(200), duration DOUBLE, ratio VARCHAR(10), visibility VARCHAR(16), like_count INT, comment_count INT, created_at DATETIME, updated_at DATETIME, assets TEXT, canvas_node_count INT NOT NULL DEFAULT 0)`,
		`INSERT INTO gallery_works (id,owner_id,owner_name,project_id,episode_id,title,description,script,cover,video,duration,ratio,visibility,like_count,comment_count,created_at,updated_at) VALUES ('public-work','owner','Creator','','','Public preview','','private script','','',5,'16:9','public',0,0,NOW(),NOW()), ('private-work','owner','Creator','','','Private preview','','','','',5,'16:9','private',0,0,NOW(),NOW())`,
		`INSERT INTO system_admins VALUES ('canvas-template-admin')`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	h := NewAdminHandler(gdb, auth.New(gdb, "test-only", time.Hour, 0, false, false), nil)
	mediaDir := t.TempDir()
	h.SetMediaDir(mediaDir)
	const styleImage = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
	if err := os.WriteFile(filepath.Join(mediaDir, styleImage), []byte("fixture image"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(apperr.Recovery(), func(c *gin.Context) {
		if c.GetHeader("Test-Admin") == "yes" {
			c.Set("user", &model.User{ID: "canvas-template-admin"})
		}
	})
	r.GET("/templates", h.CanvasTemplates)
	r.GET("/admin/templates", h.AdminCanvasTemplates)
	r.POST("/admin/templates", h.SaveCanvasTemplate)
	r.DELETE("/admin/templates/:id", h.DeleteCanvasTemplate)
	r.GET("/home/styles", h.HomeStyles)
	r.GET("/home/styles/image/:id", h.HomeStyleImage)
	gallery := &GalleryHandler{db: gdb}
	r.GET("/gallery", gallery.Feed)
	r.GET("/gallery/works/:id", gallery.Get)
	r.GET("/gallery/works/:id/video", gallery.Video)
	request := func(method, route, body string, admin bool, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, route, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if admin {
			req.Header.Set("Test-Admin", "yes")
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s got %d, want %d (%s)", method, route, res.Code, status, res.Body.String())
		}
		return res.Body.String()
	}
	const shot = `{"kind":"shot","name":"Shot Example","image":"https://example.com/shot.webp","prompt":"Use a centered composition","enabled":true}`
	const shape = `{"kind":"character","name":"Character Example","image":"https://example.com/character.webp","prompt":"Create a character sheet","enabled":true}`
	request(http.MethodPost, "/admin/templates", shot, false, 403)
	request(http.MethodPost, "/admin/templates", shape, true, 200)
	request(http.MethodPost, "/admin/templates", `{"kind":"movement","name":"运镜测试","image":"https://example.com/camera.webp","prompt":"缓慢推近","enabled":true}`, true, 200)
	request(http.MethodPost, "/admin/templates", `{"kind":"movement","name":"未启用运镜","image":"https://example.com/camera.webp","prompt":"镜头向左","enabled":false}`, true, 200)
	if movements := request(http.MethodGet, "/templates?kind=movement", "", false, 200); !strings.Contains(movements, "缓慢推近") || strings.Contains(movements, "未启用运镜") || strings.Contains(movements, "Character Example") {
		t.Fatalf("unexpected movement catalog: %s", movements)
	}
	characters := request(http.MethodGet, "/templates?kind=character", "", false, 200)
	if !strings.Contains(characters, "Character Example") || !strings.Contains(characters, "Create a character sheet") || !strings.Contains(characters, "https://example.com/character.webp") {
		t.Fatalf("enabled character template was not published to the canvas: %s", characters)
	}
	var saved struct{ Template struct{ ID string } }
	if err := json.Unmarshal([]byte(request(http.MethodPost, "/admin/templates", shot, true, 200)), &saved); err != nil || saved.Template.ID == "" {
		t.Fatalf("missing saved template ID: %v", err)
	}
	active := request(http.MethodGet, "/templates?kind=shot", "", false, 200)
	if !strings.Contains(active, "Use a centered composition") || strings.Contains(active, "Character Example") {
		t.Fatalf("shot catalog did not isolate its kind: %s", active)
	}
	update := strings.Replace(shot, `"enabled":true`, `"enabled":false,"id":"`+saved.Template.ID+`"`, 1)
	request(http.MethodPost, "/admin/templates", update, true, 200)
	if active = request(http.MethodGet, "/templates?kind=shot", "", false, 200); !strings.Contains(active, `"templates":[]`) {
		t.Fatalf("disabled template remained active: %s", active)
	}
	request(http.MethodDelete, "/admin/templates/"+saved.Template.ID+"?kind=character", "", true, 404)
	request(http.MethodDelete, "/admin/templates/"+saved.Template.ID+"?kind=shot", "", true, 200)
	const style = `{"kind":"style","name":"测试画风","description":"2D","image":"/media/` + styleImage + `","enabled":true}`
	if err := json.Unmarshal([]byte(request(http.MethodPost, "/admin/templates", style, true, 200)), &saved); err != nil || saved.Template.ID == "" {
		t.Fatalf("style ID missing: %v", err)
	}
	if live := request(http.MethodGet, "/home/styles", "", false, 200); !strings.Contains(live, "/qianapi/home/styles/image/"+saved.Template.ID) || strings.Contains(live, "Character Example") {
		t.Fatalf("public homepage styles returned wrong rows or image URLs: %s", live)
	}
	if got := request(http.MethodGet, "/home/styles/image/"+saved.Template.ID, "", false, 200); got != "fixture image" {
		t.Fatalf("unexpected style image: %q", got)
	}
	request(http.MethodPost, "/admin/templates", strings.Replace(style, `"enabled":true`, `"enabled":false,"id":"`+saved.Template.ID+`"`, 1), true, 200)
	request(http.MethodGet, "/home/styles/image/"+saved.Template.ID, "", false, 404)
	if feed := request(http.MethodGet, "/gallery", "", false, 200); !strings.Contains(feed, "Public preview") || strings.Contains(feed, "Private preview") || strings.Contains(feed, "private script") {
		t.Fatalf("unexpected anonymous gallery feed: %s", feed)
	}
	request(http.MethodGet, "/gallery?scope=mine", "", false, 401)
	if detail := request(http.MethodGet, "/gallery/works/public-work", "", false, 200); !strings.Contains(detail, "Public preview") {
		t.Fatalf("unexpected anonymous gallery work: %s", detail)
	}
	request(http.MethodGet, "/gallery/works/private-work", "", false, 404)
	request(http.MethodGet, "/gallery/works/private-work/video", "", false, 404)
}
