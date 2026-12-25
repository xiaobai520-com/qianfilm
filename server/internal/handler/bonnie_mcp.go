package handler

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

const (
	bonnieMCPIssuer       = "bonnie-iam"
	bonnieMCPTokenType    = "bonnie-mcp+jwt"
	bonnieMCPTokenTTL     = 300
	bonnieMCPMaxBodyBytes = 26 << 20
)

var (
	bonnieMCPProductPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	bonnieMCPSubjectPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)
)

// bonnieMCP is the product side of Bonnie's Streamable HTTP MCP integration.
// Every request carries a five-minute Ed25519 JWT issued by Bonnie IAM; the
// token identifies the Bonnie user (`sub`) and the bound application (`aud`).
type bonnieMCP struct {
	publicKey ed25519.PublicKey
	appID     string
	product   string
	origins   map[string]bool

	once sync.Once
	http http.Handler
}

type bonnieMCPPrincipalKey struct{}

type bonnieMCPPrincipal struct {
	Sub     string
	Product string
	AppID   string
	User    *model.User
}

func (h *BonnieDramaHandler) configureMCPFromEnv() error {
	rawKey := strings.TrimSpace(os.Getenv("BONNIE_MCP_PUBLIC_KEY"))
	if path := strings.TrimSpace(os.Getenv("BONNIE_MCP_PUBLIC_KEY_FILE")); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return errors.New("无法读取 BONNIE_MCP_PUBLIC_KEY_FILE")
		}
		rawKey = strings.TrimSpace(string(data))
	}
	appID := strings.TrimSpace(os.Getenv("BONNIE_MCP_APP_ID"))
	if appID == "" {
		appID = strings.TrimSpace(os.Getenv("BONNIE_WALLET_CLIENT_ID"))
	}
	if appID == "" {
		appID = strings.TrimSpace(os.Getenv("BONNIE_DIRECT_CLIENT_ID"))
	}
	product := strings.TrimSpace(os.Getenv("BONNIE_MCP_PRODUCT"))
	if product == "" {
		product = "qianfilm"
	}
	if rawKey == "" {
		// Wallet/direct-login app ids are common even when MCP is not enabled.
		// Only an explicit MCP app id without a key is a configuration error.
		if strings.TrimSpace(os.Getenv("BONNIE_MCP_APP_ID")) != "" {
			return errors.New("Bonnie MCP 配置不完整：需要 BONNIE_MCP_PUBLIC_KEY")
		}
		return nil
	}
	if appID == "" {
		return errors.New("Bonnie MCP 配置不完整：需要 BONNIE_MCP_APP_ID")
	}
	if !bonnieMCPProductPattern.MatchString(product) {
		return errors.New("BONNIE_MCP_PRODUCT 必须匹配 [a-z][a-z0-9-]{1,31}")
	}
	key, err := parseBonnieMCPPublicKey(rawKey)
	if err != nil {
		return err
	}
	origins := map[string]bool{}
	for _, raw := range strings.Split(os.Getenv("BONNIE_MCP_ALLOWED_ORIGINS"), ",") {
		if origin := strings.TrimRight(strings.TrimSpace(raw), "/"); origin != "" {
			origins[strings.ToLower(origin)] = true
		}
	}
	if len(origins) == 0 {
		origins["https://bonnie.yuanjet.com"] = true
	}
	h.mcp = &bonnieMCP{publicKey: key, appID: appID, product: product, origins: origins}
	return h.validateMCPSchemas()
}

func (h *BonnieDramaHandler) validateMCPSchemas() (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("Bonnie MCP 工具定义无效: %v", recovered)
		}
	}()
	h.newMCPServer(&bonnieMCPPrincipal{User: &model.User{}})
	return nil
}

// ConfigureMCP replaces the environment-derived MCP configuration. It is used
// by tests and by deployments that inject the key through a secret manager.
func (h *BonnieDramaHandler) ConfigureMCP(publicKey ed25519.PublicKey, appID, product string) error {
	if !bonnieMCPProductPattern.MatchString(product) {
		return errors.New("Bonnie MCP product 无效")
	}
	if len(publicKey) != ed25519.PublicKeySize {
		return errors.New("Bonnie MCP 公钥长度无效")
	}
	if strings.TrimSpace(appID) == "" {
		return errors.New("Bonnie MCP appId 不能为空")
	}
	h.mcp = &bonnieMCP{publicKey: publicKey, appID: strings.TrimSpace(appID), product: product,
		origins: map[string]bool{"https://bonnie.yuanjet.com": true}}
	return h.validateMCPSchemas()
}

func (m *bonnieMCP) enabled() bool {
	return m != nil && len(m.publicKey) == ed25519.PublicKeySize && m.appID != "" && m.product != ""
}

