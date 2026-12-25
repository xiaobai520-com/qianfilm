package bonnie

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestResolveVerifiedPhone(t *testing.T) {
	const secret = "test-app-secret"
	const expected = "bonnie-existing"
	verifiedAt := time.Now().UTC().Truncate(time.Second)
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusConflict} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/products/identities/resolve" {
				t.Errorf("unexpected resolve request: %s %s", r.Method, r.URL.Path)
			}
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(input) != 6 || input["phone"] != "+8613800138000" || input["appid"] != "wx0123456789abcdef" || input["product_user_id"] != "qianfilm-user" || input["verified_at"] != float64(verifiedAt.Unix()) || input["expected_sub"] != expected {
				t.Errorf("unexpected phone delegation body: %v", input)
			}
			fields, _ := json.Marshal([]any{input["request_id"], "qianfilm-user", "+8613800138000", "wx0123456789abcdef", verifiedAt.Unix(), expected})
			canonical := strings.Join([]string{"POST", "/api/products/identities/resolve", "product-app", r.Header.Get("X-Bonnie-Timestamp"), r.Header.Get("X-Bonnie-Nonce"), string(fields)}, "\n")
			mac := hmac.New(sha256.New, []byte(secret))
			_, _ = mac.Write([]byte(canonical))
			if r.Header.Get("X-Bonnie-Client-Id") != "product-app" || hex.EncodeToString(mac.Sum(nil)) != r.Header.Get("X-Bonnie-Signature") || r.Header.Get("Authorization") != "" {
				t.Error("request did not use the documented Bonnie app signature")
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"sub":"` + expected + `","phone_verified":true}`))
		}))
		client, err := New(Config{BaseURL: server.URL, AllowLocalHTTP: true, ClientID: "product-app", ClientSecret: secret})
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		sub, err := client.ResolveVerifiedPhone(context.Background(), "qianfilm-user", "+8613800138000", "wx0123456789abcdef", expected, verifiedAt)
		server.Close()
		if status == http.StatusOK {
			if err != nil || sub != expected {
				t.Fatalf("resolve returned %q: %v", sub, err)
			}
		} else if api, ok := err.(*APIError); !ok || api.Status != status || sub != "" {
			t.Fatalf("HTTP %d returned %q: %v", status, sub, err)
		}
	}
}
