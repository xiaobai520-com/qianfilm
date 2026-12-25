package config

import (
	"errors"
	"os"
	"strings"

	"qianfilm/internal/bonnie"
)

func (c *Config) BonnieDirectLogin() (*bonnie.Client, error) {
	secret, err := bonnieSecret("BONNIE_DIRECT_CLIENT_SECRET")
	if err != nil {
		return nil, err
	}
	smsSecret, err := bonnieSecret("BONNIE_SMS_CLIENT_SECRET")
	if err != nil {
		return nil, err
	}
	return bonnie.New(bonnie.Config{
		BaseURL: c.BonnieBaseURL, AllowLocalHTTP: c.Env == "local",
		ClientID: strings.TrimSpace(os.Getenv("BONNIE_DIRECT_CLIENT_ID")), ClientSecret: secret, SMSSecret: smsSecret,
	})
}

func bonnieSecret(name string) (string, error) {
	if path := strings.TrimSpace(os.Getenv(name + "_FILE")); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", errors.New("无法读取 " + name + "_FILE")
		}
		return strings.TrimSpace(string(data)), nil
	}
	return strings.TrimSpace(os.Getenv(name)), nil
}

// BonnieWallet 返回共享积分扣分客户端。地址留空时返回 nil，消息保留在本地
// bonnie_point_outbox，配置后由补偿循环继续投递。
func (c *Config) BonnieWallet() (*bonnie.PointsClient, error) {
	base := strings.TrimSpace(os.Getenv("BONNIE_WALLET_BASE_URL"))
	if base == "" {
		base = strings.TrimSpace(os.Getenv("BONNIE_BASE_URL"))
	}
	if base == "" {
		base = "https://iam.yuanjet.com"
	}
	if err := bonnie.ValidatePointsBaseURL(base); err != nil {
		return nil, err
	}
	clientID := strings.TrimSpace(os.Getenv("BONNIE_WALLET_CLIENT_ID"))
	if clientID == "" {
		clientID = strings.TrimSpace(os.Getenv("BONNIE_WEB_CLIENT_ID"))
	}
	secret := strings.TrimSpace(os.Getenv("BONNIE_WALLET_CLIENT_SECRET"))
	if secret == "" {
		secret = strings.TrimSpace(os.Getenv("BONNIE_WEB_CLIENT_SECRET"))
	}
	secretFile := strings.TrimSpace(os.Getenv("BONNIE_WALLET_CLIENT_SECRET_FILE"))
	if secretFile == "" {
		secretFile = strings.TrimSpace(os.Getenv("BONNIE_WEB_CLIENT_SECRET_FILE"))
	}
	if secret == "" && secretFile != "" {
		data, err := os.ReadFile(secretFile)
		if err != nil {
			return nil, errors.New("无法读取 BONNIE_WALLET_CLIENT_SECRET_FILE")
		}
		secret = strings.TrimSpace(string(data))
	}
	if clientID == "" || secret == "" {
		return nil, nil
	}
	return bonnie.NewPointsClient(base, clientID, secret), nil
}
