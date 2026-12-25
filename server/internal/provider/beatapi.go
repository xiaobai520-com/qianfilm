package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

const (
	BeatAPIProvider    = "beatapi"
	BeatAPITextBase    = "https://direct.beatapi.io/v1"
	BeatAPIMediaBase   = "https://api-asia.beatapi.io/v1"
	beatAPIKeyRequired = "请在模型与密钥中配置 BeatAPI API Key"
	beatAPISpeechModel = "seed-tts-3.0"
)

func (c *Config) TextEndpoint() (base, key string) {
	if c == nil {
		return "", ""
	}
	c = c.ForModelPlatform("text", c.TextModel)
	if c.TextProvider == BeatAPIProvider {
		return BeatAPITextBase, c.BeatAPIKey
	}
	return c.TextBase, c.TextKey
}

func beatAPIClient(client *http.Client) *http.Client {
	if client == nil {
		client = HTTPClient
	}
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}

// Only advertise models whose request fields are supported by the current canvas.
type beatAPIImageSpec struct {
	maxImages int
	tiers     []string
	qualities []string
	exactSize bool
}

var beatAPIImages = map[string]beatAPIImageSpec{
	"nano-banana-2":          {maxImages: 14, tiers: []string{"1K", "2K", "4K"}},
	"nano-banana-2.1":        {maxImages: 14, tiers: []string{"1K", "2K", "4K"}},
	"nano-banana-3":          {maxImages: 14, tiers: []string{"1K", "2K", "4K", "8K"}},
	"seedream-5-pro":         {maxImages: 10, tiers: []string{"1K", "2K"}},
	"seedream-5.5":           {maxImages: 10, tiers: []string{"1K", "1.5K", "2K"}},
	"gpt-image-2":            {maxImages: 16, tiers: []string{"1K", "2K", "4K"}, exactSize: true},
	"gpt-image-2-std":        {maxImages: 16, tiers: []string{"1K", "2K", "4K"}, qualities: []string{"low", "medium", "high"}, exactSize: true},
	"gpt-image-2.5-flare":    {maxImages: 16, tiers: []string{"1K", "2K", "4K"}, exactSize: true},
	"gpt-image-2.5-sunburst": {maxImages: 16, tiers: []string{"1K", "2K", "4K"}, exactSize: true},
}

type beatAPIVideoSpec struct {
	Resolutions   []string `json:"resolutions"`
	MinDuration   int      `json:"minDuration"`
	MaxDuration   int      `json:"maxDuration"`
	Images        int      `json:"images,omitempty"`
	Videos        int      `json:"videos,omitempty"`
	Audios        int      `json:"audios,omitempty"`
	Frames        int      `json:"frames,omitempty"`
	AudioField    string   `json:"audioField,omitempty"`
	Ratios        []string `json:"ratios,omitempty"`
	FixedDuration bool     `json:"fixedDuration,omitempty"`
	NeedsVisual   bool     `json:"needsVisual,omitempty"`
}

// Defaults for deployments that selected these models before the official
// request contracts were saved alongside the provider settings.
var beatAPIVideos = map[string]beatAPIVideoSpec{
	"magi-2":             {Resolutions: []string{"1080p"}, MinDuration: 4, MaxDuration: 30, Images: 10, Videos: 5, Audios: 5, Frames: 2, AudioField: "generate_audio"},
	"seedance-2":         {Resolutions: []string{"480p", "720p", "1080p", "4k"}, MinDuration: 4, MaxDuration: 15, Images: 9, Videos: 3, Audios: 3, Frames: 2, AudioField: "generate_audio"},
	"seedance-2-fast":    {Resolutions: []string{"480p", "720p"}, MinDuration: 4, MaxDuration: 15, Images: 9, Videos: 3, Audios: 3, Frames: 2, AudioField: "generate_audio"},
	"seedance-2.5":       {Resolutions: []string{"480p", "720p", "1080p", "4k"}, MinDuration: 4, MaxDuration: 30, Images: 30, Videos: 10, Audios: 10, Frames: 2, AudioField: "generate_audio"},
	"seedance-2.5-flash": {Resolutions: []string{"480p", "720p"}, MinDuration: 4, MaxDuration: 30, Images: 10, Videos: 5, Audios: 5, Frames: 2, AudioField: "generate_audio"},
	"seedance-2.6":       {Resolutions: []string{"720p", "1080p", "4k"}, MinDuration: 4, MaxDuration: 30, Images: 30, Videos: 10, Audios: 10, Frames: 2, AudioField: "generate_audio"},
	"seedance-2.6-flash": {Resolutions: []string{"480p", "720p", "1080p"}, MinDuration: 4, MaxDuration: 30, Images: 10, Videos: 5, Audios: 5, Frames: 2, AudioField: "generate_audio"},
	"minimax-h3":         {Resolutions: []string{"480p", "768p", "1080p", "2k"}, MinDuration: 4, MaxDuration: 30, Images: 9, Videos: 3, Audios: 3, Frames: 2},
	"muse-video-2":       {Resolutions: []string{"720p"}, MinDuration: 4, MaxDuration: 30, Images: 20, Videos: 5, Audios: 5, AudioField: "generate_audio"},
	"kling-v4.5-preview": {Resolutions: []string{"1080p"}, MinDuration: 4, MaxDuration: 45, Frames: 2, AudioField: "generate_audio"},
}

