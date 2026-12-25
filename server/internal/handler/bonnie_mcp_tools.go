package handler

import (
	"context"
	"slices"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"qianfilm/internal/provider"
)

type mcpDramaSource struct {
	Type   string `json:"type,omitempty" jsonschema:"故事来源：prompt 或 script；省略时按 prompt 处理"`
	Prompt string `json:"prompt,omitempty" jsonschema:"故事想法；来源类型为 prompt 时必填，最多 50000 字"`
	Script string `json:"script,omitempty" jsonschema:"完整剧本；来源类型为 script 时必填，最多 50000 字"`
}

type mcpDramaEpisode struct {
	Count           int `json:"count,omitempty" jsonschema:"逐集模式的集数，1–120；整剧模式不要传"`
	DurationSeconds int `json:"durationSeconds,omitempty" jsonschema:"单集时长（秒），5–600，默认 90"`
}

type mcpDramaStyle struct {
	Ratio       string `json:"ratio,omitempty" jsonschema:"画幅：16:9、9:16 或 1:1，默认 9:16"`
	VisualStyle string `json:"visualStyle,omitempty" jsonschema:"画面风格，例如 cinematic-real、2d-anime、3d-anime"`
	Language    string `json:"language,omitempty" jsonschema:"对白语言，例如 zh-CN、en、ja、ko"`
}

type mcpDramaMediaRef struct {
	UploadID string `json:"uploadId,omitempty" jsonschema:"先调用 drama_upload 得到的 uploadId"`
	URL      string `json:"url,omitempty" jsonschema:"公开 HTTPS 素材地址；与 uploadId 二选一"`
}

type mcpDramaReference struct {
	RefID         string            `json:"refId" jsonschema:"本次请求内唯一的参考 ID"`
	Kind          string            `json:"kind" jsonschema:"character、scene 或 prop"`
	Name          string            `json:"name" jsonschema:"资产名称"`
	Description   string            `json:"description,omitempty" jsonschema:"角色/场景/道具的描述"`
	VisualPrompt  string            `json:"visualPrompt,omitempty" jsonschema:"用于生成或绑定参考图的视觉提示"`
	ImageLayout   string            `json:"imageLayout,omitempty" jsonschema:"portrait（默认）或 turnaround（仅角色）"`
	MediaRef      mcpDramaMediaRef  `json:"mediaRef" jsonschema:"参考图上传凭证或 URL"`
	AudioRef      *mcpDramaMediaRef `json:"audioRef,omitempty" jsonschema:"角色参考音频；目前只支持 character"`
	AlwaysInclude bool              `json:"alwaysInclude,omitempty" jsonschema:"是否在每一集都带上该参考资产"`
}

type mcpDramaModels struct {
	Text   string `json:"text,omitempty" jsonschema:"文本模型，先调用 drama_models 查看可用值；省略则用站点默认"`
	Image  string `json:"image,omitempty" jsonschema:"图片模型，先调用 drama_models 查看可用值；省略则用站点默认"`
	Video  string `json:"video,omitempty" jsonschema:"视频模型，先调用 drama_models 查看可用值；省略则用站点默认"`
	Speech string `json:"speech,omitempty" jsonschema:"配音模型，先调用 drama_models 查看可用值；省略则用站点默认"`
}

type mcpDramaOptions struct {
	AutoCompleteMissingAssets *bool           `json:"autoCompleteMissingAssets,omitempty" jsonschema:"是否自动补齐缺失资产，默认 true"`
	ExecutionMode             string          `json:"executionMode,omitempty" jsonschema:"执行模式，当前只支持 one_click"`
	GenerateShotImages        *bool           `json:"generateShotImages,omitempty" jsonschema:"是否生成分镜图，默认 true"`
	Models                    *mcpDramaModels `json:"models,omitempty" jsonschema:"可选：指定文本/图片/视频/配音模型；不传使用站点默认"`
}

