package provider

// 支持 function calling 的流式对话客户端。
//
// 现有的 RequestChatStream 只累积 delta.content，遇到 tool_calls 直接丢弃；
// 白模预演的 Agent 循环必须拿到工具调用增量（同一个 index 分多片到达，arguments
// 是逐字拼接的字符串），所以这里单独实现一条。
//
// 只实现 OpenAI Chat Completions 的 function calling 协议，不引入 SDK：
// 本项目网关是 OpenAI 兼容的，deepseek/GLM/豆包都走这一套。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

// ToolCall 一次完整的工具调用。
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // 原始 JSON 字符串，由模型生成
}

// StreamDelta 流式增量回调。
//   - text: 正文片段（可为空）
//   - thinking: 思考片段（可为空）
//
// 工具调用不在这里回调：它们的 arguments 是逐片拼接的，半截 JSON 对调用方没用，
// 统一在流结束后通过返回值给出完整列表。
type StreamDelta func(text, thinking string)

// StreamResult 一次对话的最终结果。
type StreamResult struct {
	Text      string
	Thinking  string
	ToolCalls []ToolCall
	// FinishReason 上游原始值：stop / length / tool_calls / content_filter …
	FinishReason string
	Raw          map[string]any
	Usage        map[string]any
}

// ErrNoToolSupport 当上游明确不支持 tools 时返回，供调用方降级（去掉工具重试）。
var ErrNoToolSupport = errors.New("provider rejects tools")

// agentDebug 打开后把上游流式分片、请求骨架写进日志。
// 线上默认关（日志会被长对话刷爆），排障时设 QIANFILM_AGENT_DEBUG=1 重启即可。
var agentDebug = strings.EqualFold(os.Getenv("QIANFILM_AGENT_DEBUG"), "1")

