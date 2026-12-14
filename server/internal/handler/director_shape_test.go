package handler

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qianfilm/internal/provider"
)

func TestAnalyzeDirectorImageReturnsEditableSubject(t *testing.T) {
	const name = "0123456789abcdef0123456789abcdef.png"
	dir := t.TempDir()
	file, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatalf("write reference image: %v %v", err, closeErr)
	}

	const scene = `{"title":"陶瓶参考","characters":[{"name":"人物","species":"human"}],"props":[
		{"name":"背景桌面","shape":"box"},
		{"name":"陶瓶","shape":"lathe","sx":0.4,"sy":0.9,"sz":0.4,"parts":[
			{"name":"瓶身","shape":"lathe","size":[1,1,1],"position":[0,0.5,0],"color":"#a43c25",
			 "profile":[[0,0],[0.28,0],[0.5,0.4],[0.22,1]]},
			{"name":"无效轮廓","shape":"lathe","profile":[[0,1],[0,0],[0,0.2]]}
		]}
	]}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			t.Error("missing multimodal messages", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Model != directorImageModel || !strings.Contains(string(request.Messages[0].Content), "profile") ||
			!strings.Contains(string(request.Messages[1].Content), "陶瓶") ||
			!strings.Contains(string(request.Messages[1].Content), "data:image/png;base64,") {
			t.Error("request lost the reference image, model, or shaping instructions")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": scene}}},
			"usage":   map[string]any{"prompt_tokens": 150, "completion_tokens": 120},
		})
	}))
	defer upstream.Close()
	cfg := &provider.Config{Mode: "live", TextModel: directorImageModel, TextBase: upstream.URL, TextKey: "fixture", TextTimeout: 5}
	result, err := AnalyzeDirectorImage(context.Background(), cfg, dir, "/media/"+name, "model", "陶瓶")
	if err != nil {
		t.Fatal(err)
	}
	var got sceneSpec
	if err := json.Unmarshal([]byte(result["text"].(string)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Props) != 1 || len(got.Characters) != 0 || got.Props[0].Name != "陶瓶" || len(got.Props[0].Parts) != 1 {
		t.Fatalf("expected only the editable subject: %+v", got)
	}
	part := got.Props[0].Parts[0]
	if part.Shape != "lathe" || len(part.Profile) != 4 || part.Color != "#a43c25" || got.Props[0].SY != 0.9 {
		t.Fatalf("lost the subject's outline, color, or proportions: %+v", got.Props[0])
	}
	if result["usage"].(map[string]any)["completion_tokens"] != float64(120) {
		t.Fatal("director image result lost provider usage")
	}
}
