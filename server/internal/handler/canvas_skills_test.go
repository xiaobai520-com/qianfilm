package handler

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"qianfilm/internal/apperr"
	"qianfilm/internal/db"
	"qianfilm/internal/provider"
)

func TestUploadedCanvasSkillIsMarkdown(t *testing.T) {
	skill, err := parseUploadedSkill("SKILL.md", "\ufeff---\r\nname: 分镜草稿\r\ndescription: 写分镜\r\n---\r\n只输出简短的画面描述。")
	if err != nil || skill.Name != "分镜草稿" || skill.Description != "写分镜" || skill.Markdown != "只输出简短的画面描述。" {
		t.Fatalf("unexpected skill: %+v (%v)", skill, err)
	}
	for _, fixture := range []struct{ name, text string }{
		{"skill.zip", "valid Markdown"}, {"skill.md", "some\x00text"},
		{"skill.md", strings.Repeat("a", canvasSkillMaxBytes+1)},
	} {
		if _, err := parseUploadedSkill(fixture.name, fixture.text); err == nil {
			t.Fatalf("accepted invalid file: %s", fixture.name)
		}
	}
}

func TestCanvasSkillPinningMySQL(t *testing.T) {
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
		`CREATE TEMPORARY TABLE canvas_skills (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), name VARCHAR(100), description VARCHAR(300), markdown TEXT, enabled BOOL, revision BIGINT)`,
		`INSERT INTO canvas_skills VALUES ('private','owner','私有','', 'PRIVATE_MARKDOWN', TRUE,2), ('official','','官方','','OFFICIAL_MARKDOWN',TRUE,1), ('off','','未发布','','NOT_PUBLIC',FALSE,1)`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	input := func(id string, revision int64) map[string]any {
		return map[string]any{"skillId": id, "skillRevision": revision, "messages": []any{map[string]any{"role": "system", "content": "return schema only"}, map[string]any{"role": "user", "content": "make storyboard"}}}
	}
	for _, tc := range []struct {
		id, user, text string
		revision       int64
		status         int
	}{
		{"private", "owner", "PRIVATE_MARKDOWN", 2, 0}, {"official", "viewer", "OFFICIAL_MARKDOWN", 1, 0},
		{"private", "viewer", "", 2, 404}, {"off", "owner", "", 1, 404}, {"private", "owner", "", 1, 409},
	} {
		request := input(tc.id, tc.revision)
		err := pinCanvasSkill(context.Background(), gdb, tc.user, provider.CanvasStructureJob, request)
		if tc.status != 0 {
			var app *apperr.AppError
			if !errors.As(err, &app) || app.Status != tc.status {
				t.Fatalf("%s: expected %d, got %v", tc.id, tc.status, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		messages, err := provider.CanvasTextMessages(request)
		if err != nil || len(messages) != 2 || messages[0]["content"] != "return schema only" ||
			!strings.Contains(messages[1]["content"].(string), tc.text) || request["skillId"] != nil {
			t.Fatalf("incorrect pinned messages: %v (%v)", messages, err)
		}
	}
}
