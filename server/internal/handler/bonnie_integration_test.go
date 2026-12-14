package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/worker"
)

func bonnieTestDatabase(t *testing.T) (*gorm.DB, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("QIANFILM_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("QIANFILM_TEST_MYSQL_DSN is required for the isolated MySQL test")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid test database DSN")
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || config.Net != "tcp" || (host != "localhost" && host != "127.0.0.1" && host != "::1") {
		t.Fatal("the test requires loopback MySQL")
	}
	config.DBName = ""
	admin, err := sql.Open("mysql", config.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("qianfilm_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Error(err)
		}
	})
	config.DBName, config.ParseTime = name, true
	gdb, err := gorm.Open(gormmysql.Open(config.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	db, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := gdb.AutoMigrate(&model.User{}, &model.Session{}, &model.SystemAdmin{}, &model.GuestAccount{}, &model.Job{}, &model.JobTrace{}, &model.Project{}, &model.Revision{}, &model.GalleryWork{}, &model.GalleryComment{}, &model.GalleryLike{}, &model.Follow{}, &model.MediaOwnership{}, &model.MiniAppBanner{}); err != nil {
		t.Fatal(err)
	}
	if err := billing.InitSchema(gdb); err != nil {
		t.Fatal(err)
	}
	return gdb, db
}

func TestBonnieLoginPreservesLocalAccount(t *testing.T) {
	t.Setenv("WECHAT_MINI_APP_ID", "wx-fixture")
	gdb, _ := bonnieTestDatabase(t)
	const sub = "a1b2c333-1234-4123-8123-111122223333"
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "fixture" || secret != "secret" {
			t.Error("missing application credentials")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/products/v1/sms/send":
			w.WriteHeader(http.StatusNoContent)
		case "/api/products/v1/sms/verify", "/api/products/v1/login/password":
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["phoneNumber"] != "+8613800138000" {
				t.Errorf("invalid login payload: %v", err)
			}
			fmt.Fprintf(w, `{"user":{"id":%q}}`, sub)
		default:
			http.NotFound(w, r)
		}
	}))
	defer iam.Close()
	client, err := bonnie.New(bonnie.Config{BaseURL: iam.URL, AllowLocalHTTP: true, ClientID: "fixture", ClientSecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	service := auth.New(gdb, "fixture", time.Hour, 0, true, false)
	handler := NewAuthHandler(service, false)
	handler.SetBonnie(client)
	user := model.User{ID: "existing-user", Username: "existing", DisplayName: "Existing", Phone: "13800138000"}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	app := gin.New()
	app.Use(apperr.Recovery(), middleware.Auth(service))
	app.POST("/qianapi/auth/bonnie/phone/code", handler.BonniePhoneCode)
	app.POST("/qianapi/auth/bonnie/login", handler.BonnieLogin)
	app.POST("/qianapi/auth/bonnie/link/phone", middleware.RequireUser(), middleware.CSRF(), handler.BonnieLinkPhone)
	post := func(path, body, bearer string, crossSite bool) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/qianapi/auth/bonnie/"+path, bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			request.Header.Set("Authorization", "Bearer "+bearer)
		}
		request.Header.Set("X-Qianfilm-Token-Auth", "1")
		request.Header.Set("Referer", "https://servicewechat.com/wx-fixture/1/page-frame.html")
		if crossSite {
			request.Header.Set("Sec-Fetch-Site", "cross-site")
			request.Header.Set("Origin", "https://servicewechat.com")
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: got HTTP %d, want 200", path, response.Code)
		}
		return response
	}
	post("phone/code", `{"phone":"13800138000"}`, "", false)
	const credentials = `{"phone":"13800138000","code":"012345"}`
	response := post("login", credentials, "", false)
	if !strings.Contains(response.Body.String(), `"id":"existing-user"`) || !strings.Contains(response.Body.String(), `"token":"`) || !strings.Contains(response.Body.String(), `"bonnieBound":true`) || !strings.Contains(response.Body.String(), `"bonnieWallet":true`) {
		t.Fatal("expected Bonnie login to link the existing local account without switching its wallet")
	}
	token, _, err := service.SignSession(&user)
	if err != nil {
		t.Fatal(err)
	}
	post("link/phone", credentials, token, true)
	password := post("login", `{"phone":"13800138000","password":"fixture-password"}`, "", true)
	if password.Header().Get("Set-Cookie") != "" || !strings.Contains(password.Body.String(), `"id":"existing-user"`) ||
		!strings.Contains(password.Body.String(), `"token":"`) {
		t.Fatal("expected a Bearer-only password login for the original local account")
	}
}

