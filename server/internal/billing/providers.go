package billing

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
)

// Env 环境变量读取（os.Getenv 的可注入形态）。
type Env func(string) string

// PaymentProvider 支付渠道接口（对齐 providers.mjs 的 channel 对象）。
type PaymentProvider interface {
	Channel() string
	Modes() []string
	Sandbox() bool
	Probe() (map[string]any, error)
	Checkout(order map[string]any, mode, ip, openid string) (map[string]any, error)
	Query(order map[string]any) (map[string]any, error)
	Close(order map[string]any) error
	Refund(order map[string]any, refund map[string]any) (map[string]any, error)
	QueryRefund(refund map[string]any) (map[string]any, error)
	Notify(headers map[string]string, raw string) (map[string]any, error)
}

// PaymentOrigin 对齐 paymentOrigin()：校验并规范化回调源地址。
func PaymentOrigin(env Env, basePath string) (string, error) {
	raw := env("PAYMENT_PUBLIC_ORIGIN")
	if raw == "" {
		raw = env("PUBLIC_ORIGIN")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return "", apperr.New("支付回调必须配置 HTTPS 站点地址")
	}
	return u.Scheme + "://" + u.Host + basePath, nil
}

func file(env Env, key string) string {
	raw, err := os.ReadFile(env(key))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func requiredEnv(env Env, keys ...string) bool {
	for _, k := range keys {
		if strings.TrimSpace(env(k)) == "" {
			return false
		}
	}
	return true
}

// ---- 微信支付 API v3 ----

type wechatProvider struct {
	env        Env
	base       string
	appid      string
	miniAppID  string
	mchid      string
	serialNo   string
	platformID string
	privateKey *rsa.PrivateKey
	publicKey  *rsa.PublicKey
	apiKey     []byte
	client     *http.Client
	modes      []string
}

func createWechat(env Env, basePath string, client *http.Client) (PaymentProvider, error) {
	keys := []string{"WECHAT_APP_ID", "WECHAT_MCH_ID", "WECHAT_SERIAL_NO", "WECHAT_PRIVATE_KEY_FILE",
		"WECHAT_PLATFORM_KEY_ID", "WECHAT_PLATFORM_PUBLIC_KEY_FILE", "WECHAT_API_V3_KEY_FILE"}
	if !requiredEnv(env, keys...) {
		return nil, nil
	}
	privPEM, err := normalizePaymentKey(file(env, "WECHAT_PRIVATE_KEY_FILE"), "private")
	if err != nil {
		return nil, err
	}
	pubPEM, err := normalizePaymentKey(file(env, "WECHAT_PLATFORM_PUBLIC_KEY_FILE"), "public")
	if err != nil {
		return nil, err
	}
	apiKey := []byte(file(env, "WECHAT_API_V3_KEY_FILE"))
	if len(apiKey) != 32 {
		return nil, apperr.New("微信 API v3 密钥必须为 32 字节")
	}
	base, err := PaymentOrigin(env, basePath)
	if err != nil {
		return nil, err
	}
	privKey, _ := parseRSAPrivate(privPEM)
	pubKey, _ := parseRSAPublic(pubPEM)
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	miniAppID, miniSecret := WechatMiniCredentials(env)
	return &wechatProvider{
		env: env, base: base, appid: env("WECHAT_APP_ID"), mchid: env("WECHAT_MCH_ID"),
		serialNo: env("WECHAT_SERIAL_NO"), platformID: env("WECHAT_PLATFORM_KEY_ID"),
		privateKey: privKey, publicKey: pubKey, apiKey: apiKey, client: client,
		miniAppID: miniAppID, modes: wechatModes(env, miniSecret != ""),
	}, nil
}

// NotifyPrefix 支付回调所在的 API 前缀，取自 apipath.Prefix（与 router 的 Group 同源）。
//
// 原版 Node 把 API 挂在 /api，v2 为了和老站同机共存改成了 /qianapi，但下面拼
// notify_url 的字符串是从原版照抄的 "/api/billing/notify/..." —— 结果微信/支付宝
// 的回调打到 https://<域名>/api/billing/notify/wechat，这个路径 v2 根本没有，
// 反向代理也只会回 index.html 或 404。表现就是：钱付了、订单永远停在「待支付」、
// 积分永远不到账，而且后台 billing_webhook_logs 一条记录都没有（因为请求根本没进后端）。
const NotifyPrefix = apipath.Prefix

// NotifyPath 某渠道的回调路径（不含域名），例如 /qianapi/billing/notify/wechat。
func NotifyPath(channel string) string {
	return apipath.Join("/billing/notify/" + channel)
}

// WechatCallbackPath 微信 OAuth 授权回调路径（GET，公开）。
func WechatCallbackPath() string {
	return apipath.Join("/billing/wechat-callback")
}

func AlipayReturnPath() string {
	return apipath.Join("/billing/alipay-return")
}

func parseRSAPrivate(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("bad pem")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		return k.(*rsa.PrivateKey), nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func parseRSAPublic(pemStr string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("bad pem")
	}
	if k, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		return k.(*rsa.PublicKey), nil
	}
	return x509.ParsePKCS1PublicKey(block.Bytes)
}

