package provider

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
)

// Only these server-owned messages may be displayed by Bonnie. Provider text
// is evidence for classification, never a template or part of user_message.
var generationMessages = map[string]string{
	"copyright_restricted":     "生成内容可能涉及版权限制。",
	"content_policy_violation": "生成内容未通过安全审核。",
	"input_policy_violation":   "输入素材未通过安全审核。",
	"prompt_policy_violation":  "提示词未通过安全审核。",
	"service_busy":             "当前生成服务繁忙。",
	"rate_limited":             "生成请求超过服务限流。",
	"generation_timeout":       "生成任务超时，未能完成。",
	"result_query_timeout":     "等待生成结果超时，暂未确认生成结果。",
	"unsupported_parameter":    "当前模型不支持所选生成参数。",
	"invalid_parameter":        "生成参数不符合模型要求。",
	"model_unavailable":        "当前模型服务不可用。",
	"service_error":            "生成服务发生异常。",
	"service_rejected":         "生成服务拒绝了本次调用。",
	"upstream_expired":         "服务商的生成任务已过期。",
	"upstream_cancelled":       "服务商已取消生成任务。",
}

func GenerationUserMessage(code string) string {
	if !strings.Contains(code, ",") {
		return generationMessages[code]
	}
	var message strings.Builder
	message.WriteString("批次中确认的失败原因：")
	length := len([]rune(message.String()))
	for _, item := range strings.Split(code, ",") {
		text := generationMessages[item]
		if text == "" {
			return ""
		}
		if length += len([]rune(text)); length <= 500 {
			message.WriteString(text)
		}
	}
	return message.String()
}

// GenerationPublicCode keeps the single external code stable for a batch with
// multiple confirmed reasons, while the stored codes retain each reason.
func GenerationPublicCode(code string) string {
	if strings.Contains(code, ",") {
		return "mixed_generation_failures"
	}
	return code
}

type generationFailure struct {
	error
	code string
}

func (e *generationFailure) Unwrap() error { return e.error }

func WithGenerationFailure(err error, code string) error {
	if GenerationUserMessage(code) == "" {
		return err
	}
	return &generationFailure{error: err, code: code}
}

func GenerationFailureCode(err error) string {
	var failure *generationFailure
	if errors.As(err, &failure) {
		return failure.code
	}
	return ""
}

func upstreamGenerationCode(status int, code, message string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	message = strings.ToLower(message)
	if looksLikeHTML(message) {
		message = ""
	}
	if category := moderationCode(code, message); category != "" {
		return category
	}
	switch {
	case status == http.StatusTooManyRequests, code == "rate_limit_exceeded", code == "throttling", strings.HasPrefix(code, "throttling."):
		return "rate_limited"
	case status == http.StatusRequestTimeout, status == http.StatusGatewayTimeout, code == "generation_timeout", code == "task_timeout", code == "request_timeout":
		return "generation_timeout"
	case status == http.StatusServiceUnavailable, code == "service_busy", code == "serviceunavailable", code == "server_overloaded", code == "overloaded_error":
		return "service_busy"
	case code == "unsupported_parameter", code == "unsupportedparameter", strings.Contains(message, "resolution must be one of"):
		return "unsupported_parameter"
	case code == "invalid_parameter", code == "invalidparameter", code == "invalid_request_error", strings.Contains(message, "audio duration") && minimumReferenceAudioDuration.MatchString(message):
		return "invalid_parameter"
	case code == "model_not_found", code == "modelnotfound", strings.Contains(message, "no available channel"):
		return "model_unavailable"
	case status == http.StatusUnauthorized, status == http.StatusForbidden, code == "invalid_api_key", code == "permission_denied":
		return "service_rejected"
	case status >= 500 && status <= 599, code == "internalerror", code == "internal_error", code == "server_error":
		return "service_error"
	}
	return ""
}

var sensitiveContentCode = regexp.MustCompile(`\b(input|output)(text|image|video|audio)(?:sensitivecontentdetected|contentsensitive)\b`)
var sensitiveContentMessage = regexp.MustCompile(`\b(input|output) (text|image|video|audio)[^.\n]{0,150}may contain sensitive information`)

func moderationCode(code, message string) string {
	combined := strings.ToLower(code + " " + message)
	for _, pattern := range []*regexp.Regexp{sensitiveContentCode, sensitiveContentMessage} {
		if match := pattern.FindStringSubmatch(combined); len(match) > 0 {
			switch {
			case match[1] == "output":
				return "content_policy_violation"
			case match[2] == "text":
				return "prompt_policy_violation"
			default:
				return "input_policy_violation"
			}
		}
	}
	switch {
	case code == "copyright_restricted", strings.Contains(combined, "outputvideocopyrightdetection"), strings.Contains(combined, "copyright restrictions"), strings.Contains(combined, "未通过版权审核"):
		return "copyright_restricted"
	case code == "input_policy_violation", strings.Contains(combined, "输入素材未通过安全审核"), strings.Contains(combined, "参考素材内容违规"):
		return "input_policy_violation"
	case code == "prompt_policy_violation", code == "promptviolatespolicy", strings.Contains(combined, "提示词未通过安全审核"), strings.Contains(combined, "提示词内容违规"):
		return "prompt_policy_violation"
	case code == "content_policy_violation", code == "contentpolicyviolation", code == "responsibleaipolicyviolation", code == "datainspectionfailed", code == "moderation_blocked", code == "content_filter", strings.Contains(combined, "content policy violation"), strings.Contains(combined, "未通过安全审核"):
		return "content_policy_violation"
	}
	return ""
}

// A number of gateways return application errors in an HTTP 200 response.
// Use this only after finding no expected generation result/remote task ID.
func generationResponseError(response map[string]any, apiKey string) error {
	code, reason := videoFailureDetail(response)
	status, _ := videoTaskStatusFrom(response)
	if normalizeVideoTaskStatus(status) == "FAILED" || code != "" || response["error"] != nil && reason != "" || upstreamGenerationCode(0, code, reason) != "" {
		return generationPayloadFailure("生成服务拒绝了本次请求", "FAILED", "", code, reason, apiKey)
	}
	return nil
}
