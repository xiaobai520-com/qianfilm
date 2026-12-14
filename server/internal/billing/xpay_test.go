package billing

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestXpayQueryPreservesActualPaymentTime(t *testing.T) {
	paidTime := int64(1797035700)
	provider := &XpayConfig{offerID: "fixture", appKey: "fixture", appID: "fixture", appSecret: "fixture",
		token: "fixture", tokenUntil: time.Now().Add(time.Hour)}
	provider.client = &http.Client{Transport: alipayTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/xpay/query_order" {
			t.Fatalf("unexpected query %s", r.URL.Path)
		}
		body := fmt.Sprintf(`{"errcode":0,"order":{"order_id":"order","order_type":7,"status":2,"order_fee":1,"paid_fee":1,"wxpay_order_id":"receipt","paid_time":%d}}`, paidTime)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	result, err := provider.QueryOrder("openid", "order")
	if err != nil || result["state"] != "paid" || result["paidAt"] != paidTime*1000 {
		t.Fatalf("payment timestamp lost: %v %v", result, err)
	}
	paidTime = 0
	if _, err := provider.QueryOrder("openid", "order"); err == nil {
		t.Fatal("payment without a channel timestamp was accepted")
	}
}
