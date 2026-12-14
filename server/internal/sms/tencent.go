// Package sms 腾讯云短信（SMS 2021-01-11）的最小实现。
//
// 为什么不用官方 SDK：
//
//	官方 tencentcloud-sdk-go 会把整个云产品集合拖进来（几十个包、编译时间翻倍、
//	二进制从 19MB 涨到 40MB+），而我们只用 SendSms 一个接口。
//	TC3-HMAC-SHA256 签名规范是固定的，手写比引依赖更可控，也便于排查
//	「签名不匹配」这类问题（错误码会直接说明是哪一步的哈希不对）。
//
// 未配置 SMS_SECRET_ID / SMS_SECRET_KEY 时 Enabled() 为 false，
// 发码接口会明确回「短信服务未配置」，而不是静默失败让用户等一个永远收不到的码。
package sms

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// endpoint 腾讯云短信的固定入口（不带 https://，签名里的 host 必须与它一致）。
	endpoint = "sms.tencentcloudapi.com"
	// service / version / algorithm 写死在签名规范里，不可配置。
	service   = "sms"
	version   = "2021-01-11"
	algorithm = "TC3-HMAC-SHA256"
)

// Config 短信通道配置，全部来自环境变量。
type Config struct {
	SecretID   string
	SecretKey  string
	SdkAppID   string // 短信应用 ID（1400xxxxxx）
	SignName   string // 已审核通过的短信签名
	TemplateID string // 验证码模板 ID
	Region     string // 默认 ap-guangzhou
}

// Client 短信客户端。零值不可用，用 New 构造。
type Client struct {
	cfg  Config
	http *http.Client
}

func New(cfg Config) *Client {
	if cfg.Region == "" {
		cfg.Region = "ap-guangzhou"
	}
	return &Client{cfg: cfg, http: &http.Client{Timeout: 10 * time.Second}}
}

// Enabled 配置是否齐全。缺任何一项都算未配置 —— 少一项必然发不出去，
// 提前判掉比让腾讯云回「参数错误」更好定位。
func (c *Client) Enabled() bool {
	if c == nil {
		return false
	}
	return c.cfg.SecretID != "" && c.cfg.SecretKey != "" &&
		c.cfg.SdkAppID != "" && c.cfg.SignName != "" && c.cfg.TemplateID != ""
}

// SendCode 发送验证码短信。
//
// 模板参数只传一个 code：腾讯云验证码模板通常是
// 「您的验证码为{1}，5分钟内有效，请勿泄露给他人。」这种单变量形态。
// 如果实际模板需要多个变量，改这里传 slice 即可。
func (c *Client) SendCode(ctx context.Context, phone, code string) error {
	if !c.Enabled() {
		return fmt.Errorf("短信服务未配置")
	}
	payload := map[string]any{
		"SmsSdkAppId":      c.cfg.SdkAppID,
		"SignName":         c.cfg.SignName,
		"TemplateId":       c.cfg.TemplateID,
		"TemplateParamSet": []string{code},
		"PhoneNumberSet":   []string{"+86" + phone},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	ts := time.Now().Unix()
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")

	// ---- 1. 拼接规范请求串 ----
	// 头部只签 content-type 与 host 两个（腾讯云要求，多签反而会不一致）。
	canonicalHeaders := "content-type:application/json; charset=utf-8\nhost:" + endpoint + "\n"
	signedHeaders := "content-type;host"
	hashedPayload := sha256Hex(body)
	canonicalRequest := strings.Join([]string{
		http.MethodPost, "/", "", canonicalHeaders, signedHeaders, hashedPayload,
	}, "\n")

	// ---- 2. 拼接待签名字符串 ----
	credentialScope := date + "/" + service + "/tc3_request"
	stringToSign := strings.Join([]string{
		algorithm, strconv.FormatInt(ts, 10), credentialScope, sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	// ---- 3. 逐级派生签名密钥 ----
	secretDate := hmacSHA256([]byte("TC3"+c.cfg.SecretKey), date)
	secretService := hmacSHA256(secretDate, service)
	secretSigning := hmacSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(secretSigning, stringToSign))

	authorization := algorithm + " Credential=" + c.cfg.SecretID + "/" + credentialScope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature

	// ---- 4. 发请求 ----
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", authorization)
	req.Header.Set("X-TC-Action", "SendSms")
	req.Header.Set("X-TC-Version", version)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-TC-Region", c.cfg.Region)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("短信网关不可达: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	var out struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
			SendStatusSet []struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"SendStatusSet"`
			RequestID string `json:"RequestId"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("短信网关返回无法解析（HTTP %d）", resp.StatusCode)
	}
	r := out.Response
	if r.Error != nil {
		// 原样透出腾讯云的错误码与描述：签名错误、模板不存在、手机号格式错
		// 都靠这两段文字区分，包成「发送失败」等于把线索全吃掉。
		return fmt.Errorf("短信发送失败（%s）：%s", r.Error.Code, r.Error.Message)
	}
	// SendSms 是「部分成功」语义：整体 code 为 Ok 时仍要逐条看 SendStatusSet。
	for _, s := range r.SendStatusSet {
		if s.Code != "Ok" {
			return fmt.Errorf("短信发送失败（%s）：%s", s.Code, s.Message)
		}
	}
	return nil
}

// sha256Hex 对任意内容求 sha256 的十六进制串。
// 签名过程中的每一步哈希都必须是小写 hex，大写会导致 Signature 不匹配。
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}
