package handler

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

func dramaFixtureHandler(t *testing.T) (*BonnieDramaHandler, *gorm.DB, *model.User) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	gdb, db := bonnieTestDatabase(t)
	subject := "drama-fixture-sub"
	user := &model.User{
		ID: "drama-fixture-user", Username: "drama-fixture-user", DisplayName: "Drama Fixture",
		BonnieSub: &subject, BonnieWallet: true,
	}
	if err := gdb.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	base := &provider.Config{
		Mode: "live", TextProvider: "compatible",
		TextBase: "https://example.test/v1", TextKey: "fixture", TextModel: "fixture-text",
		ImageProvider: "seedream", ImageBase: "https://example.test/v1",
		ImageKey: "fixture", ImageModel: "fixture-image",
		VideoProvider: "seedance", VideoAPIStyle: "native",
		VideoBase: "https://example.test/v1", VideoKey: "fixture",
		VideoModel:  "doubao-seedance-2-5-flash-261115",
		VideoModels: []string{"doubao-seedance-2-5-flash-261115"}, VideoResolution: "720p",
		SpeechBase: "https://example.test/v1", SpeechKey: "fixture",
		SpeechModel: "fixture-speech", SpeechVoices: []string{"fixture-voice"},
	}
	rt := provider.NewRuntime(base)
	billingH := &BillingHandler{
		db: db, store: &billing.Store{DB: db}, projects: repo.NewProjectRepo(gdb),
		enabled: true, rt: rt,
		points: bonnie.NewPointsClient("https://example.test", "fixture", "secret"),
	}
	billingH.pricing.Store(&pricingSettings{data: map[string]any{"version": "fixture", "rules": []any{
		map[string]any{"kind": "outline", "model": "fixture-text", "creditsPerCall": 2, "inputPerThousand": 1, "outputPerThousand": 1},
		map[string]any{"kind": "assets", "model": "fixture-text", "creditsPerCall": 2, "inputPerThousand": 1, "outputPerThousand": 1},
		map[string]any{"kind": "shots", "model": "fixture-text", "creditsPerCall": 2, "inputPerThousand": 1, "outputPerThousand": 1},
		map[string]any{"kind": "rewrite", "model": "fixture-text", "creditsPerCall": 2, "inputPerThousand": 1, "outputPerThousand": 1},
		map[string]any{"kind": "image", "model": "fixture-image", "creditsPerCall": 10},
		map[string]any{"kind": "shot-image", "model": "fixture-image", "creditsPerCall": 10},
		map[string]any{"kind": "video", "model": "doubao-seedance-2-5-flash-261115", "resolution": "720p", "creditsPerSecond": 2},
	}}})
	ent := billing.Entitlements{
		Models: billing.EntitlementModels{
			Text: []string{"fixture-text"}, Image: []string{"fixture-image"},
			Video: []string{"doubao-seedance-2-5-flash-261115"}, Speech: []string{"fixture-speech"},
		},
		Features: billing.EntitlementFeatures{Canvas: true},
	}
	if err := billingH.Transaction(func(tx *sql.Tx) error {
		policy := billingH.store.Policy(tx)
		policy["freeEntitlements"] = billing.EntitlementsMap(ent)
		_, err := billingH.store.SetPolicy(tx, user.ID, policy)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h, err := NewBonnieDramaHandler(
		gdb, repo.NewProjectRepo(gdb), worker.NewStore(gdb), billingH, rt,
		t.TempDir(), "ffmpeg", "ffprobe", "https://qianfilm.test",
	)
	if err != nil {
		t.Fatal(err)
	}
	h.disableAutoStart = true
	return h, gdb, user
}

func dramaFixtureRequest() *DramaRequest {
	auto := true
	return &DramaRequest{
		ContractVersion: "2", ClientRunID: "bonnie-run-fixture", Title: "雨夜便利店",
		Mode:    "episodic",
		Source:  DramaSource{Type: "prompt", Prompt: "一个失忆女孩在雨夜便利店寻找失踪哥哥"},
		Episode: DramaEpisodeInput{Count: 2, DurationSeconds: 30},
		Style:   DramaStyle{Ratio: "9:16", VisualStyle: "cinematic-real", Language: "zh-CN"},
		References: []DramaReference{{
			RefID: "hero", Kind: "character", Name: "林晚",
			Description: "黑色长发", ImageLayout: "portrait",
			MediaRef: DramaMediaRef{URL: "https://example.test/hero.png"},
		}},
		Options: DramaOptions{AutoCompleteMissingAssets: &auto, ExecutionMode: "one_click"},
		Output:  DramaOutput{Video: true, Subtitle: true, Project: true},
	}
}

func TestDramaRequestValidation(t *testing.T) {
	req := dramaFixtureRequest()
	if err := req.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	whole := dramaFixtureRequest()
	whole.Mode = "whole"
	whole.Episode.Count = 0
	if err := whole.Validate(); err != nil {
		t.Fatalf("whole mode rejected: %v", err)
	}
	bad := dramaFixtureRequest()
	bad.Episode.Count = 0
	if err := bad.Validate(); err == nil || err.Code != "DRAMA_EPISODE_COUNT_UNSUPPORTED" {
		t.Fatalf("episodic count was not validated: %+v", err)
	}
	bad = dramaFixtureRequest()
	bad.References[0].Kind = "unknown"
	if err := bad.Validate(); err == nil || err.Code != "DRAMA_REFERENCE_KIND_INVALID" {
		t.Fatalf("reference kind was not validated: %+v", err)
	}
	bad = dramaFixtureRequest()
	bad.References = append(bad.References, bad.References[0])
	if err := bad.Validate(); err == nil || err.Code != "DRAMA_REFERENCE_DUPLICATE" {
		t.Fatalf("duplicate reference was not validated: %+v", err)
	}
}

func TestDramaQuoteAndRunIdempotency(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	ctx := context.Background()
	req := dramaFixtureRequest()
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	quote, err := h.EstimateQuote(ctx, user, req)
	if err != nil {
		t.Fatalf("quote failed: %v", err)
	}
	if quote.PlannedEpisodeCount != 2 || quote.EstimatedCredits <= 0 || quote.UpperCredits < quote.EstimatedCredits {
		t.Fatalf("unexpected quote: %+v", quote)
	}
	if quote.AssetPlan.Mode != "mixed" || len(quote.AssetPlan.Provided) != 1 {
		t.Fatalf("unexpected asset plan: %+v", quote.AssetPlan)
	}
	b := quote.Breakdown
	if b.Text != quote.PlanningCredits ||
		b.Image+b.Video+b.Speech+b.Buffer != quote.ProductionCredits ||
		b.Text+b.Image+b.Video+b.Speech+b.Buffer != quote.EstimatedCredits {
		t.Fatalf("quote breakdown does not add up: %+v", b)
	}
	if b.Image <= 0 || b.Video <= 0 {
		t.Fatalf("image/video credits must be visible to Bonnie: %+v", b)
	}

	if quote.QuoteID == "" || quote.QuoteHash == "" {
		t.Fatalf("quote missing ids: %+v", quote)
	}

	create := DramaCreateRunRequest{
		ClientRunID: req.ClientRunID, QuoteID: quote.QuoteID,
		QuoteHash: quote.QuoteHash, Approval: "confirmed",
	}
	runView, existing, err := h.createRunForUser(ctx, user, create)
	if err != nil || existing || runView.ID == "" || runView.Status != dramaStatusQueued {
		t.Fatalf("unexpected created run: %+v, existing=%t, err=%v", runView, existing, err)
	}
	second, existing, err := h.createRunForUser(ctx, user, create)
	if err != nil || !existing || second.ID != runView.ID {
		t.Fatalf("retry did not return the original run %s: %+v, existing=%t, err=%v", runView.ID, second, existing, err)
	}
	var count int64
	if err := gdb.Model(&dramaRunRow{}).Where("owner_id = ? AND client_run_id = ?", user.ID, req.ClientRunID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected one run, got %d", count)
	}
	var quoteRow dramaQuoteRow
	if err := gdb.Where("id = ?", quote.QuoteID).Take(&quoteRow).Error; err != nil {
		t.Fatal(err)
	}
	if quoteRow.UsedAt == nil {
		t.Fatal("quote was not marked used")
	}
}

func TestDramaArtifactsAndActions(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	ctx := context.Background()
	project := &domain.Project{
		ID: "drama-artifact-project", Title: "产物测试", CreationMode: "episodic",
		EpisodeCount: 1, Revision: 1, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Episodes: []domain.Episode{{
			ID: "drama-artifact-ep", Title: "第 1 集",
			Export: &domain.Export{Video: "/media/ep1.mp4", Subtitle: "/media/ep1.srt", Duration: 30},
		}},
	}
	if err := repo.NewProjectRepo(gdb).Create(project, user.ID); err != nil {
		t.Fatal(err)
	}
	run := &dramaRunRow{
		ID: "drama-artifact-run", OwnerID: user.ID, ClientRunID: "artifact-run",
		ContractVersion: "2", Mode: "episodic", Status: dramaStatusCompleted,
		Stage: dramaStageCompleted, ProjectID: project.ID,
		RequestJSON: "{}", PlanJSON: "{}", PlannedEpisodes: 1,
		EpisodeCountSource: "user", FullSeriesVideo: "/media/full.mp4",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := createDramaRun(gdb, run); err != nil {
		t.Fatal(err)
	}

	artifacts, err := h.artifactsForUser(user, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts.Episodes) != 1 || artifacts.Episodes[0].Video != "/media/ep1.mp4" ||
		artifacts.FullSeriesVideo != "/media/full.mp4" || artifacts.Project == nil {
		t.Fatalf("unexpected artifacts: %+v", artifacts)
	}

	// Approval needs the exact final hash.
	approvalRun := &dramaRunRow{
		ID: "drama-approval-run", OwnerID: user.ID, ClientRunID: "approval-run",
		ContractVersion: "2", Mode: "episodic", Status: dramaStatusApproval,
		Stage: dramaStageQuotingProduction, RequestJSON: "{}", PlanJSON: "{}",
		PlannedEpisodes: 1, EpisodeCountSource: "user",
		ApprovalRequired: true, FinalQuoteHash: "final-hash", FinalCredits: 900,
		UpperCredits: 500, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := createDramaRun(gdb, approvalRun); err != nil {
		t.Fatal(err)
	}
	_, _, err = h.actionRunForUser(ctx, user, approvalRun.ID, DramaActionRequest{Action: "approve_quote", QuoteHash: "wrong"})
	var dramaErr *DramaError
	if !errors.As(err, &dramaErr) || dramaErr.Code != "DRAMA_QUOTE_CHANGED" {
		t.Fatalf("wrong approval hash should be rejected: %v", err)
	}
	_, accepted, err := h.actionRunForUser(ctx, user, approvalRun.ID, DramaActionRequest{Action: "approve_quote", QuoteHash: "final-hash"})
	if err != nil || !accepted {
		t.Fatalf("approval failed: %v", err)
	}
	var approved dramaRunRow
	if err := gdb.Where("id = ?", approvalRun.ID).Take(&approved).Error; err != nil {
		t.Fatal(err)
	}
	if approved.Status != dramaStatusQueued || approved.UpperCredits != 900 || approved.ApprovalRequired {
		t.Fatalf("approval did not update the run: %+v", approved)
	}

	// Cancel a queued run without a project.
	cancelRun := &dramaRunRow{
		ID: "drama-cancel-run", OwnerID: user.ID, ClientRunID: "cancel-run",
		ContractVersion: "2", Mode: "episodic", Status: dramaStatusQueued,
		Stage: dramaStageValidating, RequestJSON: "{}", PlanJSON: "{}",
		PlannedEpisodes: 1, EpisodeCountSource: "user",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := createDramaRun(gdb, cancelRun); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.actionRunForUser(ctx, user, cancelRun.ID, DramaActionRequest{Action: "cancel"}); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	var cancelled dramaRunRow
	if err := gdb.Where("id = ?", cancelRun.ID).Take(&cancelled).Error; err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != dramaStatusCancelled {
		t.Fatalf("cancel did not update the run: %+v", cancelled)
	}
}

func TestDramaReferenceAudioAttached(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	now := time.Now()
	imageName, audioName := mediaUID()+".png", mediaUID()+".wav"
	if err := os.WriteFile(filepath.Join(h.mediaDir, imageName), []byte("\x89PNG\r\n\x1a\nfixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.mediaDir, audioName), []byte("RIFF0000WAVEfmt fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	imageURL, audioURL := "/media/"+imageName, "/media/"+audioName
	if err := gdb.Create(&[]model.MediaOwnership{{Name: imageName, UserID: user.ID, Bytes: 10}, {Name: audioName, UserID: user.ID, Bytes: 10}}).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []*dramaUploadRow{
		{ID: "img-up", OwnerID: user.ID, URL: imageURL, Mime: "image/png", Bytes: 10, ExpiresAt: now.Add(time.Hour), CreatedAt: now},
		{ID: "audio-up", OwnerID: user.ID, URL: audioURL, Mime: "audio/wav", Bytes: 10, ExpiresAt: now.Add(time.Hour), CreatedAt: now},
	} {
		if err := gdb.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := gdb.AutoMigrate(&model.Revision{}); err != nil {
		t.Fatal(err)
	}
	project := &domain.Project{
		ID: "drama-audio-project", Title: "参考音频", CreationMode: "episodic",
		EpisodeCount: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		Episodes: []domain.Episode{{ID: "drama-audio-ep", Script: "林晚走进便利店。", ScriptConfirmed: true}},
	}
	if err := repo.NewProjectRepo(gdb).Create(project, user.ID); err != nil {
		t.Fatal(err)
	}
	run := &dramaRunRow{
		ID: "drama-audio-run", OwnerID: user.ID, ClientRunID: "audio-run",
		ContractVersion: "2", Mode: "episodic", Status: dramaStatusQueued,
		Stage: dramaStageValidating, ProjectID: project.ID,
		RequestJSON: "{}", PlanJSON: "{}", PlannedEpisodes: 1,
		EpisodeCountSource: "user", CreatedAt: now, UpdatedAt: now,
	}
	if err := createDramaRun(gdb, run); err != nil {
		t.Fatal(err)
	}
	req := dramaFixtureRequest()
	req.References[0].MediaRef = DramaMediaRef{UploadID: "img-up"}
	req.References[0].AudioRef = DramaMediaRef{UploadID: "audio-up"}
	updated, err := h.importDramaReferences(context.Background(), run, user, req, project)
	if err != nil {
		t.Fatalf("import reference audio failed: %v", err)
	}
	asset, ok := findDramaAsset(updated, dramaRefAssetID(run.ID, "hero"))
	if !ok {
		t.Fatal("reference asset was not created")
	}
	if asset.Image != imageURL || asset.Audio != audioURL {
		t.Fatalf("reference image/audio not attached: %+v", asset)
	}
	if len(updated.Episodes) == 0 || len(updated.Episodes[0].AssetIDs) == 0 {
		t.Fatalf("reference asset was not added to the episode: %+v", updated.Episodes)
	}
}

func TestDramaExecuteCreatesProjectAndFailsCleanly(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	req := dramaFixtureRequest()
	req.References = nil
	req.Output.FullSeriesVideo = nil
	run := &dramaRunRow{
		ID: "drama-execute-run", OwnerID: user.ID, ClientRunID: req.ClientRunID,
		ContractVersion: "2", Mode: "episodic", Status: dramaStatusQueued,
		Stage: dramaStageValidating, RequestJSON: mustDramaJSON(req), PlanJSON: "{}",
		PlannedEpisodes: 2, EpisodeCountSource: "user",
		EstimatedCredits: 100, UpperCredits: 200,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := createDramaRun(gdb, run); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ctx = ctx
	_ = h.executeRun(run.ID)
	var saved dramaRunRow
	if err := gdb.Where("id = ?", run.ID).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if saved.ProjectID == "" {
		t.Fatal("executeRun did not create a project")
	}
	if saved.Status != dramaStatusFailed {
		t.Fatalf("canceled job should leave the run failed with an error, got %s", saved.Status)
	}
	var events int64
	if err := gdb.Model(&dramaRunEventRow{}).Where("run_id = ?", run.ID).Count(&events).Error; err != nil {
		t.Fatal(err)
	}
	if events == 0 {
		t.Fatal("executeRun did not persist progress events")
	}
	project, err := repo.NewProjectRepo(gdb).GetOwned(saved.ProjectID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if project.CreationMode != "episodic" || project.EpisodeCount != 2 || project.Ratio != "9:16" {
		t.Fatalf("project was not created from the request: %+v", project)
	}
}

func TestDramaQuoteExpiry(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	req := dramaFixtureRequest()
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	row := &dramaQuoteRow{
		ID: "expired-quote", OwnerID: user.ID, ClientRunID: req.ClientRunID,
		RequestJSON: mustDramaJSON(req), PlanJSON: "{}", QuoteHash: "hash",
		EstimatedCredits: 10, UpperCredits: 20, ExpiresAt: time.Now().Add(-time.Minute),
	}
	if err := saveDramaQuote(gdb, row); err != nil {
		t.Fatal(err)
	}
	_, _, err := h.createRunForUser(context.Background(), user, DramaCreateRunRequest{
		ClientRunID: req.ClientRunID, QuoteID: row.ID, QuoteHash: row.QuoteHash, Approval: "confirmed",
	})
	var dramaErr *DramaError
	if !errors.As(err, &dramaErr) || dramaErr.Status != http.StatusBadRequest || dramaErr.Code != "DRAMA_QUOTE_EXPIRED" {
		t.Fatalf("expired quote should be rejected: %v", err)
	}
}
