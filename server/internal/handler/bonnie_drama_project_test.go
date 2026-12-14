package handler

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"qianfilm/internal/domain"
	"qianfilm/internal/repo"
)

func TestBonnieMCPProjectReturnsAssetsStoryboardsAndScript(t *testing.T) {
	h, gdb, user := dramaFixtureHandler(t)
	project := &domain.Project{
		ID: "mcp-project", Title: "项目素材测试", InputMode: "script",
		CreationMode: "episodic", Ratio: "9:16", Style: "cinematic-real",
		Language: "zh-CN", EpisodeCount: 1, Outline: "故事大纲",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Assets: []domain.Asset{{
			ID: "asset-hero", Kind: "character", Name: "女主",
			Description: "雨夜里的女孩", Image: "/media/hero.png",
			Appearances: []domain.Appearance{{
				ID: "look-default", Name: "默认造型", Image: "/media/hero-look.png",
			}},
		}},
		Episodes: []domain.Episode{{
			ID: "episode-1", Title: "第 1 集", Summary: "雨夜相遇",
			Script: "女主走进雨里，看见远处的灯。",
			Shots: []domain.Shot{
				{
					ID: "shot-1", Index: 0, Description: "雨夜街道", Dialogue: "有人吗？",
					Duration: 5, Image: "/media/shot-1.png", Video: "/media/shot-1.mp4",
				},
				{
					ID: "shot-2", Index: 1, Description: "人物特写", Duration: 5,
					Image: "/media/shot-2.png", Video: "/media/shot-2.mp4",
				},
			},
			VideoSegments: []domain.ShotIDs{{"shot-1", "shot-2"}},
			Export: &domain.Export{
				Video: "/media/episode-1.mp4", Subtitle: "/media/episode-1.srt", Duration: 10,
			},
		}},
	}
	if err := repo.NewProjectRepo(gdb).Create(project, user.ID); err != nil {
		t.Fatal(err)
	}

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigureMCP(publicKey, "fixture-app", "qianfilm"); err != nil {
		t.Fatal(err)
	}
	app := mcpTestRouter(h)
	now := time.Now().Unix()
	token := mcpTestToken(t, privateKey, *user.BonnieSub, "fixture-app", "qianfilm", now, now+300)

	check := func(label string, result map[string]any) {
		t.Helper()
		if isError, _ := result["isError"].(bool); isError {
			t.Fatalf("%s returned isError: %v", label, result["content"])
		}
		structured, _ := result["structuredContent"].(map[string]any)
		if structured == nil || structured["projectId"] != project.ID {
			t.Fatalf("%s missing project: %v", label, result)
		}
		if structured["outline"] != "故事大纲" || structured["episodeCount"] != float64(1) {
			t.Fatalf("%s missing outline or episode count: %+v", label, structured)
		}
		assets, _ := structured["assets"].([]any)
		if len(assets) != 1 {
			t.Fatalf("%s assets = %v", label, structured["assets"])
		}
		asset, _ := assets[0].(map[string]any)
		if asset["imageUrl"] != "https://qianfilm.test/media/hero.png" {
			t.Fatalf("%s asset image = %v", label, asset)
		}
		appearances, _ := asset["appearances"].([]any)
		if len(appearances) != 1 {
			t.Fatalf("%s appearances = %v", label, asset["appearances"])
		}
		episodes, _ := structured["episodes"].([]any)
		if len(episodes) != 1 {
			t.Fatalf("%s episodes = %v", label, structured["episodes"])
		}
		episode, _ := episodes[0].(map[string]any)
		if episode["script"] != "女主走进雨里，看见远处的灯。" ||
			episode["videoUrl"] != "https://qianfilm.test/media/episode-1.mp4" ||
			episode["subtitleUrl"] != "https://qianfilm.test/media/episode-1.srt" {
			t.Fatalf("%s episode = %v", label, episode)
		}
		shots, _ := episode["shots"].([]any)
		if len(shots) != 2 {
			t.Fatalf("%s shots = %v", label, episode["shots"])
		}
		shot, _ := shots[0].(map[string]any)
		if shot["imageUrl"] != "https://qianfilm.test/media/shot-1.png" ||
			shot["videoUrl"] != "https://qianfilm.test/media/shot-1.mp4" {
			t.Fatalf("%s shot = %v", label, shot)
		}
		segments, _ := episode["segments"].([]any)
		if len(segments) != 1 {
			t.Fatalf("%s segments = %v", label, episode["segments"])
		}
		segment, _ := segments[0].(map[string]any)
		if segment["videoUrl"] != "https://qianfilm.test/media/shot-1.mp4" || segment["durationSeconds"] != float64(10) {
			t.Fatalf("%s segment = %v", label, segment)
		}
	}

	check("projectId", mcpCallTool(t, app, token, 31, "drama_project", map[string]any{"projectId": project.ID}))

	run := &dramaRunRow{
		ID: "mcp-project-run", OwnerID: user.ID, ClientRunID: "mcp-project-run",
		ContractVersion: "2", Mode: "episodic", Status: dramaStatusRunning,
		Stage: dramaStageGeneratingAssets, ProjectID: project.ID,
		RequestJSON: "{}", PlanJSON: "{}", PlannedEpisodes: 1, EpisodeCountSource: "user",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := createDramaRun(gdb, run); err != nil {
		t.Fatal(err)
	}
	check("runId", mcpCallTool(t, app, token, 32, "drama_project", map[string]any{"runId": run.ID}))
}
