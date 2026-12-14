package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
)

func (s *Service) limitKey(kind, identity string) string {
	digest := hmac.New(sha256.New, []byte(s.secret))
	_, _ = digest.Write([]byte(identity))
	return kind + ":" + hex.EncodeToString(digest.Sum(nil))
}

func (s *Service) loginFailureKey(ip string) string {
	return "qianfilm:limit:" + s.limitKey("login", ip)
}

// Login attempts share the existing five-failure threshold and exponential backoff.
var recordLoginFailure = redis.NewScript(`
local failures = redis.call('INCR', KEYS[1])
if failures >= 5 then
    local seconds = math.min(900, 60 * 2 ^ math.min(4, failures - 5))
    redis.call('SET', KEYS[2], '1', 'EX', seconds)
    redis.call('EXPIRE', KEYS[1], seconds)
else
    redis.call('EXPIRE', KEYS[1], 900)
end
return 1
`)

// ReserveSMS limits attempts on both the local and Bonnie SMS channels. The
// local SQL cooldown and Bonnie's own limits still apply when Redis is down.
func (s *Service) ReserveSMS(ctx context.Context, phone string) error {
	wait, err := cache.Default().Take(ctx, s.limitKey("sms", phone), phoneCodeSendLimit, phoneCodeSendWin, phoneCodeCooldown)
	if err != nil || wait <= 0 {
		return nil
	}
	seconds := (wait + time.Second - 1) / time.Second
	return apperr.WithStatus(http.StatusTooManyRequests, fmt.Sprintf("请等待 %d 秒后再获取验证码", seconds))
}
