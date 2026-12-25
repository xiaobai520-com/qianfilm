package handler

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
)

const (
	miniProfileScene = 1
	miniCommentScene = 2
	miniWorkScene    = 3
	miniUploadScene  = 4
	miniImageReview  = 2
	miniAudioReview  = 1
)

type MiniContentOptions struct {
	AppID, Secret                   string
	PushToken, LegacyEncodingAESKey string
	PublicOrigin, SettingsSecret    string
	DataDir, MediaDir, FFmpeg       string
}

type MiniContentSafety struct {
	db            *gorm.DB
	client        *miniPhoneClient
	pushToken     string
	legacyPushKey []byte
	keyCipher     cipher.AEAD
	setupIssue    string
	origin        string
	auditDir      string
	mediaDir      string
	ffmpeg        string
}

func NewMiniContentSafety(db *gorm.DB, opts MiniContentOptions) *MiniContentSafety {
	m := &MiniContentSafety{
		db: db, client: newMiniPhoneClient(opts.AppID, opts.Secret), pushToken: strings.TrimSpace(opts.PushToken),
		legacyPushKey: parseMiniPushKey(opts.LegacyEncodingAESKey), keyCipher: newMiniSettingsCipher(opts.SettingsSecret),
		origin: strings.TrimRight(opts.PublicOrigin, "/"), auditDir: filepath.Join(opts.DataDir, "wechat-media-review"),
		mediaDir: opts.MediaDir, ffmpeg: orDefault(opts.FFmpeg, "ffmpeg"),
	}
	origin, err := url.Parse(opts.PublicOrigin)
	switch {
	case db == nil:
		m.setupIssue = "小程序审核数据库不可用"
	case opts.AppID == "" || opts.Secret == "" || m.pushToken == "":
		m.setupIssue = "请先配置小程序 AppID、AppSecret 和微信消息推送 Token"
	case err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "":
		m.setupIssue = "小程序审核需要微信可访问的 HTTPS 站点地址"
	default:
		if err := os.MkdirAll(m.auditDir, 0700); err != nil {
			m.setupIssue = "无法创建微信审核临时目录"
		}
	}
	return m
}

func parseMiniPushKey(raw string) []byte {
	raw = strings.TrimSpace(raw)
	if len(raw) != 43 {
		return nil
	}
	key, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return nil
	}
	return key
}

// Derive a separate encryption key from the existing server secret for settings at rest.
func newMiniSettingsCipher(secret string) cipher.AEAD {
	if secret == "" {
		return nil
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "qianfilm/wechat-mini-push-key/v1", 32)
	if err != nil {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	aead, _ := cipher.NewGCMWithRandomNonce(block)
	return aead
}

func (m *MiniContentSafety) sealPushKey(raw string) (string, error) {
	key := parseMiniPushKey(raw)
	if key == nil {
		return "", apperr.New("请填写微信公众平台提供的 43 位 EncodingAESKey")
	}
	if m == nil || m.keyCipher == nil {
		return "", apperr.WithStatus(http.StatusServiceUnavailable, "暂时无法保存微信消息推送密钥")
	}
	return base64.RawStdEncoding.EncodeToString(m.keyCipher.Seal(nil, nil, key, nil)), nil
}

func (m *MiniContentSafety) savedPushKey(snap features.Snapshot) []byte {
	if m == nil || m.keyCipher == nil || snap.MiniContentKeyCiphertext == "" {
		return nil
	}
	sealed, err := base64.RawStdEncoding.DecodeString(snap.MiniContentKeyCiphertext)
	if err != nil {
		return nil
	}
	key, err := m.keyCipher.Open(nil, nil, sealed, nil)
	if err != nil || len(key) != 32 {
		return nil
	}
	return key
}

type miniContentStatus struct {
	KeyConfigured bool   `json:"keyConfigured"`
	SetupIssue    string `json:"setupIssue,omitempty"`
}

func (m *MiniContentSafety) status(snap features.Snapshot) miniContentStatus {
	if m == nil {
		return miniContentStatus{SetupIssue: "小程序审核服务未就绪"}
	}
	status := miniContentStatus{KeyConfigured: m.savedPushKey(snap) != nil, SetupIssue: m.setupIssue}
	if status.SetupIssue == "" && !status.KeyConfigured {
		status.SetupIssue = "请先保存微信消息推送的 EncodingAESKey"
	}
	return status
}

type miniContentSubject struct {
	userID, openID string
}

func (m *MiniContentSafety) subject(c *gin.Context) (*miniContentSubject, error) {
	snap := features.Current()
	if !snap.MiniContentSecurity {
		return nil, nil
	}
	appID := c.GetString("wechatMiniAppID")
	if appID == "" && (!c.GetBool("authViaBearer") || c.GetHeader("X-Qianfilm-Client") == "app") {
		return nil, nil
	}
	if m.status(snap).SetupIssue != "" {
		return nil, miniSafetyUnavailable()
	}
	if appID != "" && appID != m.client.appID {
		return nil, miniReauthorize()
	}
	user := middleware.CurrentUser(c)
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	var identity model.WechatMiniIdentity
	if err := m.db.WithContext(c.Request.Context()).Where("app_id = ? AND user_id = ?", m.client.appID, user.ID).Take(&identity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, miniReauthorize()
		}
		return nil, miniSafetyUnavailable()
	}
	if !wechatOpenIDPattern.MatchString(identity.OpenID) {
		return nil, miniReauthorize()
	}
	return &miniContentSubject{userID: user.ID, openID: identity.OpenID}, nil
}

