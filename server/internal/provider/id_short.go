package provider

import (
	"crypto/rand"
	"encoding/hex"
)

// shortID 生成 6 字节随机十六进制串（12 字符）。
// 用途：上游流式工具调用可能不带 id（部分网关只在非流式返回里给），
// 而 messages 回灌时 assistant.tool_calls[].id 与 tool.tool_call_id 必须一一对应，
// 缺了模型无法把结果和调用对上，表现为「工具调用后原地打转」。
func shortID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "000000000000"
	}
	return hex.EncodeToString(b)
}
