package provider

import (
	"context"
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

const (
	CanvasStructureJob         = "canvas-structure"
	CanvasPromptOptimizeJob    = "canvas-prompt-optimize"
	CanvasSubtitleTranslateJob = "canvas-subtitle-translate"
	DirectorImageJob           = "director-image-analysis"

	// CanvasPromptReverseModel 文本节点「提示词反推」当前唯一开放模型。
	// 其它模型仍在灰度，前后端都必须按这个常量拦。
	CanvasPromptReverseModel = "qwen4-max"
)

func IsCanvasTextJob(kind string) bool {
	return kind == CanvasStructureJob || UsesPromptOptimizationModel(kind)
}

func UsesPromptOptimizationModel(kind string) bool {
	return kind == CanvasPromptOptimizeJob || kind == CanvasSubtitleTranslateJob
}

func IsCanvasResultJob(kind string) bool {
	return IsCanvasTextJob(kind) || kind == DirectorImageJob
}

// CanvasTextMessages 校验报价和模型调用共用的消息。最后一条必须是本次用户输入。
func CanvasTextMessages(input map[string]any) ([]map[string]any, error) {
	raw, _ := input["messages"].([]any)
	if len(raw) == 0 || len(raw) > 9 {
		return nil, apperr.New("请提供有效的画布 AI 对话内容")
	}
	messages := make([]map[string]any, 0, len(raw))
	totalBytes := 0
	for i, value := range raw {
		message, _ := value.(map[string]any)
		role := strOf(message["role"])
		text := strings.TrimSpace(strOf(message["content"]))
		if (role != "user" && role != "assistant" && !(i == 0 && role == "system")) || text == "" {
			return nil, apperr.New("画布 AI 对话内容无效")
		}
		totalBytes += len(text)
		messages = append(messages, map[string]any{"role": role, "content": text})
	}
	if messages[len(messages)-1]["role"] != "user" {
		return nil, apperr.New("请提供本次需要处理的内容")
	}
	if totalBytes > 256*1024 {
		return nil, apperr.New("画布 AI 对话过长，请缩短输入后重试")
	}
	return messages, nil
}

func GenerateCanvasAssistantText(ctx context.Context, client *http.Client, cfg *Config, input map[string]any) (map[string]any, error) {
	messages, err := CanvasTextMessages(input)
	if err != nil {
		return nil, err
	}
	if cfg.Mode == "demo" {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "演示模式未连接文本模型，请先配置文本服务")
	}
	return requestPlainText(ctx, client, cfg, messages, false)
}

// GeneratePlainText 画布文本节点的纯文本生成。
//
// 为什么不复用 GenerateText：那条链路整条都建立在「模型只返回 JSON、
// 严格使用 schema」这个前提上（system 首句要求 JSON、body 带
// response_format=json_object、结果要过 ValidateResult）。画布文本节点要的是
// **一段人话**（脚本、旁白、提示词草稿），套 JSON schema 会把它压成
// {"text":"..."}，用户拿到的节点内容带引号和转义，还得手工清理一遍。
//
// 所以这里单独一条极简链路：一个 system 明确「只输出正文、不要 JSON、
// 不要代码块围栏」，请求体不带 response_format。代价是 token 估算走的是
// 保守上限（见 billing 的 canvas text 计价），换来的是节点里就是干净正文。
func GeneratePlainText(ctx context.Context, client *http.Client, cfg *Config, prompt string) (map[string]any, error) {
	if cfg.Mode == "demo" {
		select {
		case <-ctx.Done():
			return nil, apperr.New("任务已取消")
		default:
		}
		return map[string]any{
			"text":  "（本地演示内容，未调用 AI）\n\n" + truncate(prompt, 400),
			"model": "demo", "source": "demo",
		}, nil
	}
	messages := []map[string]any{
		{"role": "system", "content": plainTextSystem},
		{"role": "user", "content": prompt},
	}
	return requestPlainText(ctx, client, cfg, messages, true)
}

