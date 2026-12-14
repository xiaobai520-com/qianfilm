package model

import "time"

// Follow 关注关系：FollowerID 关注了 FolloweeID。
//
// 复合主键天然去重，重复点关注不会产生第二条；取消关注直接删行。
// 不用 gorm 的 Association 是为了避免自动建外键 —— 这个库历史上被手工改过，
// 外键约束会让「删用户」变成一串级联问题。
type Follow struct {
	FollowerID string `gorm:"primaryKey;type:varchar(36)"`
	FolloweeID string `gorm:"primaryKey;type:varchar(36);index:idx_follow_followee"`
	CreatedAt  time.Time
}

func (Follow) TableName() string { return "follows" }
