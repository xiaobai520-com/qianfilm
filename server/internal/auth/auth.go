package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/scrypt"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

const (
	CookieName = "qianfilm_session"
	CSRFHeader = "X-CSRF-Token"
	// BearerPrefix 小程序/原生端用的令牌前缀。微信小程序的 wx.request
	// 不能可靠携带跨域 Cookie（没有 credentials 语义，且 wx.login 的
	// session_key 与站点 Cookie 完全是两套东西），所以给一个
	// Authorization: Bearer <token> 通道，token 值与 Cookie 里的完全相同。
	BearerPrefix = "Bearer "
)

type Service struct {
	db           *gorm.DB
	redis        *redis.Client
	secret       string
	sessionTTL   time.Duration
	maxAccounts  int
	regEnabled   bool
	guestEnabled bool

	// 登录失败限流，原项目用内存 Map，这里保持一致但加了并发保护。
	mu       sync.Mutex
	attempts map[string]*attempt
}

type attempt struct {
	count int
	until time.Time
}

func New(db *gorm.DB, secret string, ttl time.Duration, maxAccounts int, regEnabled, guestEnabled bool) *Service {
	return &Service{
		db: db, secret: secret, sessionTTL: ttl,
		maxAccounts: maxAccounts, regEnabled: regEnabled,
		guestEnabled: guestEnabled,
		attempts:     make(map[string]*attempt),
	}
}

// hashPassword 使用 scrypt，参数与原项目 Node 的 scrypt(password, salt, 64) 完全一致。
// Node 默认参数：N=16384, r=8, p=1, keyLen=64。Go 标准库不提供 scrypt，
// 这里调用 golang.org/x/crypto/scrypt 并手动对齐参数，
// 保证从旧库导入的 password_hash 能直接验证通过。
func hashPassword(password, salt string) string {
	key, err := scrypt.Key([]byte(password), []byte(salt), 16384, 8, 1, 64)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(key)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// SignSession 为已完成身份验证的账号签发会话。
func (s *Service) SignSession(u *model.User) (token, csrf string, err error) {
	token, csrf, _, err = s.issueSession(u)
	return token, csrf, err
}

// SignMiniSession records the trusted client after WeChat verifies the login code.
func (s *Service) SignMiniSession(u *model.User, appID string) (string, string, error) {
	return s.createSessionWithMiniApp(u, 4, appID)
}

// ChangePassword 对齐原版 auth.mjs password 动作：
// 校验当前密码 → 更新 salt/hash → 删除该用户全部会话 → 重新签发。
// UpdateProfile 对应原版 auth.mjs 的 PATCH /auth/profile：
// 改昵称/头像/简介，公共体验账号（guest）不允许改资料。
func (s *Service) UpdateProfile(userIDStr, displayName string) (*model.User, error) {
	return s.UpdateProfileFields(userIDStr, ProfileInput{DisplayName: &displayName})
}

// ProfileInput 个人资料补丁。用指针区分「没传」和「传了空串」：
// 简介/头像是允许被清空的，用空串判断「没改」会让用户永远删不掉头像。
type ProfileInput struct {
	DisplayName *string
	Bio         *string
	Avatar      *string
}

func (s *Service) UpdateProfileFields(userIDStr string, in ProfileInput) (*model.User, error) {
	if s.IsGuestUser(userIDStr) {
		return nil, apperr.Forbidden("公共体验账号的资料不可修改")
	}
	var u model.User
	if e := s.db.Where("id = ?", userIDStr).First(&u).Error; e != nil {
		return nil, apperr.Unauthorized("请先登录")
	}

	patch := map[string]any{}
	if in.DisplayName != nil {
		name, err := apperr.Text(*in.DisplayName, "昵称", 40, true)
		if err != nil {
			return nil, err
		}
		patch["display_name"] = name
	}
	if in.Bio != nil {
		bio, err := apperr.Text(*in.Bio, "个人简介", 200, false)
		if err != nil {
			return nil, err
		}
		patch["bio"] = bio
	}
	if in.Avatar != nil {
		avatar, err := apperr.Text(*in.Avatar, "头像地址", 512, false)
		if err != nil {
			return nil, err
		}
		patch["avatar"] = avatar
	}
	if len(patch) == 0 {
		return &u, nil
	}
	if e := s.UpdateAccount(context.Background(), u.ID, func(tx *gorm.DB) error {
		return tx.Model(&model.User{}).Where("id = ?", u.ID).Updates(patch).Error
	}); e != nil {
		return nil, e
	}
	// 回读一次，避免把「字段没变」当成「没保存」（前端要拿最新值刷新导航）
	if e := s.db.Where("id = ?", u.ID).First(&u).Error; e != nil {
		return nil, e
	}
	return &u, nil
}

func (s *Service) ChangePassword(userIDStr, currentPassword, password string) (token, csrf string, err error) {
	if len([]rune(password)) < 10 || len([]rune(password)) > 128 {
		return "", "", apperr.New("新密码长度须为 10–128 位")
	}
	var u model.User
	if e := s.db.Where("id = ?", userIDStr).First(&u).Error; e != nil {
		return "", "", apperr.Unauthorized("请先登录")
	}
	if hashPassword(currentPassword, u.Salt) != u.PasswordHash {
		return "", "", apperr.WithStatus(http.StatusBadRequest, "当前密码不正确")
	}
	salt := randomHex(16)
	next := hashPassword(password, salt)
	token, session := s.newSession(u.ID)
	if err := s.UpdateAccount(context.Background(), u.ID, func(tx *gorm.DB) error {
		result := tx.Model(&model.User{}).Where("id = ? AND password_hash = ? AND disabled = ?", u.ID, u.PasswordHash, false).
			Updates(map[string]any{"salt": salt, "password_hash": next})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return apperr.WithStatus(http.StatusConflict, "密码已变化，请重新登录")
		}
		if err := tx.Where("user_id = ?", u.ID).Delete(&model.Session{}).Error; err != nil {
			return err
		}
		return tx.Create(&session).Error
	}); err != nil {
		return "", "", err
	}
	return token, session.CSRF, nil
}

