package bonnie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPointsClientRefund(t *testing.T) {
	const (
		sub       = "a1b2c333-1234-4123-8123-111122223333"
		debitRef  = "charge:hold-1"
		refundRef = "refund:hold:hold-1:0:0:released"
	)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		wantPath := "/api/products/v1/wallet/users/" + sub + "/debits/" + debitRef + "/refund"
		if r.URL.Path != wantPath {
			t.Errorf("path = %s, want %s", r.URL.Path, wantPath)
		}
		if id, secret, ok := r.BasicAuth(); !ok || id != "client" || secret != "secret" {
			t.Errorf("basic auth = %q/%q/%v", id, secret, ok)
		}
		if key := r.Header.Get("Idempotency-Key"); key != refundRef+":refund" {
			t.Errorf("idempotency key = %q", key)
		}
		var body struct {
			Points    int    `json:"points"`
			Reference string `json:"reference"`
			Note      string `json:"note"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.Points != 40 || body.Reference != refundRef || body.Note != "千影本地退款" {
			t.Errorf("unexpected body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ledgerId":"refund-ledger","debitLedgerId":"debit-ledger","reference":%q,"points":40,"refundedPoints":40,"availableRestoredPoints":40,"expiredPoints":0,"offsetPoints":0}`, refundRef)
	}))
	defer server.Close()

	client := NewPointsClient(server.URL, "client", "secret")
	receipt, err := client.Refund(context.Background(), sub, debitRef, refundRef, 40, "千影本地退款")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || receipt.LedgerID != "refund-ledger" || receipt.DebitLedgerID != "debit-ledger" ||
		receipt.Points != 40 || receipt.AvailableRestoredPoints != 40 {
		t.Fatalf("unexpected receipt: %+v (calls=%d)", receipt, calls)
	}
}

func TestPointsClientRefundSurfacesBonnieError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"code":"DEBIT_REFUND_AMOUNT_EXCEEDED","message":"原扣款可退积分不足"}`)
	}))
	defer server.Close()

	client := NewPointsClient(server.URL, "client", "secret")
	_, err := client.Refund(context.Background(),
		"a1b2c333-1234-4123-8123-111122223333", "charge:hold-1", "refund:hold:hold-1:0:0:released", 40, "千影本地退款")
	var problem *APIError
	if !errors.As(err, &problem) {
		t.Fatalf("expected APIError, got %T %v", err, err)
	}
	if problem.Status != http.StatusConflict || problem.Code != "DEBIT_REFUND_AMOUNT_EXCEEDED" ||
		problem.Message != "原扣款可退积分不足" {
		t.Fatalf("unexpected problem: %+v", problem)
	}
}

func TestPointsClientRefundRejectsInvalidReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ledgerId":"","debitLedgerId":"debit","reference":"refund","points":40}`)
	}))
	defer server.Close()

	client := NewPointsClient(server.URL, "client", "secret")
	_, err := client.Refund(context.Background(),
		"a1b2c333-1234-4123-8123-111122223333", "charge:hold-1", "refund", 40, "千影本地退款")
	if err == nil {
		t.Fatal("expected invalid receipt to fail")
	}
}
