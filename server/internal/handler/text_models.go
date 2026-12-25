package handler

import (
	"net/http"
	"slices"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func textModelOptions(base *provider.Config, ent billing.Entitlements, pricing map[string]any, workspace string) []string {
	if !generationConfig(base, ent, pricing, workspace).TextReady() {
		return []string{}
	}
	if base.TextProvider == provider.BeatAPIProvider {
		models := configuredModelIDs(base, "text")
		allowed := slices.DeleteFunc(slices.Clone(models), func(model string) bool { return !ent.AllowsModel("text", model) })
		return availablePlatformModels(base, "text", workspaceModelsAllowed(base, workspace, "text", allowed))
	}
	candidates := ent.Models.Text
	if len(candidates) == 0 {
		candidates = configuredModelIDs(base, "text")
	}
	if len(candidates) == 0 && strings.TrimSpace(base.TextModel) != "" {
		// 网关清单拉不到时至少保留站点默认模型，不能让整剧/逐集突然没有可选模型。
		candidates = []string{strings.TrimSpace(base.TextModel)}
	}
	// Pricing is a billing concern, not an availability signal. If a package
	// grants a model but its exact price row is missing yet, the quote falls
	// back to the task's default text price instead of hiding the model.
	return availablePlatformModels(base, "text", workspaceModelsAllowed(base, workspace, "text", append([]string{}, candidates...)))
}

func projectModelForTextJob(creationMode, model, kind string) string {
	if creationMode == "canvas" {
		return ""
	}
	switch kind {
	case "outline", "summary", "rewrite", "next-episode", "assets", "shots", "shot-layout", "shot-links":
		return strings.TrimSpace(model)
	}
	return ""
}

func checkProjectTextModel(base *provider.Config, ent billing.Entitlements, pricing map[string]any, model string) error {
	if !ent.AllowsModel("text", model) {
		return apperr.WithStatus(http.StatusForbidden, "当前套餐未开放文本模型「"+model+"」，请在项目配置中重新选择")
	}
	if !slices.Contains(textModelOptions(base, ent, pricing, "story"), model) {
		return apperr.Conflict("文本模型「" + model + "」当前无法用于整剧或逐集，请重新选择或检查后台模型与计价")
	}
	return nil
}

func applyCanvasAgentModel(cfg *provider.Config, input map[string]any) error {
	model := strings.TrimSpace(strOf(input["model"]))
	if model == "" {
		return nil
	}
	if !slices.Contains(cfg.TextModels, model) {
		return apperr.Forbidden("当前画布无法使用文本模型「" + model + "」，请重新选择")
	}
	cfg.TextModel = model
	return nil
}

func (h *BillingHandler) validateProjectTextSelection(user *model.User, model string) error {
	if h == nil || h.cfg() == nil {
		return apperr.WithStatus(http.StatusServiceUnavailable, "文本模型服务暂不可用")
	}
	base := h.cfg()
	ent := h.EntitlementsOf(user)
	var pricing map[string]any
	if h.enabled && base.Mode == "live" && ent.Source != "admin" {
		pricing = h.generationPricing(h.pricing.Load(), base)
	}
	return checkProjectTextModel(base, ent, pricing, model)
}

func (h *BillingHandler) validateProjectImageSelection(user *model.User, model string) error {
	if h == nil || h.cfg() == nil {
		return apperr.WithStatus(http.StatusServiceUnavailable, "图片模型服务暂不可用")
	}
	base := h.cfg()
	if err := checkWorkspaceModel(base, "story", "image", model); err != nil {
		return err
	}
	ent := h.EntitlementsOf(user)
	if !ent.AllowsModel("image", model) {
		return apperr.WithStatus(http.StatusForbidden, "当前套餐未开放图片模型「"+model+"」，请在项目配置中重新选择")
	}
	allowed := configuredModelIDs(base, "image")
	if len(allowed) == 0 {
		allowed = []string{base.ImageModel}
	}
	if !slices.Contains(allowed, model) {
		return apperr.Conflict("图片模型「" + model + "」当前不可用，请重新选择或检查后台模型配置")
	}
	return nil
}

func (h *BillingHandler) validateProjectVideoSelection(user *model.User, model, mode string) error {
	if h == nil || h.cfg() == nil {
		return apperr.WithStatus(http.StatusServiceUnavailable, "视频模型服务暂不可用")
	}
	base := h.cfg()
	ent := h.EntitlementsOf(user)
	var pricing map[string]any
	if h.enabled && base.Mode == "live" && ent.Source != "admin" {
		pricing = h.generationPricing(h.pricing.Load(), base)
	}
	options := videoOptionsForWorkspace(pricing, base, ent, mode)
	if len(options[model]) == 0 {
		return apperr.Forbidden("当前创作模式下不可使用视频模型「" + model + "」，请重新选择")
	}
	return nil
}
