package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
)

var dramaFailureMessages = map[string]string{
	apperr.ProjectLimitReached:          "项目数量已达上限（已归档项目也计入）。",
	dailyAIQuotaReached:                 "本次生成超出今日个人 AI 次数上限。",
	siteAIQuotaReached:                  "本次生成超出今日全站 AI 次数上限。",
	storageQuotaReached:                 "素材存储额度不足。",
	"DRAMA_INPUT_INVALID":               "生成任务参数不符合要求。",
	"DRAMA_SOURCE_REQUIRED":             "缺少生成所需的故事或剧本。",
	"DRAMA_DURATION_UNSUPPORTED":        "不支持所选的单集时长。",
	"DRAMA_EPISODE_COUNT_UNSUPPORTED":   "不支持所选的集数。",
	"DRAMA_REFERENCE_INVALID":           "生成参考素材的参数无效。",
	"DRAMA_REFERENCE_DUPLICATE":         "生成参考素材的编号重复。",
	"DRAMA_REFERENCE_KIND_INVALID":      "不支持所选的参考素材类型。",
	"DRAMA_REFERENCE_METADATA_REQUIRED": "缺少生成参考素材的必要信息。",
	"DRAMA_REFERENCE_MEDIA_UNREADABLE":  "生成参考素材无法读取或格式不受支持。",
	"DRAMA_REFERENCE_MEDIA_NOT_FOUND":   "生成参考素材不存在。",
	"DRAMA_REFERENCE_MEDIA_EXPIRED":     "生成参考素材已过期。",
	"DRAMA_REFERENCE_ASSET_INCOMPLETE":  "生成参考素材不完整。",
	"DRAMA_QUOTE_EXPIRED":               "生成报价不存在或已失效。",
	"DRAMA_QUOTE_CHANGED":               "生成报价已变更或已使用。",
	"DRAMA_WALLET_INSUFFICIENT":         "Bonnie 共享积分不足。",
	"DRAMA_UNAVAILABLE":                 "短剧生成服务尚未启用。",
	"DRAMA_USER_NOT_LINKED":             "千影账号尚未关联 Bonnie。",
	"DRAMA_USER_DISABLED":               "千影账号已停用。",
	"DRAMA_UNAUTHORIZED":                "当前用户未登录。",
	"DRAMA_RUN_NOT_FOUND":               "短剧运行不存在。",
	"DRAMA_PROJECT_NOT_READY":           "短剧项目尚未创建。",
	"DRAMA_PROJECT_REQUIRED":            "缺少短剧项目或运行编号。",
	"DRAMA_EPISODE_NOT_FOUND":           "指定的短剧集数不存在。",
}

// Old runs stored this exact repository error without a machine code.
var legacyProjectLimit = regexp.MustCompile(`^当前套餐最多 [0-9]+ 个项目（含已归档），请先删除不用的项目$`)

func publicDramaErrorCode(code, storedMessage string) string {
	if code == "DRAMA_INTERNAL_ERROR" && legacyProjectLimit.MatchString(storedMessage) {
		return apperr.ProjectLimitReached
	}
	return code
}

// The SDK validates tool arguments before calling our handlers. Normalize its
// plain-text validation result too, without changing the published schemas.
func mcpDramaSchemaFailures(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
	return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
		result, err := next(ctx, method, req)
		call, ok := req.(*mcpsdk.CallToolRequest)
		out, hasResult := result.(*mcpsdk.CallToolResult)
		if err != nil || !ok || !hasResult || out == nil || !out.IsError || len(out.Content) != 1 {
			return result, err
		}
		var creating bool
		switch call.Params.Name {
		case "drama_quote", "drama_create_run":
			creating = true
		case "drama_get_run", "drama_list_events", "drama_run_action", "drama_artifacts", "drama_project":
		case "drama_list_projects", "drama_list_assets", "drama_reuse_asset", "drama_edit_shots", "drama_quote_video", "drama_submit_video", "drama_get_video_job",
			"drama_quote_audio", "drama_submit_audio", "drama_get_audio_job":
			if text, ok := out.Content[0].(*mcpsdk.TextContent); ok && !json.Valid([]byte(text.Text)) {
				failed, _, _ := workspaceMCPResult(nil, apperr.WithCode(http.StatusBadRequest, "DRAMA_INPUT_INVALID", "工具参数不符合要求"))
				return failed, nil
			}
			return result, nil
		default:
			return result, nil
		}
		if text, ok := out.Content[0].(*mcpsdk.TextContent); ok && !json.Valid([]byte(text.Text)) {
			return mcpDramaFailure(dramaBadRequest("DRAMA_INPUT_INVALID", "", ""), creating), nil
		}
		return result, nil
	}
}

