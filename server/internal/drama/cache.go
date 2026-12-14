package drama

import (
	"sync"
	"time"
)

// Cache 极简进程内 TTL 缓存。
//
// 为什么不复用 internal/cache（Redis）：短剧目录是纯公开只读数据，
// 丢缓存只会多打一次上游，不存在一致性要求；而 Redis 未配置时那套客户端
// 是「永不命中」，会让这个模块在单机部署上完全没有缓存保护。
// 所以用进程内 map 兜底，多实例时每个实例各存一份，代价可接受。
//
// nil 安全：Client.cache 为 nil 时 get 永远 miss、set 是空操作。
type Cache struct {
	mu      sync.RWMutex
	items   map[string]item
	maxSize int
}

type item struct {
	body    []byte
	expires time.Time
}

// 上限按条数控制。分类树 1 条、列表 3 分钟过期（翻页最多几十条）、
// 详情 10 分钟（用户点进去的剧不会太多），2000 条足够，超了顺手清过期项。
const cacheMaxItems = 2000

func newCache() *Cache {
	return &Cache{items: make(map[string]item, 64), maxSize: cacheMaxItems}
}

// get 命中且未过期才返回。
func (c *Cache) get(key string) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	it, ok := c.items[key]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if time.Now().After(it.expires) {
		// 惰性删除：读到过期才清，不必起后台 goroutine 扫全表
		c.mu.Lock()
		delete(c.items, key)
		c.mu.Unlock()
		return nil, false
	}
	return it.body, true
}

// set 写入并设置过期时间。写满时先做一次全表过期清理，
// 仍然超限就直接放弃写入（宁可少缓存，也不能让内存无上限增长）。
func (c *Cache) set(key string, body []byte, ttl time.Duration) {
	if c == nil || len(body) == 0 || ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) >= c.maxSize {
		now := time.Now()
		for k, v := range c.items {
			if now.After(v.expires) {
				delete(c.items, k)
			}
		}
		if len(c.items) >= c.maxSize {
			return
		}
	}
	c.items[key] = item{body: body, expires: time.Now().Add(ttl)}
}

// Size 当前缓存条数，仅用于诊断日志。
func (c *Cache) Size() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.items)
}
