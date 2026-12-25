package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/bonnie"
)

var wechatOpenIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)

type miniPhoneClient struct {
	appID, secret string
	client        http.Client
	mu            sync.Mutex
	token         string
	expires       time.Time
}

func (h *AuthHandler) SetMiniPhone(appID, secret string) {
	if appID != "" && secret != "" {
		h.miniPhone = newMiniPhoneClient(appID, secret)
	}
}

func newMiniPhoneClient(appID, secret string) *miniPhoneClient {
	return &miniPhoneClient{appID: appID, secret: secret, client: http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (w *miniPhoneClient) post(ctx context.Context, path string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.weixin.qq.com"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(output) == nil {
			return nil
		}
	}
	return apperr.WithStatus(http.StatusBadGateway, "微信授权服务暂不可用，请稍后重试")
}

func (w *miniPhoneClient) accessToken(ctx context.Context, rejected string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.token != "" && w.token != rejected && time.Now().Before(w.expires) {
		return w.token, nil
	}
	var reply struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
		ErrCode int    `json:"errcode"`
	}
	params := map[string]any{
		"grant_type": "client_credential", "appid": w.appID, "secret": w.secret,
	}
	if rejected != "" {
		params["force_refresh"] = true
	}
	err := w.post(ctx, "/cgi-bin/stable_token", params, &reply)
	if err != nil {
		return "", err
	}
	if reply.ErrCode != 0 || reply.Token == "" || reply.Expires <= 0 {
		return "", apperr.WithStatus(http.StatusServiceUnavailable, "微信手机号登录未就绪，请使用其他登录方式")
	}
	w.token = reply.Token
	w.expires = time.Now().Add(time.Duration(reply.Expires)*time.Second - time.Minute)
	return w.token, nil
}

func (w *miniPhoneClient) phone(ctx context.Context, code string) (string, error) {
	rejected := ""
	for attempt := 0; attempt < 2; attempt++ {
		token, err := w.accessToken(ctx, rejected)
		if err != nil {
			return "", err
		}
		var reply struct {
			ErrCode int `json:"errcode"`
			Info    struct {
				Phone     string `json:"purePhoneNumber"`
				Country   string `json:"countryCode"`
				Watermark struct {
					AppID string `json:"appid"`
				} `json:"watermark"`
			} `json:"phone_info"`
		}
		if err := w.post(ctx, "/wxa/business/getuserphonenumber?access_token="+url.QueryEscape(token), map[string]string{"code": code}, &reply); err != nil {
			return "", err
		}
		if reply.ErrCode == 40001 || reply.ErrCode == 42001 {
			rejected = token
			continue
		}
		if reply.ErrCode != 0 || reply.Info.Phone == "" || reply.Info.Watermark.AppID != w.appID || reply.Info.Country != "86" {
			return "", apperr.New("微信未返回有效的中国大陆手机号，请重新授权或使用其他登录方式")
		}
		return reply.Info.Phone, nil
	}
	return "", apperr.WithStatus(http.StatusBadGateway, "微信授权服务暂不可用，请稍后重试")
}

func (w *miniPhoneClient) openID(ctx context.Context, code string) (string, error) {
	query := url.Values{"appid": {w.appID}, "secret": {w.secret}, "js_code": {code}, "grant_type": {"authorization_code"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.weixin.qq.com/sns/jscode2session?"+query.Encode(), nil)
	if err != nil {
		return "", apperr.New("微信登录凭证格式不正确")
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return "", apperr.WithStatus(http.StatusBadGateway, "微信登录服务暂不可用")
	}
	defer resp.Body.Close()
	var reply struct {
		OpenID  string `json:"openid"`
		ErrCode int    `json:"errcode"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&reply) != nil {
		return "", apperr.WithStatus(http.StatusBadGateway, "微信登录服务暂不可用")
	}
	if reply.ErrCode != 0 || !wechatOpenIDPattern.MatchString(reply.OpenID) {
		return "", apperr.New("微信登录凭证已失效，请重新授权")
	}
	return reply.OpenID, nil
}

func (h *AuthHandler) WechatPhoneLogin(c *gin.Context) {
	if h.miniPhone == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "微信手机号登录未配置，请使用其他登录方式"))
		return
	}
	if h.bonnie == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "Bonnie 账号关联未配置，暂无法微信登录"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		LoginCode string `json:"loginCode"`
		PhoneCode string `json:"phoneCode"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || len(input.LoginCode) > 256 || len(input.PhoneCode) > 256 ||
		strings.TrimSpace(input.LoginCode) == "" || strings.TrimSpace(input.PhoneCode) == "" {
		apperr.Fail(c, apperr.New("请先授权微信手机号"))
		return
	}
	ip := c.ClientIP()
	if err := h.svc.CheckLoginAttempts(ip); err != nil {
		apperr.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	openID, err := h.miniPhone.openID(ctx, input.LoginCode)
	if err != nil {
		h.svc.RecordLoginFailure(ip)
		apperr.Fail(c, err)
		return
	}
	phone, err := h.miniPhone.phone(ctx, input.PhoneCode)
	if err != nil {
		h.svc.RecordLoginFailure(ip)
		apperr.Fail(c, err)
		return
	}
	verifiedAt := time.Now()
	phone, err = auth.NormalizePhone(phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	user, err := h.svc.ResolveWechatMiniAccount(ctx, h.miniPhone.appID, openID, phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	expectedSub := ""
	if user.BonnieSub != nil {
		expectedSub = *user.BonnieSub
	}
	sub, err := h.bonnie.ResolveVerifiedPhone(ctx, user.ID, "+86"+phone, h.miniPhone.appID, expectedSub, verifiedAt)
	if err != nil {
		var upstream *bonnie.APIError
		if errors.As(err, &upstream) {
			log.Printf("[auth] Bonnie phone delegation returned HTTP %d", upstream.Status)
			if upstream.Status == http.StatusConflict {
				apperr.Fail(c, apperr.Conflict("Bonnie 账号关联冲突，请联系管理员核对原账号"))
				return
			}
		}
		if !bonnie.PhoneDelegationTemporarilyUnavailable(err) || ctx.Err() != nil {
			apperr.Fail(c, apperr.WithStatus(http.StatusBadGateway, "Bonnie 账号关联未成功，请稍后重试"))
			return
		}
	} else {
		user, err = h.svc.LinkWechatMiniBonnie(ctx, user.ID, sub, phone)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	h.svc.ClearLoginAttempts(ip)
	token, csrf, err := h.svc.SignMiniSession(user, h.miniPhone.appID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	resp := h.flags()
	resp["enabled"], resp["csrf"], resp["user"], resp["token"] = true, csrf, h.userPayload(user), token
	c.JSON(http.StatusOK, resp)
}
