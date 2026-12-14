package billing

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"regexp"
	"strings"

	"qianfilm/internal/apperr"
)

// paymentFields 各支付渠道需要的环境变量（对齐 config.mjs）。
var paymentFields = map[string][]string{
	"wechat": {"WECHAT_APP_ID", "WECHAT_MCH_ID", "WECHAT_SERIAL_NO", "WECHAT_PRIVATE_KEY_FILE",
		"WECHAT_PLATFORM_KEY_ID", "WECHAT_PLATFORM_PUBLIC_KEY_FILE", "WECHAT_API_V3_KEY_FILE"},
	"alipay": {"ALIPAY_APP_ID", "ALIPAY_SELLER_ID", "ALIPAY_PRIVATE_KEY_FILE", "ALIPAY_PUBLIC_KEY_FILE"},
}

// normalizePaymentKey 对齐 normalizePaymentKey()：解析 PEM/DER 私钥或公钥，
// 校验 RSA ≥2048 位，返回 PEM 编码（私钥 pkcs8 / 公钥 spki）。
func normalizePaymentKey(raw, kind string) (string, error) {
	var key any
	var err error
	if strings.Contains(raw, "-----BEGIN") {
		block, _ := pem.Decode([]byte(raw))
		if block == nil {
			return "", apperr.New("支付 RSA 密钥格式不正确，须为至少 2048 位")
		}
		key, err = parsePEMKey(block.Bytes, kind)
	} else {
		der, e := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		if e != nil {
			return "", apperr.New("支付 RSA 密钥格式不正确，须为至少 2048 位")
		}
		key, err = parseDERKey(der, kind)
	}
	if err != nil || !isRSA2048(key) {
		return "", apperr.New("支付 RSA 密钥格式不正确，须为至少 2048 位")
	}
	return exportPEM(key, kind)
}

func parsePEMKey(der []byte, kind string) (any, error) {
	if kind == "private" {
		if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
			return k, nil
		}
		if k, err := x509.ParsePKCS1PrivateKey(der); err == nil {
			return k, nil
		}
		return nil, apperr.New("bad key")
	}
	if k, err := x509.ParsePKIXPublicKey(der); err == nil {
		return k, nil
	}
	if k, err := x509.ParsePKCS1PublicKey(der); err == nil {
		return k, nil
	}
	return nil, apperr.New("bad key")
}

func parseDERKey(der []byte, kind string) (any, error) {
	if kind == "private" {
		if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
			return k, nil
		}
		if k, err := x509.ParsePKCS1PrivateKey(der); err == nil {
			return k, nil
		}
		return nil, apperr.New("bad key")
	}
	if k, err := x509.ParsePKIXPublicKey(der); err == nil {
		return k, nil
	}
	if k, err := x509.ParsePKCS1PublicKey(der); err == nil {
		return k, nil
	}
	return nil, apperr.New("bad key")
}

func isRSA2048(key any) bool {
	switch k := key.(type) {
	case *rsa.PrivateKey:
		return k.N.BitLen() >= 2048
	case *rsa.PublicKey:
		return k.N.BitLen() >= 2048
	}
	return false
}

func exportPEM(key any, kind string) (string, error) {
	var der []byte
	var typ string
	switch k := key.(type) {
	case *rsa.PrivateKey:
		var err error
		der, err = x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			return "", err
		}
		typ = "PRIVATE KEY"
	case *rsa.PublicKey:
		der = x509.MarshalPKCS1PublicKey(k)
		typ = "PUBLIC KEY"
	default:
		return "", apperr.New("bad key")
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})), nil
}

var (
	wechatAppIDRe = regexp.MustCompile(`^wx[\da-z]{16}$`)
	wechatMchRe   = regexp.MustCompile(`^\d{8,12}$`)
	digits16Re    = regexp.MustCompile(`^\d{16}$`)
)

// WechatMiniMode distinguishes Mini Program checkout from web JSAPI OAuth.
const WechatMiniMode = "mini-jsapi"

// WechatMiniCredentials uses the legacy pair only when no Mini Program settings are supplied.
func WechatMiniCredentials(env Env) (appID, secret string) {
	appKey, secretKey := "WECHAT_MINI_APP_ID", "WECHAT_MINI_APP_SECRET_FILE"
	if strings.TrimSpace(env(appKey)) == "" && strings.TrimSpace(env(secretKey)) == "" {
		appKey, secretKey = "WECHAT_APP_ID", "WECHAT_APP_SECRET_FILE"
	}
	appID = strings.TrimSpace(env(appKey))
	if !wechatAppIDRe.MatchString(appID) {
		return "", ""
	}
	return appID, file(env, secretKey)
}

