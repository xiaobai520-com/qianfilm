package handler

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/db"
	"qianfilm/internal/features"
	"qianfilm/internal/model"
)

func TestMiniContentChecksEveryTextChunk(t *testing.T) {
	client := newMiniPhoneClient("wx-fixture", "fixture-only")
	client.token, client.expires = "fixture-token", time.Now().Add(time.Hour)
	var contents []string
	client.client.Transport = miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.weixin.qq.com" || req.URL.Path != "/wxa/msg_sec_check" || req.URL.Query().Get("access_token") != client.token {
			t.Fatal("unexpected text safety endpoint")
		}
		var input struct {
			OpenID, Content string
			Version, Scene  int
		}
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		if input.OpenID != "verified-openid" || input.Version != 2 || input.Scene != miniWorkScene || utf8.RuneCountInString(input.Content) > 2500 {
			t.Fatal("incorrect WeChat text safety payload")
		}
		contents = append(contents, input.Content)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"result":{"suggest":"pass"}}`))}, nil
	})
	checker := &MiniContentSafety{client: client}
	subject := &miniContentSubject{openID: "verified-openid"}
	if err := checker.text(context.Background(), subject, miniWorkScene, strings.Repeat("字🎬", 1300)+"结尾"); err != nil {
		t.Fatal(err)
	}
	if len(contents) != 2 || !strings.HasSuffix(contents[1], "结尾") || utf8.RuneCountInString(contents[0]) != 2500 {
		t.Fatal("the entire text, including its tail, must be reviewed within the WeChat size limit")
	}
	first := []rune(contents[0])
	if !strings.HasPrefix(contents[1], string(first[len(first)-50:])) {
		t.Fatal("text checks must overlap at the split boundary")
	}
}

func TestMiniContentTextRejectsUnapprovedResponses(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		status         int
	}{
		{"risky", `{"errcode":0,"result":{"suggest":"risky"}}`, 422},
		{"review", `{"errcode":0,"result":{"suggest":"review"}}`, 422},
		{"missing-result", `{"errcode":0}`, 503},
		{"missing-code", `{"result":{"suggest":"pass"}}`, 503},
		{"expired-visit", `{"errcode":61010}`, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newMiniPhoneClient("wx-fixture", "fixture-only")
			client.token, client.expires = "fixture-token", time.Now().Add(time.Hour)
			client.client.Transport = miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			checker := &MiniContentSafety{client: client}
			err := checker.text(context.Background(), &miniContentSubject{openID: "openid"}, miniCommentScene, "测试评论")
			var appErr *apperr.AppError
			if !errors.As(err, &appErr) || appErr.Status != tc.status {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func miniPushFixture(t *testing.T, key []byte, token, appID, message string) (string, string) {
	t.Helper()
	data := make([]byte, 20)
	binary.BigEndian.PutUint32(data[16:], uint32(len(message)))
	data = append(data, message...)
	data = append(data, appID...)
	pad := 32 - len(data)%32
	data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(data, data)
	encrypted := base64.StdEncoding.EncodeToString(data)
	parts := []string{token, "1234", "nonce", encrypted}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return encrypted, hex.EncodeToString(sum[:])
}

func TestMiniContentVerifiesEncryptedPushAndAppID(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	checker := &MiniContentSafety{client: newMiniPhoneClient("wx-fixture", "fixture-only"), pushToken: "push-fixture"}
	payload := `{"MsgType":"event","Event":"wxa_media_check","appid":"wx-fixture","trace_id":"trace-1","errcode":0,"result":{"suggest":"pass"}}`
	encrypted, signature := miniPushFixture(t, key, checker.pushToken, checker.client.appID, payload)
	decoded, err := checker.decodePush(key, signature, "1234", "nonce", encrypted)
	if err != nil || string(decoded) != payload {
		t.Fatalf("valid encrypted test callback failed: %v", err)
	}
	if _, err := checker.decodePush(key, signature, "1234", "wrong-nonce", encrypted); err == nil {
		t.Fatal("invalid signature accepted")
	}
	wrongApp, wrongSignature := miniPushFixture(t, key, checker.pushToken, "wx-other", payload)
	if _, err := checker.decodePush(key, wrongSignature, "1234", "nonce", wrongApp); err == nil {
		t.Fatal("message for a different mini program accepted")
	}
	router := gin.New()
	router.POST("/callback", func(c *gin.Context) { checker.Notify(c, nil) })
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/callback", strings.NewReader(payload)))
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("plaintext media verdict must not be accepted: %d", res.Code)
	}
	ackBody := `{"ErrCode":0,"ErrMsg":"success"}`
	ack, err := checker.encodePushReply(key, ackBody, "nonce")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := checker.decodePush(key, ack.MsgSignature, strconv.FormatInt(ack.TimeStamp, 10), ack.Nonce, ack.Encrypt)
	if err != nil || string(plain) != ackBody {
		t.Fatalf("encrypted payment acknowledgement failed: %v", err)
	}
}

func TestMiniContentMediaReviewMySQL(t *testing.T) {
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
	for _, statement := range []string{
		`CREATE TEMPORARY TABLE wechat_media_reviews (id CHAR(64) PRIMARY KEY, app_id VARBINARY(32), trace_id VARBINARY(128), token CHAR(32) UNIQUE, extension VARCHAR(10), expires_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE wechat_media_verdicts (app_id VARBINARY(32), trace_id VARBINARY(128), state VARCHAR(12), expires_at DATETIME(6), PRIMARY KEY(app_id, trace_id))`,
	} {
		if err := gdb.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	const appID = "wx-fixture"
	key := bytes.Repeat([]byte{1}, 32)
	client := newMiniPhoneClient(appID, "fixture-only")
	client.token, client.expires = "fixture-token", time.Now().Add(time.Hour)
	checker := &MiniContentSafety{db: gdb, client: client, pushToken: "push-fixture", legacyPushKey: key,
		origin: "https://example.test", auditDir: t.TempDir()}
	router := gin.New()
	router.POST("/callback", func(c *gin.Context) { checker.Notify(c, nil) })
	callback := func(trace, suggest string) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"Event": "wxa_media_check", "MsgType": "event", "appid": appID,
			"trace_id": trace, "errcode": 0, "result": map[string]string{"suggest": suggest}})
		if err != nil {
			t.Fatal(err)
		}
		encrypted, signature := miniPushFixture(t, key, checker.pushToken, appID, string(payload))
		outer, _ := json.Marshal(miniPushEnvelope{Encrypt: encrypted})
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/callback?timestamp=1234&nonce=nonce&msg_signature="+signature, bytes.NewReader(outer)))
		if res.Code != 200 || res.Body.String() != "success" {
			t.Fatalf("callback not acknowledged: %d %s", res.Code, res.Body.String())
		}
	}
	calls := 0
	client.client.Transport = miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/wxa/media_check_async" {
			t.Fatal("unexpected media safety endpoint")
		}
		var input struct {
			MediaType int    `json:"media_type"`
			Version   int    `json:"version"`
			OpenID    string `json:"openid"`
			MediaURL  string `json:"media_url"`
		}
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		if input.Version != 2 || input.MediaType != miniAudioReview || input.OpenID != "verified-openid" ||
			!strings.HasPrefix(input.MediaURL, "https://example.test/") {
			t.Fatalf("incorrect media review input: %v", input)
		}
		calls++
		trace := "trace-" + strconv.Itoa(calls)
		if calls == 2 {
			// A verdict can arrive before WeChat returns the submit response.
			callback(trace, "risky")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"trace_id":"` + trace + `"}`))}, nil
	})
	subject := &miniContentSubject{userID: "user-id", openID: "verified-openid"}
	check := func(data string) error {
		return checker.media(context.Background(), subject, miniUploadScene, miniAudioReview, "wav", []byte(data))
	}
	assertCode := func(err error, want string) {
		t.Helper()
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) || appErr.Code != want {
			t.Fatalf("expected %s, got %v", want, err)
		}
	}
	pending := check("audio-a")
	assertCode(pending, "MINI_MEDIA_REVIEW_PENDING")
	assertCode(check("audio-a"), "MINI_MEDIA_REVIEW_PENDING")
	if calls != 1 {
		t.Fatal("a pending check should be reused")
	}
	waited := make(chan error, 1)
	go func() { waited <- checker.waitForAudioReview(context.Background(), pending) }()
	callback("trace-1", "pass")
	if err := <-waited; err != nil {
		t.Fatalf("upload should resume after the callback arrives: %v", err)
	}
	callback("trace-1", "pass")
	if err := check("audio-a"); err != nil || calls != 1 {
		t.Fatalf("approved content must reuse the verdict: %v, calls=%d", err, calls)
	}
	assertCode(check("audio-b"), "MINI_MEDIA_REVIEW_REJECTED")
	assertCode(check("audio-b"), "MINI_MEDIA_REVIEW_REJECTED")
	if calls != 2 {
		t.Fatal("a rejected check should be reused")
	}
}

