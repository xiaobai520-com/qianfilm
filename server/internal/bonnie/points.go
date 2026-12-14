package bonnie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrPointsNotConfigured 表示还没有配置 Bonnie 钱包地址或凭据。
// 本地消息表会保留消息，配置后由补偿循环继续投递。
var ErrPointsNotConfigured = errors.New("Bonnie 积分同步未配置")

// ErrPointsCreditUnsupported 表示本地发生了正向积分变动（退款/赠送），
// 但当前 Bonnie 钱包只有 debit/hold/settle/release 接口，没有直接加积分接口。
var ErrPointsCreditUnsupported = errors.New("Bonnie 钱包不支持直接增加积分")

// PointChange 一次积分变动。目前只同步本地扣分（Delta < 0）。
type PointChange struct {
	UserID     string
	Delta      int
	Balance    int
	Reference  string
	Kind       string
	Note       string
	OccurredAt time.Time
}

// PointsClient 调用 Bonnie 共享积分接口。
//
// 文档契约：
//
//	POST {base}/api/products/v1/wallet/users/{sub}/debits
//	Authorization: Basic client_id:client_secret
//	Idempotency-Key: <reference>:debit
//	{"points": 20, "reference": "job-123"}
//
// 注意 points 是正数；本地 Delta 为负数时取绝对值。
type PointsClient struct {
	baseURL      string
	clientID     string
	clientSecret string
	http         *http.Client
}

func NewPointsClient(baseURL, clientID, clientSecret string) *PointsClient {
	return &PointsClient{
		baseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		clientID: strings.TrimSpace(clientID), clientSecret: strings.TrimSpace(clientSecret),
		http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: noRedirect},
	}
}

func (c *PointsClient) Enabled() bool {
	return c != nil && c.baseURL != "" && c.clientID != "" && c.clientSecret != ""
}

func (c *PointsClient) Sync(ctx context.Context, change PointChange) error {
	if c == nil || !c.Enabled() {
		return ErrPointsNotConfigured
	}
	if strings.TrimSpace(change.UserID) == "" || strings.TrimSpace(change.Reference) == "" {
		return errors.New("Bonnie 积分消息缺少用户或幂等键")
	}
	if change.Delta >= 0 {
		return ErrPointsCreditUnsupported
	}
	return c.walletRequest(ctx, http.MethodPost, change.UserID, "/debits", change.Reference+":debit",
		walletPoints{Points: -change.Delta, Reference: change.Reference}, nil)
}

type DebitReceipt struct {
	LedgerID string `json:"ledgerId"`
	Points   int    `json:"points"`
}

// Debit charges a job once. The reference is also used to return unused credits.
func (c *PointsClient) Debit(ctx context.Context, sub, reference string, points int, note string) (DebitReceipt, error) {
	var receipt DebitReceipt
	payload := struct {
		walletPoints
		Note string `json:"note"`
	}{walletPoints{Points: points, Reference: reference}, note}
	err := c.walletRequest(ctx, http.MethodPost, sub, "/debits", reference+":debit", payload, &receipt)
	if err == nil && (receipt.LedgerID == "" || receipt.Points != points) {
		err = errors.New("Bonnie 返回的扣款凭证无效")
	}
	return receipt, err
}

type WalletBalance struct {
	Available int `json:"totalPoints"`
	Frozen    int `json:"frozen"`
}

// RefundReceipt 是 Bonnie 对原扣款退分的回执。
type RefundReceipt struct {
	LedgerID                string `json:"ledgerId"`
	DebitLedgerID           string `json:"debitLedgerId"`
	Reference               string `json:"reference"`
	Points                  int    `json:"points"`
	RefundedPoints          int    `json:"refundedPoints"`
	AvailableRestoredPoints int    `json:"availableRestoredPoints"`
	ExpiredPoints           int    `json:"expiredPoints"`
	OffsetPoints            int    `json:"offsetPoints"`
}

type WalletEntry struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	DeltaPoints int    `json:"deltaPoints"`
	Note        string `json:"note"`
	CreatedAt   int64  `json:"createdAt"`
}

type WalletLedger struct {
	Items      []WalletEntry `json:"items"`
	NextCursor string        `json:"nextCursor"`
}

type HoldReceipt struct {
	FreezeID     string `json:"freezeId"`
	LedgerID     string `json:"ledgerId"`
	FrozenPoints int    `json:"frozenPoints"`
	ExpiresAt    int64  `json:"expiresAt"`
}

type HoldSettlement struct {
	FreezeID       string `json:"freezeId"`
	LedgerID       string `json:"ledgerId"`
	ChargedPoints  int    `json:"chargedPoints"`
	ReleasedPoints int    `json:"releasedPoints"`
}

type walletPoints struct {
	Points    int    `json:"points"`
	Reference string `json:"reference,omitempty"`
}

type refundBody struct {
	Points    int    `json:"points"`
	Reference string `json:"reference"`
	Note      string `json:"note"`
}

