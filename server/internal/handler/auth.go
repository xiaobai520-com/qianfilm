package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
	"qianfilm/internal/sms"
)

type AuthHandler struct {
	svc    *auth.Service
	secure bool
	// sms 短信通道。nil 或未配置时发码接口明确报「短信服务未配置」。
	sms *sms.Client
	// onRegistered 用于注册后绑定邀请码。
	onRegistered  func(userID, inviteCode string)
	bonnie        *bonnie.Client
	miniPhone     *miniPhoneClient
	miniSafety    *MiniContentSafety
	smsChallenges smsChallenges
}

func NewAuthHandler(svc *auth.Service, secure bool) *AuthHandler {
	return &AuthHandler{svc: svc, secure: secure}
}

// SetSMS 注入腾讯云短信客户端（未配置时也注入，Enabled() 为 false 会给出明确提示）。
func (h *AuthHandler) SetSMS(c *sms.Client) { h.sms = c }

// SetOnRegistered 由 router 在账务系统可用时注入（BILLING 未配置时为 nil）。
func (h *AuthHandler) SetOnRegistered(fn func(userID, inviteCode string)) {
	h.onRegistered = fn
}

func (h *AuthHandler) SetBonnie(client *bonnie.Client) { h.bonnie = client }

func (h *AuthHandler) SetMiniContentSafety(checker *MiniContentSafety) {
	h.miniSafety = checker
	if checker != nil && checker.client != nil && checker.client.appID != "" && checker.client.secret != "" {
		// Phone authorization and content checks share the same Mini App token cache.
		h.miniPhone = checker.client
	}
}

func (h *AuthHandler) userPayload(u *model.User) gin.H {
	return gin.H{
		"id": u.ID, "username": u.Username, "displayName": u.DisplayName,
		"avatar": u.Avatar, "bio": u.Bio,
		// 手机号脱敏下发：前端只需要「有没有绑 / 绑的是哪个尾号」，
		// 明文手机号没有任何展示场景，不下发就不会被脚本批量抓走。
		"phone":        auth.MaskPhone(u.Phone),
		"phoneBound":   u.Phone != "",
		"wechatBound":  u.WechatOpenID != "",
		"bonnieBound":  u.BonnieSub != nil,
		"bonnieWallet": u.UsesBonnieWallet(),
		"isAdmin":      h.svc.IsAdmin(u.ID),
		"isGuest":      h.svc.IsGuestUser(u.ID),
	}
}

// flags 对齐原版 auth.mjs 的 flags：随每个签发会话的响应下发。
func (h *AuthHandler) flags() gin.H {
	return gin.H{
		"guestEnabled":        h.svc.GuestEnabled(),
		"registrationEnabled": h.bonnie != nil && h.svc.RegEnabled(),
		"bonnieApiEnabled":    h.bonnie != nil,
	}
}

// wantsToken 判断调用方是否需要把会话 token 放进响应体（小程序/原生端）。
//
// 默认不下发：Web 端的 token 留在 HttpOnly Cookie 里，JS 读不到才是最安全的；
// 一旦无条件回传，等于把 HttpOnly 这层保护白拆了。
// 客户端显式带 X-Qianfilm-Token-Auth: 1（或 ?tokenAuth=1）时才回传。
func wantsToken(c *gin.Context) bool {
	if v := strings.TrimSpace(c.GetHeader("X-Qianfilm-Token-Auth")); v == "1" || strings.EqualFold(v, "true") {
		return true
	}
	// 兼容已安装的旧 App：旧包可能只带 X-Qianfilm-Client: app，没带
	// Token-Auth。原生端拿不到 HttpOnly Cookie，响应里没 token 就会
	// 「登录 200 但页面仍显示登录失败」。显式 app 头只在预检后的原生
	// 请求里出现，浏览器跨站无法静默伪造。
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Qianfilm-Client")), "app") {
		return true
	}
	return c.Query("tokenAuth") == "1"
}

