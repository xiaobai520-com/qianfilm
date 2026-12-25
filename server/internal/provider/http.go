// Package provider 对应原项目的 provider-http.mjs / providers.mjs /
// image-provider.mjs / video-provider.mjs / speech-provider.mjs。
// 全部错误文案保持与原项目逐字一致，前端提示不因迁移而变化。
package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/jobtrace"
)

const (
	// MaxResponseBytes 对应 requestJson 的 32MB 上限。
	MaxResponseBytes = 32 * 1024 * 1024
)

// HTTPClient 共享的 HTTP 客户端（不跟随私有网络语义由 URL 校验保证）。
var HTTPClient = &http.Client{
	Timeout: 0, // 超时由每次请求的 context 控制
	Transport: &http.Transport{
		// 显式设定连接超时：不设时 DialContext 会一直卡到操作系统的 TCP
		// 超时（常见两分钟），表现正是「模型请求超时，但服务商没收到请求」。
		DialContext:         (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        20,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
	},
}

// StatusMessage 对应 provider-http.mjs 的状态码文案表。
var statusMessage = map[int]string{
	400: "服务商拒绝了本次请求，请核对参数或服务商错误记录",
	401: "API Key 无效或已失效，请联系管理员核对密钥和接口地址",
	402: "模型服务余额不足，请在服务商开放平台核对余额",
	403: "当前 API Key 没有访问此模型的权限",
	404: "模型或接口不存在，请检查 API 根地址和 TEXT_MODEL",
	422: "模型参数不受支持，请检查模型名称与输出长度设置",
	429: "模型服务请求过于频繁，请稍后手动重试",
	500: "模型服务内部错误，请核查服务商调用记录后再重试",
	502: "服务商网关错误（上游返回 502），属于服务商侧故障，请稍后重试或联系服务商",
	503: "模型服务繁忙，请稍后手动重试",
	504: "服务商网关超时（上游返回 504），请稍后重试",
}

// invalidParamCode 形如 InvalidParameter / MissingParameter.xxx 的错误码。
var invalidParamCode = regexp.MustCompile(`^(?:InvalidParameter|MissingParameter)(?:\.[A-Za-z0-9_]+)*$`)

// reDeepseekReasoning 对齐原版 generateText 里的 /^deepseek-(?:v4[.\-_]|flash$)/iu：
// deepseek-v4 / deepseek-flash 属于推理模型，默认会先输出 reasoning_content。
// 补充 kimi-k 系列（kimi-k3 / kimi-k3.1-pro 等 Moonshot 推理模型）——它们同样会
// 先输出 reasoning token，吃满 max_tokens 后表现为 finish_reason=length，
// 分镜这种长 JSON 输出任务会因此「输出截断」整单失败。
var reDeepseekReasoning = regexp.MustCompile(`(?i)^(?:deepseek-(?:v4[.\-_]|flash$)|kimi-k)`)

// reZhipuReasoning 智谱 GLM 系列（glm-4.x / glm-5.x / glm-5.3-flash …）。
//
// 和 deepseek/kimi 的关键区别：GLM 在第三方兼容网关上「不认」thinking:{type:"disabled"}。
// 实测 glm-5.3-flash 发 thinking 后 reasoning_tokens 仍有 600+（等于没关）；
// 但认 reasoning_effort:"none" —— reasoning_tokens 掉到 1，首字延迟 15s → 4s。
// 所以 GLM 的分镜任务用 reasoning_effort 关思考，而不是 thinking。
var reZhipuReasoning = regexp.MustCompile(`(?i)^glm-`)

// RequestChatCompletions 发出一次流式对话请求。
func RequestChatCompletions(ctx context.Context, client *http.Client, cfg *Config, body map[string]any) (map[string]any, error) {
	if err := cfg.CheckModelPlatform("text", cfg.TextModel); err != nil {
		return nil, err
	}
	cfg = cfg.ForModelPlatform("text", cfg.TextModel)
	base, key := cfg.TextEndpoint()
	if cfg.TextProvider == BeatAPIProvider {
		client = beatAPIClient(client)
	}
	timeout := time.Duration(cfg.TextTimeout) * time.Second
	return RequestChatStream(ctx, client, base+"/chat/completions", key, body, timeout, 2*1024*1024)
}

// TextBody 构造 chat/completions 请求体，对齐原版 generateText 的 body 组装：
//
//	...(provider==='deepseek' || /^deepseek-(?:v4[.\-_]|flash$)/i.test(model)
//	    ? { thinking:{type:'disabled'}, ...(shotPlan ? {temperature:0.2} : {}) }
//	    : {})
//
// 这段在迁移时漏掉了：deepseek 推理模型不关闭 thinking 时，reasoning token 会
// 吃满 max_tokens，表现为 content 为空或 finish_reason=length，任务直接失败。
func TextBody(cfg *Config, messages []map[string]any, storyboard bool) map[string]any {
	body := map[string]any{
		"model":           cfg.TextModel,
		"stream":          false,
		"max_tokens":      cfg.TextMaxTokens,
		"response_format": map[string]any{"type": "json_object"},
		"messages":        messages,
	}
	// 关思考：思考 token 和正文共用 max_tokens，分镜这种长 JSON 会被砍成半截
	// （finish_reason=length → 「本次响应因输出截断」）。
	//
	// 这条网关是**多上游通道**，不同通道认的参数不一样，实测：
	//   thinking:{type:"disabled"}  → kimi-k3 多数通道有效（reasoning=0）
	//   reasoning_effort:"none"     → glm 全系有效；部分 kimi 通道也认
	// 是否支持这些参数由模型通道决定，拒绝时直接返回错误。
	//
	// 但即使两个都发，仍有约 1/8 的请求会落到强制思考的通道上（实测 kimi
	// 单次 reasoning 达 7.6k）。所以 TEXT_MAX_TOKENS 必须给足，见 config.go。
	ApplyReasoningOff(body, cfg, storyboard)
	return body
}

// ApplyReasoningOff 给请求体加上「关思考」参数（推理模型专用）。
//
// 抽出来是因为后台的「测试连通性」也要用同一套参数：否则主力生成关掉了思考、
// 测试却开着，测试会因为 max_tokens 太小被 reasoning 吃光而回空内容，
// 运营看到「成功但没回复」会以为配错了。
func ApplyReasoningOff(body map[string]any, cfg *Config, storyboard bool) {
	if cfg == nil || body == nil {
		return
	}
	cfg = cfg.ForModelPlatform("text", cfg.TextModel)
	if cfg.TextProvider == "deepseek" || reDeepseekReasoning.MatchString(cfg.TextModel) ||
		reZhipuReasoning.MatchString(cfg.TextModel) {
		body["thinking"] = map[string]any{"type": "disabled"}
		effort := cfg.TextReasoningEffort
		if effort == "" {
			effort = "none"
		}
		if !strings.EqualFold(effort, "auto") {
			body["reasoning_effort"] = effort
		}
		if storyboard {
			body["temperature"] = 0.2
		}
	}
}

// RequestJSON 对应 requestJson()：POST/GET JSON 并解析响应。
// body 为 nil 时发 GET。超时后报 502，与原项目一致不自动重试。
func RequestJSON(ctx context.Context, client *http.Client, rawURL, key string, body any, timeout time.Duration, maxBytes int64) (map[string]any, error) {
	data, _, err := RequestRaw(ctx, client, rawURL, key, body, timeout, maxBytes)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, apperr.WithStatus(502, "模型服务返回的内容不是 JSON")
	}
	return out, nil
}

