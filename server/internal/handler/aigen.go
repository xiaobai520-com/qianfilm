package handler

// /ai/generate 为白模预演节点插件提供 Agent SSE 协议。
// 画布结构和提示词优化使用项目任务及积分结算。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

type aiGenerateRequest struct {
	Model      string          `json:"model"`
	ProviderID string          `json:"providerId"`
	ModelID    string          `json:"modelId"`
	Context    *aiNodeContext  `json:"context"`
	Directory  string          `json:"directory"`
	References json.RawMessage `json:"references"`
	RequestID  string          `json:"requestId"`
}

// aiNodeContext pi-ai 的 Context：systemPrompt + messages + tools。
//
// tools 这里**不透传**：本项目的文本网关是「一个 OpenAI 兼容端点」，
// function calling 的支持度取决于上游通道，而节点插件的工具调用需要完整的
// tool_calls 往返协议（由 /singleAgent/* 那条链路负责）。/ai/generate 只做
// 纯文本生成，遇到带 tools 的请求就把工具说明折进 system，让模型用自然语言
// 回答 —— 比直接 500 强，也比假装支持工具强。
type aiNodeContext struct {
	SystemPrompt string           `json:"systemPrompt"`
	Messages     []map[string]any `json:"messages"`
	Tools        json.RawMessage  `json:"tools"`
}

// messageText 把 pi-ai 的 content 摊平成纯文本。
//
// content 可能是字符串，也可能是 [{type:"text",text},{type:"image",data,mimeType}]。
// 图片在纯文本链路里没法用，折成一句占位，至少不让上下文断掉。
func messageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			part, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch part["type"] {
			case "text":
				if s, ok := part["text"].(string); ok {
					parts = append(parts, s)
				}
			case "image":
				parts = append(parts, "[附图]")
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

// normalizeMessages 统一成 OpenAI 的 [{role, content:string}]。
//
// 只保留 user / system / assistant 的文本；toolResult 之类的角色直接丢弃
// （纯文本链路没有工具往返，留着会让上游报角色不合法）。
func normalizeMessages(raw []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		role, _ := item["role"].(string)
		if role != "user" && role != "system" && role != "assistant" {
			continue
		}
		text := strings.TrimSpace(messageText(item["content"]))
		if text == "" {
			continue
		}
		out = append(out, map[string]any{"role": role, "content": text})
	}
	return out
}

// Generate POST /ai/generate
func (h *AIGatewayHandler) Generate(c *gin.Context) {
	var req aiGenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}
	if req.Context == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusGone, "请刷新页面，画布 AI 已改用积分计费任务"))
		return
	}

	cfg := h.effectiveModel(middleware.UserID(c), firstNonEmpty(req.ModelID, req.Model))
	if cfg == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "文本模型未配置，请到后台「服务商配置」填写文本模型"))
		return
	}

	h.generateSSE(c, cfg, &req)
}

// effectiveModel 取生效配置，并允许请求指定模型。
//
// 关键：**必须拷贝一份再改 TextModel**。Config 是 Runtime 里的不可变快照，
// 就地改字段会污染全局（下一个用户的所有请求都变成这个模型），且并发下有撕裂读风险。
func (h *AIGatewayHandler) effectiveModel(userID, modelID string) *provider.Config {
	base, _ := h.modelAccess(userID)
	if base == nil {
		return nil
	}
	cfg := *base
	if strings.TrimSpace(modelID) != "" {
		cfg.TextModel = strings.TrimSpace(modelID)
	}
	if cfg.TextModel == "" || (cfg.TextModels != nil && !slices.Contains(cfg.TextModels, cfg.TextModel)) {
		return nil
	}
	return &cfg
}

// firstChoiceText 取 choices[0].message.content。
func firstChoiceText(resp map[string]any) string {
	choices, _ := resp["choices"].([]any)
	if len(choices) == 0 {
		return ""
	}
	first, _ := choices[0].(map[string]any)
	msg, _ := first["message"].(map[string]any)
	text, _ := msg["content"].(string)
	return text
}