func (w *wechatProvider) Channel() string { return "wechat" }
func (w *wechatProvider) Modes() []string { return w.modes }
func (w *wechatProvider) Sandbox() bool   { return false }

func (w *wechatProvider) sign(method, path, body string) (string, string, string) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := randHex(16)
	msg := method + "\n" + path + "\n" + ts + "\n" + nonce + "\n" + body + "\n"
	hashed := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, w.privateKey, crypto.SHA256, hashed[:])
	if err != nil {
		return "", "", ""
	}
	return ts, nonce, base64.StdEncoding.EncodeToString(sig)
}

func (w *wechatProvider) request(method, path string, data any) (map[string]any, error) {
	var body string
	if data != nil {
		b, _ := json.Marshal(data)
		body = string(b)
	}
	ts, nonce, signature := w.sign(method, path, body)
	req, err := http.NewRequest(method, "https://api.mch.weixin.qq.com"+path, bytes.NewBufferString(body))
	if err != nil {
		return nil, apperr.WithStatus(502, "微信支付请求未成功，请查询订单后重试")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf(`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`,
		w.mchid, nonce, ts, w.serialNo, signature))
	req.Header.Set("Wechatpay-Serial", w.platformID)
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, apperr.WithStatus(502, "微信支付请求未成功，请查询订单后重试")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err := w.verifyResponse(resp, raw); err != nil {
		return nil, err
	}
	result := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, apperr.WithStatus(502, "微信支付响应无效")
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, wechatError(strOf(result["code"]))
	}
	return result, nil
}

func wechatError(code string) error {
	return apperr.WithCode(http.StatusBadGateway, code, "微信支付请求未成功，请查询订单后重试")
}

func (w *wechatProvider) verifyResponse(resp *http.Response, raw []byte) error {
	ts := resp.Header.Get("Wechatpay-Timestamp")
	nonce := resp.Header.Get("Wechatpay-Nonce")
	serial := resp.Header.Get("Wechatpay-Serial")
	signature := resp.Header.Get("Wechatpay-Signature")
	if len(ts) != 10 || len(nonce) == 0 || len(nonce) > 128 || serial != w.platformID ||
		len(signature) == 0 || strings.HasPrefix(signature, "WECHATPAY/SIGNTEST/") {
		return apperr.WithStatus(401, "微信支付签名验证失败")
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return apperr.WithStatus(401, "微信支付签名验证失败")
	}
	msg := ts + "\n" + nonce + "\n" + string(raw) + "\n"
	hashed := sha256.Sum256([]byte(msg))
	if err := rsa.VerifyPKCS1v15(w.publicKey, crypto.SHA256, hashed[:], sig); err != nil {
		return apperr.WithStatus(401, "微信支付签名验证失败")
	}
	return nil
}

func (w *wechatProvider) Probe() (map[string]any, error) {
	return map[string]any{"connection": "unchecked", "code": ""}, nil
}

