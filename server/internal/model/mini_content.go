package model

import "time"

// WechatMediaReview links a short-lived audit copy to the WeChat request.
// The original user media and the text submitted for review are not stored here.
type WechatMediaReview struct {
	ID        string    `gorm:"primaryKey;type:char(64)"`
	AppID     string    `gorm:"type:varbinary(32);not null;index:idx_wechat_media_trace"`
	TraceID   *string   `gorm:"type:varbinary(128);index:idx_wechat_media_trace"`
	Token     string    `gorm:"type:char(32);not null;uniqueIndex"`
	Extension string    `gorm:"type:varchar(10);not null;default:''"`
	ExpiresAt time.Time `gorm:"index;not null"`
}

// WechatMediaVerdict is separate from the request so a callback can arrive
// before the submit response's trace_id has been committed to the database.
type WechatMediaVerdict struct {
	AppID     string    `gorm:"type:varbinary(32);primaryKey"`
	TraceID   string    `gorm:"type:varbinary(128);primaryKey"`
	State     string    `gorm:"type:varchar(12);not null"`
	ExpiresAt time.Time `gorm:"index;not null"`
}
