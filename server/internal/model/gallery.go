package model

import "time"

// GalleryWork 广场作品。
//
// 一条作品是公开的分集成片，或一份可复制的画布。画布作品的 EpisodeID 为空。
// 同一个 (owner_id, project_id, episode_id) 只保留一条：用户反复点「公开」
// 是「更新这条」，不是「再发一条」，所以 Publish 走 upsert 而不是 insert，
// 否则广场上会堆满同一集的多个副本。
//
// Visibility 只有 public / private 两值：
//   - private 是默认值，作品只存在于用户自己的「我的发布」列表；
//   - public 才出现在广场 feed。
//
// 撤下（改成 private）不删数据，评论也一起留着 —— 重新公开时评论还在，
// 这是运营上的预期（撤下通常只是临时下架）。
type GalleryWork struct {
	ID        string `gorm:"primaryKey;type:varchar(32)"`
	OwnerID   string `gorm:"index:idx_gallery_owner;type:varchar(36);not null"`
	OwnerName string `gorm:"type:varchar(64)"`
	ProjectID string `gorm:"index:idx_gallery_episode;type:varchar(36)"`
	EpisodeID string `gorm:"index:idx_gallery_episode;type:varchar(36)"`

	Title       string `gorm:"type:varchar(160)"`
	Description string `gorm:"type:varchar(500)"`
	// Assets is the publish-time snapshot of the assets actually used by this
	// episode. Only these images are readable by other users; it must not be
	// derived from the whole project at read time, otherwise publishing one
	// episode would expose every asset in the project.
	Assets string `gorm:"type:longtext"`
	// Script is the script snapshot the author chose to publish with the video.
	Script string `gorm:"type:longtext"`
	// CanvasSnapshot is private server data. Only copying a public work can
	// materialize it as an editable project.
	CanvasSnapshot  string `gorm:"type:longtext" json:"-"`
	CanvasNodeCount int    `gorm:"not null;default:0"`
	// ScriptPublished is a read-only flag selected for feed cards so the client
	// knows whether "remix from script" is available without shipping the body.
	ScriptPublished bool    `gorm:"->"`
	Cover           string  `gorm:"type:varchar(1024)"`
	Video           string  `gorm:"type:varchar(1024);not null"`
	Duration        float64 `gorm:"not null;default:0"`
	Ratio           string  `gorm:"type:varchar(16)"`

	Visibility   string `gorm:"type:varchar(12);index;not null;default:public"`
	LikeCount    int    `gorm:"not null;default:0"`
	CommentCount int    `gorm:"not null;default:0"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (GalleryWork) TableName() string { return "gallery_works" }

// CanvasMediaGrant lets a recipient use media included in a copied canvas,
// even if the original author later withdraws the publication.
type CanvasMediaGrant struct {
	UserID string `gorm:"primaryKey;type:varchar(36)"`
	Name   string `gorm:"primaryKey;type:varchar(255)"`
}

func (CanvasMediaGrant) TableName() string { return "canvas_media_grants" }

// GalleryComment 广场评论。只有一层，不做楼中楼
// —— 用户要的是「能评论」，盖楼会立刻引出通知/连坐删除/分页这些不存在的能力。
type GalleryComment struct {
	ID        string `gorm:"primaryKey;type:varchar(32)"`
	WorkID    string `gorm:"index:idx_gallery_comment_work;type:varchar(32);not null"`
	OwnerID   string `gorm:"index;type:varchar(36)"`
	OwnerName string `gorm:"type:varchar(64)"`
	Content   string `gorm:"type:varchar(1000);not null"`
	CreatedAt time.Time
}

func (GalleryComment) TableName() string { return "gallery_comments" }

// GalleryLike 点赞去重表。复合主键天然防重复点赞，
// 计数列 LikeCount 只是展示用的冗余，真正的「有没有点过」查这张表。
type GalleryLike struct {
	WorkID    string `gorm:"primaryKey;type:varchar(32)"`
	UserID    string `gorm:"primaryKey;type:varchar(36)"`
	CreatedAt time.Time
}

func (GalleryLike) TableName() string { return "gallery_likes" }
