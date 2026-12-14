package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestPlanModelsSurviveProductAndPriceSaves(t *testing.T) {
	gin.SetMode(gin.TestMode)
	gdb, db := bonnieTestDatabase(t)
	user := &model.User{ID: "entitlement-admin", Username: "entitlement-admin"}
	if err := gdb.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.SystemAdmin{UserID: user.ID}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := &provider.Config{Mode: "demo"}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, rt: provider.NewRuntime(cfg)}
	app := gin.New()
	app.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", user) })
	app.POST("/plans", h.AdminSaveBenefits)
	app.GET("/plans", h.AdminEntitlements)
	app.POST("/products", h.AdminSaveProduct)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		return response
	}
	for _, product := range []map[string]any{
		{"id": "fixture-monthly", "name": "月付", "kind": "membership", "tier": 1, "membershipDays": 30,
			"amountFen": 6900, "credits": 7200, "creditValidityDays": 30, "refundPolicy": "测试退款", "published": true},
		{"id": "fixture-annual", "name": "年付", "kind": "membership", "tier": 1, "membershipDays": 365,
			"amountFen": 75900, "credits": 86400, "creditValidityDays": 365, "refundPolicy": "测试退款", "published": true},
	} {
		if err := h.Transaction(func(tx *sql.Tx) error {
			_, err := h.store.SaveProduct(tx, user.ID, product)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	entitlements := `{"models":{"text":["deepseek-v4-flash-0817"],"image":["doubao-seedream-5.5"],"video":["doubao-seedance-2-5-flash-261115"],"speech":["minimax-speech-2.8-hd"]},"features":{"canvas":true,"maxResolution":"480p"},"limits":{"projects":0,"storageMB":0,"dailyAI":0}}`
	res := request(http.MethodPost, "/plans", `{"groups":[{"key":"membership:1","entitlements":`+entitlements+`}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("saving plan entitlements failed: %s", res.Body)
	}
	// A product editor save must not clear the model lists.
	res = request(http.MethodPost, "/products", `{"id":"fixture-monthly","version":1,"revision":2,"name":"月付（改名）","kind":"membership","tier":1,"membershipDays":30,"amountFen":6900,"credits":7200,"creditValidityDays":30,"refundPolicy":"测试退款","published":true}`)
	if res.Code != http.StatusOK {
		t.Fatalf("editing product failed: %s", res.Body)
	}
	// A price-only group save must also keep them.
	res = request(http.MethodPost, "/plans", `{"groups":[{"key":"membership:1","pricing":[{"id":"fixture-monthly","amountFen":7000,"credits":7200}]}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("saving price only failed: %s", res.Body)
	}
	// 同档位的月付和年付都必须带上权限；只写其中一个，另一个会成为
	// 「最新版本但没有 entitlements」的商品，正好会造成「配置过一阵就没了」。
	for _, id := range []string{"fixture-monthly", "fixture-annual"} {
		var raw string
		if err := db.QueryRow(`SELECT data FROM billing_products WHERE id=? ORDER BY version DESC LIMIT 1`, id).Scan(&raw); err != nil {
			t.Fatalf("reading %s failed: %v", id, err)
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			t.Fatalf("decoding %s failed: %v", id, err)
		}
		ent := billing.ParseEntitlements(data["entitlements"])
		if !slices.Equal(ent.Models.Image, []string{"doubao-seedream-5.5"}) {
			t.Fatalf("%s lost its model list: %+v", id, data["entitlements"])
		}
	}
	// 免费档走 policy.freeEntitlements，是后台截图里那种「wide 一行九项」的编辑区。
	res = request(http.MethodPost, "/plans", `{"free":{"models":{"image":["doubao-seedream-5.5"],"text":["deepseek-v4-flash-0817"]},"features":{"canvas":true,"maxResolution":"480p"},"limits":{"projects":0,"storageMB":0,"dailyAI":0}}}`)
	if res.Code != http.StatusOK {
		t.Fatalf("saving free entitlements failed: %s", res.Body)
	}
	res = request(http.MethodGet, "/plans", "")
	var saved struct {
		Free   map[string]any `json:"free"`
		Groups []struct {
			Key          string
			Entitlements map[string]any
		}
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &saved) != nil {
		t.Fatalf("reading plans failed: %s", res.Body)
	}
	found := false
	for _, group := range saved.Groups {
		if group.Key != "membership:1" {
			continue
		}
		found = true
		ent := billing.ParseEntitlements(group.Entitlements)
		if !slices.Equal(ent.Models.Text, []string{"deepseek-v4-flash-0817"}) ||
			!slices.Equal(ent.Models.Image, []string{"doubao-seedream-5.5"}) ||
			!slices.Equal(ent.Models.Video, []string{"doubao-seedance-2-5-flash-261115"}) ||
			!slices.Equal(ent.Models.Speech, []string{"minimax-speech-2.8-hd"}) ||
			ent.Features.MaxResolution != "480p" {
			t.Fatalf("plan models were lost: %+v", ent)
		}
	}
	if !found {
		t.Fatalf("membership:1 was not returned: %s", res.Body)
	}
	free := billing.ParseEntitlements(saved.Free)
	if !slices.Equal(free.Models.Image, []string{"doubao-seedream-5.5"}) ||
		!slices.Equal(free.Models.Text, []string{"deepseek-v4-flash-0817"}) ||
		free.Features.MaxResolution != "480p" {
		t.Fatalf("free-tier models were lost: %+v", free)
	}
}

func TestPackageModelsStayUsableWithoutExactPriceRows(t *testing.T) {
	base := &provider.Config{
		Mode: "live", TextBase: "https://example.test/v1", TextKey: "fixture",
		TextModel: "default-text", ImageModel: "default-image",
		SpeechModel: "default-speech", VideoModel: "default-video",
		VideoModels: []string{"default-video"},
	}
	ent := billing.Entitlements{Models: billing.EntitlementModels{
		Text: []string{"new-text"}, Image: []string{"new-image"}, Speech: []string{"new-speech"}, Video: []string{"new-video"},
	}}
	// The site knows the new image/text/speech models, but the price sheet only has old rows.
	base.TextModels = []string{"default-text", "new-text"}
	base.ImageModels = []string{"default-image", "new-image"}
	base.SpeechModels = []string{"default-speech", "new-speech"}
	base.VideoModels = []string{"default-video", "new-video"}
	pricing := map[string]any{"rules": []any{
		map[string]any{"kind": "image", "model": "default-image", "creditsPerCall": 50, "workspace": ""},
		map[string]any{"kind": "speech", "model": "default-speech", "creditsPerCall": 10, "workspace": ""},
	}}
	cfg := generationConfig(base, ent, pricing, "story")
	if !slices.Equal(cfg.TextModels, []string{"new-text"}) || cfg.TextModel != "new-text" ||
		!slices.Equal(cfg.ImageModels, []string{"new-image"}) || cfg.ImageModel != "new-image" ||
		!slices.Equal(cfg.SpeechModels, []string{"new-speech"}) || cfg.SpeechModel != "new-speech" {
		t.Fatalf("package models were filtered by price rows: %+v", cfg)
	}
	if got := textModelOptions(base, ent, pricing, "story"); !slices.Equal(got, []string{"new-text"}) {
		t.Fatalf("text models hidden by pricing: %v", got)
	}
	project := map[string]any{"id": "p", "creationMode": "whole", "episodes": []any{}}
	quote, err := billing.QuoteJob(pricing, cfg, project, "image", map[string]any{"kind": "image"})
	if err != nil || intValMap(quote["total"]) != 50 || quote["items"].([]any)[0].(map[string]any)["pricedAs"] != "default-image" {
		t.Fatalf("image quote did not fall back to a default image rate: %+v %v", quote, err)
	}
	if err := applyChosenImageModel(base, ent, "image", map[string]any{"model": "new-image"}, cfg); err != nil {
		t.Fatalf("chosen package image model was rejected: %v", err)
	}
	if err := applyChosenImageModel(base, ent, "image", map[string]any{"model": "not-in-package"}, cfg); err == nil {
		t.Fatal("an image model outside the package was accepted")
	}
}

func TestImageQuoteAcceptsChosenPackageModelWithoutExactPrice(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	subject := "22222222-2222-4222-8222-222222222222"
	user := &model.User{ID: "image-model-user", Username: "image-model-user", BonnieSub: &subject}
	if err := gdb.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	base := &provider.Config{
		Mode: "live", TextBase: "https://example.test/v1", TextKey: "fixture",
		TextModel: "fixture-text", ImageProvider: "seedream", ImageBase: "https://example.test/v1",
		ImageKey: "fixture", ImageModel: "default-image",
	}
	h := &BillingHandler{
		db: db, store: &billing.Store{DB: db}, enabled: true, rt: provider.NewRuntime(base),
		points: bonnie.NewPointsClient("https://example.test", "fixture", "secret"),
	}
	h.pricing.Store(&pricingSettings{data: map[string]any{"version": "fixture", "rules": []any{
		map[string]any{"kind": "image", "model": "default-image", "creditsPerCall": 50, "workspace": ""},
	}}})
	ent := billing.Entitlements{
		Models:   billing.EntitlementModels{Image: []string{"new-image"}},
		Features: billing.EntitlementFeatures{Canvas: true},
	}
	if err := h.Transaction(func(tx *sql.Tx) error {
		policy := h.store.Policy(tx)
		policy["freeEntitlements"] = billing.EntitlementsMap(ent)
		_, err := h.store.SetPolicy(tx, user.ID, policy)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	project := &domain.Project{
		ID: "image-model-project", CreationMode: "episodic", Revision: 1,
		Assets: []domain.Asset{{ID: "image-model-asset", Kind: "character"}},
	}
	quote, err := h.quoteProject(user, project, map[string]any{
		"kind": "image", "revision": float64(1), "assetId": "image-model-asset", "model": "new-image",
	})
	if err != nil {
		t.Fatalf("quote with package image model failed: %v", err)
	}
	items, _ := quote["items"].([]any)
	if len(items) != 1 || intValMap(quote["total"]) != 50 {
		t.Fatalf("unexpected quote: %+v", quote)
	}
	item, _ := items[0].(map[string]any)
	if strOfMap(item["model"]) != "new-image" || strOfMap(item["pricedAs"]) != "default-image" {
		t.Fatalf("quote did not use the chosen model with the fallback price: %+v", item)
	}
	if _, err := h.quoteProject(user, project, map[string]any{
		"kind": "image", "revision": float64(1), "assetId": "image-model-asset", "model": "outside-package",
	}); err == nil {
		t.Fatal("a model outside the package was accepted by the quote")
	}
	// The storyboard UI stores the chosen image model on the project. Some
	// entry points (shot-image regeneration, web clients) omit it from the job
	// input; the quote must still use the project model instead of Doubao.
	defaulted := *project
	defaulted.ImageModel = "new-image"
	quote, err = h.quoteProject(user, &defaulted, map[string]any{
		"kind": "image", "revision": float64(1), "assetId": "image-model-asset",
	})
	if err != nil {
		t.Fatalf("quote without an explicit model ignored the project image model: %v", err)
	}
	items, _ = quote["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("unexpected defaulted quote: %+v", quote)
	}
	item, _ = items[0].(map[string]any)
	if strOfMap(item["model"]) != "new-image" {
		t.Fatalf("quote fell back to the global image model: %+v", item)
	}
}

func TestProjectImageModelDefaultsOnlyForImageJobs(t *testing.T) {
	if got := projectImageModelForJob("shot-image", map[string]any{}, "gpt-image-2.6"); got != "gpt-image-2.6" {
		t.Fatalf("shot-image did not inherit the project image model: %q", got)
	}
	if got := projectImageModelForJob("image", map[string]any{"model": "chosen"}, "gpt-image-2.6"); got != "" {
		t.Fatalf("an explicit model must win: %q", got)
	}
	if got := projectImageModelForJob("video", map[string]any{}, "gpt-image-2.6"); got != "" {
		t.Fatalf("video jobs must not inherit an image model: %q", got)
	}
	if got := projectImageModelForJob("batch", map[string]any{"model": "chosen"}, "gpt-image-2.6"); got != "" {
		t.Fatalf("an explicit batch model must win: %q", got)
	}
}

func TestConfigExposesPackageModelsWithoutPriceRows(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	user := &model.User{ID: "config-model-user", Username: "config-model-user"}
	if err := gdb.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	base := &provider.Config{
		Mode: "live", TextBase: "https://example.test/v1", TextKey: "fixture",
		TextModel: "default-text", ImageModel: "default-image",
		SpeechModel: "default-speech", VideoModel: "doubao-seedance-2-5-flash-261115",
		VideoModels: []string{"doubao-seedance-2-5-flash-261115"},
	}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, enabled: true, rt: provider.NewRuntime(base)}
	h.pricing.Store(&pricingSettings{data: map[string]any{"version": "fixture", "rules": []any{
		map[string]any{"kind": "image", "model": "default-image", "creditsPerCall": 50, "workspace": ""},
	}}})
	ent := billing.Entitlements{
		Models: billing.EntitlementModels{
			Text: []string{"new-text"}, Image: []string{"new-image"},
			Speech: []string{"new-speech"}, Video: []string{"doubao-seedance-2-5-flash-261115"},
		},
		Features: billing.EntitlementFeatures{Canvas: true, MaxResolution: "480p"},
	}
	if err := h.Transaction(func(tx *sql.Tx) error {
		policy := h.store.Policy(tx)
		policy["freeEntitlements"] = billing.EntitlementsMap(ent)
		_, err := h.store.SetPolicy(tx, user.ID, policy)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ws := NewWorkspaceHandler(provider.NewRuntime(base), gdb, "")
	ws.SetBilling(h)
	cfg := ws.buildConfig(context.Background(), user.ID)
	stringsOf := func(key string) []string {
		raw, _ := cfg[key].([]string)
		return raw
	}
	if !slices.Equal(stringsOf("textModels"), []string{"new-text"}) ||
		!slices.Equal(stringsOf("imageModels"), []string{"new-image"}) ||
		!slices.Equal(stringsOf("canvasImageModels"), []string{"new-image"}) ||
		!slices.Equal(stringsOf("canvasSpeechModels"), []string{"new-speech"}) {
		t.Fatalf("config hid package models without price rows: %+v", cfg)
	}
	if !slices.Contains(stringsOf("videoModels"), "doubao-seedance-2-5-flash-261115") {
		t.Fatalf("config hid the package video model: %+v", cfg["videoModels"])
	}
	options, _ := cfg["videoOptionsByWorkspace"].(gin.H)
	story, _ := options["story"].(map[string][]string)
	if !slices.Equal(story["doubao-seedance-2-5-flash-261115"], []string{"480p"}) {
		t.Fatalf("video resolutions were not exposed or capped: %+v", options)
	}
}

func TestAdminCatalogAndPlanModelLists(t *testing.T) {
	gin.SetMode(gin.TestMode)
	gdb, db := bonnieTestDatabase(t)
	user := &model.User{ID: "catalog-admin", Username: "catalog-admin"}
	if err := gdb.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.SystemAdmin{UserID: user.ID}).Error; err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer catalog-test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"fixture-text"},{"id":"gpt-image-2.6-cdn","supported_endpoint_types":["image-generation"]},{"id":"minimax-speech-fixture"},{"id":"cdance2.0-fast-0807","resolutions":["480p"]}]}`)
	}))
	defer upstream.Close()
	base := upstream.URL + "/v1"
	cfg := &provider.Config{TextBase: base, TextKey: "catalog-test-key", TextModel: "fixture-text",
		ImageBase: base, ImageKey: "catalog-test-key", ImageModel: "gpt-image-2.6-cdn",
		SpeechBase: base, SpeechKey: "catalog-test-key", SpeechModel: "minimax-speech-fixture",
		VideoBase: base, VideoKey: "catalog-test-key", VideoModel: "cdance2.0-fast-0807"}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, rt: provider.NewRuntime(cfg)}
	app := gin.New()
	app.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", user) })
	app.POST("/catalog", h.AdminProviderCatalog)
	app.POST("/plans", h.AdminSaveBenefits)
	app.GET("/plans", h.AdminEntitlements)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		return response
	}
	res := request(http.MethodPost, "/catalog", `{"kind":"video"}`)
	var catalog struct{ Models []providerModelChoice }
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &catalog) != nil || len(catalog.Models) != 1 ||
		!slices.Equal(catalog.Models[0].Resolutions, []string{"480p"}) || strings.Contains(res.Body.String(), "catalog-test-key") {
		t.Fatalf("unexpected provider catalog: %s", res.Body)
	}
	if err := h.Transaction(func(tx *sql.Tx) error {
		_, err := h.store.SaveProduct(tx, user.ID, map[string]any{
			"id": "fixture-plan", "name": "套餐测试", "kind": "membership", "tier": 1, "membershipDays": 30,
			"amountFen": 100, "creditValidityDays": 30, "refundPolicy": "测试退款说明",
			"published": true, "entitlements": map[string]any{"models": map[string]any{"text": "legacy-text"}},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	res = request(http.MethodPost, "/plans", `{"groups":[{"key":"membership:1","items":["套餐权益"],"pricing":[{"id":"fixture-plan","amountFen":250,"credits":10}],"entitlements":{"models":{"text":["a","b"],"image":["c","d"],"video":["e","f"],"speech":["g","h"]}}}],"free":{"models":{"text":"legacy-text"}}}`)
	if res.Code != http.StatusOK {
		t.Fatalf("saving active plan model lists failed: %s", res.Body)
	}
	res = request(http.MethodGet, "/plans", "")
	var saved struct {
		Groups []struct {
			Key          string
			Entitlements map[string]any
			Details      []struct{ AmountFen int }
		}
		Free map[string]any
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &saved) != nil {
		t.Fatalf("reading back plan failed: %s", res.Body)
	}
	for _, group := range saved.Groups {
		if group.Key != "membership:1" {
			continue
		}
		ent := billing.ParseEntitlements(group.Entitlements)
		if len(ent.Models.Text) == 2 && len(ent.Models.Image) == 2 && len(ent.Models.Video) == 2 && len(ent.Models.Speech) == 2 &&
			len(group.Details) == 1 && group.Details[0].AmountFen == 250 && slices.Equal(billing.ParseEntitlements(saved.Free).Models.Text, []string{"legacy-text"}) {
			return
		}
	}
	t.Fatalf("saved model lists or legacy format were lost: %s", res.Body)
}
