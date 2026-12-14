package handler

// 白模预演（TrumanMap）节点的 AI 兼容层。
//
// 节点插件内部写死了参考项目的接口约定：
//   GET  /api/ai/models            文本模型列表
//   GET  /api/ai/media/models      图像/视频/语音模型列表
//   POST /api/ai/generate          SSE 流式文本生成
//   POST /api/ai/media/generate    媒体生成入队
//   POST /api/ai/media/tasks/status 任务状态
//   POST /api/ai/media/tasks/cancel 取消
//   POST /api/ai/media/price       报价
//
// 响应统一信封 { code, data, message }，前端代理把 /api/* 改写到 /qianapi/*。
// 本项目没有「按 provider 分区」的模型注册表，只有一个按套餐生效的模型配置，
// 所以这里把当前生效配置摊平成节点认识的形状；不存在的 providerId 一律取默认。

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

// AIGatewayHandler 给白模预演节点提供模型清单与生成入口。
type AIGatewayHandler struct {
	rt      *provider.Runtime
	db      *gorm.DB
	billing *BillingHandler
	jobs    *JobHandler

	// 媒体抽帧（/ai/scene/from-video 用）。由 SetMedia 注入；
	// 没注入时只有这条链路报「未配置」，其余 /ai/* 接口不受影响。
	mediaDir string
	ffmpeg   string
	ffprobe  string
}

func NewAIGatewayHandler(rt *provider.Runtime, db *gorm.DB) *AIGatewayHandler {
	return &AIGatewayHandler{rt: rt, db: db}
}

func (h *AIGatewayHandler) SetBilling(b *BillingHandler) { h.billing = b }
func (h *AIGatewayHandler) SetJobs(j *JobHandler)        { h.jobs = j }

func (h *AIGatewayHandler) modelAccess(userID string) (*provider.Config, map[string][]string) {
	base := h.rt.Get()
	if base == nil {
		return nil, nil
	}
	ent := billing.DefaultEntitlements()
	var pricing map[string]any
	if h.billing != nil {
		ent = h.billing.EntitlementsOf(&model.User{ID: userID})
		if ent.Source != "admin" && h.billing.enabled && base.Mode == "live" {
			pricing = h.billing.generationPricing(h.billing.pricing.Load(), base)
		}
	}
	cfg := generationConfig(base, ent, pricing, "canvas")
	if pricing != nil {
		// A non-nil empty list means the account has no priced text options.
		cfg.TextModels = append([]string{}, cfg.TextModels...)
		cfg.ImageModels = append([]string{}, cfg.ImageModels...)
		cfg.SpeechModels = append([]string{}, cfg.SpeechModels...)
	}
	return cfg, billing.VideoOptions(pricing, ent, base, "canvas")
}

// 节点侧把 providerId 当命名空间用；本项目只有一个网关，统一返回同一个 id。
const gatewayProviderID = "qianfilm"

// 节点标签：参考项目的模型选择器直接展示 providerLabel。
const gatewayProviderLabel = "千影"

// protocol 决定节点走哪条 SDK 通路，本项目统一按 OpenAI Chat Completions 兼容。
const gatewayProtocol = "openai-completions"

// Models GET /ai/models
//
// 节点侧 readNodeModels 的硬约束（packages/nodeScaffold/src/modelCatalog.ts）：
//
//	response.ok && result.code === 200 && Array.isArray(result.data)
//
// 即 data 必须是模型数组本身，不是 { models, providers } 包装。
// 每项字段见 NodeAiModel：providerId / providerLabel / modelId / label / protocol。
func (h *AIGatewayHandler) Models(c *gin.Context) {
	cfg, _ := h.modelAccess(middleware.UserID(c))
	models := []gin.H{}
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		models = append(models, gin.H{
			"providerId":      gatewayProviderID,
			"providerLabel":   gatewayProviderLabel,
			"modelId":         id,
			"label":           id,
			"protocol":        gatewayProtocol,
			"contextWindow":   128000,
			"maxOutputTokens": cfg.TextMaxTokens,
		})
	}
	if cfg != nil {
		text := cfg.TextModels
		if text == nil {
			text = configuredModelIDs(cfg, "text")
		}
		for _, id := range text {
			add(id)
		}
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": models})
}

