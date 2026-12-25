package bonnie

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ResolveVerifiedPhone delegates an already verified WeChat number using the
// product's app secret. It never sends the WeChat OpenID or either user code.
func (c *Client) ResolveVerifiedPhone(ctx context.Context, userID, phone, appID, expectedSub string, verifiedAt time.Time) (string, error) {
	if !ValidUserID(userID) || !phonePattern.MatchString(phone) || (expectedSub != "" && !ValidUserID(expectedSub)) {
		return "", errors.New("Bonnie 手机号代验参数无效")
	}
	input := struct {
		RequestID   string `json:"request_id"`
		UserID      string `json:"product_user_id"`
		Phone       string `json:"phone"`
		AppID       string `json:"appid"`
		VerifiedAt  int64  `json:"verified_at"`
		ExpectedSub string `json:"expected_sub,omitempty"`
	}{rand.Text(), userID, phone, appID, verifiedAt.Unix(), expectedSub}
	body, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	fields, err := json.Marshal([]any{input.RequestID, userID, phone, appID, input.VerifiedAt, expectedSub})
	if err != nil {
		return "", err
	}
	sub, deferRetry, err := c.sendVerifiedPhone(ctx, body, fields, expectedSub)
	if !deferRetry && PhoneDelegationTemporarilyUnavailable(err) {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			// Same proof and idempotency key; sign again using a fresh nonce.
			sub, _, err = c.sendVerifiedPhone(ctx, body, fields, expectedSub)
		}
	}
	return sub, err
}

func PhoneDelegationTemporarilyUnavailable(err error) bool {
	var api *APIError
	return errors.As(err, &api) && (api.Status == 0 || api.Status == http.StatusTooManyRequests || api.Status >= 500)
}

func (c *Client) sendVerifiedPhone(ctx context.Context, body, fields []byte, expectedSub string) (string, bool, error) {
	const path = "/api/products/identities/resolve"
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := rand.Text()
	message := strings.Join([]string{http.MethodPost, path, c.clientID, timestamp, nonce, string(fields)}, "\n")
	signature := hmac.New(sha256.New, []byte(c.secret))
	_, _ = signature.Write([]byte(message))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return "", true, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bonnie-Client-Id", c.clientID)
	req.Header.Set("X-Bonnie-Timestamp", timestamp)
	req.Header.Set("X-Bonnie-Nonce", nonce)
	req.Header.Set("X-Bonnie-Signature", hex.EncodeToString(signature.Sum(nil)))
	resp, err := c.http.Do(req)
	if err != nil {
		return "", false, &APIError{Message: "Bonnie 手机号代验暂不可用"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode == http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "", &APIError{Status: resp.StatusCode, Message: "Bonnie 手机号代验失败"}
	}
	var result struct {
		Sub      string `json:"sub"`
		Verified bool   `json:"phone_verified"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result) != nil || !result.Verified || !ValidUserID(result.Sub) {
		return "", true, errors.New("Bonnie 未返回已验证的账号身份")
	}
	if expectedSub != "" && expectedSub != result.Sub {
		return "", true, &APIError{Status: http.StatusConflict, Message: "Bonnie 账号关联冲突"}
	}
	return result.Sub, false, nil
}
