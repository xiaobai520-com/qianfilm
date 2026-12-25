package handler

import (
	"fmt"
	"slices"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/canvas"
	"qianfilm/internal/provider"
)

func hasWorkspaceModelPolicy(cfg *provider.Config, workspace string) bool {
	for _, kind := range []string{"text", "image", "video", "speech"} {
		if cfg.WorkspaceModelPolicy(workspace, kind).Configured() {
			return true
		}
	}
	return false
}

func applyWorkspaceModels(cfg, base *provider.Config, ent billing.Entitlements, workspace string) {
	for _, item := range []struct {
		kind   string
		model  *string
		models *[]string
	}{
		{"text", &cfg.TextModel, &cfg.TextModels}, {"image", &cfg.ImageModel, &cfg.ImageModels},
		{"video", &cfg.VideoModel, &cfg.VideoModels}, {"speech", &cfg.SpeechModel, &cfg.SpeechModels},
	} {
		policy := base.WorkspaceModelPolicy(workspace, item.kind)
		if !policy.Configured() {
			continue
		}
		granted := ent.ModelsFor(item.kind)
		available := append([]string{}, (*item.models)...)
		if len(policy.Models) > 0 {
			available = append([]string{}, policy.Models...)
		} else if len(granted) == 0 && policy.Model != "" && !slices.Contains(available, policy.Model) {
			available = append(available, policy.Model)
		}
		available = slices.DeleteFunc(available, func(model string) bool {
			return !ent.AllowsModel(item.kind, model) || (item.kind == "video" && !base.VideoModelEnabled(model))
		})
		chosen := policy.Model
		if !slices.Contains(available, chosen) {
			chosen = *item.model
		}
		if !slices.Contains(available, chosen) {
			chosen = ""
			if len(available) > 0 {
				chosen = available[0]
			}
		}
		if item.kind == "speech" && chosen != "" && chosen != *item.model {
			cfg.SelectSpeechModel(chosen)
			if chosen == base.SpeechModel {
				cfg.SpeechGatewayModel = base.SpeechGatewayModel
			}
		}
		*item.model, *item.models = chosen, available
	}
}

func checkWorkspaceModel(cfg *provider.Config, workspace, kind, model string) error {
	if err := cfg.CheckModelPlatform(kind, model); err != nil {
		return err
	}
	policy := cfg.WorkspaceModelPolicy(workspace, kind)
	if !policy.Configured() || (model != "" && (len(policy.Models) == 0 || slices.Contains(policy.Models, model))) {
		return nil
	}
	if model == "" {
		return apperr.Forbidden("当前创作模式和套餐没有可用模型，请检查模型设置")
	}
	return apperr.Forbidden(fmt.Sprintf("当前创作模式未开放模型「%s」，请重新选择", model))
}

func workspaceModelsAllowed(cfg *provider.Config, workspace, kind string, models []string) []string {
	policy := cfg.WorkspaceModelPolicy(workspace, kind)
	if len(policy.Models) == 0 {
		return models
	}
	return slices.DeleteFunc(slices.Clone(models), func(model string) bool { return !slices.Contains(policy.Models, model) })
}

func checkWorkspaceJobModels(cfg *provider.Config, workspace string, project map[string]any, kind string, input map[string]any) error {
	if kind == "canvas-node" || kind == "batch" {
		targets, _ := input["targets"].([]any)
		for _, raw := range targets {
			target, _ := raw.(map[string]any)
			op := strOfMap(target[canvas.TargetOperation])
			if op == "image-upscale" {
				continue
			}
			if op == "canvas-prompt-reverse" {
				if err := cfg.CheckModelPlatform("text", provider.CanvasPromptReverseModel); err != nil {
					return err
				}
				continue
			}
			if err := checkWorkspaceTarget(cfg, workspace, strOfMap(target["kind"]), target, kind == "canvas-node"); err != nil {
				return err
			}
		}
		return nil
	}
	if kind == provider.VoiceDesignJob {
		if err := checkWorkspaceModel(cfg, workspace, "speech", cfg.SpeechModel); err != nil {
			return err
		}
		asset, _ := provider.VoiceDesignCharacter(project, strOfMap(input["assetId"]))
		if provider.IsSeedAudioModel(cfg.SpeechModel) || provider.BoundRoleVoice(asset, cfg.SpeechModel).ID != "" {
			return nil
		}
		return checkWorkspaceModel(cfg, workspace, "text", cfg.TextModel)
	}
	return checkWorkspaceTarget(cfg, workspace, kind, input, false)
}

func checkWorkspaceTarget(cfg *provider.Config, workspace, task string, target map[string]any, canvasNode bool) error {
	model := strOfMap(target["model"])
	if provider.IsCanvasTextJob(task) && task != provider.CanvasStructureJob {
		return cfg.CheckModelPlatform("text", cfg.TextModel)
	}
	switch task {
	case "image", "shot-image":
		return checkWorkspaceModel(cfg, workspace, "image", orDefault(model, cfg.ImageModel))
	case "speech":
		if !canvasNode {
			model = ""
		}
		return checkWorkspaceModel(cfg, workspace, "speech", orDefault(model, cfg.SpeechModel))
	case "outline", "summary", "rewrite", "next-episode", "assets", "shots", "shot-layout", "shot-links", "text", provider.CanvasStructureJob:
		if !canvasNode {
			model = ""
		}
		return checkWorkspaceModel(cfg, workspace, "text", orDefault(model, cfg.TextModel))
	}
	return nil
}

func availablePlatformModels(cfg *provider.Config, kind string, models []string) []string {
	return slices.DeleteFunc(slices.Clone(models), func(model string) bool { return !cfg.ModelPlatformAvailable(kind, model) })
}

func applyAvailablePlatformDefaults(cfg *provider.Config) {
	for _, selection := range []struct {
		kind    string
		current *string
		models  *[]string
	}{
		{"text", &cfg.TextModel, &cfg.TextModels}, {"image", &cfg.ImageModel, &cfg.ImageModels},
		{"speech", &cfg.SpeechModel, &cfg.SpeechModels},
	} {
		*selection.models = availablePlatformModels(cfg, selection.kind, *selection.models)
		if cfg.ModelPlatformAvailable(selection.kind, *selection.current) {
			continue
		}
		chosen := ""
		if len(*selection.models) > 0 {
			chosen = (*selection.models)[0]
		}
		if selection.kind == "speech" && chosen != *selection.current {
			cfg.SpeechGatewayModel = ""
		}
		*selection.current = chosen
	}
}