// StreamChatWithTools 发一次带 tools 的流式请求。
//
// messages 用 OpenAI 原生形状（[]map[string]any），因为 Agent 循环需要把
// assistant 的 tool_calls 与 tool 结果按原样回灌。
// tools 为 nil 时不生成 tools 字段（普通文本对话）。
func StreamChatWithTools(
	ctx context.Context,
	client *http.Client,
	cfg *Config,
	messages []map[string]any,
	tools []map[string]any,
	temperature float64,
	onDelta StreamDelta,
) (*StreamResult, error) {
	if err := cfg.CheckModelPlatform("text", cfg.TextModel); err != nil {
		return nil, err
	}
	cfg = cfg.ForModelPlatform("text", cfg.TextModel)
	base, key := cfg.TextEndpoint()
	if strings.TrimSpace(base) == "" {
		return nil, apperr.New("文本模型未配置")
	}
	target, err := url.Parse(base + "/chat/completions")
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, apperr.New("模型服务地址配置无效")
	}

	timeout := time.Duration(cfg.TextTimeout) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body := map[string]any{
		"model":          cfg.TextModel,
		"messages":       messages,
		"stream":         true,
		"temperature":    temperature,
		"stream_options": map[string]any{"include_usage": true},
	}
	// max_tokens 必须显式给：不给时网关按模型默认值走，长上下文会被截。
	// 但 Agent 场景下如果配置值小到离谱（<512），按最小值兜一下更安全。
	if cfg.TextMaxTokens > 0 {
		body["max_tokens"] = cfg.TextMaxTokens
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	// 关思考：思考 token 和正文共用 max_tokens，Agent 多轮里很容易被吃光。
	// Agent 要的是工具调用，不需要长思考，统一关掉。
	ApplyReasoningOff(body, cfg, false)

	if agentDebug {
		log.Printf("[agentstream] 请求｜model=%s msgs=%d tools=%d shape=%s keys=%s",
			cfg.TextModel, len(messages), len(tools), debugMessagesShape(messages), bodyKeys(body))
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(encoded))
	if err != nil {
		return nil, apperr.New("模型服务地址配置无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if cfg.TextProvider == BeatAPIProvider {
		client = beatAPIClient(client)
	}

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, apperr.WithStatus(504, "模型请求超时")
		}
		return nil, apperr.WithStatus(502, "无法连接模型服务")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 上游明确拒绝 tools 字段时，把原始错误抛出来让调用方决定降级。
		if resp.StatusCode == 400 || resp.StatusCode == 422 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			text := string(raw)
			// 排障必看：上游 400 时把请求体摘要一起打出来。
			// Agent 循环多轮后 messages 会积累 tool_calls/tool 消息，形状错一点就被判非法，
			// 光看「Invalid request」无法定位是哪个字段。日志里留 shape 才能回溯。
			log.Printf("[agentstream] 上游 %d 拒绝｜model=%s msgs=%d tools=%d shape=%s｜body=%s｜resp=%s",
				resp.StatusCode, cfg.TextModel, len(messages), len(tools),
				debugMessagesShape(messages), string(encoded), clipText(text, 600))
			if len(tools) > 0 && (strings.Contains(text, "tool") || strings.Contains(text, "function")) {
				return nil, ErrNoToolSupport
			}
			if detail := clipProviderError(text); detail != "" {
				return nil, apperr.WithStatus(resp.StatusCode, "模型服务拒绝了本次请求："+detail)
			}
		}
		return nil, providerStatusError(resp)
	}

	// 网关忽略 stream 时退回一次性 JSON。
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "event-stream") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if err != nil {
			return nil, apperr.WithStatus(502, "模型服务响应读取失败")
		}
		var once map[string]any
		if err := json.Unmarshal(raw, &once); err != nil {
			return nil, apperr.WithStatus(502, "模型服务返回的内容不是 JSON")
		}
		return consumeNonStream(once, onDelta), nil
	}

	result := &StreamResult{}
	var toolBuf = map[int]*ToolCall{}
	var toolOrder []int
	debugChunks := 0

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk map[string]any
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		debugChunks++
		if agentDebug && debugChunks <= 3 {
			// 前几片留档：网关如果偷偷换了形状（比如把 content 塞进别处、
			// 或者干脆回一个 status 心跳），日志里能立刻看出来。
			log.Printf("[agentstream] chunk#%d %s", debugChunks, clipText(data, 400))
		}
		if e, ok := chunk["error"]; ok && e != nil {
			detail := clipText(providerErrText(map[string]any{"error": e}), 500)
			if detail != "" {
				return nil, apperr.WithStatus(502, "模型服务在流式返回中报错："+detail)
			}
			return nil, apperr.WithStatus(502, "模型服务在流式返回中报错")
		}
		if fr := pickString(chunk, "finish_reason"); fr != "" {
			result.FinishReason = fr
		}
		if usage, ok := chunk["usage"].(map[string]any); ok {
			result.Usage = usage
		}
		choices, _ := chunk["choices"].([]any)
		for _, c := range choices {
			cm, ok := c.(map[string]any)
			if !ok {
				continue
			}
			if fr, ok := cm["finish_reason"].(string); ok && fr != "" {
				result.FinishReason = fr
			}
			delta, ok := cm["delta"].(map[string]any)
			if !ok {
				continue
			}
			text, _ := delta["content"].(string)
			if text != "" {
				result.Text += text
			}
			thinking := reasoningText(delta)
			if thinking != "" {
				result.Thinking += thinking
			}
			if onDelta != nil && (text != "" || thinking != "") {
				onDelta(text, thinking)
			}
			// tool_calls 是数组，每片只带部分 arguments；按 index 归并。
			if calls, ok := delta["tool_calls"].([]any); ok {
				for pos, raw := range calls {
					tc, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					idx := pos
					if v, ok := tc["index"].(float64); ok {
						idx = int(v)
					}
					entry, exists := toolBuf[idx]
					if !exists {
						entry = &ToolCall{}
						toolBuf[idx] = entry
						toolOrder = append(toolOrder, idx)
					}
					if id, _ := tc["id"].(string); id != "" {
						entry.ID = id
					}
					if fn, ok := tc["function"].(map[string]any); ok {
						if name, _ := fn["name"].(string); name != "" {
							entry.Name = name
						}
						if args, _ := fn["arguments"].(string); args != "" {
							entry.Arguments += args
						}
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return nil, apperr.WithStatus(502, "模型响应读取中断")
	}

	for _, idx := range toolOrder {
		if call := toolBuf[idx]; call != nil && call.Name != "" {
			if call.ID == "" {
				call.ID = "call_" + shortID()
			}
			result.ToolCalls = append(result.ToolCalls, *call)
		}
	}
	log.Printf("[agentstream] 流结束｜model=%s finish=%s text=%d thinking=%d calls=%d chunks=%d",
		cfg.TextModel, result.FinishReason, len(result.Text), len(result.Thinking), len(result.ToolCalls), debugChunks)
	if debugChunks > 0 {
		log.Printf("[agentstream] 流结束｜model=%s finish=%s text=%d thinking=%d calls=%d chunks=%d",
			cfg.TextModel, result.FinishReason, len(result.Text), len(result.Thinking), len(result.ToolCalls), debugChunks)
	}
	return result, nil
}

// bodyKeys 只列字段名，不打印值：调试 max_tokens / thinking 一类标量时够用，
// 又不会把 prompt 全文刷进日志。
func bodyKeys(body map[string]any) string {
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		v := body[k]
		switch vv := v.(type) {
		case string, float64, int, bool, nil:
			sb.WriteString(k + "=" + fmt.Sprint(vv) + " ")
		case map[string]any:
			sb.WriteString(k + "={..} ")
		default:
			sb.WriteString(k + " ")
		}
	}
	return strings.TrimSpace(sb.String())
}

// consumeNonStream 处理网关忽略 stream、直接回整包 JSON 的情况。
func consumeNonStream(once map[string]any, onDelta StreamDelta) *StreamResult {
	result := &StreamResult{Raw: once}
	result.Usage, _ = once["usage"].(map[string]any)
	choices, _ := once["choices"].([]any)
	if len(choices) == 0 {
		return result
	}
	cm, _ := choices[0].(map[string]any)
	if fr, ok := cm["finish_reason"].(string); ok {
		result.FinishReason = fr
	}
	msg, _ := cm["message"].(map[string]any)
	if msg == nil {
		return result
	}
	result.Text, _ = msg["content"].(string)
	result.Thinking = reasoningText(msg)
	if calls, ok := msg["tool_calls"].([]any); ok {
		for _, raw := range calls {
			tc, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			call := ToolCall{}
			if id, _ := tc["id"].(string); id != "" {
				call.ID = id
			}
			if fn, ok := tc["function"].(map[string]any); ok {
				call.Name, _ = fn["name"].(string)
				call.Arguments, _ = fn["arguments"].(string)
			}
			if call.ID == "" {
				call.ID = "call_" + shortID()
			}
			if call.Name != "" {
				result.ToolCalls = append(result.ToolCalls, call)
			}
		}
	}
	if onDelta != nil && (result.Text != "" || result.Thinking != "") {
		onDelta(result.Text, result.Thinking)
	}
	return result
}

// reasoningText 各家推理字段名不一：reasoning_content（deepseek/GLM 兼容网关）
// 与 reasoning（部分网关）都收。
func reasoningText(m map[string]any) string {
	for _, key := range []string{"reasoning_content", "reasoning"} {
		if v, ok := m[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func pickString(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

// clipProviderError 从上游错误体里找最能说明问题的一句话。
func clipProviderError(raw string) string {
	var body map[string]any
	if json.Unmarshal([]byte(raw), &body) == nil {
		if detail := providerErrText(body); detail != "" {
			return clipText(detail, 400)
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || looksLikeHTML(trimmed) {
		return ""
	}
	return clipText(trimmed, 400)
}

// debugMessagesShape 把 messages 的骨架压成一行，用于日志回溯。
//
// 输出形如 `system | user | assistant(tool_calls:2) | tool | tool`。
// 只看 role 序列和关键字段有无，不打印正文——上游拒的几乎都是结构问题
// （tool 消息缺 tool_call_id、assistant 的 tool_calls 和 tool 结果数量对不上），
// 正文内容打出来只会把日志刷爆。
func debugMessagesShape(messages []map[string]any) string {
	parts := make([]string, 0, len(messages))
	for _, m := range messages {
		role, _ := m["role"].(string)
		extra := ""
		switch role {
		case "assistant":
			if calls, ok := m["tool_calls"].([]any); ok && len(calls) > 0 {
				extra = fmt.Sprintf("(tool_calls:%d)", len(calls))
			}
		case "user":
			if _, ok := m["content"].([]any); ok {
				extra = "(multipart)"
			}
		case "tool":
			if _, ok := m["tool_call_id"].(string); !ok {
				extra = "(NO_ID)"
			}
		}
		if _, ok := m["content"]; !ok {
			extra += "[no-content]"
		}
		parts = append(parts, role+extra)
	}
	return strings.Join(parts, " | ")
}
