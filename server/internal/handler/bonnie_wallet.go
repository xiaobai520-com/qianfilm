package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/worker"
)

// Leave a minute after generation for Bonnie settlement and transient retries.
const bonnieSettlementWindow = time.Minute

func walletOverview(balance bonnie.WalletBalance) map[string]any {
	return map[string]any{"available": balance.Available, "held": balance.Frozen,
		"total": balance.Available + balance.Frozen, "currency": "CNY"}
}

func (h *BillingHandler) sharedBalance(ctx context.Context, user *model.User) (bonnie.WalletBalance, error) {
	if user.BonnieSub == nil {
		return bonnie.WalletBalance{}, apperr.Conflict("请先关联 Bonnie 账号")
	}
	balance, err := h.points.Balance(ctx, *user.BonnieSub)
	if err != nil {
		return bonnie.WalletBalance{}, apperr.WithStatus(http.StatusBadGateway, "Bonnie 共享积分暂时不可用")
	}
	return balance, nil
}

func (h *BillingHandler) BonnieWallet(c *gin.Context) {
	user := middleware.CurrentUser(c)
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	balance, err := h.sharedBalance(ctx, user)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	ledger, err := h.points.Ledger(ctx, *user.BonnieSub, 30, c.Query("cursor"))
	if err != nil {
		var problem *bonnie.APIError
		if errors.As(err, &problem) && problem.Code == "INVALID_CURSOR" {
			apperr.Fail(c, apperr.New("积分流水页码已失效，请刷新"))
		} else {
			apperr.Fail(c, apperr.WithStatus(http.StatusBadGateway, "Bonnie 积分流水暂时不可用"))
		}
		return
	}
	var review []string
	if user.UsesBonnieWallet() {
		rows, err := h.db.QueryContext(ctx, "SELECT job_id FROM bonnie_job_holds WHERE user_id=? AND status='review' ORDER BY next_at DESC LIMIT 30", user.ID)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				apperr.Fail(c, err)
				return
			}
			review = append(review, id)
		}
		if err := rows.Err(); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"wallet": walletOverview(balance), "ledger": ledger.Items,
		"nextCursor": ledger.NextCursor, "active": user.UsesBonnieWallet(), "reviewJobs": review})
}

