package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"qianfilm/internal/config"

	_ "github.com/go-sql-driver/mysql"
)

type col struct {
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	Nullable  string  `json:"nullable"`
	Key       string  `json:"key"`
	Default   *string `json:"default"`
	Extra     string  `json:"extra"`
	MaxLen    *int64  `json:"maxLen"`
	Precision *int64  `json:"precision"`
	Scale     *int64  `json:"scale"`
}

func main() {
	config.LoadDotEnv()
	db, err := sql.Open("mysql", os.Getenv("MYSQL_DSN"))
	if err != nil {
		panic(err)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_KEY, COLUMN_DEFAULT, EXTRA,
		CHARACTER_MAXIMUM_LENGTH, NUMERIC_PRECISION, NUMERIC_SCALE
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() ORDER BY TABLE_NAME, ORDINAL_POSITION`)
	if err != nil {
		panic(err)
	}
	defer rows.Close()

	out := map[string][]col{}
	order := []string{}
	for rows.Next() {
		var table string
		var c col
		if err := rows.Scan(&table, &c.Name, &c.Type, &c.Nullable, &c.Key, &c.Default, &c.Extra, &c.MaxLen, &c.Precision, &c.Scale); err != nil {
			panic(err)
		}
		if _, ok := out[table]; !ok {
			order = append(order, table)
		}
		out[table] = append(out[table], c)
	}

	// 索引（含唯一约束）
	type idx struct {
		Name    string   `json:"name"`
		Unique  bool     `json:"unique"`
		Columns []string `json:"columns"`
	}
	idxRows, err := db.Query(`SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE, COLUMN_NAME
		FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE()
		ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX`)
	if err != nil {
		panic(err)
	}
	defer idxRows.Close()
	indexes := map[string]map[string]*idx{}
	for idxRows.Next() {
		var table, name, column string
		var nonUnique int
		if err := idxRows.Scan(&table, &name, &nonUnique, &column); err != nil {
			panic(err)
		}
		if indexes[table] == nil {
			indexes[table] = map[string]*idx{}
		}
		if indexes[table][name] == nil {
			indexes[table][name] = &idx{Name: name, Unique: nonUnique == 0}
		}
		indexes[table][name].Columns = append(indexes[table][name].Columns, column)
	}

	type table struct {
		Columns []col            `json:"columns"`
		Indexes []*idx           `json:"indexes"`
	}
	result := map[string]table{}
	for _, t := range order {
		list := []*idx{}
		for _, v := range indexes[t] {
			list = append(list, v)
		}
		result[t] = table{Columns: out[t], Indexes: list}
	}

	buf, _ := json.MarshalIndent(map[string]any{"tables": result, "order": order}, "", " ")
	_ = os.WriteFile("D:/qiany/_mysql_schema.json", buf, 0o644)

	// 顺带导出真实 DDL（SHOW CREATE TABLE），供迁移脚本复用完全一致的表结构。
	var ddl strings.Builder
	ddl.WriteString("-- 由 SHOW CREATE TABLE 导出（与线上表结构一致）\n\n")
	for _, t := range order {
		var name, createSQL string
		row := db.QueryRow("SHOW CREATE TABLE `" + t + "`")
		if err := row.Scan(&name, &createSQL); err != nil {
			continue
		}
		ddl.WriteString(createSQL)
		ddl.WriteString(";\n\n")
	}
	_ = os.WriteFile("D:/qiany/_mysql_ddl.sql", []byte(ddl.String()), 0o644)

	fmt.Println("tables:", len(order))
	for _, t := range order {
		names := []string{}
		for _, c := range out[t] {
			names = append(names, c.Name)
		}
		fmt.Printf("  %-32s %s\n", t, strings.Join(names, ","))
	}
}
