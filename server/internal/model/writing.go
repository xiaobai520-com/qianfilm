package model

// WritingResource 小说/模板，对应原 writing_resources 表。
// data 存完整 JSON（与原项目一致，结构变更无需 DDL）。
type WritingResource struct {
	ID     string `gorm:"primaryKey;type:varchar(36)"`
	UserID string `gorm:"index:idx_writing_owner;type:varchar(36)"`
	Kind   string `gorm:"index:idx_writing_owner;type:varchar(24)"`
	Data   string `gorm:"type:longtext;not null"`
}

func (WritingResource) TableName() string { return "writing_resources" }

// WritingHistory 修订历史，对应原 writing_history 表。
// 原表 id 是 INTEGER PRIMARY KEY（自增），created_at 是 TEXT。
type WritingHistory struct {
	ID         uint   `gorm:"primaryKey;autoIncrement"`
	ResourceID string `gorm:"index:idx_writing_history_resource;type:varchar(36)"`
	Version    int    `gorm:"not null"`
	Data       string `gorm:"type:longtext;not null"`
	CreatedAt  string `gorm:"type:varchar(40);not null"`
}

func (WritingHistory) TableName() string { return "writing_history" }
