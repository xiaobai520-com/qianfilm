package billing

import (
	"database/sql"
	"time"
)

// OutboxJobSettle 任务结算消息（topic）。
//
// 为什么需要这张表：
// 结算由「任务状态变化」驱动（worker 的 setJob / setJobProgress / setJobTerminal）
// 调 SettleJob → ReconcileJob。这条链路上有两处必然丢消息的窗口：
//  1. 任务状态已提交、SettleJob 还没跑，进程被 kill / 重启；
//  2. ReconcileJob 撞上行锁超时、DB 抖动，返回错误被 log 掉。
//
// 两种情况下 billing_holds 永远停在 reserved/dispatched，积分一直是「冻结」：
// 用户看到可用积分少了，任务又早就失败了，钱就这么静默消失了。
//
// 所以冻结积分时（与业务同一个事务）就落一条待办消息，再由定时补偿循环
// 反复尝试，直到任务终态且 ReconcileJob 成功为止。
const OutboxJobSettle = "job.settle"

// EnqueueOutbox 在**业务事务内**写一条待办消息。
//
// 与冻结积分同事务是关键：要么「冻结 + 有消息」，要么两者都不成立，
// 不存在「冻结了但没人负责结算」的中间态。
// 同 topic+ref 重复入队（重试、结算失败后补消息）时把状态重置为 pending，
// 保证它会被重新投递。
func (s *Store) EnqueueOutbox(tx *sql.Tx, topic, ref, why string) error {
	now := stamp()
	_, err := tx.Exec(`INSERT INTO billing_outbox(id,topic,ref_id,status,attempts,next_at,last_error,created_at,updated_at)
		VALUES(?,?,?,'pending',0,?,?,?,?)
		ON DUPLICATE KEY UPDATE status='pending',next_at=VALUES(next_at),last_error=VALUES(last_error),updated_at=VALUES(updated_at)`,
		newID(), topic, ref, now, clipErr(why), now, now)
	return err
}

// DueOutbox 取到期的待办消息。
func (s *Store) DueOutbox(limit int) []map[string]any {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.DB.Query(`SELECT id,topic,ref_id,attempts FROM billing_outbox
		WHERE status='pending' AND next_at<=? ORDER BY next_at LIMIT ?`, stamp(), limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, topic, ref string
		var attempts int
		if rows.Scan(&id, &topic, &ref, &attempts) == nil {
			out = append(out, map[string]any{"id": id, "topic": topic, "ref_id": ref, "attempts": attempts})
		}
	}
	return out
}

func (s *Store) OutboxDone(id string) {
	_, _ = s.DB.Exec("UPDATE billing_outbox SET status='done',updated_at=?,last_error='' WHERE id=?", stamp(), id)
}

// OutboxDoneByRef 按 topic+ref 收尾（结算当场成功的快路径：不必等补偿循环再来一遍）。
func (s *Store) OutboxDoneByRef(topic, ref string) {
	_, _ = s.DB.Exec("UPDATE billing_outbox SET status='done',updated_at=?,last_error='' WHERE topic=? AND ref_id=? AND status='pending'",
		stamp(), topic, ref)
}

// OutboxLater 本轮没成功（任务还在跑 / 结算报错），推迟到 delay 之后再试。
func (s *Store) OutboxLater(id string, attempts int, why string, delay time.Duration) {
	_, _ = s.DB.Exec("UPDATE billing_outbox SET attempts=?,next_at=?,last_error=?,updated_at=? WHERE id=?",
		attempts, stampIn(delay), clipErr(why), stamp(), id)
}

// OutboxDead 放弃投递：只在消息本身无法收敛（比如任务记录已不存在且结算持续报错）时用，
// 会在日志里留一条红线，配合管理后台的「待核对任务费用」人工兜底。
func (s *Store) OutboxDead(id, why string) {
	_, _ = s.DB.Exec("UPDATE billing_outbox SET status='dead',last_error=?,updated_at=? WHERE id=?", clipErr(why), stamp(), id)
}

// clipErr 截断到列宽（VARCHAR(500)），避免 Error 1406 Data too long 把补偿循环本身写崩。
func clipErr(s string) string {
	const max = 480
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}