// Login 校验密码并签发会话。
func (s *Service) Login(username, password, ip string) (token, csrf string, user *model.User, err error) {
	if err := s.CheckLoginAttempts(ip); err != nil {
		return "", "", nil, err
	}

	var u model.User
	if e := s.db.Where("username = ? AND disabled = ?", username, false).First(&u).Error; e != nil {
		if errors.Is(e, gorm.ErrRecordNotFound) {
			s.RecordLoginFailure(ip)
			return "", "", nil, apperr.Unauthorized("用户名或密码错误")
		}
		return "", "", nil, e
	}
	if hashPassword(password, u.Salt) != u.PasswordHash {
		s.RecordLoginFailure(ip)
		return "", "", nil, apperr.Unauthorized("用户名或密码错误")
	}

	s.ClearLoginAttempts(ip)
	return s.issueSession(&u)
}

// pruneSessions 限制单用户会话数。原项目保留 4 个（游客 199 个）。
func pruneSessions(tx *gorm.DB, userID string, keep int) error {
	var ids []string
	if err := tx.Model(&model.Session{}).Where("user_id = ?", userID).
		Order("expires_at DESC").Limit(keep).Pluck("token_hash", &ids).Error; err != nil {
		return err
	}
	if len(ids) > 0 {
		return tx.Where("user_id = ? AND token_hash NOT IN ?", userID, ids).Delete(&model.Session{}).Error
	}
	return nil
}

func (s *Service) newSession(userID string) (string, model.Session) {
	token := randomHex(32)
	now := time.Now()
	return token, model.Session{TokenHash: hashToken(token), UserID: userID, CSRF: randomHex(32),
		ExpiresAt: now.Add(s.sessionTTL), CreatedAt: now}
}

