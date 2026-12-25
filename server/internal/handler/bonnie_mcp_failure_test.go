package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"qianfilm/internal/bonnie"
	"qianfilm/internal/db"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

func callDramaMCP(t *testing.T, h *BonnieDramaHandler, user *model.User) func(string, map[string]any, bool) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	server, err := h.newMCPServer(&bonnieMCPPrincipal{User: user}).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	client, err := mcp.NewClient(&mcp.Implementation{Name: "bonnie-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return func(name string, args map[string]any, isError bool) map[string]any {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError != isError || len(result.Content) != 1 {
			t.Fatalf("unexpected MCP result for %s: %v %v", name, result, err)
		}
		text, ok := result.Content[0].(*mcp.TextContent)
		var out map[string]any
		if !ok || json.Unmarshal([]byte(text.Text), &out) != nil {
			t.Fatalf("%s did not return directly parseable MCP text JSON", name)
		}
		if strings.Contains(text.Text, "private-upstream-detail") {
			t.Fatal("MCP exposed raw upstream details")
		}
		t.Logf("%s isError=%t content.text=%s", name, isError, text.Text)
		return out
	}
}

func TestBonnieMCPCreateFailureIsJSON(t *testing.T) {
	call := callDramaMCP(t, &BonnieDramaHandler{db: &gorm.DB{}, projects: &repo.ProjectRepo{}, store: &worker.Store{}, billing: &BillingHandler{}}, &model.User{ID: "owner"})
	result := call("drama_create_run", map[string]any{
		"clientRunId": "find-me", "quoteId": "quote", "quoteHash": "hash", "approval": "pending",
	}, true)
	if result["status"] != "failed" || result["user_message"] != "生成报价尚未确认。" {
		t.Fatal("creation rejection did not describe the reason")
	}
	if result := call("drama_create_run", map[string]any{"clientRunId": 123}, true); result["status"] != "failed" || result["error_code"] != "DRAMA_INPUT_INVALID" {
		t.Fatal("schema rejection did not return JSON")
	}
}

type mcpFailureProject struct{ worker.ProjectStore }

func (mcpFailureProject) GetForWorker(string) (json.RawMessage, int64, error) {
	return json.RawMessage(`{}`), 1, nil
}

type mcpFailureExecutor struct {
	config *provider.Config
	client *http.Client
	dir    string
}

func (e mcpFailureExecutor) Execute(ctx context.Context, _ *model.Job, _ map[string]any, input map[string]any) (map[string]any, error) {
	return provider.GenerateImageSized(ctx, e.client, e.config, "scene", "test", strOfMap(input["assetId"]), nil, e.dir, "1:1")
}

