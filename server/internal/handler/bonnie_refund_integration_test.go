package handler

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/model"
)

func bonnieNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// TestBonnieLocalRefundWaitsForDebitAndRetries 验证本地退款不会越过原扣款先发，
// 扣款失败时退分等待；扣款成功后同一批消息按扣分→退分顺序完成，且重复入队只留一条。
func TestBonnieLocalRefundWaitsForDebitAndRetries(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const userID = "local-refund-user"
	const sub = "a1b2c333-1234-4123-8123-111122223333"
	subCopy := sub
	if err := gdb.Create(&model.User{ID: userID, Username: "refund-user", BonnieSub: &subCopy}).Error; err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	withTx := func(fn func(*sql.Tx) error) {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := fn(tx); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	withTx(func(tx *sql.Tx) error {
		return store.EnqueueBonniePoint(tx, userID, "charge:hold-1", "consume", -100, 0)
	})
	const refundRef = "refund:hold:hold-1:0:0:released"
	withTx(func(tx *sql.Tx) error {
		return store.EnqueueBonnieRefund(tx, userID, "charge:hold-1", refundRef, 40)
	})
	// 同一退款重复入队必须幂等。
	withTx(func(tx *sql.Tx) error {
		return store.EnqueueBonnieRefund(tx, userID, "charge:hold-1", refundRef, 40)
	})

	var debitOK atomic.Bool
	var debitCalls, refundCalls atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/refund"):
			refundCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"ledgerId":"refund-ledger","debitLedgerId":"debit-ledger","reference":%q,"points":40,"refundedPoints":40,"availableRestoredPoints":40,"expiredPoints":0,"offsetPoints":0}`, refundRef)
		case strings.HasSuffix(r.URL.Path, "/debits"):
			debitCalls.Add(1)
			if !debitOK.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer iam.Close()

	h := &BillingHandler{db: db, store: store, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	h.drainBonniePoints()
	if debitCalls.Load() != 1 || refundCalls.Load() != 0 {
		t.Fatalf("refund must wait for the debit: debit=%d refund=%d", debitCalls.Load(), refundCalls.Load())
	}
	for _, ref := range []string{"charge:hold-1", refundRef} {
		status, _, found, err := store.BonniePointRow(ref)
		if err != nil || !found || status != billing.BonniePointPending {
			t.Fatalf("%s status = %s found=%v err=%v", ref, status, found, err)
		}
	}

	debitOK.Store(true)
	if _, err := db.Exec("UPDATE bonnie_point_outbox SET next_at=? WHERE status='pending'", bonnieNow()); err != nil {
		t.Fatal(err)
	}
	h.drainBonniePoints()
	if debitCalls.Load() != 2 || refundCalls.Load() != 1 {
		t.Fatalf("expected debit then refund: debit=%d refund=%d", debitCalls.Load(), refundCalls.Load())
	}
	for _, ref := range []string{"charge:hold-1", refundRef} {
		status, _, found, err := store.BonniePointRow(ref)
		if err != nil || !found || status != billing.BonniePointDone {
			t.Fatalf("%s status = %s found=%v err=%v", ref, status, found, err)
		}
	}
	h.drainBonniePoints()
	if debitCalls.Load() != 2 || refundCalls.Load() != 1 {
		t.Fatalf("done rows must not be sent again: debit=%d refund=%d", debitCalls.Load(), refundCalls.Load())
	}
}

func TestBonnieLocalRefundSkipsWithoutDebit(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const userID = "refund-no-debit"
	const sub = "a1b2c333-1234-4123-8123-111122223334"
	subCopy := sub
	if err := gdb.Create(&model.User{ID: userID, Username: "refund-no-debit", DisplayName: "退款无扣款", BonnieSub: &subCopy}).Error; err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	const refundRef = "refund:hold:missing:0:0:released"
	if err := store.EnqueueBonnieRefund(tx, userID, "charge:missing", refundRef, 10); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	defer iam.Close()
	h := &BillingHandler{db: db, store: store, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	h.drainBonniePoints()
	_, _, found, err := store.BonniePointRow(refundRef)
	if err != nil || found || calls.Load() != 0 {
		t.Fatalf("missing debit must not enqueue a refund: found=%v calls=%d err=%v", found, calls.Load(), err)
	}
}

func TestBonnieLocalRefundSkipsWhenDebitDead(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const userID = "refund-dead-debit"
	const sub = "a1b2c333-1234-4123-8123-111122223338"
	subCopy := sub
	if err := gdb.Create(&model.User{ID: userID, Username: "refund-dead-debit", DisplayName: "扣款失败退款", BonnieSub: &subCopy}).Error; err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	const refundRef = "refund:hold:hold-dead:0:0:released"
	if err := store.EnqueueBonniePoint(tx, userID, "charge:hold-dead", "consume", -10, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueBonnieRefund(tx, userID, "charge:hold-dead", refundRef, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE bonnie_point_outbox SET status='dead' WHERE reference='charge:hold-dead'"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	defer iam.Close()
	h := &BillingHandler{db: db, store: store, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	h.drainBonniePoints()
	status, _, found, err := store.BonniePointRow(refundRef)
	if err != nil || !found || status != billing.BonniePointSkipped || calls.Load() != 0 {
		t.Fatalf("dead debit must skip refund: status=%s found=%v calls=%d err=%v", status, found, calls.Load(), err)
	}
}

func TestBonnieLocalRefundPartialRestorationNeedsReview(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const userID = "refund-partial"
	const sub = "a1b2c333-1234-4123-8123-111122223335"
	subCopy := sub
	if err := gdb.Create(&model.User{ID: userID, Username: "refund-partial", DisplayName: "退款部分恢复", BonnieSub: &subCopy}).Error; err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueBonniePoint(tx, userID, "charge:hold-2", "consume", -40, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueBonnieRefund(tx, userID, "charge:hold-2", "refund:hold:hold-2:0:0:released", 40); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE bonnie_point_outbox SET status='done',sent_at=? WHERE reference='charge:hold-2'", bonnieNow()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ledgerId":"refund-ledger","debitLedgerId":"debit-ledger","reference":"refund:hold:hold-2:0:0:released","points":40,"refundedPoints":40,"availableRestoredPoints":30,"expiredPoints":10,"offsetPoints":0}`)
	}))
	defer iam.Close()
	h := &BillingHandler{db: db, store: store, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	h.drainBonniePoints()
	status, _, found, err := store.BonniePointRow("refund:hold:hold-2:0:0:released")
	if err != nil || !found || status != billing.BonniePointReview {
		t.Fatalf("partial restoration must go to review: status=%s found=%v err=%v", status, found, err)
	}
}

