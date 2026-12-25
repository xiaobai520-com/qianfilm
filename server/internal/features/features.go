// Package features 功能开关：运营后台可启停全站功能，
// 不用回滚版本、不用改 .env、不用重启。
//
// 与 entitlements（套餐权限）的区别：
//   - entitlements 按「用户买了什么」决定他能用哪些模型/多少额度；
//   - features 是**全站**开关，管的是「这个功能现在要不要露出来」，
//     典型场景：某个数据源还没灌数据（点了是空列表）、某个模块要先下线整改。
//
// 存储：app_features 单行表，data 是 JSON。读不到记录时沿用各项默认值，
// 所以老库升级上来不用手工建数据。
package features

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
	"qianfilm/internal/domain"
)

const slot = 1

// CanvasPromptLimits 限制各类节点自己填写的提示词。0 表示沿用原有上限。
type CanvasPromptLimits struct {
	Video int `json:"video"`
	Image int `json:"image"`
	Audio int `json:"audio"`
	Text  int `json:"text"`
}

func (l CanvasPromptLimits) Valid() bool {
	for _, n := range []int{l.Video, l.Image, l.Audio, l.Text} {
		if n < 0 || n > domain.CanvasPromptMaxChars {
			return false
		}
	}
	return true
}

func (l CanvasPromptLimits) ForTask(kind string) int {
	switch kind {
	case "video":
		return l.Video
	case "image":
		return l.Image
	case "speech":
		return l.Audio
	case "text":
		return l.Text
	default:
		return 0
	}
}

// Snapshot 是一份不可变的开关快照，运行时整体替换指针（无锁读）。
type Snapshot struct {
	// NovelCatalog 小说库「选题书目」页签。
	// false = 前端不显示该页签，后端 /novels/catalog/* 直接 404（"选题书目已在后台关闭"）。
	NovelCatalog             bool               `json:"novelCatalog"`
	CanvasPromptLimits       CanvasPromptLimits `json:"canvasPromptLimits"`
	MiniContentSecurity      bool               `json:"miniContentSecurity"`
	MiniContentKeyCiphertext string             `json:"-"`
}

// storedSnapshot includes server-only settings that never go in API responses.
type storedSnapshot struct {
	Snapshot
	MiniContentKeyCiphertext string `json:"miniContentKeyCiphertext,omitempty"`
}

// Default 保留原有入口；小程序内容安全审核由运营开启。
func Default() Snapshot { return Snapshot{NovelCatalog: true} }

var current atomic.Pointer[Snapshot]

func init() { d := Default(); current.Store(&d) }

// Current 取当前生效的开关。未初始化时返回 Default。
func Current() Snapshot {
	if p := current.Load(); p != nil {
		return *p
	}
	return Default()
}

// Set 覆盖运行时快照（保存后立即生效，不用重启）。
func Set(s Snapshot) { current.Store(&s) }

func InitSchema(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS app_features(
		slot TINYINT NOT NULL PRIMARY KEY,
		data TEXT NOT NULL,
		revision INT NOT NULL DEFAULT 0,
		updated_by VARCHAR(64) NOT NULL DEFAULT '',
		updated_at VARCHAR(40) NOT NULL)`)
	return err
}

func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// Load 读库里的开关并写入运行时快照，返回 (快照, revision)。
func Load(db *sql.DB) (Snapshot, int) {
	out := Default()
	if db == nil {
		Set(out)
		return out, 0
	}
	var raw string
	var rev int
	if err := db.QueryRow("SELECT data,revision FROM app_features WHERE slot=?", slot).Scan(&raw, &rev); err != nil {
		Set(out)
		return out, 0
	}
	// 新字段未写入旧数据时沿用默认值。
	parsed := storedSnapshot{Snapshot: Default()}
	if json.Unmarshal([]byte(raw), &parsed) == nil {
		if !parsed.CanvasPromptLimits.Valid() {
			parsed.CanvasPromptLimits = CanvasPromptLimits{}
		}
		out = parsed.Snapshot
		out.MiniContentKeyCiphertext = parsed.MiniContentKeyCiphertext
	}
	Set(out)
	return out, rev
}

// Save 整份覆盖写入，revision+1；返回新 revision。
func Save(db *sql.DB, actor string, in Snapshot) (int, error) {
	if db == nil {
		return 0, apperr.New("数据库不可用")
	}
	raw, err := json.Marshal(storedSnapshot{Snapshot: in, MiniContentKeyCiphertext: in.MiniContentKeyCiphertext})
	if err != nil {
		return 0, apperr.New("功能开关序列化失败")
	}
	var rev int
	_ = db.QueryRow("SELECT revision FROM app_features WHERE slot=?", slot).Scan(&rev)
	next := rev + 1
	if _, err := db.Exec(`INSERT INTO app_features(slot,data,revision,updated_by,updated_at)
		VALUES(?,?,?,?,?)
		ON DUPLICATE KEY UPDATE data=VALUES(data),revision=VALUES(revision),
			updated_by=VALUES(updated_by),updated_at=VALUES(updated_at)`,
		slot, string(raw), next, strings.TrimSpace(actor), stamp()); err != nil {
		return 0, apperr.New("保存功能开关失败：" + err.Error())
	}
	Set(in)
	log.Printf("[features] 功能开关已更新（rev=%d, 选题书目=%v）", next, in.NovelCatalog)
	return next, nil
}

// PurgeCaches 清掉受开关影响的读缓存。
//
// /config 是按用户缓存的（config:<uid>），书目列表/分类/统计也各有 key ——
// 逐个拼 key 不现实，直接按前缀清。Redis 不可用时是空操作，不会报错。
func PurgeCaches(ctx context.Context) {
	if ctx == nil {
		return
	}
	cc := cache.Default()
	if !cc.Enabled() {
		return
	}
	for _, p := range []string{"config:", "novelcat:"} {
		cc.DelPrefix(ctx, p)
	}
}
