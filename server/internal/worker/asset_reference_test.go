package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestAssetReferenceImageRequest(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a6kQAAAAASUVORK5CYII="
	const fileName = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
	const imageURL = "data:image/png;base64," + png
	mediaDir := t.TempDir()
	image, err := base64.StdEncoding.DecodeString(png)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, fileName), image, 0o600); err != nil {
		t.Fatal(err)
	}

	type request struct {
		Prompt string   `json:"prompt"`
		Image  []string `json:"image"`
		Edits  []struct {
			URL string `json:"image_url"`
		} `json:"images"`
		Path string `json:"-"`
	}
	requests := make(chan request, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		body.Path = r.URL.Path
		requests <- body
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": png}}})
	}))
	t.Cleanup(upstream.Close)

	for _, fixture := range []struct {
		kind, lookID, description, framing string
	}{
		{"character", "winter", "藏蓝外套，领口有铜扣。", "面部特写、正面全身、侧面全身、背面全身"},
		{"character", "initial", "旧版初始形象的描述。", "面部特写、正面全身、侧面全身、背面全身"},
		{"character", "blank", "", "面部特写、正面全身、侧面全身、背面全身"},
		{"scene", "", "窗边有一盏暖黄色落地灯。", "3 行 3 列"},
		{"prop", "", "深棕皮革，黄铜搭扣。", "道具三视图"},
	} {
		asset := map[string]any{
			"id": "asset", "kind": fixture.kind, "name": "忽略资产名", "description": "忽略资产简介",
			"imagePrompt": "忽略老生图提示词", "profile": map[string]any{"occupation": "忽略角色资料"},
			"visualDescription": fixture.description,
		}
		if fixture.kind == "character" {
			asset["visualDescription"] = "旧版初始形象的描述。"
			asset["appearances"] = []any{
				map[string]any{"id": "initial"},
				map[string]any{"id": "winter", "description": "藏蓝外套，领口有铜扣。", "imagePrompt": "忽略造型老提示词"},
				map[string]any{"id": "blank"},
			}
		}
		project := map[string]any{"style": "忽略项目画风", "assets": []any{asset}}
		for _, mode := range []string{provider.AssetReferenceOnly, provider.AssetReferenceWithPrompt} {
			for _, imageModel := range []string{"doubao-seedream-5.0-pro", "gpt-image-2.6-cdn"} {
				t.Run(fixture.kind+"/"+fixture.lookID+"/"+mode+"/"+imageModel, func(t *testing.T) {
					cfg := &provider.Config{Mode: "live", ImageProvider: "seedream", ImageBase: upstream.URL,
						ImageKey: "fixture", ImageModel: imageModel, ImageSize: "1K"}
					executor := Executor{RT: provider.NewRuntime(cfg), Client: upstream.Client(), MediaDir: mediaDir}
					_, err := executor.Execute(context.Background(), &model.Job{Kind: "image"}, project, map[string]any{
						"assetId": "asset", "appearanceId": fixture.lookID, "imageReferenceMode": mode,
						"referenceImage": "/media/" + fileName, "referencePrompt": "忽略旧客户端补充提示词",
					})
					if err != nil {
						t.Fatal(err)
					}
					got := <-requests
					if provider.IsGPTImageModel(imageModel) {
						if got.Path != "/images/edits" || len(got.Edits) != 1 || got.Edits[0].URL != imageURL {
							t.Fatal("GPT Image did not receive the selected reference")
						}
					} else if got.Path != "/images/generations" || len(got.Image) != 1 || got.Image[0] != imageURL {
						t.Fatal("Seedream did not receive the selected reference")
					}
					want := provider.AssetReferencePrompt(asset, fixture.lookID, 9, mode)
					if got.Prompt != want || !strings.Contains(got.Prompt, fixture.framing) || strings.Contains(got.Prompt, "忽略") {
						t.Fatalf("unexpected prompt:\n%s", got.Prompt)
					}
					if mode == provider.AssetReferenceWithPrompt && fixture.description != "" {
						if !strings.HasSuffix(got.Prompt, "\n形象描述："+fixture.description) {
							t.Fatalf("saved description missing from prompt:\n%s", got.Prompt)
						}
					} else if strings.Contains(got.Prompt, "形象描述") || strings.Contains(got.Prompt, "旧版初始形象") {
						t.Fatalf("unexpected description in prompt:\n%s", got.Prompt)
					}
					t.Log(got.Prompt)
				})
			}
		}
	}
}
