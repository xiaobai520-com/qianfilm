package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

// 手机号验证码的用途。登录与注册共用一个槽位（由服务端按号码是否注册决定），
// 绑定单独一个槽位 —— 它是「已登录的人给账号补号」，跟登录/注册不是一件事，
// 而且 login 用途的准入门槛（号码必须已绑过账号）会把绑定新号直接拦死。
const (
	PhonePurposeRegister = "register"
	PhonePurposeLogin    = "login"
	PhonePurposeBind     = "bind"
)

// phoneRe 中国大陆手机号：11 位、以 1 开头、第二位 3-9。
// 不写宽松的 [0-9]{11} —— 那会把座机前段、测试假号都放进来，
// 发短信时才在腾讯云那边报错，用户看到的就是「验证码收不到」。
var phoneRe = regexp.MustCompile(`^1[3-9]\d{9}$`)

// codeRe 6 位数字验证码。
var codeRe = regexp.MustCompile(`^\d{6}$`)

const (
	phoneCodeTTL       = 5 * time.Minute
	phoneCodeCooldown  = 60 * time.Second
	phoneCodeMaxTry    = 5
	phoneCodeSendLimit = 8 // 同一号码 1 小时内最多发 8 条
	phoneCodeSendWin   = time.Hour
)

// NormalizePhone 归一化手机号：去掉空格/连字符/+86 前缀，再校验形态。
// 允许用户输入 +86 138... 或 138-0000-0000，统一成 11 位纯数字。
func NormalizePhone(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	p = strings.ReplaceAll(p, " ", "")
	p = strings.ReplaceAll(p, "-", "")
	p = strings.TrimPrefix(p, "+86")
	p = strings.TrimPrefix(p, "86")
	// 上面 TrimPrefix 对 "8613800138000" 会剥掉前面的 86，
	// 但如果用户本来写的就是 11 位且以 86 开头（不存在这种号段，1 开头），
	// 不会误伤。这里再兜一次长度，避免 "86" 被剥成 9 位后还继续往下走。
	if !phoneRe.MatchString(p) {
		return "", apperr.New("请输入正确的 11 位手机号")
	}
	return p, nil
}

func hashPhoneCode(phone, purpose, code string) string {
	sum := sha256.Sum256([]byte(phone + "|" + purpose + "|" + code))
	return hex.EncodeToString(sum[:])
}

