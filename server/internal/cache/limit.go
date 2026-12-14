package cache

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// Take reserves one attempt, atomically with the expiry and optional cooldown.
// The returned duration is the time until another attempt is allowed.
func (c *Client) Take(ctx context.Context, key string, maxAttempts int, window, cooldown time.Duration) (time.Duration, error) {
	if !c.Enabled() || maxAttempts <= 0 {
		return 0, nil
	}
	key = "qianfilm:limit:" + key
	ctx, cancel := context.WithTimeout(ctx, cacheCommandTimeout)
	defer cancel()
	wait, err := takeAttempt.Run(ctx, c.rdb, []string{key, key + ":cooldown"}, maxAttempts, window.Milliseconds(), cooldown.Milliseconds()).Int64()
	return time.Duration(wait) * time.Millisecond, err
}

var takeAttempt = redis.NewScript(`
local count = tonumber(redis.call('GET', KEYS[1]) or '0')
if count >= tonumber(ARGV[1]) then
    return math.max(1, redis.call('PTTL', KEYS[1]))
end
local cooldown = tonumber(ARGV[3])
if cooldown > 0 then
    local wait = redis.call('PTTL', KEYS[2])
    if wait > 0 then return wait end
    redis.call('SET', KEYS[2], '1', 'PX', cooldown)
end
if redis.call('INCR', KEYS[1]) == 1 then
    redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
`)
