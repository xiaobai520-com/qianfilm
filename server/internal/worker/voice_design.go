package worker

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

func (e *Executor) executeVoiceDesign(ctx context.Context, project, input map[string]any) (map[string]any, error) {
	cfg := e.cfg()
	if cfg.Mode != "live" {
		return nil, apperr.Conflict("生成角色音频需要启用语音服务")
	}
	asset, err := provider.VoiceDesignCharacter(project, str(input["assetId"]))
	if err != nil {
		return nil, err
	}
	binding := provider.BoundRoleVoice(asset, cfg.SpeechModel)
	if expected, ok := input[provider.RoleVoiceBindingKey].(string); ok && expected != binding.Signature() {
		return nil, apperr.Conflict("角色音色已更改，请用当前音色重新生成")
	}
	if binding.ID != "" {
		return e.generateBoundRoleSample(ctx, binding)
	}
	if err := cfg.AssertReady("speech"); err != nil {
		return nil, err
	}
	if provider.IsSeedAudioModel(cfg.SpeechModel) {
		prompt, refs, err := provider.SeedAudioJobInputs(input)
		if err != nil {
			return nil, err
		}
		profile, _ := asset["profile"].(map[string]any)
		description := strings.TrimSpace(strings.Join([]string{
			str(profile["gender"]), str(profile["age"]), str(profile["occupation"]), str(asset["description"]),
		}, " "))
		sample := prompt == ""
		text := provider.VoiceSampleText
		if !sample {
			text = prompt
		}
		audio, err := e.generateSeedAudioCharacter(ctx, asset, description, text, 1, 0, refs, sample)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"voice": map[string]any{"voice": description}, "url": audio["url"], "model": audio["model"],
			"speechModel": audio["model"], "usage": audio["usage"], "seedAudioContent": !sample, "text": text,
			provider.RoleVoiceBindingKey: binding.Signature(),
		}, nil
	}
	request, err := provider.VoiceDesignInput(project, input)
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
	audio, err := provider.GenerateSpeech(ctx, e.Client, cfg, e.FFmpeg, e.MediaDir, provider.VoiceSampleText, voice.VoiceID, voice.Speed, voice.Pitch, voice.Voice)
	if err != nil {
		return nil, err
	}
	if str(audio["url"]) == "" {
		return nil, apperr.WithStatus(502, "语音服务未返回音色样本，请重试")
	}
	return map[string]any{
		"voice": voice, "url": audio["url"], "model": voice.Model, "usage": voice.Usage, "speechModel": audio["model"],
		provider.RoleVoiceBindingKey: binding.Signature(),
	}, nil
}

func (e *Executor) generateBoundRoleSample(ctx context.Context, binding provider.RoleVoiceBinding) (map[string]any, error) {
	cfg := e.cfg()
	if err := cfg.ValidateBoundRoleVoice(binding); err != nil {
		return nil, err
	}
	text := provider.VoiceSampleText
	var audio map[string]any
	var err error
	if provider.IsSeedAudioModel(cfg.SpeechModel) {
		prompt := "只用 @音频1 的所选音色朗读以下原文，保持原音色，不加配乐、环境声或音效：“" + text + "”"
		audio, err = provider.GenerateSeedAudio(ctx, e.Client, cfg, e.MediaDir, prompt, binding.ID, binding.Speed, binding.Pitch, provider.SeedAudioReferences{})
	} else {
		audio, err = provider.GenerateSpeech(ctx, e.Client, cfg, e.FFmpeg, e.MediaDir, text, binding.ID, binding.Speed, binding.Pitch)
	}
	if err != nil {
		return nil, err
	}
	if str(audio["url"]) == "" {
		return nil, apperr.WithStatus(502, "语音服务未返回音色样本，请重试")
	}
	return map[string]any{
		"voice": map[string]any{"voiceId": binding.ID, "speed": binding.Speed, "pitch": binding.Pitch},
		"url":   audio["url"], "model": audio["model"], "speechModel": audio["model"], "usage": audio["usage"], "text": text,
		"usedBoundVoice": true, provider.RoleVoiceBindingKey: binding.Signature(),
	}, nil
}

