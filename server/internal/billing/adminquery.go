package billing

import (
	"database/sql"
	"fmt"
	"strings"

	"qianfilm/internal/apperr"
)

// AdminOrderQuery 后台订单检索条件（分页 + 状态过滤 + 关键字）。
type AdminOrderQuery struct {
	Status string
	Search string
	Limit  int
	Offset int
}

// adminOrderWhere 拼装订单检索的 WHERE 子句（计数与取数共用，避免两处条件漂移）。
func adminOrderWhere(q AdminOrderQuery) (string, []any) {
	where := []string{"1=1"}
	args := []any{}
	if s := strings.TrimSpace(q.Status); s != "" && s != "all" {
		where = append(where, "status=?")
		args = append(args, s)
	}
	if kw := strings.TrimSpace(q.Search); kw != "" {
		like := "%" + kw + "%"
		where = append(where, `(id LIKE ? OR user_id LIKE ? OR provider_tx LIKE ?
			OR JSON_UNQUOTE(JSON_EXTRACT(data,'$.product.name')) LIKE ?)`)
		args = append(args, like, like, like, like)
	}
	return strings.Join(where, " AND "), args
}

// AdminOrders 分页查询全部用户的订单，返回列表与总数。
func (s *Store) AdminOrders(tx *sql.Tx, q AdminOrderQuery) ([]map[string]any, int64, error) {
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	where, args := adminOrderWhere(q)
	var total int64
	if err := tx.QueryRow("SELECT COUNT(*) FROM billing_orders WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := tx.Query("SELECT * FROM billing_orders WHERE "+where+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", listArgs...)
	if err != nil {
		return nil, 0, err
	}
	out, err := scanAll(rows)
	if err != nil {
		return nil, 0, err
	}
	for i := range out {
		out[i]["data"] = dataOf(out[i]["data"])
	}
	return out, total, nil
}

// AdminOrderCounts 按状态统计订单数，供后台筛选标签显示体量。
func (s *Store) AdminOrderCounts(tx *sql.Tx) map[string]int64 {
	out := map[string]int64{}
	var total int64
	rows, err := tx.Query("SELECT status,COUNT(*) FROM billing_orders GROUP BY status")
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var status string
			var n int64
			if e := rows.Scan(&status, &n); e == nil {
				out[status] = n
				total += n
			}
		}
	}
	out["all"] = total
	return out
}

// SetProductPublished 上架/下架商品：只翻转当前版本的 published 标记，
// 不再复制新版本。已有订单保存了各自的价格快照，不受这次更新影响。
func (s *Store) SetProductPublished(tx *sql.Tx, actor, id string, published bool) (map[string]any, error) {
	if _, err := identifier(id, "商品编号"); err != nil {
		return nil, err
	}
	var latest int
	var data string
	err := tx.QueryRow("SELECT version,data FROM billing_products WHERE id=? ORDER BY version DESC LIMIT 1", id).
		Scan(&latest, &data)
	if err == sql.ErrNoRows {
		return nil, apperr.NotFound("商品不存在")
	}
	if err != nil {
		return nil, err
	}
	flag := 0
	if published {
		flag = 1
	}
	parsed := parseData(data)
	revision := intVal(parsed["revision"])
	if revision < 1 {
		revision = 1
	}
	parsed["revision"] = revision + 1
	data = marshalData(parsed)
	result, err := tx.Exec("UPDATE billing_products SET data=?,published=? WHERE id=? AND version=?", data, flag, id, latest)
	if err != nil {
		return nil, err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if affected == 0 && !productRowExists(tx, id, latest) {
		return nil, apperr.WithStatus(409, "商品已更新，请刷新后重试")
	}
	note := "unpublish"
	if published {
		note = "publish"
	}
	s.Audit(tx, actor, "product_publish", fmt.Sprintf("%s:%d", id, latest), note)
	out := map[string]any{"id": id, "version": latest, "revision": revision + 1, "published": published}
	out["data"] = parseData(data)
	return out, nil
}