// RequestRaw 是 RequestJSON 的「不假设响应是 JSON」版本：POST JSON，
// 返回原始响应字节和 Content-Type。
//
// 存在的理由：配音接口 /v1/audio/speech 在中转网关上有两种返回形态——
// 有的通道按 OpenAI 契约直接回二进制 mp3（Content-Type: audio/mpeg），
// 有的通道回 {"data":{"audio":"<hex>"}}。原项目 speech-provider.mjs 是先拿
// Buffer 再按 Content-Type / 首字节判断，而这里原先走 RequestJSON，
// 二进制 mp3 会在 json.Unmarshal 处被误判成 502「模型服务返回的内容不是 JSON」。
func RequestRaw(ctx context.Context, client *http.Client, rawURL, key string, body any, timeout time.Duration, maxBytes int64, idempotencyKey ...string) ([]byte, string, error) {
	target, err := url.Parse(rawURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, "", apperr.New("模型服务地址配置无效")
	}
	if timeout <= 0 {
		timeout = 120 * time.Second
	}

	method := http.MethodGet
	var encoded []byte
	if body != nil {
		method = http.MethodPost
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return nil, "", err
		}
	}

	// 只读查询可重新连接。生成 POST 的传输失败无法证明上游没有接收，不能重发。
	for attempt := 0; attempt < 2; attempt++ {
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		var wrote atomic.Bool
		reqCtx = httptrace.WithClientTrace(reqCtx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) {
				if info.Err == nil {
					wrote.Store(true)
				}
			},
		})

		var reader io.Reader
		if encoded != nil {
			reader = bytes.NewReader(encoded)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, target.String(), reader)
		if err != nil {
			cancel()
			return nil, "", apperr.New("模型服务地址配置无效")
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if len(idempotencyKey) > 0 && idempotencyKey[0] != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey[0])
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}

		resp, err := jobtrace.Do(client, req, body, key)
		if err != nil {
			reqTimedOut := errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
			sent := wrote.Load()
			cancel()
			if method == http.MethodGet && !sent && ctx.Err() == nil && attempt == 0 {
				log.Printf("[provider] %s %s 未发出（%v），自动重试一次", method, target.Redacted(), err)
				continue
			}
			if reqTimedOut && (sent || method == http.MethodPost) {
				return nil, "", WithGenerationFailure(apperr.WithStatus(502, "模型请求超时，未自动重试。请核查服务商调用记录后再重试。"), "generation_timeout")
			}
			if reqTimedOut {
				return nil, "", WithGenerationFailure(apperr.WithStatus(502, "连接模型服务超时，请求尚未发出；本次没有提交到服务商，请检查本机网络后重试。"), "generation_timeout")
			}
			if !sent && method == http.MethodGet {
				return nil, "", apperr.WithStatus(502, "无法连接模型服务，请求尚未发出；本次没有提交到服务商，请检查本机网络后重试。")
			}
			return nil, "", apperr.WithStatus(502, "无法连接模型服务，未自动重试。请检查本机网络；生成请求可能已被接收，重试前请核查调用记录。")
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := providerStatusError(resp)
			resp.Body.Close()
			cancel()
			return nil, "", err
		}

		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		contentType := resp.Header.Get("Content-Type")
		resp.Body.Close()
		cancel()
		if err != nil {
			return nil, "", apperr.WithStatus(502, "模型服务响应读取失败")
		}
		if int64(len(data)) > maxBytes {
			return nil, "", apperr.WithStatus(502, "模型返回内容过大")
		}
		return data, contentType, nil
	}
	return nil, "", apperr.WithStatus(502, "无法连接模型服务，请求尚未发出；本次没有提交到服务商，请检查本机网络后重试。")
}

