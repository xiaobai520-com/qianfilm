package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
	"qianfilm/internal/worker"
)

const BonnieAudioArtifactPath = "/audio/"

type mcpAudioTarget struct {
	Text                  string   `json:"text" jsonschema:"配音文字（最多 1000 字）；选择 Seed-Audio 时可用自然语言描述音频，最多 10000 字"`
	Model                 string   `json:"model,omitempty" jsonschema:"drama_models 返回的 speech 模型；省略时使用当前套餐默认"`
	VoiceID               string   `json:"voiceId,omitempty" jsonschema:"可用音色 ID，Seed-Audio 使用 seedAudioVoices 中的 ID"`
	Speed                 float64  `json:"speed,omitempty" jsonschema:"语速 0.5–2，默认 1"`
	Pitch                 float64  `json:"pitch,omitempty" jsonschema:"音调 -12–12，默认 0"`
	ReferenceAudioUploads []string `json:"referenceAudioUploadIds,omitempty" jsonschema:"仅 Seed-Audio：drama_upload 返回的参考音频 uploadId，按引用顺序排列"`
	ReferenceImageUpload  string   `json:"referenceImageUploadId,omitempty" jsonschema:"仅 Seed-Audio：drama_upload 返回的参考图 uploadId，不能与音频或视频同时使用"`
	ReferenceVideoURL     string   `json:"referenceVideoUrl,omitempty" jsonschema:"仅 Seed-Audio：当前千影账号有权使用的 MP4 媒体地址；支持与参考音频同时使用"`
}

type mcpSubmitAudioInput struct {
	mcpAudioTarget
	QuoteHash string `json:"quoteHash" jsonschema:"drama_quote_audio 返回的报价凭证"`
	Approval  string `json:"approval" jsonschema:"用户确认费用后传 confirmed"`
	RequestID string `json:"requestId" jsonschema:"本次提交唯一 ID，重试原样复用"`
}

func (in mcpAudioTarget) normalized() mcpAudioTarget {
	in.Text = strings.TrimSpace(in.Text)
	in.Model = strings.TrimSpace(in.Model)
	in.VoiceID = strings.TrimSpace(in.VoiceID)
	in.ReferenceImageUpload = strings.TrimSpace(in.ReferenceImageUpload)
	in.ReferenceVideoURL = strings.TrimSpace(in.ReferenceVideoURL)
	if in.Speed == 0 {
		in.Speed = 1
	}
	return in
}

func (in mcpAudioTarget) fingerprint() string {
	return workspaceHash(string(mustMarshal(in)))
}

func (h *BonnieDramaHandler) prepareAudio(ctx context.Context, user *model.User, in mcpAudioTarget) (map[string]any, map[string]any, error) {
	if user == nil {
		return nil, nil, apperr.Unauthorized("请先登录")
	}
	if h.jobs == nil || h.jobs.billing == nil || h.billing == nil || h.cfg().Mode != "live" {
		return nil, nil, apperr.WithStatus(http.StatusServiceUnavailable, "音频模型或任务服务尚未启用")
	}
	if in.Speed < 0.5 || in.Speed > 2 || in.Pitch < -12 || in.Pitch > 12 || len(in.ReferenceAudioUploads) > 6 {
		return nil, nil, apperr.New("语速须在 0.5–2 之间，音调须在 -12–12 之间，最多提供 6 段参考音频")
	}
	// Use the same package model list as drama_models, including the default
	// when the site hasn't configured a longer speech model list.
	cfg := generationConfig(h.cfg(), h.billing.EntitlementsOf(user), nil, "story")
	if in.Model != "" {
		if !slices.Contains(cfg.SpeechModels, in.Model) {
			return nil, nil, apperr.Forbidden("当前套餐未开放所选音频模型")
		}
		cfg.SelectSpeechModel(in.Model)
	}
	cfg = cfg.ForModelPlatform("speech", cfg.SpeechModel)
	if err := cfg.AssertReady("speech"); err != nil {
		return nil, nil, err
	}
	// A standalone request uses the normal per-call speech price and keeps
	// the quoted model selection for the worker.
	input := map[string]any{
		"kind": "speech", "speechText": in.Text, "voiceId": in.VoiceID, "speed": in.Speed, "pitch": in.Pitch,
		"models": map[string]any{"speech": cfg.SpeechModel, "speechGatewayModel": cfg.SpeechGatewayModel},
	}
	if provider.IsSeedAudioModel(cfg.SpeechModel) {
		if _, err := apperr.Text(in.Text, "音频提示词", 10000, true); err != nil {
			return nil, nil, err
		}
		refs, err := h.audioReferences(ctx, user.ID, in)
		if err != nil {
			return nil, nil, err
		}
		input["seedAudioPrompt"] = in.Text
		input["seedAudioRefs"] = map[string]any{"audio": refs.Audio, "image": refs.Images, "video": refs.Videos}
	} else {
		if _, err := apperr.Text(in.Text, "配音文字", 1000, true); err != nil {
			return nil, nil, err
		}
		if len(in.ReferenceAudioUploads) > 0 || in.ReferenceImageUpload != "" || in.ReferenceVideoURL != "" {
			return nil, nil, apperr.New("参考素材仅支持 Seed-Audio 模型")
		}
		if in.VoiceID == "" {
			for _, id := range cfg.SpeechVoices {
				if !provider.IsSeedAudioVoice(id) && id != "" {
					in.VoiceID = id
					break
				}
			}
			if in.VoiceID == "" && cfg.SpeechProvider != provider.BeatAPIProvider {
				in.VoiceID = provider.DefaultSpeechVoice()
			}
		}
		input["voiceId"] = in.VoiceID
	}
	if in.VoiceID != "" {
		if err := cfg.ValidateBoundRoleVoice(provider.RoleVoiceBinding{ID: in.VoiceID}); err != nil {
			return nil, nil, err
		}
	}
	quote, err := h.billing.QuoteForRequest(ctx, user, &domain.Project{}, input)
	return input, quote, err
}