func (c *PointsClient) Balance(ctx context.Context, sub string) (WalletBalance, error) {
	var result struct {
		Balance *WalletBalance `json:"balance"`
	}
	if err := c.walletRequest(ctx, http.MethodGet, sub, "/balance", "", nil, &result); err != nil {
		return WalletBalance{}, err
	}
	if result.Balance == nil || result.Balance.Available < 0 || result.Balance.Frozen < 0 {
		return WalletBalance{}, errors.New("Bonnie 返回的余额无效")
	}
	return *result.Balance, nil
}

func (c *PointsClient) Ledger(ctx context.Context, sub string, limit int, cursor string) (WalletLedger, error) {
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var result WalletLedger
	err := c.walletRequest(ctx, http.MethodGet, sub, "/ledger?"+query.Encode(), "", nil, &result)
	return result, err
}

func (c *PointsClient) Hold(ctx context.Context, sub, reference string, amount int) (HoldReceipt, error) {
	var result HoldReceipt
	err := c.walletRequest(ctx, http.MethodPost, sub, "/holds", reference+":hold",
		walletPoints{Points: amount, Reference: reference}, &result)
	if err == nil && (!ValidUserID(result.FreezeID) || result.LedgerID == "" || result.ExpiresAt <= 0 || result.FrozenPoints != amount) {
		err = errors.New("Bonnie 返回的冻结凭证无效")
	}
	return result, err
}

func (c *PointsClient) FinishHold(ctx context.Context, sub, reference, freezeID string, settle bool, amount int) (HoldSettlement, error) {
	action := "release"
	var body any
	if settle {
		action = "settle"
		body = walletPoints{Points: amount}
	}
	var result HoldSettlement
	err := c.walletRequest(ctx, http.MethodPost, sub, "/holds/"+url.PathEscape(freezeID)+"/"+action,
		reference+":"+action, body, &result)
	if err == nil && (result.FreezeID != freezeID || result.LedgerID == "" ||
		(settle && result.ChargedPoints != amount) || (!settle && result.ReleasedPoints != amount)) {
		err = errors.New("Bonnie 返回的结算凭证无效")
	}
	return result, err
}

// Refund 对原扣款做幂等退分。debitReference 是原扣款业务号，reference 是本次
// 退分业务号（必须稳定且唯一）；HTTP 幂等键由 reference 派生。
func (c *PointsClient) Refund(ctx context.Context, sub, debitReference, reference string, points int, note string) (RefundReceipt, error) {
	if c == nil || !c.Enabled() {
		return RefundReceipt{}, ErrPointsNotConfigured
	}
	debitReference = strings.TrimSpace(debitReference)
	reference = strings.TrimSpace(reference)
	if debitReference == "" || reference == "" {
		return RefundReceipt{}, errors.New("Bonnie 退款消息缺少原扣款或退款单号")
	}
	if points <= 0 {
		return RefundReceipt{}, errors.New("Bonnie 退款积分必须大于 0")
	}
	note = strings.TrimSpace(note)
	if note == "" {
		note = "千影本地退款"
	}
	var result RefundReceipt
	err := c.walletRequest(ctx, http.MethodPost, sub,
		"/debits/"+url.PathEscape(debitReference)+"/refund", reference+":refund",
		refundBody{Points: points, Reference: reference, Note: note}, &result)
	if err != nil {
		return RefundReceipt{}, err
	}
	if result.LedgerID == "" || result.DebitLedgerID == "" || result.Reference != reference ||
		result.Points != points || result.RefundedPoints < points ||
		result.AvailableRestoredPoints < 0 || result.AvailableRestoredPoints > points ||
		result.ExpiredPoints < 0 || result.OffsetPoints < 0 {
		return RefundReceipt{}, errors.New("Bonnie 返回的退款凭证无效")
	}
	return result, nil
}

func (c *PointsClient) walletRequest(ctx context.Context, method, sub, path, key string, payload, output any) error {
	if !c.Enabled() {
		return ErrPointsNotConfigured
	}
	if !ValidUserID(sub) {
		return errors.New("Bonnie 钱包用户身份无效")
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	endpoint := c.baseURL + "/api/products/v1/wallet/users/" + url.PathEscape(sub) + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req.SetBasicAuth(c.clientID, c.clientSecret)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("Bonnie 钱包请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if output != nil {
			return json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(output)
		}
		return nil
	}
	var problem struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&problem)
	message := strings.TrimSpace(problem.Message)
	if message == "" {
		message = strings.TrimSpace(problem.Error)
	}
	if message == "" {
		message = fmt.Sprintf("Bonnie 钱包返回 HTTP %d (%s)", resp.StatusCode, problem.Code)
	}
	return &APIError{Status: resp.StatusCode, Code: problem.Code, Message: message}
}

// ValidatePointsBaseURL 只允许 http(s) 源地址；本地开发允许 localhost。
func ValidatePointsBaseURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return errors.New("BONNIE_WALLET_BASE_URL 无效")
	}
	if u.Path != "" && u.Path != "/" {
		return errors.New("BONNIE_WALLET_BASE_URL 只能是源地址，不能带接口路径")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") {
		return nil
	}
	return errors.New("BONNIE_WALLET_BASE_URL 必须使用 HTTPS")
}
