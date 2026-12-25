package handler

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"qianfilm/internal/apperr"
	"qianfilm/internal/db"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
)

func TestCanvasPublicationAndCopyMySQL(t *testing.T) {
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
		`CREATE TEMPORARY TABLE gallery_works (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), owner_name VARCHAR(100), project_id VARCHAR(36), episode_id VARCHAR(36), title VARCHAR(160), description TEXT, script LONGTEXT, assets LONGTEXT, canvas_snapshot LONGTEXT, canvas_node_count INT NOT NULL DEFAULT 0, cover VARCHAR(1024), video VARCHAR(1024), duration DOUBLE, ratio VARCHAR(16), visibility VARCHAR(12), like_count INT, comment_count INT, created_at DATETIME(6), updated_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE gallery_likes (user_id VARCHAR(36), work_id VARCHAR(36))`,
		`CREATE TEMPORARY TABLE follows (follower_id VARCHAR(36), followee_id VARCHAR(36))`,
		`CREATE TEMPORARY TABLE users (id VARCHAR(36) PRIMARY KEY, avatar VARCHAR(1024))`,
		`CREATE TEMPORARY TABLE projects (id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36), title VARCHAR(160), data JSON, version BIGINT, archived BOOL, created_at DATETIME(6), updated_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE revisions (id BIGINT PRIMARY KEY AUTO_INCREMENT, project_id VARCHAR(36), version BIGINT, data JSON, created_at DATETIME(6))`,
		`CREATE TEMPORARY TABLE media_ownership (name VARCHAR(255) PRIMARY KEY, user_id VARCHAR(36), bytes BIGINT)`,
		`CREATE TEMPORARY TABLE canvas_media_grants (user_id VARCHAR(36), name VARCHAR(255), PRIMARY KEY (user_id, name))`,
		`CREATE TEMPORARY TABLE canvas_templates (enabled BOOL, image VARCHAR(1024), cover VARCHAR(1024))`,
		`INSERT INTO users (id) VALUES ('author'), ('reader'), ('other')`,
	} {
		if _, err := sqlDB.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}

	mediaDir := t.TempDir()
	const cover = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
	const reference = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.jpg"
	const otherMedia = "cccccccccccccccccccccccccccccccc.png"
	const video = "dddddddddddddddddddddddddddddddd.mp4"
	const brokenVideo = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee.mp4"
	for _, media := range []model.MediaOwnership{
		{Name: cover, UserID: "author"}, {Name: reference, UserID: "author"}, {Name: otherMedia, UserID: "other"},
		{Name: video, UserID: "author"}, {Name: brokenVideo, UserID: "author"},
	} {
		if err := gdb.Create(&media).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(mediaDir, reference), []byte("reference fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, cover), imageData.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(mediaDir, video)
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=blue:s=32x32:r=4", "-t", "1", "-an", "-c:v", "mpeg4", videoPath).CombinedOutput(); err != nil {
		t.Fatalf("make silent video fixture: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, brokenVideo), []byte("not a video stream"), 0o600); err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(gdb)
	projects.SetCreatePolicy(func(owner, _ string) (int, error) {
		if owner == "reader" {
			return 1, nil
		}
		return 0, nil
	})
	source := domain.Project{
		ID: "author-canvas", Title: "Public canvas", CreationMode: "canvas", Ratio: "9:16", Prompt: "Private project prompt",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Episodes: []domain.Episode{{ID: "author-episode", Title: "Private episode", Script: "Private project script"}},
		Canvas: &domain.Canvas{
			Viewport: &domain.CanvasViewport{X: -28, Y: 40, Zoom: 0.8},
			Nodes: []domain.CanvasNode{
				{ID: "group", Kind: "group", Title: "Group"},
				{ID: "image", Kind: "image", GroupID: "group", X: -100, Title: "Image node", Data: map[string]any{"imageUrl": "/media/" + reference}},
				{ID: "prompt", Kind: "image", X: 560, Title: "Prompt node", Data: map[string]any{
					"prompt": "Published node prompt", "status": "running", "jobId": "author-job",
					"refs": []any{map[string]any{"url": "/media/" + reference, "name": "Reference", "kind": "image"}},
				}},
				{ID: "director", Kind: "tool", Data: map[string]any{"tn": "remote-director3dNode", "directorSceneId": "author-local-scene"},
					Subflow: &domain.CanvasSubflow{Nodes: []domain.CanvasNode{{ID: "note", Kind: "text", Data: map[string]any{"text": "Nested node"}}}}},
			},
			Edges: []domain.CanvasEdge{{ID: "edge", From: "image", To: "prompt", FromPort: "out-image", ToPort: "in-image"}},
		},
	}
	if err := projects.Create(&source, "author"); err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.GalleryWork{ID: "ordinary-video", OwnerID: "author", Title: "Ordinary video", Visibility: "public"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.GalleryWork{ID: "legacy-canvas", OwnerID: "author", Title: "Incomplete canvas", Visibility: "public", Cover: "/media/" + cover, CanvasNodeCount: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.WithdrawIncompleteCanvasPublications(gdb); err != nil {
		t.Fatal(err)
	}

	h := NewGalleryHandler(gdb, projects, t.TempDir(), mediaDir, "", "")
	mediaHandler := &MediaHandler{DB: gdb, MediaDir: mediaDir}
	r := gin.New()
	r.Use(apperr.Recovery(), func(c *gin.Context) {
		if id := c.GetHeader("Test-User"); id != "" {
			c.Set("user", &model.User{ID: id, DisplayName: id})
			c.Set("userID", id)
		}
	})
	r.GET("/media/:name", mediaHandler.Serve)
	r.POST("/projects/:id/publish-canvas", h.PublishCanvas)
	r.POST("/gallery/works/:id/copy-canvas", h.CopyCanvas)
	r.POST("/gallery/works/:id/visibility", h.SetVisibility)
	r.GET("/gallery", h.Feed)
	r.GET("/gallery/lookup", h.Lookup)
	r.GET("/gallery/works/:id", h.Get)
	r.GET("/gallery/works/:id/cover", h.Cover)
	r.GET("/gallery/works/:id/video", h.Video)
	request := func(method, route, user, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, route, strings.NewReader(body))
		req.Header.Set("Test-User", user)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s as %q: got %d, want %d: %s", method, route, user, res.Code, status, res.Body.String())
		}
		return res.Body.String()
	}
	workFrom := func(body string) galleryWorkView {
		t.Helper()
		var result struct{ Work galleryWorkView }
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		return result.Work
	}
	const publish = "/projects/author-canvas/publish-canvas"
	const files = `,"cover":"/media/` + cover + `","video":"/media/` + video + `"}`
	const publishFirst = `{"revision":1` + files
	const publishUpdated = `{"revision":2` + files
	request(http.MethodGet, "/gallery/works/legacy-canvas", "reader", "", 404)
	request(http.MethodPost, publish, "author", `{"revision":1}`, 400)
	request(http.MethodPost, publish, "author", `{"revision":1,"cover":"/media/`+cover+`"}`, 400)
	request(http.MethodPost, publish, "author", `{"revision":1,"video":"/media/`+video+`"}`, 400)
	request(http.MethodPost, publish, "author", strings.Replace(publishFirst, cover, otherMedia, 1), 404)
	request(http.MethodPost, publish, "author", strings.Replace(publishFirst, video, brokenVideo, 1), 400)
	request(http.MethodPost, publish, "reader", publishFirst, 404)
	request(http.MethodPost, publish, "author", publishUpdated, 409)
	first := workFrom(request(http.MethodPost, publish, "author", publishFirst, 200))
	if first.CreationMode != "canvas" || first.CanvasNodeCount != 5 || first.Cover != "/media/"+cover || first.Video != "/media/"+video || first.Duration <= 0 {
		t.Fatalf("unexpected canvas work: %+v", first)
	}
	workPath := "/gallery/works/" + first.ID
	if publishedCover := request(http.MethodGet, workPath+"/cover", "reader", "", 200); publishedCover != imageData.String() {
		t.Fatal("published work did not serve its uploaded cover")
	}
	if downloaded := request(http.MethodGet, workPath+"/video", "reader", "", 200); !strings.Contains(downloaded, "ftyp") {
		t.Fatal("published work did not serve its uploaded video")
	}
	if feed := request(http.MethodGet, "/gallery?includeCanvases=1&includeCreationMode=1&sort=popular", "reader", "", 200); !strings.Contains(feed, "Public canvas") || !strings.Contains(feed, "Ordinary video") || strings.Contains(feed, "Published node prompt") {
		t.Fatalf("unexpected mixed feed: %s", feed)
	}
	if feed := request(http.MethodGet, "/gallery", "", "", 200); strings.Contains(feed, "Public canvas") || !strings.Contains(feed, "Ordinary video") {
		t.Fatalf("unexpected video feed: %s", feed)
	}
	if detail := request(http.MethodGet, workPath, "reader", "", 200); strings.Contains(detail, "Published node prompt") || strings.Contains(detail, "Private project") {
		t.Fatalf("detail exposed project data: %s", detail)
	}
	if work := workFrom(request(http.MethodGet, "/gallery/lookup?projectId=author-canvas&kind=canvas", "author", "", 200)); work.ID != first.ID || !work.Mine {
		t.Fatalf("publication lookup did not find the author's work: %+v", work)
	}

	if _, err := projects.UpdateOwned(source.ID, "author", 1, func(p *domain.Project) error {
		p.Canvas.Nodes[2].Data["prompt"] = "Later draft edit"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, workPath+"/copy-canvas", "", "", 401)
	var copy domain.Project
	if err := json.Unmarshal([]byte(request(http.MethodPost, workPath+"/copy-canvas", "reader", "", 201)), &copy); err != nil {
		t.Fatal(err)
	}
	if copy.ID == source.ID || copy.Revision != 1 || copy.CreationMode != "canvas" || copy.Prompt != "" || copy.Episodes[0].Script != "" || copy.Episodes[0].ID == source.Episodes[0].ID {
		t.Fatalf("copy did not create an independent project: %+v", copy)
	}
	notes := copy.Canvas.Nodes
	if copy.Canvas.Edges[0] != source.Canvas.Edges[0] || *copy.Canvas.Viewport != *source.Canvas.Viewport || notes[1].GroupID != "group" || notes[1].X != -100 ||
		notes[2].Data["prompt"] != "Published node prompt" || notes[2].Data["jobId"] != nil || notes[2].Data["status"] != nil ||
		notes[3].Subflow.Nodes[0].Data["text"] != "Nested node" || notes[3].Data["directorSceneId"] == "author-local-scene" || notes[3].Data["directorSceneId"] == nil {
		t.Fatalf("copy lost graph content or kept author runtime data: %+v", notes)
	}
	if _, err := projects.GetOwned(copy.ID, "reader"); err != nil {
		t.Fatal("reader does not own the copy:", err)
	}
	if _, err := projects.GetOwned(copy.ID, "author"); err == nil {
		t.Fatal("author unexpectedly owns the reader's copy")
	}
	request(http.MethodPost, workPath+"/copy-canvas", "reader", "", 403)
	request(http.MethodPost, workPath+"/visibility", "author", `{"visibility":"private"}`, 200)
	request(http.MethodPost, workPath+"/copy-canvas", "other", "", 404)
	request(http.MethodGet, workPath, "other", "", 404)
	if body := request(http.MethodGet, "/media/"+reference, "reader", "", 200); body != "reference fixture" {
		t.Fatalf("copied reference unavailable after withdrawal: %s", body)
	}

	current := workFrom(request(http.MethodPost, publish, "author", publishUpdated, 200))
	if current.ID != first.ID {
		t.Fatal("republishing created a duplicate gallery work")
	}
	if body := request(http.MethodPost, workPath+"/copy-canvas", "other", "", 201); !strings.Contains(body, "Later draft edit") {
		t.Fatal("copy did not use the updated published version")
	}

	// Simulate a legacy project that had an unauthorized URL saved before
	// media validation. Publishing it must not grant access to that file.
	if err := gdb.Model(&model.Project{}).Where("id = ?", source.ID).
		Update("data", gorm.Expr(`JSON_SET(data, '$.canvas.nodes[1].data.imageUrl', ?)`, "/media/"+otherMedia)).Error; err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, publish, "author", publishUpdated, 400)
}