func TestBonnieLocalRefundPermanentErrorIsDead(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const userID = "refund-dead"
	const sub = "a1b2c333-1234-4123-8123-111122223336"
	subCopy := sub
	if err := gdb.Create(&model.User{ID: userID, Username: "refund-dead", DisplayName: "退款异常", BonnieSub: &subCopy}).Error; err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	const refundRef = "refund:hold:hold-3:0:0:released"
	if err := store.EnqueueBonniePoint(tx, userID, "charge:hold-3", "consume", -20, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueBonnieRefund(tx, userID, "charge:hold-3", refundRef, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE bonnie_point_outbox SET status='done',sent_at=? WHERE reference='charge:hold-3'", bonnieNow()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"code":"DEBIT_REFUND_AMOUNT_EXCEEDED","message":"原扣款可退积分不足"}`)
	}))
	defer iam.Close()
	h := &BillingHandler{db: db, store: store, points: bonnie.NewPointsClient(iam.URL, "fixture", "secret")}
	h.drainBonniePoints()
	status, _, found, err := store.BonniePointRow(refundRef)
	if err != nil || !found || status != billing.BonniePointDead {
		t.Fatalf("permanent refund error must be dead: status=%s found=%v err=%v", status, found, err)
	}
}

// TestFinishItemEnqueuesBonnieRefund 验证本地直接扣费任务退款时，本地批次回退
// 和 Bonnie 退分消息在同一个事务里写入。
func TestFinishItemEnqueuesBonnieRefund(t *testing.T) {
	gdb, db := bonnieTestDatabase(t)
	const userID = "finish-item-user"
	const sub = "a1b2c333-1234-4123-8123-111122223337"
	subCopy := sub
	if err := gdb.Create(&model.User{ID: userID, Username: "finish-item", BonnieSub: &subCopy}).Error; err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := db.Exec(`INSERT INTO billing_lots(id,user_id,order_id,credits,spent,reserved,revoked,expires_at)
		VALUES('lot-1',?,'grant:test',100,100,0,0,?)`, userID, expires); err != nil {
		t.Fatal(err)
	}
	store := &billing.Store{DB: db}
	hold := map[string]any{
		"id": "hold-1", "user_id": userID, "job_id": "job-1",
	}
	item := map[string]any{
		"index": 0, "cycle": 0, "credits": 100, "label": "视频",
		"mode": "charge", "state": "reserved",
		"allocations": []any{map[string]any{"lot": "lot-1", "credits": 100}},
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueBonniePoint(tx, userID, "charge:hold-1", "consume", -100, 0); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := store.FinishItem(tx, hold, item, "settled", 40); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var spent int
	if err := db.QueryRow("SELECT spent FROM billing_lots WHERE id='lot-1'").Scan(&spent); err != nil || spent != 40 {
		t.Fatalf("lot spent = %d err=%v, want 40", spent, err)
	}
	var kind, debitRef string
	var delta int
	if err := db.QueryRow(`SELECT kind,delta,debit_reference FROM bonnie_point_outbox
		WHERE reference='refund:hold:hold-1:0:0:settled'`).Scan(&kind, &delta, &debitRef); err != nil {
		t.Fatal(err)
	}
	if kind != "refund" || delta != 60 || debitRef != "charge:hold-1" {
		t.Fatalf("unexpected refund outbox: kind=%s delta=%d debit=%s", kind, delta, debitRef)
	}
}
