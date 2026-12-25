package handler

import (
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
)

type pricingPreviewInput struct {
	Workspace  string `json:"workspace"`
	Plan       string `json:"plan"`
	Feature    string `json:"feature"`
	Model      string `json:"model"`
	Resolution string `json:"resolution"`
	Seconds    int    `json:"seconds"`
}

type pricingPreviewOption struct {
	Model       string   `json:"model"`
	Reason      string   `json:"reason,omitempty"`
	Resolutions []string `json:"resolutions,omitempty"`
}

func (h *BillingHandler) AdminPricingPreview(c *gin.Context) {
	if err := h.admin(middleware.CurrentUser(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	var in pricingPreviewInput
	if c.ShouldBindJSON(&in) != nil || !slices.Contains([]string{"story", "whole", "episodic", "canvas"}, in.Workspace) {
		apperr.Fail(c, apperr.New("请选择有效的创作模式"))
		return
	}
	features := billing.PricingFeatures()
	index := slices.IndexFunc(features, func(feature billing.PricingFeature) bool { return feature.Kind == in.Feature })
	if index < 0 || in.Seconds < 0 || in.Seconds > 600 {
		apperr.Fail(c, apperr.New("试算功能或时长无效"))
		return
	}
	ent, err := h.previewEntitlements(in.Plan)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	base := h.cfg()
	pricing := h.generationPricing(h.pricing.Load(), base)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, generationPricingPreview(base, ent, pricing, features[index], in))
}

func (h *BillingHandler) previewEntitlements(key string) (billing.Entitlements, error) {
	var ent billing.Entitlements
	err := h.Transaction(func(tx *sql.Tx) error {
		if key == "" || key == "free" {
			ent = billing.ParseEntitlements(h.store.Policy(tx)["freeEntitlements"])
			return nil
		}
		for _, group := range billing.BenefitGroups(h.store.Products(tx, true)) {
			kind := strOfMap(group["kind"])
			if strOfMap(group["key"]) == key && (kind == "membership" || kind == "team" || kind == "partner") {
				ent = billing.ParseEntitlements(group["entitlements"])
				return nil
			}
		}
		return apperr.NotFound("套餐不存在")
	})
	return ent, err
}

func generationPricingPreview(base *provider.Config, ent billing.Entitlements, pricing map[string]any, feature billing.PricingFeature, in pricingPreviewInput) gin.H {
	cfg := generationConfig(base, ent, pricing, in.Workspace)
	defaults := map[string]string{"text": cfg.TextModel, "image": cfg.ImageModel, "video": cfg.VideoModel, "speech": cfg.SpeechModel}
	defaultModel := defaults[feature.ModelKind]
	models, fixed := pricingFeatureModels(base)[feature.Kind]
	if fixed {
		defaultModel = models[0]
	} else {
		models = configuredModelIDs(base, feature.ModelKind)
		if feature.Kind == "image-angle" && cfg.CanvasAngleImageModel != "" {
			defaultModel = cfg.CanvasAngleImageModel
		}
		if feature.Kind == "image-edit" && cfg.CanvasElementEditModel != "" {
			defaultModel = cfg.CanvasElementEditModel
		}
	}
	options := []pricingPreviewOption{}
	for _, id := range slices.Concat([]string{defaultModel}, models, ent.ModelsFor(feature.ModelKind)) {
		if id == "" || (fixed && id != defaultModel) || slices.ContainsFunc(options, func(option pricingPreviewOption) bool { return option.Model == id }) {
			continue
		}
		option := pricingPreviewOption{Model: id}
		switch {
		case in.Workspace == "canvas" && !ent.Features.Canvas:
			option.Reason = "当前套餐未开放画布"
		case !fixed && !ent.AllowsModel(feature.ModelKind, id):
			option.Reason = "当前套餐未开放此模型"
		case !fixed && checkWorkspaceModel(base, in.Workspace, feature.ModelKind, id) != nil:
			option.Reason = "当前创作模式未开放此模型"
		case base.CheckModelPlatform(feature.ModelKind, id) != nil:
			option.Reason = base.CheckModelPlatform(feature.ModelKind, id).Error()
		case feature.ModelKind == "video" && !base.VideoModelEnabled(id):
			option.Reason = "模型服务未启用此模型"
		case !fixed && len(ent.ModelsFor(feature.ModelKind)) == 0 && !slices.Contains(models, id):
			option.Reason = "模型服务未启用此模型"
		case feature.ModelKind == "video":
			for _, res := range cfg.VideoModelResolutions(id) {
				if ent.AllowsResolution(res) {
					option.Resolutions = append(option.Resolutions, res)
				}
			}
			if len(option.Resolutions) == 0 {
				option.Reason = "没有符合套餐限制的清晰度"
			}
		}
		options = append(options, option)
	}
	result := gin.H{"models": options, "defaultModel": defaultModel, "limits": ent.Limits}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = defaultModel
	}
	idx := slices.IndexFunc(options, func(option pricingPreviewOption) bool { return option.Model == model })
	if idx < 0 {
		result["reason"] = "当前模型未配置或不可用"
		return result
	}
	result["model"] = model
	if options[idx].Reason != "" {
		result["reason"] = options[idx].Reason
		return result
	}
	resolution := ""
	seconds := 0
	if feature.ModelKind == "video" {
		resolution = strings.ToLower(strings.TrimSpace(in.Resolution))
		if resolution == "" {
			_, resolution = provider.ResolveVideoSelection(map[string]any{"model": model}, cfg)
			if !slices.Contains(options[idx].Resolutions, resolution) {
				resolution = options[idx].Resolutions[0]
			}
		}
		result["resolution"] = resolution
		if !slices.Contains(options[idx].Resolutions, resolution) {
			result["reason"] = "模型或套餐不支持此清晰度"
			return result
		}
		if cfg.Mode == "live" {
			if err := cfg.ValidateVideoSelection(model, resolution); err != nil {
				result["reason"] = err.Error()
				return result
			}
		}
		seconds = in.Seconds
		if seconds == 0 {
			seconds = 15
		}
		bounds := provider.CatalogVideoDurationFor(cfg, model)
		result["duration"] = bounds
		if seconds < bounds[0] || seconds > bounds[1] {
			result["reason"] = fmt.Sprintf("该模型支持 %d–%d 秒", bounds[0], bounds[1])
			return result
		}
	}
	if cfg.Mode == "live" && feature.Kind != "image-upscale" {
		selected := *cfg
		switch feature.ModelKind {
		case "text":
			selected.TextModel = model
		case "image":
			selected.ImageModel = model
		case "speech":
			selected.SelectSpeechModel(model)
		case "video":
			selected = *cfg.ForVideoModel(model)
			selected.VideoModel, selected.VideoResolution = model, resolution
		}
		if err := selected.AssertReady(feature.ModelKind); err != nil {
			result["reason"] = err.Error()
			return result
		}
	}
	price := billing.ResolveGenerationRate(billing.RulesOf(pricing), feature.Kind, model, resolution, in.Workspace, cfg.ImageModel)
	if !price.Active() {
		result["reason"] = "当前模式没有可用价目，请先设置计价"
		return result
	}
	result["rule"], result["pricedAs"] = price.Rule, price.PricedAs
	if price.Rule["inputPerThousand"] == nil {
		credits := billing.GenerationBaseCredits(price.Rule, seconds, 0)
		if credits > 10000000 {
			result["reason"] = "单项任务积分超过允许上限"
		} else {
			result["credits"] = credits
		}
	}
	return result
}