func (w *wechatProvider) Checkout(order map[string]any, mode, ip, openid string) (map[string]any, error) {
	if mode == "" {
		mode = "native"
	}
	if !contains(w.modes, mode) {
		return nil, apperr.WithStatus(409, "微信支付方式尚未开通")
	}
	appID := w.appid
	if mode == WechatMiniMode {
		appID = w.miniAppID
		mode = "jsapi"
	}
	od := dataOf(order["data"])
	product, _ := od["product"].(map[string]any)
	if product == nil {
		return nil, apperr.WithStatus(409, "订单商品信息缺失，请重新下单")
	}
	expiresAt := OrderPaymentDeadline(order).UTC().Truncate(time.Second)
	if !time.Now().Before(expiresAt) {
		return nil, apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "订单已过期，请重新下单")
	}
	expires := expiresAt.Format(time.RFC3339)
	payload := map[string]any{
		"appid": appID, "mchid": w.mchid, "description": strOf(product["name"]),
		"out_trade_no": strOf(order["id"]), "time_expire": expires,
		"notify_url": w.base + NotifyPath("wechat"),
		"amount":     map[string]any{"total": intVal(order["total_fen"]), "currency": "CNY"},
	}
	if mode == "h5" {
		payload["scene_info"] = map[string]any{"payer_client_ip": ip, "h5_info": map[string]any{"type": "Wap", "app_name": "QianFilm", "app_url": w.base + "/"}}
	}
	if mode == "jsapi" {
		if openid == "" {
			return nil, apperr.WithStatus(409, "请先在微信中完成授权")
		}
		payload["payer"] = map[string]any{"openid": openid}
	}
	result, err := w.request("POST", "/v3/pay/transactions/"+mode, payload)
	if err != nil {
		return nil, err
	}
	if mode == "native" {
		codeURL := strOf(result["code_url"])
		if !strings.HasPrefix(codeURL, "weixin://wxpay/") {
			return nil, apperr.WithStatus(502, "微信支付二维码无效")
		}
		qr := qrDataURL(codeURL)
		return map[string]any{"type": "qr", "qr": qr, "expiresAt": expires}, nil
	}
	if mode == "h5" {
		h5URL := strOf(result["h5_url"])
		u, err := url.Parse(h5URL)
		if err != nil || u.Scheme != "https" || u.Hostname() != "wx.tenpay.com" {
			return nil, apperr.WithStatus(502, "微信支付跳转地址无效")
		}
		return map[string]any{"type": "redirect", "url": u.String(), "expiresAt": expires}, nil
	}
	prepayID := strOf(result["prepay_id"])
	if prepayID == "" {
		return nil, apperr.WithStatus(502, "微信预支付单无效")
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := randHex(16)
	pack := "prepay_id=" + prepayID
	msg := appID + "\n" + ts + "\n" + nonce + "\n" + pack + "\n"
	hashed := sha256.Sum256([]byte(msg))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, w.privateKey, crypto.SHA256, hashed[:])
	return map[string]any{"type": "jsapi", "parameters": map[string]any{
		"appId": appID, "timeStamp": ts, "nonceStr": nonce, "package": pack,
		"signType": "RSA", "paySign": base64.StdEncoding.EncodeToString(sig),
	}, "expiresAt": expires}, nil
}

func (w *wechatProvider) Query(order map[string]any) (map[string]any, error) {
	result, err := w.request("GET", "/v3/pay/transactions/out-trade-no/"+url.PathEscape(strOf(order["id"]))+"?mchid="+url.QueryEscape(w.mchid), nil)
	if err != nil {
		if problem, ok := err.(*apperr.AppError); ok && problem.Code == "ORDER_NOT_EXIST" {
			return map[string]any{"state": "pending", "notFound": true}, nil
		}
		return nil, apperr.WithStatus(http.StatusBadGateway, "暂时无法向微信确认支付结果，请稍后查询原订单")
	}
	p := w.wechatPayment(result, "query:"+strOf(result["transaction_id"]))
	if strOf(p["orderId"]) != strOf(order["id"]) || strOf(result["mchid"]) != w.mchid {
		return nil, apperr.WithStatus(502, "微信订单查询不一致")
	}
	switch strOf(result["trade_state"]) {
	case "CLOSED", "REVOKED":
		p["closed"] = true
	case "SUCCESS", "NOTPAY", "USERPAYING", "PAYERROR", "ACCEPT":
	default:
		return nil, apperr.WithStatus(http.StatusBadGateway, "微信返回了无法确认的订单状态，请联系运营核对原订单")
	}
	return p, nil
}