func (h *BillingHandler) createBonnieJob(store *worker.Store, user *model.User, job *model.Job, quote map[string]any, library bool) error {
	points := intValMap(quote["total"])
	ent := h.EntitlementsOf(user)
	var personalAI, siteAI int
	if ent.Source != "admin" && job.Kind != "render" && job.Kind != model.JobSegmentEnhance {
		quotas, err := features.ReadQuotas(context.Background(), h.db)
		if err != nil {
			return err
		}
		personalAI, siteAI = dailyAILimits(quotas, ent.Limits)
	}
	canvasLimit := 0
	if job.Kind == "canvas-node" {
		canvasLimit = ent.Limits.CanvasParallel
	}
	admit := func(tx *sql.Tx) error {
		if err := checkDailyAIQuota(tx, job, personalAI, siteAI, ent.Source == "admin"); err != nil {
			return err
		}
		return lockJobTarget(tx, job, library, canvasLimit)
	}
	if points == 0 {
		return store.CreateWithCharge(job, admit)
	}
	items, err := json.Marshal(quote["items"])
	if err != nil {
		return err
	}
	job.Status = model.JobAwaitingBonnie
	return store.CreateWithCharge(job, func(tx *sql.Tx) error {
		if err := admit(tx); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO bonnie_job_holds (job_id,user_id,bonnie_sub,points,status,next_at,quote_items)
			VALUES (?,?,?,?,'pending',UTC_TIMESTAMP(6),?)`, job.ID, user.ID, *user.BonnieSub, points, string(items))
		return err
	})
}

func (h *BillingHandler) StartBonnieWallet(ctx context.Context, store *worker.Store) {
	if !h.points.Enabled() {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		workers := make(chan struct{}, 8)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			capacity := cap(workers) - len(workers)
			if capacity == 0 {
				continue
			}
			ids, err := h.dueBonnieJobs(ctx, capacity)
			if err != nil {
				log.Printf("[bonnie] 查询待处理任务账务失败: %v", err)
				continue
			}
			for _, id := range ids {
				workers <- struct{}{}
				go func() {
					defer func() { <-workers }()
					if err := h.advanceBonnieJob(ctx, store, id); err != nil && ctx.Err() == nil {
						log.Printf("[bonnie] 任务积分待重试 job=%s: %v", id, err)
					}
				}()
			}
		}
	}()
}

func (h *BillingHandler) dueBonnieJobs(ctx context.Context, limit int) ([]string, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT b.job_id FROM bonnie_job_holds b LEFT JOIN jobs j ON j.id = CAST(b.job_id AS BINARY)
		WHERE b.next_at<=UTC_TIMESTAMP(6) AND (b.status IN ('pending','holding','settling','releasing') OR
		(b.status='held' AND (j.id IS NULL OR j.status IN ('completed','failed','cancelled') OR (j.kind=? AND j.status='running' AND j.updated_at<?))))
		ORDER BY (b.status IN ('held','settling','releasing')) DESC, b.next_at, b.job_id LIMIT ?`,
		model.JobInlineCanvasText, time.Now().Add(-inlineTextStaleAfter), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type bonnieJobHold struct {
	jobID, sub, stage, jobStatus, freezeID string
	jobKind, jobInput, quoteItems, ledger  string
	points, refundPoints                   int
}

func (h *BillingHandler) advanceBonnieJob(ctx context.Context, store *worker.Store, id string) error {
	// Multiple API processes can scan the same rows. The lease exceeds the HTTP timeout.
	claim, err := h.db.ExecContext(ctx, `UPDATE bonnie_job_holds SET next_at=DATE_ADD(UTC_TIMESTAMP(6), INTERVAL 30 SECOND)
		WHERE job_id=? AND next_at<=UTC_TIMESTAMP(6)`, id)
	if err != nil {
		return err
	}
	if count, err := claim.RowsAffected(); err != nil || count == 0 {
		return err
	}
	hold := bonnieJobHold{jobID: id}
	err = h.db.QueryRowContext(ctx, `SELECT b.bonnie_sub,b.status,COALESCE(j.status,''),b.freeze_id,b.points,
		COALESCE(j.kind,''),COALESCE(j.input,''),COALESCE(b.quote_items,''),b.hold_ledger_id,b.refund_points
		FROM bonnie_job_holds b LEFT JOIN jobs j ON j.id = CAST(b.job_id AS BINARY) WHERE b.job_id=?`, id).
		Scan(&hold.sub, &hold.stage, &hold.jobStatus, &hold.freezeID, &hold.points,
			&hold.jobKind, &hold.jobInput, &hold.quoteItems, &hold.ledger, &hold.refundPoints)
	if err != nil {
		return err
	}
	switch hold.stage {
	case "pending":
		if hold.jobStatus != model.JobAwaitingBonnie {
			return h.finishBonnieJob(ctx, id, "released", "", "")
		}
		if _, err := h.db.ExecContext(ctx, "UPDATE bonnie_job_holds SET status='holding' WHERE job_id=? AND status='pending'", id); err != nil {
			return err
		}
		fallthrough
	case "holding":
		if hold.quoteItems != "" {
			return h.debitBonnieJob(ctx, store, hold)
		}
		return h.freezeBonnieJob(ctx, store, hold)
	case "held":
		if hold.jobKind == model.JobInlineCanvasText && !jobTerminalStatus(hold.jobStatus) {
			result, err := h.db.ExecContext(ctx, `UPDATE jobs SET status='failed',error=?,updated_at=?
				WHERE id=? AND status='running' AND updated_at<?`, "画布 AI 连接已中断", time.Now(), id, time.Now().Add(-inlineTextStaleAfter))
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); n != 1 || err != nil {
				return err
			}
			hold.jobStatus = "failed"
			store.NotifyJob(id)
		}
		if hold.jobStatus != "" && !jobTerminalStatus(hold.jobStatus) {
			return nil
		}
		hold.stage = "releasing"
		if hold.jobStatus == "completed" {
			hold.stage = "settling"
		}
		if hold.quoteItems != "" {
			amount, err := billing.BonnieJobCharge(hold.jobKind, hold.jobStatus, hold.quoteItems, hold.jobInput)
			if err != nil {
				return err
			}
			hold.refundPoints = hold.points - amount
			if hold.refundPoints < 0 {
				return errors.New("共享积分结算金额超过原扣款")
			}
			if amount > 0 {
				hold.stage = "settling"
			} else {
				hold.stage = "releasing"
			}
		}
		// Preserve the decision across process crashes, even if the original job is later removed.
		result, err := h.db.ExecContext(ctx, "UPDATE bonnie_job_holds SET status=?,refund_points=? WHERE job_id=? AND status='held'",
			hold.stage, hold.refundPoints, id)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return err
		}
		fallthrough
	case "settling", "releasing":
		if hold.quoteItems != "" {
			return h.refundBonnieJob(ctx, hold)
		}
		return h.settleBonnieJob(ctx, hold)
	default:
		return nil
	}
}

func (h *BillingHandler) debitBonnieJob(ctx context.Context, store *worker.Store, hold bonnieJobHold) error {
	receipt, err := h.points.Debit(ctx, hold.sub, "qianfilm-job:"+hold.jobID, hold.points, "千影生成任务")
	if err != nil {
		return h.rejectBonnieAdmission(store, hold.jobID, err)
	}
	state, message := "queued", ""
	if hold.jobKind == model.JobInlineCanvasText {
		// A recovered stream has no client to receive its output. Reconcile
		// the possibly accepted debit, then refund it without calling the model.
		state, message = "failed", "画布 AI 连接已中断"
	}
	if err := h.recordBonnieAdmission(hold.jobID, bonnie.HoldReceipt{LedgerID: receipt.LedgerID}, "held", state, 0, message); err != nil {
		return err
	}
	store.NotifyJob(hold.jobID)
	return nil
}

func (h *BillingHandler) refundBonnieJob(ctx context.Context, hold bonnieJobHold) error {
	state, ledger := "settled", hold.ledger
	if hold.stage == "releasing" {
		state = "released"
	}
	if hold.refundPoints > 0 {
		reference := "qianfilm-job:" + hold.jobID
		receipt, err := h.points.Refund(ctx, hold.sub, reference, reference+":refund", hold.refundPoints, "千影生成任务退回积分")
		if err != nil {
			var problem *bonnie.APIError
			if !errors.As(err, &problem) || problem.Status >= 500 || problem.Status == http.StatusTooManyRequests {
				return err
			}
			return h.finishBonnieJob(ctx, hold.jobID, "review", "", problem.Code)
		}
		if receipt.DebitLedgerID != hold.ledger || receipt.AvailableRestoredPoints != hold.refundPoints {
			return h.finishBonnieJob(ctx, hold.jobID, "review", receipt.LedgerID, "共享积分退分凭证或到账金额需要核对")
		}
		ledger = receipt.LedgerID
	}
	return h.finishBonnieJob(ctx, hold.jobID, state, ledger, "")
}

func (h *BillingHandler) freezeBonnieJob(ctx context.Context, store *worker.Store, hold bonnieJobHold) error {
	receipt, err := h.points.Hold(ctx, hold.sub, "qianfilm-job:"+hold.jobID, hold.points)
	if err != nil {
		return h.rejectBonnieAdmission(store, hold.jobID, err)
	}
	deadline := time.UnixMilli(receipt.ExpiresAt).UTC().Add(-bonnieSettlementWindow)
	state, message := "queued", ""
	if !time.Now().Before(deadline) {
		state, message = "failed", "Bonnie 积分冻结已过有效窗口，请重新提交"
	}
	if err := h.recordBonnieAdmission(hold.jobID, receipt, "held", state, deadline.UnixMilli(), message); err != nil {
		return err
	}
	store.NotifyJob(hold.jobID)
	return nil
}

func (h *BillingHandler) rejectBonnieAdmission(store *worker.Store, id string, err error) error {
	var problem *bonnie.APIError
	if !errors.As(err, &problem) || problem.Status < 400 || problem.Status >= 500 || problem.Status == http.StatusTooManyRequests {
		return err
	}
	message := "Bonnie 积分扣费未成功，请联系管理员检查共享钱包权限"
	if problem.Code == "INSUFFICIENT_CREDITS" {
		message = "Bonnie 共享积分不足，请补足积分后重试"
	}
	if problem.Code == "WALLET_WRITE_LIMIT_EXCEEDED" {
		message = "任务积分超过 Bonnie 单笔限额，请分批提交"
	}
	if err := h.recordBonnieAdmission(id, bonnie.HoldReceipt{}, "rejected", "failed", 0, message); err != nil {
		return err
	}
	store.NotifyJob(id)
	return nil
}

func (h *BillingHandler) recordBonnieAdmission(id string, receipt bonnie.HoldReceipt, stage, state string, deadline int64, message string) error {
	return h.Transaction(func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE bonnie_job_holds SET status=?,freeze_id=?,hold_ledger_id=?,expires_at=?,last_error='',next_at=UTC_TIMESTAMP(6)
			WHERE job_id=? AND status='holding'`, stage, receipt.FreezeID, receipt.LedgerID, receipt.ExpiresAt, id)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return err
		}
		_, err = tx.Exec(`UPDATE jobs SET status=?,billing_deadline=?,error=?,updated_at=? WHERE id=? AND status=?`,
			state, deadline, message, time.Now(), id, model.JobAwaitingBonnie)
		return err
	})
}

func (h *BillingHandler) settleBonnieJob(ctx context.Context, hold bonnieJobHold) error {
	success := hold.stage == "settling"
	receipt, err := h.points.FinishHold(ctx, hold.sub, "qianfilm-job:"+hold.jobID, hold.freezeID, success, hold.points)
	if err != nil {
		var problem *bonnie.APIError
		if !errors.As(err, &problem) || (problem.Status != http.StatusConflict && problem.Code != "FREEZE_NOT_FOUND") {
			return err
		}
		if problem.Code == "FREEZE_EXPIRED" && !success {
			return h.finishBonnieJob(ctx, hold.jobID, "released", "", "冻结已到期并释放")
		}
		log.Printf("[bonnie] 任务积分待人工核对 job=%s: %v", hold.jobID, err)
		return h.finishBonnieJob(ctx, hold.jobID, "review", "", problem.Error())
	}
	state := "released"
	if success {
		state = "settled"
	}
	return h.finishBonnieJob(ctx, hold.jobID, state, receipt.LedgerID, "")
}

func (h *BillingHandler) finishBonnieJob(ctx context.Context, id, stage, ledger, reason string) error {
	_, err := h.db.ExecContext(ctx, `UPDATE bonnie_job_holds SET status=?,finish_ledger_id=?,last_error=?,next_at=UTC_TIMESTAMP(6)
		WHERE job_id=? AND status IN ('pending','settling','releasing')`, stage, ledger, reason, id)
	return err
}
