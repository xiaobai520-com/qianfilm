package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
)

type CanvasBreakdownInput struct {
	Script   string
	Duration int
	Language string
	Ratio    string
}

func (in CanvasBreakdownInput) context() (TextProject, TextEpisode, map[string]any) {
	project := TextProject{Duration: in.Duration, Language: in.Language, Ratio: in.Ratio, InputMode: "script", CreationMode: "canvas"}
	episode := TextEpisode{ID: "canvas-script", Script: in.Script}
	return project, episode, map[string]any{"canvasBreakdown": true}
}

func (in CanvasBreakdownInput) Messages() []map[string]any {
	project, episode, options := in.context()
	return TextMessages("shots", project, episode, options)
}

func GenerateCanvasBreakdown(ctx context.Context, client *http.Client, cfg *Config, in CanvasBreakdownInput) (map[string]any, error) {
	project, episode, options := in.context()
	result, err := GenerateText(ctx, client, cfg, "shots", project, episode, options)
	if err != nil {
		return nil, err
	}
	shots, _ := result["shots"].([]map[string]any)
	shots, _, _ = fitShotBudget(shots, nil, 40, 15)
	if len(shots) == 0 || len(shots) > 40 {
		return nil, apperr.WithStatus(502, "分镜结果不在 1–40 镜范围内，请缩短剧本或调整目标时长后重试")
	}
	rows := make([]map[string]any, 0, len(shots))
	var summary []string
	for _, shot := range shots {
		description := strings.TrimSpace(strOf(shot["description"]))
		if description == "" {
			return nil, apperr.WithStatus(502, "分镜缺少画面描述，请重试")
		}
		dialogue := strings.TrimSpace(strOf(shot["dialogue"]))
		camera := strings.TrimSpace(strOf(shot["camera"]))
		duration := max(4, shotSeconds(shot), scriptDialogueSeconds(dialogue))
		if duration > 15 {
			return nil, apperr.WithStatus(502, "有镜头时长或对白超过 15 秒，请缩短剧本片段后重试")
		}
		rows = append(rows, map[string]any{"id": shot["id"], "description": description, "dialogue": dialogue, "camera": camera, "duration": duration})
		line := fmt.Sprintf("镜头 %d（%d 秒） · %s\n%s", len(rows), duration, camera, description)
		if dialogue != "" {
			line += "\n对白：" + dialogue
		}
		summary = append(summary, line)
	}
	result["shots"] = rows
	result["text"] = truncate(strings.Join(summary, "\n\n"), 20000)
	delete(result, "segmentStarts")
	return result, nil
}
