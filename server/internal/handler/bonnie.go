package handler

import (
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
)

var bonnieCodePattern = regexp.MustCompile(`^[0-9]{6}$`)
var bonnieLoginOperation = regexp.MustCompile(`^[A-Za-z0-9._~-]{16,128}$`)

// nativeAppRequest recognizes packaged app WebViews. They have no stable
// https origin: Android/iOS shells commonly send Origin: null, file:///... or
// a localhost origin, and may still set Sec-Fetch-Site: cross-site. The
// X-Qianfilm-Token-Auth request header remains the client signal; a normal
// browser cannot send it cross-site without a CORS preflight.
func nativeAppRequest(c *gin.Context) bool {
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Qianfilm-Client")), "app") {
		return true
	}
	origin := strings.ToLower(strings.TrimSpace(c.GetHeader("Origin")))
	switch {
	case origin == "null",
		strings.HasPrefix(origin, "file://"),
		strings.HasPrefix(origin, "capacitor://"),
		strings.HasPrefix(origin, "ionic://"),
		strings.HasPrefix(origin, "http://localhost"),
		strings.HasPrefix(origin, "http://127.0.0.1"),
		strings.HasPrefix(origin, "http://[::1]"):
		return true
	}
	ref := strings.ToLower(strings.TrimSpace(c.GetHeader("Referer")))
	if strings.HasPrefix(ref, "file://") || strings.HasPrefix(ref, "capacitor://") || strings.HasPrefix(ref, "ionic://") {
		return true
	}
	ua := strings.ToLower(c.GetHeader("User-Agent"))
	return strings.Contains(ua, "html5plus") || strings.Contains(ua, "uni-app") || strings.Contains(ua, "streamapp")
}

func (h *AuthHandler) rejectBonnieOrigin(c *gin.Context) {
	log.Printf("[auth] 拒绝登录来源 site=%q origin=%q referer=%q ua=%q",
		c.GetHeader("Sec-Fetch-Site"), c.GetHeader("Origin"), c.GetHeader("Referer"), c.GetHeader("User-Agent"))
	apperr.Fail(c, apperr.Forbidden("登录请求来源无效"))
}

func (h *AuthHandler) requireBonnieDirect(c *gin.Context, allowMiniProgram bool) bool {
	c.Header("Cache-Control", "no-store")
	if h.bonnie == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "Bonnie 直连登录未启用"))
		return false
	}
	if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		// The Mini Program and packaged app are cross-site by design. Their
		// token request header is the client signal; a browser login does not
		// send it. Packaged app shells also use file:// / null origins.
		if !allowMiniProgram || !wantsToken(c) {
			h.rejectBonnieOrigin(c)
			return false
		}
		if !nativeAppRequest(c) {
			if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" && origin != "https://servicewechat.com" {
				h.rejectBonnieOrigin(c)
				return false
			}
			if ref := strings.TrimSpace(c.GetHeader("Referer")); ref != "" && !weChatMiniProgramRequest(c) {
				h.rejectBonnieOrigin(c)
				return false
			}
		}
	}
	if !strings.EqualFold(c.ContentType(), "application/json") {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnsupportedMediaType, "登录请求须使用 JSON 格式"))
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	return true
}

func (h *AuthHandler) BonniePhoneCode(c *gin.Context) {
	if !h.requireBonnieDirect(c, true) {
		return
	}
	var body struct {
		Phone     string              `json:"phone"`
		Purpose   string              `json:"purpose"`
		Challenge *smsChallengeAnswer `json:"challenge"`
	}
	if c.ShouldBindJSON(&body) != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	phone, err := auth.NormalizePhone(body.Phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if !h.validateSMSChallenge(c, body.Challenge, phone, "bonnie") {
		return
	}
	purpose := auth.PhonePurposeLogin
	if body.Purpose == auth.PhonePurposeRegister {
		purpose = auth.PhonePurposeRegister
	}
	legacyLink := false
	if purpose == auth.PhonePurposeLogin {
		needs, err := h.svc.LocalAccountNeedsBonnieLink(phone)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		legacyLink = needs
	}
	if !h.requestBonniePhoneCode(c, phone) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "retryAfter": 60, "purpose": purpose, "legacyLinkRequired": legacyLink})
}

func (h *AuthHandler) sendBonniePhoneCode(c *gin.Context, phone, purpose string) {
	if h.requestBonniePhoneCode(c, phone) {
		c.JSON(http.StatusOK, gin.H{"ok": true, "retryAfter": 60, "purpose": purpose})
	}
}

func (h *AuthHandler) requestBonniePhoneCode(c *gin.Context, phone string) bool {
	if err := h.svc.ReserveSMS(c.Request.Context(), phone); err != nil {
		apperr.Fail(c, err)
		return false
	}
	if err := h.bonnie.SendPhoneCode(c.Request.Context(), "+86"+phone); err != nil {
		apperr.Fail(c, bonnieAPIProblem(err))
		return false
	}
	return true
}

