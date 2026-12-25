package handler

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/db"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

const mcpAudioFixtureResult = "/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.mp3"
const mcpAudioFixtureRef = "/media/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.wav"

type mcpAudioFixtureExecutor struct{}

func (mcpAudioFixtureExecutor) Execute(_ context.Context, job *model.Job, project, input map[string]any) (map[string]any, error) {
	models, _ := input["models"].(map[string]any)
	refs, _ := input["seedAudioRefs"].(map[string]any)
	audio, _ := refs["audio"].([]any)
	if job.Kind != model.JobBonnieAudio || job.ProjectID != "" || len(project) != 0 || models["speech"] != provider.SeedAudioModelID ||
		input["seedAudioPrompt"] != "请读出这句测试旁白。" || len(audio) != 1 || audio[0] != mcpAudioFixtureRef {
		return nil, errors.New("unexpected standalone audio job input")
	}
	return map[string]any{"url": mcpAudioFixtureResult, "model": provider.SeedAudioModelID}, nil
}

func TestBonnieMCPAudioMySQL(t *testing.T) {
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
	for _, table := range []string{"jobs", "job_traces", "bonnie_job_holds", "media_ownership", "drama_uploads", "app_features",
		"billing_quota_locks", "system_admins", "guest_account", "billing_products", "billing_commerce_policy", "billing_memberships", "billing_orders", "users"} {
		var name, ddl string
		if err := sqlDB.QueryRow("SHOW CREATE TABLE "+table).Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		if table == "jobs" && !strings.Contains(ddl, "`generation_error_code`") {
			ddl = strings.Replace(ddl, "(\n", "(\n  `generation_error_code` varchar(500) NOT NULL DEFAULT '',\n", 1)
		}
		if _, err := sqlDB.Exec(strings.Replace(ddl, "CREATE TABLE ", "CREATE TEMPORARY TABLE ", 1)); err != nil {
			t.Fatal(err)
		}
	}
	ownerSub, otherSub := "audio-fixture-owner", "audio-fixture-other"
	owner := &model.User{ID: "owner", Username: "owner", BonnieSub: &ownerSub}
	other := &model.User{ID: "other", Username: "other", BonnieSub: &otherSub}
	for _, row := range []any{owner, other,
		&model.MediaOwnership{Name: filepath.Base(mcpAudioFixtureRef), UserID: owner.ID},
		&dramaUploadRow{ID: "fixture-ref", OwnerID: owner.ID, URL: mcpAudioFixtureRef, ExpiresAt: time.Now().Add(time.Hour)},
		&dramaUploadRow{ID: "foreign-ref", OwnerID: other.ID, URL: mcpAudioFixtureRef, ExpiresAt: time.Now().Add(time.Hour)},
	} {
		if err := gdb.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	mediaDir := t.TempDir()
	const fixtureBytes = "audio download fixture (no synthesized content)"
	if err := os.WriteFile(filepath.Join(mediaDir, filepath.Base(mcpAudioFixtureResult)), []byte(fixtureBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	var debits atomic.Int32
	wallet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/balance"):
			fmt.Fprint(w, `{"balance":{"totalPoints":100,"frozen":0}}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/debits"):
			var body struct{ Points int }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Points != 13 {
				t.Error("wrong quoted amount in debit")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			debits.Add(1)
			fmt.Fprint(w, `{"ledgerId":"debited-audio","points":13}`)
		default:
			t.Errorf("unexpected wallet call: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer wallet.Close()
	rt := provider.NewRuntime(&provider.Config{Mode: "live", SpeechBase: "https://fixture.invalid/v1", SpeechKey: "fixture-only",
		SpeechModel: "fixture-tts", SpeechModels: []string{"fixture-tts", provider.SeedAudioModelID}, SpeechVoices: []string{provider.DefaultSpeechVoice()}})
	pricing, err := billing.NormalizePricing(map[string]any{"rules": []map[string]any{
		{"kind": "speech", "model": "fixture-tts", "creditsPerCall": 7},
		{"kind": "speech", "model": provider.SeedAudioModelID, "creditsPerCall": 13},
	}})
	if err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(gdb)
	store := worker.NewStore(gdb)
	finance := &BillingHandler{db: sqlDB, store: &billing.Store{DB: sqlDB}, enabled: true, rt: rt,
		points: bonnie.NewPointsClient(wallet.URL, "fixture-app", "fixture-secret")}
	finance.pricing.Store(&pricingSettings{data: pricing})
	jobs := NewJobHandler(store, projects, nil, rt, nil, gdb)
	jobs.SetBilling(finance)
	h := &BonnieDramaHandler{db: gdb, projects: projects, jobs: jobs, store: store, billing: finance, rt: rt, mediaDir: mediaDir, publicBase: "https://fixture.invalid"}
	call := callDramaMCP(t, h, owner)
	if info := call("drama_models", map[string]any{"kind": "speech"}, false); len(info["seedAudioVoices"].([]any)) == 0 {
		t.Fatal("Bonnie did not discover the Seed-Audio voices")
	}
	if out := call("drama_quote_audio", map[string]any{"text": 1}, true); out["error_code"] != "DRAMA_INPUT_INVALID" {
		t.Fatalf("audio schema errors must be JSON: %v", out)
	}
	call("drama_quote_audio", map[string]any{"text": "测试", "model": "not-configured"}, true)
	call("drama_quote_audio", map[string]any{"text": "测试", "model": provider.SeedAudioModelID, "referenceAudioUploadIds": []string{"foreign-ref"}}, true)
	tts := call("drama_quote_audio", map[string]any{"text": "普通配音"}, false)
	if tts["model"] != "fixture-tts" || tts["quote"].(map[string]any)["total"] != 7.0 {
		t.Fatalf("default speech quote used the wrong model or price: %v", tts)
	}
	quoted := call("drama_quote_audio", map[string]any{
		"text": "请读出这句测试旁白。", "model": provider.SeedAudioModelID, "referenceAudioUploadIds": []string{"fixture-ref"},
	}, false)
	if quoted["quote"].(map[string]any)["total"] != 13.0 || debits.Load() != 0 {
		t.Fatal("quotation must price the selected audio model without charging")
	}
	submit := quoted["target"].(map[string]any)
	submit["quoteHash"], submit["requestId"] = quoted["quoteHash"], "request-one"
	call("drama_submit_audio", submit, true)
	submit["approval"] = "confirmed"
	created := call("drama_submit_audio", submit, false)
	jobID := created["job"].(map[string]any)["id"].(string)
	replay := call("drama_submit_audio", submit, false)
	if replay["existing"] != true || replay["job"].(map[string]any)["id"] != jobID {
		t.Fatal("retry did not return the existing audio job")
	}
	submit["text"] = "不同的文本"
	call("drama_submit_audio", submit, true)
	if job, err := store.Get(jobID); err != nil || job.ProjectID != "" || job.Status != model.JobAwaitingBonnie {
		t.Fatalf("audio job must wait for points without a project: %+v, %v", job, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := finance.advanceBonnieJob(ctx, store, jobID); err != nil {
		t.Fatal(err)
	}
	w := worker.New(store, nil, rt, mcpAudioFixtureExecutor{}, mediaDir, "", "", 1)
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		job, err := store.Get(jobID)
		if err != nil || job.Status == "failed" {
			t.Fatalf("audio execution did not succeed: %+v, %v", job, err)
		}
		if job.Status == "completed" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("worker did not run the audio job")
		case <-time.After(40 * time.Millisecond):
		}
	}
	if err := finance.advanceBonnieJob(ctx, store, jobID); err != nil || debits.Load() != 1 {
		t.Fatalf("audio job was not billed exactly once: %d, %v", debits.Load(), err)
	}
	var billingStatus string
	if err := sqlDB.QueryRow("SELECT status FROM bonnie_job_holds WHERE job_id = ?", jobID).Scan(&billingStatus); err != nil || billingStatus != "settled" {
		t.Fatalf("completed audio was not settled: %s, %v", billingStatus, err)
	}
	result := call("drama_get_audio_job", map[string]any{"jobId": jobID}, false)
	audio := result["audio"].(map[string]any)
	downloadPath := "/qianapi/integrations/bonnie/v1/audio/" + jobID
	if audio["model"] != provider.SeedAudioModelID || audio["format"] != "mp3" || audio["downloadUrl"] != h.publicBase+downloadPath {
		t.Fatalf("wrong audio artifact: %v", audio)
	}
	callDramaMCP(t, h, other)("drama_get_audio_job", map[string]any{"jobId": jobID}, true)

	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigureMCP(public, "fixture-app", "qianfilm"); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Use(apperr.Recovery())
	router.GET("/qianapi/integrations/bonnie/v1/audio/:id", h.MCPAuth(), h.DownloadAudio)
	const mcpPath = "/qianapi/integrations/bonnie/v1/mcp"
	router.POST(mcpPath, h.MCPAuth(), gin.WrapH(h.MCPHandler()))
	request := func(req *http.Request, sub string) *httptest.ResponseRecorder {
		t.Helper()
		if sub != "" {
			now := time.Now().Unix()
			token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{"iss": bonnieMCPIssuer, "aud": "fixture-app",
				"iat": now, "exp": now + bonnieMCPTokenTTL, "product": "qianfilm", "sub": sub})
			token.Header["typ"] = bonnieMCPTokenType
			signed, err := token.SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+signed)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	for _, version := range []string{"2025-06-18", "2026-07-28"} {
		params := map[string]any{"name": "drama_models", "arguments": map[string]any{"kind": "speech"}}
		if version == "2026-07-28" {
			params["_meta"] = map[string]any{
				"io.modelcontextprotocol/protocolVersion":    version,
				"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "bonnie-test", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			}
		}
		body := mustMarshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
		req := httptest.NewRequest(http.MethodPost, mcpPath, strings.NewReader(string(body)))
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", version)
		req.Header.Set("Mcp-Method", "tools/call")
		req.Header.Set("Mcp-Name", "drama_models")
		res := request(req, ownerSub)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "seedAudioVoices") {
			t.Fatalf("drama_models over Streamable HTTP %s: got %d %s", version, res.Code, res.Body.String())
		}
	}
	download := func(sub string) *httptest.ResponseRecorder {
		return request(httptest.NewRequest(http.MethodGet, downloadPath, nil), sub)
	}
	if res := download(""); res.Code != 401 {
		t.Fatalf("anonymous download returned %d", res.Code)
	}
	if res := download(otherSub); res.Code != 404 {
		t.Fatalf("cross-account download returned %d", res.Code)
	}
	if res := download(ownerSub); res.Code != 200 || res.Body.String() != fixtureBytes || res.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("owner could not download the audio: %d %s", res.Code, res.Body)
	}
}
