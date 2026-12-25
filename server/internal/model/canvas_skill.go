package model

// CanvasSkill is text only. Empty OwnerID denotes an official skill.
type CanvasSkill struct {
	ID          string `gorm:"primaryKey;type:varchar(36)" json:"id"`
	OwnerID     string `gorm:"index;type:varchar(36);not null" json:"-"`
	Name        string `gorm:"type:varchar(100);not null" json:"name"`
	Description string `gorm:"type:varchar(300);not null" json:"description"`
	Markdown    string `gorm:"type:text;not null" json:"markdown,omitempty"`
	Enabled     bool   `gorm:"not null" json:"enabled"`
	Revision    int64  `gorm:"not null;default:1" json:"revision"`
}