type wechatSafetyReply struct {
	ErrCode *int   `json:"errcode"`
	TraceID string `json:"trace_id"`
	Result  struct {
		Suggest string `json:"suggest"`
	} `json:"result"`
}

func (m *MiniContentSafety) check(ctx context.Context, endpoint string, input any) (wechatSafetyReply, error) {
	var reply wechatSafetyReply
	rejected := ""
	for attempt := 0; attempt < 2; attempt++ {
		token, err := m.client.accessToken(ctx, rejected)
		if err != nil {
			return reply, miniSafetyUnavailable()
		}
		reply = wechatSafetyReply{}
		if err := m.client.post(ctx, endpoint+"?access_token="+url.QueryEscape(token), input, &reply); err != nil || reply.ErrCode == nil {
			return reply, miniSafetyUnavailable()
		}
		switch *reply.ErrCode {
		case 0:
			return reply, nil
		case 40001, 42001:
			rejected = token
		case 40003, 43104, 61010:
			return reply, miniReauthorize()
		default:
			return reply, miniSafetyUnavailable()
		}
	}
	return reply, miniSafetyUnavailable()
}

func (m *MiniContentSafety) text(ctx context.Context, subject *miniContentSubject, scene int, fields ...string) error {
	if subject == nil {
		return nil
	}
	var values []string
	for _, field := range fields {
		if value := strings.TrimSpace(field); value != "" {
			values = append(values, value)
		}
	}
	// Use Unicode rather than byte length and overlap requests so a word at a
	// split boundary is still reviewed. Do not discard the tail of a script.
	characters := []rune(strings.Join(values, "\n"))
	for start := 0; start < len(characters); start += 2450 {
		end := min(start+2500, len(characters))
		reply, err := m.check(ctx, "/wxa/msg_sec_check", map[string]any{
			"openid": subject.openID, "version": 2, "scene": scene, "content": string(characters[start:end]),
		})
		if err != nil {
			return err
		}
		switch reply.Result.Suggest {
		case "pass":
		case "risky", "review":
			return apperr.WithCode(http.StatusUnprocessableEntity, "MINI_TEXT_REVIEW_REJECTED", "文字未通过微信内容安全检测，请修改后重试")
		default:
			return miniSafetyUnavailable()
		}
		if end == len(characters) {
			break
		}
	}
	return nil
}

func miniReauthorize() error {
	return apperr.WithCode(http.StatusConflict, "MINI_CONTENT_REAUTHORIZE", "请重新打开小程序并使用微信手机号快捷登录后重试")
}

func miniSafetyUnavailable() error {
	return apperr.WithStatus(http.StatusServiceUnavailable, "微信内容安全检测暂不可用，请稍后重试")
}
