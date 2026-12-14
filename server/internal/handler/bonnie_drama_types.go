package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	dramaContractVersion = "2"
	dramaModeWhole       = "whole"
	dramaModeEpisodic    = "episodic"

	dramaStatusQueued    = "queued"
	dramaStatusRunning   = "running"
	dramaStatusApproval  = "awaiting_approval"
	dramaStatusCompleted = "completed"
	dramaStatusFailed    = "failed"
	dramaStatusCancelled = "cancelled"

	dramaStageValidating         = "validating"
	dramaStageQuoted             = "quoted"
	dramaStageCreatingProject    = "creating_project"
	dramaStagePlanningOutline    = "planning_outline"
	dramaStageImportingRefs      = "importing_references"
	dramaStagePlanningAssets     = "planning_assets"
	dramaStagePlanningShots      = "planning_shots"
	dramaStageQuotingProduction  = "quoting_production"
	dramaStageGeneratingAssets   = "generating_assets"
	dramaStageGeneratingShotImgs = "generating_shot_images"
	dramaStageGeneratingVoice    = "generating_voice"
	dramaStageGeneratingVideo    = "generating_video"
	dramaStagePackaging          = "packaging"
	dramaStageCompleted          = "completed"
	dramaStageFailed             = "failed"
	dramaStageCancelled          = "cancelled"
)

func isTerminalDramaStatus(status string) bool {
	return status == dramaStatusCompleted || status == dramaStatusFailed || status == dramaStatusCancelled
}

// DramaError describes a business failure in a short drama run or tool call.
type DramaError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