// genCode 生成 6 位数字验证码。
// 必须用 crypto/rand：math/rand 的默认种子可预测，验证码被猜到等于账号被接管。
func genCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// phoneTaken 判断手机号是否已被别的账号占用。
// excludeUserID 非空时，自己占着自己的号不算冲突（改绑场景）。
func (s *Service) phoneTaken(phone, excludeUserID string) (bool, error) {
	q := s.db.Model(&model.User{}).Where("phone = ?", phone)
	if excludeUserID != "" {
		q = q.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// HasPhoneAccount reports whether a normalized phone number belongs to a local account.
func (s *Service) HasPhoneAccount(phone string) (bool, error) {
	return s.phoneTaken(phone, "")
}

// IssuePhoneCode 发一条验证码并落库。
//
// 频控顺序有意如此：先查冷却，再查准入，最后才发短信 ——
// 任何一步拦下来都不该让用户白等一条短信。
//
// purpose 的语义被收敛成一个判定点：
//   - bind（已登录账号补号）必须显式传，它是另一件事，单独一个槽位；
//   - 其余一律按「这个号码有没有注册」决定 —— 已注册发登录码、未注册发注册码。
//     前端传 register / login / auto / 不传，都不影响结果。
//
// 为什么不再让前端决定登录还是注册：登录页的 tab 由用户点，验证码却按用途分槽位存。
// 用户在「登录」tab 发码、切到「注册」tab 提交，库里就查不到那条码，
// 报出来是「请先获取验证码」—— 码明明在手上。更糟的是前后端版本一错位
// （新前端不传 purpose、旧后端不认空值），就直接报「验证码用途无效」。
// 现在只有一个判定点，这些错位全部消失。
//
// 返回：倒计时秒数、实际落库的用途、错误。用途回给前端，前端才能把界面切到对应表单。
func (s *Service) IssuePhoneCode(phone, purpose string, send func(phone, code string) error) (int, string, error) {
	if purpose != PhonePurposeBind {
		purpose = ""
	}
	return s.issuePhoneCode(phone, purpose, send)
}

func (s *Service) IssueExistingPhoneCode(phone string, send func(phone, code string) error) (int, string, error) {
	return s.issuePhoneCode(phone, PhonePurposeLogin, send)
}

func (s *Service) issuePhoneCode(phone, purpose string, send func(phone, code string) error) (int, string, error) {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return 0, "", err
	}

	taken, err := s.phoneTaken(normalized, "")
	if err != nil {
		return 0, "", err
	}
	if purpose == "" {
		if taken {
			purpose = PhonePurposeLogin
		} else {
			purpose = PhonePurposeRegister
		}
	}

	// 显式用途时的准入：
	//   注册：号码不能已被占用（否则应该去登录）
	//   登录：号码必须已经绑过账号（否则提示去注册）
	//   绑定：号码不能已被别的账号占用（换绑到自己名下不算冲突）
	if purpose == PhonePurposeRegister && taken {
		return 0, "", apperr.WithStatus(http.StatusConflict, "该手机号已注册，请直接登录")
	}
	if purpose == PhonePurposeLogin && !taken {
		return 0, "", apperr.WithStatus(http.StatusNotFound, "该手机号还没注册，请先注册")
	}
	if purpose == PhonePurposeBind && taken {
		return 0, "", apperr.WithStatus(http.StatusConflict, "该手机号已绑定其他账号")
	}

	// 冷却按「这个号码的所有验证码槽位」一起算。
	// 只按当前 purpose 算的话，用户从登录切到注册能立刻再发一条，
	// 等于把 60 秒冷却拆成了两个槽位各 60 秒，短信通道被翻倍刷。
	var prev model.PhoneCode
	err = s.db.Where("phone = ? AND purpose IN ?", normalized, codeSlotsFor(purpose)).First(&prev).Error
	if err == nil {
		if remain := int(prev.SentAt + int64(phoneCodeCooldown/time.Millisecond) - time.Now().UnixMilli()); remain > 0 {
			return remain / 1000, purpose, apperr.WithStatus(http.StatusTooManyRequests,
				fmt.Sprintf("请等待 %d 秒后再获取验证码", (remain+999)/1000))
		}
	} else if err != gorm.ErrRecordNotFound {
		return 0, "", err
	}

	code, err := genCode()
	if err != nil {
		return 0, "", apperr.New("验证码生成失败，请重试")
	}
	if err := s.ReserveSMS(context.Background(), normalized); err != nil {
		return 0, purpose, err
	}
	if err := send(normalized, code); err != nil {
		return 0, "", apperr.WithStatus(http.StatusBadGateway, err.Error())
	}

	now := time.Now().UnixMilli()
	row := model.PhoneCode{
		Phone: normalized, Purpose: purpose,
		CodeHash:  hashPhoneCode(normalized, purpose, code),
		ExpiresAt: now + int64(phoneCodeTTL/time.Millisecond),
		SentAt:    now, Attempts: 0,
	}
	// 主键冲突时整行覆盖：新码生效，旧码立即作废，已失败次数也清零。
	// 同时把登录/注册另一槽位里还没过期的旧码删掉 —— 一个号码同一时间
	// 只该有一条有效的登录类验证码，否则「哪条算数」又变成猜谜。
	if purpose != PhonePurposeBind {
		s.db.Where("phone = ? AND purpose IN ? AND purpose <> ?", normalized, codeSlotsFor(purpose), purpose).
			Delete(&model.PhoneCode{})
	}
	if err := s.db.Where("phone = ? AND purpose = ?", normalized, purpose).
		Assign(map[string]any{
			"code_hash": row.CodeHash, "expires_at": row.ExpiresAt,
			"sent_at": row.SentAt, "attempts": 0,
		}).FirstOrCreate(&row).Error; err != nil {
		return 0, "", err
	}
	return int(phoneCodeCooldown / time.Second), purpose, nil
}

// codeSlotsFor 同一类验证码允许共存的槽位。
//
// 登录和注册走的是同一件事 —— 「证明这个号码是你的」，两者共用一个槽位；
// 绑定是另一件事（已登录的人给账号补号），单独一个槽位，
// 否则绑定新号的验证码会被登录码删掉。
func codeSlotsFor(purpose string) []string {
	if purpose == PhonePurposeBind {
		return []string{PhonePurposeBind}
	}
	return []string{PhonePurposeRegister, PhonePurposeLogin}
}

// VerifyPhoneCode 校验验证码并在成功后删除该条（一次性）。
//
// purpose 传 register 或 login 时，两个槽位都能认：发码那一刻服务端算出的是哪个用途，
// 和提交时前端在哪个表单上，本来就可能不一致（用户切 tab 太正常了）。
// 一个号码同一时间只有一条有效的登录类验证码，所以「认两个槽位」不会让两条码互相混淆。
//
// 失败时累加 Attempts，超上限直接作废这条码 —— 让「5 次机会」是真的 5 次，
// 而不是「只要不断重发就一直有 5 次」。
func (s *Service) VerifyPhoneCode(phone, purpose, code string) error {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return err
	}
	if !codeRe.MatchString(strings.TrimSpace(code)) {
		return apperr.New("验证码为 6 位数字")
	}
	slots := codeSlotsFor(purpose)
	var row model.PhoneCode
	if e := s.db.Where("phone = ? AND purpose IN ?", normalized, slots).First(&row).Error; e != nil {
		return apperr.New("请先获取验证码")
	}
	if row.ExpiresAt <= time.Now().UnixMilli() {
		s.db.Where("phone = ? AND purpose = ?", normalized, row.Purpose).Delete(&model.PhoneCode{})
		return apperr.New("验证码已过期，请重新获取")
	}
	if row.Attempts >= phoneCodeMaxTry {
		s.db.Where("phone = ? AND purpose = ?", normalized, row.Purpose).Delete(&model.PhoneCode{})
		return apperr.New("验证码错误次数过多，请重新获取")
	}
	if hashPhoneCode(normalized, row.Purpose, strings.TrimSpace(code)) != row.CodeHash {
		s.db.Model(&model.PhoneCode{}).
			Where("phone = ? AND purpose = ?", normalized, purpose).
			Update("attempts", row.Attempts+1)
		return apperr.New("验证码不正确")
	}
	// 一次性：验过就删，避免同一条码被并发请求复用。
	// 用条件删除（带 code_hash）当乐观锁，RowsAffected=0 说明已被别的请求消费。
	res := s.db.Where("phone = ? AND purpose = ? AND code_hash = ?", normalized, row.Purpose, row.CodeHash).
		Delete(&model.PhoneCode{})
	if res.RowsAffected == 0 {
		return apperr.New("验证码已失效，请重新获取")
	}
	return nil
}