type mcpDramaOutput struct {
	Video           bool  `json:"video,omitempty" jsonschema:"输出视频"`
	Subtitle        bool  `json:"subtitle,omitempty" jsonschema:"输出字幕"`
	Project         bool  `json:"project,omitempty" jsonschema:"保留千影项目"`
	FullSeriesVideo *bool `json:"fullSeriesVideo,omitempty" jsonschema:"是否额外合成全集合集视频"`
}

type mcpDramaQuoteInput struct {
	ContractVersion string              `json:"contractVersion,omitempty" jsonschema:"接口版本，固定传 2"`
	ClientRunID     string              `json:"clientRunId" jsonschema:"调用方生成的运行 ID，同一 Bonnie 用户下唯一；创建运行时必须原样带回"`
	Title           string              `json:"title,omitempty" jsonschema:"短剧标题，最多 80 字"`
	Mode            string              `json:"mode" jsonschema:"whole（整剧，由千影估算集数）或 episodic（逐集，需传 episode.count）"`
	Source          mcpDramaSource      `json:"source" jsonschema:"故事想法或剧本"`
	Episode         *mcpDramaEpisode    `json:"episode,omitempty" jsonschema:"集数与单集时长"`
	Style           *mcpDramaStyle      `json:"style,omitempty" jsonschema:"画幅、风格和语言"`
	References      []mcpDramaReference `json:"references,omitempty" jsonschema:"参考角色/场景/道具；带参考图的资产不会重新生图"`
	Options         *mcpDramaOptions    `json:"options,omitempty" jsonschema:"执行选项"`
	Output          *mcpDramaOutput     `json:"output,omitempty" jsonschema:"产物；全部省略时默认视频、字幕和项目都保留"`
}

