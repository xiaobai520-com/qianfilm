package bonnie

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type RechargePackage struct {
	Collector      string `json:"collector"`
	Channel        string `json:"channel"`
	MerchantID     string `json:"merchantId"`
	PackageVersion string `json:"packageVersion"`
	AmountCents    int    `json:"amountCents"`
	Currency       string `json:"currency"`
}

type RechargeTerms struct {
	RechargePackage
	PrincipalCredits    int   `json:"principalCredits"`
	GiftCredits         int   `json:"giftCredits"`
	GiftValiditySeconds int64 `json:"giftValiditySeconds"`

	// v2 quote/bind fields. A snapshot without a QuoteID is a pre-v2 order and
	// is refused at checkout; there is no protocol-1 fallback.
	Mode             string `json:"mode,omitempty"`
	PackageCode      string `json:"packageCode,omitempty"`
	QuoteID          string `json:"quoteId,omitempty"`
	QuoteRevision    string `json:"quoteRevision,omitempty"`
	QuoteExpiresAt   int64  `json:"quoteExpiresAt,omitempty"`
	PaymentExpiresAt int64  `json:"paymentExpiresAt,omitempty"`
}

type RechargeQuoteRequest struct {
	ProtocolVersion int    `json:"protocolVersion"`
	Mode            string `json:"mode"`
	PackageCode     string `json:"packageCode,omitempty"`
	AmountCents     int    `json:"amountCents,omitempty"`
	Collector       string `json:"collector"`
	Channel         string `json:"channel"`
	MerchantID      string `json:"merchantId"`
}

func (c *PointsClient) RechargeApplication() string {
	if !c.Enabled() {
		return ""
	}
	return c.baseURL + "#" + c.clientID
}

// QuoteRecharge asks Bonnie's v2 pricing endpoint for the terms of a fixed
// package or an amount-based purchase. A quote is not payable until it is
// bound to an order with BindRecharge.
func (c *PointsClient) QuoteRecharge(ctx context.Context, sub string, req RechargeQuoteRequest, key string) (RechargeTerms, error) {
	if req.ProtocolVersion != 2 {
		return RechargeTerms{}, errors.New("Bonnie 充值报价协议版本无效")
	}
	if req.Mode != "package" && req.Mode != "usage" {
		return RechargeTerms{}, errors.New("Bonnie 充值报价模式无效")
	}
	if req.Collector == "" || req.Channel == "" || req.MerchantID == "" {
		return RechargeTerms{}, errors.New("Bonnie 充值报价缺少收款信息")
	}
	if req.Mode == "package" && req.PackageCode == "" {
		return RechargeTerms{}, errors.New("Bonnie 固定套餐缺少套餐编码")
	}
	if req.Mode == "usage" && req.AmountCents <= 0 {
		return RechargeTerms{}, errors.New("Bonnie 按量报价缺少金额")
	}
	var result map[string]any
	if err := c.walletRequest(ctx, http.MethodPost, sub, "/external-recharge/quote", key, req, &result); err != nil {
		return RechargeTerms{}, err
	}
	return parseRechargeQuote(result, req)
}

// BindRecharge locks a quote to the order. The returned paymentExpiresAt is the
// deadline for starting the cashier payment.
func (c *PointsClient) BindRecharge(ctx context.Context, sub, orderID string, terms RechargeTerms) (RechargeTerms, error) {
	if strings.TrimSpace(terms.QuoteID) == "" {
		return terms, errors.New("Bonnie 充值订单缺少报价编号")
	}
	var result map[string]any
	path := "/external-recharge/orders/" + url.PathEscape(orderID) + "/bind"
	key := "recharge-bind:" + orderID + ":" + terms.QuoteID
	if err := c.walletRequest(ctx, http.MethodPost, sub, path, key, map[string]string{"quoteId": terms.QuoteID}, &result); err != nil {
		return terms, err
	}
	return parseRechargeBinding(result, terms)
}