func wechatModes(env Env, miniReady bool) []string {
	modes := []string{"native"}
	if env("WECHAT_H5_ENABLED") == "true" {
		modes = append(modes, "h5")
	}
	if file(env, "WECHAT_APP_SECRET_FILE") != "" {
		modes = append(modes, "jsapi")
	}
	if miniReady {
		modes = append(modes, WechatMiniMode)
	}
	return modes
}

// InspectPaymentConfig 对齐 inspectPaymentConfig()：检查各渠道配置完整性。
func InspectPaymentConfig(env func(string) string) map[string]any {
	channels := map[string]any{}
	h := sha256.New()
	for _, channel := range []string{"wechat", "alipay"} {
		fields := paymentFields[channel]
		missing := []string{}
		errors := []string{}
		for _, key := range fields {
			val := env(key)
			h.Write([]byte(key + "\x00" + val + "\x00"))
			if strings.TrimSpace(val) == "" {
				missing = append(missing, key)
				continue
			}
			if strings.HasSuffix(key, "_FILE") {
				raw, err := os.ReadFile(val)
				if err != nil {
					errors = append(errors, key)
					continue
				}
				trimmed := strings.TrimSpace(string(raw))
				h.Write([]byte(trimmed))
				if strings.Contains(key, "API_V3") {
					if len([]byte(trimmed)) != 32 {
						errors = append(errors, key)
					}
				} else if _, err := normalizePaymentKey(trimmed, func() string {
					if strings.Contains(key, "PRIVATE") {
						return "private"
					}
					return "public"
				}()); err != nil {
					errors = append(errors, key)
				}
			}
		}
		if env("WECHAT_APP_ID") != "" && channel == "wechat" && !wechatAppIDRe.MatchString(env("WECHAT_APP_ID")) {
			errors = append(errors, "WECHAT_APP_ID")
		}
		if env("WECHAT_MCH_ID") != "" && channel == "wechat" && !wechatMchRe.MatchString(env("WECHAT_MCH_ID")) {
			errors = append(errors, "WECHAT_MCH_ID")
		}
		if channel == "alipay" {
			for _, k := range []string{"ALIPAY_APP_ID", "ALIPAY_SELLER_ID"} {
				if env(k) != "" && !digits16Re.MatchString(env(k)) {
					errors = append(errors, k)
				}
			}
		}
		channels[channel] = map[string]any{
			"configured": len(missing) == 0 && len(errors) == 0,
			"missing":    missing, "errors": errors,
		}
	}
	for _, k := range []string{"PAYMENT_PUBLIC_ORIGIN", "PUBLIC_ORIGIN", "WECHAT_H5_ENABLED", "ALIPAY_SANDBOX", "WECHAT_APP_SECRET_FILE", "WECHAT_MINI_APP_ID", "WECHAT_MINI_APP_SECRET_FILE"} {
		h.Write([]byte(k + "\x00" + env(k) + "\x00"))
	}
	return map[string]any{"channels": channels, "fingerprint": hex.EncodeToString(h.Sum(nil))}
}

// PaymentReadiness 对齐 paymentReadiness()：各渠道就绪报告（含诊断缓存）。
func PaymentReadiness(env func(string) string) []map[string]any {
	cfg := InspectPaymentConfig(env)
	channels := cfg["channels"].(map[string]any)
	fingerprint := strOf(cfg["fingerprint"])
	report := map[string]any{}
	if diagFile := env("PAYMENT_DIAGNOSTICS_FILE"); diagFile != "" {
		if raw, err := os.ReadFile(diagFile); err == nil {
			_ = json.Unmarshal(raw, &report)
		}
	}
	fresh := false
	if report != nil && strOf(report["fingerprint"]) == fingerprint {
		fresh = true
	}
	var out []map[string]any
	for _, id := range []string{"wechat", "alipay"} {
		c := channels[id].(map[string]any)
		entry := map[string]any{
			"id": id, "configured": c["configured"],
			"connection": "unchecked", "checkedAt": nil,
		}
		if fresh {
			if rch, ok := report["channels"].(map[string]any); ok {
				if ch, ok := rch[id].(map[string]any); ok {
					entry["connection"] = strOf(ch["connection"])
					if entry["connection"] == "" {
						entry["connection"] = "unchecked"
					}
					entry["checkedAt"] = strOf(report["checkedAt"])
				}
			}
		}
		if id == "wechat" {
			_, miniSecret := WechatMiniCredentials(env)
			modes := wechatModes(env, miniSecret != "")
			entry["modes"] = modes
			entry["jsapiConfigured"] = contains(modes, "jsapi")
		} else {
			entry["modes"] = []string{"page", "wap"}
		}
		out = append(out, entry)
	}
	return out
}
