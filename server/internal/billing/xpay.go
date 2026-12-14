package billing

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"qianfilm/internal/apperr"
)

const XpayNotifyRoute = "/billing/xpay/notify"

// 微信小程序虚拟支付（米大师 xpay）。
//
// 小程序内卖积分、会员属于虚拟商品，微信要求走 wx.requestVirtualPayment，
// 普通 JSAPI 商户号即使绑定成功也不能用于这类商品。这里只实现现金道具直购
// （short_series_goods）：后台给每个套餐配置 MP 里已发布的道具 ID，下单时
// 用订单金额做 goodsPrice 校验，避免页面价与道具价不一致。
//
// 三个必须成对出现的凭据（MP → 虚拟支付 → 基本配置）：
//
//	WECHAT_XPAY_OFFER_ID        offerid
//	WECHAT_XPAY_APP_KEY         现网 AppKey（env=0）
//	WECHAT_XPAY_SANDBOX_APP_KEY 沙箱 AppKey（env=1，可留空）
//
// 消息推送（xpay_goods_deliver_notify）还需要：
//
//	WECHAT_XPAY_PUSH_TOKEN      与 MP「开发管理 → 消息推送」里填的 Token 一致
type XpayConfig struct {
	offerID    string
	appKey     string
	sandboxKey string
	env        int
	pushToken  string
	appID      string
	appSecret  string
	client     *http.Client

	tokenMu    sync.Mutex
	token      string
	tokenUntil time.Time
}

func XpayConfigFromEnv(env Env, client *http.Client) *XpayConfig {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	appID, secret := WechatMiniCredentials(env)
	sandbox := 0
	if strings.TrimSpace(env("WECHAT_XPAY_ENV")) == "1" {
		sandbox = 1
	}
	return &XpayConfig{
		offerID:    strings.TrimSpace(env("WECHAT_XPAY_OFFER_ID")),
		appKey:     strings.TrimSpace(env("WECHAT_XPAY_APP_KEY")),
		sandboxKey: strings.TrimSpace(env("WECHAT_XPAY_SANDBOX_APP_KEY")),
		env:        sandbox,
		pushToken:  strings.TrimSpace(env("WECHAT_XPAY_PUSH_TOKEN")),
		appID:      appID,
		appSecret:  secret,
		client:     client,
	}
}

// Ready 表示下单所需的三项都已配置。消息推送 Token 单独判断，不阻塞下单。
func (c *XpayConfig) Ready() bool {
	if c == nil {
		return false
	}
	return c.offerID != "" && c.signingKey() != "" && c.appID != "" && c.appSecret != ""
}

func (c *XpayConfig) Env() int { return c.env }

func (c *XpayConfig) OfferID() string { return c.offerID }

// AppID / 配置状态只用于后台诊断展示，不返回任何密钥值。
func (c *XpayConfig) AppID() string { return c.appID }

func (c *XpayConfig) AppKeyConfigured() bool {
	return c != nil && strings.TrimSpace(c.appKey) != ""
}

func (c *XpayConfig) SandboxKeyConfigured() bool {
	return c != nil && strings.TrimSpace(c.sandboxKey) != ""
}

func (c *XpayConfig) AppSecretConfigured() bool {
	return c != nil && strings.TrimSpace(c.appSecret) != ""
}

func (c *XpayConfig) PushReady() bool {
	return c != nil && c.pushToken != ""
}

func (c *XpayConfig) signingKey() string {
	if c == nil {
		return ""
	}
	if c.env == 1 {
		return c.sandboxKey
	}
	return c.appKey
}

// PaySign 对应 wx.requestVirtualPayment 的 paySig：
// HMAC-SHA256(appKey, "requestVirtualPayment&" + signData)。
func (c *XpayConfig) PaySign(signData string) string {
	return hmacHex(c.signingKey(), "requestVirtualPayment&"+signData)
}