func (e *DramaError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func dramaError(status int, code, field, message string) *DramaError {
	return &DramaError{Status: status, Code: code, Field: field, Message: message}
}

func dramaBadRequest(code, field, message string) *DramaError {
	return dramaError(http.StatusBadRequest, code, field, message)
}

func dramaConflict(code, field, message string) *DramaError {
	return dramaError(http.StatusConflict, code, field, message)
}

func dramaForbidden(code, field, message string) *DramaError {
	return dramaError(http.StatusForbidden, code, field, message)
}

// DramaMediaRef accepts either an uploaded media id or an absolute URL. The
// URL form keeps local/testing integrations usable without a file upload step.
type DramaMediaRef struct {
	UploadID string `json:"uploadId,omitempty"`
	URL      string `json:"url,omitempty"`
}

type DramaSource struct {
	Type   string `json:"type"`
	Prompt string `json:"prompt,omitempty"`
	Script string `json:"script,omitempty"`
}

type DramaEpisodeInput struct {
	Count           int `json:"count,omitempty"`
	DurationSeconds int `json:"durationSeconds"`
}

type DramaStyle struct {
	Ratio       string `json:"ratio"`
	VisualStyle string `json:"visualStyle"`
	Language    string `json:"language"`
}

type DramaReference struct {
	RefID        string        `json:"refId"`
	Kind         string        `json:"kind"`
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	VisualPrompt string        `json:"visualPrompt,omitempty"`
	ImageLayout  string        `json:"imageLayout,omitempty"`
	MediaRef     DramaMediaRef `json:"mediaRef"`
	// AudioRef is an optional character voice sample. The video model receives
	// it as reference_audio. When omitted, the model generates its own audio.
	AudioRef      DramaMediaRef  `json:"audioRef,omitempty"`
	AlwaysInclude bool           `json:"alwaysInclude,omitempty"`
	Extra         map[string]any `json:"-"`
}

type DramaModels struct {
	Text   string `json:"text,omitempty"`
	Image  string `json:"image,omitempty"`
	Video  string `json:"video,omitempty"`
	Speech string `json:"speech,omitempty"`
}

type DramaOptions struct {
	AutoCompleteMissingAssets *bool       `json:"autoCompleteMissingAssets,omitempty"`
	ExecutionMode             string      `json:"executionMode,omitempty"`
	GenerateShotImages        *bool       `json:"generateShotImages,omitempty"`
	Models                    DramaModels `json:"models,omitempty"`
}

// ModelMap 转成 worker 认识的 job input.models（空值不传，沿用站点默认）。
func (o DramaOptions) ModelMap() map[string]any {
	out := map[string]any{}
	if o.Models.Text != "" {
		out["text"] = o.Models.Text
	}
	if o.Models.Image != "" {
		out["image"] = o.Models.Image
	}
	if o.Models.Video != "" {
		out["video"] = o.Models.Video
	}
	if o.Models.Speech != "" {
		out["speech"] = o.Models.Speech
	}
	return out
}

type DramaOutput struct {
	Video           bool  `json:"video"`
	Subtitle        bool  `json:"subtitle"`
	Project         bool  `json:"project"`
	FullSeriesVideo *bool `json:"fullSeriesVideo,omitempty"`
}

type DramaRequest struct {
	ContractVersion string            `json:"contractVersion"`
	ClientRunID     string            `json:"clientRunId"`
	Title           string            `json:"title"`
	Mode            string            `json:"mode"`
	Source          DramaSource       `json:"source"`
	Episode         DramaEpisodeInput `json:"episode"`
	Style           DramaStyle        `json:"style"`
	References      []DramaReference  `json:"references"`
	Options         DramaOptions      `json:"options"`
	Output          DramaOutput       `json:"output"`
}

func (r *DramaRequest) AutoComplete() bool {
	return r.Options.AutoCompleteMissingAssets == nil || *r.Options.AutoCompleteMissingAssets
}

func (r *DramaRequest) ShotImages() bool {
	return r.Options.GenerateShotImages == nil || *r.Options.GenerateShotImages
}

func (r *DramaRequest) WantsFullSeries() bool {
	if r.Output.FullSeriesVideo != nil {
		return *r.Output.FullSeriesVideo
	}
	return r.Mode == dramaModeWhole
}

// DramaPlannedAsset is the quote-time asset plan. For prompt input, generated
// assets are estimates until the script/asset recognition stages finish.
type DramaPlannedAsset struct {
	RefID  string `json:"refId,omitempty"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Action string `json:"action"` // import_reference | generate | estimate
}

type DramaAssetPlan struct {
	Mode       string              `json:"mode"` // generate | reference | mixed
	Provided   []DramaPlannedAsset `json:"provided"`
	ToGenerate []DramaPlannedAsset `json:"toGenerate"`
}

type DramaWalletView struct {
	AvailableCredits int  `json:"availableCredits"`
	HeldCredits      int  `json:"heldCredits,omitempty"`
	CanStart         bool `json:"canStart"`
}

// DramaQuoteBreakdown makes the estimate explainable in Bonnie. Text covers
// outline + asset recognition + shot planning; image covers asset and shot
// images; video covers segment generation; speech covers voice lines. Buffer is
// the conservative 10% markup, so the parts add up to productionCredits.
type DramaQuoteBreakdown struct {
	Text   int `json:"text"`
	Image  int `json:"image"`
	Video  int `json:"video"`
	Speech int `json:"speech"`
	Buffer int `json:"buffer"`
}

type DramaQuoteResponse struct {
	QuoteID               string              `json:"quoteId"`
	QuoteHash             string              `json:"quoteHash"`
	ExpiresAt             string              `json:"expiresAt"`
	Mode                  string              `json:"mode"`
	PlannedEpisodeCount   int                 `json:"plannedEpisodeCount"`
	EpisodeCountSource    string              `json:"episodeCountSource"` // estimated | user
	AssetPlan             DramaAssetPlan      `json:"assetPlan"`
	PlanningCredits       int                 `json:"planningCredits"`
	ProductionCredits     int                 `json:"productionCredits"`
	EstimatedCredits      int                 `json:"estimatedCredits"`
	UpperCredits          int                 `json:"upperCredits"`
	Breakdown             DramaQuoteBreakdown `json:"breakdown"`
	Wallet                DramaWalletView     `json:"wallet"`
	RequiresFinalApproval bool                `json:"requiresFinalApproval"`
}

type DramaRunView struct {
	ID                  string    `json:"runId"`
	ClientRunID         string    `json:"clientRunId"`
	Mode                string    `json:"mode"`
	Status              string    `json:"status"`
	Stage               string    `json:"stage"`
	ProjectID           string    `json:"projectId,omitempty"`
	PlannedEpisodeCount int       `json:"plannedEpisodeCount"`
	EpisodeCountSource  string    `json:"episodeCountSource"`
	Progress            int       `json:"progress"`
	EstimatedCredits    int       `json:"estimatedCredits,omitempty"`
	UpperCredits        int       `json:"upperCredits,omitempty"`
	ErrorCode           string    `json:"errorCode,omitempty"`
	ErrorMessage        string    `json:"errorMessage,omitempty"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

type DramaCreateRunRequest struct {
	ClientRunID string `json:"clientRunId"`
	QuoteID     string `json:"quoteId"`
	QuoteHash   string `json:"quoteHash"`
	Approval    string `json:"approval"`
}

type DramaRunEventView struct {
	Seq          int64          `json:"seq"`
	Type         string         `json:"type"`
	RunID        string         `json:"runId"`
	Stage        string         `json:"stage,omitempty"`
	EpisodeIndex int            `json:"episodeIndex,omitempty"`
	EpisodeCount int            `json:"episodeCount,omitempty"`
	Progress     int            `json:"progress,omitempty"`
	Message      string         `json:"message,omitempty"`
	Data         map[string]any `json:"data,omitempty"`
	CreatedAt    time.Time      `json:"createdAt"`
}

type DramaArtifactsResponse struct {
	RunID           string                 `json:"runId"`
	ProjectID       string                 `json:"projectId,omitempty"`
	Mode            string                 `json:"mode"`
	EpisodeCount    int                    `json:"episodeCount"`
	Episodes        []DramaEpisodeArtifact `json:"episodes"`
	FullSeriesVideo string                 `json:"fullSeriesVideo,omitempty"`
	Project         *DramaProjectLink      `json:"project,omitempty"`
}

type DramaEpisodeArtifact struct {
	Index           int     `json:"index"`
	Title           string  `json:"title"`
	Video           string  `json:"video,omitempty"`
	Subtitle        string  `json:"subtitle,omitempty"`
	DurationSeconds float64 `json:"durationSeconds,omitempty"`
}

type DramaProjectLink struct {
	ID  string `json:"id"`
	URL string `json:"url,omitempty"`
}

type DramaActionRequest struct {
	Action       string `json:"action"`
	EpisodeIndex int    `json:"episodeIndex,omitempty"`
	Stage        string `json:"stage,omitempty"`
	QuoteHash    string `json:"quoteHash,omitempty"`
}

// Validate normalizes the request and identifies invalid fields.
func (r *DramaRequest) Validate() *DramaError {
	if r == nil {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "", "请求内容为空")
	}
	if r.ContractVersion != dramaContractVersion {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "contractVersion",
			"不支持的接口版本，当前只支持 "+dramaContractVersion)
	}
	r.ClientRunID = strings.TrimSpace(r.ClientRunID)
	if r.ClientRunID == "" || len(r.ClientRunID) > 128 {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "clientRunId", "clientRunId 不能为空且不能超过 128 字符")
	}
	r.Title = strings.TrimSpace(r.Title)
	if r.Title == "" {
		r.Title = "未命名短剧"
	}
	if utf8.RuneCountInString(r.Title) > 80 {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "title", "标题不能超过 80 个字")
	}
	r.Mode = strings.TrimSpace(r.Mode)
	if r.Mode != dramaModeWhole && r.Mode != dramaModeEpisodic {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "mode", "mode 只支持 whole 或 episodic")
	}
	r.Source.Type = strings.TrimSpace(r.Source.Type)
	switch r.Source.Type {
	case "prompt":
		r.Source.Prompt = strings.TrimSpace(r.Source.Prompt)
		if r.Source.Prompt == "" {
			return dramaBadRequest("DRAMA_SOURCE_REQUIRED", "source.prompt", "请提供故事想法")
		}
		if utf8.RuneCountInString(r.Source.Prompt) > 50000 {
			return dramaBadRequest("DRAMA_INPUT_INVALID", "source.prompt", "故事内容不能超过 50000 字")
		}
	case "script":
		r.Source.Script = strings.TrimSpace(r.Source.Script)
		if r.Source.Script == "" {
			return dramaBadRequest("DRAMA_SOURCE_REQUIRED", "source.script", "请提供剧本内容")
		}
		if utf8.RuneCountInString(r.Source.Script) > 50000 {
			return dramaBadRequest("DRAMA_INPUT_INVALID", "source.script", "剧本不能超过 50000 字")
		}
	default:
		return dramaBadRequest("DRAMA_INPUT_INVALID", "source.type", "source.type 只支持 prompt 或 script")
	}
	if r.Episode.DurationSeconds == 0 {
		r.Episode.DurationSeconds = 90
	}
	if r.Episode.DurationSeconds < 5 || r.Episode.DurationSeconds > 600 {
		return dramaBadRequest("DRAMA_DURATION_UNSUPPORTED", "episode.durationSeconds", "单集时长必须在 5–600 秒之间")
	}
	if r.Mode == dramaModeEpisodic {
		if r.Episode.Count < 1 || r.Episode.Count > 120 {
			return dramaBadRequest("DRAMA_EPISODE_COUNT_UNSUPPORTED", "episode.count", "逐集模式集数必须在 1–120 之间")
		}
	} else {
		r.Episode.Count = 0 // whole mode decides the count from the story
	}
	r.Style.Ratio = strings.TrimSpace(r.Style.Ratio)
	if r.Style.Ratio == "" {
		r.Style.Ratio = "9:16"
	}
	if r.Style.Ratio != "16:9" && r.Style.Ratio != "9:16" && r.Style.Ratio != "1:1" {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "style.ratio", "只支持 16:9、9:16、1:1")
	}
	r.Style.Language = normalizeDramaLanguage(r.Style.Language)
	r.Style.VisualStyle = normalizeDramaStyle(r.Style.VisualStyle)
	if r.Options.ExecutionMode == "" {
		r.Options.ExecutionMode = "one_click"
	}
	if r.Options.ExecutionMode != "one_click" {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "options.executionMode", "第一版只支持 one_click")
	}
	if !r.Output.Video && !r.Output.Project {
		return dramaBadRequest("DRAMA_INPUT_INVALID", "output", "output.video 和 output.project 至少选择一项")
	}
	seen := map[string]bool{}
	for i := range r.References {
		ref := &r.References[i]
		ref.RefID = strings.TrimSpace(ref.RefID)
		ref.Kind = strings.ToLower(strings.TrimSpace(ref.Kind))
		ref.Name = strings.TrimSpace(ref.Name)
		if ref.RefID == "" {
			return dramaBadRequest("DRAMA_REFERENCE_INVALID", fmt.Sprintf("references[%d].refId", i), "参考图缺少 refId")
		}
		if seen[ref.RefID] {
			return dramaBadRequest("DRAMA_REFERENCE_DUPLICATE", fmt.Sprintf("references[%d].refId", i), "refId 重复："+ref.RefID)
		}
		seen[ref.RefID] = true
		if ref.Kind != "character" && ref.Kind != "scene" && ref.Kind != "prop" {
			return dramaBadRequest("DRAMA_REFERENCE_KIND_INVALID", fmt.Sprintf("references[%d].kind", i), "kind 只支持 character、scene、prop")
		}
		if ref.Name == "" {
			return dramaBadRequest("DRAMA_REFERENCE_METADATA_REQUIRED", fmt.Sprintf("references[%d].name", i), "参考图缺少 name")
		}
		if ref.MediaRef.UploadID == "" && ref.MediaRef.URL == "" {
			return dramaBadRequest("DRAMA_REFERENCE_METADATA_REQUIRED", fmt.Sprintf("references[%d].mediaRef", i), "参考图缺少 mediaRef")
		}
		if ref.MediaRef.URL != "" && !strings.HasPrefix(ref.MediaRef.URL, "http://") && !strings.HasPrefix(ref.MediaRef.URL, "https://") {
			return dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", fmt.Sprintf("references[%d].mediaRef.url", i), "参考图 URL 无效")
		}
		if ref.AudioRef.UploadID != "" || ref.AudioRef.URL != "" {
			if ref.Kind != "character" {
				return dramaBadRequest("DRAMA_REFERENCE_INVALID", fmt.Sprintf("references[%d].audioRef", i), "参考音频目前只支持角色")
			}
			if ref.AudioRef.URL != "" && !strings.HasPrefix(ref.AudioRef.URL, "http://") && !strings.HasPrefix(ref.AudioRef.URL, "https://") {
				return dramaBadRequest("DRAMA_REFERENCE_MEDIA_UNREADABLE", fmt.Sprintf("references[%d].audioRef.url", i), "参考音频 URL 无效")
			}
		}
		ref.ImageLayout = strings.ToLower(strings.TrimSpace(ref.ImageLayout))
		if ref.ImageLayout == "" {
			ref.ImageLayout = "portrait"
		}
		if ref.ImageLayout != "portrait" && ref.ImageLayout != "turnaround" {
			return dramaBadRequest("DRAMA_REFERENCE_INVALID", fmt.Sprintf("references[%d].imageLayout", i), "imageLayout 只支持 portrait 或 turnaround")
		}
		if ref.ImageLayout == "turnaround" && ref.Kind != "character" {
			return dramaBadRequest("DRAMA_REFERENCE_INVALID", fmt.Sprintf("references[%d].imageLayout", i), "只有角色参考图可以使用 turnaround")
		}
	}
	return nil
}

