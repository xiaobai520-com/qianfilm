package model

import "time"

// SiteDocument 是运营后台可编辑的站内法律文本（用户协议、隐私协议等）。
//
// 单独一张表而不是塞进 provider_settings / billing_commerce_policy：
//   - 它跟模型密钥、商品定价的生命周期完全无关；
//   - 公开接口要按 slug 直接读，不能被账务表的 revision/权限逻辑带进来；
//   - 以后新增「会员服务协议」「退款规则」只需要加一个 slug，不动表结构。
type SiteDocument struct {
	Slug      string    `gorm:"column:slug;primaryKey;size:32"`
	Title     string    `gorm:"column:title;size:120;not null"`
	Content   string    `gorm:"column:content;type:longtext;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;autoUpdateTime"`
}

func (SiteDocument) TableName() string { return "site_documents" }
