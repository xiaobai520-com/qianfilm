// Package cache 基于 Redis 的读缓存：
// 热点接口（模板列表、商品目录、公开配置）不再每次打库。
//
// 约定：
//   - Redis 未配置/连不上时整体降级为「永不命中」，业务不受影响；
//   - 缓存值用 JSON，读侧反序列化失败视作未命中并顺手删除脏键；
//   - key 统一带 qianfilm:cache: 前缀，方便运维按前缀清理。
package cache

import (
	"context"
	"encoding/json"
	"log"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const keyPrefix = "qianfilm:cache:"

const cacheCommandTimeout = 200 * time.Millisecond

// Client 缓存客户端，nil 安全。
type Client struct {
	rdb    *redis.Client
	prefix string
	hits   atomic.Int64
	misses atomic.Int64
	errors atomic.Int64
}

// Stats 命中统计，用于 /api/admin/cache 与压测验证。
type Stats struct {
	Hits    int64  `json:"hits"`
	Misses  int64  `json:"misses"`
	Errors  int64  `json:"errors"`
	Enabled bool   `json:"enabled"`
	Prefix  string `json:"prefix"`
}

var defaultClient *Client

// ttlNanos 全局基础 TTL（默认 60s），由 CACHE_TTL_SECONDS 注入。
// 列表类短缓存取它的 1/6（下限 3s），目录类长缓存取它的 5 倍。
var ttlNanos atomic.Int64

// SetTTL 设置基础 TTL，<=0 时保持默认 60s。
func SetTTL(d time.Duration) {
	if d > 0 {
		ttlNanos.Store(int64(d))
	}
}

// TTL 基础 TTL。
func TTL() time.Duration {
	if v := ttlNanos.Load(); v > 0 {
		return time.Duration(v)
	}
	return 60 * time.Second
}

// Short 高频变化的短缓存（列表、用量统计）。
func Short() time.Duration {
	d := TTL() / 6
	if d < 3*time.Second {
		d = 3 * time.Second
	}
	return d
}

// Long 极少变化的目录类缓存（内置模板、商品目录）。
func Long() time.Duration {
	d := TTL() * 5
	if d < 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

// New 构造客户端；rdb 为 nil 时返回 nil，调用方用 Default() 拿到的可能是 nil。
func New(rdb *redis.Client) *Client {
	if rdb == nil {
		return nil
	}
	return &Client{rdb: rdb, prefix: keyPrefix}
}

// SetDefault 设置全局实例（启动时调用）。
func SetDefault(c *Client) { defaultClient = c }

// Default 返回全局实例，可能为 nil。
func Default() *Client { return defaultClient }

// Enabled 是否可用。
func (c *Client) Enabled() bool { return c != nil && c.rdb != nil }

// Get 读取并反序列化；返回 true 表示命中。
func (c *Client) Get(ctx context.Context, key string, dst any) bool {
	if !c.Enabled() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, cacheCommandTimeout)
	defer cancel()
	raw, err := c.rdb.Get(ctx, c.prefix+key).Bytes()
	if err != nil {
		if err != redis.Nil {
			c.errors.Add(1)
			log.Printf("[cache] 读取失败 key=%s err=%v", key, err)
		}
		c.misses.Add(1)
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		c.errors.Add(1)
		c.misses.Add(1)
		_ = c.rdb.Del(ctx, c.prefix+key).Err()
		return false
	}
	c.hits.Add(1)
	return true
}

// Set 写入并设置 TTL。
func (c *Client) Set(ctx context.Context, key string, value any, ttl time.Duration) {
	if !c.Enabled() {
		return
	}
	raw, err := json.Marshal(value)
	if err != nil {
		c.errors.Add(1)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, cacheCommandTimeout)
	defer cancel()
	if err := c.rdb.Set(ctx, c.prefix+key, raw, ttl).Err(); err != nil {
		c.errors.Add(1)
		log.Printf("[cache] 写入失败 key=%s err=%v", key, err)
	}
}

// Del 主动失效。
func (c *Client) Del(ctx context.Context, keys ...string) {
	if !c.Enabled() || len(keys) == 0 {
		return
	}
	full := make([]string, 0, len(keys))
	for _, k := range keys {
		full = append(full, c.prefix+k)
	}
	ctx, cancel := context.WithTimeout(ctx, cacheCommandTimeout)
	defer cancel()
	if err := c.rdb.Del(ctx, full...).Err(); err != nil {
		c.errors.Add(1)
		log.Printf("[cache] 删除失败 keys=%v err=%v", keys, err)
	}
}

// DelPrefix 按业务前缀批量失效（例如模板全量变更后清 user:42:templates:*）。
func (c *Client) DelPrefix(ctx context.Context, prefix string) {
	if !c.Enabled() {
		return
	}
	iter := c.rdb.Scan(ctx, 0, c.prefix+prefix+"*", 200).Iterator()
	var batch []string
	for iter.Next(ctx) {
		batch = append(batch, iter.Val())
		if len(batch) >= 200 {
			_ = c.rdb.Del(ctx, batch...).Err()
			batch = batch[:0]
		}
	}
	if len(batch) > 0 {
		_ = c.rdb.Del(ctx, batch...).Err()
	}
}

// Stats 返回累计命中/未命中。
func (c *Client) Stats() Stats {
	if c == nil {
		return Stats{Enabled: false}
	}
	return Stats{
		Hits:    c.hits.Load(),
		Misses:  c.misses.Load(),
		Errors:  c.errors.Load(),
		Enabled: c.Enabled(),
		Prefix:  c.prefix,
	}
}
