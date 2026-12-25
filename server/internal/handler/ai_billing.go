package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/features"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

// This must exceed the Bonnie HTTP timeout and the maximum duration of one
// synchronous model request. Stale receipts are reconciled by the wallet worker.
const inlineTextStaleAfter = 6 * time.Minute

type finishTextCall func(usage map[string]any, delivered bool)

func (h *AIGatewayHandler) beginTextCall(ctx context.Context, user *model.User, cfg *provider.Config, feature string,
	messages, tools []map[string]any, extraTokens int) (finishTextCall, error) {
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	if err := cfg.CheckModelPlatform("text", cfg.TextModel); err != nil {
		return nil, err
	}
	noop := func(map[string]any, bool) {}
	if h.jobs == nil || h.billing == nil {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "积分计费服务暂不可用")
	}
	if err := h.jobs.takeGeneration(ctx, user.ID); err != nil {
		return nil, err
	}
	ent := h.billing.EntitlementsOf(user)
	if ent.Source != "admin" && !ent.Features.Canvas {
		return nil, apperr.Forbidden("当前套餐不支持画布模式，升级套餐后可用")
	}
	if cfg.Mode == "demo" || h.billing.isAdmin(user) {
		return noop, nil
	}
	if !user.UsesBonnieWallet() {
		return nil, apperr.WithCode(http.StatusConflict, "BONNIE_LINK_REQUIRED", "请先关联 Bonnie 账号，生成任务统一使用 Bonnie 共享积分")
	}
	if !h.billing.points.Enabled() {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "Bonnie 共享积分暂不可用")
	}
	inputBytes, err := json.Marshal(struct{ Messages, Tools []map[string]any }{messages, tools})
	if err != nil || len(inputBytes) > 4<<20 {
		return nil, apperr.New("画布 AI 对话过长，请缩短输入后重试")
	}
	toolBytes, _ := json.Marshal(tools)
	pricing := h.billing.generationPricing(h.billing.pricing.Load(), cfg)
	if pricing == nil {
		return nil, apperr.WithStatus(http.StatusServiceUnavailable, "画布 AI 尚未配置生成定价")
	}
	quote, err := billing.QuoteJob(pricing, cfg, map[string]any{"creationMode": "canvas"}, model.JobInlineCanvasText,
		map[string]any{"messages": messages, "extraTokens": extraTokens + len(toolBytes), "feature": feature})
	if err != nil {
		return nil, err
	}
	points := int(intValMap(quote["total"]))
	if points == 0 {
		return noop, nil
	}
	items, err := json.Marshal(quote["items"])
	if err != nil {
		return nil, err
	}
	id := newID()
	job := &model.Job{ID: id, IdempotencyKey: id, OwnerID: user.ID, Kind: model.JobInlineCanvasText, Status: model.JobAwaitingBonnie, Input: "{}"}
	quotas, err := features.ReadQuotas(ctx, h.billing.db)
	if err != nil {
		return nil, err
	}
	personalAI, siteAI := dailyAILimits(quotas, ent.Limits)
	if err := h.jobs.store.CreateWithCharge(job, func(tx *sql.Tx) error {
		if err := checkDailyAIQuota(tx, job, personalAI, siteAI, false); err != nil {
			return err
		}
		// Give the synchronous admission a lease before any worker can pick it up.
		_, err := tx.Exec(`INSERT INTO bonnie_job_holds (job_id,user_id,bonnie_sub,points,status,next_at,quote_items)
			VALUES (?,?,?,?,'holding',DATE_ADD(UTC_TIMESTAMP(6), INTERVAL 45 SECOND),?)`, id, user.ID, *user.BonnieSub, points, string(items))
		return err
	}); err != nil {
		return nil, err
	}
	// Keep a durable receipt if the client disconnects during payment admission.
	admission, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	receipt, err := h.billing.points.Debit(admission, *user.BonnieSub, "qianfilm-job:"+id, points, "千影画布 AI")
	if err != nil {
		if recordErr := h.billing.rejectBonnieAdmission(h.jobs.store, id, err); recordErr != nil {
			log.Printf("[bonnie] 画布 AI 扣费待核对 job=%s: %v", id, recordErr)
		}
		var problem *bonnie.APIError
		if errors.As(err, &problem) && problem.Code == "INSUFFICIENT_CREDITS" {
			return nil, apperr.WithStatus(http.StatusPaymentRequired, "Bonnie 共享积分不足，请补足积分后重试")
		}
		return nil, apperr.WithStatus(http.StatusBadGateway, "Bonnie 积分扣费未确认，请稍后重试")
	}
	if err := h.billing.recordBonnieAdmission(id, bonnie.HoldReceipt{LedgerID: receipt.LedgerID}, "held", "running", 0, ""); err != nil {
		return nil, err
	}
	h.jobs.store.NotifyJob(id)
	return func(usage map[string]any, delivered bool) {
		status, progress, reason := "failed", 0, "画布 AI 未返回结果"
		if delivered {
			status, progress, reason = "completed", 100, ""
		}
		result, _ := json.Marshal(map[string]any{"results": []any{map[string]any{"kind": model.JobInlineCanvasText, "model": cfg.TextModel, "usage": usage}}})
		if err := h.jobs.store.SetJobTerminal(id, status, progress, reason, result); err != nil {
			log.Printf("[bonnie] 画布 AI 结果结算待核对 job=%s: %v", id, err)
		}
	}, nil
}
