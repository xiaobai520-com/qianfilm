package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/model"
)

type paymentRecoveryProvider struct {
	billing.PaymentProvider
	query func(map[string]any) (map[string]any, error)
	close func() error
}

func (p paymentRecoveryProvider) Query(order map[string]any) (map[string]any, error) {
	return p.query(order)
}

func (p paymentRecoveryProvider) Close(map[string]any) error {
	return p.close()
}

func (p paymentRecoveryProvider) Checkout(map[string]any, string, string, string) (map[string]any, error) {
	return nil, apperr.WithStatus(http.StatusBadGateway, "payment gateway response lost")
}

func TestBillingRecoversOriginalOrderAfterUnconfirmedCheckoutOrClose(t *testing.T) {
	_, db := bonnieTestDatabase(t)
	user := &model.User{ID: "payment-test-user"}
	var queryState string
	var closeCalls int
	provider := paymentRecoveryProvider{
		query: func(order map[string]any) (map[string]any, error) {
			switch queryState {
			case "unavailable":
				return nil, apperr.WithStatus(http.StatusBadGateway, "payment query unavailable")
			case "paid":
				return map[string]any{"orderId": order["id"], "channel": "wechat", "eventId": "confirmed-query",
					"transactionId": "confirmed-payment", "currency": "CNY", "amountFen": 1, "state": "paid"}, nil
			default:
				return map[string]any{"state": "pending"}, nil
			}
		},
		close: func() error {
			closeCalls++
			queryState = "paid"
			return apperr.WithStatus(http.StatusBadGateway, "close result unavailable")
		},
	}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, enabled: true,
		providers: map[string]billing.PaymentProvider{"wechat": provider}}
	h.pricing.Store(&pricingSettings{data: map[string]any{"rules": []any{map[string]any{}}}})
	app := gin.New()
	app.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", user) })
	app.POST("/orders/:oid/checkout", h.Checkout)
	app.POST("/orders/:oid/close", h.CloseOrder)
	app.POST("/orders/:oid/query", h.QueryOrder)

	const orderID = "original-order"
	// The existing snapshot prevents creating a fresh top-up when retrying checkout.
	if _, err := db.Exec(`INSERT INTO billing_orders(id,user_id,request_key,channel,status,total_fen,data,created_at,expires_at)
		VALUES (?,?,'request','wechat','pending',1,?,?,?)`, orderID, user.ID,
		`{"product":{"kind":"membership","credits":5},"bonnieCreditStatus":"fixture"}`,
		time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Minute).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	call := func(action string, wantStatus int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/orders/"+orderID+"/"+action, strings.NewReader(`{"mode":"native"}`))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		if out.Code != wantStatus {
			t.Fatalf("%s HTTP %d: %s", action, out.Code, out.Body)
		}
		var row map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	call("checkout", http.StatusBadGateway)
	var attempt bool
	if err := db.QueryRow(`SELECT JSON_EXTRACT(data,'$.checkoutAttempted') = TRUE FROM billing_orders WHERE id=?`, orderID).Scan(&attempt); err != nil || !attempt {
		t.Fatalf("checkout attempt was lost: %v", err)
	}
	queryState = "unavailable"
	call("close", http.StatusBadGateway)
	if closeCalls != 0 {
		t.Fatal("close was attempted without a verified payment query")
	}
	queryState = "pending"
	if order := call("close", http.StatusOK); order["id"] != orderID || order["status"] != "paid" || closeCalls != 1 {
		t.Fatalf("the payment that raced with close was not reconciled: %v", order)
	}
	if order := call("query", http.StatusOK); order["status"] != "paid" {
		t.Fatalf("expected amount recorded as paid: %v", order)
	}
	var events int
	if err := db.QueryRow(`SELECT COUNT(*) FROM billing_events WHERE order_id=?`, orderID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("original payment was not recorded exactly once: count=%d err=%v", events, err)
	}
}