func normalizeDramaLanguage(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "zh", "zh-cn", "chinese", "中文":
		return "中文"
	case "en", "en-us", "english", "英文":
		return "英文"
	case "ja", "jp", "japanese", "日文":
		return "日文"
	case "ko", "korean", "韩文":
		return "韩文"
	default:
		return "中文"
	}
}

func normalizeDramaStyle(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "cinematic-real", "real", "photoreal", "真人电影":
		return "真人电影"
	case "2d-anime", "anime", "2d", "2d 国漫":
		return "2D 国漫"
	case "3d-anime", "3d", "3d 动画":
		return "3D 动画"
	case "watercolor", "水彩插画":
		return "水彩插画"
	case "pixel", "像素艺术":
		return "像素艺术"
	case "sketch", "2d 简笔画":
		return "2D 简笔画"
	default:
		if utf8.RuneCountInString(value) <= 40 {
			return strings.TrimSpace(value)
		}
		return "真人电影"
	}
}

// EstimateWholeEpisodes mirrors the workbench's whole-mode estimate: the story
// length decides how many episodes are planned. The outline model may adjust
// the final count, so the quote calls this an estimate.
func estimateWholeEpisodes(text string, duration int) int {
	chars := 0
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		chars++
	}
	perEpisode := duration * 5
	if perEpisode < 240 {
		perEpisode = 240
	}
	n := (chars + perEpisode - 1) / perEpisode
	if n < 1 {
		n = 1
	}
	if n > 120 {
		n = 120
	}
	return n
}

func dramaQuoteHash(parts ...any) string {
	h := sha256.New()
	for _, part := range parts {
		switch v := part.(type) {
		case string:
			h.Write([]byte(v))
		case []byte:
			h.Write(v)
		default:
			raw, _ := json.Marshal(v)
			h.Write(raw)
		}
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
