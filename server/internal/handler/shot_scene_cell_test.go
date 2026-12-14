package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
)

func TestStagingPatchPreservesFootPlacementOnReload(t *testing.T) {
	var draft domain.Staging
	if err := json.Unmarshal([]byte(`{"entries":[{"assetId":"actor","start":0,"end":4,"x":0,"y":46.5,"placementNote":" 双脚站在右岸草地上 "},{"assetId":"extra","start":0,"end":4}]}`), &draft); err != nil {
		t.Fatal(err)
	}
	shot := domain.Shot{Duration: 4, Staging: &domain.Staging{Lighting: "清晨自然光"}}
	if err := applyStagingPatch(&shot, &draft, map[string]bool{"entries": true}); err != nil {
		t.Fatal(err)
	}
	saved, err := json.Marshal(shot)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded domain.Shot
	if err := json.Unmarshal(saved, &reloaded); err != nil {
		t.Fatal(err)
	}
	entries := reloaded.Staging.Entries
	footing := entries[0]
	if footing.X == nil || *footing.X != 0 || footing.Y == nil || *footing.Y != 46.5 || footing.PlacementNote != "双脚站在右岸草地上" {
		t.Fatalf("reload lost the placement: %+v", footing)
	}
	if entries[1].X != nil || entries[1].Y != nil || reloaded.Staging.Lighting != "清晨自然光" {
		t.Fatal("saving the placement added coordinates to an unplaced character or overwrote the lighting")
	}
}

func TestApplyCameraStagingSavesRouteAndSelectedView(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required to compose the staging reference")
	}
	gdb, _ := bonnieTestDatabase(t)
	if err := gdb.AutoMigrate(&model.Revision{}); err != nil {
		t.Fatal(err)
	}
	const grid = "/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
	mediaDir := t.TempDir()
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 576, 324))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, filepath.Base(grid)), picture.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var draft domain.Staging
	if err := json.Unmarshal([]byte(`{"entries":[{"assetId":"actor","start":0,"end":4,"x":35,"y":60,"cameraX":10,"cameraY":70,"cameraPath":[{"x":10,"y":70,"time":0},{"x":22,"y":55,"time":1.75},{"x":60,"y":42,"time":4}]}]}`), &draft); err != nil {
		t.Fatal(err)
	}
	project := domain.Project{ID: "project", Ratio: "16:9", Revision: 1,
		Assets: []domain.Asset{{ID: "scene", Kind: "scene", Name: "店内", Image: grid}, {ID: "actor", Kind: "character", Name: "大妈"}},
		Episodes: []domain.Episode{{ID: "episode", Shots: []domain.Shot{{ID: "shot", Duration: 4, AssetIDs: []string{"scene", "actor"},
			Staging: &domain.Staging{Lighting: "清晨", Speech: []domain.StagingCue{{Start: 1, End: 8, Text: "早上好"}}},
		}}}},
	}
	if err := gdb.Create(&model.Project{ID: project.ID, OwnerID: "owner", Version: 1, Data: string(mustMarshal(project))}).Error; err != nil {
		t.Fatal(err)
	}
	projects := repo.NewProjectRepo(gdb)
	h := NewShotHandler(projects, mediaDir, ffmpeg)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userID", "owner") })
	const shotPath = "/projects/project/episodes/episode/shots/shot"
	router.POST("/projects/:id/episodes/:eid/shots/:sid/staging-fusion", h.StagingFusion)
	router.POST("/projects/:id/episodes/:eid/shots/:sid/staging-preview", h.StagingPreview)
	post := func(path string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, shotPath+path, bytes.NewReader(mustMarshal(payload)))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}

	for index := 7; index <= 8; index++ {
		res := post("/staging-fusion", map[string]any{
			"revision": index - 6, "assetId": "scene", "entries": draft.Entries,
			"cameraCell": domain.ShotSceneCell{AssetID: "scene", GridURL: grid, Count: 9, Index: index},
		})
		if res.Code != http.StatusOK {
			t.Fatalf("apply status %d: %s", res.Code, res.Body.String())
		}
		saved, err := projects.GetOwned(project.ID, "owner")
		if err != nil {
			t.Fatal(err)
		}
		shot := saved.Episodes[0].Shots[0]
		actor := shot.Staging.Entries[0]
		if len(actor.CameraPath) != 3 || actor.CameraPath[1] != draft.Entries[0].CameraPath[1] || actor.CameraPath[2].Time != 4 ||
			actor.X == nil || *actor.X != 35 || shot.Staging.Lighting != "清晨" {
			t.Fatalf("incorrect persisted staging after selecting cell %d: %+v", index, shot.Staging)
		}
		fused := shot.StagingFusion
		if fused == nil || fused.CameraCell == nil || fused.CameraCell.Index != index || !fused.CameraAnimated || fused.CameraURL == "" {
			t.Fatalf("incorrect persisted reference: %+v", fused)
		}
		imageBytes, err := os.ReadFile(filepath.Join(mediaDir, filepath.Base(fused.CameraURL)))
		if err != nil || !bytes.Contains(imageBytes, []byte("ANMF")) {
			t.Fatalf("expected an animated WebP: %v", err)
		}
		preview := post("/staging-preview", map[string]any{})
		if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), fused.CameraURL) ||
			!strings.Contains(preview.Body.String(), "4秒到当前机位画面从左60%、从上42%的终点") {
			t.Fatalf("preview lost the applied route or reference: %s", preview.Body.String())
		}
	}
}

