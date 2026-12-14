package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
)

func (h *BillingHandler) rechargeMerchant(channel string) string {
	provider := h.providers[channel]
	if provider == nil || provider.Sandbox() {
		return ""
	}
	switch channel {
	case "wechat":
		return strings.TrimSpace(h.env("WECHAT_MCH_ID"))
	case "alipay":
		return strings.TrimSpace(h.env("ALIPAY_SELLER_ID"))
	}
	return ""
}

// rechargeMerchantFor 小程序虚拟支付的收款商户可能和网页 JSAPI 不同。
// 配了 WECHAT_XPAY_MCH_ID 就优先用它去 Bonnie 报价；没配则沿用网页商户。
func (h *BillingHandler) rechargeMerchantFor(channel string, mini bool) string {
	if mini {
		if merchant := strings.TrimSpace(h.env("WECHAT_XPAY_MCH_ID")); merchant != "" {
			return merchant
		}
	}
	return h.rechargeMerchant(channel)
}

var (
	errBonnieCashRefundPending = errors.New("渠道退款尚未完成")
	errBonnieOrderReview       = errors.New("Bonnie 充值订单需要人工复核")
)

func (h *BillingHandler) deliverBonnieOrderMessage(m billing.BonniePointMessage) {
	claimed, err := h.store.ClaimBonniePoint(m.ID)
	if err != nil {
		log.Printf("[bonnie] 无法领取订单同步消息 ref=%s: %v", m.Reference, err)
		return
	}
	if !claimed {
		return
	}
	if m.Kind == "recharge" {
		err = h.syncBonnieRecharge(m)
	} else {
		err = h.syncBonnieRechargeRefund(m)
	}
	switch {
	case err == nil:
		h.store.BonniePointDone(m.ID)
	case errors.Is(err, errBonnieCashRefundPending):
		h.store.BonniePointLater(m.ID, m.Attempts, err.Error(), time.Minute)
	case errors.Is(err, errBonnieOrderReview):
		h.store.BonniePointReview(m.ID, err.Error())
	default:
		h.bonniePointRetry(m, err)
	}
}

func (h *BillingHandler) syncBonnieRechargeRefund(m billing.BonniePointMessage) error {
	refundID, ok := strings.CutPrefix(m.Reference, "recharge-refund:")
	if !ok || refundID == "" {
		return errors.New("充值退款消息缺少退款单号")
	}
	var request, order map[string]any
	var recharge *billing.BonnieRecharge
	err := h.Transaction(func(tx *sql.Tx) error {
		var err error
		request, err = h.store.Refund(tx, refundID, m.UserID)
		if err != nil {
			return err
		}
		orderID := strOfMap(request["order_id"])
		order, err = h.store.Order(tx, orderID, m.UserID)
		if err != nil {
			return err
		}
		recharge, err = h.store.BonnieRecharge(tx, orderID)
		return err
	})
	if err != nil {
		return err
	}
	orderID := strOfMap(order["id"])
	if recharge == nil || recharge.Subject != m.BonnieSub || recharge.Application != h.points.RechargeApplication() ||
		m.DebitReference != "recharge:"+orderID {
		return errors.New("充值退款消息与原订单快照不一致")
	}
	status := strOfMap(request["status"])
	ctx := context.Background()
	refund := bonnie.RechargeRefund{RefundNo: refundID, AmountCents: int(intValMap(request["amount_fen"]))}
	switch status {
	case "completed":
		data, _ := request["data"].(map[string]any)
		refund.ChannelRefundID = strOfMap(data["channelRefundId"])
		refund.ConfirmedAt = intValMap(data["confirmedAt"])
		refund.Proof = "qianfilm:" + refundID
		return h.points.RefundRecharge(ctx, recharge.Subject, orderID, "settle", refund)
	case "failed":
		data, _ := request["data"].(map[string]any)
		if data["bonnieReservationRejected"] == true {
			return nil
		}
		refund.Outcome, refund.Proof = "failed", "qianfilm:"+refundID
		return h.points.RefundRecharge(ctx, recharge.Subject, orderID, "release", refund)
	case "approved", "processing", "review":
	default:
		return errors.New("充值退款尚未批准")
	}
	channel := strOfMap(order["channel"])
	if recharge.Terms.MerchantID != h.rechargeMerchant(channel) {
		return errors.New("原单渠道商户未配置，暂不能发起退款")
	}
	if err := h.points.RefundRecharge(ctx, recharge.Subject, orderID, "reserve", refund); err != nil {
		var problem *bonnie.APIError
		if status == "approved" && errors.As(err, &problem) && problem.Code == "ORIGINAL_ORDER_POINTS_INSUFFICIENT" {
			return h.Transaction(func(tx *sql.Tx) error {
				_, err := h.store.RefundState(tx, refundID, "failed", map[string]any{"bonnieReservationRejected": true})
				return err
			})
		}
		return err
	}
	p := h.providers[channel]
	var result map[string]any
	if status != "approved" {
		// 退款请求可能已提交但响应丢失。先按原退款号查证，重发也沿用同一编号。
		result, err = p.QueryRefund(request)
	}
	if status == "approved" || err != nil {
		if err := h.Transaction(func(tx *sql.Tx) error {
			updated, err := h.store.RefundState(tx, refundID, "processing", nil)
			if err == nil && strOfMap(updated["status"]) != "processing" {
				return errBonnieCashRefundPending
			}
			return err
		}); err != nil {
			return err
		}
		result, err = p.Refund(order, request)
	}
	if err != nil {
		return err
	}
	if err := h.Transaction(func(tx *sql.Tx) error {
		_, err := h.applyRefundResult(tx, channel, result)
		return err
	}); err != nil {
		return err
	}
	// 终态凭证已持久化；下一轮以同一原单退款号完成 Bonnie 结算或释放。
	return errBonnieCashRefundPending
}

