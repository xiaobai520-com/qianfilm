package provider

import (
	"context"
	"database/sql"
	"log"
	"sync/atomic"
	"time"
)

// Runtime 持有「当前生效」的 provider 配置快照，支持后台改完即时生效。
//
// 以前的流程是：改 .env → 重启进程 → 新配置才生效。换模型、换密钥是运营最常做的
// 操作，改文件 + 重启对非技术用户等于「改不了」。
//
// 这里的关键是 **Config 必须当作不可变快照**：换配置 = 构建一份新的 *Config，
// 再原子换掉指针；读方一律 rt.Get() 拿一份快照用完。绝不可以就地改字段 ——
// string 是两个机器字（指针 + 长度），写和读并发会出现「新指针配旧长度」的撕裂读，
// 生成任务跑到一半时后台点保存就可能崩。
type Runtime struct {
	p atomic.Pointer[runtimeConfig]
}

type runtimeConfig struct {
	config   *Config
	revision int
}

func NewRuntime(c *Config) *Runtime {
	rt := &Runtime{}
	if c == nil {
		c, _ = LoadConfig()
	}
	rt.p.Store(&runtimeConfig{config: c})
	return rt
}

// Get 返回当前快照。永远非 nil（构造时兜底 LoadConfig）。
func (r *Runtime) Get() *Config {
	if r == nil {
		return nil
	}
	if current := r.p.Load(); current != nil {
		return current.config
	}
	c, _ := LoadConfig()
	return c
}

func (r *Runtime) SetSaved(c *Config, revision int) {
	if r == nil || c == nil {
		return
	}
	next := &runtimeConfig{config: c, revision: revision}
	for {
		current := r.p.Load()
		if current != nil && revision <= current.revision {
			return
		}
		if r.p.CompareAndSwap(current, next) {
			return
		}
	}
}

// FollowSettings updates other API processes after an admin saves to the same DB.
// Read failures leave the last good config active.
func (r *Runtime) FollowSettings(ctx context.Context, db *sql.DB) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	readFailed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			data, revision, err := LoadSettings(readCtx, db)
			cancel()
			if err != nil {
				if !readFailed && ctx.Err() == nil {
					log.Printf("[provider] 无法读取后台模型配置，保留当前版本: %v", err)
				}
				readFailed = true
				continue
			}
			readFailed = false
			if current := r.p.Load(); current != nil && current.revision >= revision {
				continue
			}
			cfg, err := LoadConfig()
			if err != nil {
				log.Printf("[provider] 无法构建模型配置，保留当前版本: %v", err)
				continue
			}
			ApplySettings(cfg, data)
			r.SetSaved(cfg, revision)
		}
	}
}
