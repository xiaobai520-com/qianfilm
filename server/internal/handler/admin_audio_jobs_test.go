package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/db"
	"qianfilm/internal/model"
)

func TestAdminAudioJobsFindsOlderTasksAndAllSourcesMySQL(t *testing.T) {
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
		`CREATE TEMPORARY TABLE users (id VARCHAR(36) PRIMARY KEY, username VARCHAR(64))`,
		`CREATE TEMPORARY TABLE projects (id VARCHAR(36) PRIMARY KEY, title VARCHAR(100), data TEXT)`,
		`CREATE TEMPORARY TABLE library (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), name VARCHAR(100))`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE jobs (id VARCHAR(36) PRIMARY KEY, kind VARCHAR(32), status VARCHAR(20), progress INT, input LONGTEXT, error TEXT, project_id VARCHAR(36), owner_id VARCHAR(36), run_id VARCHAR(32), created_at DATETIME, updated_at DATETIME)`,
		`INSERT INTO system_admins VALUES ('audio-admin')`,
		`INSERT INTO users VALUES ('owner','demo-user')`,
		`INSERT INTO projects VALUES ('project','整剧项目','{}')`,
		`INSERT INTO library VALUES ('role','owner','测试角色')`,
		`INSERT INTO jobs VALUES
			('legacy-audio','speech','completed',100,'{}','','project','owner','',CURRENT_TIMESTAMP - INTERVAL 1 DAY,NOW()),
			('role-audio','voice-design','failed',30,'{}','生成接口拒绝','role','owner','',CURRENT_TIMESTAMP - INTERVAL 1 DAY,NOW()),
			('canvas-audio','canvas-node','queued',0,'{"targets":[{"kind":"speech"}]}','','project','owner','',CURRENT_TIMESTAMP - INTERVAL 1 DAY,NOW()),
			('batch-audio','batch','running',25,'{"targets":[{"kind":"image"},{"kind":"speech"}]}','','project','owner','',CURRENT_TIMESTAMP - INTERVAL 1 DAY,NOW()),
			('image-only','canvas-node','completed',100,'{"targets":[{"kind":"image"}]}','','project','owner','',NOW(),NOW())`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 101 {
		if _, err := sqlDB.Exec(`INSERT INTO jobs VALUES (?,'image','completed',100,'bad JSON','','project','owner','',NOW(),NOW())`, fmt.Sprintf("image-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	h := NewAdminHandler(gdb, auth.New(gdb, "test-only", time.Hour, 0, false, false), nil)
	r := gin.New()
	r.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", &model.User{ID: "audio-admin"}) })
	r.GET("/admin/jobs", h.JobsList)
	request := func(route string, out any) {
		t.Helper()
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, route, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("status %d: %s", res.Code, res.Body.String())
		}
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var page struct {
		Items []struct {
			ID, ProjectTitle, Error string
			AudioTask               bool
		}
		Total int
	}
	request("/admin/jobs?page=1&category=audio", &page)
	if page.Total != 4 || len(page.Items) != 4 {
		t.Fatalf("expected all four older audio jobs, got %+v", page)
	}
	for _, item := range page.Items {
		if !item.AudioTask {
			t.Fatalf("audio type missing for %s", item.ID)
		}
	}
	request("/admin/jobs?page=1&category=audio&keyword=role-audio", &page)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ProjectTitle != "测试角色" || page.Items[0].Error == "" {
		t.Fatalf("role job search missed owner context or error: %+v", page)
	}
	var legacy []map[string]any
	request("/admin/jobs", &legacy)
	if len(legacy) != 100 {
		t.Fatalf("legacy response changed: got %d items", len(legacy))
	}
}