var minimumReferenceAudioDuration = regexp.MustCompile(`(?i)\baudio duration(?:\s*\(seconds\))?(?:\s+specified in the request)?\s+must be greater than or equal to\s+([0-9]+(?:\.[0-9]+)?)\b`)
var generationRequestID = regexp.MustCompile(`(?i)(?:\brequest\s*id|请求编号)\s*[:：]\s*([a-z0-9_-]+)`)
var batchCompletionPrefix = regexp.MustCompile(`^已完成 [0-9]+/[0-9]+\s*(?:个节点|个|张|条|段)(?:[，,]\s*[0-9]+\s*(?:个节点|个|张|条|段)失败)?[：:]`)

// GenerationErrorMessage translates upstream generation errors, including stored job summaries.
func GenerationErrorMessage(message string) string {
	category := moderationCode("", message)
	if translated := moderationMessage(category); translated != "" {
		if category == "copyright_restricted" {
			if matched := generationRequestID.FindStringSubmatch(message); len(matched) == 2 && len(matched[1]) <= 96 {
				translated += " 请求编号：" + matched[1]
			}
		}
		return batchCompletionPrefix.FindString(message) + translated
	}
	summary, detail, found := strings.Cut(message, "HTTP 400：")
	if !found {
		return message
	}
	minimum := minimumReferenceAudioDuration.FindStringSubmatch(detail)
	if minimum == nil {
		return message
	}
	return summary + fmt.Sprintf("参考音频太短，每段至少需要 %s 秒。请更换或延长参考音频后重试。", minimum[1])
}

