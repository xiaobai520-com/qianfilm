package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestProviderSettingsSaveAndReloadMySQL(t *testing.T) {
	dsn := os.Getenv("QIANFILM_PROVIDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set QIANFILM_PROVIDER_TEST_MYSQL_DSN to test with temporary MySQL tables")
	}
	t.Setenv("TEXT_MODEL", "env-text-model")
	t.Setenv("IMAGE_MODEL", "env-image-model")
	t.Setenv("VIDEO_MODEL", "cdance2.0-fast-0807")
	t.Setenv("GENERATION_MODE", "live")
	const (
		overrideModel = "cdance2.5-0807"
		defaultModel  = "cdance2.0-fast-0807"
		endpointKey   = "per-model-test-secret"
	)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Connection-scoped tables shadow the real tables; no stored account or settings are changed.
	db.SetMaxOpenConns(1)
	for _, query := range []string{
		`CREATE TEMPORARY TABLE provider_settings (slot TINYINT PRIMARY KEY, data TEXT NOT NULL, revision INT NOT NULL, updated_by VARCHAR(64), updated_at VARCHAR(40))`,
		`CREATE TEMPORARY TABLE system_admins (user_id VARCHAR(64) PRIMARY KEY)`,
		`INSERT INTO system_admins (user_id) VALUES ('config-test-admin')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	base, err := provider.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.SeedSettings(db, base); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tts-prefix/v1/models" {
			if r.Header.Get("Authorization") != "Bearer saved-speech-key" {
				t.Error("speech catalog did not use the saved key")
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"new-speech-channel","endpoints":["/v1/audio/speech"]},{"id":"custom-route-7"},{"id":"doubao-seed-audio-1-5-261128","type":"video","supported_endpoint_types":["openai"]},{"id":"chat-only","type":"chat"},{"id":"whisper-1"}]}`))
			return
		}
		if r.URL.Path == "/api/v3/models" {
			if r.Header.Get("Authorization") != "Bearer saved-ark-key-do-not-echo" {
				t.Error("native audio catalog did not use its dedicated key")
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		if r.URL.Path == "/model-gateway/contents/generations/tasks" {
			var body map[string]any
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+endpointKey ||
				json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != overrideModel {
				t.Error("video generation did not use the saved model and independent key")
			}
			// Stop after verifying the real submit request, before polling or downloading.
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.URL.Path == "/image/models" || r.URL.Path == "/video/models" {
			want := "Bearer saved-" + strings.Split(r.URL.Path, "/")[1] + "-key"
			if r.Header.Get("Authorization") != want {
				t.Error("media request did not use the saved key")
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer saved-text-key" {
			t.Errorf("text request did not use the saved gateway and key (path=%s, key matched=%t)", r.URL.Path, r.Header.Get("Authorization") == "Bearer saved-text-key")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "saved-text-model" {
			t.Errorf("text request did not use the saved model: %v", body["model"])
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer upstream.Close()
	h := &BillingHandler{db: db, rt: provider.NewRuntime(base)}
	app := gin.New()
	app.Use(apperr.Recovery())
	app.Use(func(c *gin.Context) { c.Set("user", &model.User{ID: "config-test-admin"}) })
	app.GET("/providers", h.AdminProviders)
	app.POST("/providers", h.AdminProvidersSave)
	app.POST("/providers/catalog", h.AdminProviderCatalog)
	request := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/providers", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	endpoint := map[string]any{
		"provider": "seedance", "apiStyle": "native", "base": upstream.URL + "/model-gateway",
		"key": endpointKey, "timeoutSeconds": 123, "pollSeconds": 4,
	}
	wantEndpoint := provider.VideoEndpoint{
		Provider: "seedance", APIStyle: "native", Base: upstream.URL + "/model-gateway",
		Key: endpointKey, TimeoutMs: 123000, PollMs: 4000,
	}
	patch, _ := json.Marshal(map[string]any{"revision": 1, "data": map[string]any{
		"text": map[string]any{"provider": "compatible", "base": upstream.URL + "/v1", "model": "saved-text-model", "key": "saved-text-key"},
		"image": map[string]any{
			"base": upstream.URL + "/image", "model": "saved-image-model", "key": "saved-image-key",
			"timeoutSeconds": 480, "modelTimeouts": map[string]any{"saved-image-model": 75},
		},
		"speech": map[string]any{
			"base": upstream.URL + "/tts-prefix", "key": "saved-speech-key", "model": "new-speech-channel", "voices": []string{"external-test-voice"},
			"voiceNames":    map[string]string{"external-test-voice": "测试音色"},
			"seedAudioBase": upstream.URL + "/api/v3", "seedAudioKey": "saved-ark-key-do-not-echo",
		},
		"video": map[string]any{
			"provider": "seedance", "apiStyle": "yuanjet", "base": upstream.URL + "/video", "model": overrideModel, "key": "saved-video-key",
			"models": []string{overrideModel, defaultModel}, "resolution": "720p",
			"endpoints": map[string]any{overrideModel: endpoint},
		},
	}})
	assertMaskedEndpoint := func(res *httptest.ResponseRecorder) {
		t.Helper()
		var body struct {
			View      struct{ Data provider.SettingsData }
			Overrides provider.SettingsData
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &body) != nil || strings.Contains(res.Body.String(), endpointKey) {
			t.Fatalf("expected masked database response, status=%d", res.Code)
		}
		wantMasked := wantEndpoint
		wantMasked.Key = provider.MaskKey(endpointKey)
		for _, settings := range []provider.SettingsData{body.View.Data, body.Overrides} {
			video, _ := settings["video"].(map[string]any)
			if got := provider.NormalizeVideoEndpoints(video["endpoints"])[overrideModel]; !reflect.DeepEqual(got, wantMasked) {
				t.Fatal("saved endpoint fields were missing or the key was not masked")
			}
		}
	}
	res := request(http.MethodPost, string(patch))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"source":"database"`) || strings.Contains(res.Body.String(), "saved-text-key") {
		t.Fatalf("invalid persistence response: status=%d", res.Code)
	}
	assertMaskedEndpoint(res)
	stored, revision, err := provider.LoadSettings(context.Background(), db)
	if err != nil || revision != 2 {
		t.Fatalf("MySQL did not store revision 2: %d %v", revision, err)
	}
	storedVideo := stored["video"].(map[string]any)
	if got := provider.NormalizeVideoEndpoints(storedVideo["endpoints"])[overrideModel]; !reflect.DeepEqual(got, wantEndpoint) {
		t.Fatal("MySQL did not store every field of the model endpoint")
	}
	// Simulate reload on a process still holding the env-only config.
	h.rt = provider.NewRuntime(base)
	res = request(http.MethodGet, "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"revision":2`) {
		t.Fatalf("refresh unexpectedly returned another revision: status=%d", res.Code)
	}
	assertMaskedEndpoint(res)
	effective := h.rt.Get()
	defaultImage := *effective
	defaultImage.ImageModel = "another-image-model"
	if effective.ImageRequestTimeout() != 75*time.Second || defaultImage.ImageRequestTimeout() != 480*time.Second {
		t.Fatal("image timeout did not survive database reload or apply by model")
	}
	if !slices.Contains(effective.SpeechVoices, "external-test-voice") {
		t.Fatal("manually configured voice did not survive database reload")
	}
	if effective.SpeechVoiceLabels()["external-test-voice"] != "测试音色" || !strings.Contains(res.Body.String(), "测试音色") {
		t.Fatal("Chinese voice label did not survive database reload or reach the admin view")
	}
	if effective.SeedAudioBase != upstream.URL+"/api/v3" || effective.SeedAudioKey != "saved-ark-key-do-not-echo" || strings.Contains(res.Body.String(), effective.SeedAudioKey) {
		t.Fatal("Seed-Audio configuration did not survive DB reload or exposed its key")
	}
	catalogRequest := httptest.NewRequest(http.MethodPost, "/providers/catalog", strings.NewReader(`{"kind":"speech"}`))
	catalogRequest.Header.Set("Content-Type", "application/json")
	catalogResponse := httptest.NewRecorder()
	app.ServeHTTP(catalogResponse, catalogRequest)
	var catalog struct{ Models []providerModelChoice }
	if catalogResponse.Code != http.StatusOK || json.Unmarshal(catalogResponse.Body.Bytes(), &catalog) != nil || len(catalog.Models) != 3 ||
		catalog.Models[0].ID != "custom-route-7" || !catalog.Models[0].Unverified ||
		catalog.Models[1].ID != provider.SeedAudioModelID || !catalog.Models[1].Unverified ||
		catalog.Models[2].ID != "new-speech-channel" || catalog.Models[2].Unverified {
		t.Fatalf("speech catalog failed to retain unclassified or explicitly advertised models: %s", catalogResponse.Body.String())
	}
	if effective.ImageModel != "saved-image-model" || effective.ImageBase != upstream.URL+"/image" ||
		effective.VideoModel != "cdance2.5-0807" || effective.VideoBase != upstream.URL+"/video" {
		t.Fatal("image or video settings fell back to the env config")
	}
	if service := effective.ForVideoModel(overrideModel); service.VideoProvider != wantEndpoint.Provider || service.VideoAPIStyle != wantEndpoint.APIStyle ||
		service.VideoBase != wantEndpoint.Base || service.VideoKey != endpointKey || service.VideoTimeout != wantEndpoint.TimeoutMs || service.VideoPollMs != wantEndpoint.PollMs {
		t.Fatal("runtime did not apply the reloaded model endpoint")
	}
	if effective.ForVideoModel(defaultModel) != effective {
		t.Fatal("another model should still use the global video service")
	}
	_, err = provider.GenerateVideo(context.Background(), upstream.Client(), effective, "", t.TempDir(), nil, map[string]any{
		"duration": 5, "videoPrompt": "A test shot", "generation": map[string]any{"model": overrideModel, "resolution": "720p"},
	})
	if err == nil || !strings.Contains(err.Error(), "视频服务未返回任务编号") {
		t.Fatalf("generation did not reach the model's native submit endpoint: %v", err)
	}
	if _, err := provider.TestText(context.Background(), upstream.Client(), effective); err != nil {
		t.Fatal(err)
	}
	for _, service := range []struct{ base, key string }{{effective.ImageBase, effective.ImageKey}, {effective.VideoBase, effective.VideoKey}} {
		if _, err := provider.FetchUpstreamModels(context.Background(), upstream.Client(), service.base, service.key); err != nil {
			t.Fatal(err)
		}
	}
	if res := request(http.MethodPost, string(patch)); res.Code != http.StatusConflict {
		t.Fatalf("stale save was not rejected: status=%d", res.Code)
	}
	if _, err := provider.SaveSettings(context.Background(), db, "test", stored, 1); err == nil {
		t.Fatal("database-level stale save was not rejected")
	}
	updateVideo := func(revision int, video map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"revision": revision, "data": map[string]any{"video": video}})
		res := request(http.MethodPost, string(body))
		if res.Code != http.StatusOK {
			t.Fatalf("video update at revision %d failed: status=%d", revision, res.Code)
		}
		return res
	}
	endpoint["key"] = provider.MaskKey(endpointKey)
	endpoint["pollSeconds"] = 7
	wantEndpoint.PollMs = 7000
	assertMaskedEndpoint(updateVideo(2, map[string]any{"endpoints": map[string]any{overrideModel: endpoint}}))
	delete(endpoint, "key")
	assertMaskedEndpoint(updateVideo(3, map[string]any{"endpoints": map[string]any{overrideModel: endpoint}}))
	assertMaskedEndpoint(updateVideo(4, map[string]any{"timeoutSeconds": 300}))
	endpoint["key"] = ""
	updateVideo(5, map[string]any{"endpoints": map[string]any{overrideModel: endpoint}})
	if cfg := h.rt.Get().ForVideoModel(overrideModel); cfg.VideoKey != "saved-video-key" || cfg.VideoBase != wantEndpoint.Base {
		t.Fatal("clearing the independent key should inherit the global key and keep the independent address")
	}
	updateVideo(6, map[string]any{"endpoints": map[string]any{}})
	if cfg := h.rt.Get(); cfg.ForVideoModel(overrideModel) != cfg {
		t.Fatal("removing the model endpoint should restore the global service")
	}
	const beatKey = "fixture-beatapi-private-key"
	response := request(http.MethodPost, `{"revision":7,"data":{"beatapi":{"key":"`+beatKey+`"}}}`)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), beatKey) || !strings.Contains(response.Body.String(), `"beatapi":{"keySet":true}`) {
		t.Fatalf("BeatAPI settings save did not confirm storage without disclosing the key: %d", response.Code)
	}
	active := h.rt.Get()
	if active.BeatAPIKey != beatKey || active.TextBase != effective.TextBase || active.ImageBase != effective.ImageBase || active.VideoModel != effective.VideoModel {
		t.Fatal("saving the shared key changed an existing model route")
	}
	response = updateVideo(8, map[string]any{
		"models":    []string{active.VideoModel, "seedance-2.6"},
		"endpoints": map[string]any{"seedance-2.6": map[string]any{"provider": provider.BeatAPIProvider}},
	})
	if strings.Contains(response.Body.String(), beatKey) {
		t.Fatal("an unrelated save returned the BeatAPI key")
	}
	active = h.rt.Get()
	if active.BeatAPIKey != beatKey || active.ForVideoModel("seedance-2.6").VideoProvider != provider.BeatAPIProvider ||
		active.ForVideoModel(active.VideoModel).VideoProvider == provider.BeatAPIProvider || active.ValidateVideoSelection("seedance-2.6", "720p") != nil {
		t.Fatal("the BeatAPI model did not retain its own service alongside the existing default")
	}

	// A model absent from the old hard-coded list must retain its official
	// capabilities after the admin save reads the settings back from MySQL.
	const grok = "grok-imagine-video-1.5"
	oldClient := provider.HTTPClient
	provider.HTTPClient = &http.Client{Transport: miniPhoneTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != provider.BeatAPIMediaBase+"/media/models?media_type=video" || req.Header.Get("Authorization") != "" {
			t.Fatalf("wrong BeatAPI catalog request: %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"data":[{"id":"grok-imagine-video-1.5","media_type":"video","input_modes":["text","image","reference"],"input_schema":{"required":["model","prompt"],"properties":{"duration":{"minimum":1,"maximum":15},"images":{"maxItems":1},"reference_images":{"maxItems":7},"resolution":{"enum":["480p","720p","1080p"]}}}}]}}`))}, nil
	})}
	t.Cleanup(func() { provider.HTTPClient = oldClient })
	updateVideo(9, map[string]any{
		"models": []string{active.VideoModel, "seedance-2.6", grok},
		"endpoints": map[string]any{
			"seedance-2.6": map[string]any{"provider": provider.BeatAPIProvider},
			grok:           map[string]any{"provider": provider.BeatAPIProvider},
		},
	})
	active = h.rt.Get()
	caps := active.VideoModelCapability(grok)
	if active.ValidateVideoSelection(grok, "1080p") != nil || caps.MaxImages != 7 || caps.MinDuration != 1 ||
		caps.FirstFrame == nil || !*caps.FirstFrame || caps.LastFrame == nil || *caps.LastFrame {
		t.Fatalf("BeatAPI video settings lost their catalog capabilities: %+v", caps)
	}

	const magi, sandKey = "magi-2", "fixture-sand-api-key"
	response = updateVideo(10, map[string]any{
		"models": []string{overrideModel, magi, "seedance-2.6", grok},
		"platforms": map[string]any{
			"yuanjet": map[string]any{"base": upstream.URL + "/video", "key": "saved-video-key"},
			"sand":    map[string]any{"base": upstream.URL + "/sand", "key": sandKey},
			"beatapi": map[string]any{},
		},
		"endpoints": map[string]any{
			overrideModel:  map[string]any{"platform": "yuanjet"},
			magi:           map[string]any{"platform": "sand"},
			"seedance-2.6": map[string]any{"platform": "beatapi"},
			grok:           map[string]any{"platform": "beatapi"},
		},
	})
	if strings.Contains(response.Body.String(), sandKey) || strings.Contains(response.Body.String(), beatKey) {
		t.Fatal("a platform save exposed its credentials")
	}
	active = h.rt.Get()
	if !active.VideoModelEnabled(magi) || active.ForVideoModel(magi).VideoKey != sandKey || active.ForVideoModel(magi).VideoBase != upstream.URL+"/sand" ||
		active.VideoPlatformFor(overrideModel) != "yuanjet" || active.VideoPlatformFor("seedance-2.6") != "beatapi" {
		t.Fatal("the three platform bindings did not become active after saving")
	}
	updateVideo(11, map[string]any{"platforms": map[string]any{"sand": map[string]any{"enabled": false}}})
	h.rt = provider.NewRuntime(base)
	response = request(http.MethodGet, "")
	active = h.rt.Get()
	if response.Code != http.StatusOK || active.VideoModelEnabled(magi) || !active.VideoModelEnabled(overrideModel) || !active.VideoModelEnabled("seedance-2.6") ||
		active.ForVideoModel(magi).VideoKey != sandKey || strings.Contains(response.Body.String(), sandKey) {
		t.Fatal("a platform switch did not survive reload or affected a different platform")
	}

	models := map[string]string{"text": "saved-text-model", "image": "saved-image-model", "speech": "new-speech-channel"}
	sections := map[string]any{}
	for kind, id := range models {
		sections[kind] = map[string]any{
			"platforms": map[string]any{"yuanjet": map[string]any{"base": upstream.URL + "/" + kind + "-platform", "key": "fixture-" + kind + "-platform-key"}},
			"bindings":  map[string]any{id: "yuanjet"},
		}
	}
	patch, _ = json.Marshal(map[string]any{"revision": 12, "data": sections})
	response = request(http.MethodPost, string(patch))
	if response.Code != http.StatusOK {
		t.Fatalf("could not save the three capabilities: %d", response.Code)
	}
	for kind := range models {
		if strings.Contains(response.Body.String(), "fixture-"+kind+"-platform-key") {
			t.Fatalf("the %s platform key was not masked", kind)
		}
	}
	response = request(http.MethodPost, `{"revision":13,"data":{"image":{"platforms":{"yuanjet":{"enabled":false}}}}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("could not disable only the image platform: %d", response.Code)
	}
	h.rt = provider.NewRuntime(base)
	response = request(http.MethodGet, "")
	if response.Code != http.StatusOK {
		t.Fatalf("could not reload platform settings: %d", response.Code)
	}
	active = h.rt.Get()
	for kind, model := range models {
		base, key, ok := active.PlatformConnection(kind, "yuanjet")
		if !ok || base != upstream.URL+"/"+kind+"-platform" || key != "fixture-"+kind+"-platform-key" ||
			active.ModelPlatformFor(kind, model) != "yuanjet" || active.ModelPlatformAvailable(kind, model) != (kind != "image") {
			t.Fatalf("the %s binding or independent switch was not stored", kind)
		}
	}
	if active.VideoModelEnabled(magi) {
		t.Fatal("the image switch changed the video platform settings")
	}
}
