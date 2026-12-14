// Package recycle 回收站：被「重新识别」替换掉的镜头 / 分段 / 视频 / 分镜图的
// 保存、查询与到期清理。
//
// 只做两件事：写入快照、按到期时间删行。恢复逻辑在 handler 里（要动项目 JSON，
// 必须走 repo 的事务与乐观锁）。
package recycle

import (
	"time"

	"gorm.io/gorm"

	"qianfilm/internal/model"
)

// Retention 回收站保留时长：60 天。
//
// 用户口径是「60 天自动清除」，所以这里用固定常量而不是可配置项 ——
// 可配置的保留期会让「我的东西怎么没了」变成一句没法解释的话。
const Retention = 60 * 24 * time.Hour

const (
	CanvasImage = "canvas_image"
	CanvasVideo = "canvas_video"
)

func IsCanvasMedia(kind string) bool {
	return kind == CanvasImage || kind == CanvasVideo
}

// Expiry 根据创建时间算到期时间。
func Expiry(created time.Time) time.Time { return created.Add(Retention) }

// Save 批量写入回收站。调用方（worker）通常忽略错误：生成本身已经成功，
// 不该因为「回收站没记上」把整个任务判失败。
func Save(db *gorm.DB, items []model.RecycleItem) error {
	if db == nil || len(items) == 0 {
		return nil
	}
	return db.CreateInBatches(items, 50).Error
}

// PurgeExpired 删除已过期条目，返回删除行数。
func PurgeExpired(db *gorm.DB, now time.Time) (int64, error) {
	if db == nil {
		return 0, nil
	}
	res := db.Where("expires_at <= ?", now).Delete(&model.RecycleItem{})
	return res.RowsAffected, res.Error
}

// DaysLeft 剩余天数（向上取整，最小 0），列表展示「还剩 N 天」。
func DaysLeft(expires time.Time, now time.Time) int {
	d := expires.Sub(now)
	if d <= 0 {
		return 0
	}
	days := int(d / (24 * time.Hour))
	if d%(24*time.Hour) > 0 {
		days++
	}
	return days
}