func requestPlainText(ctx context.Context, client *http.Client, cfg *Config, messages []map[string]any, allowPartial bool) (map[string]any, error) {
	if err := cfg.AssertReady("text"); err != nil {
		return nil, err
	}
	// 刻意不放 response_format：这一条链路要的是正文，不是 JSON。
	body := map[string]any{
		"model":      cfg.TextModel,
		"stream":     false,
		"max_tokens": cfg.TextMaxTokens,
		"messages":   messages,
	}
	if !allowPartial {
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	ApplyReasoningOff(body, cfg, false)
	resp, err := RequestChatCompletions(ctx, client, cfg, body)
	if err != nil {
		return nil, err
	}
	choices, _ := resp["choices"].([]any)
	if len(choices) == 0 {
		return nil, apperr.WithStatus(502, "模型服务返回缺少 choices，请核查服务商调用记录")
	}
	completion, _ := choices[0].(map[string]any)
	finishReason := strOf(completion["finish_reason"])
	if !allowPartial && finishReason != "" && finishReason != "stop" {
		return nil, apperr.WithStatus(http.StatusBadGateway, "模型回复未正常完成，请重试")
	}
	message, _ := completion["message"].(map[string]any)
	content, _ := message["content"].(string)
	content = stripCodeFence(content)
	if strings.TrimSpace(content) == "" {
		return nil, apperr.WithStatus(502, "模型返回空内容，请调整提示词后重试")
	}
	out := map[string]any{"text": content, "model": cfg.TextModel, "source": "live"}
	if u := resp["usage"]; u != nil {
		out["usage"] = u
	}
	if finishReason == "length" {
		out["truncated"] = true
	}
	return out, nil
}

// GenerateCanvasPromptReverse 文本节点的「提示词反推」：
// 把上游视频/图片和用户的补充说明交给 qwen4-max，输出一段可直接用于视频生成的提示词。
//
// 视频按 video_url、图片按 image_url 放进同一条 user content。媒体地址优先换成
// 对象存储公网地址，避免视觉模型只拿到 /media 相对路径。
func GenerateCanvasPromptReverse(ctx context.Context, client *http.Client, cfg *Config, prompt string, videos, images []string) (map[string]any, error) {
	if cfg.Mode == "demo" {
		return map[string]any{
			"text":  "（本地演示内容，未调用 AI）\n\n" + truncate(prompt, 400),
			"model": "demo", "source": "demo",
		}, nil
	}
	if cfg.TextModel != CanvasPromptReverseModel {
		return nil, apperr.Conflict("提示词反推目前仅支持 qwen4-max，其它模型仍在灰度中")
	}
	if err := cfg.AssertReady("text"); err != nil {
		return nil, err
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "请观察参考视频（或图片），反推出可直接用于视频生成的详细提示词。"
	}
	parts := []any{map[string]any{"type": "text", "text": prompt}}
	for _, url := range videos {
		if strings.TrimSpace(url) == "" {
			continue
		}
		parts = append(parts, map[string]any{
			"type": "video_url", "video_url": map[string]any{"url": publicVisionMediaURL(cfg, url)},
		})
	}
	for _, url := range images {
		if strings.TrimSpace(url) == "" {
			continue
		}
		parts = append(parts, map[string]any{
			"type": "image_url", "image_url": map[string]any{"url": publicVisionMediaURL(cfg, url)},
		})
	}
	messages := []map[string]any{
		{"role": "system", "content": promptReverseSystem},
		{"role": "user", "content": parts},
	}
	body := map[string]any{
		"model": CanvasPromptReverseModel, "stream": false,
		"max_tokens": cfg.TextMaxTokens, "messages": messages,
	}
	ApplyReasoningOff(body, cfg, false)
	resp, err := RequestChatCompletions(ctx, client, cfg, body)
	if err != nil {
		return nil, err
	}
	choices, _ := resp["choices"].([]any)
	if len(choices) == 0 {
		return nil, apperr.WithStatus(http.StatusBadGateway, "模型服务返回缺少 choices，请核查服务商调用记录")
	}
	choice, _ := choices[0].(map[string]any)
	message, _ := choice["message"].(map[string]any)
	content := visionMessageText(message["content"])
	if strings.TrimSpace(content) == "" {
		return nil, apperr.WithStatus(http.StatusBadGateway, "模型没有返回反推结果，请调整参考视频后重试")
	}
	out := map[string]any{"text": stripCodeFence(content), "model": CanvasPromptReverseModel, "source": "live"}
	if usage := resp["usage"]; usage != nil {
		out["usage"] = usage
	}
	return out, nil
}

func publicVisionMediaURL(cfg *Config, url string) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return ""
	}
	if remote := storage.RemoteURL(url); remote != "" {
		return remote
	}
	if cfg != nil && cfg.PublicOrigin != "" && strings.HasPrefix(url, "/") {
		return cfg.PublicOrigin + url
	}
	return url
}

// visionMessageText 兼容 content 是字符串，或 [{type:'text',text:'...'}] 数组的返回。
func visionMessageText(value any) string {
	switch current := value.(type) {
	case string:
		return current
	case []any:
		var out []string
		for _, item := range current {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text := strOf(m["text"]); text != "" {
				out = append(out, text)
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}

const promptReverseSystem = `你是专业的影视提示词反推编辑。观察用户提供的视频（必要时参考图片），反推出能复现该画面的视频生成提示词。
必须保留：人物身份与外观、场景、动作顺序、镜头景别与运镜、光线、色彩、风格、节奏和氛围。
不要编造视频里没有出现的剧情或角色；不要输出分析过程、标题、Markdown 或代码块，只输出一段可直接用于视频生成的提示词正文。`

const plainTextSystem = `你是影视创作助手。直接输出正文，不要输出 JSON，不要用 markdown 代码块围栏，不要加“以下是”这类前言。
需要写多段时用自然分段；需要列点时用短横线开头。只输出创作内容本身。`

// stripCodeFence 去掉模型自作主张加的 ``` 围栏（含 ```markdown / ```text）。
//
// 有些通道无视「不要代码块」的指令，尤其是换了模型之后。围栏留在节点里
// 就是三个反引号加一行语言标记 —— 用户复制到别处才发现多了这种东西。
func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	rest := s[3:]
	// 去掉开头那行的语言标记
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		first := strings.TrimSpace(rest[:i])
		fence := true
		for _, r := range first {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				fence = false
				break
			}
		}
		if fence {
			rest = rest[i+1:]
		}
	}
	if strings.HasSuffix(strings.TrimSpace(rest), "```") {
		idx := strings.LastIndex(rest, "```")
		rest = rest[:idx]
	}
	return strings.TrimSpace(rest)
}
