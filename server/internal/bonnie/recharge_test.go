package bonnie

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQuoteRechargeUsageTerms(t *testing.T) {
	const (
		sub       = "a1b2c333-1234-4123-8123-111122223333"
		collector = "qianfilm"
		merchant  = "merchant-fixture"
	)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		wantPath := "/api/products/v1/wallet/users/" + sub + "/external-recharge/quote"
		if r.Method != http.MethodPost || r.URL.Path != wantPath {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if id, secret, ok := r.BasicAuth(); !ok || id != "client" || secret != "secret" {
			t.Errorf("basic auth = %q/%q/%v", id, secret, ok)
		}
		if key := r.Header.Get("Idempotency-Key"); key != "recharge-quote:usage-order" {
			t.Errorf("idempotency key = %q", key)
		}
		var body RechargeQuoteRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.ProtocolVersion != 2 || body.Mode != "usage" || body.AmountCents != 100 ||
			body.PackageCode != "" || body.Collector != collector || body.Channel != "wechat" || body.MerchantID != merchant {
			t.Errorf("unexpected quote request: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"quote":{"quoteId":"usage-quote","revision":"r1","collector":%q,"channel":"wechat","merchantId":%q,
			"packageVersion":"usage","currency":"CNY","amountCents":100,"principalCredits":0,"giftCredits":100,
			"giftValiditySeconds":0,"expiresAt":1765000000000}}`, collector, merchant)
	}))
	defer server.Close()

	client := NewPointsClient(server.URL, "client", "secret")
	terms, err := client.QuoteRecharge(context.Background(), sub, RechargeQuoteRequest{
		ProtocolVersion: 2, Mode: "usage", AmountCents: 100,
		Collector: collector, Channel: "wechat", MerchantID: merchant,
	}, "recharge-quote:usage-order")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || terms.Mode != "usage" || terms.PackageCode != "" ||
		terms.QuoteID != "usage-quote" || terms.PackageVersion != "usage" ||
		terms.AmountCents != 100 || terms.PrincipalCredits != 0 || terms.GiftCredits != 100 {
		t.Fatalf("unexpected usage quote: %+v (calls=%d)", terms, calls)
	}
}