func (c *PointsClient) RechargeOrder(ctx context.Context, sub, orderID string) (map[string]any, error) {
	var result map[string]any
	path := "/external-recharge/orders/" + url.PathEscape(orderID)
	if err := c.walletRequest(ctx, http.MethodGet, sub, path, "", nil, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func parseRechargeQuote(result map[string]any, req RechargeQuoteRequest) (RechargeTerms, error) {
	quote := result
	if nested, ok := result["quote"].(map[string]any); ok {
		quote = nested
	}
	quoteID := jsonString(directValue(quote, "quoteId"))
	if quoteID == "" {
		quoteID = jsonString(findJSONValue(result, "quoteId"))
	}
	if quoteID == "" {
		return RechargeTerms{}, errors.New("Bonnie 报价缺少报价编号")
	}
	amount, ok := jsonInt(directValue(quote, "amountCents"))
	if !ok || amount <= 0 {
		if amount, ok = jsonInt(findJSONValue(result, "amountCents")); !ok || amount <= 0 {
			return RechargeTerms{}, errors.New("Bonnie 报价缺少金额")
		}
	}
	currency := jsonString(directValue(quote, "currency"))
	if currency == "" {
		currency = "CNY"
	}
	if currency != "CNY" {
		return RechargeTerms{}, errors.New("Bonnie 报价币种不是人民币")
	}
	principal, hasPrincipal := jsonInt(directValue(quote, "principalCredits"))
	if !hasPrincipal {
		principal, hasPrincipal = jsonInt(findJSONValue(result, "principalCredits"))
	}
	gift, hasGift := jsonInt(directValue(quote, "giftCredits"))
	if !hasGift {
		gift, hasGift = jsonInt(findJSONValue(result, "giftCredits"))
	}
	if !hasPrincipal && !hasGift {
		return RechargeTerms{}, errors.New("Bonnie 报价缺少积分分项")
	}
	if principal < 0 || gift < 0 || principal > 100_000_000 || gift > 100_000_000-principal || principal+gift == 0 {
		return RechargeTerms{}, errors.New("Bonnie 报价积分无效")
	}
	validity, hasValidity := jsonInt64(directValue(quote, "giftValiditySeconds"))
	if !hasValidity {
		validity, _ = jsonInt64(findJSONValue(result, "giftValiditySeconds"))
	}
	if validity < 0 || validity > 315_360_000 {
		return RechargeTerms{}, errors.New("Bonnie 报价赠送有效期无效")
	}
	packageVersion := jsonString(directValue(quote, "packageVersion"))
	if packageVersion == "" {
		packageVersion = jsonString(directValue(quote, "version"))
	}
	if packageVersion == "" {
		packageVersion = jsonString(findJSONValue(result, "packageVersion"))
	}
	if packageVersion == "" {
		packageVersion = req.PackageCode
	}
	if packageVersion == "" {
		return RechargeTerms{}, errors.New("Bonnie 报价缺少套餐版本")
	}
	if code := jsonString(directValue(quote, "packageCode")); code != "" && req.PackageCode != "" && code != req.PackageCode {
		return RechargeTerms{}, errors.New("Bonnie 报价套餐与原商品不一致")
	}
	for key, want := range map[string]string{
		"collector": req.Collector, "channel": req.Channel, "merchantId": req.MerchantID,
	} {
		if got := jsonString(directValue(quote, key)); got != "" && got != want {
			return RechargeTerms{}, errors.New("Bonnie 报价收款信息与原订单不一致")
		}
	}
	expiresAt := jsonMilliseconds(directValue(quote, "expiresAt"))
	if expiresAt == 0 {
		for _, key := range []string{"quoteExpiresAt", "validUntil", "expiresAtMs"} {
			if expiresAt = jsonMilliseconds(directValue(quote, key)); expiresAt > 0 {
				break
			}
		}
	}
	revision := jsonString(directValue(quote, "revision"))
	if revision == "" {
		revision = jsonString(directValue(quote, "revisionId"))
	}
	if revision == "" {
		revision = jsonString(findJSONValue(result, "revision"))
	}
	return RechargeTerms{
		RechargePackage: RechargePackage{
			Collector: req.Collector, Channel: req.Channel, MerchantID: req.MerchantID,
			PackageVersion: packageVersion, AmountCents: amount, Currency: currency,
		},
		PrincipalCredits: principal, GiftCredits: gift, GiftValiditySeconds: validity,
		Mode: req.Mode, PackageCode: req.PackageCode, QuoteID: quoteID,
		QuoteRevision: revision, QuoteExpiresAt: expiresAt,
	}, nil
}

func parseRechargeBinding(result map[string]any, terms RechargeTerms) (RechargeTerms, error) {
	if quoteID := jsonString(findJSONValue(result, "quoteId")); quoteID != "" && quoteID != terms.QuoteID {
		return terms, errors.New("Bonnie 绑定回执与原报价不一致")
	}
	if amount, ok := jsonInt(findJSONValue(result, "amountCents")); ok && amount != terms.AmountCents {
		return terms, errors.New("Bonnie 绑定回执金额与原报价不一致")
	}
	if principal, ok := jsonInt(findJSONValue(result, "principalCredits")); ok && principal != terms.PrincipalCredits {
		return terms, errors.New("Bonnie 绑定回执本金积分与原报价不一致")
	}
	if gift, ok := jsonInt(findJSONValue(result, "giftCredits")); ok && gift != terms.GiftCredits {
		return terms, errors.New("Bonnie 绑定回执赠送积分与原报价不一致")
	}
	if version := jsonString(findJSONValue(result, "packageVersion")); version != "" && version != terms.PackageVersion {
		return terms, errors.New("Bonnie 绑定回执套餐版本与原报价不一致")
	}
	if expires := jsonMilliseconds(findJSONValue(result, "paymentExpiresAt")); expires > 0 {
		terms.PaymentExpiresAt = expires
	}
	return terms, nil
}

// PaymentExpiresAtFromOrder extracts the bound payment deadline from a
// GET /external-recharge/orders/{orderNo} response.
func PaymentExpiresAtFromOrder(result map[string]any) int64 {
	return jsonMilliseconds(findJSONValue(result, "paymentExpiresAt"))
}

func directValue(values map[string]any, key string) any {
	if values == nil {
		return nil
	}
	return values[key]
}

func findJSONValue(value any, key string) any {
	return findJSONValueDepth(value, key, 0)
}

func findJSONValueDepth(value any, key string, depth int) any {
	if value == nil || depth > 6 {
		return nil
	}
	switch current := value.(type) {
	case map[string]any:
		if found, ok := current[key]; ok && found != nil {
			return found
		}
		for _, child := range current {
			if found := findJSONValueDepth(child, key, depth+1); found != nil {
				return found
			}
		}
	case []any:
		for _, child := range current {
			if found := findJSONValueDepth(child, key, depth+1); found != nil {
				return found
			}
		}
	}
	return nil
}

func jsonString(value any) string {
	switch current := value.(type) {
	case string:
		return strings.TrimSpace(current)
	case json.Number:
		return current.String()
	case float64:
		if current == math.Trunc(current) {
			return strconv.FormatInt(int64(current), 10)
		}
		return strconv.FormatFloat(current, 'f', -1, 64)
	case int:
		return strconv.Itoa(current)
	case int64:
		return strconv.FormatInt(current, 10)
	}
	return ""
}

func jsonInt(value any) (int, bool) {
	switch current := value.(type) {
	case float64:
		if current != math.Trunc(current) || current < math.MinInt32 || current > math.MaxInt32 {
			return 0, false
		}
		return int(current), true
	case json.Number:
		parsed, err := strconv.ParseInt(current.String(), 10, 32)
		return int(parsed), err == nil
	case int:
		return current, true
	case int64:
		if current < math.MinInt32 || current > math.MaxInt32 {
			return 0, false
		}
		return int(current), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(current))
		return parsed, err == nil
	}
	return 0, false
}

func jsonInt64(value any) (int64, bool) {
	switch current := value.(type) {
	case float64:
		if current != math.Trunc(current) || current < math.MinInt64 || current > math.MaxInt64 {
			return 0, false
		}
		return int64(current), true
	case json.Number:
		parsed, err := strconv.ParseInt(current.String(), 10, 64)
		return parsed, err == nil
	case int:
		return int64(current), true
	case int64:
		return current, true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(current), 10, 64)
		return parsed, err == nil
	}
	return 0, false
}