func (in mcpDramaQuoteInput) toRequest() (*DramaRequest, error) {
	req := &DramaRequest{
		ContractVersion: strings.TrimSpace(in.ContractVersion),
		ClientRunID:     strings.TrimSpace(in.ClientRunID),
		Title:           strings.TrimSpace(in.Title),
		Mode:            strings.TrimSpace(in.Mode),
		Source: DramaSource{
			Type:   strings.TrimSpace(in.Source.Type),
			Prompt: strings.TrimSpace(in.Source.Prompt),
			Script: strings.TrimSpace(in.Source.Script),
		},
	}
	if in.Episode != nil {
		req.Episode = DramaEpisodeInput{Count: in.Episode.Count, DurationSeconds: in.Episode.DurationSeconds}
	}
	if in.Style != nil {
		req.Style = DramaStyle{
			Ratio: strings.TrimSpace(in.Style.Ratio), VisualStyle: strings.TrimSpace(in.Style.VisualStyle),
			Language: strings.TrimSpace(in.Style.Language),
		}
	}
	if in.Options != nil {
		req.Options = DramaOptions{
			AutoCompleteMissingAssets: in.Options.AutoCompleteMissingAssets,
			ExecutionMode:             strings.TrimSpace(in.Options.ExecutionMode),
			GenerateShotImages:        in.Options.GenerateShotImages,
		}
		if in.Options.Models != nil {
			req.Options.Models = DramaModels{
				Text:   strings.TrimSpace(in.Options.Models.Text),
				Image:  strings.TrimSpace(in.Options.Models.Image),
				Video:  strings.TrimSpace(in.Options.Models.Video),
				Speech: strings.TrimSpace(in.Options.Models.Speech),
			}
		}
	}
	if in.Output != nil {
		req.Output = DramaOutput{
			Video: in.Output.Video, Subtitle: in.Output.Subtitle, Project: in.Output.Project,
			FullSeriesVideo: in.Output.FullSeriesVideo,
		}
	}
	if req.ContractVersion == "" {
		req.ContractVersion = dramaContractVersion
	}
	if req.Source.Type == "" {
		switch {
		case req.Source.Prompt != "":
			req.Source.Type = "prompt"
		case req.Source.Script != "":
			req.Source.Type = "script"
		}
	}
	if !req.Output.Video && !req.Output.Subtitle && !req.Output.Project {
		req.Output.Video, req.Output.Subtitle, req.Output.Project = true, true, true
	}
	for _, ref := range in.References {
		item := DramaReference{
			RefID: strings.TrimSpace(ref.RefID), Kind: strings.ToLower(strings.TrimSpace(ref.Kind)),
			Name: strings.TrimSpace(ref.Name), Description: strings.TrimSpace(ref.Description),
			VisualPrompt: strings.TrimSpace(ref.VisualPrompt), ImageLayout: strings.TrimSpace(ref.ImageLayout),
			MediaRef:      DramaMediaRef{UploadID: strings.TrimSpace(ref.MediaRef.UploadID), URL: strings.TrimSpace(ref.MediaRef.URL)},
			AlwaysInclude: ref.AlwaysInclude,
		}
		if ref.AudioRef != nil {
			item.AudioRef = DramaMediaRef{
				UploadID: strings.TrimSpace(ref.AudioRef.UploadID), URL: strings.TrimSpace(ref.AudioRef.URL),
			}
		}
		req.References = append(req.References, item)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return req, nil
}

type mcpDramaCreateRunInput struct {
	ClientRunID string `json:"clientRunId" jsonschema:"与报价时相同的 clientRunId"`
	QuoteID     string `json:"quoteId" jsonschema:"drama_quote 返回的 quoteId"`
	QuoteHash   string `json:"quoteHash" jsonschema:"drama_quote 返回的 quoteHash"`
	Approval    string `json:"approval" jsonschema:"必须传 confirmed，表示用户已确认报价"`
}

type mcpDramaGetRunInput struct {
	RunID string `json:"runId" jsonschema:"drama_create_run 返回的 runId"`
}

type mcpDramaListEventsInput struct {
	RunID    string `json:"runId" jsonschema:"运行 ID"`
	AfterSeq int64  `json:"afterSeq,omitempty" jsonschema:"只返回 seq 大于该值的事件；首次省略或传 0"`
	Limit    int    `json:"limit,omitempty" jsonschema:"最多返回多少条，默认 200，最大 500"`
}

type mcpDramaRunActionInput struct {
	RunID        string `json:"runId" jsonschema:"运行 ID"`
	Action       string `json:"action" jsonschema:"cancel 或 approve_quote"`
	QuoteHash    string `json:"quoteHash,omitempty" jsonschema:"approve_quote 时必填，取 quote.updated 事件中的 quoteHash"`
	EpisodeIndex int    `json:"episodeIndex,omitempty" jsonschema:"重试单集时使用，从 1 开始"`
	Stage        string `json:"stage,omitempty" jsonschema:"重试阶段时使用，例如 generating_video"`
}

type mcpDramaArtifactsInput struct {
	RunID string `json:"runId" jsonschema:"运行 ID"`
}

type mcpDramaProjectInput struct {
	ProjectID    string `json:"projectId,omitempty" jsonschema:"千影项目 ID；与 runId 二选一"`
	RunID        string `json:"runId,omitempty" jsonschema:"短剧运行 ID；与 projectId 二选一"`
	EpisodeIndex int    `json:"episodeIndex,omitempty" jsonschema:"可选，只返回指定集，从 1 开始"`
}

type mcpDramaUploadInput struct {
	Kind   string `json:"kind" jsonschema:"image 或 audio"`
	Base64 string `json:"base64" jsonschema:"文件内容 base64；图片支持 PNG/JPEG/WebP，音频支持 MP3/WAV，单文件不超过 16 MB"`
}

type mcpDramaModelsInput struct {
	Kind string `json:"kind,omitempty" jsonschema:"可选：text/image/video/speech，只关心某一类时传；省略返回全部"`
}

func boolPtr(value bool) *bool { return &value }

func (h *BonnieDramaHandler) newMCPServer(principal *bonnieMCPPrincipal) *mcpsdk.Server {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "qianfilm", Version: "1.0.0"}, &mcpsdk.ServerOptions{
		// The tool list is fixed for a deployment. Advertising listChanged makes
		// clients such as Bonnie open a long-lived subscriptions/listen stream,
		// which adds a failure mode without any benefit.
		Capabilities: &mcpsdk.ServerCapabilities{Tools: &mcpsdk.ToolCapabilities{}},
	})
	server.AddReceivingMiddleware(mcpDramaSchemaFailures)

	readOnly := &mcpsdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
	writeOpen := &mcpsdk.ToolAnnotations{DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false)}
	upload := &mcpsdk.ToolAnnotations{
		DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false),
	}

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_models",
		Description: "列出当前 Bonnie 用户套餐内可用的文本、图片、视频、配音模型和默认模型。" +
			"把返回值填进 drama_quote 的 options.models，即可按用户选择生成；不传则用套餐默认模型。" +
			"独立音频生成使用 speech 中的模型调用 drama_quote_audio。套餐外的模型不会返回。",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaModelsInput) (*mcpsdk.CallToolResult, any, error) {
		cfg := h.cfg()
		// Return only models the current Bonnie user's package can actually use.
		// Without this, Bonnie would offer models that the quote/enqueue path
		// rejects with 403 after the user has already chosen them.
		if h.billing != nil && principal != nil && principal.User != nil {
			cfg = generationConfig(cfg, h.billing.EntitlementsOf(principal.User), nil, "story")
		}
		models := func(list []string, fallback string) []string {
			if len(list) > 0 {
				return list
			}
			if fallback != "" {
				return []string{fallback}
			}
			return []string{}
		}
		speech := availablePlatformModels(cfg, "speech", models(cfg.SpeechModels, cfg.SpeechModel))
		video := slices.DeleteFunc(slices.Clone(models(cfg.VideoModels, cfg.VideoModel)), func(id string) bool { return !cfg.VideoModelEnabled(id) })
		out := map[string]any{
			"defaults": map[string]any{
				"text": cfg.TextModel, "image": cfg.ImageModel, "video": cfg.VideoModel, "speech": cfg.SpeechModel,
			},
			"text":         availablePlatformModels(cfg, "text", models(cfg.TextModels, cfg.TextModel)),
			"image":        availablePlatformModels(cfg, "image", models(cfg.ImageModels, cfg.ImageModel)),
			"video":        video,
			"speech":       speech,
			"speechVoices": cfg.SpeechVoicesForModel(cfg.SpeechModel),
		}
		if slices.ContainsFunc(speech, provider.IsSeedAudioModel) {
			out["seedAudioVoices"] = cfg.SeedAudioVoiceIDs()
		}
		return nil, out, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_quote",
		Description: "为千影一键短剧报价。传入故事或剧本、整剧/逐集模式、集数、画幅和参考角色；" +
			"返回 quoteId、quoteHash、预计积分和积分拆分（text/image/video/speech/buffer）。" +
			"报价不扣积分，创建运行前必须让用户确认费用；breakdown 各项相加等于 estimatedCredits。",
		Annotations: writeOpen,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaQuoteInput) (*mcpsdk.CallToolResult, any, error) {
		dramaReq, err := in.toRequest()
		if err != nil {
			return mcpDramaFailure(err, true), nil, nil
		}
		quote, err := h.EstimateQuote(ctx, principal.User, dramaReq)
		if err != nil {
			return mcpDramaFailure(err, true), nil, nil
		}
		return nil, quote, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_create_run",
		Description: "用已确认的报价创建短剧运行。会按千影正常任务计费冻结/结算 Bonnie 共享积分；" +
			"同一 clientRunId 幂等，重复调用返回同一个运行。只有用户明确确认报价后才能传 approval=confirmed。",
		Annotations: &mcpsdk.ToolAnnotations{
			DestructiveHint: boolPtr(true), IdempotentHint: true, OpenWorldHint: boolPtr(false),
		},
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaCreateRunInput) (*mcpsdk.CallToolResult, any, error) {
		view, existing, err := h.createRunForUser(ctx, principal.User, DramaCreateRunRequest{
			ClientRunID: in.ClientRunID, QuoteID: in.QuoteID, QuoteHash: in.QuoteHash, Approval: in.Approval,
		})
		if err != nil {
			return mcpDramaFailure(err, true), nil, nil
		}
		out := mcpDramaRunResult(view)
		out["existing"] = existing
		return nil, out, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "drama_get_run",
		Description: "查询短剧运行状态、当前阶段、进度、预计/上限积分和错误信息。轮询时优先用这个工具。",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaGetRunInput) (*mcpsdk.CallToolResult, any, error) {
		view, err := h.runViewForUser(principal.User, in.RunID)
		if err != nil {
			return mcpDramaFailure(err, false), nil, nil
		}
		return nil, mcpDramaRunResult(view), nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_list_events",
		Description: "读取运行事件。用 afterSeq 增量读取已保存的进度，" +
			"terminal=true 后停止轮询。二次报价需要确认时会出现 quote.updated 事件。",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaListEventsInput) (*mcpsdk.CallToolResult, any, error) {
		out, err := h.eventsForUser(principal.User, in.RunID, in.AfterSeq, in.Limit)
		if err != nil {
			return mcpDramaFailure(err, false), nil, nil
		}
		return nil, mcpDramaEventsResult(out), nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_run_action",
		Description: "控制短剧运行：cancel 取消；" +
			"approve_quote 确认实际费用超过初始预估后的二次报价（必须带 quote.updated 的 quoteHash）。",
		Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: boolPtr(true), OpenWorldHint: boolPtr(false)},
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaRunActionInput) (*mcpsdk.CallToolResult, any, error) {
		view, accepted, err := h.actionRunForUser(ctx, principal.User, in.RunID, DramaActionRequest{
			Action: in.Action, QuoteHash: in.QuoteHash, EpisodeIndex: in.EpisodeIndex, Stage: in.Stage,
		})
		if err != nil {
			return mcpDramaFailure(err, false), nil, nil
		}
		out := mcpDramaRunResult(view)
		out["accepted"] = accepted
		return nil, out, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "drama_artifacts",
		Description: "读取短剧产物：每集成片、字幕、时长、全集合集和千影项目链接。运行未完成时可能只有部分产物。",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaArtifactsInput) (*mcpsdk.CallToolResult, any, error) {
		out, err := h.artifactsForUser(principal.User, in.RunID)
		if err != nil {
			return mcpDramaFailure(err, false), nil, nil
		}
		for i := range out.Episodes {
			out.Episodes[i].Video = h.publicMediaURL(out.Episodes[i].Video)
			out.Episodes[i].Subtitle = h.publicMediaURL(out.Episodes[i].Subtitle)
		}
		out.FullSeriesVideo = h.publicMediaURL(out.FullSeriesVideo)
		return nil, out, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_project",
		Description: "读取千影项目详情和素材：故事大纲、每集剧本、资产图片、分镜图、分镜视频、" +
			"分集成片和字幕。projectId 或 runId 二选一；episodeIndex 可选，从 1 开始，只返回指定集。" +
			"返回的媒体地址已经转成可访问的绝对地址。",
		Annotations: readOnly,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaProjectInput) (*mcpsdk.CallToolResult, any, error) {
		out, err := h.projectForUser(principal.User, in)
		if err != nil {
			return mcpDramaFailure(err, false), nil, nil
		}
		return nil, out, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "drama_upload",
		Description: "上传参考图或参考音频，返回 uploadId。图片支持 PNG/JPEG/WebP，音频支持 MP3/WAV，" +
			"单文件不超过 16 MB。同一用户重复上传相同内容返回同一个 uploadId。把 uploadId 放进 references[].mediaRef 或 references[].audioRef。",
		Annotations: upload,
	}, func(ctx context.Context, req *mcpsdk.CallToolRequest, in mcpDramaUploadInput) (*mcpsdk.CallToolResult, any, error) {
		out, err := h.uploadReferenceForUser(ctx, principal.User, in.Kind, in.Base64)
		if err != nil {
			return mcpDramaFailure(err, false), nil, nil
		}
		out.URL = h.publicMediaURL(out.URL)
		return nil, out, nil
	})

	if principal != nil && principal.User != nil {
		h.registerWorkspaceTools(server, principal.User)
		h.registerAudioTools(server, principal.User)
	}
	return server
}
