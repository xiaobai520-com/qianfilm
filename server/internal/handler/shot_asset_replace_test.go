package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

func TestBulkShotAssetReplacementAndUndo(t *testing.T) {
	db, _ := bonnieTestDatabase(t)
	if err := db.AutoMigrate(&model.Revision{}); err != nil {
		t.Fatal(err)
	}
	var fixture domain.Project
	if err := json.Unmarshal([]byte(`{
		"id":"project","ratio":"16:9","assets":[
			{"id":"old-actor","kind":"character","name":"阿乐","image":"/media/old-actor.jpg"},
			{"id":"new-actor","kind":"character","name":"小周","image":"/media/new-actor.jpg"},
			{"id":"another","kind":"character","name":"阿乐妈","image":"/media/another.jpg"},
			{"id":"old-scene","kind":"scene","name":"老咖啡馆","image":"/media/old-scene.jpg","sceneViews":{"9":{"url":"/media/old-grid.jpg"}}},
			{"id":"new-scene","kind":"scene","name":"工作室","image":"/media/new-scene.jpg"},
			{"id":"old-prop","kind":"prop","name":"铜咖啡杯","image":"/media/old-prop.jpg"},
			{"id":"new-prop","kind":"prop","name":"玻璃杯","image":"/media/new-prop.jpg"}
		],"episodes":[{
			"id":"episode","assetIds":["old-actor","another","old-scene","old-prop"],"removedAssetIds":["new-scene"],
			"assetsConfirmed":true,"videoSegments":[["a","b"],["c"],["d"]],"shots":[
				{"id":"a","duration":4,"description":"阿乐在老咖啡馆拿起铜咖啡杯，阿乐妈看着他。","dialogue":"阿乐：放这里。","video":"/media/kept.mp4","image":"/media/kept.jpg","generation":{"mode":"frames"},
				 "assetIds":["old-actor","old-prop"],"referenceAssetIds":["old-scene","old-actor","another","old-prop"],"appearanceSelections":{"old-actor":"coat"},
				 "sceneViews":["/media/old-grid.jpg"],"sceneCell":{"assetId":"old-scene","gridUrl":"/media/old-grid.jpg","url":"/media/old-crop.jpg"},
				 "staging":{"entries":[{"assetId":"old-actor","start":1,"end":4,"cameraX":20,"cameraY":70,"cameraPath":[{"x":20,"y":70,"time":1},{"x":25,"y":70,"time":4}]}],"speech":[{"speakerId":"old-actor","speaker":"阿乐","text":"放这里。","start":1,"end":2}]},
				 "dubbing":{"lines":[{"speakerId":"old-actor","text":"放这里。"}]},"direction":{"promptOverride":"子镜头1，片段内0–4秒，景别与运镜：中景。\n画面：阿乐在老咖啡馆拿起铜咖啡杯。\n子镜头2，片段内4–8秒，景别与运镜：近景。\n画面：阿乐喝咖啡。"}},
				{"id":"b","duration":4,"description":"阿乐喝咖啡。","assetIds":["old-scene"],"assetAssociations":{"ids":["old-actor","old-scene"],"text":"旧快照"}},
				{"id":"c","duration":4,"description":"阿乐在老咖啡馆。","assetIds":["old-actor","old-scene"]},
				{"id":"d","duration":4,"description":"阿乐妈在老咖啡馆喝咖啡。","assetIds":["another","old-scene","old-prop"]}
			]
		},{"id":"other-episode","shots":[{"id":"other","assetIds":["old-actor"]}]}]
	}`), &fixture); err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(db)
	if err := projects.Create(&fixture, "owner"); err != nil {
		t.Fatal(err)
	}
	h := NewShotHandler(projects, t.TempDir(), "")
	routes := gin.New()
	routes.Use(apperr.Recovery())
	routes.Use(func(c *gin.Context) { c.Set("userID", "owner") })
	const base = "/projects/:id/episodes/:eid/"
	routes.GET(base+"shot-asset-usage", h.ShotAssetUsage)
	routes.POST(base+"shot-asset-replacement", h.ReplaceShotAssets)
	routes.POST(base+"shot-asset-replacement/undo", h.UndoShotAssetReplacement)
	const path = "/projects/project/episodes/episode/"
	call := func(method, endpoint string, body any, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path+endpoint, bytes.NewReader(mustMarshal(body)))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		routes.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: expected %d, got %d: %s", method, endpoint, want, res.Code, res.Body.String())
		}
		return res.Body.Bytes()
	}
	const replace = "shot-asset-replacement"
	const undo = replace + "/undo"
	assertShot := func(project *domain.Project, index int, id string) {
		t.Helper()
		if refs := project.Episodes[0].Shots[index].ResolvedAssetIDs(); !slices.Contains(refs, id) {
			t.Fatalf("shot %d missing %s in %v", index, id, refs)
		}
	}
	load := func() *domain.Project {
		t.Helper()
		p, err := projects.GetOwned(fixture.ID, "owner")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	var usage struct {
		Usage map[string][]shotAssetSegmentUse
	}
	if err := json.Unmarshal(call(http.MethodGet, "shot-asset-usage", nil, 200), &usage); err != nil {
		t.Fatal(err)
	}
	if groups := usage.Usage["old-actor"]; len(groups) != 2 || groups[0].ID != "a" || groups[0].ShotCount != 2 {
		t.Fatalf("incorrect replacement scope: %+v", groups)
	}
	call(http.MethodPost, replace, shotAssetReplaceRequest{1, "old-actor", "new-prop", []string{"a"}}, 400)
	call(http.MethodPost, replace, shotAssetReplaceRequest{1, "old-actor", "new-actor", []string{"a", "d"}}, 409)
	assertShot(load(), 0, "old-actor")
	call(http.MethodPost, replace, shotAssetReplaceRequest{1, "old-actor", "new-actor", []string{"a", "c"}}, 200)
	applied := load()
	for _, index := range []int{0, 1, 2} {
		assertShot(applied, index, "new-actor")
	}
	if !slices.Contains(applied.Episodes[1].Shots[0].ResolvedAssetIDs(), "old-actor") {
		t.Fatal("another episode was modified")
	}
	shot := applied.Episodes[0].Shots[0]
	if shot.Staging.Entries[0].AssetID != "new-actor" || len(shot.Staging.Entries[0].CameraPath) != 2 ||
		shot.Staging.Speech[0].SpeakerID != "new-actor" || shot.Video != "/media/kept.mp4" || shot.Generation["mode"] != "reference" ||
		!strings.Contains(shot.Description, "阿乐妈") || strings.Contains(shot.Description, "小周妈") {
		t.Fatalf("wrong actor replacement: %+v", shot)
	}
	call(http.MethodPost, replace, shotAssetReplaceRequest{2, "old-scene", "new-scene", []string{"a", "c"}}, 200)
	applied = load()
	shot = applied.Episodes[0].Shots[0]
	if shot.SceneCell != nil || len(shot.SceneViews) != 0 || len(shot.Staging.Entries[0].CameraPath) != 0 || !applied.Episodes[0].AssetsConfirmed {
		t.Fatalf("old scene still anchors the replacement: %+v", shot)
	}
	if prompt := shot.Direction[provider.PromptOverrideKey].(string); !strings.Contains(prompt, "小周在工作室拿起铜咖啡杯") || strings.Contains(prompt, "老咖啡馆") {
		t.Fatalf("the saved prompt still describes the replaced assets: %s", prompt)
	}
	for _, index := range []int{0, 1, 2} {
		assertShot(applied, index, "new-scene")
	}
	assertShot(applied, 3, "old-scene")
	call(http.MethodPost, replace, shotAssetReplaceRequest{3, "old-prop", "new-prop", []string{"a", "d"}}, 200)
	if _, err := projects.UpdateOwned(fixture.ID, "owner", 4, func(p *domain.Project) error {
		p.Episodes[0].Shots[0].Video = "/media/newer.mp4"
		p.Episodes[0].Shots[0].Generation["resolution"] = "1080p"
		p.Episodes[0].Shots[0].Staging.Lighting = "新灯光"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, undo, map[string]int{"revision": 5, "replacementRevision": 3}, 409)
	for i, version := range []int{4, 3, 2} {
		call(http.MethodPost, undo, map[string]int{"revision": 5 + i, "replacementRevision": version}, 200)
	}
	restored := load()
	episode := restored.Episodes[0]
	shot = episode.Shots[0]
	if episode.LastAssetReplacement != nil || !slices.Equal(episode.AssetIDs, fixture.Episodes[0].AssetIDs) ||
		!slices.Equal(episode.RemovedAssetIDs, []string{"new-scene"}) || shot.SceneCell == nil || len(shot.Staging.Entries[0].CameraPath) != 2 ||
		shot.Generation["mode"] != "frames" || shot.Generation["resolution"] != "1080p" || shot.Video != "/media/newer.mp4" ||
		shot.Staging.Lighting != "新灯光" ||
		shot.Direction[provider.PromptOverrideKey] != fixture.Episodes[0].Shots[0].Direction[provider.PromptOverrideKey] {
		t.Fatalf("undo lost original or unrelated data: %+v", shot)
	}
	assertShot(restored, 0, "old-actor")
	assertShot(restored, 0, "old-scene")
	assertShot(restored, 3, "old-prop")
}