func TestCropSceneCellUsesSelectedGridPixels(t *testing.T) {
	ffmpeg := os.Getenv("FFMPEG_PATH")
	if ffmpeg == "" {
		var err error
		ffmpeg, err = exec.LookPath("ffmpeg")
		if err != nil {
			t.Skip("ffmpeg is required to verify cropped pixels")
		}
	}
	for _, layout := range []struct{ count, cols, rows int }{{3, 3, 1}, {6, 3, 2}, {9, 3, 3}, {12, 4, 3}} {
		t.Run(strconv.Itoa(layout.count), func(t *testing.T) {
			const gridName = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
			const gridURL = "/media/" + gridName
			dir := t.TempDir()
			grid := image.NewRGBA(image.Rect(0, 0, 303, 173))
			column, row := layout.cols-1, layout.rows-1
			x, y := column*303/layout.cols, row*173/layout.rows
			draw.Draw(grid, grid.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
			draw.Draw(grid, image.Rect(x, y, 303, 173), image.NewUniform(color.RGBA{G: 255, A: 255}), image.Point{}, draw.Src)
			file, err := os.Create(filepath.Join(dir, gridName))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(file, grid); err != nil {
				t.Fatal(err)
			}
			file.Close()
			p := &domain.Project{ID: "project", Assets: []domain.Asset{{ID: "scene", Kind: "scene", SceneViews: map[string]any{
				strconv.Itoa(layout.count): map[string]any{"url": gridURL},
			}}}}
			input := &domain.ShotSceneCell{AssetID: "scene", GridURL: gridURL, Count: layout.count, Index: layout.count - 1, URL: "/client-supplied.jpg"}
			cell, err := resolveShotSceneCell(p, nil, input)
			if err != nil || cell.URL == input.URL || cell.URL == gridURL {
				t.Fatalf("invalid resolved cell %+v: %v", cell, err)
			}
			p.Assets[0].SceneViews = nil
			p.Assets[0].Image = gridURL
			if _, err := resolveShotSceneCell(p, nil, input); err == nil {
				t.Fatal("the scene's main image must not be treated as a saved grid")
			}
			if existing, err := resolveShotSceneCell(p, cell, input); err != nil || existing != cell {
				t.Fatalf("previously saved crops must remain usable: %+v, %v", existing, err)
			}
			p.Assets[0].SceneViews = map[string]any{strconv.Itoa(layout.count): gridURL}
			other := *input
			other.GridURL = "/media/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.png"
			if _, err := resolveShotSceneCell(p, nil, &other); err == nil {
				t.Fatal("a URL outside the selected scene must not be accepted")
			}
			h := NewShotHandler(nil, dir, ffmpeg)
			if err := h.cropSceneCell(context.Background(), cell); err != nil {
				t.Fatal(err)
			}
			file, err = os.Open(filepath.Join(dir, filepath.Base(cell.URL)))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			crop, err := jpeg.Decode(file)
			if err != nil || crop.Bounds().Size() != (image.Point{X: 303 - x, Y: 173 - y}) {
				t.Fatalf("incorrect crop dimensions: %v", err)
			}
			r, g, b, _ := crop.At(4, 4).RGBA()
			if r > 0x1000 || g < 0xe000 || b > 0x1000 {
				t.Fatalf("picked the wrong cell: RGB %d %d %d", r, g, b)
			}
		})
	}
}