// MediaModels GET /ai/media/models —— 同上，data 必须是 MediaModel[]。
func (h *AIGatewayHandler) MediaModels(c *gin.Context) {
	cfg, videoOptions := h.modelAccess(middleware.UserID(c))
	models := []gin.H{}
	if cfg != nil {
		images := cfg.ImageModels
		if images == nil {
			images = configuredModelIDs(cfg, "image")
		}
		for _, imageModel := range images {
			sizes := providerChoice("image", provider.UpstreamModel{ID: imageModel}).Sizes
			models = append(models, gin.H{
				"providerId":    gatewayProviderID,
				"providerLabel": gatewayProviderLabel,
				"modelId":       imageModel,
				"label":         imageModel,
				"type":          "image",
				"imageSizes":    sizes,
				"supportsPrice": true,
			})
		}
		for _, vm := range configuredModelIDs(cfg, "video") {
			resolutions := videoOptions[vm]
			if len(resolutions) == 0 {
				continue
			}
			bounds := provider.CatalogVideoDuration(vm)
			durations := []int{}
			for second := bounds[0]; second <= bounds[1]; second++ {
				durations = append(durations, second)
			}
			models = append(models, gin.H{
				"providerId":    gatewayProviderID,
				"providerLabel": gatewayProviderLabel,
				"modelId":       vm,
				"label":         vm,
				"type":          "video",
				// 时长与分辨率是成对约束，节点按这张表禁用不合法的组合。
				"durationResolutionMap": []gin.H{{
					"duration":   durations,
					"resolution": resolutions,
				}},
				"supportsPrice": true,
			})
		}
		speech := cfg.SpeechModels
		if speech == nil {
			speech = configuredModelIDs(cfg, "speech")
		}
		if len(speech) > 0 {
			voices := make([]gin.H, 0, len(cfg.SpeechVoices))
			for _, v := range cfg.SpeechVoices {
				if v == "" {
					continue
				}
				voices = append(voices, gin.H{"title": v, "voice": v})
			}
			for _, speechModel := range speech {
				models = append(models, gin.H{
					"providerId":    gatewayProviderID,
					"providerLabel": gatewayProviderLabel,
					"modelId":       speechModel,
					"label":         speechModel,
					"type":          "audio",
					"voices":        voices,
					"supportsPrice": true,
				})
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": models})
}

// Price 报价：节点在生成前会问一次，这里回「本项目按积分计费，单价由报价接口决定」。
func (h *AIGatewayHandler) Price(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{
		"currency": "credits",
		"items":    []gin.H{},
		"note":     "千影按积分计费，实际扣费以任务创建时的报价为准",
	}})
}

// Generate 文本生成：见 aigen.go（兼容节点插件的 SSE 与画布面板的 JSON 两种形状）。

func (h *AIGatewayHandler) MediaGenerate(c *gin.Context) {
	c.JSON(http.StatusNotImplemented, gin.H{
		"code":    501,
		"message": "白模预演的 AI 生成尚未接入千影网关",
	})
}

func (h *AIGatewayHandler) MediaTaskStatus(c *gin.Context) {
	apperr.Fail(c, apperr.NotFound("任务不存在"))
}

func (h *AIGatewayHandler) MediaTaskCancel(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok"})
}

// Settings 节点偶尔会读设置（个性化/记忆），返回空对象即可。
func (h *AIGatewayHandler) Settings(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{}})
}

// Skills 技能列表，暂无。
func (h *AIGatewayHandler) Skills(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": []gin.H{}})
}

// Tools 工具列表，暂无。
func (h *AIGatewayHandler) Tools(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": []gin.H{}})
}

// Nodes 返回已安装的节点插件清单（节点宿主自己也会请求）。
func (h *AIGatewayHandler) Nodes(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": []gin.H{{
		"name":    "trumanMap",
		"url":     "/nodes/trumanMap.umd.js",
		"enabled": true,
		"version": "0.16.47",
	}}})
}
