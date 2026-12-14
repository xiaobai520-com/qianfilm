package handler

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func mcpTestToken(t *testing.T, key ed25519.PrivateKey, sub, appID, product string, iat, exp int64) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss": bonnieMCPIssuer, "aud": appID, "sub": sub, "product": product, "iat": iat, "exp": exp,
	})
	token.Header["typ"] = bonnieMCPTokenType
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func mcpTestRouter(h *BonnieDramaHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	app := gin.New()
	group := app.Group("/qianapi/integrations/bonnie/v1")
	group.Use(h.MCPAuth())
	group.Any("/mcp", gin.WrapH(h.MCPHandler()))
	return app
}

func mcpTestPost(t *testing.T, app *gin.Engine, token string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/qianapi/integrations/bonnie/v1/mcp", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, request)
	return rec
}

func mcpCallTool(t *testing.T, app *gin.Engine, token string, id int, name string, arguments any) map[string]any {
	t.Helper()
	rec := mcpTestPost(t, app, token, map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": arguments},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/call HTTP %d: %s", rec.Code, rec.Body)
	}
	var envelope map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("tools/call response is not JSON: %v (%s)", err, rec.Body)
	}
	if errValue, ok := envelope["error"]; ok {
		t.Fatalf("tools/call returned JSON-RPC error: %v", errValue)
	}
	result, _ := envelope["result"].(map[string]any)
	if result == nil {
		t.Fatalf("tools/call has no result: %s", rec.Body)
	}
	return result
}

func TestBonnieMCPConfigDoesNotRequireKeyForWalletOnlyDeployments(t *testing.T) {
	t.Setenv("BONNIE_MCP_PUBLIC_KEY", "")
	t.Setenv("BONNIE_MCP_PUBLIC_KEY_FILE", "")
	t.Setenv("BONNIE_MCP_APP_ID", "")
	t.Setenv("BONNIE_WALLET_CLIENT_ID", "wallet-only-app")
	h := &BonnieDramaHandler{}
	if err := h.configureMCPFromEnv(); err != nil {
		t.Fatalf("wallet-only deployment failed to start: %v", err)
	}
	if h.mcp != nil || h.MCPEnabled() {
		t.Fatal("MCP was enabled without a public key")
	}
	t.Setenv("BONNIE_MCP_APP_ID", "explicit-mcp-app")
	if err := h.configureMCPFromEnv(); err == nil {
		t.Fatal("explicit MCP app id without a public key was accepted")
	}
}

func TestBonnieMCPRequiresVerifiedTokenAndLinkedUser(t *testing.T) {
	h, _, user := dramaFixtureHandler(t)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigureMCP(publicKey, "fixture-app", "qianfilm"); err != nil {
		t.Fatal(err)
	}
	app := mcpTestRouter(h)
	now := time.Now().Unix()
	valid := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now, now+300)

	initialize := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "qianfilm-test", "version": "1.0.0"},
		},
	}
	if rec := mcpTestPost(t, app, "", initialize); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token accepted: %d %s", rec.Code, rec.Body)
	}
	if rec := mcpTestPost(t, app, "not-a-jwt", initialize); rec.Code != http.StatusUnauthorized {
		t.Fatalf("garbage token accepted: %d %s", rec.Code, rec.Body)
	}
	wrongAudience := mcpTestToken(t, privateKey, *user.BonnieSub, "other-app", "qianfilm", now, now+300)
	if rec := mcpTestPost(t, app, wrongAudience, initialize); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong audience accepted: %d %s", rec.Code, rec.Body)
	}
	wrongProduct := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "other-product", now, now+300)
	if rec := mcpTestPost(t, app, wrongProduct, initialize); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong product accepted: %d %s", rec.Code, rec.Body)
	}
	expired := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now-600, now-300)
	if rec := mcpTestPost(t, app, expired, initialize); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token accepted: %d %s", rec.Code, rec.Body)
	}
	wrongWindow := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now, now+600)
	if rec := mcpTestPost(t, app, wrongWindow, initialize); rec.Code != http.StatusUnauthorized {
		t.Fatalf("non-300s token accepted: %d %s", rec.Code, rec.Body)
	}
	unlinked := mcpTestToken(t, privateKey, "not-linked-sub", "fixture-app", "qianfilm", now, now+300)
	if rec := mcpTestPost(t, app, unlinked, initialize); rec.Code != http.StatusForbidden {
		t.Fatalf("unlinked user accepted: %d %s", rec.Code, rec.Body)
	}
	if rec := mcpTestPost(t, app, valid, initialize); rec.Code != http.StatusOK {
		t.Fatalf("valid initialize HTTP %d: %s", rec.Code, rec.Body)
	}
}