// Tool execution errors use JSON text as well. Query errors have no task
// status: isError describes the tool call, not the generation result.
func mcpDramaFailure(err error, creating bool) *mcpsdk.CallToolResult {
	code := provider.GenerationFailureCode(err)
	message := provider.GenerationUserMessage(code)
	if code == "" {
		var drama *DramaError
		var app *apperr.AppError
		switch {
		case errors.As(err, &drama):
			code = drama.Code
			if creating && drama.Field == "approval" && code == "DRAMA_INPUT_INVALID" {
				message = "生成报价尚未确认。"
			}
		case errors.As(err, &app) && app.Status == http.StatusNotFound && !creating:
			code = "DRAMA_RUN_NOT_FOUND"
		case errors.As(err, &app) && app.Status == http.StatusUnauthorized:
			code = "DRAMA_UNAUTHORIZED"
		case app != nil && dramaFailureMessages[app.Code] != "":
			code = app.Code
		}
		if message == "" {
			message = dramaFailureMessages[code]
		}
	}
	if code == "" {
		code = "DRAMA_QUERY_ERROR"
		log.Printf("[bonnie-mcp] 短剧工具执行失败: %v", err)
		if creating {
			code = "DRAMA_CREATE_ERROR"
		}
	}
	data := map[string]string{"error_code": provider.GenerationPublicCode(code)}
	if creating {
		data["status"] = "failed"
	}
	if message != "" {
		data["user_message"] = message
	}
	text, _ := json.Marshal(data)
	return &mcpsdk.CallToolResult{IsError: true, Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(text)}}}
}

type mcpDramaRun struct {
	DramaRunView
	FailureCode string `json:"error_code,omitempty"`
	UserMessage string `json:"user_message,omitempty"`
}

func mcpDramaRunResult(view *DramaRunView) map[string]any {
	run := mcpDramaRun{DramaRunView: *view}
	result := map[string]any{"run": &run}
	if run.Status == dramaStatusFailed {
		code := publicDramaErrorCode(run.ErrorCode, run.ErrorMessage)
		run.FailureCode, run.UserMessage = dramaPublicFailure(code, run.GenerationErrorCode)
		// Keep legacy fields, but never put raw provider details in Bonnie's
		// fallback errorMessage. Those remain in the stored run/job diagnostics.
		run.ErrorMessage = run.UserMessage
		if run.ErrorMessage == "" {
			run.ErrorMessage = "短剧生成失败。"
		}
		result["status"] = run.Status
		result["error_code"] = run.FailureCode
		if run.UserMessage != "" {
			result["user_message"] = run.UserMessage
		}
	}
	return result
}

func dramaPublicFailure(code, generationCode string) (string, string) {
	if message := provider.GenerationUserMessage(generationCode); message != "" {
		return provider.GenerationPublicCode(generationCode), message
	}
	return code, dramaFailureMessages[code]
}

func mcpDramaEventsResult(out *DramaEventsResponse) any {
	for i := range out.Events {
		event := &out.Events[i]
		if event.Type != "run.failed" {
			continue
		}
		code, _ := event.Data["code"].(string)
		code = publicDramaErrorCode(code, event.Message)
		if code == apperr.ProjectLimitReached {
			event.Data["error_code"] = code
		}
		message, _ := event.Data["user_message"].(string) // written only from the generation message catalog
		if message == "" {
			message = dramaFailureMessages[code]
		}
		event.Message = message
		if message == "" {
			event.Message = "短剧生成失败。"
		}
	}
	code, message := dramaPublicFailure(out.RunErrorCode, out.GenerationErrorCode)
	if out.Status != dramaStatusFailed {
		code, message = "", ""
	}
	return struct {
		*DramaEventsResponse
		ErrorCode   string `json:"error_code,omitempty"`
		UserMessage string `json:"user_message,omitempty"`
	}{out, code, message}
}