func (e *Executor) generateSeedAudioCharacter(ctx context.Context, asset map[string]any, design, text string, speed, pitch float64, refs provider.SeedAudioReferences, sample bool) (map[string]any, error) {
	if str(asset["kind"]) != "character" || asset["archived"] == true {
		return nil, apperr.NotFound("角色不存在")
	}
	cfg := e.cfg()
	id := str(asset["seedAudioVoice"])
	if id != "" {
		if !slices.Contains(cfg.SeedAudioVoiceIDs(), id) {
			return nil, apperr.Conflict("这个 Seed-Audio 音色未在后台配置，请重新选择")
		}
	} else if len(refs.Audio)+len(refs.Images) == 0 {
		if uploaded, _ := asset["voiceSample"].(map[string]any); str(uploaded["url"]) != "" && str(uploaded["name"]) != provider.VoiceSampleName {
			refs.Audio = []string{str(uploaded["url"])}
		}
	}
	if !sample {
		return provider.GenerateSeedAudio(ctx, e.Client, cfg, e.MediaDir, text, id, speed, pitch, refs)
	}
	var prompt strings.Builder
	prompt.WriteString("生成一句干净、自然的角色人声样音，不加配乐、环境声、音效，不读出角色名及声音说明。\n")
	fmt.Fprintf(&prompt, "角色：%s。\n", str(asset["name"]))
	if design != "" {
		fmt.Fprintf(&prompt, "声音设定：%s。\n", design)
	}
	if accent := provider.VoiceDesignAccent(asset); accent != "" {
		fmt.Fprintf(&prompt, "角色口音设定：%s。按模型能支持的发音保留自然口音，不改写台词。\n", accent)
	}
	if len(refs.Audio) > 0 {
		prompt.WriteString("使用 @音频1 的人物音色。\n")
	}
	fmt.Fprintf(&prompt, "只念以下原文：“%s”", text)
	return provider.GenerateSeedAudio(ctx, e.Client, cfg, e.MediaDir, prompt.String(), id, speed, pitch, refs)
}

func applyVoiceDesign(asset, result map[string]any, jobID string) error {
	if str(asset["kind"]) != "character" || asset["archived"] == true {
		return apperr.NotFound("角色不存在")
	}
	if expected, ok := result[provider.RoleVoiceBindingKey].(string); ok && expected != provider.BoundRoleVoice(asset, str(result["speechModel"])).Signature() {
		return apperr.Conflict("角色音色已更改，已保留当前音色，请重新生成样音")
	}
	voice, _ := result["voice"].(map[string]any)
	if provider.IsSeedAudioModel(str(result["speechModel"])) {
		if str(result["url"]) == "" {
			return apperr.New("音色样本未生成")
		}
		if sample, _ := asset["voiceSample"].(map[string]any); result["seedAudioContent"] != true && (str(sample["url"]) == "" || str(sample["name"]) == provider.VoiceSampleName) {
			asset["voiceSample"] = map[string]any{"url": result["url"], "name": provider.VoiceSampleName}
		}
		asset["seedAudioPreview"] = map[string]any{"url": result["url"], "model": result["speechModel"], "voiceId": asset["seedAudioVoice"], "text": result["text"], "design": voice["voice"]}
		return nil
	}
	if str(voice["voiceId"]) == "" || str(result["url"]) == "" {
		return apperr.New("音色样本未生成")
	}
	delete(voice, "source")
	delete(voice, "model")
	asset["voiceSample"] = map[string]any{"url": result["url"], "name": provider.VoiceSampleName}
	previewInput := cloneMap(voice)
	previewInput["speechText"] = provider.VoiceSampleText
	asset["speechPreview"] = speechPreviewRecord(previewInput, map[string]any{"url": result["url"], "model": result["speechModel"]})
	if result["usedBoundVoice"] == true {
		return nil
	}
	asset["speechVoice"] = voice
	history, _ := asset["voiceHistory"].([]any)
	entry := domain.VoiceHistoryEntry{ID: jobID, Voice: voice, SavedAt: time.Now().UTC(), Source: "ai"}
	asset["voiceHistory"] = append([]any{entry}, history[:min(len(history), 11)]...)
	return nil
}
