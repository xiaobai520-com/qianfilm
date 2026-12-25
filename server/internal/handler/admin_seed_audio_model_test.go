package handler

import (
	"os"
	"testing"

	"qianfilm/internal/billing"
	"qianfilm/internal/db"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestAdminVoiceDesignKeepsSelectedSeedAudioForQuoteAndQueueMySQL(t *testing.T) {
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
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE guest_account (user_id VARCHAR(36) PRIMARY KEY)`,
		`INSERT INTO system_admins VALUES ('audio-admin')`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	const legacy = "minimax-speech-2.8-hd"
	const dialogue = "走，今天我请客，咱们好好吃一顿！"
	base := &provider.Config{
		Mode: "live", SpeechBase: "https://ark.cn-beijing.volces.com/api/v3", SpeechKey: "test-only",
		SpeechModel: legacy, SpeechGatewayModel: "legacy-routing-alias", SpeechModels: []string{legacy, provider.SeedAudioModelID},
	}
	h := &BillingHandler{db: sqlDB, store: &billing.Store{}, rt: provider.NewRuntime(base)}
	user := &model.User{ID: "audio-admin"}
	for _, mode := range []string{"whole", "episodic"} {
		t.Run(mode, func(t *testing.T) {
			project := &domain.Project{ID: "project", Revision: 1, CreationMode: mode, Assets: []domain.Asset{{ID: "role", Kind: "character", Name: "陈晓燕"}}}
			input := map[string]any{
				"kind": provider.VoiceDesignJob, "revision": int64(1), "assetId": "role",
				"requestedModels": map[string]any{"speech": provider.SeedAudioModelID}, "seedAudioPrompt": dialogue,
			}
			if _, err := h.quoteProject(user, project, input); err != nil {
				t.Fatalf("initial quote: %v", err)
			}
			if err := h.ApplyJobModels(user, projectToMap(project), provider.VoiceDesignJob, input); err != nil {
				t.Fatal(err)
			}
			models, _ := input["models"].(map[string]any)
			if models["speech"] != provider.SeedAudioModelID || models["speechGatewayModel"] != "" || input["seedAudioPrompt"] != dialogue {
				t.Fatalf("wrong frozen model or dialogue: %+v", input)
			}
			if _, err := h.quoteProject(user, project, input); err != nil {
				t.Fatalf("enqueue quote did not use admin model snapshot: %v", err)
			}
		})
	}
}
