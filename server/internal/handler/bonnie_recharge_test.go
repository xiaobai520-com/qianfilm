package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

type rechargeTestProvider struct {
	billing.PaymentProvider
	onCheckout func(order map[string]any, mode string) (map[string]any, error)
	onRefund   func(order, refund map[string]any) (map[string]any, error)
}

func (rechargeTestProvider) Channel() string { return "wechat" }
func (rechargeTestProvider) Modes() []string { return []string{"native"} }
func (rechargeTestProvider) Sandbox() bool   { return false }

func (p rechargeTestProvider) Checkout(order map[string]any, mode, _, _ string) (map[string]any, error) {
	return p.onCheckout(order, mode)
}

func (p rechargeTestProvider) Refund(order, refund map[string]any) (map[string]any, error) {
	return p.onRefund(order, refund)
}

func TestBonnieRechargeLifecycle(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const sub = "a1b2c333-1234-4123-8123-111122223333"
	const merchant = "merchant-fixture"
	subject := sub
	user := model.User{ID: "shared-recharge-user", Username: "shared-recharge", BonnieSub: &subject, BonnieWallet: true}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO billing_commerce_policy (slot,data,revision) VALUES(1,?,1)`,
		`{"creditUnitFen":1,"customMinCredits":1,"customMaxCredits":10000}`); err != nil {
		t.Fatal(err)
	}

	var packageAllowed, reservationAllowed, reserved, settled atomic.Bool
	var credits, cashRefunds, quoteCalls, bindCalls, packageChecks atomic.Int32
	var firstCredit atomic.Value
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, secret, ok := r.BasicAuth(); !ok || id != "fixture" || secret != "secret" {
			t.Error("missing application credentials")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		const prefix = "/api/products/v1/wallet/users/" + sub + "/external-recharge/"
		path, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok || r.Method != http.MethodPost {
			t.Errorf("unexpected Bonnie request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if path == "quote" {
			quoteCalls.Add(1)
			if payload["protocolVersion"] != float64(2) || payload["mode"] != "usage" || payload["packageCode"] != nil ||
				payload["merchantId"] != merchant || payload["amountCents"] != float64(100) || payload["collector"] != "qianfilm" {
				t.Errorf("usage quote did not use configured merchant and price: %+v", payload)
			}
			if key := r.Header.Get("Idempotency-Key"); !strings.HasPrefix(key, "recharge-quote:") {
				t.Errorf("quote idempotency key = %q", key)
			}
			if !packageAllowed.Load() {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"code":"COLLECTION_NOT_ALLOWED"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"quote": map[string]any{
				"quoteId": "usage-quote", "revision": "r1", "collector": "qianfilm", "channel": "wechat",
				"merchantId": merchant, "packageVersion": "usage", "currency": "CNY",
				"amountCents": 100, "principalCredits": 0, "giftCredits": 100, "giftValiditySeconds": 0,
				"expiresAt": time.Now().Add(5 * time.Minute).UnixMilli(),
			}})
			return
		}
		if path == "package-check" {
			packageChecks.Add(1)
			w.WriteHeader(http.StatusGone)
			return
		}
		parts := strings.Split(path, "/")
		orderID := parts[1]
		switch parts[len(parts)-1] {
		case "bind":
			bindCalls.Add(1)
			if payload["quoteId"] != "usage-quote" {
				t.Errorf("bad bind request: %+v", payload)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if key := r.Header.Get("Idempotency-Key"); key != "recharge-bind:"+orderID+":usage-quote" {
				t.Errorf("bind idempotency key = %q", key)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"binding": map[string]any{
				"quoteId": "usage-quote", "orderNo": orderID, "paymentExpiresAt": time.Now().Add(10 * time.Minute).UnixMilli(),
			}})
		case "credit":
			if r.Header.Get("Idempotency-Key") != "recharge:"+orderID || payload["paymentId"] != "confirmed-payment" ||
				payload["quoteId"] != "usage-quote" || payload["packageVersion"] != "usage" ||
				payload["principalCredits"] != float64(0) || payload["giftCredits"] != float64(100) {
				t.Errorf("unexpected credit request: %+v", payload)
			}
			encoded, _ := json.Marshal(payload)
			if credits.Add(1) == 1 {
				firstCredit.Store(string(encoded))
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if firstCredit.Load() != string(encoded) {
				t.Error("retry changed payment evidence")
			}
			payload["orderNo"], payload["orderKind"], payload["status"] = orderID, "external", "credited"
			payload["creditedPrincipal"], payload["creditedGift"], payload["ledgerIds"] = 0, 100, []string{"credit-ledger"}
			_ = json.NewEncoder(w).Encode(map[string]any{"order": payload})
		case "reserve", "settle":
			action := parts[len(parts)-1]
			refundID := strOfMap(payload["refundNo"])
			if r.Header.Get("Idempotency-Key") != "recharge-refund:"+refundID+":"+action || payload["amountCents"] != float64(40) {
				t.Errorf("unexpected refund request: %+v", payload)
			}
			if action == "reserve" {
				if !reservationAllowed.Load() {
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"code":"ORIGINAL_ORDER_POINTS_INSUFFICIENT"}`)
					return
				}
				reserved.Store(true)
				payload["status"] = "reserved"
			} else {
				if cashRefunds.Load() != 1 || payload["channelRefundId"] != "confirmed-provider-refund" || intValMap(payload["confirmedAt"]) <= 0 {
					t.Error("Bonnie settlement did not follow confirmed cash refund")
				}
				settled.Store(true)
				payload["status"] = "settled"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"order": map[string]any{"orderNo": orderID}, "refund": payload})
		default:
			t.Errorf("unexpected Bonnie operation %s", path)
			http.NotFound(w, r)
		}
	}))
	defer iam.Close()
	provider := rechargeTestProvider{
		onCheckout: func(_ map[string]any, mode string) (map[string]any, error) {
			return map[string]any{"type": mode}, nil
		},
		onRefund: func(order, refund map[string]any) (map[string]any, error) {
			if !reserved.Load() {
				t.Error("cash refund ran before Bonnie reserved the original credits")
			}
			cashRefunds.Add(1)
			return map[string]any{"refundId": refund["id"], "orderId": order["id"], "amountFen": 40,
				"currency": "CNY", "state": "completed", "channelRefundId": "confirmed-provider-refund"}, nil
		}}
	h := &BillingHandler{db: db, store: &billing.Store{DB: db}, enabled: true,
		providers: map[string]billing.PaymentProvider{"wechat": provider},
		points:    bonnie.NewPointsClient(iam.URL, "fixture", "secret"),
		env: func(name string) string {
			if name == "WECHAT_MCH_ID" {
				return merchant
			}
			return ""
		}}
	h.pricing.Store(&pricingSettings{data: map[string]any{"rules": []any{map[string]any{}}}})
	router := gin.New()
	router.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", &user) })
	router.POST("/orders", h.CreateOrder)
	router.POST("/orders/:oid/checkout", h.Checkout)
	createOrder := func(wantHTTP int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewBufferString(`{"channel":"wechat","key":"order-fixture","productId":"custom","credits":100}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != wantHTTP {
			t.Fatalf("order HTTP %d: %s", w.Code, w.Body)
		}
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload
	}
	createOrder(http.StatusConflict)
	var orderCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM billing_orders").Scan(&orderCount); err != nil || orderCount != 0 {
		t.Fatalf("failed preflight left a payable order: count=%d err=%v", orderCount, err)
	}
	packageAllowed.Store(true)
	orderID := strOfMap(createOrder(http.StatusCreated)["id"])
	if orderID == "" || strOfMap(createOrder(http.StatusCreated)["id"]) != orderID {
		t.Fatal("create order did not reuse the original request key")
	}
	if quoteCalls.Load() != 2 || packageChecks.Load() != 0 {
		t.Fatalf("custom purchase did not use v2 usage quotes only: quotes=%d legacy=%d", quoteCalls.Load(), packageChecks.Load())
	}
	checkoutResponse := httptest.NewRecorder()
	checkoutRequest := httptest.NewRequest(http.MethodPost, "/orders/"+orderID+"/checkout", strings.NewReader(`{"mode":"native"}`))
	checkoutRequest.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(checkoutResponse, checkoutRequest)
	if checkoutResponse.Code != http.StatusOK || bindCalls.Load() != 1 {
		t.Fatalf("v2 checkout HTTP %d binds=%d: %s", checkoutResponse.Code, bindCalls.Load(), checkoutResponse.Body)
	}
	transact := func(fn func(*sql.Tx) error) {
		t.Helper()
		if err := h.Transaction(fn); err != nil {
			t.Fatal(err)
		}
	}
	payment := map[string]any{"orderId": orderID, "channel": "wechat", "merchantId": merchant, "currency": "CNY", "state": "paid", "amountFen": 100,
		"eventId": "signed-callback", "transactionId": "confirmed-payment", "paidAt": time.Now().UnixMilli()}
	payment["merchantId"] = "different-merchant"
	if err := h.Transaction(func(tx *sql.Tx) error { _, err := h.store.Received(tx, payment); return err }); err == nil {
		t.Fatal("payment from another merchant was accepted")
	}
	payment["merchantId"] = merchant
	for _, eventID := range []string{"signed-callback", "signed-callback", "channel-query"} {
		payment["eventId"] = eventID
		transact(func(tx *sql.Tx) error { _, err := h.store.Received(tx, payment); return err })
	}
	if due := h.store.DueBonniePoints(50); len(due) != 1 || due[0].Delta != 100 || due[0].Kind != "recharge" {
		t.Fatalf("signed payment did not leave exactly one recharge message: %+v", due)
	}
	advance := func() {
		t.Helper()
		if _, err := db.Exec("UPDATE bonnie_point_outbox SET next_at=? WHERE status='pending'", bonnieNow()); err != nil {
			t.Fatal(err)
		}
		h.drainBonniePoints()
	}
	h.drainBonniePoints()
	advance()
	h.drainBonniePoints()
	if credits.Load() != 2 {
		t.Fatalf("expected one credit retry, got %d calls", credits.Load())
	}
	var lotCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM billing_lots WHERE order_id=?", orderID).Scan(&lotCount); err != nil || lotCount != 0 {
		t.Fatalf("Bonnie wallet recharge also credited a local lot: lots=%d err=%v", lotCount, err)
	}
	approve := func(key string) string {
		t.Helper()
		var refundID string
		transact(func(tx *sql.Tx) error {
			request, err := h.store.RequestRefund(tx, user.ID, orderID, map[string]any{"key": key, "amountFen": 40, "reason": "fixture"})
			if err != nil {
				return err
			}
			refundID = strOfMap(request["id"])
			_, err = h.store.ApproveRefund(tx, "admin", refundID, "fixture")
			return err
		})
		return refundID
	}
	approve("insufficient-refund")
	advance()
	if cashRefunds.Load() != 0 {
		t.Fatal("cash was sent after Bonnie rejected the reservation")
	}
	reservationAllowed.Store(true)
	refundID := approve("successful-refund")
	advance()
	advance()
	h.drainBonniePoints()
	if cashRefunds.Load() != 1 || !settled.Load() {
		t.Fatalf("cash refund did not complete once: cash=%d settled=%v", cashRefunds.Load(), settled.Load())
	}
	if status, _, _, err := h.store.BonniePointRow("recharge-refund:" + refundID); err != nil || status != billing.BonniePointDone {
		t.Fatalf("refund compensation is not done: %s %v", status, err)
	}
}

func TestRetiredLegacyBonnieOrderCannotReachCashier(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const sub = "a1b2c333-1234-4123-8123-111122223333"
	const merchant = "merchant-fixture"
	subject := sub
	user := model.User{ID: "legacy-recharge-user", Username: "legacy-recharge", BonnieSub: &subject, BonnieWallet: true}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer iam.Close()
	points := bonnie.NewPointsClient(iam.URL, "fixture", "secret")
	h := &BillingHandler{
		db: db, store: &billing.Store{DB: db}, enabled: true,
		providers: map[string]billing.PaymentProvider{"wechat": rechargeTestProvider{
			onCheckout: func(map[string]any, string) (map[string]any, error) {
				t.Error("retired legacy order reached the payment channel")
				return nil, nil
			},
		}},
		points: points,
		env: func(name string) string {
			if name == "WECHAT_MCH_ID" {
				return merchant
			}
			return ""
		},
	}
	h.pricing.Store(&pricingSettings{data: map[string]any{"rules": []any{map[string]any{}}}})
	router := gin.New()
	router.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", &user) })
	router.POST("/orders/:oid/checkout", h.Checkout)

	const orderID = "legacy-recharge-order"
	if _, err := db.Exec(`INSERT INTO billing_orders(id,user_id,request_key,channel,status,total_fen,data,created_at,expires_at)
		VALUES (?,?,'legacy-request','wechat','pending',1,?,?,?)`, orderID, user.ID,
		`{"productId":"reference_monthly_1","product":{"kind":"credits","credits":4900,"amountFen":1},"bonnieCreditStatus":"awaiting_payment"}`,
		time.Now().UTC().Format(time.RFC3339), time.Now().Add(time.Minute).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bonnie_recharges(order_id,bonnie_sub,application,terms,shared_wallet) VALUES(?,?,?,?,1)`,
		orderID, sub, points.RechargeApplication(),
		`{"collector":"qianfilm","channel":"wechat","merchantId":"merchant-fixture","packageVersion":"reference_monthly_1","amountCents":1,"currency":"CNY","principalCredits":1,"giftCredits":4900,"giftValiditySeconds":0}`); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/orders/"+orderID+"/checkout", strings.NewReader(`{"mode":"native"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "BONNIE_RECHARGE_LEGACY_RETIRED") {
		t.Fatalf("retired legacy order HTTP %d: %s", response.Code, response.Body)
	}
	if calls.Load() != 0 {
		t.Fatalf("retired legacy order contacted Bonnie %d times", calls.Load())
	}
}