func (w *wechatProvider) wechatPayment(data map[string]any, eventID string) map[string]any {
	amount, _ := data["amount"].(map[string]any)
	state := "pending"
	paidAt := int64(0)
	if strOf(data["trade_state"]) == "SUCCESS" {
		state = "paid"
		if parsed, err := time.Parse(time.RFC3339, strOf(data["success_time"])); err == nil {
			paidAt = parsed.UnixMilli()
		}
	}
	return map[string]any{
		"channel": "wechat", "orderId": strOf(data["out_trade_no"]), "eventId": eventID,
		"transactionId": strOf(data["transaction_id"]), "amountFen": intVal(amount["total"]),
		"currency": strOf(amount["currency"]), "state": state, "merchantId": w.mchid, "paidAt": paidAt,
	}
}

func (w *wechatProvider) Close(order map[string]any) error {
	_, err := w.request("POST", "/v3/pay/transactions/out-trade-no/"+url.PathEscape(strOf(order["id"]))+"/close", map[string]any{"mchid": w.mchid})
	return err
}

func (w *wechatProvider) Refund(order map[string]any, refund map[string]any) (map[string]any, error) {
	rd := dataOf(refund["data"])
	reason := strOf(rd["reason"])
	if len([]rune(reason)) > 80 {
		reason = string([]rune(reason)[:80])
	}
	payload := map[string]any{
		"out_trade_no": strOf(order["id"]), "out_refund_no": strOf(refund["id"]), "reason": reason,
		"notify_url": w.base + NotifyPath("wechat"),
		"amount":     map[string]any{"refund": intVal(refund["amount_fen"]), "total": intVal(order["total_fen"]), "currency": "CNY"},
	}
	result, err := w.request("POST", "/v3/refund/domestic/refunds", payload)
	if err != nil {
		return nil, err
	}
	return w.wechatRefund(result), nil
}

func (w *wechatProvider) wechatRefund(data map[string]any) map[string]any {
	amount, _ := data["amount"].(map[string]any)
	status := strOf(data["refund_status"])
	if status == "" {
		status = strOf(data["status"])
	}
	state := "processing"
	switch status {
	case "SUCCESS":
		state = "completed"
	case "CLOSED":
		state = "failed"
	case "ABNORMAL":
		state = "review"
	}
	currency := strOf(amount["currency"])
	if currency == "" {
		currency = "CNY"
	}
	return map[string]any{
		"refundId": strOf(data["out_refund_no"]), "orderId": strOf(data["out_trade_no"]),
		"amountFen": intVal(amount["refund"]), "currency": currency, "state": state, "channelRefundId": strOf(data["refund_id"]),
	}
}

func (w *wechatProvider) QueryRefund(refund map[string]any) (map[string]any, error) {
	result, err := w.request("GET", "/v3/refund/domestic/refunds/"+url.PathEscape(strOf(refund["id"])), nil)
	if err != nil {
		return nil, err
	}
	return w.wechatRefund(result), nil
}

