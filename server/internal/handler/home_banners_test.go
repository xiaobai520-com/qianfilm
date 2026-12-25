package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/db"
	"qianfilm/internal/model"
)

func TestPCBannerLinkValidation(t *testing.T) {
	for _, address := range []string{"/templates", "/#/canvas/project", "https://example.com/event?a=1"} {
		if !validPCBannerLink(address) {
			t.Errorf("rejected %q", address)
		}
	}
	for _, address := range []string{"//example.com", "/%2Fexample.com", "/%5Cexample.com", "http://example.com", "javascript:alert(1)", "https://user@example.com", "https://"} {
		if validPCBannerLink(address) {
			t.Errorf("accepted %q", address)
		}
	}
}

func TestPCHomeBannersMySQL(t *testing.T) {
	dsn := os.Getenv("QIANFILM_PROVIDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set QIANFILM_PROVIDER_TEST_MYSQL_DSN to test with temporary MySQL tables")
	}
	database, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TEMPORARY TABLE miniapp_banners (id VARCHAR(36) PRIMARY KEY, platform VARCHAR(12) NOT NULL DEFAULT 'miniapp', image VARCHAR(1024), badge VARCHAR(64), title VARCHAR(200), subtitle VARCHAR(300), link VARCHAR(1024) NOT NULL DEFAULT '', sort_order INT, enabled BOOL, created_at DATETIME(6), updated_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE system_admin_audit (id VARCHAR(36) PRIMARY KEY, actor VARCHAR(36), action VARCHAR(64), target VARCHAR(36), created_at DATETIME(6))`,
		`INSERT INTO system_admins VALUES ('banner-admin')`,
		`INSERT INTO miniapp_banners (id,image,badge,title,subtitle,sort_order,enabled,created_at,updated_at) VALUES ('legacy','https://example.com/old.webp','','old miniapp','',0,TRUE,NOW(),NOW())`,
	} {
		if _, err := sqlDB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	h := NewAdminHandler(database, auth.New(database, "test-only", time.Hour, 0, false, false), nil)
	r := gin.New()
	r.Use(apperr.Recovery(), func(c *gin.Context) {
		if c.GetHeader("Test-Admin") == "yes" {
			c.Set("user", &model.User{ID: "banner-admin"})
		}
	})
	for _, platform := range []string{model.BannerMiniApp, model.BannerPC} {
		r.GET("/"+platform, h.BannersPublic(platform))
		r.POST("/admin/"+platform, h.BannerSave(platform))
		r.POST("/admin/"+platform+"/action", h.BannerAction(platform))
	}
	request := func(method, path, data string, admin bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if admin {
			req.Header.Set("Test-Admin", "yes")
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: got HTTP %d, expected %d (%s)", method, path, res.Code, status, res.Body.String())
		}
		return res
	}
	const first = `{"image":"https://example.com/first.webp","title":"First","enabled":true,"sort":20,"link":"/templates"}`
	const second = `{"image":"https://example.com/second.webp","title":"Second","enabled":true,"sort":10}`
	request(http.MethodPost, "/admin/pc", first, false, 403)
	request(http.MethodPost, "/admin/pc", `{"id":"legacy","image":"https://example.com/changed.webp","title":"override"}`, true, 404)
	request(http.MethodPost, "/admin/pc/action", `{"id":"legacy","action":"remove"}`, true, 404)
	if res := request(http.MethodGet, "/pc", "", false, 200); !strings.Contains(res.Body.String(), `"configured":false`) {
		t.Fatal("unconfigured PC should be distinguishable from a disabled campaign")
	}
	request(http.MethodPost, "/admin/pc", first, true, 200)
	res := request(http.MethodPost, "/admin/pc", second, true, 200)
	var saved struct{ Banner struct{ ID string } }
	if err := json.Unmarshal(res.Body.Bytes(), &saved); err != nil || saved.Banner.ID == "" {
		t.Fatalf("save did not return a banner ID: %v", err)
	}
	assertTitles := func(path string, want ...string) {
		t.Helper()
		var result struct{ Banners []struct{ Title string } }
		res := request(http.MethodGet, path, "", false, 200)
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || len(result.Banners) != len(want) {
			t.Fatalf("%s: %s", path, res.Body.String())
		}
		for i, title := range want {
			if result.Banners[i].Title != title {
				t.Fatalf("%s: %s", path, res.Body.String())
			}
		}
	}
	assertTitles("/pc", "Second", "First")
	assertTitles("/miniapp", "old miniapp")
	request(http.MethodPost, "/admin/pc", strings.Replace(second, `"enabled":true`, `"id":"`+saved.Banner.ID+`","enabled":false`, 1), true, 200)
	assertTitles("/pc", "First")
	const hideFirst = `UPDATE miniapp_banners SET enabled=FALSE WHERE platform='pc'`
	if _, err := sqlDB.Exec(hideFirst); err != nil {
		t.Fatal(err)
	}
	if res := request(http.MethodGet, "/pc", "", false, 200); !strings.Contains(res.Body.String(), `"configured":true`) || !strings.Contains(res.Body.String(), `"banners":[]`) {
		t.Fatal("disabling all PC banners must hide the carousel and not bring back default banners")
	}
}
