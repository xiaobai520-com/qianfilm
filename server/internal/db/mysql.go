package db

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// EnsureDSN 补齐 MySQL 必需的连接参数。
// parseTime=True 必须存在，否则 DATETIME 列会以 []byte 返回，
// 扫描到 time.Time 字段时直接报错——这类问题很难从接口层察觉。
func EnsureDSN(dsn string) string {
	params := map[string]string{
		"charset":   "utf8mb4",
		"parseTime": "True",
		"loc":       "Local",
	}
	base, query := dsn, ""
	if i := strings.Index(dsn, "?"); i >= 0 {
		base, query = dsn[:i], dsn[i+1:]
	}
	existing := map[string]bool{}
	for _, kv := range strings.Split(query, "&") {
		if kv == "" {
			continue
		}
		k := kv
		if j := strings.Index(kv, "="); j >= 0 {
			k = kv[:j]
		}
		existing[k] = true
	}
	var add []string
	for k, v := range params {
		if !existing[k] {
			add = append(add, k+"="+v)
		}
	}
	sort.Strings(add)
	if len(add) == 0 {
		return dsn
	}
	if query == "" {
		return base + "?" + strings.Join(add, "&")
	}
	return base + "?" + query + "&" + strings.Join(add, "&")
}

// Open 建立 MySQL 连接池。原项目是单文件 SQLite，换成 MySQL 后
// 需要显式设置连接池参数，否则高并发任务写入会把连接耗尽。
func Open(dsn string) (*gorm.DB, error) {
	newLogger := logger.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags),
		logger.Config{
			SlowThreshold:             500 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true,
			Colorful:                  true,
		},
	)

	gdb, err := gorm.Open(mysql.Open(EnsureDSN(dsn)), &gorm.Config{
		Logger:                 newLogger,
		SkipDefaultTransaction: true,
	})
	if err != nil {
		return nil, fmt.Errorf("连接 MySQL 失败: %w", err)
	}

	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(50)
	sqlDB.SetMaxIdleConns(10)
	sqlDB.SetConnMaxLifetime(time.Hour)
	sqlDB.SetConnMaxIdleTime(10 * time.Minute)

	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("MySQL 连通性检查失败: %w", err)
	}
	return gdb, nil
}