func ValidateRegistrationPassword(password string) error {
	if size := len([]rune(password)); size < 10 || size > 128 {
		return apperr.New("密码长度须为 10–128 位")
	}
	return nil
}

func phoneRegistrationName(phone, displayName string) string {
	name := []rune(strings.TrimSpace(displayName))
	if len(name) == 0 {
		return maskPhone(phone)
	}
	return string(name[:min(len(name), 40)])
}

// LoginWithPhone 手机号 + 验证码登录（免密码）。
func (s *Service) LoginWithPhone(phone, code, ip string) (token, csrf string, user *model.User, err error) {
	user, err = s.VerifyPhoneLogin(phone, code, ip)
	if err != nil {
		return "", "", nil, err
	}
	return s.issueSession(user)
}

// VerifyPhoneLogin consumes a code without signing in, for account verification flows.
func (s *Service) VerifyPhoneLogin(phone, code, ip string) (*model.User, error) {
	if err := s.CheckLoginAttempts(ip); err != nil {
		return nil, err
	}
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return nil, err
	}
	if e := s.VerifyPhoneCode(normalized, PhonePurposeLogin, code); e != nil {
		s.RecordLoginFailure(ip)
		return nil, e
	}
	var u model.User
	if e := s.db.Where("phone = ? AND disabled = ?", normalized, false).First(&u).Error; e != nil {
		return nil, apperr.NotFound("该手机号还没注册，请先注册")
	}
	s.ClearLoginAttempts(ip)
	return &u, nil
}

