package handler

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/features"
	"qianfilm/internal/model"
)

const (
	dailyAIQuotaReached = "DAILY_AI_LIMIT_REACHED"
	siteAIQuotaReached  = "SITE_DAILY_AI_LIMIT_REACHED"
	storageQuotaReached = "STORAGE_LIMIT_REACHED"
)

func dailyAILimits(cfg features.Quotas, limits billing.EntitlementLimits) (personal, site int) {
	globalPersonal := 0
	if cfg.AIUsageLimitsEnabled {
		globalPersonal, site = cfg.UserDailyAILimit, max(0, cfg.TotalDailyAILimit)
	}
	return billing.ResolveQuota(limits.DailyAI, globalPersonal), site
}

func registerMediaUpload(ctx context.Context, db *gorm.DB, ent billing.Entitlements, admin bool, media model.MediaOwnership) error {
	db = db.WithContext(ctx)
	if admin {
		return db.Create(&media).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
		if !ok {
			return errors.New("无法在事务内登记素材存储额度")
		}
		// Lock before reading so concurrent uploads cannot count from an older snapshot.
		if err := lockSiteQuota(sqlTx, "storage-uploads"); err != nil {
			return err
		}
		limit, err := readSiteStorageLimit(tx)
		if err != nil {
			return err
		}
		quotas, err := features.ReadQuotas(ctx, sqlTx)
		if err != nil {
			return err
		}
		personal := int64(billing.ResolveQuota(ent.Limits.StorageMB, quotas.UserStorageMB)) * 1024 * 1024
		site := int64(limit) * 1024 * 1024
		if personal == 0 && site == 0 {
			return tx.Create(&media).Error
		}
		var used int64
		if personal > 0 {
			if err := tx.Model(&model.MediaOwnership{}).Where("user_id = ?", media.UserID).Select("COALESCE(SUM(bytes),0)").Scan(&used).Error; err != nil {
				return err
			}
			if used+media.Bytes > personal {
				return apperr.WithCode(http.StatusRequestEntityTooLarge, storageQuotaReached, "个人素材存储额度不足。")
			}
		}
		if site > 0 {
			if err := tx.Model(&model.MediaOwnership{}).Select("COALESCE(SUM(bytes),0)").Scan(&used).Error; err != nil {
				return err
			}
			if used+media.Bytes > site {
				return apperr.WithCode(http.StatusRequestEntityTooLarge, storageQuotaReached, "全站素材存储额度不足。")
			}
		}
		return tx.Create(&media).Error
	})
}

func lockSiteQuota(tx *sql.Tx, scope string) error {
	_, err := tx.Exec(`INSERT INTO billing_quota_locks (scope) VALUES (?) ON DUPLICATE KEY UPDATE scope=scope`, scope)
	return err
}

func lockUserQuota(tx *sql.Tx, userID string) error {
	var id string
	return tx.QueryRow(`SELECT id FROM users WHERE id=? FOR UPDATE`, userID).Scan(&id)
}

// Check under the same transaction that inserts the job and its billing hold.
// Reuse the usage page's counting rule: batch counts targets; render is exempt.
func checkDailyAIQuota(tx *sql.Tx, job *model.Job, personal, site int, admin bool) error {
	if job.Kind == "render" || (personal == 0 && site == 0) {
		return nil
	}
	if site > 0 {
		if err := lockSiteQuota(tx, "daily-ai"); err != nil {
			return err
		}
	} else if !admin {
		if err := lockUserQuota(tx, job.OwnerID); err != nil {
			return err
		}
	}
	if admin {
		return nil
	}
	day := time.Now().UTC().Truncate(24 * time.Hour)
	incoming := countAIUnits([]model.Job{*job})
	const usageQuery = `SELECT COALESCE(SUM(CASE WHEN kind='batch' AND JSON_VALID(input) THEN
		CASE WHEN JSON_TYPE(JSON_EXTRACT(input,'$.targets'))='ARRAY' THEN GREATEST(1,JSON_LENGTH(input,'$.targets')) ELSE 1 END
		ELSE 1 END),0) FROM jobs WHERE kind NOT IN ('render','segment-enhance') AND created_at>=?`
	var used int
	if personal > 0 {
		if err := tx.QueryRow(usageQuery+` AND owner_id=?`, day, job.OwnerID).Scan(&used); err != nil {
			return err
		}
		if used+incoming > personal {
			return apperr.WithCode(http.StatusTooManyRequests, dailyAIQuotaReached, "本次生成超出今日个人 AI 次数上限。")
		}
	}
	if site > 0 {
		if err := tx.QueryRow(usageQuery, day).Scan(&used); err != nil {
			return err
		}
		if used+incoming > site {
			return apperr.WithCode(http.StatusTooManyRequests, siteAIQuotaReached, "本次生成超出今日全站 AI 次数上限。")
		}
	}
	return nil
}
