package provider

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

type UpstreamModel struct {
	ID              string
	Kind            string
	Endpoints       []string
	Resolutions     []string
	Sizes           []string
	Qualities       []string
	Reasoning       []string
	MaxOutputTokens int
	VideoCapability *VideoCapability
	beatAPIVideo    *beatAPIVideoSpec
}

// SpeechAPIBase keeps the model catalog and OpenAI-compatible speech requests
// on the same API prefix, including when an operator pastes an endpoint URL.
func SpeechAPIBase(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	base = strings.TrimSuffix(base, "/audio/speech")
	base = strings.TrimSuffix(base, "/models")
	if base == "" || strings.HasSuffix(base, "/v1") {
		return base
	}
	return base + "/v1"
}

func FetchSpeechUpstreamModels(ctx context.Context, client *http.Client, base, key string) ([]UpstreamModel, error) {
	if !validBase(base) || key == "" {
		return nil, apperr.New("请填写上游接口地址和密钥")
	}
	bare := strings.TrimRight(strings.TrimSpace(base), "/")
	if strings.HasSuffix(bare, "/contents/generations") || strings.HasSuffix(bare, "/api/v3") {
		return FetchUpstreamModels(ctx, client, strings.TrimSuffix(bare, "/contents/generations"), key)
	}
	if u, err := url.Parse(bare); err == nil && u.Path == "" && isArkAudioHost(u.Hostname()) {
		return FetchUpstreamModels(ctx, client, bare+"/api/v3", key)
	}
	apiBase := SpeechAPIBase(base)
	models, err := FetchUpstreamModels(ctx, client, apiBase, key)
	// Some compatible gateways publish their catalog at /models rather than
	// /v1/models. Only fall back for an explicitly configured bare API prefix.
	if (err != nil || len(models) == 0) && apiBase == bare+"/v1" && ctx.Err() == nil {
		if fallback, fallbackErr := FetchUpstreamModels(ctx, client, bare, key); fallbackErr == nil {
			return fallback, nil
		}
	}
	return models, err
}

func FetchUpstreamModels(ctx context.Context, client *http.Client, base, key string) ([]UpstreamModel, error) {
	if !validBase(base) || key == "" {
		return nil, apperr.New("请填写上游接口地址和密钥")
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	endpoint := strings.TrimRight(base, "/")
	if !strings.HasSuffix(endpoint, "/models") {
		endpoint += "/models"
	}
	resp, err := RequestJSON(ctx, &clientCopy, endpoint, key, nil, 8*time.Second, 2<<20)
	if err != nil {
		return nil, err
	}
	rows, ok := resp["data"].([]any)
	if !ok {
		rows, ok = resp["models"].([]any)
	}
	if !ok {
		return nil, apperr.WithStatus(502, "上游没有返回可识别的模型清单")
	}
	models := make([]UpstreamModel, 0, len(rows))
	seen := map[string]bool{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id := strings.TrimSpace(strOf(row["id"]))
		if name, ok := raw.(string); ok {
			id = strings.TrimSpace(name)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		capabilities, _ := row["capabilities"].(map[string]any)
		values := func(keys ...string) []string {
			for _, field := range keys {
				for _, source := range []map[string]any{capabilities, row} {
					if list := stringsOfAny(source[field]); len(list) > 0 {
						return list
					}
				}
			}
			return nil
		}
		kind := strings.TrimSpace(strOf(row["type"]))
		if kind == "" {
			kind = strings.TrimSpace(strOf(row["model_type"]))
		}
		models = append(models, UpstreamModel{
			ID: id, Kind: strings.ToLower(kind), Endpoints: values("supported_endpoint_types", "endpoints", "supported_endpoints"),
			Resolutions: values("resolutions", "supported_resolutions"), Sizes: values("sizes", "supported_sizes"),
			Qualities: values("qualities", "supported_qualities"), Reasoning: values("reasoning_efforts", "supported_reasoning_efforts"),
			MaxOutputTokens: max(intOf(row["max_output_tokens"]), intOf(capabilities["max_output_tokens"])),
		})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

// CatalogChoices only offers upstream values that the request adapter can send.
func CatalogChoices(supported, upstream []string) []string {
	if len(upstream) == 0 {
		return supported
	}
	return slices.DeleteFunc(slices.Clone(supported), func(value string) bool {
		return !slices.ContainsFunc(upstream, func(candidate string) bool { return strings.EqualFold(candidate, value) })
	})
}

func CatalogVideoDuration(model string) [2]int {
	minSeconds, maxSeconds := videoDurationBounds(model)
	return [2]int{minSeconds, maxSeconds}
}

// CatalogVideoDurationFor 返回当前配置下该模型最终生效的时长区间。
func CatalogVideoDurationFor(cfg *Config, model string) [2]int {
	minSeconds, maxSeconds := cfg.VideoModelDurationBounds(model)
	return [2]int{minSeconds, maxSeconds}
}
