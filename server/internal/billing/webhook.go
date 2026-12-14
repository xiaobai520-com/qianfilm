package billing

import (
	"database/sql"
	"encoding/json"
	"time"
)

// 支付回调处理状态机：
//
//	received  已收到原始报文（验签前的落库，保证即使进程崩溃也有据可查）
//	processed 已成功入账
//	duplicate 渠道重复投递，幂等返回成功
//	ignored   通知类型与本系统无关（如支付宝非成功状态），应答成功但不入账
//	rejected  验签/报文格式不合法，应答失败（渠道会重发，但重发内容同样非法）
//	failed    验签通过但落库失败（DB 抖动等），进入本地重试队列
//	dead      重试次数耗尽，需要人工介入
const (
	WebhookReceived  = "received"
	WebhookProcessed = "processed"
	WebhookDuplicate = "duplicate"
	WebhookIgnored   = "ignored"
	WebhookRejected  = "rejected"
	WebhookFailed    = "failed"
	WebhookDead      = "dead"

	// WebhookMaxAttempts 本地重试上限（渠道自身重试之外的一层保险）。
	WebhookMaxAttempts = 6
)

// WebhookLog 一条支付回调的处理记录。
// Result 存规范化后的 payment/refund 结果，重试时直接重放它而不重新验签
// （原始报文的签名带时间戳，过期后无法再次通过验签）。
type WebhookLog struct {
	ID          string
	Channel     string
	Kind        string
	EventID     string
	OrderID     string
	Status      string
	Attempts    int
	SignatureOK bool
	PayloadHash string
	Raw         string
	Headers     string
	Result      string
	Error       string
	NextRetryAt string
	CreatedAt   string
	UpdatedAt   string
}

// webhookBackoff 第 n 次失败后的重试间隔：30s、2m、10m、30m、2h、6h。
func webhookBackoff(attempts int) time.Duration {
	steps := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}
	if attempts <= 0 {
		return steps[0]
	}
	if attempts > len(steps) {
		return steps[len(steps)-1]
	}
	return steps[attempts-1]
}

func stampIn(d time.Duration) string {
	return time.Now().Add(d).UTC().Format("2006-01-02T15:04:05.000Z")
}

// RecordWebhook 落一条回调台账。同一渠道同一报文重复投递时复用原记录（只累加次数），
// 返回记录 id 与「是否重复投递」。任何错误都不阻断回调处理（台账是旁路，不是主链路）。
func (s *Store) RecordWebhook(l *WebhookLog) (id string, duplicate bool) {
	if s == nil || s.DB == nil {
		return "", false
	}
	now := stamp()
	l.ID = newID()
	l.CreatedAt = now
	l.UpdatedAt = now
	res, err := s.DB.Exec(`INSERT INTO billing_webhook_logs
		(id,channel,kind,event_id,order_id,status,attempts,signature_ok,payload_hash,raw,headers,result,error,next_retry_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, l.Channel, l.Kind, l.EventID, l.OrderID, l.Status, l.Attempts, boolInt(l.SignatureOK),
		l.PayloadHash, l.Raw, l.Headers, l.Result, l.Error, l.NextRetryAt, l.CreatedAt, l.UpdatedAt)
	if err != nil {
		// 唯一键冲突 = 同一报文重复投递：累加次数并回读原 id。
		_ = s.DB.QueryRow(`SELECT id FROM billing_webhook_logs WHERE channel=? AND payload_hash=?`,
			l.Channel, l.PayloadHash).Scan(&id)
		if id != "" {
			_, _ = s.DB.Exec(`UPDATE billing_webhook_logs SET attempts=attempts+1, updated_at=? WHERE id=?`, now, id)
		}
		return id, id != ""
	}
	if n, e := res.RowsAffected(); e == nil && n == 2 {
		duplicate = true
	}
	return l.ID, duplicate
}

// FinishWebhook 更新处理结果。
func (s *Store) FinishWebhook(id, status, result, errMsg string, attempts int, nextRetryAt string) {
	if s == nil || s.DB == nil || id == "" {
		return
	}
	_, _ = s.DB.Exec(`UPDATE billing_webhook_logs
		SET status=?, result=?, error=?, attempts=?, next_retry_at=?, updated_at=? WHERE id=?`,
		status, result, errMsg, attempts, nextRetryAt, stamp(), id)
}

// DueWebhooks 取到期需要重试的回调（只取验签已通过、落库失败的那种）。
func (s *Store) DueWebhooks(now string, limit int) []*WebhookLog {
	if s == nil || s.DB == nil {
		return nil
	}
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.DB.Query(`SELECT id,channel,kind,event_id,order_id,status,attempts,result,error,next_retry_at
		FROM billing_webhook_logs
		WHERE status=? AND attempts<? AND next_retry_at<>'' AND next_retry_at<=?
		ORDER BY next_retry_at LIMIT ?`, WebhookFailed, WebhookMaxAttempts, now, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*WebhookLog
	for rows.Next() {
		l := &WebhookLog{}
		if e := rows.Scan(&l.ID, &l.Channel, &l.Kind, &l.EventID, &l.OrderID, &l.Status,
			&l.Attempts, &l.Result, &l.Error, &l.NextRetryAt); e != nil {
			continue
		}
		out = append(out, l)
	}
	return out
}

// WebhookStats 回调处理的健康度快照（最近 24 小时），给 /health 与后台排障用。
func (s *Store) WebhookStats() map[string]any {
	out := map[string]any{}
	if s == nil || s.DB == nil {
		return out
	}
	since := time.Now().Add(-24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	rows, err := s.DB.Query(`SELECT status,COUNT(*) FROM billing_webhook_logs WHERE created_at>=? GROUP BY status`, since)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int64
		if e := rows.Scan(&status, &n); e == nil {
			out[status] = n
		}
	}
	var pending int64
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM billing_webhook_logs WHERE status=?`, WebhookFailed).Scan(&pending)
	out["pendingRetry"] = pending
	return out
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// EncodeWebhookResult 把规范化结果序列化成可重放的 JSON。
func EncodeWebhookResult(result map[string]any) string {
	b, err := json.Marshal(result)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// DecodeWebhookResult 反序列化重放用的结果。
func DecodeWebhookResult(raw string) (map[string]any, error) {
	if raw == "" {
		return nil, sql.ErrNoRows
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// WebhookKind 从规范化结果推断回调类型，用于台账分类统计。
func WebhookKind(result map[string]any) string {
	if _, ok := result["payment"].(map[string]any); ok {
		return "payment"
	}
	if _, ok := result["refund"].(map[string]any); ok {
		return "refund"
	}
	return "unknown"
}

// WebhookOrderID 提取回调关联的订单号（退款回调经 refundId 反查由 service 层完成，
// 这里只处理支付回调，退款留空）。
func WebhookOrderID(result map[string]any) string {
	if p, ok := result["payment"].(map[string]any); ok {
		return strOf(p["orderId"])
	}
	return ""
}

// WebhookEventID 提取渠道事件号。
func WebhookEventID(result map[string]any) string {
	if p, ok := result["payment"].(map[string]any); ok {
		return strOf(p["eventId"])
	}
	if r, ok := result["refund"].(map[string]any); ok {
		if v := strOf(r["eventId"]); v != "" {
			return v
		}
		return strOf(r["refundId"])
	}
	return ""
}