func parseBonnieMCPPublicKey(raw string) (ed25519.PublicKey, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "BEGIN") {
		block, _ := pem.Decode([]byte(raw))
		if block == nil {
			return nil, errors.New("Bonnie MCP 公钥 PEM 无效")
		}
		switch block.Type {
		case "CERTIFICATE":
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, errors.New("Bonnie MCP 证书无法解析")
			}
			key, ok := cert.PublicKey.(ed25519.PublicKey)
			if !ok || len(key) != ed25519.PublicKeySize {
				return nil, errors.New("Bonnie MCP 证书不是 Ed25519")
			}
			return key, nil
		default:
			parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err != nil {
				return nil, errors.New("Bonnie MCP 公钥无法解析")
			}
			key, ok := parsed.(ed25519.PublicKey)
			if !ok || len(key) != ed25519.PublicKeySize {
				return nil, errors.New("Bonnie MCP 公钥不是 Ed25519")
			}
			return key, nil
		}
	}
	for _, encoding := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		if data, err := encoding.DecodeString(raw); err == nil && len(data) == ed25519.PublicKeySize {
			return ed25519.PublicKey(data), nil
		}
	}
	if data, err := hex.DecodeString(raw); err == nil && len(data) == ed25519.PublicKeySize {
		return ed25519.PublicKey(data), nil
	}
	return nil, errors.New("Bonnie MCP 公钥必须是 Ed25519 PEM、base64 或 hex")
}

// MCPAuth authenticates every request to the MCP endpoint. The token is issued
// by Bonnie IAM and is not a Qianfilm session; the Bonnie `sub` is the only
// identity accepted for tool calls.
func (h *BonnieDramaHandler) MCPAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		if !h.MCPEnabled() {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, map[string]any{
				"code": "MCP_SIGNING_NOT_CONFIGURED", "message": "Bonnie MCP 验签公钥尚未配置",
			})
			return
		}
		if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" && !h.mcp.originAllowed(origin) {
			log.Printf("[bonnie-mcp] 来源被拒绝 origin=%q", origin)
			c.AbortWithStatusJSON(http.StatusForbidden, map[string]any{
				"code": "MCP_ORIGIN_NOT_ALLOWED", "message": "MCP 请求来源不被允许",
			})
			return
		}
		if c.Request.ContentLength > bonnieMCPMaxBodyBytes {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, map[string]any{
				"code": "MCP_BODY_TOO_LARGE", "message": "MCP 请求体不能超过 26 MB",
			})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bonnieMCPMaxBodyBytes)
		raw := mcpBearerToken(c.GetHeader("Authorization"))
		if raw == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, map[string]any{
				"code": "MCP_UNAUTHORIZED", "message": "缺少 Bonnie MCP 凭证",
			})
			return
		}
		principal, err := h.mcp.verifyToken(raw)
		if err != nil {
			log.Printf("[bonnie-mcp] 凭证校验失败: %v", err)
			c.AbortWithStatusJSON(http.StatusUnauthorized, map[string]any{
				"code": "MCP_UNAUTHORIZED", "message": "Bonnie MCP 凭证无效或已过期",
			})
			return
		}
		user, err := h.mcp.lookupUser(h.db, principal.Sub)
		if err != nil {
			var linked *mcpUserError
			if errors.As(err, &linked) {
				log.Printf("[bonnie-mcp] 关联账号校验失败 sub=%s code=%s", principal.Sub, linked.code)
				c.AbortWithStatusJSON(linked.status, map[string]any{
					"code": linked.code, "message": linked.message,
				})
				return
			}
			log.Printf("[bonnie-mcp] 查询关联账号失败 sub=%s: %v", principal.Sub, err)
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, map[string]any{
				"code": "MCP_USER_LOOKUP_FAILED", "message": "暂时无法校验千影账号，请稍后重试",
			})
			return
		}
		principal.User = user
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), bonnieMCPPrincipalKey{}, &principal))
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}

