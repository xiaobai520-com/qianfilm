package billing

import (
	"database/sql"
	"errors"
	"time"
)

const (
	BonniePointPending = "pending"
	BonniePointDone    = "done"
	BonniePointDead    = "dead"
	BonniePointSkipped = "skipped"
	BonniePointReview  = "review"
)

// EnqueueBonniePoint 在本地积分变动的事务内写一条 Bonnie 同步消息。
// 用户没有绑定 Bonnie 时返回 nil（本次不同步）。
func (s *Store) EnqueueBonniePoint(tx *sql.Tx, userID, reference, kind string, delta, balanceAfter int) error {
	if tx == nil || userID == "" || reference == "" || delta == 0 {
		return nil
	}
	var sub string
	err := tx.QueryRow("SELECT COALESCE(bonnie_sub,'') FROM users WHERE id=? AND disabled=0", userID).Scan(&sub)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if sub == "" {
		return nil
	}
	now := stamp()
	_, err = tx.Exec(`INSERT INTO bonnie_point_outbox(
		id,user_id,bonnie_sub,reference,kind,delta,balance_after,status,attempts,next_at,last_error,created_at,updated_at,sent_at,debit_reference)
		VALUES(?,?,?,?,?,?,?,'pending',0,?,'',?,?,'','')
		ON DUPLICATE KEY UPDATE updated_at=VALUES(updated_at)`,
		newID(), userID, sub, reference, kind, delta, balanceAfter, now, now, now)
	return err
}

// EnqueueBonnieRefund 在本地退款事务内写一条 Bonnie 退分消息。
// debitReference 是原扣款的业务号（charge:<holdID>），reference 是本次退分单号；
// 两者都稳定且唯一，网关据此保证幂等。
//
// 退分账号必须取「原扣款消息」里的 bonnie_sub，而不是用户当前绑定：
// 用户可能在扣款后解绑/换绑，但 Bonnie 侧被扣的是原账号，退款也应回原账号。
// 没有原扣款消息说明这笔本地扣费从未同步到 Bonnie，直接不入队。
func (s *Store) EnqueueBonnieRefund(tx *sql.Tx, userID, debitReference, reference string, points int) error {
	if tx == nil || userID == "" || debitReference == "" || reference == "" || points <= 0 {
		return nil
	}
	var sub string
	err := tx.QueryRow("SELECT bonnie_sub FROM bonnie_point_outbox WHERE reference=? AND kind='consume'", debitReference).Scan(&sub)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if sub == "" {
		return nil
	}
	now := stamp()
	_, err = tx.Exec(`INSERT INTO bonnie_point_outbox(
		id,user_id,bonnie_sub,reference,kind,delta,balance_after,status,attempts,next_at,last_error,created_at,updated_at,sent_at,debit_reference)
		VALUES(?,?,?,?,'refund',?,0,'pending',0,?,'',?,?,'',?)
		ON DUPLICATE KEY UPDATE updated_at=VALUES(updated_at)`,
		newID(), userID, sub, reference, points, now, now, now, debitReference)
	return err
}

type BonniePointMessage struct {
	ID             string
	UserID         string
	BonnieSub      string
	Reference      string
	DebitReference string
	Kind           string
	Delta          int
	BalanceAfter   int
	Attempts       int
}