func moderationMessage(category string) string {
	switch category {
	case "prompt_policy_violation":
		return "提示词内容违规，未通过安全审核。请修改文本后重试。"
	case "input_policy_violation":
		return "参考素材内容违规，未通过安全审核。请更换素材后重试。"
	case "content_policy_violation":
		return "内容违规，未通过安全审核。请调整提示词或更换参考素材后重试。"
	case "copyright_restricted":
		return "生成内容未通过版权审核，请修改提示词或更换参考素材。"
	}
	return ""
}

// looksLikeHTML 判断上游「错误描述」其实是一整页 HTML。
//
// 有些网关 5xx 会直接回 Cloudflare/nginx 的错误页，readProviderError 会把它
// 当成 message 塞进来。这种原话转发到任务详情里就是几百字乱码，
// 还不如回落到状态码文案表。
func looksLikeHTML(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	if l == "" {
		return false
	}
	if strings.HasPrefix(l, "<!doctype") || strings.HasPrefix(l, "<html") {
		return true
	}
	return strings.Contains(l, "<body") || strings.Contains(l, "<head") || strings.Contains(l, "<title")
}

// providerStatusError returns a user-facing message for a failed upstream response.
func providerStatusError(resp *http.Response) error {
	payload := readProviderError(resp)
	code, reason := videoFailureDetail(payload)
	category := upstreamGenerationCode(resp.StatusCode, code, reason)
	if message := moderationMessage(category); message != "" {
		if category == "copyright_restricted" {
			message = GenerationErrorMessage(reason)
			if message == reason {
				message = moderationMessage(category)
			}
		}
		return WithGenerationFailure(apperr.WithStatus(502, message), category)
	}
	return WithGenerationFailure(providerStatusDetail(resp.StatusCode, payload, reason), category)
}

func providerStatusDetail(status int, payload map[string]any, reason string) error {
	// 401/403 是「密钥问题」，不是「这次生成内容有问题」，必须说清楚该去哪儿改。
	// 否则用户看到裸的「HTTP 401：Invalid token」只会以为自己的登录掉了，
	// 反复退出重登也修不好（真实案例：视频服务的 Key 被写成另一个账号的）。
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		hint := "模型服务拒绝了密钥（HTTP 401 Invalid token）：请到后台「服务商配置」更新对应服务的 API Key，并点「测试」确认能通"
		if status == http.StatusForbidden {
			hint = "模型服务拒绝了本次调用（HTTP 403）：请到后台「服务商配置」核对 Key 权限、模型是否开通、账户余额"
		}
		if detail := clipText(reason, 200); detail != "" && !looksLikeHTML(detail) {
			return apperr.WithStatus(502, fmt.Sprintf("%s（服务商原话：%s）", hint, detail))
		}
		return apperr.WithStatus(502, hint)
	}
	if detail := clipText(reason, 500); detail != "" && !looksLikeHTML(detail) {
		return apperr.WithStatus(502, GenerationErrorMessage(fmt.Sprintf("HTTP %d：%s", status, detail)))
	}
	message := statusMessage[status]
	if message == "" {
		message = "模型服务请求失败，请检查服务配置"
	}
	if status == 400 {
		if code, ok := codeOf(payload); ok && invalidParamCode.MatchString(code) {
			message = "请求格式不被模型支持，请检查模型名称和接口兼容性"
		}
	}
	// 5xx 时把网关自己的错误码带出来（例如 yuanjet 的 fail_to_fetch_task），
	// 否则用户只看到「请检查服务配置」，会误以为是自己配错了。
	suffix := ""
	if code, ok := codeOf(payload); ok {
		suffix = "，服务商错误码 " + code
	}
	return apperr.WithStatus(502, fmt.Sprintf("%s（HTTP %d%s）。", message, status, suffix))
}