func (s *Service) createSession(u *model.User, keep int) (string, string, error) {
	return s.createSessionWithMiniApp(u, keep, "")
}

func (s *Service) createSessionWithMiniApp(u *model.User, keep int, appID string) (string, string, error) {
	token, session := s.newSession(u.ID)
	session.MiniAppID = appID
	err := s.UpdateAccount(context.Background(), u.ID, func(tx *gorm.DB) error {
		var current model.User
		if err := tx.Select("id", "password_hash").Where("id = ? AND disabled = ?", u.ID, false).Take(&current).Error; err != nil {
			return err
		}
		if u.PasswordHash != "" && u.PasswordHash != current.PasswordHash {
			return apperr.Unauthorized("密码已变化，请重新登录")
		}
		if err := tx.Create(&session).Error; err != nil {
			return err
		}
		return pruneSessions(tx, u.ID, keep)
	})
	if err != nil {
		return "", "", err
	}
	return token, session.CSRF, nil
}

// Resolve 从 Cookie（或小程序/原生端的 Authorization: Bearer）还原当前用户，
// 对应原项目的 session(req)。
//
// 加入 Bearer 的原因：微信小程序的 wx.request 不支持浏览器式跨域 Cookie，
// 只有 Cookie 通道时小程序永远登录不上。两种通道取到的 token 完全等价，
// 都使用同一个会话缓存和 sessions 表。
func (s *Service) Resolve(c *gin.Context) *model.User {
	token := bearerTokenOf(c)
	viaBearer := token != ""
	if token == "" {
		// Cookie 兜底：Web 端沿用原行为。
		if v, err := c.Cookie(CookieName); err == nil {
			token = v
		}
	}
	if token == "" {
		return nil
	}
	tokenHash := hashToken(token)
	sess, user := s.resolveSession(c.Request.Context(), tokenHash)
	if user == nil {
		return nil
	}
	// 把 csrf 与 tokenHash 挂到 context，供中间件比对；
	// authViaBearer 标记凭证来源，CSRF 中间件据此放行（token 已在请求头里，
	// 不存在浏览器自动携带凭证被第三方站点借用的风险，CSRF 防护对它没有意义）。
	c.Set("csrf", sess.CSRF)
	c.Set("tokenHash", tokenHash)
	c.Set("authViaBearer", viaBearer)
	c.Set("wechatMiniAppID", sess.MiniAppID)
	return user
}

// bearerTokenOf 从 Authorization 头里取 Bearer token；不匹配时返回空串。
// 同时兼容 "Bearer xxx" 与裸 token（个别客户端会省略前缀）。
func bearerTokenOf(c *gin.Context) string {
	raw := strings.TrimSpace(c.GetHeader("Authorization"))
	if raw == "" {
		return ""
	}
	if len(raw) > len(BearerPrefix) && strings.EqualFold(raw[:len(BearerPrefix)], BearerPrefix) {
		return strings.TrimSpace(raw[len(BearerPrefix):])
	}
	// 没有前缀但形似会话 token（不含空格）时也接受，避免客户端实现差异导致 401。
	if !strings.ContainsAny(raw, " \t") {
		return raw
	}
	return ""
}

// SetCookie 写入会话 Cookie，属性与原项目一致。
func (s *Service) SetCookie(c *gin.Context, token string, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(s.sessionTTL.Seconds()),
		Secure:   secure,
	})
}