func (h *BonnieDramaHandler) audioReferences(ctx context.Context, owner string, in mcpAudioTarget) (provider.SeedAudioReferences, error) {
	var refs provider.SeedAudioReferences
	db := h.db.WithContext(ctx)
	load := func(id string, extensions ...string) (string, error) {
		upload, err := loadDramaUpload(db, strings.TrimSpace(id), owner)
		if err != nil {
			return "", err
		}
		if !time.Now().Before(upload.ExpiresAt) {
			return "", apperr.Conflict("参考素材的上传凭证已过期，请重新上传")
		}
		key := repo.MediaKey(upload.URL)
		for _, extension := range extensions {
			if path.Ext(key) == extension {
				return key, repo.RequireMedia(db, owner, key)
			}
		}
		return "", apperr.New("参考素材格式与所选类型不符")
	}
	for _, id := range in.ReferenceAudioUploads {
		key, err := load(id, ".mp3", ".wav")
		if err != nil {
			return refs, err
		}
		refs.Audio = append(refs.Audio, key)
	}
	if in.ReferenceImageUpload != "" {
		key, err := load(in.ReferenceImageUpload, ".jpg", ".png", ".webp")
		if err != nil {
			return refs, err
		}
		refs.Images = []string{key}
	}
	if in.ReferenceVideoURL != "" {
		key := repo.MediaKey(in.ReferenceVideoURL)
		if path.Ext(key) != ".mp4" {
			return refs, apperr.New("请选择当前账号可使用的千影 MP4 素材")
		}
		if err := repo.RequireMedia(db, owner, key); err != nil {
			return refs, err
		}
		refs.Videos = []string{key}
	}
	return refs, refs.Validate(in.VoiceID)
}

func audioQuoteHash(user *model.User, input, quote map[string]any) string {
	return workspaceHash("bonnie-audio-quote", user.ID, string(mustMarshal(input)), strOfMap(quote["hash"]))
}

func (h *BonnieDramaHandler) submitAudio(ctx context.Context, user *model.User, in mcpSubmitAudioInput) (any, error) {
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	in.mcpAudioTarget = in.mcpAudioTarget.normalized()
	requestID, err := apperr.Text(in.RequestID, "请求 ID", 128, true)
	if err != nil || in.Approval != "confirmed" || in.QuoteHash == "" {
		return nil, apperr.New("请先获取音频报价，经用户确认后再提交，并提供请求 ID")
	}
	if h.store == nil {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "音频任务服务暂不可用")
	}
	key := "mcp-audio:" + workspaceHash(user.ID, requestID)
	target := in.mcpAudioTarget.fingerprint()
	existing := func(job *model.Job) (any, error) {
		var saved struct {
			Quote  string `json:"mcpAudioQuote"`
			Target string `json:"mcpAudioTarget"`
		}
		_ = json.Unmarshal([]byte(job.Input), &saved)
		if job.OwnerID != user.ID || job.Kind != model.JobBonnieAudio || saved.Quote != in.QuoteHash || saved.Target != target {
			return nil, apperr.Conflict("请求 ID 已用于其他提交，请生成新的请求 ID")
		}
		return map[string]any{"job": worker.Public(job), "existing": true}, nil
	}
	if job, err := h.store.GetByKey(key); err != nil {
		return nil, err
	} else if job != nil {
		return existing(job)
	}
	input, quote, err := h.prepareAudio(ctx, user, in.mcpAudioTarget)
	if err != nil {
		return nil, err
	}
	if audioQuoteHash(user, input, quote) != in.QuoteHash {
		return nil, apperr.Conflict("音频参数或报价已变化，请重新报价并确认")
	}
	input["quoteHash"] = strOfMap(quote["hash"])
	input["mcpAudioQuote"] = in.QuoteHash
	input["mcpAudioTarget"] = target
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	job := &model.Job{ID: newID(), OwnerID: user.ID, Kind: model.JobBonnieAudio, Status: "queued", Input: string(payload), IdempotencyKey: key}
	if err := h.jobs.commitProjectJob(ctx, user, job, &domain.Project{}, input); err != nil {
		if previous, lookupErr := h.store.GetByKey(key); lookupErr == nil && previous != nil {
			return existing(previous)
		}
		return nil, err
	}
	return map[string]any{"job": worker.Public(job), "existing": false}, nil
}