func jsonMilliseconds(value any) int64 {
	if milliseconds, ok := jsonInt64(value); ok && milliseconds > 0 {
		if milliseconds < 100_000_000_000 {
			milliseconds *= 1000
		}
		return milliseconds
	}
	if text, ok := value.(string); ok {
		if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(text)); err == nil {
			return parsed.UnixMilli()
		}
	}
	return 0
}

type RechargePayment struct {
	RechargePackage
	QuoteID          string `json:"quoteId,omitempty"`
	PaymentID        string `json:"paymentId"`
	PaidAt           int64  `json:"paidAt"`
	PrincipalCredits int    `json:"principalCredits"`
	GiftCredits      int    `json:"giftCredits"`
	GiftExpiresAt    *int64 `json:"giftExpiresAt"`
}

func (c *PointsClient) CreditRecharge(ctx context.Context, sub, orderID string, payment RechargePayment) ([]string, error) {
	var result struct {
		QuoteID string `json:"quoteId"`
		Order   struct {
			RechargePayment
			OrderNo   string   `json:"orderNo"`
			Kind      string   `json:"orderKind"`
			KindAlt   string   `json:"kind"`
			Status    string   `json:"status"`
			Principal *int     `json:"creditedPrincipal"`
			Gift      int      `json:"creditedGift"`
			LedgerIDs []string `json:"ledgerIds"`
		} `json:"order"`
	}
	path := "/external-recharge/orders/" + url.PathEscape(orderID) + "/credit"
	if err := c.walletRequest(ctx, http.MethodPost, sub, path, "recharge:"+orderID, payment, &result); err != nil {
		return nil, err
	}
	order := result.Order
	principal := payment.PrincipalCredits
	if order.Principal != nil {
		principal = *order.Principal
	}
	kind := order.Kind
	if kind == "" {
		kind = order.KindAlt
	}
	quoteID := order.QuoteID
	if quoteID == "" {
		quoteID = result.QuoteID
	}
	quoteMatches := payment.QuoteID == "" || quoteID == "" || payment.QuoteID == quoteID
	if order.OrderNo != orderID || kind != "external" || order.Status != "credited" ||
		!sameRechargePackage(order.RechargePackage, payment.RechargePackage) || !quoteMatches ||
		order.PaymentID != payment.PaymentID || order.PaidAt != payment.PaidAt ||
		principal != payment.PrincipalCredits || order.Gift != payment.GiftCredits || len(order.LedgerIDs) == 0 {
		return nil, errors.New("Bonnie 返回的充值凭证与原单不一致")
	}
	return order.LedgerIDs, nil
}

