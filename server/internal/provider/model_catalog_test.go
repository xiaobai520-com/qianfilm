package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestUpstreamCatalogReadsCandidateConnectionAndQuality(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("catalog requested the wrong upstream or key")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"cdance2.0-fast-0807","capabilities":{"resolutions":["720P","4k"]}},{"id":"gpt-image-2.6-cdn","supported_endpoint_types":["image-generation"]}]}`)
	}))
	defer upstream.Close()
	models, err := FetchUpstreamModels(context.Background(), upstream.Client(), upstream.URL+"/v1/", "test-key")
	if err != nil || len(models) != 2 {
		t.Fatalf("upstream model list failed: %v", err)
	}
	if actual := CatalogChoices(VideoResolutions(models[0].ID), models[0].Resolutions); !slices.Equal(actual, []string{"720p"}) {
		t.Fatalf("cannot offer a resolution absent from either side: %v", actual)
	}
	if actual := CatalogChoices(ImageQualityFor(models[1].ID).Values, models[1].Qualities); !slices.Equal(actual, []string{"low", "medium", "high"}) {
		t.Fatalf("expected documented quality choices for an id-only upstream: %v", actual)
	}
}
