package bonnie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	userIDPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)
	phonePattern  = regexp.MustCompile(`^\+861[3-9][0-9]{9}$`)
)

type Config struct {
	BaseURL        string
	AllowLocalHTTP bool
	ClientID       string
	ClientSecret   string
	SMSSecret      string
}

type Client struct {
	baseURL, clientID, secret, smsSecret string
	http                                 *http.Client
}

type Identity struct {
	ID          string
	MaskedPhone string
	DisplayName string
}

type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string { return e.Message }

func New(config Config) (*Client, error) {
	if config.ClientID == "" && config.ClientSecret == "" && config.SMSSecret == "" {
		return nil, nil
	}
	if config.ClientID == "" || config.ClientSecret == "" {
		return nil, errors.New("Bonnie 直连登录需要应用 ID 和密钥")
	}
	base, err := url.Parse(strings.TrimRight(config.BaseURL, "/"))
	if err != nil || !validOriginURL(config.BaseURL, config.AllowLocalHTTP) || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("invalid BONNIE_BASE_URL")
	}
	if !strings.Contains(base.Hostname(), ".") && !config.AllowLocalHTTP {
		return nil, errors.New("Bonnie API host must be a public HTTPS host")
	}
	return &Client{
		baseURL:  strings.TrimRight(config.BaseURL, "/"),
		clientID: config.ClientID, secret: config.ClientSecret,
		smsSecret: firstNonEmpty(config.SMSSecret, config.ClientSecret),
		http:      &http.Client{Timeout: 8 * time.Second, CheckRedirect: noRedirect},
	}, nil
}

func noRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

func validOriginURL(raw string, allowLocal bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return allowLocal && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
}

func (c *Client) SendPhoneCode(ctx context.Context, phone string) error {
	if !phonePattern.MatchString(phone) {
		return errors.New("请输入正确的手机号")
	}
	return c.request(ctx, "/api/products/v1/sms/send", map[string]string{
		"phoneNumber": phone,
	}, c.smsSecret, "", nil)
}

func (c *Client) LoginPhoneCode(ctx context.Context, phone, code, operationID string) (Identity, error) {
	if !phonePattern.MatchString(phone) || len(code) != 6 {
		return Identity{}, errors.New("请输入正确的手机号和 6 位验证码")
	}
	return c.login(ctx, "/api/products/v1/sms/verify", map[string]string{
		"phoneNumber": phone,
		"code":        code,
	}, c.smsSecret, operationID)
}

func ValidUserID(id string) bool { return userIDPattern.MatchString(id) }

func (c *Client) LoginPassword(ctx context.Context, phone, password string) (Identity, error) {
	if !phonePattern.MatchString(phone) || password == "" || len(password) > 128 {
		return Identity{}, errors.New("请输入正确的手机号和密码")
	}
	return c.login(ctx, "/api/products/v1/login/password", map[string]string{
		"phoneNumber": phone,
		"password":    password,
	}, c.secret, "")
}

func (c *Client) login(ctx context.Context, path string, body any, secret, operationID string) (Identity, error) {
	var result struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := c.request(ctx, path, body, secret, operationID, &result); err != nil {
		return Identity{}, err
	}
	if !userIDPattern.MatchString(result.User.ID) {
		return Identity{}, errors.New("Bonnie 返回的账号身份无效")
	}
	return Identity{ID: result.User.ID}, nil
}

func (c *Client) request(ctx context.Context, path string, body any, secret, operationID string, output any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(c.clientID, secret)
	if operationID != "" {
		req.Header.Set("Idempotency-Key", operationID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("Bonnie 接口暂时不可用")
	}
	defer resp.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var problem struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		_ = decoder.Decode(&problem)
		return bonnieError(resp.StatusCode, firstNonEmpty(problem.Code, problem.Error))
	}
	if output == nil {
		return nil
	}
	if err := decoder.Decode(output); err != nil {
		return errors.New("Bonnie 返回的数据格式无效")
	}
	return nil
}

func bonnieError(status int, code string) error {
	message := "Bonnie 登录失败，请检查手机号和验证码"
	switch code {
	case "INVALID_PHONE_NUMBER":
		status, message = http.StatusBadRequest, "请输入正确的手机号"
	case "INVALID_OTP", "OTP_EXPIRED", "OTP_NOT_FOUND":
		status, message = http.StatusUnauthorized, "验证码错误或已过期，请重新获取"
	case "INVALID_PHONE_NUMBER_OR_PASSWORD":
		status, message = http.StatusUnauthorized, "手机号或密码不正确"
	case "SMS_LOGIN_FORBIDDEN":
		status, message = http.StatusServiceUnavailable, "Bonnie 短信登录未开通，请改用密码登录或联系管理员"
	case "DIRECT_LOGIN_FORBIDDEN":
		status, message = http.StatusServiceUnavailable, "Bonnie 密码登录未开通，请改用验证码登录或联系管理员"
	case "INVALID_CLIENT":
		status, message = http.StatusServiceUnavailable, "Bonnie 登录应用凭据无效，请联系管理员"
	case "SMS_RATE_LIMITED", "LOGIN_RATE_LIMITED", "TOO_MANY_ATTEMPTS":
		status, message = http.StatusTooManyRequests, "请求过于频繁，请稍后重试"
	case "INVALID_ORIGIN":
		status, message = http.StatusForbidden, "Bonnie 接口来源校验失败，请联系管理员配置"
	default:
		if status >= http.StatusInternalServerError {
			message = "Bonnie 接口暂时不可用，请稍后重试"
		}
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	return &APIError{Status: status, Code: code, Message: message}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