func TestBonnieMCPGenerationFailureMySQL(t *testing.T) {
	dsn := os.Getenv("QIANFILM_PROVIDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set QIANFILM_PROVIDER_TEST_MYSQL_DSN to a test database with the normal schema")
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
	for _, table := range []string{"jobs", "job_traces", "drama_runs", "drama_run_events", "drama_quotes", "bonnie_job_holds"} {
		var name, ddl string
		if err := sqlDB.QueryRow("SHOW CREATE TABLE "+table).Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		if (table == "jobs" || table == "drama_runs") && !strings.Contains(ddl, "`generation_error_code`") {
			ddl = strings.Replace(ddl, "(\n", "(\n  `generation_error_code` varchar(500) NOT NULL DEFAULT '',\n", 1)
		}
		if _, err := sqlDB.Exec(strings.Replace(ddl, "CREATE TABLE ", "CREATE TEMPORARY TABLE ", 1)); err != nil {
			t.Fatal(err)
		}
	}

	var debits, refunds, posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const reference = "qianfilm-job:mcp-test-job"
		var in struct {
			Points            int
			Reference, Prompt string
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Error("unexpected upstream request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/debits"):
			debits.Add(1)
			if in.Points != 20 || in.Reference != reference || r.Header.Get("Idempotency-Key") != reference+":debit" {
				t.Error("incorrect debit")
			}
			fmt.Fprint(w, `{"ledgerId":"debited","points":20}`)
		case strings.HasSuffix(r.URL.Path, "/refund"):
			refunds.Add(1)
			if in.Points != 20 || in.Reference != reference+":refund" || r.Header.Get("Idempotency-Key") != reference+":refund:refund" {
				t.Error("incorrect refund")
			}
			fmt.Fprintf(w, `{"ledgerId":"refunded","debitLedgerId":"debited","reference":%q,"points":20,"refundedPoints":20,"availableRestoredPoints":20}`, in.Reference)
		default:
			posts.Add(1)
			switch {
			case strings.Contains(in.Prompt, "copyright"):
				fmt.Fprint(w, `{"error":{"code":"copyright_restricted","message":"private-upstream-detail"}}`)
			case strings.Contains(in.Prompt, "safety"):
				fmt.Fprint(w, `{"error":{"code":"content_policy_violation","message":"private-upstream-detail"}}`)
			default:
				fmt.Fprint(w, `{"error":{"code":"all_images_failed","message":"private-upstream-detail"}}`)
			}
		}
	}))
	defer upstream.Close()
	store := worker.NewStore(gdb)
	billing := &BillingHandler{db: sqlDB, points: bonnie.NewPointsClient(upstream.URL, "app", "secret")}
	user := &model.User{ID: "mcp-test-user"}
	h := &BonnieDramaHandler{db: gdb, store: store, billing: billing, projects: &repo.ProjectRepo{}, disableAutoStart: true}
	call := callDramaMCP(t, h, user)
	run := &dramaRunRow{ID: "mcp-test-run", OwnerID: user.ID, ClientRunID: "test-request", Status: "running"}
	if err := gdb.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	// Force only the MCP read to fail. A second read must still see the same running row.
	var failRead atomic.Bool
	if err := gdb.Callback().Query().Before("gorm:query").Register("test:drama_read", func(tx *gorm.DB) {
		if tx.Statement.Table == "drama_runs" && failRead.Swap(false) {
			_ = tx.AddError(errors.New("temporary query failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"runId": run.ID}
	failRead.Store(true)
	if result := call("drama_get_run", args, true); result["status"] != nil {
		t.Fatal("query error returned a generation status")
	}
	if result := call("drama_get_run", args, false); result["run"].(map[string]any)["status"] != "running" {
		t.Fatal("query error altered the stored generation status")
	}
	job := &model.Job{ID: "mcp-test-job", OwnerID: user.ID, ProjectID: "project", Kind: "batch", Status: model.JobAwaitingBonnie,
		IdempotencyKey: "mcp-test-key", Input: `{"parallel":true,"targets":[{"kind":"image","assetId":"unknown"},{"kind":"image","assetId":"copyright"}]}`}
	if err := gdb.Create(job).Error; err != nil {
		t.Fatal(err)
	}
	h.emit(run.ID, "job.created", run.Stage, 0, 0, 0, "", map[string]any{"jobId": job.ID})
	if _, err := sqlDB.Exec(`INSERT INTO bonnie_job_holds (job_id,user_id,bonnie_sub,status,points,quote_items,next_at)
		VALUES (?,?,?,'pending',20,'[{"index":0,"credits":10},{"index":1,"credits":10}]',UTC_TIMESTAMP(6))`, job.ID, user.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := billing.advanceBonnieJob(ctx, store, job.ID); err != nil {
		t.Fatal(err)
	}
	cfg := &provider.Config{Mode: "live", ImageProvider: "compatible", ImageModel: "gpt-image-1", ImageBase: upstream.URL, ImageKey: "test"}
	exec := mcpFailureExecutor{cfg, upstream.Client(), t.TempDir()}
	work := worker.New(store, mcpFailureProject{}, provider.NewRuntime(cfg), exec, exec.dir, "", "", 1)
	stopped := make(chan struct{})
	go func() { defer close(stopped); work.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	_, failed := h.waitJob(ctx, job)
	if provider.GenerationFailureCode(failed) != "copyright_restricted" || posts.Load() != 2 {
		t.Fatalf("batch lost confirmed reason or resubmitted: posts=%d error=%v", posts.Load(), failed)
	}
	// Simulate the orchestrator stopping after the worker committed the failure.
	// The fresh handler should recover the same error without executing again.
	restarted := &BonnieDramaHandler{db: gdb, store: store, billing: billing, projects: &repo.ProjectRepo{}, disableAutoStart: true}
	restarted.Start(ctx)
	result := call("drama_get_run", args, false)
	if result["status"] != "failed" || result["error_code"] != "copyright_restricted" || result["user_message"] != "生成内容可能涉及版权限制。" {
		t.Fatal("failed run did not preserve the persisted generation cause")
	}
	if events := call("drama_list_events", args, false); events["user_message"] != result["user_message"] {
		t.Fatal("events and status returned different failure reasons")
	}
	if err := billing.advanceBonnieJob(ctx, store, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := billing.advanceBonnieJob(ctx, store, job.ID); err != nil {
		t.Fatal(err)
	}
	var holdState string
	if err := sqlDB.QueryRow("SELECT status FROM bonnie_job_holds WHERE job_id=?", job.ID).Scan(&holdState); err != nil || holdState != "released" || debits.Load() != 1 || refunds.Load() != 1 {
		t.Fatalf("wallet did not debit and refund exactly once: state=%s debit=%d refund=%d err=%v", holdState, debits.Load(), refunds.Load(), err)
	}
	quote := &dramaQuoteRow{ID: "mcp-test-quote", OwnerID: user.ID, ClientRunID: "new-run", QuoteHash: "quote-hash", ExpiresAt: time.Now().Add(time.Hour),
		RequestJSON: `{"contractVersion":"2","clientRunId":"new-run","mode":"episodic","episode":{"count":1}}`, PlanJSON: `{}`}
	if err := gdb.Create(quote).Error; err != nil {
		t.Fatal(err)
	}
	createArgs := map[string]any{"clientRunId": quote.ClientRunID, "quoteId": quote.ID, "quoteHash": quote.QuoteHash, "approval": "confirmed"}
	created := call("drama_create_run", createArgs, false)
	createdView := created["run"].(map[string]any)
	createAgain := call("drama_create_run", createArgs, false)
	if createdView["status"] != "queued" || created["existing"] != false || createAgain["existing"] != true ||
		createdView["runId"] != createAgain["run"].(map[string]any)["runId"] {
		t.Fatal("successful create or creation idempotency changed")
	}
	safetyRun, err := loadDramaRunOwned(gdb, createdView["runId"].(string), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, safetyFailure := exec.Execute(ctx, job, nil, map[string]any{"assetId": "safety"})
	h.failRun(safetyRun, safetyFailure)
	if result := call("drama_get_run", map[string]any{"runId": safetyRun.ID}, false); result["user_message"] != "生成内容未通过安全审核。" || result["error_code"] != "content_policy_violation" {
		t.Fatal("content policy failure did not produce the expected MCP response")
	}
	for _, status := range []string{"failed", "completed"} {
		message := ""
		if status == "failed" {
			message = "all_images_failed private-upstream-detail"
		}
		if err := updateDramaRunFields(gdb, run.ID, map[string]any{"status": status, "generation_error_code": "", "error_message": message}); err != nil {
			t.Fatal(err)
		}
		result := call("drama_get_run", args, false)
		view := result["run"].(map[string]any)
		if view["status"] != status || result["user_message"] != nil {
			t.Fatal("unknown failure or completed result got an invented reason")
		}
	}
}