func TestBonnieMCPListsAndCallsQuoteTool(t *testing.T) {
	h, _, user := dramaFixtureHandler(t)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigureMCP(publicKey, "fixture-app", "qianfilm"); err != nil {
		t.Fatal(err)
	}
	app := mcpTestRouter(h)
	now := time.Now().Unix()
	token := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now, now+300)

	rec := mcpTestPost(t, app, token, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list HTTP %d: %s", rec.Code, rec.Body)
	}
	var listed struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range listed.Result.Tools {
		names[tool.Name] = true
	}
	if len(names) != 9 {
		t.Fatalf("expected 9 MCP tools, got %d: %+v", len(names), names)
	}
	for _, want := range []string{
		"drama_models", "drama_quote", "drama_create_run", "drama_get_run", "drama_list_events",
		"drama_run_action", "drama_artifacts", "drama_project", "drama_upload",
	} {
		if !names[want] {
			t.Fatalf("tools/list missing %s: %+v", want, names)
		}
	}

	modelsResult := mcpCallTool(t, app, token, 3, "drama_models", map[string]any{})
	if isError, _ := modelsResult["isError"].(bool); isError {
		t.Fatalf("models tool returned isError: %s", modelsResult["content"])
	}
	models, _ := modelsResult["structuredContent"].(map[string]any)
	if models == nil {
		t.Fatalf("models tool has no structuredContent: %v", modelsResult)
	}
	textModels, _ := models["text"].([]any)
	if len(textModels) != 1 || textModels[0] != "fixture-text" {
		t.Fatalf("models tool ignored the user's package: %+v", models)
	}
	imageModels, _ := models["image"].([]any)
	if len(imageModels) != 1 || imageModels[0] != "fixture-image" {
		t.Fatalf("image models ignored the user's package: %+v", models)
	}

	result := mcpCallTool(t, app, token, 4, "drama_quote", map[string]any{
		"contractVersion": "2",
		"clientRunId":     "mcp-quote-run-1",
		"title":           "MCP 报价测试",
		"mode":            "episodic",
		"source":          map[string]any{"type": "prompt", "prompt": "一个女孩在雨夜寻找失踪的哥哥"},
		"episode":         map[string]any{"count": 1, "durationSeconds": 30},
		"style":           map[string]any{"ratio": "9:16", "visualStyle": "cinematic-real", "language": "zh-CN"},
		"output":          map[string]any{"video": true, "project": true},
	})
	if isError, _ := result["isError"].(bool); isError {
		t.Fatalf("quote tool returned isError: %s", result["content"])
	}
	structured, _ := result["structuredContent"].(map[string]any)
	if structured == nil {
		t.Fatalf("quote tool has no structuredContent: %v", result)
	}
	if quoteID, _ := structured["quoteId"].(string); quoteID == "" {
		t.Fatalf("quote tool returned no quoteId: %+v", structured)
	}
	if hash, _ := structured["quoteHash"].(string); hash == "" {
		t.Fatalf("quote tool returned no quoteHash: %+v", structured)
	}
	if _, ok := structured["upperCredits"]; ok {
		t.Fatalf("quote must expose only estimatedCredits: %+v", structured)
	}
}

