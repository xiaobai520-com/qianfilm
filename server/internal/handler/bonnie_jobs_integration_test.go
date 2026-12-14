package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

func TestAllBilledJobsUseBonnie(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	if err := gdb.AutoMigrate(&model.Library{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	subject := "11111111-1111-4111-8111-111111111111"
	// Previously linked accounts can still have the old trial flag off.
	user := model.User{ID: "local-user", Username: "fixture", BonnieSub: &subject}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO billing_commerce_policy (slot,data,revision) VALUES(1,?,1)`,
		`{"freeEntitlements":{"models":{"text":["fixture-text","fixture-selected-text"]}}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO billing_lots (id,user_id,order_id,credits,expires_at)
		VALUES ('historic-lot',?,'historic-order',6487,'2099-12-31T00:00:00.000Z')`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.MediaOwnership{Name: "0123456789abcdef0123456789abcdef.png", UserID: user.ID, Bytes: 512}).Error; err != nil {
		t.Fatal(err)
	}
	var debits, refunds atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/products/v1/wallet/users/"+subject)
		w.Header().Set("Content-Type", "application/json")
		if path == "/balance" {
			fmt.Fprint(w, `{"balance":{"totalPoints":300,"frozen":0}}`)
			return
		}
		var body struct {
			Points    int    `json:"points"`
			Reference string `json:"reference"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("Bonnie request body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if path == "/debits" {
			debits.Add(1)
			if r.Header.Get("Idempotency-Key") != body.Reference+":debit" {
				t.Error("debit needs a stable job reference")
			}
			fmt.Fprintf(w, `{"ledgerId":%q,"points":%d}`, body.Reference, body.Points)
			return
		}
		debit, ok := strings.CutPrefix(path, "/debits/")
		if !ok || !strings.HasSuffix(debit, "/refund") {
			t.Errorf("unexpected Bonnie path %s", path)
			http.NotFound(w, r)
			return
		}
		debit = strings.TrimSuffix(debit, "/refund")
		refunds.Add(1)
		if body.Reference != debit+":refund" || r.Header.Get("Idempotency-Key") != body.Reference+":refund" {
			t.Error("refund needs the original debit and a stable refund reference")
		}
		fmt.Fprintf(w, `{"ledgerId":"refund","debitLedgerId":%q,"reference":%q,"points":%d,"refundedPoints":%d,"availableRestoredPoints":%d}`,
			debit, body.Reference, body.Points, body.Points, body.Points)
	}))
	t.Cleanup(iam.Close)
	conf := &provider.Config{Mode: "live", TextProvider: "compatible", TextModel: "fixture-text", TextKey: "key", TextBase: iam.URL, TextMaxTokens: 1024,
		ImageProvider: "seedream", ImageModel: "fixture-image", ImageKey: "key", ImageBase: iam.URL,
		SpeechModel: "fixture-speech", SpeechKey: "key", SpeechBase: iam.URL, SpeechVoices: []string{"fixture-voice"}}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, enabled: true, rt: provider.NewRuntime(conf),
		points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	h.pricing.Store(&pricingSettings{data: map[string]any{"rules": []any{
		map[string]any{"kind": "outline", "model": "fixture-text", "creditsPerCall": 3, "inputPerThousand": 1, "outputPerThousand": 1},
		map[string]any{"kind": "rewrite", "model": "fixture-text", "creditsPerCall": 3, "inputPerThousand": 1, "outputPerThousand": 1},
		map[string]any{"kind": "image", "model": "fixture-image", "creditsPerCall": 20},
		map[string]any{"kind": "speech", "model": "fixture-speech", "creditsPerCall": 9},
	}}})
	jobs := worker.NewStore(gdb)
	for _, fixture := range []struct {
		name, mode, kind, status, result string
		library                          bool
		credits                          int
	}{
		{"whole-outline", "whole", "outline", "completed", `{"results":[{"usage":{"prompt_tokens":200,"completion_tokens":300}}]}`, false, 4},
		{"episodic-outline", "episodic", "outline", "completed", `{"results":[{"usage":{"prompt_tokens":200,"completion_tokens":300}}]}`, false, 4},
		{"canvas-structure", "canvas", provider.CanvasStructureJob, "completed", `{"results":[{"usage":{"prompt_tokens":200,"completion_tokens":300}}]}`, false, 4},
		{"director-shape", "canvas", provider.DirectorImageJob, "failed", `{}`, false, 0},
		{"episodic-batch", "episodic", "batch", "failed", `{"targets":[{"done":true},{"done":false}]}`, false, 20},
		{"library-image", "", "image", "failed", `{}`, true, 0},
		{"character-voice", "whole", provider.VoiceDesignJob, "completed", `{"results":[{"usage":{"prompt_tokens":200,"completion_tokens":300}}]}`, false, 13},
		{"library-voice", "", provider.VoiceDesignJob, "failed", `{}`, true, 0},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			project := &domain.Project{ID: fixture.name, CreationMode: fixture.mode, Revision: 1, EpisodeCount: 1,
				Assets: []domain.Asset{{ID: "first", Kind: "prop"}, {ID: "second", Kind: "prop"}}}
			if fixture.kind == "outline" {
				project.TextModel = "fixture-selected-text"
			}
			input := map[string]any{"kind": fixture.kind, "revision": float64(1), "assetId": "first"}
			if fixture.kind == provider.VoiceDesignJob {
				project.Assets[0].Kind = "character"
				project.Assets[0].Description = "餐厅店长，语速平稳，嗓音低沉。"
			}
			if fixture.kind == provider.CanvasStructureJob {
				input["messages"] = []any{map[string]any{"role": "user", "content": "测试生成提示"}}
			}
			if fixture.kind == provider.DirectorImageJob {
				input["image"] = "/media/0123456789abcdef0123456789abcdef.png"
				input["targetKind"], input["targetName"] = "model", "陶瓶"
			}
			if fixture.kind == "batch" {
				input["targets"] = []any{map[string]any{"kind": "image", "assetId": "first"}, map[string]any{"kind": "image", "assetId": "second"}}
			}
			if fixture.library {
				input["library"] = true
				if err := gdb.Create(&model.Library{ID: project.ID, OwnerID: user.ID, Data: `{"id":"first","kind":"prop"}`}).Error; err != nil {
					t.Fatal(err)
				}
			} else if err := gdb.Create(&model.Project{ID: project.ID, OwnerID: user.ID, Data: "{}"}).Error; err != nil {
				t.Fatal(err)
			}
			quote, err := h.QuoteForRequest(ctx, &user, project, input)
			if err != nil || quote["walletSource"] != "bonnie" || quote["wallet"].(map[string]any)["available"] != 300 {
				t.Fatalf("unexpected quote: %v (%v)", quote, err)
			}
			if fixture.kind == provider.DirectorImageJob {
				scene, err := h.QuoteForRequest(ctx, &user, project, map[string]any{"kind": fixture.kind, "image": input["image"]})
				if err != nil || intValMap(quote["total"]) != 20 || quote["hash"] == scene["hash"] {
					t.Fatalf("shape quote must bind the selected subject at the director image price: shape=%v scene=%v err=%v", quote, scene, err)
				}
			}
			if project.TextModel != "" {
				item := quote["items"].([]any)[0].(map[string]any)
				if item["model"] != project.TextModel || item["pricedAs"] != "fixture-text" {
					t.Fatalf("quote changed the project's selected text model: %v", item)
				}
				if err := h.ApplyJobModels(&user, projectToMap(project), fixture.kind, input); err != nil {
					t.Fatal(err)
				}
				if input["models"].(map[string]any)["text"] != project.TextModel {
					t.Fatal("queued text job did not inherit the project model")
				}
			}
			input["quoteHash"] = quote["hash"]
			job := model.Job{ID: fixture.name, OwnerID: user.ID, ProjectID: project.ID, Kind: fixture.kind, Status: "queued", IdempotencyKey: fixture.name}
			if err := h.CreateBilledJob(jobs, &user, &job, project, input); err != nil {
				t.Fatal(err)
			}
			if job.Status != model.JobAwaitingBonnie {
				t.Fatal("job entered the worker queue before Bonnie debit")
			}
			if err := h.advanceBonnieJob(ctx, jobs, job.ID); err != nil {
				t.Fatal(err)
			}
			if err := jobs.SetJobTerminal(job.ID, fixture.status, 100, "", json.RawMessage(fixture.result)); err != nil {
				t.Fatal(err)
			}
			for run := 0; run < 2; run++ {
				if err := h.advanceBonnieJob(ctx, jobs, job.ID); err != nil {
					t.Fatal(err)
				}
			}
			var kept int
			if err := db.QueryRow(`SELECT points-refund_points FROM bonnie_job_holds WHERE job_id=? AND status IN ('settled','released')`, job.ID).Scan(&kept); err != nil || kept != fixture.credits {
				t.Fatalf("charged %d, want %d (%v)", kept, fixture.credits, err)
			}
		})
	}
	if debits.Load() != 8 || refunds.Load() != 8 {
		t.Fatalf("expected one debit and one refund per job, got %d and %d", debits.Load(), refunds.Load())
	}
	var available, legacyHolds, legacyMessages int
	if err := db.QueryRow(`SELECT credits-spent-reserved-revoked, (SELECT COUNT(*) FROM billing_holds), (SELECT COUNT(*) FROM bonnie_point_outbox)
		FROM billing_lots WHERE id='historic-lot'`).Scan(&available, &legacyHolds, &legacyMessages); err != nil || available != 6487 || legacyHolds != 0 || legacyMessages != 0 {
		t.Fatalf("modified the historical local wallet or queued a duplicate debit: %d %d %d (%v)", available, legacyHolds, legacyMessages, err)
	}
	unlinked := user
	unlinked.BonnieSub = nil
	_, err := h.QuoteForRequest(ctx, &unlinked, &domain.Project{ID: "unlinked", Revision: 1}, map[string]any{"kind": "outline", "revision": 1})
	if err == nil || !strings.Contains(err.Error(), "关联 Bonnie") {
		t.Fatalf("unlinked account was allowed to purchase a job with local credits: %v", err)
	}
}
