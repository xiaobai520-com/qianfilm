package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/db"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

func TestReplacePromptTextMySQL(t *testing.T) {
	dsn := os.Getenv("QIANFILM_PROVIDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set QIANFILM_PROVIDER_TEST_MYSQL_DSN to use temporary tables")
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
	for _, ddl := range []string{
		`CREATE TEMPORARY TABLE projects (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), title VARCHAR(120), data TEXT, version INT, archived BOOLEAN, created_at DATETIME, updated_at DATETIME)`,
		`CREATE TEMPORARY TABLE revisions (id BIGINT PRIMARY KEY AUTO_INCREMENT, project_id VARCHAR(36), version INT, data TEXT, created_at DATETIME)`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	const find = "河岸薄雾"
	p := domain.Project{ID: "series", Title: "测试剧", Episodes: []domain.Episode{
		{ID: "one", Shots: []domain.Shot{{ID: "a", Description: find, Duration: 5, Video: "/media/old.mp4",
			Direction: map[string]any{provider.PromptOverrideKey: find + "，" + find}}}},
		{ID: "two", Shots: []domain.Shot{{ID: "b", Description: find, Duration: 5}}},
	}}
	raw, _ := json.Marshal(p)
	if _, err := sqlDB.Exec(`INSERT INTO projects VALUES ('series','owner',?, ?,1,FALSE,NOW(),NOW())`, p.Title, string(raw)); err != nil {
		t.Fatal(err)
	}
	repository := repo.NewProjectRepo(database)
	h := NewShotHandler(repository, "", "")
	router := gin.New()
	router.Use(apperr.Recovery())
	router.POST("/projects/:id/segment-prompts/replace", func(c *gin.Context) {
		c.Set("userID", "owner")
		h.ReplacePromptText(c)
	})
	post := func(body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/projects/series/segment-prompts/replace", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("status %d: %s", res.Code, res.Body.String())
		}
		return res
	}
	res := post(`{"revision":1,"episodeId":"one","find":"河岸薄雾","replace":"河岸朝霞"}`, http.StatusOK)
	if !strings.Contains(res.Body.String(), `"matches":2`) {
		t.Fatal(res.Body.String())
	}
	post(`{"revision":1,"find":"河岸薄雾","replace":"误覆盖"}`, http.StatusConflict)
	post(`{"revision":2,"find":"河岸薄雾","replace":"露水晨光"}`, http.StatusOK)
	stored, err := repository.GetOwned("series", "owner")
	if err != nil {
		t.Fatal(err)
	}
	first, second := stored.Episodes[0].Shots[0], stored.Episodes[1].Shots[0]
	secondPrompt, _ := second.Direction[provider.PromptOverrideKey].(string)
	if first.Direction[provider.PromptOverrideKey] != "河岸朝霞，河岸朝霞" || first.Video != "/media/old.mp4" ||
		!strings.Contains(secondPrompt, "露水晨光") {
		t.Fatalf("incorrect stored result: %+v %+v", first, second)
	}
}