func bonnieRechargeProduct(product map[string]any) bool {
	kind := strOfMap(product["kind"])
	return kind == "credits" || kind == "membership"
}

// prepareBonnieRecharge snapshots the recipient and approved terms before a payment can be started.
//
// 小程序和网页现在走同一套 Bonnie 充值快照：小程序虚拟支付（xpay）付款后
// 仍然由 syncBonnieRecharge 调用 Bonnie 的 credit 接口入账。之前这里按
// mini 直接拒绝，导致所有 Bonnie 账号在小程序里都无法购买套餐。
func (h *BillingHandler) prepareBonnieRecharge(ctx context.Context, tx *sql.Tx, order map[string]any, mini bool) error {
	orderID := strOfMap(order["id"])
	data, _ := order["data"].(map[string]any)
	if strOfMap(data["bonnieCreditStatus"]) != "" || strOfMap(order["status"]) != "pending" || data["checkoutAttempted"] == true {
		return nil
	}
	var sub string
	userID := strOfMap(order["user_id"])
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(bonnie_sub,'') FROM users WHERE id=? AND disabled=0 FOR UPDATE`, userID).
		Scan(&sub); err != nil {
		return err
	}
	product, _ := data["product"].(map[string]any)
	if !bonnieRechargeProduct(product) {
		return nil
	}
	if sub == "" {
		return apperr.WithCode(http.StatusConflict, "BONNIE_LINK_REQUIRED", "请先关联 Bonnie 账号再充值积分")
	}
	purchase := h.store.PurchaseTerms(tx, userID, product)
	credits := intValMap(purchase["credits"])
	if product["kind"] == "membership" && credits == 0 {
		return nil
	}
	channel := strOfMap(order["channel"])
	merchant := h.rechargeMerchantFor(channel, mini)
	if !bonnie.ValidUserID(sub) || !h.points.Enabled() || merchant == "" {
		return apperr.Conflict("该支付渠道的 Bonnie 充值入账尚未配置")
	}
	collector := strings.TrimSpace(h.env("BONNIE_RECHARGE_COLLECTOR"))
	if collector == "" {
		collector = "qianfilm"
	}
	amount := int(intValMap(order["total_fen"]))
	productID := strOfMap(data["productId"])
	// Every Bonnie recharge — fixed package or amount-based purchase — uses the
	// v2 quote/bind/credit protocol. The retired package-check path is gone.
	mode, version := "package", productID
	quote := bonnie.RechargeQuoteRequest{
		ProtocolVersion: 2, Mode: mode, Collector: collector, Channel: channel, MerchantID: merchant,
	}
	if productID == "custom" {
		mode, version = "usage", fmt.Sprintf("usage:%d", amount)
		quote.Mode, quote.AmountCents = mode, amount
	} else {
		quote.PackageCode = productID
	}
	terms, err := h.points.QuoteRecharge(ctx, sub, quote, "recharge-quote:"+orderID)
	if err != nil {
		var problem *bonnie.APIError
		if errors.As(err, &problem) && problem.Status < 500 && problem.Status != http.StatusTooManyRequests {
			log.Printf("[bonnie] 充值报价失败 version=%s channel=%s status=%d code=%s", version, channel, problem.Status, problem.Code)
			return bonnieRechargeError(problem.Code, channel, merchant, version, amount, credits)
		}
		return apperr.WithStatus(http.StatusBadGateway, "暂时无法获取 Bonnie 充值报价，请稍后重试")
	}
	if terms.AmountCents != amount || terms.Currency != "CNY" {
		return apperr.WithCode(http.StatusConflict, "BONNIE_PRICE_MISMATCH", fmt.Sprintf(
			"本次订单实付金额为 %d 分，但 Bonnie 报价 %s 的金额为 %d %s；请核对千影商品价格与 Bonnie 套餐配置",
			amount, version, terms.AmountCents, terms.Currency))
	}
	if mode == "package" {
		if terms.PrincipalCredits != 0 || int64(terms.GiftCredits) != credits {
			return apperr.WithCode(http.StatusConflict, "BONNIE_CREDIT_MISMATCH", fmt.Sprintf(
				"本次订单实付金额为 %d 分；v2 固定套餐要求本金积分 0、赠送积分 %d，但 Bonnie 套餐 %s 返回本金积分 %d、赠送积分 %d。请核对 Bonnie 套餐的固定到账积分和售价",
				amount, credits, version, terms.PrincipalCredits, terms.GiftCredits))
		}
	} else if credits != int64(terms.PrincipalCredits+terms.GiftCredits) {
		return apperr.WithCode(http.StatusConflict, "BONNIE_CREDIT_MISMATCH", fmt.Sprintf(
			"本次订单实付金额为 %d 分；Bonnie 按量报价 %s 将到账 %d 积分（本金 %d + 赠送 %d），千影要求到账 %d 积分，请核对 Bonnie 按量兑换规则",
			amount, version, terms.PrincipalCredits+terms.GiftCredits, terms.PrincipalCredits, terms.GiftCredits, credits))
	}
	if err := h.store.SaveBonnieRecharge(tx, orderID, billing.BonnieRecharge{
		Subject: sub, Application: h.points.RechargeApplication(), Terms: terms, SharedWallet: true,
	}); err != nil {
		return err
	}
	data["expectedCredits"] = terms.PrincipalCredits + terms.GiftCredits
	data["bonnieCreditStatus"] = "awaiting_payment"
	data["bonniePrincipalCredits"] = terms.PrincipalCredits
	data["bonnieGiftCredits"] = terms.GiftCredits
	data["bonnieGiftValiditySeconds"] = terms.GiftValiditySeconds
	if terms.QuoteID != "" {
		data["bonnieQuoteId"] = terms.QuoteID
	}
	if terms.QuoteExpiresAt > 0 {
		data["bonnieQuoteExpiresAt"] = terms.QuoteExpiresAt
	}
	return h.store.SetOrderData(tx, orderID, data)
}

// bindBonnieRecharge binds a v2 quote to the local order and remembers the
// payment deadline. Binding is idempotent through a stable Idempotency-Key.
func (h *BillingHandler) bindBonnieRecharge(ctx context.Context, tx *sql.Tx, order map[string]any, recharge billing.BonnieRecharge) (billing.BonnieRecharge, error) {
	orderID := strOfMap(order["id"])
	terms := recharge.Terms
	if terms.PaymentExpiresAt > 0 {
		if time.Now().UnixMilli() < terms.PaymentExpiresAt {
			return recharge, nil
		}
		return recharge, apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "Bonnie 支付窗口已过期，请重新下单")
	}
	if terms.QuoteID == "" {
		return recharge, apperr.Conflict("Bonnie 报价缺失，请重新下单")
	}
	if terms.QuoteExpiresAt > 0 && time.Now().UnixMilli() >= terms.QuoteExpiresAt {
		fresh, err := h.requoteBonnieRecharge(ctx, recharge.Subject, order, terms)
		if err != nil {
			return recharge, err
		}
		terms = fresh
	}
	bound, err := h.points.BindRecharge(ctx, recharge.Subject, orderID, terms)
	if err != nil {
		var problem *bonnie.APIError
		if errors.As(err, &problem) && (problem.Code == "QUOTE_EXPIRED" || problem.Code == "QUOTE_NOT_FOUND") {
			fresh, quoteErr := h.requoteBonnieRecharge(ctx, recharge.Subject, order, terms)
			if quoteErr != nil {
				return recharge, quoteErr
			}
			terms = fresh
			bound, err = h.points.BindRecharge(ctx, recharge.Subject, orderID, terms)
		}
	}
	if err != nil {
		return recharge, bonnieBindError(err)
	}
	if bound.PaymentExpiresAt == 0 {
		if result, lookupErr := h.points.RechargeOrder(ctx, recharge.Subject, orderID); lookupErr == nil {
			bound.PaymentExpiresAt = bonnie.PaymentExpiresAtFromOrder(result)
		}
	}
	if bound.PaymentExpiresAt == 0 {
		return recharge, apperr.WithStatus(http.StatusBadGateway, "Bonnie 未返回付款截止时间，请稍后重试原订单")
	}
	recharge.Terms = bound
	if err := h.store.UpdateBonnieRecharge(tx, orderID, bound); err != nil {
		return recharge, err
	}
	data, _ := order["data"].(map[string]any)
	data["bonniePaymentExpiresAt"] = bound.PaymentExpiresAt
	data["bonnieQuoteId"] = bound.QuoteID
	if err := h.store.SetOrderData(tx, orderID, data); err != nil {
		return recharge, err
	}
	return recharge, nil
}

func (h *BillingHandler) requoteBonnieRecharge(ctx context.Context, subject string, order map[string]any, terms bonnie.RechargeTerms) (bonnie.RechargeTerms, error) {
	orderID := strOfMap(order["id"])
	mode := terms.Mode
	if mode == "" {
		mode = "package"
	}
	quote := bonnie.RechargeQuoteRequest{
		ProtocolVersion: 2, Mode: mode,
		Collector: terms.Collector, Channel: terms.Channel, MerchantID: terms.MerchantID,
	}
	label := terms.PackageCode
	if mode == "usage" {
		quote.AmountCents = terms.AmountCents
		label = fmt.Sprintf("usage:%d", terms.AmountCents)
	} else {
		if terms.PackageCode == "" {
			return terms, apperr.Conflict("Bonnie 套餐快照缺少套餐编码，请重新下单")
		}
		quote.PackageCode = terms.PackageCode
	}
	fresh, err := h.points.QuoteRecharge(ctx, subject, quote, "recharge-quote:"+orderID+":"+terms.QuoteID)
	if err != nil {
		var problem *bonnie.APIError
		if errors.As(err, &problem) && problem.Status < 500 && problem.Status != http.StatusTooManyRequests {
			return terms, bonnieRechargeError(problem.Code, terms.Channel, terms.MerchantID, label,
				terms.AmountCents, int64(terms.PrincipalCredits+terms.GiftCredits))
		}
		return terms, apperr.WithStatus(http.StatusBadGateway, "暂时无法重新获取 Bonnie 报价，请稍后重试")
	}
	if fresh.AmountCents != terms.AmountCents ||
		fresh.PrincipalCredits != terms.PrincipalCredits || fresh.GiftCredits != terms.GiftCredits {
		return terms, apperr.Conflict("Bonnie 套餐已变更，请重新下单")
	}
	return fresh, nil
}

func bonnieBindError(err error) error {
	var problem *bonnie.APIError
	if errors.As(err, &problem) {
		switch problem.Code {
		case "QUOTE_EXPIRED", "QUOTE_NOT_FOUND", "QUOTE_RECONFIRM_REQUIRED":
			return apperr.WithCode(http.StatusConflict, problem.Code, "Bonnie 报价已过期或套餐已更新，请重新下单")
		case "QUOTE_ALREADY_BOUND":
			return apperr.WithCode(http.StatusConflict, problem.Code, "Bonnie 报价已绑定其他订单，请重新下单")
		case "PAYMENT_WINDOW_EXPIRED", "PAYMENT_EXPIRED":
			return apperr.WithCode(http.StatusConflict, problem.Code, "Bonnie 支付窗口已过期，请重新下单")
		case "ORDER_REVIEW_REQUIRED":
			return apperr.WithCode(http.StatusConflict, problem.Code, "该订单需要人工复核，请联系运营")
		case "COLLECTION_NOT_ALLOWED":
			return apperr.WithCode(http.StatusConflict, problem.Code, "Bonnie 收款配置不可用，请联系运营")
		case "PACKAGE_NOT_AVAILABLE", "USAGE_NOT_AVAILABLE", "AMOUNT_MISMATCH", "INVALID_PACKAGE":
			return apperr.WithCode(http.StatusConflict, problem.Code, "Bonnie 套餐或按量规则已变更，请重新下单")
		}
		if problem.Status < 500 && problem.Status != http.StatusTooManyRequests && problem.Code != "" {
			return apperr.WithCode(http.StatusConflict, problem.Code, "Bonnie 暂时无法绑定该充值订单，请稍后重试")
		}
	}
	return apperr.WithStatus(http.StatusBadGateway, "暂时无法绑定 Bonnie 充值订单，请稍后重试")
}

// bonnieRechargeError maps a rejected v2 quote to a user-facing message. The
// legacy package-check protocol is no longer used.
func bonnieRechargeError(code, channel, merchant, version string, amount int, credits int64) error {
	message := "此积分套餐尚未完成 Bonnie 充值配置，请联系运营"
	switch code {
	case "COLLECTION_NOT_ALLOWED":
		channelName := "微信支付"
		if channel == "alipay" {
			channelName = "支付宝"
		}
		message = fmt.Sprintf("Bonnie 尚未授权千影的%s商户 %s，请联系运营核对自有收款配置", channelName, merchant)
	case "PACKAGE_NOT_AVAILABLE", "INVALID_PACKAGE":
		message = fmt.Sprintf("Bonnie 套餐 %s 尚未发布、已下架或不在有效期内，请联系运营发布后再试", version)
	case "USAGE_NOT_AVAILABLE":
		message = "Bonnie 按量充值尚未开通，请联系运营在「共享积分充值管理 → 按量规则」启用后重试"
	case "AMOUNT_MISMATCH":
		message = fmt.Sprintf("Bonnie 报价金额与订单实付金额 %d 分不一致，请核对套餐或按量规则配置", amount)
	case "PACKAGE_MISMATCH":
		message = fmt.Sprintf("本次订单实付金额为 %d 分，千影套餐应到账 %d 积分；请核对 Bonnie 套餐 %s 的实付金额和赠送积分配置。", amount, credits, version)
	case "QUOTE_EXPIRED", "QUOTE_NOT_FOUND", "QUOTE_RECONFIRM_REQUIRED":
		message = "Bonnie 充值报价已过期或套餐已更新，请重新下单"
	case "QUOTE_ALREADY_BOUND":
		message = "Bonnie 报价已绑定其他订单，请重新下单"
	case "PAYMENT_WINDOW_EXPIRED", "PAYMENT_EXPIRED":
		message = "Bonnie 支付窗口已过期，请重新下单"
	case "ORDER_REVIEW_REQUIRED":
		message = "该 Bonnie 充值订单需要人工复核，请联系运营"
	case "WALLET_SCOPE_REQUIRED", "WALLET_PILOT_REQUIRED":
		message = "Bonnie 充值入账权限尚未对该账号开通，请联系运营核对"
	default:
		code = "BONNIE_RECHARGE_NOT_READY"
	}
	return apperr.WithCode(http.StatusConflict, code, message)
}

func (h *BillingHandler) syncBonnieRecharge(m billing.BonniePointMessage) error {
	orderID, ok := strings.CutPrefix(m.Reference, "recharge:")
	if !ok || orderID == "" {
		return errors.New("充值消息缺少原订单号")
	}
	var order map[string]any
	var recharge *billing.BonnieRecharge
	err := h.Transaction(func(tx *sql.Tx) error {
		var err error
		order, err = h.store.Order(tx, orderID, m.UserID)
		if err != nil {
			return err
		}
		recharge, err = h.store.BonnieRecharge(tx, orderID)
		return err
	})
	if err != nil {
		return err
	}
	if recharge == nil || recharge.Subject != m.BonnieSub || recharge.Application != h.points.RechargeApplication() ||
		m.Delta != recharge.Terms.PrincipalCredits+recharge.Terms.GiftCredits {
		return errors.New("充值消息与原订单快照不一致")
	}
	data, _ := order["data"].(map[string]any)
	if data["bonnieCreditStatus"] == "credited" {
		return nil
	}
	if data["bonnieCreditStatus"] != "pending" {
		return errors.New("订单尚未确认支付")
	}
	payment, err := recharge.Payment(order)
	if err != nil {
		return err
	}
	ledgerIDs, err := h.points.CreditRecharge(context.Background(), recharge.Subject, orderID, payment)
	if err != nil {
		var problem *bonnie.APIError
		if errors.As(err, &problem) && (problem.Code == "ORDER_REVIEW_REQUIRED" || problem.Code == "PAYMENT_OUTSIDE_WINDOW") {
			return fmt.Errorf("%w: %s", errBonnieOrderReview, problem.Message)
		}
		return err
	}
	return h.Transaction(func(tx *sql.Tx) error {
		order, err := h.store.OrderLocked(tx, orderID, m.UserID)
		if err != nil {
			return err
		}
		return h.store.DeliverBonnieRecharge(tx, order, *recharge, ledgerIDs)
	})
}
