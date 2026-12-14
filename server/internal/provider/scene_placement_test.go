package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGenerateVideoSendsCleanSceneImagesWithNamedFootings(t *testing.T) {
	const sceneName = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.jpg"
	const secondSceneName = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.jpg"
	const firstActor = "cccccccccccccccccccccccccccccccc.jpg"
	const secondActor = "dddddddddddddddddddddddddddddddd.jpg"
	const model = "cdance2.0-fast-0807"
	const taskID = "task_staging_footings"
	mediaDir := t.TempDir()
	scene := image.NewRGBA(image.Rect(0, 0, 642, 360))
	for y := 0; y < scene.Bounds().Dy(); y++ {
		for x := 0; x < scene.Bounds().Dx(); x++ {
			surface := color.RGBA{R: 18, G: 63, B: 83, A: 255}
			if x >= 470 || x < 70 {
				surface = color.RGBA{R: 168, G: 136, B: 73, A: 255}
			}
			scene.SetRGBA(x, y, surface)
		}
	}
	var original bytes.Buffer
	if err := jpeg.Encode(&original, scene, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{sceneName, secondSceneName, firstActor, secondActor} {
		if err := os.WriteFile(filepath.Join(mediaDir, name), original.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project := map[string]any{"ratio": "16:9", "assets": []any{
		map[string]any{"id": "lake", "kind": "scene", "name": "湖岸", "image": "/media/entire-grid.jpg"},
		map[string]any{"id": "actor", "kind": "character", "name": "卡皮巴拉", "image": "/media/" + firstActor},
		map[string]any{"id": "friend", "kind": "character", "name": "小岚", "image": "/media/" + secondActor},
	}}
	cell := map[string]any{"assetId": "lake", "count": 9, "index": 0, "url": "/media/" + sceneName}
	first := map[string]any{"duration": 4, "sceneCell": cell, "staging": map[string]any{"entries": []map[string]any{
		{"assetId": "actor", "start": 0.0, "end": 4.0, "x": 89.25, "y": 46.5, "position": "右侧中景", "placementNote": "双脚站在右岸草地上"},
		{"assetId": "friend", "start": 1.0, "end": 4.0, "x": 8.0, "y": 69.0, "position": "左侧前景", "placementNote": "石阶上",
			"path": []any{map[string]any{"x": 8.0, "y": 69.0, "time": 1.0}, map[string]any{"x": 9.0, "y": 60.0, "time": 4.0}}},
	}}}
	otherCell := map[string]any{"assetId": "lake", "count": 9, "index": 7, "url": "/media/" + secondSceneName}
	second := map[string]any{"duration": 4, "sceneCell": otherCell, "staging": map[string]any{"entries": []map[string]any{
		{"assetId": "actor", "start": 0.0, "end": 4.0, "x": 0.0, "y": 72.5, "position": "左侧", "placementNote": "双脚站在左岸石阶上"},
	}}}
	target := map[string]any{"duration": 8, "segmentPlan": true, "segmentShots": []any{first, second}, "assetIds": []any{"actor"}}

	var submissions atomic.Int32
	var received string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/videos/"+taskID {
			_, _ = io.WriteString(w, `{"status":"failed","error":{"message":"test stopped after capturing the request"}}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/videos" {
			http.NotFound(w, r)
			return
		}
		submissions.Add(1)
		var request struct {
			Content []struct {
				Text  string `json:"text"`
				Role  string `json:"role"`
				Image struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Content) != 6 {
			t.Errorf("expected two scene crops, one blocking map and two character images, got %d items (%v)", len(request.Content), err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, index := range []int{2, 4} {
			ref := request.Content[index]
			_, encoded, _ := strings.Cut(ref.Image.URL, ",")
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || ref.Role != "reference_image" {
				t.Errorf("scene reference was not attached as an image: %v", err)
				continue
			}
			picture, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				t.Errorf("scene reference is not a JPEG: %v", err)
				continue
			}
			for _, point := range []struct{ x, y float64 }{{89.25, 46.5}, {8, 69}, {0, 72.5}} {
				checkCleanFootingPixel(t, picture, point.x, point.y)
			}
		}
		_, encoded, _ := strings.Cut(request.Content[3].Image.URL, ",")
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || request.Content[3].Role != "reference_image" {
			t.Errorf("blocking map was not attached as an image: %v", err)
		} else if picture, err := jpeg.Decode(bytes.NewReader(data)); err != nil || picture.Bounds().Dx() != 1280 || picture.Bounds().Dy() != 720 {
			t.Errorf("blocking map is not a 1280x720 JPEG: %v", err)
		}
		text := request.Content[0].Text
		received = text
		firstPrompt := VideoPromptSection(text, 1, 2)
		secondPrompt := VideoPromptSection(text, 2, 2)
		if !strings.Contains(firstPrompt, "照参考图2") || !strings.Contains(firstPrompt, "「卡皮巴拉」（外形照参考图1）入镜时的双脚落点在场景图从左89.25%、从上46.5%") ||
			!strings.Contains(firstPrompt, "1–4秒，「小岚」（外形照参考图5）入镜时的双脚落点在场景图从左8%、从上69%") ||
			!strings.Contains(firstPrompt, "4秒到画面从左9.0%、从上60.0%的终点") ||
			!strings.Contains(firstPrompt, "俯视调度图：参考图3") || !strings.Contains(firstPrompt, "人物移动时镜头固定：不要漂移、不要缩放、不要换机位") ||
			!strings.Contains(firstPrompt, "双脚站在右岸草地上") || strings.Contains(firstPrompt, "左岸石阶") ||
			!strings.Contains(secondPrompt, "照参考图4") || !strings.Contains(secondPrompt, "4–8秒") || strings.Contains(secondPrompt, "小岚") ||
			!strings.Contains(secondPrompt, "从左0%、从上72.5%") || !strings.Contains(secondPrompt, "双脚站在左岸石阶上") ||
			strings.Contains(text, "彩色圆点") || strings.Contains(text, "蓝色圆点") || strings.Contains(text, "橙色圆点") {
			t.Errorf("shot footings were not bound to the correct references:\n%s", text)
		}
		_, _ = io.WriteString(w, `{"id":"`+taskID+`"}`)
	}))
	defer upstream.Close()

	cfg := &Config{Mode: "live", VideoProvider: "seedance", VideoAPIStyle: "yuanjet", VideoBase: upstream.URL,
		VideoKey: "fixture", VideoModel: model, VideoResolution: "720p", VideoTimeout: 4000, VideoPollMs: 1}
	for _, mode := range []scenePlacementMode{scenePlacementOriginal, scenePlacementDots} {
		oldBody, err := videoRequest(project, target, cfg, mode)
		if err != nil {
			t.Fatal(err)
		}
		oldRequest, err := yuanjetVideoRequest(oldBody)
		if err != nil {
			t.Fatal(err)
		}
		oldCheckpoint := map[string]any{"id": taskID, "fingerprint": GenerationFingerprint(upstream.URL, oldRequest)}
		if mode == scenePlacementDots {
			oldCheckpoint["sceneFootings"] = true
		}
		_, err = GenerateVideo(context.Background(), upstream.Client(), cfg, "", mediaDir, project, target, VideoOptions{Resume: oldCheckpoint})
		if err == nil || !strings.Contains(err.Error(), taskID) || submissions.Load() != 0 {
			t.Fatalf("checkpoint mode %d should query the old task without POST: %v", mode, err)
		}
	}

	oldRefs, err := referenceAssets(project, target, scenePlacementDots)
	if err != nil {
		t.Fatal(err)
	}
	const manual = "画面：水面有一阵微风，保留低机位。"
	oldPrompt := shotVideoPrompt(project, target, oldRefs)
	target["direction"] = map[string]any{PromptOverrideKey: strings.Replace(oldPrompt, "画面：。", manual, 1)}
	// Choosing a new camera crop updates the saved template's scene label, not the edited prose.
	otherCell["index"] = 8
	preview, err := VideoPromptForShot(project, target, cfg)
	if err != nil || preview.Stale || !strings.Contains(preview.Text, manual) || !strings.Contains(preview.Text, "参考图4是湖岸 · 右前") || len(preview.References) != 5 {
		t.Fatalf("preview lost the edited prompt or its reference list: %+v (%v)", preview, err)
	}
	if firstRef, mapRef, secondRef := preview.References[1], preview.References[2], preview.References[3]; firstRef.URL != "/media/"+sceneName ||
		mapRef.Kind != "blocking" || mapRef.URL == "/media/"+sceneName || secondRef.URL != "/media/"+secondSceneName ||
		len(firstRef.Footings) != 2 || firstRef.Footings[1].Name != "小岚" || len(secondRef.Footings) != 1 || secondRef.Footings[0].Name != "卡皮巴拉" {
		t.Fatalf("preview lost the per-shot markers: %+v", preview.References)
	}
	var checkpoint map[string]any
	_, err = GenerateVideo(context.Background(), upstream.Client(), cfg, "", mediaDir, project, target, VideoOptions{
		OnCreated: func(saved map[string]any) { checkpoint = saved },
	})
	if err == nil || !strings.Contains(err.Error(), taskID) || checkpoint["scenePlacementVersion"] != int(scenePlacementCaption) || received != preview.Text {
		t.Fatalf("generation should submit the previewed prompt and clean crops: %v, checkpoint=%v", err, checkpoint)
	}
	_, err = GenerateVideo(context.Background(), upstream.Client(), cfg, "", mediaDir, project, target, VideoOptions{Resume: checkpoint})
	if err == nil || !strings.Contains(err.Error(), taskID) || submissions.Load() != 1 {
		t.Fatalf("retry should continue the same service task: %v, submissions=%d", err, submissions.Load())
	}
	saved, err := os.ReadFile(filepath.Join(mediaDir, sceneName))
	if err != nil || !bytes.Equal(saved, original.Bytes()) {
		t.Fatal("the unmarked crop changed")
	}
}

func checkCleanFootingPixel(t *testing.T, picture image.Image, x, y float64) {
	t.Helper()
	width, height := picture.Bounds().Dx(), picture.Bounds().Dy()
	if width != 642 || height != 360 {
		t.Errorf("expected the full 642 × 360 crop, got %d × %d", width, height)
	}
	px, py := int(math.Round(x*float64(width-1)/100)), int(math.Round(y*float64(height-1)/100))
	r, g, b, _ := picture.At(px, py).RGBA()
	if r < 0x9500 || r > 0xba00 || g < 0x7500 || g > 0x9a00 || b < 0x3500 || b > 0x5900 {
		t.Errorf("the unmarked shoreline pixel at (%d, %d) changed: RGB (%d, %d, %d)", px, py, r, g, b)
	}
	r, g, b, _ = picture.At(width/2, height/2).RGBA()
	if r > 0x2500 || g < 0x3000 || b < 0x4500 {
		t.Errorf("water pixels in the middle of the crop unexpectedly changed: RGB (%d, %d, %d)", r, g, b)
	}
}

func TestOldMainImageCropUsesOriginalSceneForNewRequests(t *testing.T) {
	const original = "/media/scene.jpg"
	const savedGrid = "/media/grid.jpg"
	const oldCrop = "/media/old-crop.jpg"
	const validCrop = "/media/grid-crop.jpg"
	const taskID = "scene-crop-resume"
	project := map[string]any{"ratio": "16:9", "assets": []any{map[string]any{
		"id": "scene", "kind": "scene", "name": "湖岸", "image": original,
		"sceneViews": map[string]any{"9": map[string]any{"url": savedGrid}},
	}}}
	shot := map[string]any{
		"duration": 4, "assetIds": []any{"scene"},
		"sceneCell": map[string]any{"assetId": "scene", "count": 12, "index": 0, "url": oldCrop, "gridUrl": original},
	}
	second := map[string]any{
		"duration": 4, "assetIds": []any{"scene"},
		"sceneCell": map[string]any{"assetId": "scene", "count": 9, "index": 4, "url": validCrop, "gridUrl": savedGrid},
	}
	target := map[string]any{"duration": 8, "assetIds": []any{"scene"}, "segmentPlan": true, "segmentShots": []any{shot, second}}

	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/videos/"+taskID {
			t.Errorf("retry submitted a request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"failed","error":{"message":"fixture queried the existing task"}}`)
	}))
	defer service.Close()
	cfg := &Config{Mode: "live", VideoProvider: "seedance", VideoAPIStyle: "yuanjet", VideoBase: service.URL,
		VideoKey: "fixture", VideoModel: "cdance2.0-fast-0807", VideoResolution: "720p", VideoTimeout: 4000, VideoPollMs: 1}
	for _, tc := range []struct {
		name   string
		target map[string]any
		urls   []string
	}{
		{"single shot", shot, []string{original}},
		{"segment", target, []string{original, validCrop}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preview, err := VideoPromptForShot(project, tc.target, cfg)
			if err != nil {
				t.Fatal(err)
			}
			body, err := VideoRequestBody(project, tc.target, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if slots := bodyImageSlots(body); len(slots) != len(tc.urls) || len(preview.References) != len(tc.urls) {
				t.Fatalf("unexpected references: %+v, request has %d", preview.References, len(slots))
			} else {
				for index, want := range tc.urls {
					if slots[index].get() != want || preview.References[index].URL != want {
						t.Fatalf("reference %d should use %q, got %s and %s", index, want, slots[index].get(), preview.References[index].URL)
					}
				}
			}
			legacyBody, err := videoRequest(project, tc.target, cfg, scenePlacementCaption)
			if err != nil {
				t.Fatal(err)
			}
			for _, checkpoint := range []struct {
				body  map[string]any
				clean bool
			}{{legacyBody, false}, {body, true}} {
				request, err := yuanjetVideoRequest(checkpoint.body)
				if err != nil {
					t.Fatal(err)
				}
				_, err = GenerateVideo(context.Background(), service.Client(), cfg, "", t.TempDir(), project, tc.target, VideoOptions{
					Resume: map[string]any{"id": taskID, "fingerprint": GenerationFingerprint(service.URL, request),
						"scenePlacementVersion": int(scenePlacementCaption), "savedSceneGridsOnly": checkpoint.clean},
				})
				if err == nil || !strings.Contains(err.Error(), taskID) {
					t.Fatalf("saved task could not be resumed, savedSceneGridsOnly=%t: %v", checkpoint.clean, err)
				}
			}
		})
	}
	if sceneCellURL(shot) != oldCrop {
		t.Fatal("validating the new request changed the saved crop")
	}
}
