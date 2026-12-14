package worker

import (
	"context"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func (e *Executor) executeVoiceDesign(ctx context.Context, project map[string]any, assetID string) (map[string]any, error) {
	cfg := e.cfg()
	if cfg.Mode != "live" {
		return nil, apperr.Conflict("AI 生成音色需要启用文本和语音服务")
	}
	if err := cfg.AssertReady("speech"); err != nil {
		return nil, err
	}
	request, err := provider.VoiceDesignInput(project, assetID)
	if err != nil {
		return nil, err
	}
	voice, err := provider.DesignVoice(ctx, e.Client, cfg, request)
	if err != nil {
		return nil, err
	}
	if voice.Source != "live" || voice.VoiceID == "" {
		return nil, apperr.WithStatus(502, "模型未返回有效的角色音色设定，请重试")
	}
	audio, err := provider.GenerateSpeech(ctx, e.Client, cfg, e.FFmpeg, e.MediaDir, provider.VoiceSampleText, voice.VoiceID, voice.Speed, voice.Pitch)
	if err != nil {
		return nil, err
	}
	if str(audio["url"]) == "" {
		return nil, apperr.WithStatus(502, "语音服务未返回音色样本，请重试")
	}
	return map[string]any{
		"voice": voice, "url": audio["url"], "model": voice.Model, "usage": voice.Usage, "speechModel": audio["model"],
	}, nil
}

func applyVoiceDesign(asset, result map[string]any, jobID string) error {
	if str(asset["kind"]) != "character" || asset["archived"] == true {
		return apperr.NotFound("角色不存在")
	}
	voice, _ := result["voice"].(map[string]any)
	if str(voice["voiceId"]) == "" || str(result["url"]) == "" {
		return apperr.New("音色样本未生成")
	}
	delete(voice, "source")
	delete(voice, "model")
	asset["speechVoice"] = voice
	asset["voiceSample"] = map[string]any{"url": result["url"], "name": provider.VoiceSampleName}
	previewInput := cloneMap(voice)
	previewInput["speechText"] = provider.VoiceSampleText
	asset["speechPreview"] = speechPreviewRecord(previewInput, map[string]any{"url": result["url"], "model": result["speechModel"]})
	history, _ := asset["voiceHistory"].([]any)
	entry := domain.VoiceHistoryEntry{ID: jobID, Voice: voice, SavedAt: time.Now().UTC(), Source: "ai"}
	asset["voiceHistory"] = append([]any{entry}, history[:min(len(history), 11)]...)
	return nil
}
