package handler

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/db"
	"qianfilm/internal/domain"
	"qianfilm/internal/features"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
)

func TestQuotaOverridesAndBatchConcurrency(t *testing.T) {
	for _, tc := range []struct{ configured, want int }{{0, 30}, {12, 12}, {billing.UnlimitedQuota, 0}} {
		stored, err := billing.NormalizeEntitlements(map[string]any{"limits": map[string]any{
			"projects": tc.configured, "storageMB": tc.configured, "dailyAI": tc.configured,
		}})
		if err != nil {
			t.Fatal(err)
		}
		limits := billing.ParseEntitlements(stored).Limits
		if billing.ResolveQuota(limits.Projects, 30) != tc.want || billing.ResolveQuota(limits.StorageMB, 30) != tc.want {
			t.Fatalf("quota did not survive normalization: %+v", limits)
		}
		personal, site := dailyAILimits(features.Quotas{AIUsageLimitsEnabled: true, UserDailyAILimit: 30, TotalDailyAILimit: 80}, limits)
		if personal != tc.want || site != 80 {
			t.Fatalf("wrong personal/site amounts: %d/%d", personal, site)
		}
	}
	ent := billing.Entitlements{Limits: billing.EntitlementLimits{ImageParallel: 2, VideoParallel: 3, CanvasParallel: 4}}
	for _, tc := range []struct {
		kind, target string
		want         float64
	}{{"batch", "shot-image", 2}, {"batch", "video", 3}, {"canvas-node", "", 4}} {
		input := map[string]any{"parallel": true, "parallelism": float64(12), "targets": []any{map[string]any{"kind": tc.target}, map[string]any{"kind": tc.target}}}
		applyJobParallelism(ent, tc.kind, input)
		if input["parallelism"] != tc.want {
			t.Fatalf("%s/%s concurrency = %v, want %v", tc.kind, tc.target, input["parallelism"], tc.want)
		}
	}
}

func TestMCPProjectLimitReceipt(t *testing.T) {
	for _, view := range []*DramaRunView{
		{Status: dramaStatusFailed, ErrorCode: apperr.ProjectLimitReached},
		{Status: dramaStatusFailed, ErrorCode: "DRAMA_INTERNAL_ERROR", ErrorMessage: "当前套餐最多 30 个项目（含已归档），请先删除不用的项目"},
	} {
		result := mcpDramaRunResult(view)
		if result["status"] != "failed" || result["error_code"] != apperr.ProjectLimitReached || result["user_message"] != "项目数量已达上限（已归档项目也计入）。" {
			t.Fatalf("unexpected project-limit receipt: %+v", result)
		}
	}
}

func TestEntitlementQuotaChecksMySQL(t *testing.T) {
	dsn := os.Getenv("QIANFILM_PROVIDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set QIANFILM_PROVIDER_TEST_MYSQL_DSN to test quota checks with temporary tables")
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
		`CREATE TEMPORARY TABLE billing_quota_locks (scope VARCHAR(32) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE users (id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE projects (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), title VARCHAR(120), data TEXT, version INT, archived BOOLEAN, created_at DATETIME, updated_at DATETIME)`,
		`CREATE TEMPORARY TABLE jobs (owner_id VARCHAR(36), kind VARCHAR(32), input TEXT, created_at DATETIME)`,
		`CREATE TEMPORARY TABLE media_ownership (name VARCHAR(100) PRIMARY KEY, user_id VARCHAR(36), bytes INT, created_at DATETIME)`,
		`CREATE TEMPORARY TABLE app_features (slot TINYINT PRIMARY KEY, data TEXT, revision INT DEFAULT 0, updated_by VARCHAR(64), updated_at VARCHAR(40))`,
		`INSERT INTO users VALUES ('owner')`,
		`INSERT INTO projects VALUES ('archived','owner','old','{}',1,TRUE,NOW(),NOW())`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	assertCode := func(err error, code string) {
		t.Helper()
		var app *apperr.AppError
		if !errors.As(err, &app) || app.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	projects := repo.NewProjectRepo(gdb)
	project := &domain.Project{ID: "new", Title: "new", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	limit := 1
	projects.SetCreatePolicy(func(string, string) (int, error) { return billing.ResolveQuota(limit, 1), nil })
	assertCode(projects.CheckCreateQuota("owner", "episodic"), apperr.ProjectLimitReached)
	err = projects.Create(project, "owner")
	assertCode(err, apperr.ProjectLimitReached)
	result := mcpDramaFailure(err, true)
	if !result.IsError {
		t.Fatal("full project quota did not become an MCP creation error")
	}
	limit = billing.UnlimitedQuota
	if err := projects.Create(project, "owner"); err != nil {
		t.Fatalf("unlimited package still hit default project cap: %v", err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO jobs VALUES ('owner','batch','{"targets":[{},{}]}',?)`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	check := func(personal, site int) error {
		t.Helper()
		tx, err := sqlDB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return checkDailyAIQuota(tx, &model.Job{OwnerID: "owner", Kind: "image"}, personal, site, false)
	}
	assertCode(check(2, 0), dailyAIQuotaReached)
	assertCode(check(0, 2), siteAIQuotaReached)
	if err := check(0, 3); err != nil {
		t.Fatalf("unlimited personal AI should pass while site has capacity: %v", err)
	}
	if limit, err := readSiteStorageLimit(gdb); err != nil || limit != 4096 {
		t.Fatalf("unexpected default storage quota: %d, %v", limit, err)
	}
	if _, err := sqlDB.Exec("INSERT INTO app_features (slot,data) VALUES (?, '2')", siteStorageSlot); err != nil {
		t.Fatal(err)
	}
	if err := features.SeedQuotas(sqlDB, features.Quotas{UserStorageMB: 1}); err != nil {
		t.Fatal(err)
	}
	media := model.MediaOwnership{Name: "sample", UserID: "owner", Bytes: 1536 * 1024}
	assertCode(registerMediaUpload(context.Background(), gdb, billing.Entitlements{}, false, media), storageQuotaReached)
	unlimited := billing.Entitlements{Limits: billing.EntitlementLimits{StorageMB: billing.UnlimitedQuota}}
	if err := registerMediaUpload(context.Background(), gdb, unlimited, false, media); err != nil {
		t.Fatalf("unlimited personal storage should pass while site has capacity: %v", err)
	}
	media.Name = "second"
	assertCode(registerMediaUpload(context.Background(), gdb, unlimited, false, media), storageQuotaReached)
	if _, err := sqlDB.Exec("UPDATE app_features SET data = '0' WHERE slot = ?", siteStorageSlot); err != nil {
		t.Fatal(err)
	}
	if err := registerMediaUpload(context.Background(), gdb, unlimited, false, media); err != nil {
		t.Fatalf("database change should take effect without restarting: %v", err)
	}
}
