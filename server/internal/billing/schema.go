// Package billing 对应原 server/billing/* 的完整账务系统：
// 积分/订单/退款/冻结/会员 + 推广分销 + 团队协作 + 计价 + 微信/支付宝支付网关。
// 原版用 SQLite 单文件 + 原始 SQL（全部 TEXT），这里适配 MySQL：
// 短字符串列用 VARCHAR（可建索引），JSON 用 TEXT，时间存 ISO8601 字符串。
package billing

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// InitSchema 建全部账务/推广/团队表（幂等）。
// SQLite → MySQL 翻译点：ON CONFLICT→ON DUPLICATE KEY、INSERT OR IGNORE→INSERT IGNORE、
// json_extract→JSON_EXTRACT、TEXT→VARCHAR/TEXT 分型。
func InitSchema(db *gorm.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS billing_quota_locks (scope VARCHAR(32) PRIMARY KEY)`,
		// ---- 账务核心 ----
		// version 只在新商品创建时分配，是 Bonnie 套餐版本和订单价格快照的一部分。
		// 编辑商品原地更新当前行；data.revision 负责后台编辑的乐观锁。
		`CREATE TABLE IF NOT EXISTS billing_products(
			id VARCHAR(36) NOT NULL, version INT NOT NULL, data TEXT NOT NULL,
			published INT NOT NULL DEFAULT 0, created_at VARCHAR(40) NOT NULL,
			PRIMARY KEY(id, version))`,
		`CREATE TABLE IF NOT EXISTS billing_orders(
			id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, request_key VARCHAR(191) NOT NULL,
			channel VARCHAR(16) NOT NULL, status VARCHAR(24) NOT NULL, total_fen BIGINT NOT NULL,
			refunded_fen BIGINT NOT NULL DEFAULT 0, provider_tx VARCHAR(128),
			data TEXT NOT NULL, created_at VARCHAR(40) NOT NULL, expires_at VARCHAR(40) NOT NULL, paid_at VARCHAR(40),
			UNIQUE KEY uk_orders_user_key (user_id, request_key),
			UNIQUE KEY uk_orders_tx (channel, provider_tx))`,
		`CREATE INDEX idx_orders_user ON billing_orders(user_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS billing_events(
			channel VARCHAR(64) NOT NULL, event_id VARCHAR(191) NOT NULL, payload_hash VARCHAR(64) NOT NULL,
			order_id VARCHAR(36) NOT NULL, created_at VARCHAR(40) NOT NULL,
			PRIMARY KEY(channel, event_id))`,
		// 支付回调台账：原始报文 + 规范化结果 + 处理状态，用于幂等审计、失败重试与人工补单。
		`CREATE TABLE IF NOT EXISTS billing_webhook_logs(
			id VARCHAR(36) PRIMARY KEY, channel VARCHAR(16) NOT NULL, kind VARCHAR(16) NOT NULL DEFAULT '',
			event_id VARCHAR(191) NOT NULL DEFAULT '', order_id VARCHAR(36) NOT NULL DEFAULT '',
			status VARCHAR(16) NOT NULL, attempts INT NOT NULL DEFAULT 0, signature_ok INT NOT NULL DEFAULT 0,
			payload_hash VARCHAR(64) NOT NULL, raw MEDIUMTEXT NOT NULL, headers TEXT NOT NULL,
			result TEXT NOT NULL, error TEXT NOT NULL, next_retry_at VARCHAR(40) NOT NULL DEFAULT '',
			created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
			UNIQUE KEY uk_webhook_payload (channel, payload_hash),
			KEY idx_webhook_retry (status, next_retry_at))`,
		`CREATE TABLE IF NOT EXISTS billing_lots(
			id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, order_id VARCHAR(191) NOT NULL UNIQUE,
			credits INT NOT NULL, spent INT NOT NULL DEFAULT 0, reserved INT NOT NULL DEFAULT 0,
			revoked INT NOT NULL DEFAULT 0, expires_at VARCHAR(40) NOT NULL)`,
		`CREATE INDEX idx_lots_user ON billing_lots(user_id, expires_at)`,
		`CREATE TABLE IF NOT EXISTS billing_ledger(
			id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, kind VARCHAR(24) NOT NULL,
			credit_delta INT NOT NULL, reserved_delta INT NOT NULL, reference VARCHAR(191) NOT NULL UNIQUE,
			available_after INT NOT NULL, held_after INT NOT NULL, note TEXT NOT NULL, created_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_holds(
			id VARCHAR(36) PRIMARY KEY, job_id VARCHAR(36) NOT NULL UNIQUE, user_id VARCHAR(36) NOT NULL,
			data TEXT NOT NULL, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_hold_jobs(job_id VARCHAR(36) PRIMARY KEY, hold_id VARCHAR(36) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_memberships(
			order_id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, name VARCHAR(200) NOT NULL,
			starts_at VARCHAR(40) NOT NULL, ends_at VARCHAR(40) NOT NULL, original_end VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_refunds(
			id VARCHAR(36) PRIMARY KEY, order_id VARCHAR(36) NOT NULL, user_id VARCHAR(36) NOT NULL,
			request_key VARCHAR(191) NOT NULL, status VARCHAR(24) NOT NULL, amount_fen BIGINT NOT NULL,
			credits INT NOT NULL DEFAULT 0, data TEXT NOT NULL, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
			UNIQUE KEY uk_refunds_user_key (user_id, request_key))`,
		`CREATE INDEX idx_billing_refunds_order_status ON billing_refunds(order_id,status)`,
		`CREATE TABLE IF NOT EXISTS billing_admin_audit(
			id VARCHAR(36) PRIMARY KEY, actor VARCHAR(36) NOT NULL, action VARCHAR(40) NOT NULL,
			reference VARCHAR(191) NOT NULL, note TEXT NOT NULL, created_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_commerce_policy(
			slot INT PRIMARY KEY, data TEXT NOT NULL, revision INT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_grants(
			reference VARCHAR(191) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, lot_id VARCHAR(36) NOT NULL,
			credits INT NOT NULL, kind VARCHAR(24) NOT NULL, created_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_wechat_users(user_id VARCHAR(36) PRIMARY KEY, openid VARCHAR(128) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_oauth(
			state_hash VARCHAR(64) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, expires_at BIGINT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_pricing_settings(
			slot INT PRIMARY KEY, data MEDIUMTEXT NOT NULL, revision INT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS billing_pricing_history(
			id INT PRIMARY KEY AUTO_INCREMENT, actor VARCHAR(36) NOT NULL, data MEDIUMTEXT NOT NULL, created_at VARCHAR(40) NOT NULL)`,

		// ---- 推广分销 ----
		`CREATE TABLE IF NOT EXISTS promotion_profiles(
			user_id VARCHAR(36) PRIMARY KEY, code VARCHAR(32) NOT NULL UNIQUE, inviter VARCHAR(36),
			bound_at VARCHAR(40), payout TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS promotion_partners(
			order_id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, tier INT NOT NULL,
			starts_at VARCHAR(40) NOT NULL, ends_at VARCHAR(40) NOT NULL, original_end VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS promotion_upgrades(
			user_id VARCHAR(36) PRIMARY KEY, starts_at VARCHAR(40) NOT NULL, ends_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS promotion_rewards(
			reference VARCHAR(191) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, source_user VARCHAR(36) NOT NULL,
			order_id VARCHAR(36) NOT NULL, unit VARCHAR(16) NOT NULL, amount INT NOT NULL,
			revoked INT NOT NULL DEFAULT 0, ready_at VARCHAR(40) NOT NULL, kind VARCHAR(24) NOT NULL, created_at VARCHAR(40) NOT NULL)`,
		`CREATE INDEX idx_reward_owner ON promotion_rewards(user_id, ready_at)`,
		`CREATE TABLE IF NOT EXISTS promotion_claims(
			id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, request_key VARCHAR(191) NOT NULL,
			unit VARCHAR(16) NOT NULL, amount INT NOT NULL, status VARCHAR(24) NOT NULL, data TEXT NOT NULL,
			created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
			UNIQUE KEY uk_claims_user_key (user_id, request_key))`,
		`CREATE TABLE IF NOT EXISTS promotion_enquiries(
			id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL, data TEXT NOT NULL,
			status VARCHAR(24) NOT NULL, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL)`,

		// ---- 团队 ----
		`CREATE TABLE IF NOT EXISTS commerce_teams(
			id VARCHAR(36) PRIMARY KEY, owner_id VARCHAR(36) NOT NULL, name VARCHAR(200) NOT NULL, created_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS commerce_team_members(
			team_id VARCHAR(36) NOT NULL, user_id VARCHAR(36) NOT NULL, role VARCHAR(16) NOT NULL,
			budget INT NOT NULL DEFAULT 0, joined_at VARCHAR(40) NOT NULL,
			PRIMARY KEY(team_id, user_id))`,
		`CREATE TABLE IF NOT EXISTS commerce_team_terms(
			order_id VARCHAR(36) PRIMARY KEY, team_id VARCHAR(36) NOT NULL, seats INT NOT NULL,
			tier INT NOT NULL, starts_at VARCHAR(40) NOT NULL, ends_at VARCHAR(40) NOT NULL, original_end VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS commerce_team_invites(
			id VARCHAR(36) PRIMARY KEY, team_id VARCHAR(36) NOT NULL, token_hash VARCHAR(64) NOT NULL,
			role VARCHAR(16) NOT NULL, expires_at VARCHAR(40) NOT NULL, used_by VARCHAR(36), created_at VARCHAR(40) NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS commerce_invoices(
			id VARCHAR(36) PRIMARY KEY, order_id VARCHAR(36) NOT NULL UNIQUE, user_id VARCHAR(36) NOT NULL,
			data TEXT NOT NULL, status VARCHAR(24) NOT NULL, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL)`,
		// 本地消息表（outbox）：与业务同事务落一条待办消息，再由定时任务补偿执行。
		// 目前只有一个 topic：job.settle —— 任务状态已变但结算没跑成功（进程被
		// kill、DB 抖动、行锁超时）时，冻结的积分会永远挂在 billing_holds 里，
		// 用户看到「冻结 N 积分」却永远不回来。消息表保证这类结算一定会被重放。
		`CREATE TABLE IF NOT EXISTS billing_outbox(
			id VARCHAR(36) PRIMARY KEY, topic VARCHAR(32) NOT NULL, ref_id VARCHAR(191) NOT NULL,
			status VARCHAR(16) NOT NULL, attempts INT NOT NULL DEFAULT 0,
			next_at VARCHAR(40) NOT NULL, last_error VARCHAR(500) NOT NULL DEFAULT '',
			created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
			UNIQUE KEY uk_outbox_ref (topic, ref_id),
			KEY idx_outbox_due (status, next_at))`,
		// Bonnie 积分同步本地消息表：与本地扣分/退款在同一个事务内写入，
		// 再由定时补偿循环调用网关。reference 同时作为网关幂等键。
		`CREATE TABLE IF NOT EXISTS bonnie_point_outbox(
			id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL,
			bonnie_sub VARCHAR(128) NOT NULL, reference VARCHAR(191) NOT NULL,
			kind VARCHAR(32) NOT NULL, delta INT NOT NULL, balance_after INT NOT NULL,
			status VARCHAR(16) NOT NULL DEFAULT 'pending', attempts INT NOT NULL DEFAULT 0,
			next_at VARCHAR(40) NOT NULL, last_error VARCHAR(500) NOT NULL DEFAULT '',
			created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL, sent_at VARCHAR(40) NOT NULL DEFAULT '',
			debit_reference VARCHAR(191) NOT NULL DEFAULT '',
			UNIQUE KEY uk_bonnie_point_ref (reference),
			KEY idx_bonnie_point_due (status, next_at),
			KEY idx_bonnie_point_user (user_id, created_at))`,
		`CREATE TABLE IF NOT EXISTS bonnie_job_holds(
			job_id VARCHAR(36) PRIMARY KEY, user_id VARCHAR(36) NOT NULL,
			bonnie_sub VARBINARY(128) NOT NULL, points INT NOT NULL,
			status VARCHAR(16) NOT NULL, next_at DATETIME(6) NOT NULL,
			freeze_id VARCHAR(128) NOT NULL DEFAULT '', hold_ledger_id VARCHAR(128) NOT NULL DEFAULT '',
			expires_at BIGINT NOT NULL DEFAULT 0, finish_ledger_id VARCHAR(128) NOT NULL DEFAULT '',
			last_error VARCHAR(500) NOT NULL DEFAULT '',
			KEY idx_bonnie_hold_due (status, next_at), KEY idx_bonnie_hold_user (user_id, status))`,
		`CREATE TABLE IF NOT EXISTS bonnie_recharges(
			order_id VARCHAR(36) PRIMARY KEY, bonnie_sub VARBINARY(128) NOT NULL,
			application VARCHAR(255) NOT NULL, terms TEXT NOT NULL, shared_wallet TINYINT NOT NULL)`,
	}
	for _, s := range stmts {
		// 走静默 logger：MySQL 不支持 CREATE INDEX IF NOT EXISTS，幂等重启时
		// 重复索引报 1061 属预期分支，没必要在日志里刷红字；真实错误仍会返回。
		if err := db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)}).Exec(s).Error; err != nil {
			msg := err.Error()
			if strings.Contains(msg, "Duplicate key name") || strings.Contains(msg, "Duplicate index") {
				continue
			}
			return err
		}
	}
	// 迁移：老库的 billing_lots.order_id 是 VARCHAR(36)，但非订单来源的积分批次
	// 用 "grant:<reference>" 作键（原版 SQLite 是 TEXT，无长度限制）。
	// "grant:registration:<uuid>" 已 51 字符 → Error 1406 Data too long，
	// 注册赠送 / 每日赠送一律写不进去。放大到 191，与 billing_ledger.reference 对齐。
	// MODIFY 重复执行结果相同，幂等。
	migrations := []string{
		`ALTER TABLE billing_lots MODIFY COLUMN order_id VARCHAR(191) NOT NULL`,
		`ALTER TABLE bonnie_point_outbox ADD COLUMN debit_reference VARCHAR(191) NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS billing_migrations(
			name VARCHAR(64) PRIMARY KEY, applied_at VARCHAR(40) NOT NULL)`,
	}
	for _, s := range migrations {
		_ = db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)}).Exec(s).Error
	}
	for _, table := range []string{"billing_pricing_settings", "billing_pricing_history"} {
		var columnType string
		if err := db.Raw(`SELECT DATA_TYPE FROM information_schema.COLUMNS
			WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND COLUMN_NAME='data'`, table).Scan(&columnType).Error; err != nil {
			return err
		}
		if columnType == "text" {
			if err := db.Exec("ALTER TABLE " + table + " MODIFY COLUMN data MEDIUMTEXT NOT NULL").Error; err != nil {
				return err
			}
		}
	}
	for _, column := range []string{"quote_items LONGTEXT NULL", "refund_points INT NOT NULL DEFAULT 0"} {
		err := db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)}).Exec("ALTER TABLE bonnie_job_holds ADD COLUMN " + column).Error
		var duplicate *mysql.MySQLError
		if err != nil && (!errors.As(err, &duplicate) || duplicate.Number != 1060) {
			return err
		}
	}
	if err := db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)}).Exec(
		`ALTER TABLE billing_orders ADD COLUMN next_payment_check_at VARCHAR(40) NOT NULL DEFAULT ''`).Error; err != nil {
		var duplicate *mysql.MySQLError
		if !errors.As(err, &duplicate) || duplicate.Number != 1060 {
			return err
		}
	}
	if sqlDB, err := db.DB(); err == nil {
		migrateCreditValidity(sqlDB)
	}
	return nil
}

// migrateCreditValidity 内置积分包有效期：永久 → 购买后 30 天。
//
// 原版 catalog.mjs 给积分包写的是 creditValidityDays=0（「已购积分永不过期」）。
// 运营定的是「从购买当天起 30 天过期」，但 AdminReferenceCatalog 只补不存在的
// id，已经铺在线上的 reference_credits_* 不会被覆盖，用户买到的仍是永久积分，
// 卡片上也还印着「已购积分永不过期」。
//
// 只改 id 前缀 reference_credits_ 的内置商品，运营自建的积分包一律不碰；
// 用 billing_migrations 记账，只跑一次（否则运营手动改回永久后每次重启又被改掉）。
func migrateCreditValidity(db *sql.DB) {
	const name = "2026-11-credit-validity-30d"
	var n int
	if err := db.QueryRow("SELECT COUNT(1) FROM billing_migrations WHERE name=?", name).Scan(&n); err != nil {
		return
	}
	if n > 0 {
		return
	}
	type productRow struct {
		ID      string
		Version int
		Data    string
	}
	rows, err := db.Query(`SELECT id,version,data FROM billing_products
		WHERE version=(SELECT MAX(version) FROM billing_products p WHERE p.id=billing_products.id)`)
	if err != nil {
		return
	}
	var candidates []productRow
	for rows.Next() {
		var r productRow
		if rows.Scan(&r.ID, &r.Version, &r.Data) == nil {
			candidates = append(candidates, r)
		}
	}
	rows.Close()
	changed := 0
	for _, r := range candidates {
		if !strings.HasPrefix(r.ID, "reference_credits_") {
			continue
		}
		var data map[string]any
		if json.Unmarshal([]byte(r.Data), &data) != nil {
			continue
		}
		if days, ok := data["creditValidityDays"].(float64); ok && days != 0 {
			continue
		}
		data["creditValidityDays"] = 30
		if desc, _ := data["description"].(string); strings.Contains(desc, "永不过期") {
			data["description"] = "购买后 30 天内有效，仅限付费订阅用户购买"
		}
		if bf, _ := data["benefits"].(string); strings.Contains(bf, "永不过期") {
			data["benefits"] = strings.Replace(bf, "已购积分永不过期", "已购积分自支付成功起 30 天内有效", 1)
		}
		raw, err := json.Marshal(data)
		if err != nil {
			continue
		}
		if _, err := db.Exec("UPDATE billing_products SET data=? WHERE id=? AND version=?", string(raw), r.ID, r.Version); err != nil {
			log.Printf("[billing] 积分包有效期迁移失败 id=%s err=%v", r.ID, err)
			continue
		}
		changed++
	}
	// 只有真的改到了东西才记账：新库首次启动时商品目录可能还没导入，
	// 此时记账会让迁移永远错过「后来才导入的内置积分包」。
	if changed > 0 {
		_, _ = db.Exec("INSERT IGNORE INTO billing_migrations(name,applied_at) VALUES(?,?)", name, stamp())
		log.Printf("[billing] 积分包有效期迁移完成：%d 个内置积分包改为购买后 30 天有效", changed)
	}
}