func mcpBearerToken(header string) string {
	scheme, token, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// MCPHandler returns the Streamable HTTP handler for the published MCP
// endpoint. Stateless mode avoids session state: every request is authorized
// by its own five-minute JWT.
func (h *BonnieDramaHandler) MCPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.MCPEnabled() {
			http.Error(w, "Bonnie MCP not configured", http.StatusServiceUnavailable)
			return
		}
		h.mcp.once.Do(func() {
			h.mcp.http = mcpsdk.NewStreamableHTTPHandler(
				func(r *http.Request) *mcpsdk.Server {
					principal, _ := r.Context().Value(bonnieMCPPrincipalKey{}).(*bonnieMCPPrincipal)
					if principal == nil || principal.User == nil {
						return nil
					}
					// A server bound to this request's principal keeps the
					// stateless transport from having to carry identity in a
					// session. Tool handlers close over the verified user.
					return h.newMCPServer(principal)
				},
				&mcpsdk.StreamableHTTPOptions{
					Stateless: true, JSONResponse: true,
					OnRequestSummary: func(_ context.Context, summary mcpsdk.StreamableHTTPRequestSummary) {
						if summary.Method == "" {
							return
						}
						id := ""
						if summary.RequestID.IsValid() {
							id = fmt.Sprintf("%v", summary.RequestID.Raw())
						}
						log.Printf("[bonnie-mcp] rpc method=%q id=%s", summary.Method, id)
					},
				},
			)
		})
		h.mcp.http.ServeHTTP(w, r)
	})
}

func (m *bonnieMCP) originAllowed(raw string) bool {
	if m == nil {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	origin := strings.ToLower(parsed.Scheme + "://" + parsed.Host)
	if m.origins[origin] {
		return true
	}
	// Local development keeps the real browser origins usable without
	// weakening the production allow-list.
	if parsed.Scheme == "http" {
		host := strings.ToLower(parsed.Hostname())
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

func (m *bonnieMCP) verifyToken(raw string) (bonnieMCPPrincipal, error) {
	if m == nil || !m.enabled() {
		return bonnieMCPPrincipal{}, errors.New("MCP 未配置")
	}
	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodEdDSA {
			return nil, fmt.Errorf("unexpected alg %s", token.Method.Alg())
		}
		if typ, _ := token.Header["typ"].(string); typ != bonnieMCPTokenType {
			return nil, fmt.Errorf("unexpected typ %q", typ)
		}
		return m.publicKey, nil
	}, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer(bonnieMCPIssuer),
		jwt.WithAudience(m.appID), jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second))
	if err != nil || token == nil || !token.Valid {
		return bonnieMCPPrincipal{}, errors.New("token 无效")
	}
	sub, _ := claims["sub"].(string)
	product, _ := claims["product"].(string)
	iat, iatOK := claims["iat"].(float64)
	exp, expOK := claims["exp"].(float64)
	if !iatOK || !expOK || iat != float64(int64(iat)) || exp != float64(int64(exp)) {
		return bonnieMCPPrincipal{}, errors.New("时间声明无效")
	}
	if int64(exp)-int64(iat) != bonnieMCPTokenTTL {
		return bonnieMCPPrincipal{}, errors.New("凭证有效期不符合约定")
	}
	if int64(iat) > time.Now().Add(60*time.Second).Unix() {
		return bonnieMCPPrincipal{}, errors.New("签发时间在未来")
	}
	if product != m.product {
		return bonnieMCPPrincipal{}, errors.New("产品标识不匹配")
	}
	if !bonnieMCPSubjectPattern.MatchString(sub) {
		return bonnieMCPPrincipal{}, errors.New("sub 无效")
	}
	return bonnieMCPPrincipal{Sub: sub, Product: product, AppID: m.appID}, nil
}

type mcpUserError struct {
	status  int
	code    string
	message string
}

func (e *mcpUserError) Error() string { return e.message }

func (m *bonnieMCP) lookupUser(db *gorm.DB, sub string) (*model.User, error) {
	var user model.User
	err := db.Where("bonnie_sub = ?", sub).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &mcpUserError{status: http.StatusForbidden, code: "DRAMA_USER_NOT_LINKED",
			message: "Bonnie 账号尚未关联千影账号"}
	}
	if err != nil {
		return nil, err
	}
	if user.Disabled {
		return nil, &mcpUserError{status: http.StatusForbidden, code: "DRAMA_USER_DISABLED",
			message: "千影账号已停用"}
	}
	if !user.UsesBonnieWallet() {
		return nil, &mcpUserError{status: http.StatusForbidden, code: "DRAMA_USER_NOT_LINKED",
			message: "Bonnie 账号尚未关联千影账号"}
	}
	return &user, nil
}

func mcpToolError(err error) error {
	if err == nil {
		return nil
	}
	var drama *DramaError
	if errors.As(err, &drama) {
		if drama.Code != "" {
			return fmt.Errorf("%s：%s", drama.Code, drama.Message)
		}
		return errors.New(drama.Message)
	}
	var app *apperr.AppError
	if errors.As(err, &app) {
		if app.Code != "" {
			return fmt.Errorf("%s：%s", app.Code, app.Message)
		}
		return errors.New(app.Message)
	}
	log.Printf("[bonnie-mcp] 工具执行失败: %v", err)
	return errors.New("千影短剧服务暂时不可用，请稍后重试")
}