func (h *BonnieDramaHandler) ownedAudioJob(id, owner string) (*model.Job, error) {
	if owner == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	if h.store == nil {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "音频任务服务暂不可用")
	}
	job, err := h.store.GetOwned(id, owner)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && job.Kind != model.JobBonnieAudio) {
		return nil, apperr.NotFound("音频生成任务不存在")
	}
	return job, err
}

func bonnieAudioResult(job *model.Job) (model.BonnieAudioResult, error) {
	var input struct{ AudioResult model.BonnieAudioResult }
	if job.Status != "completed" || json.Unmarshal([]byte(job.Input), &input) != nil {
		return model.BonnieAudioResult{}, apperr.NotFound("音频文件尚不可用")
	}
	input.AudioResult.URL = repo.MediaKey(input.AudioResult.URL)
	if ext := path.Ext(input.AudioResult.URL); ext != ".mp3" && ext != ".wav" {
		return model.BonnieAudioResult{}, apperr.NotFound("音频文件尚不可用")
	}
	return input.AudioResult, nil
}

func (h *BonnieDramaHandler) registerAudioTools(server *mcpsdk.Server, user *model.User) {
	read := &mcpsdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_quote_audio", Description: "为独立音频生成报价，不创建项目、不扣积分。可调用套餐内的配音模型；Seed-Audio 支持提示词和已授权参考素材。先用 drama_models 了解模型和音色。", Annotations: read},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in mcpAudioTarget) (*mcpsdk.CallToolResult, any, error) {
			in = in.normalized()
			input, quote, err := h.prepareAudio(ctx, user, in)
			if err != nil {
				return workspaceMCPResult(nil, err)
			}
			models, _ := input["models"].(map[string]any)
			return nil, map[string]any{"quoteHash": audioQuoteHash(user, input, quote), "quote": quote, "target": in, "model": models["speech"]}, nil
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_submit_audio", Description: "用户确认音频报价后，原样传回目标参数与 quoteHash，并提供 approval=confirmed 和 requestId。按正常共享积分和套餐额度执行，重试须复用同一 requestId。", Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false)}},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in mcpSubmitAudioInput) (*mcpsdk.CallToolResult, any, error) {
			out, err := h.submitAudio(ctx, user, in)
			return workspaceMCPResult(out, err)
		})
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "drama_get_audio_job", Description: "按 drama_submit_audio 返回的 job.id 查询进度。完成后返回音频地址、模型、格式，以及可携带当前 Bonnie MCP 凭证下载的 downloadUrl。", Annotations: read},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in mcpWorkspaceJobInput) (*mcpsdk.CallToolResult, any, error) {
			job, err := h.ownedAudioJob(in.JobID, user.ID)
			if err != nil {
				return workspaceMCPResult(nil, err)
			}
			out := map[string]any{"job": worker.Public(job)}
			if job.Status == "failed" && job.GenerationErrorCode != "" {
				out["error_code"] = provider.GenerationPublicCode(job.GenerationErrorCode)
				if message := provider.GenerationUserMessage(job.GenerationErrorCode); message != "" {
					out["user_message"] = message
				}
			}
			if job.Status == "completed" {
				result, err := bonnieAudioResult(job)
				if err != nil {
					return workspaceMCPResult(nil, err)
				}
				out["audio"] = map[string]string{
					"url": h.publicMediaURL(result.URL), "model": result.Model, "format": strings.TrimPrefix(path.Ext(result.URL), "."),
					"downloadUrl": h.publicBase + apipath.Join("/integrations/bonnie/v1"+BonnieAudioArtifactPath+job.ID),
				}
			}
			return nil, out, nil
		})
}

func (h *BonnieDramaHandler) DownloadAudio(c *gin.Context) {
	ctx := c.Request.Context()
	principal, _ := ctx.Value(bonnieMCPPrincipalKey{}).(*bonnieMCPPrincipal)
	if principal == nil || principal.User == nil {
		apperr.Fail(c, apperr.Unauthorized("缺少 Bonnie MCP 凭证"))
		return
	}
	job, err := h.ownedAudioJob(c.Param("id"), principal.User.ID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	result, err := bonnieAudioResult(job)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	file, err := storage.LocalizeFile(ctx, h.mediaDir, result.URL)
	if err != nil {
		apperr.Fail(c, apperr.NotFound("音频文件暂时无法读取"))
		return
	}
	ext := path.Ext(result.URL)
	c.Header("Content-Type", storage.MimeByExt(ext))
	c.Header("Content-Disposition", contentDisposition("attachment", "qianfilm-"+job.ID+ext))
	c.File(file)
}
