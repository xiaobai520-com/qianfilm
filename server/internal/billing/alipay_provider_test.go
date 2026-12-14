package billing

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type alipayTestTransport func(*http.Request) (*http.Response, error)

func (transport alipayTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestAlipayQueryRequiresSignedJSON(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &alipayProvider{appID: "app", sellerID: "merchant", privKey: key, pubKey: &key.PublicKey}
	const paid = `{ "trade_status": "TRADE_SUCCESS", "total_amount": "0.01", "code": "10000", "out_trade_no": "test-order", "trade_no": "test-transaction", "send_pay_date": "2026-12-07 16:44:24" }`
	for _, fixture := range []struct {
		name, payload, signature string
		wantState                string
		wantNotFound             bool
	}{
		{name: "paid", payload: paid, wantState: "paid"},
		{name: "no trade", payload: `{"code":"40004","sub_code":"ACQ.TRADE_NOT_EXIST"}`, wantState: "pending", wantNotFound: true},
		{name: "gateway failure", payload: `{"code":"20000"}`},
		{name: "unverified response", payload: paid, signature: p.rsa2Sign(`{"code":"40004"}`)},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			signature := strOr(fixture.signature, p.rsa2Sign(fixture.payload))
			p.client = &http.Client{Transport: alipayTestTransport(func(r *http.Request) (*http.Response, error) {
				if err := r.ParseForm(); err != nil || r.Form.Get("method") != "alipay.trade.query" {
					t.Errorf("unexpected Alipay query: %v", err)
				}
				body := fmt.Sprintf(`{"alipay_trade_query_response":%s,"sign":%q}`, fixture.payload, signature)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			result, err := p.Query(map[string]any{"id": "test-order"})
			if fixture.wantState == "" {
				if err == nil {
					t.Fatalf("unverified payment result: %v", result)
				}
				return
			}
			if err != nil || result["state"] != fixture.wantState || (result["notFound"] == true) != fixture.wantNotFound {
				t.Fatalf("query = %v, %v", result, err)
			}
			if fixture.wantState == "paid" && (result["amountFen"] != 1 || result["paidAt"] != time.Date(2026, 12, 7, 8, 44, 24, 0, time.UTC).UnixMilli()) {
				t.Fatalf("incorrect payment evidence: %v", result)
			}
		})
	}
}

func TestAlipayCheckoutUsesRegisteredCallbackParameters(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &alipayProvider{base: "https://example.test", privKey: key, pubKey: &key.PublicKey}
	deadline := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	bonnieDeadline := deadline.Add(-time.Minute)
	order := map[string]any{
		"id": "test-order", "total_fen": 1, "expires_at": deadline.Format(time.RFC3339),
		"data": map[string]any{"product": map[string]any{"name": "Fixture"}, "bonniePaymentExpiresAt": bonnieDeadline.UnixMilli()},
	}
	result, err := p.Checkout(order, "wap", "", "")
	if err != nil {
		t.Fatal(err)
	}
	checkout, err := url.Parse(strOf(result["url"]))
	if err != nil {
		t.Fatal(err)
	}
	params := checkout.Query()
	wantReturn := p.base + AlipayReturnPath() + "?orderId=test-order"
	if params.Get("notify_url") != p.base+NotifyPath("alipay") || params.Get("return_url") != wantReturn {
		t.Fatalf("incorrect Alipay callbacks: %v", params)
	}
	var biz map[string]any
	if err := json.Unmarshal([]byte(params.Get("biz_content")), &biz); err != nil {
		t.Fatal(err)
	}
	if biz["quit_url"] != wantReturn || biz["time_expire"] != bonnieDeadline.In(alipayTimezone).Format(alipayTimeLayout) {
		t.Fatalf("wrong checkout window or cancellation return: %v", biz)
	}
	p.client = &http.Client{Transport: alipayTestTransport(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Form.Get("method") != "alipay.trade.precreate" || r.Form.Get("notify_url") != p.base+NotifyPath("alipay") {
			t.Fatalf("native checkout missing callback: %v", r.Form)
		}
		signed := make(map[string]string, len(r.Form))
		for name := range r.Form {
			if name != "sign" {
				signed[name] = r.Form.Get(name)
			}
		}
		if !p.verifyRSA2([]byte(p.signParams(signed)), r.Form.Get("sign")) {
			t.Fatal("native checkout callback is not signed")
		}
		const payload = `{"code":"10000","out_trade_no":"test-order","qr_code":"https://example.test/pay"}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
			fmt.Sprintf(`{"alipay_trade_precreate_response":%s,"sign":%q}`, payload, p.rsa2Sign(payload))))}, nil
	})}
	native, err := p.Checkout(order, "native", "", "")
	if err != nil || native["type"] != "qr" || !strings.HasPrefix(strOf(native["qr"]), "data:image/png;") {
		t.Fatalf("native checkout did not return a QR code: %v", err)
	}
}