func (s beatAPIVideoSpec) capability() VideoCapability {
	return VideoCapability{
		Resolutions: slices.Clone(s.Resolutions), MinDuration: s.MinDuration, MaxDuration: s.MaxDuration,
		ReferenceImages: boolPointer(s.Images > 0), ReferenceVideos: boolPointer(s.Videos > 0), ReferenceAudios: boolPointer(s.Audios > 0),
		FirstFrame: boolPointer(s.Frames > 0), LastFrame: boolPointer(s.Frames > 1),
		MaxImages: s.Images, MaxVideos: s.Videos, MaxAudios: s.Audios,
	}
}

func (c *Config) beatAPISpec(model string) (beatAPIVideoSpec, bool) {
	if spec, ok := c.beatAPIVideoSpecs[model]; ok {
		return spec, true
	}
	if spec, ok := beatAPIVideos[model]; ok {
		spec.Ratios = []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
		return spec, true
	}
	return beatAPIVideoSpec{}, false
}

func (c *Config) validateBeatAPIVideo(model, resolution string) error {
	if c.BeatAPIKey == "" {
		return apperr.Conflict(beatAPIKeyRequired)
	}
	spec, ok := c.beatAPISpec(model)
	if !ok {
		return apperr.Conflict("请选择已适配的 BeatAPI 视频模型")
	}
	if !slices.Contains(spec.Resolutions, resolution) {
		return apperr.Conflict("BeatAPI 视频模型不支持所选清晰度")
	}
	return nil
}

var beatAPIDefaultVoices = []string{"tina_zh", "yi_chen_zh", "maomao_zh", "chen_wen_zh", "ryan_en", "sarah_en", "stokie_en"}

func beatAPISpeechVoices(configured []string) []string {
	voices := slices.DeleteFunc(slices.Clone(configured), func(voice string) bool {
		// Old MiniMax and Seed Audio presets remain in stored settings but aren't
		// sent to Seed TTS. BeatAPI voice IDs are lowercase and end with a locale.
		return voice != strings.ToLower(voice) || !strings.Contains(voice, "_") || VoiceInCatalog(voice) || IsSeedAudioVoice(voice)
	})
	if len(voices) == 0 {
		return slices.Clone(beatAPIDefaultVoices)
	}
	return voices
}

// Media tasks use the same per-job checkpoint as existing video providers.
// The original input URLs are fingerprinted before private assets are uploaded.
type beatAPIJobOptionsKey struct{}

type beatAPIJobCheckpoint struct {
	kind string
	opts VideoOptions
}

func WithBeatAPIJobOptions(ctx context.Context, kind string, opts VideoOptions) context.Context {
	return context.WithValue(ctx, beatAPIJobOptionsKey{}, beatAPIJobCheckpoint{kind: kind, opts: opts})
}

func beatAPIJobOptions(ctx context.Context, kind string) VideoOptions {
	checkpoint, _ := ctx.Value(beatAPIJobOptionsKey{}).(beatAPIJobCheckpoint)
	if checkpoint.kind != kind {
		return VideoOptions{}
	}
	return checkpoint.opts
}

