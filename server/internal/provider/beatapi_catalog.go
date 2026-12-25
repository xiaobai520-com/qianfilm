package provider

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

type beatAPICatalogEntry struct {
	ID              string   `json:"id"`
	Family          string   `json:"family"`
	MediaType       string   `json:"media_type"`
	Endpoints       []string `json:"endpoints"`
	MaxOutputTokens int      `json:"max_output_tokens"`
	Availability    string   `json:"availability"`
	InputModes      []string `json:"input_modes"`
	InputSchema     struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	} `json:"input_schema"`
}

func readBeatAPICatalog(ctx context.Context, client *http.Client, path string) ([]beatAPICatalogEntry, error) {
	raw, _, err := RequestRaw(ctx, beatAPIClient(client), BeatAPIMediaBase+path, "", nil, 8*time.Second, 2<<20)
	if err != nil {
		return nil, err
	}
	var response struct {
		Data struct {
			Models []beatAPICatalogEntry `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Data.Models == nil {
		return nil, apperr.WithStatus(502, "BeatAPI 未返回有效的分类模型目录")
	}
	return response.Data.Models, nil
}

func FetchBeatAPICatalog(ctx context.Context, client *http.Client, key, kind string) ([]UpstreamModel, error) {
	if key == "" {
		return nil, apperr.New(beatAPIKeyRequired)
	}
	if kind == "text" {
		return fetchBeatAPITextModels(ctx, client, key)
	}
	mediaType := kind
	if kind == "speech" {
		mediaType = "audio"
	}
	entries, err := readBeatAPICatalog(ctx, client, "/media/models?media_type="+url.QueryEscape(mediaType))
	if err != nil {
		return nil, err
	}
	models := make([]UpstreamModel, 0, len(entries))
	for _, entry := range entries {
		if entry.ID == "" || (entry.MediaType != "" && entry.MediaType != mediaType) ||
			(entry.Availability != "" && entry.Availability != "available") {
			continue
		}
		model := UpstreamModel{ID: entry.ID, Kind: kind}
		switch kind {
		case "image":
			spec, ok := beatAPIImages[entry.ID]
			if !ok {
				continue
			}
			model.Sizes, model.Qualities = spec.tiers, spec.qualities
		case "video":
			spec, ok := entry.videoSpec()
			if !ok {
				continue
			}
			capability := spec.capability()
			model.Resolutions, model.VideoCapability = capability.Resolutions, &capability
			model.beatAPIVideo = &spec
		case "speech":
			if entry.ID != beatAPISpeechModel {
				continue
			}
		}
		models = append(models, model)
	}
	return models, nil
}

func fetchBeatAPITextModels(ctx context.Context, client *http.Client, key string) ([]UpstreamModel, error) {
	// /models is account-scoped, but `openai` is also advertised for media
	// models. The public text directory supplies the missing capability type.
	accountModels, err := FetchUpstreamModels(ctx, beatAPIClient(client), BeatAPITextBase, key)
	if err != nil {
		return nil, err
	}
	entries, err := readBeatAPICatalog(ctx, client, "/text/models")
	if err != nil {
		return nil, err
	}
	chat := make(map[string]beatAPICatalogEntry, len(entries))
	for _, entry := range entries {
		if entry.ID != "" && entry.Family != "claude" && slices.Contains(entry.Endpoints, "openai") {
			chat[strings.ToLower(entry.ID)] = entry
		}
	}
	models := make([]UpstreamModel, 0, len(accountModels))
	for _, model := range accountModels {
		if entry, ok := chat[strings.ToLower(model.ID)]; ok {
			model.Kind = "text"
			if model.MaxOutputTokens <= 0 {
				model.MaxOutputTokens = entry.MaxOutputTokens
			}
			models = append(models, model)
		}
	}
	return models, nil
}

type beatAPIInputField struct {
	Type     string   `json:"type"`
	Minimum  int      `json:"minimum"`
	Maximum  int      `json:"maximum"`
	MaxItems int      `json:"maxItems"`
	Enum     []string `json:"enum"`
}

func (m beatAPICatalogEntry) field(name string) beatAPIInputField {
	var field beatAPIInputField
	if raw := m.InputSchema.Properties[name]; raw != nil {
		_ = json.Unmarshal(raw, &field)
	}
	return field
}

func (m beatAPICatalogEntry) videoSpec() (beatAPIVideoSpec, bool) {
	if len(m.InputSchema.Properties) == 0 {
		return (&Config{}).beatAPISpec(m.ID)
	}
	for _, field := range m.InputSchema.Required {
		switch field {
		case "model", "prompt", "duration", "resolution":
		default:
			return beatAPIVideoSpec{}, false
		}
	}
	duration := m.field("duration")
	spec := beatAPIVideoSpec{
		MinDuration: duration.Minimum,
		MaxDuration: duration.Maximum,
		Images:      m.field("reference_images").MaxItems,
		Videos:      m.field("reference_videos").MaxItems,
		Audios:      m.field("reference_audios").MaxItems,
		Frames:      min(2, m.field("images").MaxItems),
		Ratios:      m.field("aspect_ratio").Enum,
		NeedsVisual: len(m.InputModes) > 0 && !slices.Contains(m.InputModes, "text"),
	}
	for _, resolution := range m.field("resolution").Enum {
		value := strings.ToLower(resolution)
		if m.ID == "kling-v4.5-preview" && value == "480p" {
			continue // 480p is the preview draft tier, not a regular video task.
		}
		if m.ID == "kling-v3" {
			switch value {
			case "std":
				value = "720p"
			case "pro":
				value = "1080p"
			}
		}
		switch value {
		case "480p", "720p", "768p", "1080p", "2k", "4k":
			if !slices.Contains(spec.Resolutions, value) {
				spec.Resolutions = append(spec.Resolutions, value)
			}
		}
	}
	if m.field("generate_audio").Type == "boolean" && m.ID != "pixverse-v7" {
		spec.AudioField = "generate_audio"
	} else if m.field("sound").Type == "boolean" {
		spec.AudioField = "sound"
	}
	switch m.ID {
	case "veo-3.1":
		// Veo publishes a fixed 8s clip and rejects a duration field.
		spec.MinDuration, spec.MaxDuration, spec.FixedDuration = 8, 8, true
	case "wan-3.0", "wan-3.0-prime":
		spec.Images = m.field("images").MaxItems
	}
	return spec, spec.valid()
}

func (s beatAPIVideoSpec) valid() bool {
	return len(s.Resolutions) > 0 && s.MinDuration > 0 && s.MaxDuration >= s.MinDuration && s.MaxDuration <= 300
}

func storedBeatAPIVideoSpecs(data SettingsData) map[string]beatAPIVideoSpec {
	section, _ := data["beatapi"].(map[string]any)
	value := section["videoSpecs"]
	if specs, ok := value.(map[string]beatAPIVideoSpec); ok {
		return specs
	}
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	var specs map[string]beatAPIVideoSpec
	if err != nil || json.Unmarshal(raw, &specs) != nil {
		return nil
	}
	maps.DeleteFunc(specs, func(id string, spec beatAPIVideoSpec) bool { return id == "" || !spec.valid() })
	return specs
}

// PrepareBeatAPIVideoSpecs adds official request contracts for newly enabled
// BeatAPI models. Saved contracts survive restarts or a catalog outage.
func PrepareBeatAPIVideoSpecs(ctx context.Context, client *http.Client, cfg *Config, data SettingsData) error {
	ids := append([]string{cfg.VideoModel}, cfg.VideoModels...)
	var missing []string
	for _, id := range ids {
		if id == "" || !cfg.VideoPlatformEnabled(id) || cfg.ForVideoModel(id).VideoProvider != BeatAPIProvider {
			continue
		}
		if cfg.BeatAPIKey == "" {
			return apperr.New(beatAPIKeyRequired)
		}
		if _, ok := cfg.beatAPISpec(id); !ok && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	models, err := FetchBeatAPICatalog(ctx, client, cfg.BeatAPIKey, "video")
	if err != nil {
		return err
	}
	specs := maps.Clone(cfg.beatAPIVideoSpecs)
	if specs == nil {
		specs = make(map[string]beatAPIVideoSpec)
	}
	for _, id := range missing {
		index := slices.IndexFunc(models, func(model UpstreamModel) bool { return model.ID == id })
		if index < 0 || models[index].beatAPIVideo == nil {
			return apperr.New("BeatAPI 视频目录没有可用型号「" + id + "」，请拉取上游后选择视频型号")
		}
		specs[id] = *models[index].beatAPIVideo
	}
	section, _ := data["beatapi"].(map[string]any)
	if section == nil {
		section = map[string]any{"key": cfg.BeatAPIKey}
		data["beatapi"] = section
	}
	section["videoSpecs"] = specs
	cfg.beatAPIVideoSpecs = specs
	return nil
}