func TestBonnieRegistrationCreatesLinkedAccount(t *testing.T) {
	t.Setenv("WECHAT_MINI_APP_ID", "wx-fixture")
	gdb, db := bonnieTestDatabase(t)
	if _, err := db.Exec(`INSERT INTO billing_commerce_policy (slot,data,revision) VALUES(1,?,1)`,
		`{"enabled":true,"registrationEnabled":true,"registrationCredits":500,"registrationDays":30}`); err != nil {
		t.Fatal(err)
	}
	const sub = "b2c3d444-2345-4234-8234-222233334444"
	const phone = "13900139000"
	var sent, verified atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "fixture" || secret != "secret" {
			t.Error("missing application credentials")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/products/v1/sms/send":
			sent.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/api/products/v1/sms/verify":
			verified.Add(1)
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["phoneNumber"] != "+86"+phone || payload["code"] != "012345" {
				t.Errorf("invalid registration payload: %v", err)
			}
			fmt.Fprintf(w, `{"user":{"id":%q}}`, sub)
		default:
			http.NotFound(w, r)
		}
	}))
	defer iam.Close()
	client, err := bonnie.New(bonnie.Config{BaseURL: iam.URL, AllowLocalHTTP: true, ClientID: "fixture", ClientSecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	service := auth.New(gdb, "fixture", time.Hour, 100, true, false)
	admin := model.User{ID: "existing-admin", Username: "admin"}
	if err := gdb.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.SystemAdmin{UserID: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	handler := NewAuthHandler(service, false)
	handler.SetBonnie(client)
	billingHandler := &BillingHandler{db: db, store: &billing.Store{DB: db}}
	handler.SetOnRegistered(billingHandler.OnRegistered)
	gin.SetMode(gin.TestMode)
	app := gin.New()
	app.Use(apperr.Recovery(), middleware.Auth(service))
	app.POST("/qianapi/auth/phone/code", handler.PhoneCode)
	app.POST("/qianapi/auth/register-phone", handler.RegisterWithPhone)
	app.POST("/qianapi/auth/bonnie/login", handler.BonnieLogin)
	post := func(path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/qianapi/auth"+path, bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Qianfilm-Token-Auth", "1")
		request.Header.Set("Referer", "https://servicewechat.com/wx-fixture/1/page-frame.html")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s: got HTTP %d, want %d: %s", path, response.Code, status, response.Body)
		}
		return response
	}
	code := post("/phone/code", `{"phone":"13900139000","purpose":"register"}`, http.StatusOK)
	if !strings.Contains(code.Body.String(), `"purpose":"register"`) || sent.Load() != 1 {
		t.Fatal("registration must send the code through Bonnie")
	}
	registration := fmt.Sprintf(`{"phone":%q,"code":"012345","password":"correct-horse-battery","displayName":"新用户","operationId":"registration-fixture-0001"}`, phone)
	first := post("/register-phone", registration, http.StatusCreated)
	if !strings.Contains(first.Body.String(), `"id":"`+sub+`"`) || !strings.Contains(first.Body.String(), `"bonnieBound":true`) || !strings.Contains(first.Body.String(), `"token":"`) {
		t.Fatalf("registration did not create a linked Bonnie account: %s", first.Body)
	}
	if service.IsAdmin(sub) || billingHandler.isAdminUser(sub) || !service.IsAdmin(admin.ID) || !billingHandler.isAdminUser(admin.ID) {
		t.Fatal("registration changed explicit administrator grants")
	}
	replay := post("/register-phone", registration, http.StatusOK)
	if !strings.Contains(replay.Body.String(), `"id":"`+sub+`"`) || verified.Load() != 2 {
		t.Fatalf("registration retry was not idempotent: %s", replay.Body)
	}
	_, _, user, err := service.LoginWithPasswordOrPhone(phone, "correct-horse-battery", "127.0.0.1")
	if err != nil || user.ID != sub {
		t.Fatalf("new account cannot sign in with its local password: %v", err)
	}
	var users int64
	if err := gdb.Model(&model.User{}).Where("bonnie_sub = ?", sub).Count(&users).Error; err != nil || users != 1 {
		t.Fatalf("expected one linked local account, got %d (%v)", users, err)
	}
	var grants int
	if err := db.QueryRow("SELECT COUNT(*) FROM billing_grants WHERE user_id=? AND kind='registration'", sub).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("legacy policy must not grant signup credits: got %d grants (%v)", grants, err)
	}
}