// UserSign 对应 signature：HMAC-SHA256(session_key, signData)。
func (c *XpayConfig) UserSign(signData, sessionKey string) string {
	return hmacHex(sessionKey, signData)
}

func hmacHex(key, message string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

// BuildGoodsSignData 构造道具直购的 signData。
//
// 字段顺序交给 encoding/json：map 会按 key 排序，且同一份字符串同时用于
// paySig / signature 与 wx.requestVirtualPayment，不会因序列化差异验签失败。
func BuildGoodsSignData(offerID, productID, outTradeNo string, amountFen int64, env int, attach string) string {
	payload := map[string]any{
		"offerId":      offerID,
		"buyQuantity":  1,
		"env":          env,
		"currencyType": "CNY",
		"productId":    productID,
		"goodsPrice":   amountFen,
		"outTradeNo":   outTradeNo,
		"attach":       attach,
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// ---------- 服务器 API ----------

type xpayOrder struct {
	OrderID       string `json:"order_id"`
	Status        int    `json:"status"`
	OrderFee      int    `json:"order_fee"`
	PaidFee       int    `json:"paid_fee"`
	OrderType     int    `json:"order_type"`
	WxOrderID     string `json:"wx_order_id"`
	ChannelOrder  string `json:"channel_order_id"`
	WxPayOrderID  string `json:"wxpay_order_id"`
	PaidTime      int64  `json:"paid_time"`
	ProvideTime   int64  `json:"provide_time"`
	PlatformFee   int    `json:"platform_fee_fen"`
	LeftFee       int    `json:"left_fee"`
	RefundFee     int    `json:"refund_fee"`
	BizMeta       string `json:"biz_meta"`
	OrderFeeCents int    `json:"-"`
}

func (c *XpayConfig) accessToken() (string, error) {
	if !c.Ready() {
		return "", apperr.WithStatus(409, "微信虚拟支付尚未配置 OfferID / AppKey / AppSecret")
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.token != "" && time.Now().Before(c.tokenUntil) {
		return c.token, nil
	}
	q := url.Values{}
	q.Set("grant_type", "client_credential")
	q.Set("appid", c.appID)
	q.Set("secret", c.appSecret)
	resp, err := c.client.Get("https://api.weixin.qq.com/cgi-bin/token?" + q.Encode())
	if err != nil {
		return "", apperr.WithStatus(502, "获取微信接口凭据失败")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &out) != nil || out.AccessToken == "" {
		if out.ErrMsg != "" {
			return "", apperr.WithStatus(502, "微信接口凭据获取失败："+out.ErrMsg)
		}
		return "", apperr.WithStatus(502, "微信接口凭据获取失败")
	}
	ttl := out.ExpiresIn
	if ttl <= 60 {
		ttl = 3600
	}
	c.token = out.AccessToken
	c.tokenUntil = time.Now().Add(time.Duration(ttl-120) * time.Second)
	return c.token, nil
}

// QueryOrder 查询现金单状态。status 2/3/4 均表示已付款（2 待发货、3 发货中、4 已发货）。
func (c *XpayConfig) QueryOrder(openid, orderID string) (map[string]any, error) {
	token, err := c.accessToken()
	if err != nil {
		return nil, err
	}
	body := map[string]any{"openid": openid, "env": c.env, "order_id": orderID}
	raw, _ := json.Marshal(body)
	paySig := hmacHex(c.signingKey(), "/xpay/query_order&"+string(raw))
	q := url.Values{}
	q.Set("access_token", token)
	q.Set("pay_sig", paySig)
	resp, err := c.client.Post("https://api.weixin.qq.com/xpay/query_order?"+q.Encode(), "application/json", bytes.NewReader(raw))
	if err != nil {
		return nil, apperr.WithStatus(502, "微信虚拟支付查单失败")
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		ErrCode int        `json:"errcode"`
		ErrMsg  string     `json:"errmsg"`
		Order   *xpayOrder `json:"order"`
	}
	if json.Unmarshal(reply, &out) != nil {
		return nil, apperr.WithStatus(502, "微信虚拟支付查单响应无效")
	}
	if out.ErrCode != 0 {
		if out.ErrCode == 268490002 || out.ErrCode == 268490001 {
			return map[string]any{"state": "pending", "notFound": true}, nil
		}
		return nil, apperr.WithStatus(502, "微信虚拟支付查单失败："+out.ErrMsg)
	}
	if out.Order == nil {
		return map[string]any{"state": "pending", "notFound": true}, nil
	}
	o := out.Order
	if o.OrderID != orderID || (o.OrderType != 0 && o.OrderType != 7) {
		return nil, apperr.WithStatus(502, "微信虚拟支付查单结果与订单不一致")
	}
	paid := o.Status == 2 || o.Status == 3 || o.Status == 4
	if paid && o.PaidTime <= 0 {
		return nil, apperr.WithStatus(http.StatusBadGateway, "微信虚拟支付未返回真实付款时间，请稍后查询原订单")
	}
	amount := o.OrderFee
	if o.PaidFee > 0 {
		amount = o.PaidFee
	}
	transactionID := o.WxPayOrderID
	if transactionID == "" {
		transactionID = o.ChannelOrder
	}
	if transactionID == "" {
		transactionID = o.WxOrderID
	}
	if transactionID == "" {
		transactionID = o.OrderID
	}
	state := "pending"
	if paid {
		state = "paid"
	}
	closed := o.Status == 6 || o.Status == 5 || o.Status == 7 || o.Status == 8
	return map[string]any{
		"channel": "wechat", "orderId": o.OrderID, "eventId": "xpay:" + o.OrderID,
		"transactionId": transactionID, "amountFen": amount, "currency": "CNY",
		"state": state, "closed": closed, "paidAt": o.PaidTime * 1000,
	}, nil
}

// ---------- 消息推送 ----------

type XpayPush struct {
	Event      string `xml:"Event" json:"Event"`
	OpenID     string `xml:"OpenId" json:"OpenId"`
	OutTradeNo string `xml:"OutTradeNo" json:"OutTradeNo"`
	Env        int    `xml:"Env" json:"Env"`
	GoodsInfo  struct {
		ProductID string `xml:"ProductId" json:"ProductId"`
		Quantity  int    `xml:"Quantity" json:"Quantity"`
	} `xml:"GoodsInfo" json:"GoodsInfo"`
}

// ParsePush 兼容 JSON 与 XML 两种推送格式（MP 后台可配）。
func (c *XpayConfig) ParsePush(raw []byte) (XpayPush, error) {
	var out XpayPush
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return out, apperr.WithStatus(400, "推送内容为空")
	}
	if trimmed[0] == '<' {
		if err := xml.Unmarshal(trimmed, &out); err != nil {
			return out, apperr.WithStatus(400, "推送 XML 无法解析")
		}
		return out, nil
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return out, apperr.WithStatus(400, "推送 JSON 无法解析")
	}
	return out, nil
}

// VerifyPush 校验 MP 消息推送签名：sha1(sort(token,timestamp,nonce) 拼接)。
func (c *XpayConfig) VerifyPush(signature, timestamp, nonce string) bool {
	if !c.PushReady() || signature == "" || timestamp == "" || nonce == "" {
		return false
	}
	parts := []string{c.pushToken, timestamp, nonce}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return hmac.Equal([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(signature)))
}

// XpayAck 按推送格式回复。ErrCode=0 微信即停止重试。
func XpayAck(xmlRequest bool, errCode int, message string) (string, string) {
	if xmlRequest {
		return "application/xml", fmt.Sprintf("<xml><ErrCode>%d</ErrCode><ErrMsg><![CDATA[%s]]></ErrMsg></xml>", errCode, message)
	}
	raw, _ := json.Marshal(map[string]any{"ErrCode": errCode, "ErrMsg": message})
	return "application/json", string(raw)
}