func TestMiniContentAdminSwitchMySQL(t *testing.T) {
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
	for _, statement := range []string{
		`CREATE TEMPORARY TABLE app_features (slot TINYINT PRIMARY KEY, data TEXT, revision INT, updated_by VARCHAR(64), updated_at VARCHAR(40))`,
		`INSERT INTO app_features VALUES (1, '{"novelCatalog":false,"canvasPromptLimits":{"video":120}}', 1, '', '')`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(64) PRIMARY KEY)`,
		`INSERT INTO system_admins VALUES ('test-admin')`,
		`CREATE TEMPORARY TABLE wechat_mini_identities (app_id VARCHAR(32), user_id VARCHAR(64), open_id VARCHAR(96))`,
		`INSERT INTO wechat_mini_identities VALUES ('wx-fixture', 'mini-user', 'verified-openid')`,
		`CREATE TEMPORARY TABLE novel_catalog (id INT)`,
		`CREATE TEMPORARY TABLE novel_catalog_categories (id INT)`,
	} {
		if err := gdb.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	previous := features.Current()
	t.Cleanup(func() { features.Set(previous) })
	features.Load(sqlDB)

	const appID, token = "wx-fixture", "push-fixture"
	key := bytes.Repeat([]byte{2}, 32)
	// WeChat accepts manually entered 43-character keys, including a final
	// character with nonzero unused bits. Use one in the admin save fixture.
	encodedKey := base64.RawStdEncoding.EncodeToString(key)[:42] + "J"
	checker := NewMiniContentSafety(gdb, MiniContentOptions{
		AppID: appID, Secret: "fixture-only", PushToken: token, PublicOrigin: "https://example.test",
		DataDir: t.TempDir(), SettingsSecret: "fixture-server-secret",
	})
	checker.client.token, checker.client.expires = "fixture-token", time.Now().Add(time.Hour)
	calls := 0
	checker.client.client.Transport = miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/wxa/msg_sec_check" {
			t.Fatal("unexpected WeChat request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"result":{"suggest":"risky"}}`))}, nil
	})
	xpayEnv := map[string]string{"WECHAT_XPAY_PUSH_TOKEN": token}
	payment := &BillingHandler{db: sqlDB, xpay: billing.XpayConfigFromEnv(func(name string) string { return xpayEnv[name] }, nil)}
	h := NewFeaturesHandler(gdb, t.TempDir(), payment, checker)
	r := gin.New()
	r.Use(apperr.Recovery())
	admin := func(c *gin.Context) { c.Set("user", &model.User{ID: "test-admin"}) }
	r.GET("/features", admin, h.Get)
	r.POST("/features", admin, h.Save)
	r.POST("/text", func(c *gin.Context) {
		c.Set("user", &model.User{ID: "mini-user"})
		c.Set("wechatMiniAppID", appID)
		subject, err := checker.subject(c)
		if err == nil {
			err = checker.text(c.Request.Context(), subject, miniCommentScene, "测试文本")
		}
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	r.POST("/callback", func(c *gin.Context) { checker.Notify(c, payment) })
	request := func(method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: expected %d, got %d: %s", method, path, status, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	request(http.MethodPost, "/text", "", 204)
	request(http.MethodPost, "/features", `{"features":{"miniContentSecurity":true}}`, 400)
	request(http.MethodPost, "/features", `{"features":{"miniContentEncodingAESKey":"invalid-key"}}`, 400)
	saved := request(http.MethodPost, "/features", `{"features":{"miniContentSecurity":true,"miniContentEncodingAESKey":"`+encodedKey+`"}}`, 200)
	fetched := request(http.MethodGet, "/features", "", 200)
	features.Set(features.Default()) // Simulate a process reload from persisted state.
	snap, _ := features.Load(sqlDB)
	if !snap.MiniContentSecurity || snap.NovelCatalog || snap.CanvasPromptLimits.Video != 120 ||
		!bytes.Equal(checker.savedPushKey(snap), key) || strings.Contains(snap.MiniContentKeyCiphertext, encodedKey) {
		t.Fatal("audit settings and prior feature settings must survive reload")
	}
	for _, response := range []string{saved, fetched} {
		if !strings.Contains(response, `"keyConfigured":true`) || strings.Contains(response, encodedKey) || strings.Contains(response, snap.MiniContentKeyCiphertext) {
			t.Fatal("feature settings must only expose whether a push key is configured")
		}
	}
	request(http.MethodPost, "/text", "", 422)
	request(http.MethodPost, "/features", `{"features":{"miniContentSecurity":false}}`, 200)
	request(http.MethodPost, "/text", "", 204)
	if calls != 1 {
		t.Fatalf("only the enabled request should reach WeChat, got %d calls", calls)
	}
	// No live order is used: this fixture deliberately lacks an order number.
	// An encrypted acknowledgement proves the request still reached payments.
	encrypted, signature := miniPushFixture(t, key, token, appID, `{"Event":"xpay_goods_deliver_notify"}`)
	ack := request(http.MethodPost, "/callback?timestamp=1234&nonce=nonce&msg_signature="+signature, `{"Encrypt":"`+encrypted+`"}`, 400)
	var reply miniPushReply
	if err := json.Unmarshal([]byte(ack), &reply); err != nil {
		t.Fatal(err)
	}
	plain, err := checker.decodePush(key, reply.MsgSignature, strconv.FormatInt(reply.TimeStamp, 10), reply.Nonce, reply.Encrypt)
	if err != nil || !strings.Contains(string(plain), "invalid order details") {
		t.Fatal("encrypted payment callbacks must remain active when content review is off")
	}
}