// LoginWithPasswordOrPhone 密码登录。username 字段可以填用户名，也可以填手机号。
//
// 登录页只留一个「账号/手机号」输入框：老用户（102 个账号）习惯用用户名，
// 新用户只有手机号。这里按形态分流，比让用户记住「该点哪个 tab」体验好。
func (s *Service) LoginWithPasswordOrPhone(account, password, ip string) (token, csrf string, user *model.User, err error) {
	user, err = s.VerifyPasswordOrPhone(account, password, ip)
	if err != nil {
		return "", "", nil, err
	}
	return s.issueSession(user)
}

func (s *Service) VerifyPasswordOrPhone(account, password, ip string) (*model.User, error) {
	account = strings.TrimSpace(account)
	if err := s.CheckLoginAttempts(ip); err != nil {
		return nil, err
	}
	var u model.User
	var e error
	if phoneRe.MatchString(account) || strings.HasPrefix(account, "+86") {
		normalized, nerr := NormalizePhone(account)
		if nerr != nil {
			return nil, nerr
		}
		e = s.db.Where("phone = ? AND disabled = ?", normalized, false).First(&u).Error
	} else {
		e = s.db.Where("username = ? AND disabled = ?", strings.ToLower(account), false).First(&u).Error
	}
	if e != nil {
		if e == gorm.ErrRecordNotFound {
			s.RecordLoginFailure(ip)
			return nil, apperr.Unauthorized("账号或密码错误")
		}
		return nil, e
	}
	if hashPassword(password, u.Salt) != u.PasswordHash {
		s.RecordLoginFailure(ip)
		return nil, apperr.Unauthorized("账号或密码错误")
	}
	s.ClearLoginAttempts(ip)
	return &u, nil
}

// issueSession 为已校验过身份的账号签发会话（登录/注册/绑定的公共尾部）。
func (s *Service) issueSession(u *model.User) (token, csrf string, user *model.User, err error) {
	token, csrf, err = s.createSession(u, 4)
	if err != nil {
		return "", "", nil, err
	}
	return token, csrf, u, nil
}

// BindPhone 给已登录账号绑定/换绑手机号。
//
// 走独立的 bind 用途：login 用途要求在发码阶段号码就已绑过账号，
// 而绑定新号码时它必然还没绑 —— 用 login 会在发码处就被拦死。
func (s *Service) BindPhone(userID, phone, code string) (*model.User, error) {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return nil, err
	}
	if e := s.VerifyPhoneCode(normalized, PhonePurposeBind, code); e != nil {
		return nil, e
	}
	taken, err := s.phoneTaken(normalized, userID)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, apperr.Conflict("该手机号已绑定其他账号")
	}
	if e := s.UpdateAccount(context.Background(), userID, func(tx *gorm.DB) error {
		return tx.Model(&model.User{}).Where("id = ?", userID).Update("phone", normalized).Error
	}); e != nil {
		return nil, e
	}
	var u model.User
	if e := s.db.Where("id = ?", userID).First(&u).Error; e != nil {
		return nil, e
	}
	return &u, nil
}

// maskPhone 手机号打码（138****8000），用于默认昵称与前端展示。
func maskPhone(p string) string {
	if len(p) < 7 {
		return p
	}
	return p[:3] + "****" + p[len(p)-4:]
}

// MaskPhone 供 handler 层展示用。
func MaskPhone(p string) string { return maskPhone(p) }