func (s *Service) ClearCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// RevokeToken 删除指定会话令牌。用于密码校验成功、但登录策略不允许
// 这次登录的场景（例如网页端只允许 Bonnie，校验后不能留下可用会话）。
func (s *Service) RevokeToken(token string) error {
	if token == "" {
		return nil
	}
	tokenHash := hashToken(token)
	var session model.Session
	if err := s.db.Select("user_id").Where("token_hash = ?", tokenHash).Take(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	return s.revokeSession(context.Background(), session.UserID, tokenHash)
}

// Revoke 退出登录，删除会话。
func (s *Service) Revoke(c *gin.Context) error {
	if tokenHash, userID := c.GetString("tokenHash"), c.GetString("userID"); tokenHash != "" && userID != "" {
		if err := s.revokeSession(c.Request.Context(), userID, tokenHash); err != nil {
			return err
		}
	}
	s.ClearCookie(c)
	return nil
}

func (s *Service) revokeSession(ctx context.Context, userID, tokenHash string) error {
	return s.UpdateAccount(ctx, userID, func(tx *gorm.DB) error {
		return tx.Where("token_hash = ? AND user_id = ?", tokenHash, userID).Delete(&model.Session{}).Error
	})
}

// CleanupExpired 定时清理过期会话。
func (s *Service) CleanupExpired() (int64, error) {
	res := s.db.Where("expires_at <= ?", time.Now()).Delete(&model.Session{})
	return res.RowsAffected, res.Error
}

// ---- 系统管理员与授权码（对应原 admin-identity.mjs + account-grants.mjs） ----

// IsAdmin 判定 system_admins 表中的管理员身份。
func (s *Service) IsAdmin(userID string) bool {
	if userID == "" {
		return false
	}
	var count int64
	s.db.Model(&model.SystemAdmin{}).Where("user_id = ?", userID).Count(&count)
	return count > 0
}

// GuestEnabled 是否开放体验入口（对应 env.GUEST_LOGIN_ENABLED）。
func (s *Service) GuestEnabled() bool { return s.guestEnabled }

// RegEnabled 是否开放注册（对应 env.REGISTRATION_ENABLED）。
func (s *Service) RegEnabled() bool { return s.regEnabled }

// guestUserID 返回 guest_account(slot=1) 指向的用户 ID，不存在返回空串。
func (s *Service) guestUserID() string {
	var row model.GuestAccount
	if err := s.db.Where("slot = ?", 1).First(&row).Error; err != nil {
		return ""
	}
	return row.UserID
}

// IsGuestUser 判定是否公共体验账号（对应原版 safeUser 的 isGuest）。
func (s *Service) IsGuestUser(userID string) bool {
	return userID != "" && s.guestUserID() == userID
}

// GuestLogin 对应原版 guestUser() + issue：取用或首次创建 guest 账号并签发会话。
func (s *Service) GuestLogin() (token, csrf string, user *model.User, err error) {
	gid := s.guestUserID()
	var u model.User
	if gid != "" {
		if e := s.db.Where("id = ?", gid).First(&u).Error; e != nil {
			return "", "", nil, e
		}
	} else {
		// 绝不把名为 guest 的个人账号变成公共账号（对应原版注释）
		var exists int64
		s.db.Model(&model.User{}).Where("username = ?", "guest").Count(&exists)
		if exists > 0 {
			return "", "", nil, apperr.WithStatus(409, "体验账号尚未就绪，请使用已有账号登录")
		}
		u = model.User{
			ID: randomHex(16), Username: "guest", DisplayName: "guest",
			Salt: randomHex(16), PasswordHash: randomHex(64),
			CreatedAt: time.Now(),
		}
		if e := s.db.Create(&u).Error; e != nil {
			return "", "", nil, e
		}
		if e := s.db.Create(&model.GuestAccount{Slot: 1, UserID: u.ID}).Error; e != nil {
			return "", "", nil, e
		}
	}
	if u.Disabled {
		return "", "", nil, apperr.Forbidden("体验账号暂不可用")
	}
	token, csrf, err = s.createSession(&u, 199)
	if err != nil {
		return "", "", nil, err
	}
	return token, csrf, &u, nil
}

// AdminAudit 写入 system_admin_audit，对齐原版 roles.audit(actor, action, target)。
func (s *Service) AdminAudit(actor, action, target string) {
	s.db.Create(&model.SystemAdminAudit{
		ID: randomHex(16), Actor: actor, Action: action, Target: target, CreatedAt: time.Now(),
	})
}

// usernameRe 对齐原版 auth.mjs：^[a-z0-9_-]{3,32}$。
var usernameRe = regexp.MustCompile(`^[a-z0-9_-]{3,32}$`)

// IssueGrant 签发一次性授权码（kind: invite / reset），对齐原版 grants.issue。
func (s *Service) IssueGrant(kind, username string) (map[string]any, error) {
	if kind != "invite" && kind != "reset" {
		return nil, apperr.New("账号或授权类型无效")
	}
	if !usernameRe.MatchString(username) || username == "guest" {
		return nil, apperr.New("账号或授权类型无效")
	}
	var u model.User
	err := s.db.Where("username = ?", username).First(&u).Error
	// invite 给未占用账号；reset 仅给存在且未停用的账号。
	if kind == "invite" && err == nil {
		return nil, apperr.New("账号不满足授权条件")
	}
	if kind == "reset" && (err != nil || u.Disabled) {
		return nil, apperr.New("账号不满足授权条件")
	}
	token := randomHex(32)
	expires := time.Now().Add(24 * time.Hour)
	s.db.Where("username = ? AND kind = ? AND used_at IS NULL", username, kind).Delete(&model.AccountGrant{})
	s.db.Create(&model.AccountGrant{
		TokenHash: hashToken(token), Kind: kind, Username: username,
		ExpiresAt: expires.UnixMilli(), CreatedAt: time.Now().UnixMilli(),
	})
	return map[string]any{
		"kind": kind, "username": username, "token": token,
		"expiresAt": expires.UTC().Format("2006-01-02T15:04:05.000Z"),
	}, nil
}

func (s *Service) CheckLoginAttempts(ip string) error {
	wait := s.loginRetryAfter(ip)
	if wait <= 0 {
		return nil
	}
	return apperr.WithStatus(http.StatusTooManyRequests, "尝试次数过多，请在 "+wait.Round(time.Second).String()+" 后重试")
}

func (s *Service) loginRetryAfter(ip string) time.Duration {
	if s.redis != nil {
		ctx, cancel := context.WithTimeout(context.Background(), authRedisBudget)
		wait, err := s.redis.PTTL(ctx, s.loginFailureKey(ip)+":blocked").Result()
		cancel()
		if err == nil && wait > 0 {
			return wait
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.attempts[ip]
	if !ok || a.count < 5 {
		return 0
	}
	if time.Now().Before(a.until) {
		return time.Until(a.until)
	}
	delete(s.attempts, ip)
	return 0
}

func (s *Service) RecordLoginFailure(ip string) {
	if s.redis != nil {
		key := s.loginFailureKey(ip)
		ctx, cancel := context.WithTimeout(context.Background(), authRedisBudget)
		err := recordLoginFailure.Run(ctx, s.redis, []string{key, key + ":blocked"}).Err()
		cancel()
		if err == nil {
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.attempts[ip]
	if !ok {
		a = &attempt{}
		s.attempts[ip] = a
	}
	a.count++
	if a.count >= 5 {
		// 指数退避，最长 15 分钟
		backoff := time.Duration(1<<uint(a.count-5)) * time.Minute
		if backoff > 15*time.Minute {
			backoff = 15 * time.Minute
		}
		a.until = time.Now().Add(backoff)
	}
}

func (s *Service) ClearLoginAttempts(ip string) {
	if s.redis != nil {
		key := s.loginFailureKey(ip)
		ctx, cancel := context.WithTimeout(context.Background(), authRedisBudget)
		_ = s.redis.Del(ctx, key, key+":blocked").Err()
		cancel()
	}
	s.mu.Lock()
	delete(s.attempts, ip)
	s.mu.Unlock()
}

// readGrant 对齐原版 grants.read：校验 token 形态 + 存在性 + 有效期。
func (s *Service) readGrant(token, kind, username string) (*model.AccountGrant, error) {
	if len(token) != 64 || !grantTokenRe.MatchString(token) {
		return nil, apperr.WithStatus(http.StatusBadRequest, "授权码无效或已过期")
	}
	var g model.AccountGrant
	if e := s.db.Where("token_hash = ? AND kind = ? AND username = ? AND used_at IS NULL AND expires_at > ?",
		hashToken(token), kind, username, time.Now().UnixMilli()).First(&g).Error; e != nil {
		return nil, apperr.WithStatus(http.StatusBadRequest, "授权码无效或已过期")
	}
	return &g, nil
}

var grantTokenRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// consumeGrant 对齐原版 grants.consume：一次性消费。
func consumeGrant(db *gorm.DB, g *model.AccountGrant) error {
	res := db.Model(&model.AccountGrant{}).
		Where("token_hash = ? AND used_at IS NULL AND expires_at > ?", g.TokenHash, time.Now().UnixMilli()).
		Update("used_at", time.Now().UnixMilli())
	if res.RowsAffected != 1 {
		return apperr.WithStatus(http.StatusConflict, "授权码已使用或过期")
	}
	return nil
}

// ActivateAccount 对齐原版 POST /auth/activate：邀请码激活新账号。
func (s *Service) ActivateAccount(username, token, password, displayName string) (*model.User, error) {
	if !usernameRe.MatchString(username) || len(password) < 10 || len(password) > 128 {
		return nil, apperr.New("账号或新密码格式不正确")
	}
	grant, err := s.readGrant(token, "invite", username)
	if err != nil {
		return nil, err
	}
	var count, exists int64
	s.db.Model(&model.User{}).Where("disabled = ?", false).Count(&count)
	s.db.Model(&model.User{}).Where("username = ?", username).Count(&exists)
	if exists > 0 || int(count) >= s.maxAccounts {
		return nil, apperr.New("账号无法激活，请联系管理员")
	}
	if e := consumeGrant(s.db, grant); e != nil {
		return nil, e
	}
	if displayName == "" {
		displayName = username
	}
	if len([]rune(displayName)) > 40 {
		displayName = string([]rune(displayName)[:40])
	}
	salt := randomHex(16)
	user := &model.User{
		ID: randomHex(16), Username: username, DisplayName: displayName,
		Salt: salt, PasswordHash: hashPassword(password, salt), CreatedAt: time.Now(),
	}
	if e := s.db.Create(user).Error; e != nil {
		return nil, e
	}
	return user, nil
}

// ResetWithGrant 对齐原版 POST /auth/reset-password：授权码重置密码。
func (s *Service) ResetWithGrant(username, token, password string) (*model.User, error) {
	if !usernameRe.MatchString(username) || len(password) < 10 || len(password) > 128 {
		return nil, apperr.New("账号或新密码格式不正确")
	}
	grant, err := s.readGrant(token, "reset", username)
	if err != nil {
		return nil, err
	}
	var u model.User
	if e := s.db.Where("username = ?", username).First(&u).Error; e != nil || u.Disabled {
		return nil, apperr.WithStatus(http.StatusForbidden, "账号不可用")
	}
	salt := randomHex(16)
	next := hashPassword(password, salt)
	if err := s.UpdateAccount(context.Background(), u.ID, func(tx *gorm.DB) error {
		if err := consumeGrant(tx, grant); err != nil {
			return err
		}
		result := tx.Model(&model.User{}).Where("id = ? AND disabled = ?", u.ID, false).
			Updates(map[string]any{"salt": salt, "password_hash": next})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return apperr.Forbidden("账号不可用")
		}
		return tx.Where("user_id = ?", u.ID).Delete(&model.Session{}).Error
	}); err != nil {
		return nil, err
	}
	return &u, nil
}
