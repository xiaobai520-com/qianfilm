package provider

import (
	"strings"
	"time"
)

const (
	DefaultImageTimeoutSeconds = 240
	MaxImageTimeoutSeconds     = 3600
)

func imageTimeoutOrDefault(seconds int) int {
	if seconds < 1 || seconds > MaxImageTimeoutSeconds {
		return DefaultImageTimeoutSeconds
	}
	return seconds
}

// ImageRequestTimeout is resolved only after the job has selected its image model.
func (c *Config) ImageRequestTimeout() time.Duration {
	seconds := imageTimeoutOrDefault(c.ImageTimeoutSeconds)
	if override := c.ImageModelTimeouts[strings.TrimSpace(c.ImageModel)]; override > 0 && override <= MaxImageTimeoutSeconds {
		seconds = override
	}
	return time.Duration(seconds) * time.Second
}

func normalizeImageModelTimeouts(raw any) map[string]int {
	out := map[string]int{}
	add := func(model string, seconds int) {
		model = strings.TrimSpace(model)
		if model != "" && len([]rune(model)) <= 120 && seconds > 0 && seconds <= MaxImageTimeoutSeconds {
			out[model] = seconds
		}
	}
	switch models := raw.(type) {
	case map[string]any:
		for model, seconds := range models {
			add(model, intOf(seconds))
		}
	case map[string]int:
		for model, seconds := range models {
			add(model, seconds)
		}
	}
	return out
}
