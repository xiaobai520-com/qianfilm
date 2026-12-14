package model

import "time"

// AppVersion 客户端安装包的一个版本（安卓 APK / 桌面端 exe、dmg 等）。
//
// 为什么单独一张表而不是塞进 provider_settings 的 JSON：
//   - 版本是「一条一条追加」的流水式数据，要能按时间倒序列出、按平台分组；
//   - 下载次数要原子自增（MySQL `downloads = downloads + 1`），JSON 里做不了；
//   - 发布/下线是单条状态变更，不该每次整体重写一个 JSON。
//
// 安装包本体存在 DATA_DIR/apps/ 下，不进 media 目录：
//   - /media/* 要求登录，安装包下载必须匿名可下；
//   - SweepLocalMedia 只清 media 根目录，放 media 里会被当临时缓存扫掉。
//
// Stored 是落盘后的随机文件名（不含目录），FileName 是给用户看的原始文件名
// （下载时写进 Content-Disposition）。DownloadURL 非空表示这条版本用的是
// 外部直链（比如已经传到对象存储/应用市场），两者二选一。
type AppVersion struct {
	ID       string `gorm:"primaryKey;type:varchar(36)"`
	Platform string `gorm:"type:varchar(16);index:idx_appver_platform"`
	// Version 是展示用版本号（1.2.0）；BuildNo 是单调递增的构建号，
	// 客户端判断「有没有新版」优先比 build，避免 1.10 与 1.9 的字符串比较踩坑。
	Version   string `gorm:"type:varchar(32)"`
	BuildNo   int    `gorm:"column:build_no"`
	Channel   string `gorm:"type:varchar(16)"` // stable | beta
	Stored    string `gorm:"type:varchar(128)"`
	FileName  string `gorm:"type:varchar(255)"`
	FileBytes int64  `gorm:"column:file_bytes"`
	// DownloadURL 是外部直链；为空且 Stored 非空时，下载地址走 /qianapi/app/download/<id>。
	DownloadURL string `gorm:"type:varchar(512)"`
	Changelog   string `gorm:"type:mediumtext"`
	ForceUpdate bool   `gorm:"column:force_update"`
	Published   bool   `gorm:"index:idx_appver_published"`
	Downloads   int64  `gorm:"column:downloads"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (AppVersion) TableName() string { return "app_versions" }
