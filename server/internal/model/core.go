package model

import "time"

// Project 对应原 projects 表。原表为 id + data(JSON) + version，
// 这里保留 Data 列做完整兼容，同时把高频筛选字段拆成真实列以便 SQL 查询与索引。
type Project struct {
	ID        string `gorm:"primaryKey;type:varchar(36)"`
	OwnerID   string `gorm:"index:idx_project_owner;type:varchar(36)"`
	Title     string `gorm:"type:varchar(120);index"`
	Data      string `gorm:"type:longtext;not null"`
	Version   int64  `gorm:"not null;default:1"`
	Archived  bool   `gorm:"index"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Project) TableName() string { return "projects" }

// Revision 项目历史版本，对应原 revisions 表。
type Revision struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	ProjectID string `gorm:"index:idx_rev_project;type:varchar(36);not null"`
	Version   int64  `gorm:"not null"`
	Data      string `gorm:"type:longtext;not null"`
	CreatedAt time.Time
}

func (Revision) TableName() string { return "revisions" }

// Job 任务队列，对应原 jobs 表。Redis 负责调度，
// MySQL 保留完整记录以支持历史查询、幂等与重启恢复。
type Job struct {
	ID                  string `gorm:"primaryKey;type:varchar(36)"`
	ProjectID           string `gorm:"index:idx_job_project;type:varchar(36)"`
	OwnerID             string `gorm:"index;type:varchar(36)"`
	Kind                string `gorm:"type:varchar(32);index"`
	Status              string `gorm:"type:varchar(16);index"`
	Progress            int    `gorm:"not null;default:0"`
	Input               string `gorm:"type:longtext;not null"`
	Error               string `gorm:"type:text"`
	GenerationErrorCode string `gorm:"type:varchar(500);not null;default:''" json:"-"`
	IdempotencyKey      string `gorm:"type:varchar(120);uniqueIndex"`
	BillingDeadline     int64  `gorm:"not null;default:0"`
	RunID               string `gorm:"type:varchar(32);not null;default:''" json:"-"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (Job) TableName() string { return "jobs" }

// JobAwaitingBonnie is persisted until the shared wallet confirms a freeze.
const JobAwaitingBonnie = "billing_pending"

// Inline text calls share the job ledger but execute in the HTTP stream.
const JobInlineCanvasText = "canvas-text-stream"
const JobSegmentEnhance = "segment-enhance"
const JobBonnieAudio = "bonnie-audio"

type BonnieAudioResult struct {
	URL   string `json:"url"`
	Model string `json:"model"`
}

// JobTrace stores an execution or a model HTTP call without changing the job state.
type JobTrace struct {
	ID          uint64     `gorm:"primaryKey;autoIncrement;index:idx_job_trace_job,priority:2" json:"id"`
	JobID       string     `gorm:"type:varchar(36);not null;index:idx_job_trace_job,priority:1" json:"-"`
	ExecutionID uint64     `json:"executionId,omitempty"`
	Type        string     `gorm:"type:varchar(12);not null" json:"type"`
	TargetIndex int        `json:"targetIndex"`
	TargetID    string     `gorm:"type:varchar(128)" json:"targetId,omitempty"`
	Method      string     `gorm:"type:varchar(8)" json:"method,omitempty"`
	Endpoint    string     `gorm:"type:longtext" json:"endpoint,omitempty"`
	StatusCode  int        `json:"statusCode,omitempty"`
	Request     string     `gorm:"type:longtext" json:"request,omitempty"`
	Response    string     `gorm:"type:longtext" json:"response,omitempty"`
	Error       string     `gorm:"type:longtext" json:"error,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
}

// Library 全局资产库，对应原 library 表。
type Library struct {
	ID        string `gorm:"primaryKey;type:varchar(36)"`
	OwnerID   string `gorm:"index;type:varchar(36)"`
	Kind      string `gorm:"type:varchar(24);index"`
	Name      string `gorm:"type:varchar(120)"`
	Data      string `gorm:"type:longtext;not null"`
	Archived  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Library) TableName() string { return "library" }

// Folder 资产文件夹。
type Folder struct {
	ID        string `gorm:"primaryKey;type:varchar(36)"`
	OwnerID   string `gorm:"index;type:varchar(36)"`
	Name      string `gorm:"type:varchar(80);not null"`
	CreatedAt time.Time
}

func (Folder) TableName() string { return "folders" }

// AssetFolder 资产与文件夹的关联。
type AssetFolder struct {
	AssetID  string `gorm:"primaryKey;type:varchar(36)"`
	FolderID string `gorm:"index;type:varchar(36)"`
}

func (AssetFolder) TableName() string { return "asset_folders" }

// User 账号。
type User struct {
	ID           string `gorm:"primaryKey;type:varchar(36)"`
	Username     string `gorm:"type:varchar(64);uniqueIndex;not null"`
	DisplayName  string `gorm:"type:varchar(64);not null"`
	Salt         string `gorm:"type:varchar(32);not null"`
	PasswordHash string `gorm:"type:varchar(128);not null"`
	Disabled     bool   `gorm:"not null;default:false"`
	// Avatar 头像地址（/media/xxx 或外部 URL）。空串表示用昵称首字显示。
	Avatar string `gorm:"type:varchar(512);not null;default:''"`
	// Bio 个人简介，个人中心可编辑；广场作品详情会展示作者简介。
	Bio string `gorm:"type:varchar(200);not null;default:''"`
	// Phone 手机号（登录名之一）。空串表示这个账号没绑手机。
	//
	// 唯一索引必须带 default:'' 才建得出来：MySQL 的唯一索引允许多个 NULL，
	// 但 GORM 把 string 零值写成空串而不是 NULL，102 个历史账号会在建索引时
	// 直接撞 Duplicate entry ''。所以用普通索引保证查询，唯一性由业务层校验。
	Phone string `gorm:"type:varchar(20);index;not null;default:''"`
	// WechatOpenID 微信 UnionID/OpenID（登录名之一）。空串表示没绑微信。
	//
	// 现在登录页还没接微信，字段先落库：绑定关系一旦建立就不该因为
	// 「功能没上线」而反复改表。业务层同样自己做唯一性校验。
	WechatOpenID string `gorm:"type:varchar(128);index;not null;default:''"`
	// BonnieSub 关联经 IAM API 验证的 Bonnie 用户 ID，用于保留既有映射。
	BonnieSub    *string `gorm:"type:varbinary(128);uniqueIndex" json:"-"`
	BonnieWallet bool    `gorm:"not null;default:false" json:"-"`
	CreatedAt    time.Time
}

// UsesBonnieWallet reports whether the user has a verified Bonnie identity.
func (u *User) UsesBonnieWallet() bool {
	return u != nil && u.BonnieSub != nil && *u.BonnieSub != ""
}

func (User) TableName() string { return "users" }

// WechatMiniIdentity keeps OpenIDs scoped to the issuing mini program.
type WechatMiniIdentity struct {
	AppID  string `gorm:"type:varbinary(32);primaryKey;uniqueIndex:ux_wechat_mini_user"`
	OpenID string `gorm:"type:varbinary(128);primaryKey"`
	UserID string `gorm:"type:varchar(36);not null;uniqueIndex:ux_wechat_mini_user"`
}

// PhoneCode 短信验证码。
//
// 为什么落库而不是只放 Redis：本地开发常见「没装 Redis」，
// 只放 Redis 会让整个手机号登录在开发机上直接不可用；
// 而验证码量级极小（每人每 60 秒一条），用表存完全够，还顺带留下审计痕迹。
//
// 只存 code 的 sha256，不存明文：库被读走也不能拿去登录。
type PhoneCode struct {
	// Phone 手机号，与 Purpose 组成主键 —— 同一号码的「注册码」和「登录码」互不覆盖。
	Phone   string `gorm:"primaryKey;type:varchar(20)"`
	Purpose string `gorm:"primaryKey;type:varchar(16)"`
	// CodeHash 验证码的 sha256。
	CodeHash string `gorm:"type:varchar(64);not null"`
	// ExpiresAt / SentAt 毫秒时间戳，与原项目其它时间字段口径一致。
	ExpiresAt int64 `gorm:"not null"`
	SentAt    int64 `gorm:"not null"`
	// Attempts 已校验失败次数。超过 5 次作废，防暴力穷举 6 位码。
	Attempts int `gorm:"not null;default:0"`
}

func (PhoneCode) TableName() string { return "phone_codes" }

// Session 会话。token 只存 sha256 哈希，原文不落库。
type Session struct {
	TokenHash string    `gorm:"primaryKey;type:varchar(64)"`
	UserID    string    `gorm:"index;type:varchar(36);not null"`
	CSRF      string    `gorm:"type:varchar(64);not null"`
	MiniAppID string    `gorm:"type:varchar(32);not null;default:''"`
	ExpiresAt time.Time `gorm:"index"`
	CreatedAt time.Time
}

func (Session) TableName() string { return "sessions" }

// Ownership 内容归属，对应原 ownership 表。
type Ownership struct {
	EntityID string `gorm:"primaryKey;type:varchar(36)"`
	UserID   string `gorm:"index:idx_owner_user;type:varchar(36);not null"`
	Kind     string `gorm:"index:idx_owner_user;type:varchar(24);not null"`
}

func (Ownership) TableName() string { return "ownership" }

// MediaOwnership 媒体文件归属，用于统计磁盘占用。
type MediaOwnership struct {
	Name   string `gorm:"primaryKey;type:varchar(255)"`
	UserID string `gorm:"index;type:varchar(36);not null"`
	Bytes  int64  `gorm:"not null"`
}

func (MediaOwnership) TableName() string { return "media_ownership" }

// WorkspacePreference 用户偏好（界面语言/自定义风格），对应原 workspace_preferences。
type WorkspacePreference struct {
	UserID string `gorm:"primaryKey;type:varchar(36)"`
	Data   string `gorm:"type:longtext;not null"`
}

// SystemAdmin 系统管理员表，对应原 system_admins（admin-identity.mjs）。
type SystemAdmin struct {
	UserID    string `gorm:"primaryKey;type:varchar(36)"`
	CreatedAt time.Time
}

func (SystemAdmin) TableName() string { return "system_admins" }

// SystemAdminAudit 管理操作审计，对应原 system_admin_audit。
type SystemAdminAudit struct {
	ID        string `gorm:"primaryKey;type:varchar(36)"`
	Actor     string `gorm:"type:varchar(64);not null"`
	Action    string `gorm:"type:varchar(64);not null"`
	Target    string `gorm:"type:varchar(128);not null"`
	CreatedAt time.Time
}

func (SystemAdminAudit) TableName() string { return "system_admin_audit" }

// AccountGrant 一次性授权码（邀请激活 / 密码重置），对应原 account_grants。
// 时间戳与原版一致用毫秒整数。
type AccountGrant struct {
	TokenHash string `gorm:"primaryKey;type:varchar(64)"`
	Kind      string `gorm:"type:varchar(16);not null"`
	Username  string `gorm:"type:varchar(64);not null;index"`
	ExpiresAt int64  `gorm:"not null"`
	UsedAt    *int64
	CreatedAt int64 `gorm:"not null"`
}

func (AccountGrant) TableName() string { return "account_grants" }

// GuestAccount 公共体验账号指针，对应原 guest_account（slot 固定 1）。
type GuestAccount struct {
	Slot   int    `gorm:"primaryKey"`
	UserID string `gorm:"uniqueIndex;type:varchar(36);not null"`
}

func (GuestAccount) TableName() string { return "guest_account" }

func (WorkspacePreference) TableName() string { return "workspace_preferences" }
