package provider

import "sync/atomic"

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
	p atomic.Pointer[Config]
}

func NewRuntime(c *Config) *Runtime {
	rt := &Runtime{}
	if c == nil {
		c, _ = LoadConfig()
	}
	rt.p.Store(c)
	return rt
}

// Get 返回当前快照。永远非 nil（构造时兜底 LoadConfig）。
func (r *Runtime) Get() *Config {
	if r == nil {
		return nil
	}
	c := r.p.Load()
	if c == nil {
		// 理论上不会发生；给个空配置避免调用点 nil 崩溃。
		c, _ = LoadConfig()
	}
	return c
}

func (r *Runtime) Set(c *Config) {
	if r == nil || c == nil {
		return
	}
	r.p.Store(c)
}
