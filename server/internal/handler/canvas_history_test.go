package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/recycle"
	"qianfilm/internal/repo"
)

func TestCanvasMediaHistoryDeleteRestore(t *testing.T) {
	db, _ := bonnieTestDatabase(t)
	if err := db.AutoMigrate(&model.Revision{}, &model.RecycleItem{}); err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(db)
	project := &domain.Project{ID: "canvas", Title: "Fixture", CreationMode: "canvas"}
	if err := projects.Create(project, "owner"); err != nil {
		t.Fatal(err)
	}
	projectHandler := NewProjectHandler(projects)
	recycleHandler := NewRecycleHandler(db, projects)
	routes := gin.New()
	routes.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("userID", c.GetHeader("Fixture-User")) })
	routes.PATCH("/projects/:id", projectHandler.Update)
	routes.GET("/recycle", recycleHandler.List)
	routes.POST("/recycle/:id/restore", recycleHandler.Restore)
	routes.DELETE("/recycle", recycleHandler.Clear)

	call := func(method, path, owner string, body any, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(method, path, bytes.NewReader(raw))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Fixture-User", owner)
		result := httptest.NewRecorder()
		routes.ServeHTTP(result, request)
		if result.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, result.Code, status, result.Body)
		}
		return result.Body.Bytes()
	}
	save := func(revision int64, board domain.Canvas, status int) domain.Project {
		t.Helper()
		response := call(http.MethodPatch, "/projects/canvas", "owner", map[string]any{"revision": revision, "canvas": board}, status)
		var saved domain.Project
		if status == http.StatusOK && json.Unmarshal(response, &saved) != nil {
			t.Fatalf("invalid project response: %s", response)
		}
		return saved
	}
	type historyEntry struct{ ID, Kind, MediaURL string }
	list := func(path string) ([]historyEntry, int) {
		t.Helper()
		var result struct {
			Items []historyEntry
			Total int
		}
		if err := json.Unmarshal(call(http.MethodGet, path, "owner", nil, 200), &result); err != nil {
			t.Fatal(err)
		}
		return result.Items, result.Total
	}
	const imageURL = "/media/0123456789abcdef0123456789abcdef.png"
	const videoURL = "/media/0123456789abcdef0123456789abcdef.mp4"
	if err := db.Create(&[]model.MediaOwnership{
		{Name: "0123456789abcdef0123456789abcdef.png", UserID: "owner"},
		{Name: "0123456789abcdef0123456789abcdef.mp4", UserID: "owner"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	image := domain.CanvasNode{ID: "image", Kind: "image", Title: "Still", X: 20, Y: 25,
		GroupID: "group", Data: map[string]any{"imageUrl": imageURL, "prompt": "keep"}}
	video := domain.CanvasNode{ID: "video", Kind: "video", Title: "Clip", X: 80, Y: 90,
		Data: map[string]any{"videoUrl": videoURL}}
	note := domain.CanvasNode{ID: "note", Kind: "text", Title: "Keep"}
	edge := domain.CanvasEdge{ID: "link", From: image.ID, To: video.ID, FromPort: "out-image", ToPort: "in-in"}
	full := domain.Canvas{Nodes: []domain.CanvasNode{{ID: "group", Kind: "group"}, image, video, note}, Edges: []domain.CanvasEdge{edge}}
	initial := save(1, full, 200)
	const historyPath = "/recycle?scope=canvas&projectId=canvas"
	if _, total := list(historyPath); total != 0 {
		t.Fatal("adding media created a deletion record")
	}
	trimmed := domain.Canvas{Nodes: []domain.CanvasNode{note}, Edges: []domain.CanvasEdge{}}
	save(1, trimmed, 409)
	if _, total := list(historyPath); total != 0 {
		t.Fatal("a stale write created a deletion record")
	}
	withoutImage := domain.Canvas{Nodes: []domain.CanvasNode{video, note}, Edges: []domain.CanvasEdge{}}
	imageDeleted := save(initial.Revision, withoutImage, 200)
	deleted := save(imageDeleted.Revision, trimmed, 200)
	entries, total := list(historyPath)
	if total != 2 || len(entries) != 2 {
		t.Fatalf("want two deleted media entries, got total=%d items=%+v", total, entries)
	}
	if page, total := list(historyPath + "&limit=1&offset=1"); total != 2 || len(page) != 1 || page[0].ID != entries[1].ID {
		t.Fatalf("history pagination changed the result: total=%d items=%+v", total, page)
	}
	byKind := make(map[string]historyEntry)
	for _, item := range entries {
		byKind[item.Kind] = item
	}
	imageEntry, videoEntry := byKind[recycle.CanvasImage], byKind[recycle.CanvasVideo]
	if imageEntry.MediaURL != imageURL || videoEntry.MediaURL != videoURL {
		t.Fatalf("wrong history previews: %+v", entries)
	}
	if _, total := list("/recycle"); total != 0 {
		t.Fatal("canvas media appeared in the shot recycle bin")
	}
	call(http.MethodDelete, "/recycle", "owner", nil, 200)
	body := map[string]any{"projectId": "canvas", "revision": deleted.Revision}
	imageRestore := "/recycle/" + imageEntry.ID + "/restore"
	call(http.MethodPost, imageRestore, "other", body, 404)
	call(http.MethodPost, imageRestore, "owner", map[string]any{"projectId": "other", "revision": deleted.Revision}, 409)
	call(http.MethodPost, imageRestore, "owner", map[string]any{"projectId": "canvas", "revision": initial.Revision}, 409)

	restore := func(path string, revision int64) domain.Project {
		t.Helper()
		var result struct {
			Project  domain.Project
			Restored int
		}
		if err := json.Unmarshal(call(http.MethodPost, path, "owner", map[string]any{"projectId": "canvas", "revision": revision}, 200), &result); err != nil || result.Restored != 1 {
			t.Fatalf("restore failed: %+v, %v", result, err)
		}
		return result.Project
	}
	first := restore(imageRestore, deleted.Revision)
	if len(first.Canvas.Nodes) != 2 || len(first.Canvas.Edges) != 0 || first.Canvas.Nodes[1].GroupID != "" || first.Canvas.Nodes[1].Data["prompt"] != "keep" {
		t.Fatalf("image was not restored with its settings and safe group placement: %+v", first.Canvas)
	}
	call(http.MethodPost, imageRestore, "owner", body, 404)
	second := restore("/recycle/"+videoEntry.ID+"/restore", first.Revision)
	if len(second.Canvas.Nodes) != 3 || len(second.Canvas.Edges) != 1 || second.Canvas.Edges[0] != edge {
		t.Fatalf("media nodes or their original link were lost: %+v", second.Canvas)
	}
	if _, total := list(historyPath); total != 0 {
		t.Fatal("restored items remained in history")
	}
	removedAgain := save(second.Revision, trimmed, 200)
	undone := save(removedAgain.Revision, *second.Canvas, 200)
	if _, total := list(historyPath); total != 0 {
		t.Fatal("undo left stale deletion records")
	}
	cleared := *undone.Canvas
	cleared.Nodes[1].Data = map[string]any{"prompt": "updated"}
	withoutOutput := save(undone.Revision, cleared, 200)
	entries, total = list(historyPath)
	if total != 1 || len(entries) != 1 || entries[0].MediaURL != imageURL {
		t.Fatalf("clearing a media output did not create history: %+v", entries)
	}
	outputRestored := restore("/recycle/"+entries[0].ID+"/restore", withoutOutput.Revision)
	if len(outputRestored.Canvas.Nodes) != 3 || outputRestored.Canvas.Nodes[1].Data["imageUrl"] != imageURL || outputRestored.Canvas.Nodes[1].Data["prompt"] != "updated" {
		t.Fatalf("restoring a cleared output replaced node edits: %+v", outputRestored.Canvas.Nodes)
	}
	if err := db.Create(&model.RecycleItem{ID: "expired", OwnerID: "owner", ProjectID: "canvas", Kind: recycle.CanvasImage, ExpiresAt: time.Now().Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, "/recycle/expired/restore", "owner", map[string]any{"projectId": "canvas", "revision": outputRestored.Revision}, 404)
}
