package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLegacyPluginRequestsRequireSameOrigin(t *testing.T) {
	for _, fixture := range []struct {
		origin, referer, site string
		want                  bool
	}{
		{"https://qianfilm.example", "", "", true},
		{"", "https://qianfilm.example/canvas", "", true},
		{"", "", "same-origin", true},
		{"https://attacker.example", "", "cross-site", false},
		{"null", "", "", false},
		{"", "", "", false},
	} {
		r := httptest.NewRequest(http.MethodPost, "https://qianfilm.example/qianapi/ai/generate", nil)
		r.Header.Set("Origin", fixture.origin)
		r.Header.Set("Referer", fixture.referer)
		r.Header.Set("Sec-Fetch-Site", fixture.site)
		if got := sameOriginPluginRequest(r); got != fixture.want {
			t.Fatalf("origin=%q referer=%q site=%q: %v", fixture.origin, fixture.referer, fixture.site, got)
		}
	}
}