func TestBonnieMembershipStorefrontAndOrder(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const monthly, annual = "reference_monthly_1", "reference_annual_1"
	const merchant = "wechat-fixture"
	sub := "a1b2c333-1234-4123-8123-111122223333"
	walletPath := "/api/products/v1/wallet/users/" + sub
	user := model.User{ID: "shared-membership-user", Username: "shared-member", BonnieSub: &sub, BonnieWallet: true}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	for _, product := range billing.ReferenceCatalog() {
		id := strOfMap(product["id"])
		switch id {
		case monthly, annual:
		case "reference_monthly_2":
			product["showOnWeb"] = false
		case "reference_annual_2":
			product["published"] = false
		default:
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SaveProduct(tx, "admin", product); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if id == monthly {
			if _, err := store.SetProductPricing(tx, "admin", id, 1, 8900, 4900, nil, nil); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	var postedCredits, quoteCalls, packageChecks atomic.Int32
	var monthlyBoundQuote atomic.Value
	var bindCalls atomic.Int32
	var paymentDeadline atomic.Int64
	var unavailable atomic.Bool
	paymentDeadline.Store(time.Now().Add(10 * time.Minute).UnixMilli())
	channelPaidAt := time.Now().Add(-time.Minute).UnixMilli()
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case walletPath + "/balance":
			fmt.Fprint(w, `{"balance":{"totalPoints":100}}`)
		case walletPath + "/external-recharge/package-check":
			packageChecks.Add(1)
			w.WriteHeader(http.StatusGone)
		case walletPath + "/external-recharge/quote":
			var req bonnie.RechargeQuoteRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.ProtocolVersion != 2 || req.Mode != "package" || req.Collector != "qianfilm" ||
				req.Channel != "wechat" || req.MerchantID != merchant {
				t.Errorf("unexpected quote request: %+v", req)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if key := r.Header.Get("Idempotency-Key"); !strings.HasPrefix(key, "recharge-quote:") {
				t.Errorf("quote missing idempotency key: %q", key)
			}
			if unavailable.Load() {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"code":"PACKAGE_NOT_AVAILABLE"}`)
				return
			}
			quoteCalls.Add(1)
			quote := map[string]any{
				"quoteId": "quote-" + req.PackageCode, "revision": "r1",
				"collector": req.Collector, "channel": req.Channel, "merchantId": req.MerchantID,
				"packageCode": req.PackageCode, "packageVersion": req.PackageCode + "@2", "currency": "CNY",
				"expiresAt": time.Now().Add(5 * time.Minute).UnixMilli(),
			}
			switch req.PackageCode {
			case monthly:
				quote["amountCents"], quote["principalCredits"], quote["giftCredits"], quote["giftValiditySeconds"] = 1, 0, 4900, 30*86400
			case annual:
				quote["amountCents"], quote["principalCredits"], quote["giftCredits"], quote["giftValiditySeconds"] = 75900, 0, 86400, 365*86400
			default:
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"code":"PACKAGE_NOT_AVAILABLE"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"quote": quote})
		default:
			rest, ok := strings.CutPrefix(r.URL.Path, walletPath+"/external-recharge/orders/")
			if !ok {
				t.Errorf("unexpected Bonnie request %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			parts := strings.Split(rest, "/")
			orderID := parts[0]
			switch parts[len(parts)-1] {
			case "bind":
				var input struct {
					QuoteID string `json:"quoteId"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.QuoteID == "" {
					t.Errorf("bad bind request: %v %+v", err, input)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if key := r.Header.Get("Idempotency-Key"); key != "recharge-bind:"+orderID+":"+input.QuoteID {
					t.Errorf("bind idempotency key = %q", key)
				}
				bindCalls.Add(1)
				if input.QuoteID == "quote-"+monthly {
					monthlyBoundQuote.Store(input.QuoteID)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"order": map[string]any{"orderNo": orderID, "status": "bound", "quoteId": input.QuoteID},
					"quote": map[string]any{"quoteId": input.QuoteID}, "paymentExpiresAt": paymentDeadline.Load(),
				})
			case "credit":
				var payment bonnie.RechargePayment
				if err := json.NewDecoder(r.Body).Decode(&payment); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				packageCode, wantAmount, wantGift, wantValidity := monthly, 1, 4900, int64(30*86400)
				if payment.AmountCents == 75900 {
					packageCode, wantAmount, wantGift, wantValidity = annual, 75900, 86400, 365*86400
				}
				if payment.QuoteID != "quote-"+packageCode || payment.PackageVersion != packageCode+"@2" ||
					payment.AmountCents != wantAmount || payment.PrincipalCredits != 0 || payment.GiftCredits != wantGift ||
					payment.PaymentID != "confirmed-payment" || payment.PaidAt != channelPaidAt ||
					payment.GiftExpiresAt == nil || *payment.GiftExpiresAt != channelPaidAt+wantValidity*1000 ||
					r.Header.Get("Idempotency-Key") != "recharge:"+orderID {
					t.Errorf("wrong v2 credit receipt: %+v", payment)
				}
				postedCredits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"order": map[string]any{
					"orderNo": orderID, "orderKind": "external", "status": "credited",
					"quoteId": payment.QuoteID, "collector": payment.Collector, "channel": payment.Channel,
					"merchantId": payment.MerchantID, "packageVersion": payment.PackageVersion,
					"amountCents": payment.AmountCents, "currency": payment.Currency,
					"paymentId": payment.PaymentID, "paidAt": payment.PaidAt,
					"principalCredits": payment.PrincipalCredits, "giftCredits": payment.GiftCredits,
					"creditedPrincipal": 0, "creditedGift": wantGift, "ledgerIds": []string{"gift-ledger"},
				}})
			default:
				t.Errorf("unexpected Bonnie request %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}
	}))
	defer iam.Close()

	var providerAmount int64
	wechat := rechargeTestProvider{onCheckout: func(order map[string]any, mode string) (map[string]any, error) {
		providerAmount = intValMap(order["total_fen"])
		return map[string]any{"type": mode}, nil
	}}
	h := &BillingHandler{
		db: db, store: store, enabled: true, rt: provider.NewRuntime(&provider.Config{Mode: "live"}),
		providers: map[string]billing.PaymentProvider{"wechat": wechat},
		points:    bonnie.NewPointsClient(iam.URL, "fixture", "secret"),
		env: func(name string) string {
			if name == "WECHAT_MCH_ID" {
				return merchant
			}
			return ""
		},
	}
	h.pricing.Store(&pricingSettings{data: map[string]any{"rules": []any{map[string]any{}}}})
	router := gin.New()
	router.Use(apperr.Recovery(), func(c *gin.Context) { c.Set("user", &user) })
	router.GET("/billing", h.Overview)
	router.POST("/orders", h.CreateOrder)
	router.POST("/orders/:oid/checkout", h.Checkout)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/billing", nil))
	var overview struct {
		WalletSource string                `json:"walletSource"`
		Products     []struct{ ID string } `json:"products"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil || w.Code != http.StatusOK || overview.WalletSource != "bonnie" {
		t.Fatalf("shared wallet overview HTTP %d: %s (%v)", w.Code, w.Body, err)
	}
	visible := map[string]bool{}
	for _, product := range overview.Products {
		visible[product.ID] = true
	}
	if len(visible) != 2 || !visible[monthly] || !visible[annual] {
		t.Fatalf("shop did not respect publication and web visibility: %v", visible)
	}

	createOrder := func(id, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(fmt.Sprintf(`{"productId":%q,"channel":"wechat","key":%q}`, id, key)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	w = createOrder(monthly, monthly)
	if w.Code != http.StatusCreated {
		t.Fatalf("monthly v2 order HTTP %d: %s", w.Code, w.Body)
	}
	var monthlyOrder map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &monthlyOrder); err != nil {
		t.Fatal(err)
	}
	monthlyID := strOfMap(monthlyOrder["id"])
	if monthlyID == "" || quoteCalls.Load() == 0 {
		t.Fatalf("monthly order did not get a v2 quote: id=%q quotes=%d", monthlyID, quoteCalls.Load())
	}
	if got := strOfMap(monthlyOrder["paymentExpiresAt"]); got != time.UnixMilli(paymentDeadline.Load()).UTC().Format("2006-01-02T15:04:05.000Z") {
		t.Fatalf("new order reports %s instead of Bonnie's deadline", got)
	}
	w = createOrder(monthly, monthly)
	var repeated map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &repeated)
	if w.Code != http.StatusCreated || strOfMap(repeated["id"]) != monthlyID {
		t.Fatalf("monthly retry did not reuse order: HTTP %d %s", w.Code, w.Body)
	}
	w = createOrder(annual, annual)
	if w.Code != http.StatusCreated {
		t.Fatalf("annual v2 order HTTP %d: %s", w.Code, w.Body)
	}
	if packageChecks.Load() != 0 {
		t.Fatalf("fixed packages used the retired package-check API %d times", packageChecks.Load())
	}

	w = httptest.NewRecorder()
	checkout := httptest.NewRequest(http.MethodPost, "/orders/"+monthlyID+"/checkout", strings.NewReader(`{"mode":"native"}`))
	checkout.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, checkout)
	if w.Code != http.StatusOK || providerAmount != 1 {
		t.Fatalf("monthly v2 checkout HTTP %d amount=%d: %s", w.Code, providerAmount, w.Body)
	}
	if quote, _ := monthlyBoundQuote.Load().(string); quote != "quote-"+monthly || bindCalls.Load() != 2 {
		t.Fatalf("checkout changed a bound quote %q (binds=%d)", quote, bindCalls.Load())
	}

	payment := map[string]any{
		"orderId": monthlyID, "channel": "wechat", "merchantId": merchant,
		"currency": "CNY", "state": "paid", "amountFen": 1, "paidAt": channelPaidAt,
		"eventId": "v2-signed-callback", "transactionId": "confirmed-payment",
	}
	if err := h.Transaction(func(tx *sql.Tx) error {
		_, err := h.store.Received(tx, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	advance := func() {
		t.Helper()
		if _, err := db.Exec("UPDATE bonnie_point_outbox SET next_at=? WHERE status='pending'", bonnieNow()); err != nil {
			t.Fatal(err)
		}
		h.drainBonniePoints()
	}
	h.drainBonniePoints()
	advance()
	if postedCredits.Load() != 1 {
		t.Fatalf("v2 credit was not posted exactly once: %d", postedCredits.Load())
	}
	var orderData map[string]any
	if err := h.Transaction(func(tx *sql.Tx) error {
		o, err := h.store.Order(tx, monthlyID, user.ID)
		if err != nil {
			return err
		}
		orderData, _ = o["data"].(map[string]any)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if strOfMap(orderData["bonnieCreditStatus"]) != "credited" || intValMap(orderData["expectedCredits"]) != 4900 ||
		intValMap(orderData["bonnieGiftCredits"]) != 4900 {
		t.Fatalf("v2 order did not record the credited gift: %+v", orderData)
	}
	var lots int
	if err := db.QueryRow("SELECT COUNT(*) FROM billing_lots WHERE order_id=?", monthlyID).Scan(&lots); err != nil || lots != 0 {
		t.Fatalf("v2 shared-wallet recharge also credited a local lot: lots=%d err=%v", lots, err)
	}

	unavailable.Store(true)
	w = createOrder(monthly, "monthly-unavailable")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "PACKAGE_NOT_AVAILABLE") {
		t.Fatalf("unpublished package was not rejected: HTTP %d %s", w.Code, w.Body)
	}
	var rejected int
	if err := db.QueryRow("SELECT COUNT(*) FROM billing_orders WHERE user_id=? AND request_key=?", user.ID, "monthly-unavailable").Scan(&rejected); err != nil || rejected != 0 {
		t.Fatalf("unpublished package left %d payable orders: %v", rejected, err)
	}
	unavailable.Store(false)

	paymentDeadline.Store(time.Now().Add(-time.Minute).UnixMilli())
	w = createOrder(annual, "annual-expired")
	var expired map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &expired)
	if w.Code != http.StatusCreated || strOfMap(expired["id"]) == "" {
		t.Fatalf("expired-window fixture order HTTP %d: %s", w.Code, w.Body)
	}
	before := providerAmount
	w = httptest.NewRecorder()
	checkout = httptest.NewRequest(http.MethodPost, "/orders/"+strOfMap(expired["id"])+"/checkout", strings.NewReader(`{"mode":"native"}`))
	checkout.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, checkout)
	if w.Code != http.StatusConflict || providerAmount != before || !strings.Contains(w.Body.String(), "支付窗口已过期") {
		t.Fatalf("expired Bonnie payment window HTTP %d amount=%d: %s", w.Code, providerAmount, w.Body)
	}
	if bindCalls.Load() != 3 {
		t.Fatalf("expired order was bound again: %d bind calls", bindCalls.Load())
	}
	paymentDeadline.Store(time.Now().Add(10 * time.Minute).UnixMilli())
}