func (h *AuthHandler) BonnieLogin(c *gin.Context) {
	h.bonniePhoneLogin(c, nil)
}

func (h *AuthHandler) BonnieLinkPhone(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil || h.svc.IsGuestUser(user.ID) {
		apperr.Fail(c, apperr.Forbidden("请登录正式千影账号后再关联 Bonnie"))
		return
	}
	h.bonniePhoneLogin(c, user)
}

func (h *AuthHandler) bonniePhoneLogin(c *gin.Context, link *model.User) {
	allowMiniProgram := wantsToken(c)
	if link != nil {
		// Linking across sites requires an authenticated Bearer session.
		viaBearer, _ := c.Get("authViaBearer")
		allowMiniProgram = viaBearer == true
	}
	if !h.requireBonnieDirect(c, allowMiniProgram) {
		return
	}
	var body struct {
		Phone       string `json:"phone"`
		Code        string `json:"code"`
		Password    string `json:"password"`
		OperationID string `json:"operationId"`
	}
	if c.ShouldBindJSON(&body) != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	phone, err := auth.NormalizePhone(body.Phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	ip := c.ClientIP()
	if err := h.svc.CheckLoginAttempts(ip); err != nil {
		apperr.Fail(c, err)
		return
	}
	var identity bonnie.Identity
	switch {
	case bonnieCodePattern.MatchString(body.Code) && body.Password == "" && (body.OperationID == "" || bonnieLoginOperation.MatchString(body.OperationID)):
		identity, err = h.bonnie.LoginPhoneCode(c.Request.Context(), "+86"+phone, body.Code, body.OperationID)
	case body.Password != "" && body.Code == "" && len(body.Password) <= 128:
		identity, err = h.bonnie.LoginPassword(c.Request.Context(), "+86"+phone, body.Password)
	default:
		err = apperr.New("请选择短信验证码或密码登录")
	}
	if err != nil {
		var problem *bonnie.APIError
		if errors.As(err, &problem) && problem.Status == http.StatusUnauthorized {
			h.svc.RecordLoginFailure(ip)
			if link != nil {
				apperr.Fail(c, apperr.New(problem.Message))
				return
			}
		}
		apperr.Fail(c, bonnieAPIProblem(err))
		return
	}
	h.svc.ClearLoginAttempts(ip)
	if link != nil {
		user, err := h.svc.LinkBonnieUser(c.Request.Context(), link.ID, identity.ID, phone)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "user": h.userPayload(user)})
		return
	}

	user, _, err := h.svc.BonnieUser(c.Request.Context(), identity, phone, nil)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.respondWithPhoneSession(c, user, http.StatusOK)
}

func (h *AuthHandler) registerBonniePhone(c *gin.Context, body phoneRegisterBody) (*model.User, bool, error) {
	if !h.svc.RegEnabled() {
		return nil, false, apperr.Forbidden("当前站点未开放注册")
	}
	if body.Password != "" {
		if err := auth.ValidateRegistrationPassword(body.Password); err != nil {
			return nil, false, err
		}
	}
	phone, err := auth.NormalizePhone(body.Phone)
	if err != nil {
		return nil, false, err
	}
	code := strings.TrimSpace(body.Code)
	if !bonnieCodePattern.MatchString(code) {
		return nil, false, apperr.New("验证码为 6 位数字")
	}
	if body.OperationID != "" && !bonnieLoginOperation.MatchString(body.OperationID) {
		return nil, false, apperr.New("注册请求标识无效，请重新获取验证码")
	}
	identity, err := h.bonnie.LoginPhoneCode(c.Request.Context(), "+86"+phone, code, body.OperationID)
	if err != nil {
		return nil, false, bonnieAPIProblem(err)
	}
	profile := &auth.PhoneRegistrationProfile{Password: body.Password, DisplayName: body.DisplayName}
	return h.svc.BonnieUser(c.Request.Context(), identity, phone, profile)
}

func (h *AuthHandler) respondWithPhoneSession(c *gin.Context, user *model.User, status int) {
	token, csrf, err := h.svc.SignSession(user)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	// The cross-site Mini Program flow returns a Bearer token only.
	if h.bonnie == nil || c.GetHeader("Sec-Fetch-Site") != "cross-site" {
		h.svc.SetCookie(c, token, h.secure)
	}
	resp := h.flags()
	resp["enabled"], resp["csrf"], resp["user"] = true, csrf, h.userPayload(user)
	c.JSON(status, withToken(c, resp, token))
}

// BonnieUnlink 解绑当前本地账号的 Bonnie 身份。
func (h *AuthHandler) BonnieUnlink(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	updated, err := h.svc.UnlinkBonnieUser(c.Request.Context(), u.ID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "user": h.userPayload(updated)})
}

func bonnieAPIProblem(err error) error {
	var apiError *bonnie.APIError
	if errors.As(err, &apiError) {
		return apperr.WithStatus(apiError.Status, apiError.Message)
	}
	return apperr.WithStatus(http.StatusBadGateway, err.Error())
}