// RequestChatStream 以 SSE 流式方式调用 chat/completions，边收边拼接，
// 返回与 RequestJSON 相同结构的响应 map。
//
// 存在的理由：部分中转网关对「非流式、长时间无数据」的请求有 300 秒左右的
// 硬超时，会直接返回 HTTP 504，与服务端自己的 TEXT_TIMEOUT_SECONDS 无关。
// 分镜分批的提示词很长、输出很大，非流式必然被打断；改成流式后数据持续
// 回流，网关超时不再触发。网关若不支持流式（返回 application/json），
// 自动退化为一次性解析。
func RequestChatStream(ctx context.Context, client *http.Client, rawURL, key string, body map[string]any, timeout time.Duration, maxBytes int64) (map[string]any, error) {
	target, err := url.Parse(rawURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, apperr.New("模型服务地址配置无效")
	}
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	payload := make(map[string]any, len(body)+1)
	for k, v := range body {
		payload[k] = v
	}
	payload["stream"] = true
	encoded, err := json.Marshal(payload)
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
	resp, err := jobtrace.Do(client, req, payload, key)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, apperr.WithStatus(502, "模型请求超时，未自动重试。请核查服务商调用记录后再重试。")
		}
		return nil, apperr.WithStatus(502, "无法连接模型服务，未自动重试。请检查本机网络；生成请求可能已被接收，重试前请核查调用记录。")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, providerStatusError(resp)
	}

	// 网关忽略 stream 时退回一次性 JSON。
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "event-stream") {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil {
			return nil, apperr.WithStatus(502, "模型服务响应读取失败")
		}
		if int64(len(data)) > maxBytes {
			return nil, apperr.WithStatus(502, "模型返回内容过大")
		}
		var out map[string]any
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, apperr.WithStatus(502, "模型服务返回的内容不是 JSON")
		}
		return out, nil
	}

	var sb strings.Builder
	finish := ""
	var usage any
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
		if u, ok := chunk["usage"]; ok && u != nil {
			usage = u
		}
		if e, ok := chunk["error"]; ok && e != nil {
			if err := generationResponseError(chunk, key); moderationMessage(GenerationFailureCode(err)) != "" {
				return nil, err
			}
			if detail := clipText(providerErrText(map[string]any{"error": e}), 500); detail != "" && !looksLikeHTML(detail) {
				return nil, apperr.WithStatus(502, "模型服务在流式返回中报错："+detail)
			}
			return nil, apperr.WithStatus(502, "模型服务在流式返回中报错，本次未修改项目")
		}
		choices, _ := chunk["choices"].([]any)
		for _, c := range choices {
			cm, ok := c.(map[string]any)
			if !ok {
				continue
			}
			if fr, ok := cm["finish_reason"].(string); ok && fr != "" {
				finish = fr
			}
			if d, ok := cm["delta"].(map[string]any); ok {
				if s, ok := d["content"].(string); ok {
					sb.WriteString(s)
				}
			}
			// 兼容个别网关在流里直接回整包 message。
			if sb.Len() == 0 {
				if m, ok := cm["message"].(map[string]any); ok {
					if s, ok := m["content"].(string); ok {
						sb.WriteString(s)
					}
				}
			}
		}
		if int64(sb.Len()) > maxBytes {
			return nil, apperr.WithStatus(502, "模型返回内容过大")
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return nil, apperr.WithStatus(502, "模型请求超时，未自动重试。请核查服务商调用记录后再重试。")
		}
		return nil, apperr.WithStatus(502, "模型服务响应读取失败")
	}
	out := map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"content": sb.String()},
			"finish_reason": finish,
		}},
	}
	if usage != nil {
		out["usage"] = usage
	}
	return out, nil
}

// readProviderError 对应 readProviderError()：最多读 16KB 错误体。
func readProviderError(resp *http.Response) map[string]any {
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if err != nil || len(data) == 0 {
		return nil
	}
	var payload map[string]any
	if json.Unmarshal(data, &payload) == nil {
		return payload
	}
	return map[string]any{"message": string(data)}
}

// providerErrText 取出服务商自己的错误描述。4xx 只回「服务商拒绝了本次请求」
// 这类通用文案时，排查根本无从下手（是参数错、超长、还是内容拦截？），
// 所以把上游原始 message 拼进错误里。
func providerErrText(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if e, ok := payload["error"].(map[string]any); ok {
		if s, ok := e["message"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if s, ok := payload["message"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return ""
}

// clipText 按 rune 截断，避免上游回一大段 HTML 把日志刷爆。
func clipText(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

func codeOf(payload map[string]any) (string, bool) {
	if payload == nil {
		return "", false
	}
	if errObj, ok := payload["error"].(map[string]any); ok {
		if code, ok := errObj["code"].(string); ok && code != "" {
			return code, true
		}
	}
	if code, ok := payload["code"].(string); ok && code != "" {
		return code, true
	}
	return "", false
}

// ProviderError 供 worker 区分「服务商失败」与其他失败，用于任务详情透出。
type ProviderError struct {
	Err      error
	Category string // content_review 等
}

func (e *ProviderError) Error() string { return e.Err.Error() }
func (e *ProviderError) Unwrap() error { return e.Err }