func (w *wechatProvider) Notify(headers map[string]string, raw string) (map[string]any, error) {
	ts := headers["Wechatpay-Timestamp"]
	nonce := headers["Wechatpay-Nonce"]
	serial := headers["Wechatpay-Serial"]
	signature := headers["Wechatpay-Signature"]
	if len(ts) != 10 || len(nonce) == 0 || len(nonce) > 128 || serial != w.platformID || signature == "" {
		return nil, apperr.WithStatus(401, "微信支付签名验证失败")
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return nil, apperr.WithStatus(401, "微信支付签名验证失败")
	}
	msg := ts + "\n" + nonce + "\n" + raw + "\n"
	hashed := sha256.Sum256([]byte(msg))
	if err := rsa.VerifyPKCS1v15(w.publicKey, crypto.SHA256, hashed[:], sig); err != nil {
		return nil, apperr.WithStatus(401, "微信支付签名验证失败")
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return nil, apperr.WithStatus(400, "微信支付通知无法验证")
	}
	resource, _ := envelope["resource"].(map[string]any)
	if strOf(resource["algorithm"]) != "AEAD_AES_256_GCM" {
		return nil, apperr.WithStatus(400, "微信支付通知无法验证")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strOf(resource["ciphertext"]))
	if err != nil || len(ciphertext) < 17 {
		return nil, apperr.WithStatus(400, "微信支付通知无法验证")
	}
	block, _ := aes.NewCipher(w.apiKey)
	gcm, _ := cipher.NewGCM(block)
	plaintext, err := gcm.Open(nil, []byte(strOf(resource["nonce"])), ciphertext, []byte(strOf(resource["associated_data"])))
	if err != nil {
		return nil, apperr.WithStatus(400, "微信支付通知无法验证")
	}
	var data map[string]any
	if err := json.Unmarshal(plaintext, &data); err != nil {
		return nil, apperr.WithStatus(400, "微信支付通知无法验证")
	}
	eventType := strOf(envelope["event_type"])
	if eventType == "TRANSACTION.SUCCESS" {
		if strOf(data["mchid"]) != w.mchid {
			return nil, apperr.WithStatus(401, "微信支付商户不匹配")
		}
		return map[string]any{"payment": w.wechatPayment(data, strOf(envelope["id"]))}, nil
	}
	if eventType == "REFUND.SUCCESS" || eventType == "REFUND.CLOSED" || eventType == "REFUND.ABNORMAL" {
		if strOf(data["mchid"]) != "" && strOf(data["mchid"]) != w.mchid {
			return nil, apperr.WithStatus(401, "微信退款商户不匹配")
		}
		return map[string]any{"refund": w.wechatRefund(data)}, nil
	}
	return nil, apperr.WithStatus(400, "不支持的微信支付通知")
}

// ---- 支付宝 ----

type alipayProvider struct {
	env      Env
	base     string
	sandbox  bool
	appID    string
	sellerID string
	privKey  *rsa.PrivateKey
	pubKey   *rsa.PublicKey
	client   *http.Client
}

var alipayTimezone = time.FixedZone("UTC+8", 8*60*60)

const alipayTimeLayout = "2006-01-02 15:04:05"

func createAlipay(env Env, basePath string, client *http.Client) (PaymentProvider, error) {
	if !requiredEnv(env, "ALIPAY_APP_ID", "ALIPAY_SELLER_ID", "ALIPAY_PRIVATE_KEY_FILE", "ALIPAY_PUBLIC_KEY_FILE") {
		return nil, nil
	}
	privPEM, err := normalizePaymentKey(file(env, "ALIPAY_PRIVATE_KEY_FILE"), "private")
	if err != nil {
		return nil, err
	}
	pubPEM, err := normalizePaymentKey(file(env, "ALIPAY_PUBLIC_KEY_FILE"), "public")
	if err != nil {
		return nil, err
	}
	base, err := PaymentOrigin(env, basePath)
	if err != nil {
		return nil, err
	}
	privKey, _ := parseRSAPrivate(privPEM)
	pubKey, _ := parseRSAPublic(pubPEM)
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &alipayProvider{
		env: env, base: base, sandbox: env("ALIPAY_SANDBOX") == "true",
		appID: env("ALIPAY_APP_ID"), sellerID: env("ALIPAY_SELLER_ID"),
		privKey: privKey, pubKey: pubKey, client: client,
	}, nil
}

func (a *alipayProvider) Channel() string { return "alipay" }
func (a *alipayProvider) Modes() []string { return []string{"native", "page", "wap"} }
func (a *alipayProvider) Sandbox() bool   { return a.sandbox }

func (a *alipayProvider) gateway() string {
	if a.sandbox {
		return "https://openapi-sandbox.dl.alipaydev.com/gateway.do"
	}
	return "https://openapi.alipay.com/gateway.do"
}

func (a *alipayProvider) signParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "sign" || params[k] == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteString("&")
		}
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(params[k])
	}
	return sb.String()
}

func (a *alipayProvider) rsa2Sign(content string) string {
	hashed := sha256.Sum256([]byte(content))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, a.privKey, crypto.SHA256, hashed[:])
	return base64.StdEncoding.EncodeToString(sig)
}

