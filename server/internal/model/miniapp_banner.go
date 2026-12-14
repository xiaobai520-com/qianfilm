package model

import "time"

// MiniAppBanner 小程序首页顶部轮播图。
//
// 一张图 + 三行文案（角标 / 主标题 / 副标题）。后台可排序、停用；
// 小程序只取 enabled=true 的条目。
type MiniAppBanner struct {
	ID        string `gorm:"primaryKey;type:varchar(36)"`
	Image     string `gorm:"type:varchar(1024)"`
	Badge     string `gorm:"type:varchar(64)"`
	Title     string `gorm:"type:varchar(200)"`
	Subtitle  string `gorm:"type:varchar(300)"`
	Sort      int    `gorm:"column:sort_order"`
	Enabled   bool   `gorm:"index:idx_miniapp_banner_enabled"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (MiniAppBanner) TableName() string { return "miniapp_banners" }
