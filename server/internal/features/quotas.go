package features

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"qianfilm/internal/apperr"
)

const quotaSlot = 3

type Quotas struct {
	UserStorageMB        int  `json:"userStorageMB"`
	UserProjectLimit     int  `json:"userProjectLimit"`
	UserDailyAILimit     int  `json:"userDailyAILimit"`
	TotalDailyAILimit    int  `json:"totalDailyAILimit"`
	AIUsageLimitsEnabled bool `json:"aiUsageLimitsEnabled"`
}

func (q Quotas) Valid() bool {
	for _, limit := range []int{q.UserStorageMB, q.UserProjectLimit, q.UserDailyAILimit, q.TotalDailyAILimit} {
		if limit < 0 || limit > 2147483647 {
			return false
		}
	}
	return true
}

type quotaReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func ReadQuotas(ctx context.Context, db quotaReader) (Quotas, error) {
	defaults := Quotas{UserStorageMB: 100, UserProjectLimit: 30, UserDailyAILimit: 20, TotalDailyAILimit: 200, AIUsageLimitsEnabled: true}
	var raw string
	err := db.QueryRowContext(ctx, "SELECT data FROM app_features WHERE slot = ?", quotaSlot).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaults, nil
	}
	if err != nil || json.Unmarshal([]byte(raw), &defaults) != nil || !defaults.Valid() {
		return Quotas{}, apperr.WithStatus(http.StatusServiceUnavailable, "暂时无法读取全局额度设置")
	}
	return defaults, nil
}

func SeedQuotas(db *sql.DB, q Quotas) error {
	q.UserStorageMB = min(max(q.UserStorageMB, 0), 2147483647)
	q.UserProjectLimit = min(max(q.UserProjectLimit, 0), 2147483647)
	q.UserDailyAILimit = min(max(q.UserDailyAILimit, 0), 2147483647)
	q.TotalDailyAILimit = min(max(q.TotalDailyAILimit, 0), 2147483647)
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO app_features (slot,data,revision,updated_by,updated_at)
		VALUES (?,?,1,'migration',?) ON DUPLICATE KEY UPDATE slot=slot`, quotaSlot, string(raw), stamp())
	return err
}

func SaveQuotas(ctx context.Context, tx *sql.Tx, q Quotas, actor string) error {
	if !q.Valid() {
		return apperr.New("全局额度必须是 0–2147483647 之间的整数")
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO app_features (slot,data,revision,updated_by,updated_at)
		VALUES (?,?,1,?,?) ON DUPLICATE KEY UPDATE data=VALUES(data),revision=revision+1,
		updated_by=VALUES(updated_by),updated_at=VALUES(updated_at)`, quotaSlot, string(raw), actor, stamp())
	return err
}
