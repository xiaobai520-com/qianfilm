package billing

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/bonnie"
)

type BonnieRecharge struct {
	Subject      string
	Application  string
	Terms        bonnie.RechargeTerms
	SharedWallet bool
}

func (s *Store) SaveBonnieRecharge(tx *sql.Tx, orderID string, recharge BonnieRecharge) error {
	terms, err := json.Marshal(recharge.Terms)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO bonnie_recharges (order_id,bonnie_sub,application,terms,shared_wallet) VALUES (?,?,?,?,?)`,
		orderID, recharge.Subject, recharge.Application, string(terms), recharge.SharedWallet)
	return err
}

func (s *Store) BonnieRecharge(tx *sql.Tx, orderID string) (*BonnieRecharge, error) {
	var result BonnieRecharge
	var terms string
	err := tx.QueryRow(`SELECT bonnie_sub,application,terms,shared_wallet FROM bonnie_recharges WHERE order_id=?`, orderID).
		Scan(&result.Subject, &result.Application, &terms, &result.SharedWallet)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(terms), &result.Terms); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *Store) SetOrderData(tx *sql.Tx, orderID string, data map[string]any) error {
	_, err := tx.Exec("UPDATE billing_orders SET data=? WHERE id=?", marshalData(data), orderID)
	return err
}

func (r BonnieRecharge) Payment(order map[string]any) (bonnie.RechargePayment, error) {
	paid, err := time.Parse(time.RFC3339Nano, strOf(order["paid_at"]))
	paymentID := strOf(order["provider_tx"])
	if err != nil || paymentID == "" || intVal(order["total_fen"]) != r.Terms.AmountCents {
		return bonnie.RechargePayment{}, errors.New("已支付订单缺少有效的支付凭证")
	}
	paidAt := paid.UnixMilli()
	if channelPaidAt := intVal(dataOf(order["data"])["channelPaidAt"]); channelPaidAt > 0 {
		paidAt = int64(channelPaidAt)
	}
	var expiry *int64
	if r.Terms.GiftCredits > 0 && r.Terms.GiftValiditySeconds > 0 {
		ms := paidAt + r.Terms.GiftValiditySeconds*1000
		expiry = &ms
	}
	return bonnie.RechargePayment{
		RechargePackage: r.Terms.RechargePackage, QuoteID: r.Terms.QuoteID,
		PaymentID: paymentID, PaidAt: paidAt, PrincipalCredits: r.Terms.PrincipalCredits,
		GiftCredits: r.Terms.GiftCredits, GiftExpiresAt: expiry,
	}, nil
}

// UpdateBonnieRecharge persists a refreshed v2 quote or bind receipt without
// changing the original order snapshot.
func (s *Store) UpdateBonnieRecharge(tx *sql.Tx, orderID string, terms bonnie.RechargeTerms) error {
	encoded, err := json.Marshal(terms)
	if err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE bonnie_recharges SET terms=? WHERE order_id=?`, string(encoded), orderID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return errors.New("Bonnie 充值快照不存在")
	}
	return nil
}

func (s *Store) enqueueBonnieRecharge(tx *sql.Tx, userID, orderID string, recharge BonnieRecharge) error {
	now := stamp()
	_, err := tx.Exec(`INSERT INTO bonnie_point_outbox
		(id,user_id,bonnie_sub,reference,kind,delta,balance_after,status,next_at,created_at,updated_at)
		VALUES(?,?,?,?,'recharge',?,0,'pending',?,?,?)`,
		newID(), userID, recharge.Subject, "recharge:"+orderID, recharge.Terms.PrincipalCredits+recharge.Terms.GiftCredits, now, now, now)
	return err
}

func (s *Store) DeliverBonnieRecharge(tx *sql.Tx, order map[string]any, recharge BonnieRecharge, ledgerIDs []string) error {
	data := dataOf(order["data"])
	if data["bonnieCreditStatus"] == "credited" {
		return nil
	}
	if data["bonnieCreditStatus"] != "pending" {
		return apperr.Conflict("订单尚未确认支付")
	}
	if !recharge.SharedWallet {
		if err := s.creditOrderLot(tx, order, strOf(data["walletUser"]), strOf(order["paid_at"]),
			recharge.Terms.PrincipalCredits+recharge.Terms.GiftCredits); err != nil {
			return err
		}
	}
	data["bonnieCreditStatus"], data["bonnieCreditLedgerIds"] = "credited", ledgerIDs
	return s.SetOrderData(tx, strOf(order["id"]), data)
}

func (s *Store) QueueBonnieRechargeRefund(tx *sql.Tx, request map[string]any, recharge BonnieRecharge) error {
	now := stamp()
	_, err := tx.Exec(`INSERT INTO bonnie_point_outbox
		(id,user_id,bonnie_sub,reference,kind,delta,balance_after,status,next_at,created_at,updated_at,debit_reference)
		VALUES(?,?,?,?,'recharge_refund',0,0,'pending',?,?,?,?)
		ON DUPLICATE KEY UPDATE id=id`, newID(), request["user_id"], recharge.Subject,
		"recharge-refund:"+strOf(request["id"]), now, now, now, "recharge:"+strOf(request["order_id"]))
	return err
}