func TestBonnieWalletRecoversUnknownFreezeAndReleasesCancellation(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	ctx := context.Background()
	const subject = "a1b2c333-1234-4123-8123-111122223333"
	var holds, releases, settlements atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/api/products/v1/wallet/users/" + subject
		key := r.Header.Get("Idempotency-Key")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case prefix + "/holds":
			if key == "qianfilm-job:unfunded-job:hold" {
				w.WriteHeader(http.StatusPaymentRequired)
				fmt.Fprint(w, `{"code":"INSUFFICIENT_CREDITS"}`)
				return
			}
			if holds.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if key != "qianfilm-job:cancelled-job:hold" && key != "qianfilm-job:completed-job:hold" {
				t.Errorf("unexpected freeze key %q", key)
			}
			fmt.Fprintf(w, `{"freezeId":"freeze","ledgerId":"hold","expiresAt":%d,"frozenPoints":20}`, time.Now().Add(time.Minute*15).UnixMilli())
		case prefix + "/holds/freeze/release":
			releases.Add(1)
			fmt.Fprint(w, `{"freezeId":"freeze","ledgerId":"release","releasedPoints":20}`)
		case prefix + "/holds/freeze/settle":
			settlements.Add(1)
			fmt.Fprint(w, `{"freezeId":"freeze","ledgerId":"settle","chargedPoints":20}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer iam.Close()
	h := &BillingHandler{db: db, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	jobs := worker.NewStore(gdb)
	start := func(id string) {
		t.Helper()
		job := model.Job{ID: id, Status: model.JobAwaitingBonnie, Kind: "video", Input: "{}", IdempotencyKey: id}
		if err := jobs.CreateWithCharge(&job, func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO bonnie_job_holds(job_id,user_id,bonnie_sub,points,status,next_at)
				VALUES(?,?,?,20,'pending',UTC_TIMESTAMP(6))`, id, "local-user", subject)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	advance := func(id string, wantError bool) {
		t.Helper()
		if err := h.advanceBonnieJob(ctx, jobs, id); (err != nil) != wantError {
			t.Fatalf("process %s: unexpected outcome %v", id, err)
		}
	}
	verify := func(id, status, stage, ledger string) {
		t.Helper()
		job, err := jobs.Get(id)
		if err != nil || job.Status != status {
			t.Fatalf("job %s: got %#v, %v, want %s", id, job, err, status)
		}
		var actualStage, actualLedger string
		if err := db.QueryRow("SELECT status,finish_ledger_id FROM bonnie_job_holds WHERE job_id=?", id).Scan(&actualStage, &actualLedger); err != nil || actualStage != stage || actualLedger != ledger {
			t.Fatalf("job %s: unexpectedly recorded %s %s %v", id, actualStage, actualLedger, err)
		}
	}
	start("cancelled-job")
	if due, err := h.dueBonnieJobs(ctx, 1); err != nil || len(due) != 1 || due[0] != "cancelled-job" {
		t.Fatalf("pending job was not available for wallet processing: %v %v", due, err)
	}
	advance("cancelled-job", true)
	verify("cancelled-job", model.JobAwaitingBonnie, "holding", "")
	if _, err := jobs.NextJob(); err == nil {
		t.Fatal("worker claimed the job without a freeze receipt")
	}
	if err := jobs.Cancel("cancelled-job"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE bonnie_job_holds SET next_at=UTC_TIMESTAMP(6) WHERE job_id='cancelled-job'"); err != nil {
		t.Fatal(err)
	}
	advance("cancelled-job", false)
	advance("cancelled-job", false)
	verify("cancelled-job", "cancelled", "released", "release")
	start("completed-job")
	advance("completed-job", false)
	verify("completed-job", "queued", "held", "")
	if job, err := jobs.NextJob(); err != nil || job.ID != "completed-job" || job.BillingDeadline <= time.Now().UnixMilli() {
		t.Fatalf("expected the funded job with a billing deadline: %#v %v", job, err)
	}
	if err := jobs.SetJobTerminal("completed-job", "completed", 100, ""); err != nil {
		t.Fatal(err)
	}
	advance("completed-job", false)
	advance("completed-job", false)
	verify("completed-job", "completed", "settled", "settle")
	start("unfunded-job")
	advance("unfunded-job", false)
	verify("unfunded-job", "failed", "rejected", "")
	if _, err := jobs.NextJob(); err == nil {
		t.Fatal("worker claimed a job that Bonnie declined")
	}
	if holds.Load() != 3 || releases.Load() != 1 || settlements.Load() != 1 {
		t.Fatalf("unexpected wallet mutations: holds=%d releases=%d settlements=%d", holds.Load(), releases.Load(), settlements.Load())
	}
}
