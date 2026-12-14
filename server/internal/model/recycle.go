package model

import "time"

// RecycleItem 回收站条目：被「重新识别」替换掉的镜头 / 分段 / 视频 / 分镜图。
//
// 为什么单独建表而不是塞回项目 JSON：
//  1. 回收站是**跨项目**的，页面要一次列出所有项目里被替换掉的东西；
//     塞进各自项目 JSON 就得把所有项目反序列化一遍才能列，项目一多直接卡死。
//  2. 过期清理（60 天）必须是按行删除的 SQL，混在项目 JSON 里只能整行重写项目，
//     一次清理要改几十个大 JSON，既慢又容易和用户编辑撞车。
type RecycleItem struct {
	ID           string `gorm:"primaryKey;type:varchar(36)"`
	OwnerID      string `gorm:"index:idx_recycle_owner,priority:1;type:varchar(36);not null"`
	ProjectID    string `gorm:"index;type:varchar(36);not null"`
	ProjectTitle string `gorm:"type:varchar(160)"`
	EpisodeID    string `gorm:"type:varchar(36)"`
	EpisodeTitle string `gorm:"type:varchar(160)"`
	// Kind 条目类型：
	//   segment 一段被重新识别替换掉的分镜（可能含多个镜头）
	//   shot    单个被替换掉的镜头
	//   video   被新生成结果覆盖掉的视频
	//   image   被新生成结果覆盖掉的分镜图
	//   canvas_video / canvas_image  画布中删除的视频或图片
	Kind  string `gorm:"type:varchar(16);index"`
	Label string `gorm:"type:varchar(160)"`
	// Position 恢复时插回本集镜头的原下标（0 表示最前面；超出长度时追加到末尾）。
	Position int `gorm:"not null;default:0"`
	// Size 条目里的镜头个数（列表展示「3 个镜头」用）。
	Size int `gorm:"not null;default:0"`
	// ShotID 视频/分镜图条目指向的镜头 id。
	ShotID string `gorm:"type:varchar(36)"`
	// CanvasNodeID 记录被删除的节点，供画布撤销删除时同步移出历史。
	CanvasNodeID string `gorm:"type:varchar(100)"`
	// MediaURL 视频/分镜图条目的原地址（单条时直接用，列表可显示缩略）。
	MediaURL string `gorm:"type:varchar(512)"`
	// Payload 快照：
	//   segment/shot → 镜头对象数组（保留 video / image / 各版本，恢复后素材还在）
	//   video/image  → [{shotId,url}] 数组
	//   canvas_video/canvas_image → 画布节点及其连线
	Payload   string    `gorm:"type:longtext"`
	CreatedAt time.Time `gorm:"index"`
	// ExpiresAt 到期时间：到期后由后台定时任务彻底删除（默认 60 天）。
	ExpiresAt time.Time `gorm:"index:idx_recycle_expires"`
}

func (RecycleItem) TableName() string { return "recycle_items" }