// generateSSE 按节点插件期望的事件协议回流。
//
// 事件形状（packages/nodes/trumanMap/src/nodeAi.ts 消费）：
//
//	{ type:"text",      delta:"..." }
//	{ type:"reasoning", delta:"..." }            ← 可选，思维链
//	{ type:"done",      message: AssistantMessage }
//	{ type:"error",     message:"..." }
//
// done 里的 AssistantMessage 必须带 role/content/api/provider/model/usage/stopReason/timestamp，
// 缺字段节点会报「AI 返回的消息不完整」。
func (h *AIGatewayHandler) generateSSE(c *gin.Context, cfg *provider.Config, req *aiGenerateRequest) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Minute)
	defer cancel()
	messages := normalizeMessages(req.Context.Messages)
	if strings.TrimSpace(req.Context.SystemPrompt) != "" {
		messages = append([]map[string]any{{"role": "system", "content": req.Context.SystemPrompt}}, messages...)
	}
	if len(messages) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请提供对话内容"})
		return
	}
	// 工具说明折进 system：本入口不做 function calling 往返。
	if len(req.Context.Tools) > 2 {
		note := "（当前通道不支持结构化工具调用。若你需要使用工具，请直接用自然语言说明你的判断与结果。）"
		if messages[0]["role"] == "system" {
			messages[0]["content"] = fmt.Sprint(messages[0]["content"]) + "\n" + note
		} else {
			messages = append([]map[string]any{{"role": "system", "content": note}}, messages...)
		}
	}
	finish, err := h.beginTextCall(ctx, middleware.CurrentUser(c), cfg, model.JobInlineCanvasText, messages, nil, 0)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var usage map[string]any
	delivered := false
	defer func() { finish(usage, delivered) }()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "当前连接不支持流式推送"})
		return
	}
	// SSE 是长连接，必须清掉整响应的写截止时间（否则 5 分钟被硬断）。
	if rc := http.NewResponseController(c.Writer); rc != nil {
		_ = rc.SetWriteDeadline(time.Time{})
	}

	write := func(payload map[string]any) bool {
		data, err := json.Marshal(payload)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if cfg.Mode == "demo" {
		demo := "（本地演示模式，未调用模型。请在后台配置文本模型后重试。）"
		write(map[string]any{"type": "text", "delta": demo})
		write(map[string]any{"type": "done", "message": assistantMessage(cfg, demo, "", "stop")})
		return
	}

	delta := func(text, thinking string) {
		if thinking != "" {
			delivered = write(map[string]any{"type": "reasoning", "delta": thinking}) || delivered
		}
		if text != "" {
			delivered = write(map[string]any{"type": "text", "delta": text}) || delivered
		}
	}
	client := &http.Client{}
	result, err := provider.StreamChatWithTools(ctx, client, cfg, messages, nil, 0.3, delta)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		// 已切流后必须补一个 error 事件收尾，让节点上的气泡不至于一直转圈。
		write(map[string]any{"type": "error", "message": err.Error()})
		return
	}
	usage = result.Usage
	stop := result.FinishReason
	if stop == "" {
		stop = "stop"
	}
	write(map[string]any{"type": "done", "message": assistantMessage(cfg, result.Text, result.Thinking, stop)})
}

// assistantMessage 组装 pi-ai 的 AssistantMessage。
func assistantMessage(cfg *provider.Config, text, thinking, stop string) map[string]any {
	content := []any{}
	if strings.TrimSpace(thinking) != "" {
		content = append(content, map[string]any{"type": "thinking", "thinking": thinking})
	}
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	return map[string]any{
		"role":     "assistant",
		"content":  content,
		"api":      gatewayProtocol,
		"provider": gatewayProviderID,
		"model":    cfg.TextModel,
		"usage": map[string]any{
			"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0,
			"cost": map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0},
		},
		"stopReason": stop,
		"timestamp":  time.Now().UnixMilli(),
	}
}

// firstNonEmpty 取第一个非空字符串。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
