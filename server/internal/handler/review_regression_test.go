package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

func TestCanvasIndependentTasksAndAtomicResults(t *testing.T) {
	gdb, _ := bonnieTestDatabase(t)
	projects := repo.NewProjectRepo(gdb)
	project := &domain.Project{ID: "board", Title: "并发画布", CreationMode: "canvas", Canvas: &domain.Canvas{
		Nodes: []domain.CanvasNode{
			{ID: "a", Kind: "image", Data: map[string]any{"prompt": "a"}},
			{ID: "b", Kind: "image", Data: map[string]any{"prompt": "b"}},
			{ID: "c", Kind: "image", Data: map[string]any{"prompt": "c"}},
		},
		Edges: []domain.CanvasEdge{{ID: "a-c", From: "a", To: "c"}},
	}}
	if err := projects.Create(project, "owner"); err != nil {
		t.Fatal(err)
	}
	jobs := worker.NewStore(gdb)
	submit := func(id, node string) (*model.Job, error) {
		input := fmt.Sprintf(`{"targets":[{"canvasNodeId":%q,"canvasNodeKind":"image","kind":"image","status":"queued"}]}`, node)
		job := &model.Job{ID: id, ProjectID: project.ID, OwnerID: "owner", Kind: "canvas-node", Status: "queued", Input: input, IdempotencyKey: id}
		return job, jobs.CreateWithCharge(job, func(tx *sql.Tx) error { return lockJobTarget(tx, job, false) })
	}
	a, err := submit("job-a", "a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := submit("job-b", "b")
	if err != nil {
		t.Fatalf("independent node was blocked: %v", err)
	}
	if _, err := submit("duplicate-a", "a"); err == nil {
		t.Fatal("same node accepted twice")
	}
	if _, err := submit("dependent-c", "c"); err == nil {
		t.Fatal("dependent branch accepted before upstream finished")
	}
	if err := gdb.Model(&model.Job{}).Where("id IN ?", []string{a.ID, b.ID}).Updates(map[string]any{"status": "running", "run_id": "fixture"}).Error; err != nil {
		t.Fatal(err)
	}
	a.RunID, b.RunID = "fixture", "fixture"
	workerProjects := repo.NewWorkerProjects(gdb)
	write := func(job *model.Job, node string) error {
		return workerProjects.UpdateCanvasJob(job, func(project, input map[string]any) error {
			board := project["canvas"].(map[string]any)
			for _, raw := range board["nodes"].([]any) {
				n := raw.(map[string]any)
				if n["id"] == node {
					n["data"].(map[string]any)["text"] = "result-" + node
				}
			}
			targets := input["targets"].([]any)
			targets[0].(map[string]any)["status"] = "completed"
			input["results"] = []any{map[string]any{"nodeId": node}}
			return nil
		})
	}
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for i, job := range []*model.Job{a, b} {
		wg.Add(1)
		go func(job *model.Job, node string) { defer wg.Done(); errors <- write(job, node) }(job, []string{"a", "b"}[i])
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	current, err := projects.Get(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Revision != 3 || current.Canvas.Nodes[0].Data["text"] != "result-a" || current.Canvas.Nodes[1].Data["text"] != "result-b" {
		t.Fatalf("concurrent result was lost: %+v", current.Canvas)
	}
	for _, job := range []*model.Job{a, b} {
		stored, err := jobs.Get(job.ID)
		if err != nil || !strings.Contains(stored.Input, `"status":"completed"`) {
			t.Fatalf("result was not atomically billable: %v", err)
		}
	}
	if err := jobs.Cancel(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := write(a, "a"); err == nil {
		t.Fatal("cancelled task wrote a late result")
	}
	if latest, _ := jobs.Get(b.ID); latest.Status != "running" {
		t.Fatal("cancelling A changed B")
	}
	if err := projects.Delete(project.ID, "owner"); err == nil {
		t.Fatal("active project was deleted")
	}
	if err := jobs.SetJobTerminal(b.ID, "completed", 100, ""); err != nil {
		t.Fatal(err)
	}
	if err := projects.Delete(project.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if latest, err := jobs.Get(b.ID); err != nil || latest.Status != "completed" {
		t.Fatal("deleting project removed settlement evidence")
	}
}

func TestMediaOwnershipAndGalleryCannotBeForged(t *testing.T) {
	gdb, _ := bonnieTestDatabase(t)
	user := model.User{ID: "publisher", Username: "publisher"}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	const video = "/media/11111111111111111111111111111111.mp4"
	const other = "/media/22222222222222222222222222222222.mp4"
	if err := gdb.Create(&[]model.MediaOwnership{{Name: filepath.Base(video), UserID: user.ID}, {Name: filepath.Base(other), UserID: "other"}}).Error; err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(gdb)
	p := &domain.Project{ID: "publish-project", Title: "作品", Ratio: "16:9", Episodes: []domain.Episode{{ID: "ep", Script: "剧本", Export: &domain.Export{Video: video, Duration: 12}}}}
	if err := projects.Create(p, user.ID); err != nil {
		t.Fatal(err)
	}
	app := gin.New()
	app.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", &user); c.Set("userID", user.ID) })
	gallery := NewGalleryHandler(gdb, t.TempDir(), t.TempDir(), "ffmpeg")
	app.POST("/gallery", gallery.Publish)
	app.GET("/gallery", gallery.Feed)
	app.POST("/gallery/:id/visibility", gallery.SetVisibility)
	post := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		return response
	}
	for _, body := range []string{
		fmt.Sprintf(`{"projectId":"other-project","episodeId":"ep","title":"偷发","video":%q,"visibility":"public"}`, video),
		fmt.Sprintf(`{"projectId":%q,"episodeId":"ep","title":"偷发","video":%q,"visibility":"public"}`, p.ID, other),
	} {
		if response := post("/gallery", body); response.Code < 400 {
			t.Fatalf("forged publication accepted: %s", response.Body)
		}
	}
	if _, err := projects.UpdateOwned(p.ID, user.ID, p.Revision, func(p *domain.Project) error { p.CoverImage = other; return nil }); err == nil {
		t.Fatal("foreign reference attached to project")
	}
	response := post("/gallery", fmt.Sprintf(`{"projectId":%q,"episodeId":"ep","title":"自己的作品","video":%q,"visibility":"public"}`, p.ID, video))
	if response.Code != http.StatusOK {
		t.Fatalf("valid publication HTTP %d: %s", response.Code, response.Body)
	}
	var result struct {
		Work struct {
			ID string `json:"id"`
		} `json:"work"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	public := true
	list, total, err := projects.Summaries(repo.SummaryQuery{OwnerID: user.ID, Published: &public, Limit: 30})
	if err != nil || total != 1 || len(list) != 1 || !list[0].Published {
		t.Fatalf("published summary: %+v total=%d err=%v", list, total, err)
	}
	if err := projects.Delete(p.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	var work model.GalleryWork
	if err := gdb.First(&work, "id = ?", result.Work.ID).Error; err != nil || work.Visibility != "private" {
		t.Fatal("deleted project remains public")
	}
	if response := post("/gallery/"+work.ID+"/visibility", `{"visibility":"public"}`); response.Code < 400 {
		t.Fatal("removed project could be republished")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, filepath.Base(video)), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	media := &MediaHandler{MediaDir: dir, DB: gdb}
	app.GET("/media/:name", media.Serve)
	get := func(path string) int {
		r := httptest.NewRecorder()
		app.ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		return r.Code
	}
	if code := get(video); code != http.StatusOK {
		t.Fatalf("owner media HTTP %d", code)
	}
	if code := get(other); code != http.StatusNotFound {
		t.Fatalf("foreign media HTTP %d", code)
	}
	user.ID = "viewer"
	if code := get(video); code != http.StatusNotFound {
		t.Fatalf("withdrawn media HTTP %d", code)
	}
}

func TestOrderPaginationReturnsAllRowsAndFilters(t *testing.T) {
	_, db := bonnieTestDatabase(t)
	store := &billing.Store{DB: db}
	for i := 0; i < 137; i++ {
		status := "paid"
		if i%2 == 0 {
			status = "pending"
		}
		id := fmt.Sprintf("order-%03d", i)
		if _, err := db.Exec(`INSERT INTO billing_orders (id,user_id,request_key,channel,status,total_fen,data,created_at,expires_at)
			VALUES(?, 'owner', ?, 'wechat', ?, 1, '{}', '2026-12-12T00:00:00.000Z', '2026-12-12T01:00:00.000Z')`, id, id, status); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []string{"", "pending", "paid"} {
		seen, cursor := map[string]bool{}, ""
		for {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			rows, next, err := store.Orders(tx, "owner", cursor, status, 30)
			_ = tx.Rollback()
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				id := strOfMap(row["id"])
				if seen[id] || (status != "" && row["status"] != status) {
					t.Fatalf("incorrect page row %+v", row)
				}
				seen[id] = true
			}
			if next == "" {
				break
			}
			cursor = next
		}
		want := 137
		if status == "pending" {
			want = 69
		}
		if status == "paid" {
			want = 68
		}
		if len(seen) != want {
			t.Fatalf("%s: returned %d orders, want %d", status, len(seen), want)
		}
	}
}

func TestSharedProjectQuotaCountsArchivedAndSerializesCreation(t *testing.T) {
	gdb, _ := bonnieTestDatabase(t)
	if err := gdb.Create(&model.User{ID: "owner", Username: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(gdb)
	projects.SetCreatePolicy(func(owner, mode string) (int, error) { return 1, nil })
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []string{"copy", "import"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			results <- projects.Create(&domain.Project{ID: id, Title: id}, "owner")
		}(id)
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("quota race allowed %d projects", successes)
	}
	list, err := projects.List("owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projects.UpdateOwned(list[0].ID, "owner", list[0].Revision, func(p *domain.Project) error { p.Archived = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := projects.Create(&domain.Project{ID: "catalog", Title: "catalog"}, "owner"); err == nil || !strings.Contains(err.Error(), "含已归档") {
		t.Fatalf("archived quota mismatch: %v", err)
	}
}

func TestRetiredLocalRegistrationCannotGrantAdministrator(t *testing.T) {
	gdb, _ := bonnieTestDatabase(t)
	service := auth.New(gdb, "fixture", time.Hour, 100, true, false)
	h := NewAuthHandler(service, false)
	app := gin.New()
	app.Use(apperr.Recovery())
	app.POST("/register", h.Register)
	r := httptest.NewRecorder()
	app.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(`{"username":"admin","password":"correct-horse-battery","role":"admin"}`)))
	if r.Code != http.StatusGone {
		t.Fatalf("local registration HTTP %d: %s", r.Code, r.Body)
	}
	var count int64
	gdb.Model(&model.SystemAdmin{}).Count(&count)
	if count != 0 {
		t.Fatal("registration granted administrator privileges")
	}
}

type reconciliationProvider struct {
	rechargeTestProvider
	queries, closes int
}

func (p *reconciliationProvider) Query(order map[string]any) (map[string]any, error) {
	p.queries++
	if order["id"] == "paid-order" {
		return map[string]any{"orderId": order["id"], "state": "paid", "channel": "wechat", "amountFen": 1,
			"currency": "CNY", "eventId": "missed-callback", "transactionId": "payment-receipt", "paidAt": time.Now().UnixMilli()}, nil
	}
	return map[string]any{"state": "pending"}, nil
}

func (p *reconciliationProvider) Close(map[string]any) error { p.closes++; return nil }

func TestPaymentReconciliationWithoutClientAndBonnieExpiry(t *testing.T) {
	_, db := bonnieTestDatabase(t)
	provider := &reconciliationProvider{}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, providers: map[string]billing.PaymentProvider{"wechat": provider}}
	now := time.Now().UTC()
	for _, id := range []string{"expired-order", "paid-order"} {
		data := fmt.Sprintf(`{"product":{"name":"Fixture","kind":"credits","credits":0},"checkoutAttempted":true,"bonniePaymentExpiresAt":%d}`, now.Add(-time.Minute).UnixMilli())
		if _, err := db.Exec(`INSERT INTO billing_orders (id,user_id,request_key,channel,status,total_fen,data,created_at,expires_at)
			VALUES(?, 'owner', ?, 'wechat', 'pending', 1, ?, ?, ?)`, id, id, data, now.Format(time.RFC3339Nano), now.Add(30*time.Minute).Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := h.CloseExpiredPendingOrders(context.Background()); err != nil || n != 2 {
		t.Fatalf("Bonnie expiry closed=%d err=%v", n, err)
	}
	h.reconcileRecentPayments(context.Background())
	for _, fixture := range []struct{ id, status string }{{"expired-order", "closed"}, {"paid-order", "paid"}} {
		var status string
		if err := db.QueryRow("SELECT status FROM billing_orders WHERE id=?", fixture.id).Scan(&status); err != nil || status != fixture.status {
			t.Fatalf("%s status=%s err=%v", fixture.id, status, err)
		}
	}
	if provider.closes != 1 || provider.queries != 2 {
		t.Fatalf("queries=%d closes=%d", provider.queries, provider.closes)
	}
	h.reconcileRecentPayments(context.Background())
	if provider.queries != 2 {
		t.Fatal("confirmed orders were queried again")
	}
}

func TestLegacyCanvasAIUsesBonnieAndSharedRateLimit(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	sub := "11111111-1111-4111-8111-111111111111"
	user := &model.User{ID: "stream-user", Username: "stream-user", BonnieSub: &sub}
	if err := gdb.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	debits, refunds := 0, 0
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body struct {
			Reference string `json:"reference"`
			Points    int    `json:"points"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/debits") {
			debits++
			fmt.Fprintf(w, `{"ledgerId":%q,"points":%d}`, body.Reference, body.Points)
			return
		}
		refunds++
		original := strings.TrimSuffix(body.Reference, ":refund")
		fmt.Fprintf(w, `{"ledgerId":"refund","debitLedgerId":%q,"reference":%q,"points":%d,"refundedPoints":%d,"availableRestoredPoints":%d}`,
			original, body.Reference, body.Points, body.Points, body.Points)
	}))
	defer iam.Close()
	cfg := &provider.Config{Mode: "live", TextModel: "fixture", TextMaxTokens: 1024}
	rt := provider.NewRuntime(cfg)
	b := &BillingHandler{db: db, store: &billing.Store{DB: db}, rt: rt, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	b.pricing.Store(&pricingSettings{data: map[string]any{"rules": []any{map[string]any{"kind": "rewrite", "model": "fixture", "workspace": "canvas", "creditsPerCall": 20}}}})
	store := worker.NewStore(gdb)
	jobs := NewJobHandler(store, repo.NewProjectRepo(gdb), nil, rt, nil, gdb)
	jobs.SetGenerationRateLimit(2)
	ai := NewAIGatewayHandler(rt, gdb)
	ai.SetJobs(jobs)
	ai.SetBilling(b)
	for _, delivered := range []bool{false, true} {
		finish, err := ai.beginTextCall(context.Background(), user, cfg, []map[string]any{{"role": "user", "content": "fixture"}}, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		finish(nil, delivered)
	}
	if _, err := ai.beginTextCall(context.Background(), user, cfg, nil, nil, 0); err == nil {
		t.Fatal("legacy AI bypassed the generation limiter")
	}
	ids, err := b.dueBonnieJobs(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := b.advanceBonnieJob(context.Background(), store, id); err != nil {
			t.Fatal(err)
		}
	}
	if debits != 2 || refunds != 1 {
		t.Fatalf("debits=%d refunds=%d", debits, refunds)
	}
	var unsettled int
	if err := db.QueryRow("SELECT COUNT(*) FROM bonnie_job_holds WHERE status NOT IN ('settled','released')").Scan(&unsettled); err != nil || unsettled != 0 {
		t.Fatalf("inline settlement incomplete: %d %v", unsettled, err)
	}
}

func TestMiniDeliverySettingsPersistWithoutLosingExistingCut(t *testing.T) {
	gdb, _ := bonnieTestDatabase(t)
	projects := repo.NewProjectRepo(gdb)
	p := &domain.Project{ID: "delivery-project", Title: "成片", Episodes: []domain.Episode{{ID: "ep", Export: &domain.Export{Video: "existing.mp4"},
		Delivery: map[string]any{"music": map[string]any{"url": "music.mp3"}, "subtitleStyle": map[string]any{"fontSize": 28}}}}}
	if err := projects.Create(p, "owner"); err != nil {
		t.Fatal(err)
	}
	app := gin.New()
	app.Use(func(c *gin.Context) { c.Set("user", &model.User{ID: "owner"}) })
	wf := NewWorkflowHandler(projects)
	app.PATCH("/projects/:id/episodes/:eid/delivery", wf.PatchDelivery)
	r := httptest.NewRequest(http.MethodPatch, "/projects/"+p.ID+"/episodes/ep/delivery", strings.NewReader(`{"revision":1,"resolution":2160,"subtitleMode":"sidecar"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("delivery HTTP %d: %s", w.Code, w.Body)
	}
	current, err := projects.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	delivery := current.Episodes[0].Delivery.(map[string]any)
	if delivery["resolution"] != float64(2160) || delivery["subtitleMode"] != "sidecar" || delivery["music"] == nil || delivery["subtitleStyle"] == nil || current.Episodes[0].Export == nil {
		t.Fatalf("delivery settings or original cut lost: %+v", current.Episodes[0])
	}
}
