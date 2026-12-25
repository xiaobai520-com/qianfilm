package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/db"
	"qianfilm/internal/model"
)

type miniPhoneTransport func(*http.Request) (*http.Response, error)

func (f miniPhoneTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMiniPhoneUsesWeChatVerifiedNumber(t *testing.T) {
	const appID = "wx0123456789abcdef"
	const code = "wechat-test-code"
	var requestedTokens int
	client := &miniPhoneClient{appID: appID, secret: "test-secret"}
	client.client.Transport = miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.Host != "api.weixin.qq.com" {
			t.Fatalf("unexpected WeChat request: %s %s", req.Method, req.URL)
		}
		var input map[string]any
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		var body string
		switch req.URL.Path {
		case "/cgi-bin/stable_token":
			if input["appid"] != appID || input["secret"] != "test-secret" || input["grant_type"] != "client_credential" {
				t.Fatalf("unexpected stable token request: %v", input)
			}
			requestedTokens++
			body = `{"access_token":"expired","expires_in":7200}`
			if requestedTokens == 2 {
				if input["force_refresh"] != true {
					t.Fatal("replacement after a rejected token must request a refresh")
				}
				body = `{"access_token":"valid","expires_in":7200}`
			}
		case "/wxa/business/getuserphonenumber":
			if input["code"] != code {
				t.Fatal("wrong authorization code")
			}
			if req.URL.Query().Get("access_token") == "expired" {
				body = `{"errcode":42001}`
			} else {
				body = `{"errcode":0,"phone_info":{"purePhoneNumber":"13800138000","countryCode":"86","watermark":{"appid":"` + appID + `"}}}`
			}
		default:
			t.Fatalf("unexpected path: %s", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for n := 0; n < 2; n++ {
		phone, err := client.phone(context.Background(), code)
		if err != nil || phone != "13800138000" {
			t.Fatalf("unexpected verified phone %q: %v", phone, err)
		}
	}
	if requestedTokens != 2 {
		t.Fatalf("unexpected token fetch count: %d", requestedTokens)
	}
}

func TestWechatMiniAutomaticallyLinksBonnieMySQL(t *testing.T) {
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
		`CREATE TEMPORARY TABLE users (id VARCHAR(36) PRIMARY KEY, username VARCHAR(64), display_name VARCHAR(64), salt VARCHAR(32), password_hash VARCHAR(128), disabled BOOL, avatar VARCHAR(512), bio VARCHAR(200), phone VARCHAR(20), wechat_open_id VARCHAR(128) DEFAULT '', bonnie_sub VARBINARY(128) UNIQUE, bonnie_wallet BOOL DEFAULT FALSE, created_at DATETIME, INDEX (phone))`,
		`CREATE TEMPORARY TABLE wechat_mini_identities (app_id VARBINARY(32), open_id VARBINARY(128), user_id VARCHAR(36), PRIMARY KEY (app_id,open_id), UNIQUE (app_id,user_id))`,
		`CREATE TEMPORARY TABLE sessions (token_hash VARCHAR(64) PRIMARY KEY, user_id VARCHAR(36), csrf VARCHAR(64), mini_app_id VARCHAR(32) NOT NULL DEFAULT '', expires_at DATETIME, created_at DATETIME)`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(36) PRIMARY KEY)`,
		`CREATE TEMPORARY TABLE guest_account (slot INT PRIMARY KEY, user_id VARCHAR(36) NOT NULL UNIQUE)`,
		`INSERT INTO users (id,username,display_name,disabled,phone) VALUES ('user-1','fixture','Fixture',false,'13800138000'), ('user-2','other','Other',false,'13900139000')`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	const appID = "wx0123456789abcdef"
	const sub = "fixture-bonnie-sub"
	bonnieStatus := http.StatusUnauthorized
	var bonnieMu sync.Mutex
	type delegationCall struct {
		ExpectedSub string `json:"expected_sub"`
		UserID      string `json:"product_user_id"`
		RequestID   string `json:"request_id"`
		Nonce       string `json:"-"`
	}
	var calls []delegationCall
	bonnieServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body delegationCall
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		body.Nonce = r.Header.Get("X-Bonnie-Nonce")
		bonnieMu.Lock()
		calls = append(calls, body)
		status := bonnieStatus
		bonnieMu.Unlock()
		w.WriteHeader(status)
		resolvedSub := sub
		if body.UserID != "user-1" {
			resolvedSub = "new-bonnie-sub"
		}
		_, _ = w.Write([]byte(`{"sub":"` + resolvedSub + `","phone_verified":true}`))
	}))
	defer bonnieServer.Close()
	client, err := bonnie.New(bonnie.Config{BaseURL: bonnieServer.URL, AllowLocalHTTP: true, ClientID: "test", ClientSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	h := NewAuthHandler(auth.New(gdb, "test-only", time.Hour, 20, false, false), false)
	h.SetBonnie(client)
	h.SetMiniPhone(appID, "test-wechat-secret")
	phone := "13800138000"
	openID := "fixture-openid"
	h.miniPhone.client.Transport = miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
		var reply string
		switch req.URL.Path {
		case "/sns/jscode2session":
			if req.URL.Query().Get("js_code") != "login-code" {
				t.Error("wrong WeChat login code")
			}
			reply = `{"openid":"` + openID + `"}`
		case "/cgi-bin/stable_token":
			reply = `{"access_token":"wechat-token","expires_in":7200}`
		case "/wxa/business/getuserphonenumber":
			var body map[string]string
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body["code"] != "phone-code" {
				t.Error("wrong WeChat phone code")
			}
			reply = `{"errcode":0,"phone_info":{"purePhoneNumber":"` + phone + `","countryCode":"86","watermark":{"appid":"` + appID + `"}}}`
		default:
			t.Fatalf("unexpected WeChat request: %s", req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	r := gin.New()
	r.Use(apperr.Recovery())
	r.POST("/auth/wechat/mini", h.WechatPhoneLogin)
	request := func(status int, wantSession bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/auth/wechat/mini", strings.NewReader(`{"loginCode":"login-code","phoneCode":"phone-code"}`))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != status || strings.Contains(res.Body.String(), `"token":`) != wantSession {
			t.Fatalf("login got %d, want %d and session=%t: %s", res.Code, status, wantSession, res.Body)
		}
	}
	request(http.StatusBadGateway, false)
	var sessions int64
	if err := gdb.Model(&model.Session{}).Count(&sessions).Error; err != nil || sessions != 0 {
		t.Fatalf("failed association created sessions: %d (%v)", sessions, err)
	}
	bonnieMu.Lock()
	bonnieStatus = http.StatusOK
	bonnieMu.Unlock()
	request(http.StatusOK, true)
	request(http.StatusOK, true)
	var user model.User
	if err := gdb.First(&user, "id = ?", "user-1").Error; err != nil || user.BonnieSub == nil || *user.BonnieSub != sub || user.WechatOpenID == "" {
		t.Fatalf("account was not linked: %v", err)
	}
	phone = "13900139000"
	request(http.StatusConflict, false)
	phone, openID = "13700137000", "new-openid"
	bonnieMu.Lock()
	bonnieStatus = http.StatusServiceUnavailable
	bonnieMu.Unlock()
	request(http.StatusOK, true)
	var created model.User
	if err := gdb.First(&created, "phone = ?", phone).Error; err != nil || created.ID == "" || created.BonnieSub != nil {
		t.Fatalf("first authorization did not create a local account while Bonnie was unavailable: %+v (%v)", created, err)
	}
	bonnieMu.Lock()
	bonnieStatus = http.StatusOK
	bonnieMu.Unlock()
	request(http.StatusOK, true)
	var linked model.User
	if err := gdb.First(&linked, "phone = ?", phone).Error; err != nil || linked.ID != created.ID || linked.BonnieSub == nil || *linked.BonnieSub != "new-bonnie-sub" {
		t.Fatalf("retry did not link the same local account: %+v (%v)", linked, err)
	}
	bonnieMu.Lock()
	defer bonnieMu.Unlock()
	if len(calls) != 6 || calls[0].ExpectedSub != "" || calls[1].ExpectedSub != "" || calls[2].ExpectedSub != sub ||
		calls[3].UserID != created.ID || calls[4].UserID != created.ID || calls[5].UserID != created.ID ||
		calls[3].RequestID != calls[4].RequestID || calls[3].Nonce == calls[4].Nonce {
		t.Fatalf("unexpected Bonnie calls: %v", calls)
	}
}
