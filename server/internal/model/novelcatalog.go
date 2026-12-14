package model

// NovelCatalog 外部小说书目（追书神器目录快照）。
//
// 与 WritingResource 的区别：
//   - WritingResource 是「用户自己导入、带正文」的小说，能直接改编；
//   - NovelCatalog 只是「书目信息」，没有正文，用于选题与检索，
//     想看正文得去原站（source_url）。
//
// 数据由 scripts/import-novel-catalog 离线导入，运行期只读，
// 所以没有 user_id、没有 revision，全局共享一份。
type NovelCatalog struct {
	ID           string  `gorm:"primaryKey;type:varchar(16)" json:"id"`
	Title        string  `gorm:"type:varchar(120);not null;index:idx_novel_catalog_title,length:32" json:"title"`
	Author       string  `gorm:"type:varchar(80);index:idx_novel_catalog_author,length:32" json:"author"`
	Protagonist  string  `gorm:"type:varchar(80)" json:"protagonist"`
	Category     string  `gorm:"type:varchar(32)" json:"category"`
	CatSlug      string  `gorm:"type:varchar(24);index:idx_novel_catalog_cat,priority:1" json:"catSlug"`
	WordCountWan float64 `gorm:"type:decimal(10,2);default:0" json:"wordCountWan"`
	Status       string  `gorm:"type:varchar(16);index:idx_novel_catalog_status" json:"status"`
	Intro        string  `gorm:"type:text" json:"intro"`
	LastChapter  string  `gorm:"type:varchar(200)" json:"lastChapter"`
	UpdatedAtSrc string  `gorm:"type:varchar(24);index:idx_novel_catalog_updated" json:"updated"`
	Cover        string  `gorm:"type:varchar(255)" json:"cover"`
	SourceURL    string  `gorm:"type:varchar(255)" json:"sourceUrl"`
}

func (NovelCatalog) TableName() string { return "novel_catalog" }

// NovelCatalogCategory 分类汇总，导入时重算，避免每次 COUNT(*) 扫全表。
type NovelCatalogCategory struct {
	Slug      string `gorm:"primaryKey;type:varchar(24)" json:"slug"`
	Name      string `gorm:"type:varchar(32)" json:"name"`
	Count     int    `gorm:"not null;default:0" json:"count"`
	SortOrder int    `gorm:"not null;default:0" json:"sortOrder"`
}

func (NovelCatalogCategory) TableName() string { return "novel_catalog_categories" }
