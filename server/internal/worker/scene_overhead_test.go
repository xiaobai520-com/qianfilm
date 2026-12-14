package worker

import (
	"context"
	"strings"
	"testing"

	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestSceneOverheadImageJobUsesSceneSource(t *testing.T) {
	project := map[string]any{"assets": []any{map[string]any{
		"id": "scene", "kind": "scene", "name": "湖岸", "image": "/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.jpg",
		"visualDescription": "湖岸草地和石阶",
	}}}
	executor := &Executor{RT: provider.NewRuntime(&provider.Config{Mode: "demo"}), MediaDir: t.TempDir()}
	result, err := executor.Execute(context.Background(), &model.Job{Kind: "image"}, project, map[string]any{
		"assetId": "scene", "sceneOverhead": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	url, _ := result["url"].(string)
	if !strings.HasPrefix(url, "/media/") || result["overheadSource"] != "/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.jpg" {
		t.Fatalf("unexpected scene overhead result: %+v", result)
	}
}