func (a *alipayProvider) pageExecute(method string, bizContent map[string]any, extra map[string]string) string {
	biz, _ := json.Marshal(bizContent)
	params := map[string]string{
		"app_id": a.appID, "method": method, "format": "JSON", "charset": "utf-8",
		"sign_type": "RSA2", "timestamp": time.Now().In(alipayTimezone).Format(alipayTimeLayout),
		"version": "1.0", "biz_content": string(biz),
	}
	for k, v := range extra {
		params[k] = v
	}
	content := a.signParams(params)
	params["sign"] = a.rsa2Sign(content)
	vals := url.Values{}
	for k, v := range params {
		vals.Set(k, v)
	}
	return a.gateway() + "?" + vals.Encode()
}

func (a *alipayProvider) call(method string, bizContent map[string]any) (map[string]any, error) {
	biz, _ := json.Marshal(bizContent)
	params := map[string]string{
		"app_id": a.appID, "method": method, "format": "JSON", "charset": "utf-8",
		"sign_type": "RSA2", "timestamp": time.Now().In(alipayTimezone).Format(alipayTimeLayout),
		"version": "1.0", "biz_content": string(biz),
	}
	if method == "alipay.trade.precreate" {
		params["notify_url"] = a.base + NotifyPath("alipay")
	}
	content := a.signParams(params)
	params["sign"] = a.rsa2Sign(content)
	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}
	resp, err := a.client.PostForm(a.gateway(), form)
	if err != nil {
		return nil, apperr.WithStatus(502, "支付宝请求结果不确定，请查询订单后重试")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, apperr.WithStatus(http.StatusBadGateway, "暂时无法向支付宝确认结果，请稍后查询原订单")
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, apperr.WithStatus(http.StatusBadGateway, "支付宝响应格式无效，请稍后查询原订单")
	}
	// 支付宝 API 响应签名覆盖 JSON 对象的原始字节，异步通知则按表单字段验签。
	payload := envelope[strings.ReplaceAll(method, ".", "_")+"_response"]
	if len(payload) == 0 {
		payload = envelope["error_response"]
	}
	var signature string
	if len(payload) == 0 || json.Unmarshal(envelope["sign"], &signature) != nil || !a.verifyRSA2(payload, signature) {
		return nil, apperr.WithStatus(http.StatusBadGateway, "支付宝响应签名验证失败，请联系运营核对")
	}
	var result map[string]any
	if err := json.Unmarshal(payload, &result); err != nil || result == nil {
		return nil, apperr.WithStatus(http.StatusBadGateway, "支付宝响应格式无效，请稍后查询原订单")
	}
	if strOf(result["code"]) != "10000" {
		return nil, apperr.WithCode(http.StatusBadGateway, strOf(result["sub_code"]), "支付宝请求未成功，请查询原订单后重试")
	}
	return result, nil
}

func (a *alipayProvider) verifyRSA2(payload []byte, signature string) bool {
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || len(sig) == 0 {
		return false
	}
	hashed := sha256.Sum256(payload)
	return rsa.VerifyPKCS1v15(a.pubKey, crypto.SHA256, hashed[:], sig) == nil
}

func (a *alipayProvider) verifyNotify(params map[string]any) bool {
	if strOf(params["sign_type"]) != "RSA2" {
		return false
	}
	p := map[string]string{}
	for k, v := range params {
		p[k] = strOf(v)
	}
	signature := p["sign"]
	if a.verifyRSA2([]byte(a.signParams(p)), signature) {
		return true
	}
	delete(p, "sign_type")
	return a.verifyRSA2([]byte(a.signParams(p)), signature)
}

func (a *alipayProvider) Probe() (map[string]any, error) {
	return map[string]any{"connection": "unchecked", "code": ""}, nil
}

func (a *alipayProvider) normalized(data map[string]any) map[string]any {
	state := "pending"
	paidAt := int64(0)
	if strOf(data["trade_status"]) == "TRADE_SUCCESS" || strOf(data["trade_status"]) == "TRADE_FINISHED" {
		state = "paid"
		paymentTime := strOr(strOf(data["gmt_payment"]), strOf(data["send_pay_date"]))
		if parsed, err := time.ParseInLocation(alipayTimeLayout, paymentTime, alipayTimezone); err == nil {
			paidAt = parsed.UnixMilli()
		}
	}
	amountFen := toFen(strOf(data["total_amount"]))
	return map[string]any{
		"channel": "alipay", "orderId": strOf(data["out_trade_no"]),
		"eventId":       strOr(strOf(data["notify_id"]), "query:"+strOf(data["trade_no"])),
		"transactionId": strOf(data["trade_no"]), "amountFen": amountFen, "currency": "CNY", "state": state,
		"closed": strOf(data["trade_status"]) == "TRADE_CLOSED", "merchantId": a.sellerID, "paidAt": paidAt,
	}
}

func strOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func toFen(value string) int {
	if !regexpDigits.MatchString(value) {
		return 0
	}
	parts := strings.SplitN(value, ".", 2)
	whole, _ := strconv.Atoi(parts[0])
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	for len(fraction) < 2 {
		fraction += "0"
	}
	f, _ := strconv.Atoi(fraction[:2])
	return whole*100 + f
}

func (a *alipayProvider) Checkout(order map[string]any, mode, ip, openid string) (map[string]any, error) {
	if mode == "" {
		mode = "page"
	}
	if !contains(a.Modes(), mode) {
		return nil, apperr.New("支付宝支付方式无效")
	}
	od := dataOf(order["data"])
	product, _ := od["product"].(map[string]any)
	if product == nil {
		return nil, apperr.WithStatus(409, "订单商品信息缺失，请重新下单")
	}
	method, productCode := "alipay.trade.page.pay", "FAST_INSTANT_TRADE_PAY"
	if mode == "wap" {
		method, productCode = "alipay.trade.wap.pay", "QUICK_WAP_WAY"
	}
	if mode == "native" {
		method = "alipay.trade.precreate"
	}
	expiresAt := OrderPaymentDeadline(order).Truncate(time.Second)
	if !time.Now().Before(expiresAt) {
		return nil, apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "订单已过期，请重新下单")
	}
	returnURL := a.base + AlipayReturnPath() + "?" + url.Values{"orderId": {strOf(order["id"])}}.Encode()
	biz := map[string]any{
		"out_trade_no": strOf(order["id"]),
		"total_amount": money(intVal(order["total_fen"])), "subject": strOf(product["name"]),
		"time_expire": expiresAt.In(alipayTimezone).Format(alipayTimeLayout),
	}
	if mode != "native" {
		biz["product_code"] = productCode
	}
	if mode == "wap" {
		biz["quit_url"] = returnURL
	}
	if mode == "native" {
		result, err := a.call(method, biz)
		if err != nil {
			return nil, err
		}
		code := strOf(result["qr_code"])
		if code == "" {
			return nil, apperr.WithStatus(502, "支付宝未返回付款二维码")
		}
		return map[string]any{"type": "qr", "qr": qrDataURL(code), "expiresAt": expiresAt.UTC().Format(time.RFC3339Nano)}, nil
	}
	pageURL := a.pageExecute(method, biz, map[string]string{
		"notify_url": a.base + NotifyPath("alipay"), "return_url": returnURL,
	})
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme != "https" || u.Hostname() != func() string {
		if a.sandbox {
			return "openapi-sandbox.dl.alipaydev.com"
		}
		return "openapi.alipay.com"
	}() {
		return nil, apperr.WithStatus(502, "支付宝跳转地址无效")
	}
	return map[string]any{"type": "redirect", "url": u.String(), "expiresAt": expiresAt.UTC().Format(time.RFC3339Nano)}, nil
}

func money(fen int) string {
	return fmt.Sprintf("%d.%02d", fen/100, fen%100)
}

func (a *alipayProvider) Query(order map[string]any) (map[string]any, error) {
	result, err := a.call("alipay.trade.query", map[string]any{"out_trade_no": strOf(order["id"])})
	if err != nil {
		if problem, ok := err.(*apperr.AppError); ok && problem.Code == "ACQ.TRADE_NOT_EXIST" {
			return map[string]any{"state": "pending", "notFound": true}, nil
		}
		return nil, err
	}
	if strOf(result["out_trade_no"]) != strOf(order["id"]) ||
		strOr(strOf(result["seller_id"]), a.sellerID) != a.sellerID ||
		strOr(strOf(result["app_id"]), a.appID) != a.appID {
		return nil, apperr.WithStatus(502, "支付宝订单查询不一致")
	}
	switch strOf(result["trade_status"]) {
	case "WAIT_BUYER_PAY", "TRADE_CLOSED", "TRADE_SUCCESS", "TRADE_FINISHED":
		return a.normalized(result), nil
	default:
		return nil, apperr.WithStatus(http.StatusBadGateway, "支付宝返回了无法确认的订单状态，请稍后查询原订单")
	}
}