// withToken 在需要时把 token 塞进响应体。除小程序外一律不动响应形状。
func withToken(c *gin.Context, resp gin.H, token string) gin.H {
	if wantsToken(c) {
		resp["token"] = token
	}
	return resp
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Session 对应 GET /auth/session，前端启动时判定登录态。
// 必须同时回传 csrf：token 不能从 Cookie 读（HttpOnly），
// 前端刷新页面后内存里的 token 会丢，不在这里补发就无法再发写请求。
// 未登录也要带 flags：登录页要据此决定是否展示 guest 入口/注册切换。
func (h *AuthHandler) Session(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	resp := gin.H{"enabled": true, "user": nil, "csrf": ""}
	for k, v := range h.flags() {
		resp[k] = v
	}
	u := middleware.CurrentUser(c)
	if u == nil {
		c.JSON(http.StatusOK, resp)
		return
	}
	csrf, _ := c.Get("csrf")
	resp["csrf"] = csrf
	resp["user"] = h.userPayload(u)
	c.JSON(http.StatusOK, resp)
}

// Guest POST /auth/guest：游客一键进入，对齐原版 auth.mjs route('guest')。
// 已登录则原样返回当前会话；未登录则取用/首次创建 guest 账号并签发会话。
func (h *AuthHandler) Guest(c *gin.Context) {

	if !h.svc.GuestEnabled() {
		apperr.Fail(c, apperr.WithStatus(404, "体验入口暂未开放"))
		return
	}
	if u := middleware.CurrentUser(c); u != nil {
		csrf, _ := c.Get("csrf")
		c.JSON(http.StatusOK, gin.H{"enabled": true, "user": h.userPayload(u), "csrf": csrf})
		return
	}
	token, csrf, user, err := h.svc.GuestLogin()
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.svc.SetCookie(c, token, h.secure)
	c.JSON(http.StatusOK, withToken(c, gin.H{"enabled": true, "csrf": csrf, "user": h.userPayload(user)}, token))
}

// Login POST /auth/login
func (h *AuthHandler) Login(c *gin.Context) {
	var body credentials
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if body.Username == "" || body.Password == "" {
		apperr.Fail(c, apperr.New("请输入手机号/用户名和密码"))
		return
	}
	// 任意长密码直接进 scrypt 会形成 CPU DoS；统一提示不泄露长度规则。
	if len(body.Password) > 128 {
		apperr.Fail(c, apperr.New("用户名或密码不正确"))
		return
	}

	var token, csrf string
	var user *model.User
	var err error
	if h.bonnie != nil {
		// 纯 Bonnie 登录：千影本地密码只保留给管理员进入运营后台。
		user, err = h.svc.VerifyPasswordOrPhone(body.Username, body.Password, c.ClientIP())
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		if !h.svc.IsAdmin(user.ID) && !h.svc.IsGuestUser(user.ID) {
			apperr.Fail(c, apperr.WithStatus(http.StatusForbidden, "请使用 Bonnie 账号登录"))
			return
		}
		token, csrf, err = h.svc.SignSession(user)
	} else {
		token, csrf, user, err = h.svc.LoginWithPasswordOrPhone(body.Username, body.Password, c.ClientIP())
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.svc.SetCookie(c, token, h.secure)
	resp := gin.H{"enabled": true, "csrf": csrf, "user": h.userPayload(user)}
	for k, v := range h.flags() {
		resp[k] = v
	}
	c.JSON(http.StatusOK, withToken(c, resp, token))
}

// Register is retained for older clients that still call local registration.
func (h *AuthHandler) Register(c *gin.Context) {
	apperr.Fail(c, apperr.WithStatus(http.StatusGone, "千影本地注册已停用，请使用 Bonnie 登录"))
}

// Logout POST /auth/logout
func (h *AuthHandler) Logout(c *gin.Context) {
	if err := h.svc.Revoke(c); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type passwordChange struct {
	CurrentPassword string `json:"currentPassword"`
	Password        string `json:"password"`
}

// Profile PATCH /auth/profile —— 修改昵称，对齐原版 auth.mjs 的 profile 分支。
func (h *AuthHandler) Profile(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	// 三个字段都是可选的：只传 displayName 的老前端（设置页）行为不变。
	// 用指针接，空串才表示「清空头像/简介」。
	var body struct {
		DisplayName *string `json:"displayName"`
		Bio         *string `json:"bio"`
		Avatar      *string `json:"avatar"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	subject, err := h.miniSafety.subject(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if subject != nil {
		ctx := c.Request.Context()
		var changedTexts []string
		if body.DisplayName != nil && strings.TrimSpace(*body.DisplayName) != u.DisplayName {
			name, err := apperr.Text(*body.DisplayName, "昵称", 40, true)
			if err != nil {
				apperr.Fail(c, err)
				return
			}
			changedTexts = append(changedTexts, name)
		}
		if body.Bio != nil && strings.TrimSpace(*body.Bio) != u.Bio {
			bio, err := apperr.Text(*body.Bio, "个人简介", 200, false)
			if err != nil {
				apperr.Fail(c, err)
				return
			}
			changedTexts = append(changedTexts, bio)
		}
		if body.Avatar != nil && strings.TrimSpace(*body.Avatar) != "" && strings.TrimSpace(*body.Avatar) != u.Avatar {
			avatar := repo.MediaKey(*body.Avatar)
			if avatar == "" {
				apperr.Fail(c, apperr.New("请重新上传头像图片"))
				return
			}
			if err := h.miniSafety.image(ctx, subject, miniProfileScene, avatar); err != nil {
				apperr.Fail(c, err)
				return
			}
			body.Avatar = &avatar
		}
		if err := h.miniSafety.text(ctx, subject, miniProfileScene, changedTexts...); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	updated, err := h.svc.UpdateProfileFields(u.ID, auth.ProfileInput{
		DisplayName: body.DisplayName,
		Bio:         body.Bio,
		Avatar:      body.Avatar,
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, h.userPayload(updated))
}

// ChangePassword POST /auth/password：修改密码并重新签发会话。
func (h *AuthHandler) ChangePassword(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	var body passwordChange
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if len(body.CurrentPassword) > 128 || len(body.Password) < 10 || len(body.Password) > 128 {
		apperr.Fail(c, apperr.New("新密码长度须为 10–128 位"))
		return
	}
	token, csrf, err := h.svc.ChangePassword(u.ID, body.CurrentPassword, body.Password)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.svc.SetCookie(c, token, h.secure)
	resp := gin.H{
		"csrf": csrf,
		"user": h.userPayload(u),
	}
	for k, v := range h.flags() {
		resp[k] = v
	}
	c.JSON(http.StatusOK, withToken(c, resp, token))
}

type grantCredentials struct {
	Username    string `json:"username"`
	Token       string `json:"token"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
}

// Activate POST /auth/activate：邀请授权码激活新账号（登录页）。
func (h *AuthHandler) Activate(c *gin.Context) {
	var body grantCredentials
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	username := strings.ToLower(strings.TrimSpace(body.Username))
	if len(body.Password) > 128 || len(body.DisplayName) > 40 {
		apperr.Fail(c, apperr.New("账号或新密码格式不正确"))
		return
	}
	user, err := h.svc.ActivateAccount(username, body.Token, body.Password, body.DisplayName)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	token, csrf, _, err := h.svc.Login(username, body.Password, c.ClientIP())
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.svc.SetCookie(c, token, h.secure)
	resp := gin.H{"enabled": true, "csrf": csrf, "user": h.userPayload(user)}
	for k, v := range h.flags() {
		resp[k] = v
	}
	c.JSON(http.StatusOK, withToken(c, resp, token))
}

// ---- 手机号注册 / 登录 / 绑定 ----

// phoneCodeBody POST /auth/phone/code
//
// 启用 Bonnie 后，register 为新手机号发注册码。bind 用于已有账号补号。
// 未指定用途时按号码是否已有千影账号选择注册或登录。
type phoneCodeBody struct {
	Phone     string              `json:"phone"`
	Purpose   string              `json:"purpose"`
	Challenge *smsChallengeAnswer `json:"challenge"`
}

// PhoneCode POST /auth/phone/code —— 发短信验证码。
func (h *AuthHandler) PhoneCode(c *gin.Context) {
	if h.bonnie != nil && !h.requireBonnieDirect(c, true) {
		return
	}
	if h.bonnie == nil {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	}

	var body phoneCodeBody
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	phone, err := auth.NormalizePhone(body.Phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if !h.validateSMSChallenge(c, body.Challenge, phone, "phone") {
		return
	}
	if h.bonnie == nil || body.Purpose == auth.PhonePurposeBind {
		h.sendPhoneCode(c, phone, body.Purpose, false)
		return
	}
	taken, err := h.svc.HasPhoneAccount(phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if taken {
		if body.Purpose == auth.PhonePurposeRegister {
			apperr.Fail(c, apperr.Conflict("该手机号已在千影注册，请直接登录"))
			return
		}
		h.sendPhoneCode(c, phone, body.Purpose, true)
		return
	}
	if !h.svc.RegEnabled() {
		apperr.Fail(c, apperr.Forbidden("当前站点未开放注册"))
		return
	}
	h.sendBonniePhoneCode(c, phone, auth.PhonePurposeRegister)
}

func (h *AuthHandler) sendPhoneCode(c *gin.Context, phone, purpose string, existingOnly bool) {
	if h.sms == nil || !h.sms.Enabled() {
		// 明确报错而不是回 200：否则前端弹「验证码已发送」，
		// 用户在那儿等一条永远不来的短信，也没人知道是配置缺失。
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable,
			"短信服务未配置，请联系管理员"))
		return
	}
	send := func(phone, code string) error {
		return h.sms.SendCode(c.Request.Context(), phone, code)
	}
	var wait int
	var actual string
	var err error
	if existingOnly {
		wait, actual, err = h.svc.IssueExistingPhoneCode(phone, send)
	} else {
		wait, actual, err = h.svc.IssuePhoneCode(phone, purpose, send)
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	// purpose 回给前端：auto 时服务端算出的是 login 还是 register，
	// 前端据此把界面切到对应表单（已注册的号不该停在注册页让人再填一遍密码）。
	c.JSON(http.StatusOK, gin.H{"ok": true, "retryAfter": wait, "purpose": actual})
}

// phoneRegisterBody POST /auth/register-phone
type phoneRegisterBody struct {
	Phone       string `json:"phone"`
	Code        string `json:"code"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
	InviteCode  string `json:"inviteCode"`
	OperationID string `json:"operationId"`
}

// RegisterWithPhone POST /auth/register-phone —— 手机号 + 验证码 + 密码注册。
func (h *AuthHandler) RegisterWithPhone(c *gin.Context) {
	if !h.requireBonnieDirect(c, wantsToken(c)) {
		return
	}

	var body phoneRegisterBody
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	user, created, err := h.registerBonniePhone(c, body)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if created && h.onRegistered != nil {
		h.onRegistered(user.ID, strings.TrimSpace(body.InviteCode))
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	h.respondWithPhoneSession(c, user, status)
}

// phoneLoginBody 手机号 + 验证码（登录 / 绑定共用）
type phoneLoginBody struct {
	Phone string `json:"phone"`
	Code  string `json:"code"`
}

// LoginWithPhone POST /auth/login-phone —— 手机号 + 验证码登录（免密码）。
func (h *AuthHandler) LoginWithPhone(c *gin.Context) {

	var body phoneLoginBody
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	token, csrf, user, err := h.svc.LoginWithPhone(body.Phone, body.Code, c.ClientIP())
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.svc.SetCookie(c, token, h.secure)
	resp := gin.H{"enabled": true, "csrf": csrf, "user": h.userPayload(user)}
	for k, v := range h.flags() {
		resp[k] = v
	}
	c.JSON(http.StatusOK, withToken(c, resp, token))
}

// BindPhone POST /auth/bind-phone —— 已登录账号绑定/换绑手机号。
func (h *AuthHandler) BindPhone(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	var body phoneLoginBody
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	updated, err := h.svc.BindPhone(u.ID, body.Phone, body.Code)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": h.userPayload(updated)})
}
func (h *AuthHandler) ResetPassword(c *gin.Context) {
	var body grantCredentials
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	username := strings.ToLower(strings.TrimSpace(body.Username))
	if len(body.Password) > 128 {
		apperr.Fail(c, apperr.New("账号或新密码格式不正确"))
		return
	}
	user, err := h.svc.ResetWithGrant(username, body.Token, body.Password)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	token, csrf, _, err := h.svc.Login(username, body.Password, c.ClientIP())
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.svc.SetCookie(c, token, h.secure)
	resp := gin.H{"enabled": true, "csrf": csrf, "user": h.userPayload(user)}
	for k, v := range h.flags() {
		resp[k] = v
	}
	c.JSON(http.StatusOK, withToken(c, resp, token))
}
