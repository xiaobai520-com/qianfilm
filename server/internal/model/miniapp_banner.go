package model

import "time"

const (
	BannerMiniApp = "miniapp"
	BannerPC      = "pc"
)

// MiniAppBanner stores home banners. Platform keeps the existing miniapp rows
// separate from PC home banners in the same table.
//
// 一张图 + 三行文案（角标 / 主标题 / 副标题）。后台可排序、停用；
// 小程序只取 enabled=true 的条目。
type MiniAppBanner struct {
	ID        string `gorm:"primaryKey;type:varchar(36)"`
	Platform  string `gorm:"type:varchar(12);not null;default:miniapp;index:idx_banner_platform_enabled,priority:1"`
	Image     string `gorm:"type:varchar(1024)"`
	Badge     string `gorm:"type:varchar(64)"`
	Title     string `gorm:"type:varchar(200)"`
	Subtitle  string `gorm:"type:varchar(300)"`
	Link      string `gorm:"type:varchar(1024);not null;default:''"`
	Sort      int    `gorm:"column:sort_order"`
	Enabled   bool   `gorm:"index:idx_miniapp_banner_enabled;index:idx_banner_platform_enabled,priority:2"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (MiniAppBanner) TableName() string { return "miniapp_banners" }