func TestBonnieMCPDoesNotAdvertiseToolListChanges(t *testing.T) {
	h, _, user := dramaFixtureHandler(t)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigureMCP(publicKey, "fixture-app", "qianfilm"); err != nil {
		t.Fatal(err)
	}
	app := mcpTestRouter(h)
	now := time.Now().Unix()
	token := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now, now+300)
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 21, "method": "server/discover",
		"params": map[string]any{"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
			"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "bonnie-test", "version": "1.0.0"},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/qianapi/integrations/bonnie/v1/mcp", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	request.Header.Set("Mcp-Method", "server/discover")
	request.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, request)
	if rec.Code != http.StatusOK {
		t.Fatalf("server/discover HTTP %d: %s", rec.Code, rec.Body)
	}
	var envelope struct {
		Result struct {
			Capabilities map[string]json.RawMessage `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	raw, ok := envelope.Result.Capabilities["tools"]
	if !ok {
		t.Fatalf("tools capability missing: %s", rec.Body)
	}
	var tools map[string]any
	if err := json.Unmarshal(raw, &tools); err != nil {
		t.Fatal(err)
	}
	if _, advertised := tools["listChanged"]; advertised {
		t.Fatalf("tools.listChanged must stay off: %s", raw)
	}
}

func TestDramaUploadIsContentAddressed(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	encoded := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nfixture"))
	first, err := h.uploadReferenceForUser(context.Background(), user, "image", encoded)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.uploadReferenceForUser(context.Background(), user, "image", encoded)
	if err != nil {
		t.Fatal(err)
	}
	if first.UploadID == "" || first.UploadID != second.UploadID {
		t.Fatalf("upload was not idempotent: %+v %+v", first, second)
	}
	var count int64
	if err := gdb.Model(&dramaUploadRow{}).Where("owner_id = ?", user.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("duplicate upload rows: %d", count)
	}
}

func TestBonnieMCPCreateRunIsIdempotentAndReadable(t *testing.T) {
	h, _, user := dramaFixtureHandler(t)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigureMCP(publicKey, "fixture-app", "qianfilm"); err != nil {
		t.Fatal(err)
	}
	app := mcpTestRouter(h)
	now := time.Now().Unix()
	token := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now, now+300)

	quoteResult := mcpCallTool(t, app, token, 10, "drama_quote", map[string]any{
		"clientRunId": "mcp-create-run-1", "title": "MCP 运行测试", "mode": "episodic",
		"source":  map[string]any{"type": "prompt", "prompt": "一个女孩在雨夜寻找失踪的哥哥"},
		"episode": map[string]any{"count": 1, "durationSeconds": 30},
		"style":   map[string]any{"ratio": "9:16"},
	})
	quote, _ := quoteResult["structuredContent"].(map[string]any)
	quoteID, _ := quote["quoteId"].(string)
	quoteHash, _ := quote["quoteHash"].(string)
	if quoteID == "" || quoteHash == "" {
		t.Fatalf("quote tool returned no ids: %+v", quote)
	}

	createArgs := map[string]any{
		"clientRunId": "mcp-create-run-1", "quoteId": quoteID, "quoteHash": quoteHash, "approval": "confirmed",
	}
	first := mcpCallTool(t, app, token, 11, "drama_create_run", createArgs)
	if isError, _ := first["isError"].(bool); isError {
		t.Fatalf("create run returned isError: %s", first["content"])
	}
	firstBody, _ := first["structuredContent"].(map[string]any)
	firstRun, _ := firstBody["run"].(map[string]any)
	runID, _ := firstRun["runId"].(string)
	if runID == "" || firstBody["existing"] != false {
		t.Fatalf("unexpected create result: %+v", firstBody)
	}
	second := mcpCallTool(t, app, token, 12, "drama_create_run", createArgs)
	secondBody, _ := second["structuredContent"].(map[string]any)
	secondRun, _ := secondBody["run"].(map[string]any)
	if secondRun["runId"] != runID || secondBody["existing"] != true {
		t.Fatalf("create run was not idempotent: %+v", secondBody)
	}

	read := mcpCallTool(t, app, token, 13, "drama_get_run", map[string]any{"runId": runID})
	readBody, _ := read["structuredContent"].(map[string]any)
	readRun, _ := readBody["run"].(map[string]any)
	if readRun["runId"] != runID || readRun["status"] != dramaStatusQueued {
		t.Fatalf("unexpected get_run result: %+v", readBody)
	}

	events := mcpCallTool(t, app, token, 14, "drama_list_events", map[string]any{"runId": runID})
	eventsBody, _ := events["structuredContent"].(map[string]any)
	items, _ := eventsBody["events"].([]any)
	if len(items) == 0 || eventsBody["terminal"] != false {
		t.Fatalf("unexpected events result: %+v", eventsBody)
	}
}
