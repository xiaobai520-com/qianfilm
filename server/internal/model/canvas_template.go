package model

import "time"

type CanvasTemplate struct {
	ID             string `gorm:"primaryKey;type:varchar(36)"`
	Kind           string `gorm:"type:varchar(16);not null;index:idx_canvas_template_kind_enabled,priority:1"`
	Name           string `gorm:"type:varchar(100);not null"`
	Description    string `gorm:"type:varchar(240);not null"`
	Image          string `gorm:"type:varchar(1024);not null"`
	Cover          string `gorm:"type:varchar(1024)"`
	SceneGridCount int    `gorm:"not null;default:0"`
	Prompt         string `gorm:"type:text;not null"`
	Sort           int    `gorm:"column:sort_order;not null"`
	Enabled        bool   `gorm:"not null;index:idx_canvas_template_kind_enabled,priority:2"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}