func (a *alipayProvider) Close(order map[string]any) error {
	_, err := a.call("alipay.trade.close", map[string]any{"out_trade_no": strOf(order["id"])})
	return err
}

func (a *alipayProvider) Refund(order map[string]any, refund map[string]any) (map[string]any, error) {
	rd := dataOf(refund["data"])
	reason := strOf(rd["reason"])
	if len([]rune(reason)) > 256 {
		reason = string([]rune(reason)[:256])
	}
	result, err := a.call("alipay.trade.refund", map[string]any{
		"out_trade_no": strOf(order["id"]), "out_request_no": strOf(refund["id"]),
		"refund_amount": money(intVal(refund["amount_fen"])), "refund_reason": reason,
	})
	if err != nil {
		return nil, err
	}
	if strOf(result["out_trade_no"]) != strOf(order["id"]) {
		return nil, apperr.WithStatus(502, "支付宝退款订单不一致")
	}
	return map[string]any{
		"refundId": strOf(refund["id"]), "orderId": strOf(order["id"]),
		"amountFen": toFen(strOf(result["refund_fee"])), "currency": "CNY", "state": "completed",
		"channelRefundId": "alipay:" + strOf(refund["id"]),
	}, nil
}

func (a *alipayProvider) QueryRefund(refund map[string]any) (map[string]any, error) {
	result, err := a.call("alipay.trade.fastpay.refund.query", map[string]any{
		"out_trade_no": strOf(refund["order_id"]), "out_request_no": strOf(refund["id"]),
	})
	if err != nil {
		return nil, err
	}
	if strOf(result["out_trade_no"]) != strOf(refund["order_id"]) || strOf(result["out_request_no"]) != strOf(refund["id"]) {
		return nil, apperr.WithStatus(502, "支付宝退款查询不一致")
	}
	state := "processing"
	if strOf(result["refund_status"]) == "REFUND_SUCCESS" {
		state = "completed"
	}
	return map[string]any{
		"refundId": strOf(refund["id"]), "orderId": strOf(refund["order_id"]),
		"amountFen": toFen(strOf(result["refund_amount"])), "currency": "CNY", "state": state,
		"channelRefundId": "alipay:" + strOf(refund["id"]),
	}, nil
}

func (a *alipayProvider) Notify(headers map[string]string, raw string) (map[string]any, error) {
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return nil, apperr.WithStatus(400, "支付宝通知签名或商户验证失败")
	}
	data := map[string]any{}
	for k, v := range vals {
		if len(v) != 1 {
			return nil, apperr.WithStatus(400, "支付宝通知字段重复")
		}
		data[k] = v[0]
	}
	if !a.verifyNotify(data) || strOf(data["app_id"]) != a.appID || (strOf(data["seller_id"]) != "" && strOf(data["seller_id"]) != a.sellerID) {
		return nil, apperr.WithStatus(401, "支付宝通知签名或商户验证失败")
	}
	if strOf(data["trade_status"]) != "TRADE_SUCCESS" && strOf(data["trade_status"]) != "TRADE_FINISHED" {
		return map[string]any{}, nil
	}
	return map[string]any{"payment": a.normalized(data)}, nil
}

// CreatePaymentProviders 对齐 createPaymentProviders()：返回已配置的渠道。
func CreatePaymentProviders(env Env, basePath string, client *http.Client) map[string]PaymentProvider {
	out := map[string]PaymentProvider{}
	if w, err := createWechat(env, basePath, client); err == nil && w != nil {
		out["wechat"] = w
	}
	if a, err := createAlipay(env, basePath, client); err == nil && a != nil {
		out["alipay"] = a
	}
	return out
}

var regexpDigits = regexp.MustCompile(`^\d{1,8}(?:\.\d{1,2})?$`)

// qrDataURL 对齐 QRCode.toDataURL：生成二维码 PNG 的 data URL。
func qrDataURL(content string) string {
	png, err := qrcode.Encode(content, qrcode.Medium, 256)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}