type beatAPITask struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	PollAfter int    `json:"poll_after_seconds"`
	ErrorCode string `json:"error_code"`
	Output    struct {
		URL   string `json:"url"`
		Media []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"media"`
	} `json:"output"`
}

func readBeatAPITask(ctx context.Context, client *http.Client, endpoint, key string, body any, idempotencyKey string) (beatAPITask, error) {
	raw, _, err := RequestRaw(ctx, client, endpoint, key, body, 120*time.Second, 2<<20, idempotencyKey)
	if err != nil {
		return beatAPITask{}, err
	}
	var response struct {
		Data beatAPITask `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || !validTaskID(response.Data.ID) {
		return beatAPITask{}, apperr.WithStatus(502, "BeatAPI 未返回有效任务编号，请先核查服务商记录")
	}
	if response.Data.Status == "" {
		response.Data.Status = "queued"
	}
	return response.Data, nil
}

func runBeatAPITask(ctx context.Context, client *http.Client, key, kind, mediaDir string, body map[string]any, timeout time.Duration, opts VideoOptions) (beatAPITask, error) {
	var task beatAPITask
	client = beatAPIClient(client)
	endpoint := BeatAPIMediaBase + "/" + kind + "s/tasks"
	fingerprint, err := GenerationCheckpoint(endpoint, body, opts.Resume, "请求内容或服务商已变化，无法查询原 BeatAPI 任务")
	if err != nil {
		return task, err
	}
	task.ID = RemoteTaskID(opts.Resume)
	if task.ID == "" {
		if err := prepareBeatAPIReferences(ctx, client, key, mediaDir, body); err != nil {
			return task, err
		}
		if kind == "image" {
			if beforeSubmit, _ := ctx.Value(imageSubmissionKey{}).(func(context.Context) error); beforeSubmit != nil {
				if err := beforeSubmit(ctx); err != nil {
					return task, err
				}
			}
		}
		task, err = readBeatAPITask(ctx, client, endpoint, key, body, opts.IdempotencyKey)
		if err != nil {
			return task, err
		}
		if opts.OnCreated != nil {
			opts.OnCreated(map[string]any{"id": task.ID, "fingerprint": fingerprint, "kind": kind, "createdAt": time.Now().UTC().Format(time.RFC3339Nano)})
		}
	}
	if !validTaskID(task.ID) {
		return task, apperr.New("BeatAPI 任务编号无效")
	}
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	taskID := task.ID
	pollCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reportProgress(ctx, 20)
	for {
		switch task.Status {
		case "succeeded":
			reportProgress(ctx, 85)
			return task, nil
		case "failed":
			if task.ErrorCode == "content_policy_violation" {
				return task, apperr.New("BeatAPI 内容审核未通过，请检查提示词或参考素材")
			}
			return task, apperr.WithStatus(502, "BeatAPI 任务失败，请核对服务商记录："+taskID)
		case "processing":
			reportProgress(ctx, 50)
		}
		wait := time.Duration(max(0, min(task.PollAfter, 120))) * time.Second
		if wait == 0 && task.Status != "" {
			wait = 5 * time.Second
		}
		select {
		case <-pollCtx.Done():
			return task, WithGenerationFailure(apperr.WithStatus(502, "BeatAPI 原任务尚未返回结果，可查询原任务："+taskID), "generation_timeout")
		case <-time.After(wait):
		}
		result, err := readBeatAPITask(pollCtx, client, BeatAPIMediaBase+"/tasks/"+url.PathEscape(taskID), key, nil, "")
		if err != nil {
			var upstream *apperr.AppError
			if GenerationFailureCode(err) == "service_rejected" || (errors.As(err, &upstream) && upstream.Status < 500 && upstream.Status != 429) {
				return task, err
			}
			task.PollAfter = max(task.PollAfter, 5)
			continue
		}
		if result.ID != taskID {
			return task, apperr.WithStatus(502, "BeatAPI 返回的任务编号与原任务不一致")
		}
		task = result
	}
}

func (task beatAPITask) download(ctx context.Context, client *http.Client, kind string, limit int64) ([]byte, error) {
	link := task.Output.URL
	for _, file := range task.Output.Media {
		if file.Type == kind && file.URL != "" {
			link = file.URL
			break
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	return DownloadMedia(ctx, beatAPIClient(client), link, []string{"media.beatapi.io", "files.beatapi.io"}, limit)
}
