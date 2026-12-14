package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestCanvasBreakdownWritesStructuredShots(t *testing.T) {
	const script = "第一场 · 仓库\n林雨走到门口。\n林雨：开门。"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string              `json:"model"`
			Messages []map[string]string `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("invalid prompt request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var payload struct {
			Episode struct {
				Script string `json:"script"`
			} `json:"episode"`
		}
		if request.Model != "selected-text" || len(request.Messages) != 2 ||
			json.Unmarshal([]byte(request.Messages[1]["content"]), &payload) != nil || payload.Episode.Script != script {
			t.Errorf("breakdown did not use the saved script and selected text model: %+v", request)
		}
		content := `{"shots":[{"description":"林雨在门前停下","dialogue":"林雨：开门。","duration":5,"camera":"中景推进"}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": content}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 20},
		})
	}))
	defer server.Close()
	project := map[string]any{
		"canvas": map[string]any{
			"nodes": []any{
				map[string]any{"id": "script", "kind": "script", "data": map[string]any{"text": script}},
				map[string]any{"id": "shots", "kind": "shot-breakdown", "data": map[string]any{"model": "selected-text"}},
			},
			"edges": []any{map[string]any{"from": "script", "fromPort": "out-text", "to": "shots"}},
		},
	}
	executor := &Executor{RT: provider.NewRuntime(&provider.Config{
		Mode: "live", TextProvider: "compatible", TextKey: "fixture", TextBase: server.URL, TextModel: "default-text", TextMaxTokens: 1024,
	}), Client: server.Client()}
	input := map[string]any{"kind": "text", "canvasNodeId": "shots"}
	result, err := executor.Execute(context.Background(), &model.Job{Kind: "canvas-node"}, project, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyCanvasNodeResult(project, input, result); err != nil {
		t.Fatal(err)
	}
	node, _ := findCanvasNodeMap(project, "shots")
	data := node["data"].(map[string]any)
	rows, _ := data["shots"].([]any)
	if len(rows) != 1 || !strings.Contains(str(data["text"]), "林雨：开门。") || result["usage"] == nil {
		t.Fatalf("expected persisted shot details, text output and metered usage: %v", result)
	}
}