// DueBonniePoints 取到期的待同步消息。退分必须等原扣款先落账，所以同一批里
// 先返回扣分消息，再返回退分消息；退分处理时还会再查一次原扣款状态。
func (s *Store) DueBonniePoints(limit int) []BonniePointMessage {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.DB.Query(`SELECT id,user_id,bonnie_sub,reference,COALESCE(debit_reference,''),kind,delta,balance_after,attempts
		FROM bonnie_point_outbox WHERE status='pending' AND next_at<=?
		ORDER BY (kind='refund'), next_at LIMIT ?`, stamp(), limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BonniePointMessage
	for rows.Next() {
		var m BonniePointMessage
		if rows.Scan(&m.ID, &m.UserID, &m.BonnieSub, &m.Reference, &m.DebitReference, &m.Kind, &m.Delta, &m.BalanceAfter, &m.Attempts) == nil {
			out = append(out, m)
		}
	}
	return out
}

func (s *Store) BonniePointDone(id string) {
	now := stamp()
	_, _ = s.DB.Exec("UPDATE bonnie_point_outbox SET status='done',sent_at=?,updated_at=?,last_error='' WHERE id=?", now, now, id)
}

func (s *Store) ClaimBonniePoint(id string) (bool, error) {
	result, err := s.DB.Exec(`UPDATE bonnie_point_outbox SET next_at=? WHERE id=? AND status='pending' AND next_at<=?`,
		stampIn(90*time.Second), id, stamp())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// BonniePointDoneWithNote 退分成功但存在过期/抵扣差额时保留说明，供后台核对。
func (s *Store) BonniePointDoneWithNote(id, note string) {
	now := stamp()
	_, _ = s.DB.Exec("UPDATE bonnie_point_outbox SET status='done',sent_at=?,updated_at=?,last_error=? WHERE id=?", now, now, clipErr(note), id)
}

// BonniePointReview 表示本地退款已成功，但 Bonnie 只恢复了一部分积分，
// 需要财务按原扣款流水核对；消息不再自动重放，避免重复退分。
func (s *Store) BonniePointReview(id, why string) {
	_, _ = s.DB.Exec("UPDATE bonnie_point_outbox SET status='review',last_error=?,updated_at=? WHERE id=?", clipErr(why), stamp(), id)
}

// BonniePointSkipped 表示该本地退款没有对应的 Bonnie 扣款，无需调用退分接口。
func (s *Store) BonniePointSkipped(id, why string) {
	_, _ = s.DB.Exec("UPDATE bonnie_point_outbox SET status='skipped',last_error=?,updated_at=? WHERE id=?", clipErr(why), stamp(), id)
}

// BonniePointRow 查询原扣款的同步状态和 Bonnie 账号，供退分前做依赖与身份校验。
func (s *Store) BonniePointRow(reference string) (status, sub string, found bool, err error) {
	err = s.DB.QueryRow("SELECT status,bonnie_sub FROM bonnie_point_outbox WHERE reference=?", reference).Scan(&status, &sub)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return status, sub, err == nil, err
}

func (s *Store) BonniePointLater(id string, attempts int, why string, delay time.Duration) {
	_, _ = s.DB.Exec("UPDATE bonnie_point_outbox SET attempts=?,next_at=?,last_error=?,updated_at=? WHERE id=?",
		attempts, stampIn(delay), clipErr(why), stamp(), id)
}

func (s *Store) BonniePointDead(id, why string) {
	_, _ = s.DB.Exec("UPDATE bonnie_point_outbox SET status='dead',last_error=?,updated_at=? WHERE id=?", clipErr(why), stamp(), id)
}

// BonniePointExceptions 管理员查看异常消息。
func (s *Store) BonniePointExceptions(limit int) []map[string]any {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.DB.Query(`SELECT id,user_id,bonnie_sub,reference,COALESCE(debit_reference,''),kind,delta,balance_after,status,attempts,next_at,last_error,created_at,updated_at,sent_at
		FROM bonnie_point_outbox WHERE status IN ('pending','dead','review') ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []map[string]any{}
	cols, _ := rows.Columns()
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if rows.Scan(ptrs...) != nil {
			continue
		}
		row := map[string]any{}
		for i, c := range cols {
			if b, ok := values[i].([]byte); ok {
				row[c] = string(b)
			} else {
				row[c] = values[i]
			}
		}
		out = append(out, row)
	}
	return out
}

// RequeueBonniePoint 管理员手动重放异常消息。
// 重放原扣款时，会同时唤醒因「原扣款未成功」而跳过的退分消息，避免扣款补投后
// 退分永远停在被跳过的状态。
func (s *Store) RequeueBonniePoint(id string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var reference, kind, status string
	err = tx.QueryRow("SELECT reference,kind,status FROM bonnie_point_outbox WHERE id=? FOR UPDATE", id).
		Scan(&reference, &kind, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("积分同步消息不存在")
	}
	if err != nil {
		return err
	}
	if status != BonniePointDead && (status != BonniePointPending || kind == "recharge" || kind == "recharge_refund") {
		return errors.New("积分同步消息不存在或已完成")
	}
	now := stamp()
	res, err := tx.Exec("UPDATE bonnie_point_outbox SET status='pending',attempts=0,next_at=?,last_error='',updated_at=? WHERE id=?",
		now, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("积分同步消息不存在或已完成")
	}
	if kind == "consume" {
		if _, err := tx.Exec(`UPDATE bonnie_point_outbox
			SET status='pending',attempts=0,next_at=?,last_error='',updated_at=?
			WHERE kind='refund' AND debit_reference=? AND status='skipped'`, now, now, reference); err != nil {
			return err
		}
	}
	return tx.Commit()
}
