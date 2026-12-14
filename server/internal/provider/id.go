package provider

import (
	"crypto/rand"
	"encoding/hex"
)

// newID 生成 32 位十六进制 id，对齐原版 uid()（crypto.randomUUID 去横线等价物）。
// 分镜落库必须有 id：videoSegments 存的就是这串 id，缺了会导致视频任务
// 报「分镜不存在」、前端也点不中镜头。
func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
