package billing

import (
	"slices"

	"qianfilm/internal/canvas"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

const AllPricingModels = "*"

// PricingFeature describes an action an administrator can price. LegacyKind is
// the shared price used before that action had its own rule.
type PricingFeature struct {
	Kind       string `json:"kind"`
	Label      string `json:"label"`
	ModelKind  string `json:"modelKind"`
	Workspace  string `json:"workspace,omitempty"`
	LegacyKind string `json:"legacyKind,omitempty"`
}

var pricingFeatures = []PricingFeature{
	{Kind: "outline", Label: "生成故事大纲", ModelKind: "text", Workspace: "story"},
	{Kind: "summary", Label: "生成剧情摘要", ModelKind: "text", Workspace: "story", LegacyKind: "outline"},
	{Kind: "rewrite", Label: "改编 / 优化剧本", ModelKind: "text", Workspace: "story"},
	{Kind: "next-episode", Label: "续写下一集", ModelKind: "text", Workspace: "story", LegacyKind: "outline"},
	{Kind: "assets", Label: "识别角色、场景和道具", ModelKind: "text", Workspace: "story"},
	{Kind: "shots", Label: "生成分镜", ModelKind: "text", Workspace: "story"},
	{Kind: "shot-layout", Label: "重新划分镜头", ModelKind: "text", Workspace: "story", LegacyKind: "shots"},
	{Kind: "shot-links", Label: "识别镜头资产", ModelKind: "text", Workspace: "story", LegacyKind: "shots"},
	{Kind: "image", Label: "生成图片 / 资产图默认价", ModelKind: "image"},
	{Kind: "character-image", Label: "生成角色形象", ModelKind: "image", Workspace: "story", LegacyKind: "image"},
	{Kind: "scene-image", Label: "生成场景图", ModelKind: "image", Workspace: "story", LegacyKind: "image"},
	{Kind: "prop-image", Label: "生成道具图", ModelKind: "image", Workspace: "story", LegacyKind: "image"},
	{Kind: "image-reference", Label: "参考图生成资产", ModelKind: "image", Workspace: "story", LegacyKind: "image"},
	{Kind: "scene-views", Label: "生成场景多视角", ModelKind: "image", Workspace: "story", LegacyKind: "image"},
	{Kind: "scene-overhead", Label: "生成场景俯视图", ModelKind: "image", Workspace: "story", LegacyKind: "image"},
	{Kind: "shot-image", Label: "生成分镜图 / 首帧", ModelKind: "image", Workspace: "story"},
	{Kind: "video", Label: "生成视频", ModelKind: "video"},
	{Kind: "speech", Label: "语音合成 / 配音默认价", ModelKind: "speech"},
	{Kind: "speech-dialogue", Label: "台词配音", ModelKind: "speech", Workspace: "story", LegacyKind: "speech"},
	{Kind: "speech-narration", Label: "旁白配音", ModelKind: "speech", Workspace: "story", LegacyKind: "speech"},
	{Kind: "speech-preview", Label: "角色音色试听", ModelKind: "speech", Workspace: "story", LegacyKind: "speech"},
	{Kind: provider.VoiceDesignJob, Label: "AI 音色设计 · 设计方案", ModelKind: "text", Workspace: "story", LegacyKind: "rewrite"},
	{Kind: "voice-design-sample", Label: "AI 音色设计 · 合成样音", ModelKind: "speech", Workspace: "story", LegacyKind: "speech"},
	{Kind: "text", Label: "文本节点生成", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: "canvas-prompt-reverse", Label: "提示词反推", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: "canvas-shot-breakdown", Label: "剧本拆分镜", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: "image-edit", Label: "图片区域修改", ModelKind: "image", Workspace: "canvas", LegacyKind: "image"},
	{Kind: "image-upscale", Label: "图片高清放大（Real-ESRGAN）", ModelKind: "image", Workspace: "canvas", LegacyKind: "image"},
	{Kind: "image-angle", Label: "图片多角度生成", ModelKind: "image", Workspace: "canvas", LegacyKind: "image"},
	{Kind: "canvas-storyboard-image", Label: "画布分镜图 / 封面", ModelKind: "image", Workspace: "canvas", LegacyKind: "image"},
	{Kind: "canvas-timeline-dubbing", Label: "剪辑整片配音", ModelKind: "speech", Workspace: "canvas", LegacyKind: "speech"},
	{Kind: provider.CanvasSubtitleTranslateJob, Label: "剪辑字幕翻译", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: provider.CanvasStructureJob, Label: "AI 搭画布", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: provider.CanvasPromptOptimizeJob, Label: "优化提示词", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: model.JobInlineCanvasText, Label: "画布 AI 对话", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: CanvasAgentPricing, Label: "白模预演 Agent", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: DirectorVideoPricing, Label: "3D 导演台 · 视频分析", ModelKind: "text", Workspace: "canvas", LegacyKind: "rewrite"},
	{Kind: provider.DirectorImageJob, Label: "3D 导演台 · AI 识图", ModelKind: "text", Workspace: "canvas"},
}

const (
	CanvasAgentPricing   = "canvas-agent"
	DirectorVideoPricing = "director-video-analysis"
)

func PricingFeatures() []PricingFeature { return slices.Clone(pricingFeatures) }

// HasModelPrice reports whether any feature in this category has an active
// price for the model, including a uniform or inherited price. Pricing by
// fallback to another model does not count as a configured price here.
func HasModelPrice(pricing map[string]any, modelKind, model, workspace string, resolutions []string) bool {
	rules := RulesOf(pricing)
	now := stamp()
	if modelKind != "video" {
		resolutions = []string{""}
	}
	for _, feature := range pricingFeatures {
		if feature.ModelKind != modelKind || (feature.Workspace != "" && workspaceRank(feature.Workspace, workspace) < 0) {
			continue
		}
		for _, resolution := range resolutions {
			rule := matchRule(rules, feature.Kind, model, resolution, workspace)
			if rule == nil && feature.LegacyKind != "" {
				rule = matchRule(rules, feature.LegacyKind, model, resolution, workspace)
			}
			if activeRate(rule, now) {
				return true
			}
		}
	}
	return false
}

func pricingWorkspaceLabel(workspace string) string {
	switch workspace {
	case "whole":
		return "整剧"
	case "episodic":
		return "逐集"
	case "canvas":
		return "画布"
	default:
		return "整剧 / 逐集"
	}
}

func pricingFeatureOf(kind string) PricingFeature {
	for _, feature := range pricingFeatures {
		if feature.Kind == kind {
			return feature
		}
	}
	return PricingFeature{}
}

func jobPricingFeature(kind, task string, project, target map[string]any) string {
	if kind == "canvas-node" {
		if feature := strOf(target[canvas.TargetOperation]); feature != "" {
			return feature
		}
		return task
	}
	if kind == model.JobInlineCanvasText {
		switch strOf(target["feature"]) {
		case CanvasAgentPricing:
			return CanvasAgentPricing
		case DirectorVideoPricing:
			return DirectorVideoPricing
		}
	}
	switch task {
	case "image":
		if target["sceneOverhead"] == true {
			return "scene-overhead"
		}
		if intVal(target["sceneViewCount"]) > 0 {
			return "scene-views"
		}
		if strOf(target["imageReferenceMode"]) != "" {
			return "image-reference"
		}
		// Library jobs keep using the shared asset image price.
		if strOf(project["creationMode"]) != "" {
			assets, _ := project["assets"].([]any)
			id := strOf(target["assetId"])
			for _, raw := range assets {
				asset, _ := raw.(map[string]any)
				if strOf(asset["id"]) != id || id == "" {
					continue
				}
				switch strOf(asset["kind"]) {
				case "character":
					return "character-image"
				case "scene":
					return "scene-image"
				case "prop":
					return "prop-image"
				}
				break
			}
		}
	case "speech":
		if kind == provider.VoiceDesignJob {
			return "voice-design-sample"
		}
		if target["narration"] == true {
			return "speech-narration"
		}
		if strOf(target["lineId"]) != "" {
			return "speech-dialogue"
		}
		if strOf(target["assetId"]) != "" {
			return "speech-preview"
		}
	}
	return task
}
