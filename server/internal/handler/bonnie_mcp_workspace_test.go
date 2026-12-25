package handler

import (
	"os"
	"testing"

	"qianfilm/internal/billing"
	"qianfilm/internal/db"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

func TestBonnieMCPExistingProjectMySQL(t *testing.T) {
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
		`CREATE TEMPORARY TABLE projects (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), title VARCHAR(120), data TEXT, version BIGINT, archived BOOL, created_at DATETIME, updated_at DATETIME)`,
		`CREATE TEMPORARY TABLE revisions (id BIGINT PRIMARY KEY AUTO_INCREMENT, project_id VARCHAR(36), version BIGINT, data TEXT, created_at DATETIME)`,
		`CREATE TEMPORARY TABLE jobs (id VARCHAR(36) PRIMARY KEY, project_id VARCHAR(36), owner_id VARCHAR(36), kind VARCHAR(32), status VARCHAR(16), progress INT, input TEXT, error TEXT, generation_error_code VARCHAR(500), idempotency_key VARCHAR(120) UNIQUE, billing_deadline BIGINT, run_id VARCHAR(32), created_at DATETIME, updated_at DATETIME)`,
		`CREATE TEMPORARY TABLE library (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), kind VARCHAR(24), name VARCHAR(120), data TEXT, archived BOOL, created_at DATETIME, updated_at DATETIME)`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE guest_account (slot INT PRIMARY KEY, user_id VARCHAR(36))`,
		`CREATE TEMPORARY TABLE gallery_works (project_id VARCHAR(36), owner_id VARCHAR(36), visibility VARCHAR(16))`,
		`INSERT INTO system_admins VALUES ('workspace-test-owner')`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	owner := &model.User{ID: "workspace-test-owner"}
	role := domain.Asset{ID: "library-character", Kind: "character", Name: "角色一", Image: "/media/character.png",
		SpeechVoice: map[string]any{"voiceId": "fixture-voice", "speed": 1.1}, SeedAudioVoice: "fixture-seed", VoiceSample: map[string]any{"url": "/media/fixture.wav"}}
	if _, err := sqlDB.Exec(`INSERT INTO library VALUES (?,?,'character',?,?,FALSE,NOW(),NOW())`, role.ID, owner.ID, role.Name, string(mustMarshal(role))); err != nil {
		t.Fatal(err)
	}
	p := domain.Project{ID: "workspace-project", Title: "已有短剧", CreationMode: "episodic", Assets: []domain.Asset{{ID: "scene", Kind: "scene", Name: "场景一", Image: "/media/scene.png"}},
		Episodes: []domain.Episode{{ID: "one", ScriptConfirmed: true, AssetsConfirmed: true, Shots: []domain.Shot{
			{ID: "shot", Description: "旧画面", Dialogue: "旧台词", Duration: 5, Video: "/media/finished.mp4", Direction: map[string]any{provider.PromptOverrideKey: "旧提示词"}},
		}}}}
	if _, err := sqlDB.Exec(`INSERT INTO projects VALUES (?,?,?,?,1,FALSE,NOW(),NOW())`, p.ID, owner.ID, p.Title, string(mustMarshal(p))); err != nil {
		t.Fatal(err)
	}
	repository := repo.NewProjectRepo(gdb)
	jobStore := worker.NewStore(gdb)
	rt := provider.NewRuntime(&provider.Config{Mode: "demo"})
	b := &BillingHandler{db: sqlDB, rt: rt, store: &billing.Store{}}
	jobs := NewJobHandler(jobStore, repository, nil, rt, nil, gdb)
	jobs.SetBilling(b)
	h := &BonnieDramaHandler{db: gdb, projects: repository, store: jobStore, jobs: jobs, billing: b, rt: rt}
	call := callDramaMCP(t, h, owner)
	listed := call("drama_list_assets", map[string]any{"kind": "character", "limit": 5}, false)["items"].([]any)
	if len(listed) != 1 || listed[0].(map[string]any)["voiceId"] != "fixture-voice" {
		t.Fatalf("voice not listed: %v", listed)
	}
	call("drama_list_projects", map[string]any{"search": "已有"}, false)
	reuseInput := map[string]any{"projectId": p.ID, "assetId": role.ID, "revision": 1}
	copyResult := call("drama_reuse_asset", reuseInput, false)
	assetID := copyResult["asset"].(map[string]any)["id"].(string)
	if copyResult["asset"].(map[string]any)["seedAudioVoice"] != "fixture-seed" || assetID == role.ID {
		t.Fatalf("asset was not reused correctly: %v", copyResult)
	}
	if repeated := call("drama_reuse_asset", reuseInput, false); repeated["existing"] != true {
		t.Fatal("reuse was not idempotent")
	}
	change := map[string]any{"projectId": p.ID, "episodeId": "one", "revision": copyResult["revision"], "shots": []any{
		map[string]any{"shotId": "shot", "description": "新画面", "dialogue": "角色一：新台词", "referenceAssetIds": []string{assetID, "scene"}, "useAssetReferences": true},
	}}
	newRevision := call("drama_edit_shots", change, false)["revision"]
	call("drama_edit_shots", change, true)
	stored, err := repository.GetOwned(p.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := stored.Episodes[0].Shots[0]
	if s.Dialogue != "角色一：新台词" || s.Video != "/media/finished.mp4" || s.Direction[provider.PromptOverrideKey] != nil {
		t.Fatalf("incorrect shot patch: %+v", s)
	}
	foreign := callDramaMCP(t, h, &model.User{ID: "another-owner"})
	foreign("drama_list_assets", map[string]any{"projectId": p.ID}, true)
	target := map[string]any{"projectId": p.ID, "episodeId": "one", "revision": newRevision, "segmentId": "shot", "characterIds": []string{assetID}, "sceneId": "scene"}
	target["characterIds"] = []string{}
	call("drama_quote_video", target, true)
	target["characterIds"] = []string{assetID}
	quote := call("drama_quote_video", target, false)
	target["quoteHash"], target["requestId"], target["approval"] = quote["quoteHash"], "video-request", "pending"
	call("drama_submit_video", target, true)
	target["approval"] = "confirmed"
	accepted := call("drama_submit_video", target, false)
	job := accepted["job"].(map[string]any)
	if job["status"] != "queued" {
		t.Fatalf("job was not queued: %v", job)
	}
	if again := call("drama_submit_video", target, false); again["existing"] != true || again["job"].(map[string]any)["id"] != job["id"] {
		t.Fatal("video submission was not idempotent")
	}
	call("drama_get_video_job", map[string]any{"jobId": job["id"]}, false)
	foreign("drama_get_video_job", map[string]any{"jobId": job["id"]}, true)
}