func sameRechargePackage(got, want RechargePackage) bool {
	if got.AmountCents != want.AmountCents || got.Currency != want.Currency {
		return false
	}
	for _, pair := range [][2]string{
		{got.Collector, want.Collector}, {got.Channel, want.Channel},
		{got.MerchantID, want.MerchantID}, {got.PackageVersion, want.PackageVersion},
	} {
		if pair[0] != "" && pair[1] != "" && pair[0] != pair[1] {
			return false
		}
	}
	return true
}

type RechargeRefund struct {
	RefundNo        string `json:"refundNo"`
	AmountCents     int    `json:"amountCents"`
	ChannelRefundID string `json:"channelRefundId,omitempty"`
	ConfirmedAt     int64  `json:"confirmedAt,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
	Proof           string `json:"proof,omitempty"`
}

func (c *PointsClient) RefundRecharge(ctx context.Context, sub, orderID, action string, refund RechargeRefund) error {
	states := map[string]string{"reserve": "reserved", "settle": "settled", "release": "released"}
	state, ok := states[action]
	if !ok {
		return errors.New("Bonnie 充值退款操作无效")
	}
	var result struct {
		Order struct {
			OrderNo string `json:"orderNo"`
		} `json:"order"`
		Refund struct {
			RefundNo        string `json:"refundNo"`
			AmountCents     int    `json:"amountCents"`
			Status          string `json:"status"`
			ChannelRefundID string `json:"channelRefundId"`
		} `json:"refund"`
	}
	path := "/external-recharge/orders/" + url.PathEscape(orderID) + "/refunds/" + action
	if err := c.walletRequest(ctx, http.MethodPost, sub, path, "recharge-refund:"+refund.RefundNo+":"+action, refund, &result); err != nil {
		return err
	}
	if result.Order.OrderNo != orderID || result.Refund.RefundNo != refund.RefundNo ||
		result.Refund.AmountCents != refund.AmountCents || result.Refund.Status != state ||
		(action == "settle" && result.Refund.ChannelRefundID != refund.ChannelRefundID) {
		return errors.New("Bonnie 返回的充值退款凭证与原单不一致")
	}
	return nil
}
