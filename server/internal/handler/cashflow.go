package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
)

// 流水报表（后台「流水报表」tab）：收款流水台账 + 趋势图数据。
//
// 口径说明（三条流水的来源互不相同，不能混着加）：
//   - 收入：billing_orders 中 provider_tx 非空的订单（= 真的收到钱），按 paid_at 归日；
//   - 退款：billing_refunds 中已批准/处理中/已完成的申请，按 created_at 归日；
//   - 积分消耗：billing_ledger 里 kind='consume' 的负 credit_delta，按 created_at 归日。
//
// 归日一律按**北京时间**。库里 created_at/paid_at 存的是 UTC ISO 串（如
// "2026-11-16T02:30:00.000Z"），直接 LEFT(...,10) 会把北京时间 08:00 前的单
// 算到前一天，日报表天天对不上。所以统一走 cfDayExpr：把字符串转 datetime
// 再 +8 小时，取日期。

// cfDayExpr 把一张表里的时间列转成「北京时间日期」字符串（YYYY-MM-DD）。
//
// 两个坑都在这儿：
//  1. 库里存的是 UTC ISO 串（"2026-11-16T02:30:00.000Z"），直接 LEFT(...,10)
//     会把北京时间 08:00 前的单算到前一天，日报表天天对不上；
//  2. 不能返回 DATE(...)：DSN 带 parseTime=True 时它会变成 time.Time，
//     扫进 string 就是 "2026-11-16T00:00:00+08:00"，既不等于 "2026-11-16"、
//     前端 slice(5) 也会切出乱码。所以统一用 DATE_FORMAT 直接产出纯字符串，
//     字典序比较等价于日期比较。
//
// col 必须是代码里写死的列名（不接收外部输入），字符串拼接是安全的。
func cfDayExpr(col string) string {
	return fmt.Sprintf(
		"DATE_FORMAT(DATE_ADD(STR_TO_DATE(LEFT(REPLACE(COALESCE(%s,''),'T',' '),19),'%%Y-%%m-%%d %%H:%%i:%%s'), INTERVAL 8 HOUR),'%%Y-%%m-%%d')",
		col)
}

// cfKind 报表模板：日报 / 月报 / 明细。
var cfKind = []string{"day", "month", "detail"}

// cashflowRow 台账明细的一行（对应一张订单）。
type cashflowRow struct {
	ID         string `json:"id"`
	Channel    string `json:"channel"`
	Status     string `json:"status"`
	TotalFen   int64  `json:"totalFen"`
	RefundFen  int64  `json:"refundFen"`
	ProviderTx string `json:"providerTx"`
	PaidAt     string `json:"paidAt"`
	CreatedAt  string `json:"createdAt"`
	UserID     string `json:"userId"`
	Username   string `json:"username"`
	Product    string `json:"product"`
}

// cashflowQuery 报表入参（已校验过的值）。
type cashflowQuery struct {
	Days    int
	Kind    string
	Channel string
	Status  string
	Term    string
	Page    int
}

// Cashflow GET /qianapi/admin/cashflow
//
// 参数：
//
//	days=30     统计窗口（3-365）
//	kind=day    模板：day（日报）/ month（月报）/ detail（明细，series 仍按日给）
//	channel=    渠道过滤（wechat/alipay）
//	status=     订单状态过滤
//	q=          关键词（订单号 / 支付流水号）
//	page=1      明细页码（每页 50）
func (h *AdminHandler) Cashflow(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	q := cashflowQuery{
		Days:    30,
		Kind:    strings.TrimSpace(c.DefaultQuery("kind", "day")),
		Channel: strings.TrimSpace(c.Query("channel")),
		Status:  strings.TrimSpace(c.Query("status")),
		Term:    strings.TrimSpace(c.Query("q")),
		Page:    1,
	}
	if n, err := strconv.Atoi(c.Query("days")); err == nil && n >= 3 && n <= 365 {
		q.Days = n
	}
	if q.Kind != "day" && q.Kind != "month" && q.Kind != "detail" {
		q.Kind = "day"
	}
	if len(q.Term) > 80 {
		q.Term = q.Term[:80]
	}
	if p, err := strconv.Atoi(c.Query("page")); err == nil && p >= 1 {
		q.Page = p
	}
	data, err := h.buildCashflow(q)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, data)
}

// buildCashflow 真正的聚合逻辑（不含鉴权、不管 HTTP），方便直接对着库做测试。
func (h *AdminHandler) buildCashflow(q cashflowQuery) (map[string]any, error) {
	days, kind := q.Days, q.Kind
	channel, status, term, page := q.Channel, q.Status, q.Term, q.Page
	const pageSize = 50

	// 窗口起点：北京时间今天往前 days-1 天。多取 2 天余量，
	// 再由 Go 按精确日期筛（SQL 里的 TZ 偏移和 Go 端不会完全一致，留余量最稳）。
	loc := time.FixedZone("CST", 8*3600)
	today := time.Now().In(loc)
	startDay := today.AddDate(0, 0, -(days - 1))
	startStr := startDay.Format("2006-01-02")
	fetchFrom := startDay.AddDate(0, 0, -2).Format("2006-01-02")

	// —— 收入 ——
	type aggRow struct {
		D      string `gorm:"column:d"`
		Orders int64  `gorm:"column:orders"`
		Amount int64  `gorm:"column:amount"`
	}
	income := []aggRow{}
	// 每条聚合都显式检查错误：Raw().Scan() 出错时只会安静地给空结果，
	// 现场表现就是「报表全是 0」，比 500 更难查。
	if err := h.db.Raw(fmt.Sprintf(`SELECT %s AS d, COUNT(*) AS orders, COALESCE(SUM(total_fen),0) AS amount
		FROM billing_orders
		WHERE provider_tx IS NOT NULL AND provider_tx <> '' AND %s >= ?
		GROUP BY d ORDER BY d`, cfDayExpr("COALESCE(paid_at,created_at)"), cfDayExpr("COALESCE(paid_at,created_at)"),
	), fetchFrom).Scan(&income).Error; err != nil {
		return nil, fmt.Errorf("收款流水聚合失败: %w", err)
	}

	// —— 退款 ——
	// review 是「待人工核对」，钱还没出去，不计入退款额。
	refunds := []aggRow{}
	if err := h.db.Raw(fmt.Sprintf(`SELECT %s AS d, COUNT(*) AS orders, COALESCE(SUM(amount_fen),0) AS amount
		FROM billing_refunds
		WHERE status IN ('approved','processing','completed') AND %s >= ?
		GROUP BY d ORDER BY d`, cfDayExpr("created_at"), cfDayExpr("created_at")),
		fetchFrom).Scan(&refunds).Error; err != nil {
		return nil, fmt.Errorf("退款流水聚合失败: %w", err)
	}

	// —— 积分消耗 ——
	credits := []aggRow{}
	if err := h.db.Raw(fmt.Sprintf(`SELECT %s AS d, COUNT(*) AS orders, COALESCE(SUM(-credit_delta),0) AS amount
		FROM billing_ledger
		WHERE kind = 'consume' AND %s >= ?
		GROUP BY d ORDER BY d`, cfDayExpr("created_at"), cfDayExpr("created_at")),
		fetchFrom).Scan(&credits).Error; err != nil {
		return nil, fmt.Errorf("积分消耗聚合失败: %w", err)
	}

	// —— 渠道构成（不受 days 影响，看的是全量已收款，作为占比参考）——
	type chanRow struct {
		Channel string `gorm:"column:channel"`
		Orders  int64  `gorm:"column:orders"`
		Amount  int64  `gorm:"column:amount"`
	}
	chans := []chanRow{}
	if err := h.db.Raw(`SELECT COALESCE(NULLIF(channel,''),'unknown') AS channel, COUNT(*) AS orders,
		COALESCE(SUM(total_fen),0) AS amount
		FROM billing_orders WHERE provider_tx IS NOT NULL AND provider_tx <> ''
		GROUP BY channel ORDER BY amount DESC`).Scan(&chans).Error; err != nil {
		return nil, fmt.Errorf("渠道构成聚合失败: %w", err)
	}

	// —— 汇总 ——
	byDay := map[string]*cashflowSeriesRow{}
	var totalIncome, totalRefund, totalCredits, totalOrders int64
	for _, r := range income {
		if r.D < startStr {
			continue
		}
		row := byDay[r.D]
		if row == nil {
			row = &cashflowSeriesRow{Date: r.D}
			byDay[r.D] = row
		}
		row.IncomeFen, row.Orders = r.Amount, r.Orders
		totalIncome += r.Amount
		totalOrders += r.Orders
	}
	for _, r := range refunds {
		if r.D < startStr {
			continue
		}
		row := byDay[r.D]
		if row == nil {
			row = &cashflowSeriesRow{Date: r.D}
			byDay[r.D] = row
		}
		row.RefundFen = r.Amount
		row.RefundCount = r.Orders
		totalRefund += r.Amount
	}
	for _, r := range credits {
		if r.D < startStr {
			continue
		}
		row := byDay[r.D]
		if row == nil {
			row = &cashflowSeriesRow{Date: r.D}
			byDay[r.D] = row
		}
		row.Credits = r.Amount
		totalCredits += r.Amount
	}

	// 补齐没有流水的日期，折线才不会断开（前端也不用自己填空档）。
	series := make([]cashflowSeriesRow, 0, days)
	for i := 0; i < days; i++ {
		d := startDay.AddDate(0, 0, i).Format("2006-01-02")
		if r, ok := byDay[d]; ok {
			r.NetFen = r.IncomeFen - r.RefundFen
			series = append(series, *r)
			continue
		}
		series = append(series, cashflowSeriesRow{Date: d})
	}

	// 月报：把日序列合成月（图仍可用月粒度）。
	monthly := []cashflowSeriesRow{}
	if kind == "month" {
		order := []string{}
		agg := map[string]*cashflowSeriesRow{}
		for _, r := range series {
			m := r.Date[:7]
			cur := agg[m]
			if cur == nil {
				cur = &cashflowSeriesRow{Date: m}
				agg[m] = cur
				order = append(order, m)
			}
			cur.IncomeFen += r.IncomeFen
			cur.RefundFen += r.RefundFen
			cur.Credits += r.Credits
			cur.Orders += r.Orders
			cur.RefundCount += r.RefundCount
			cur.NetFen = cur.IncomeFen - cur.RefundFen
		}
		for _, m := range order {
			monthly = append(monthly, *agg[m])
		}
	}

	// —— 台账明细 ——
	where := []string{"1=1"}
	args := []any{}
	if channel != "" && channel != "all" {
		where = append(where, "channel = ?")
		args = append(args, channel)
	}
	if status != "" && status != "all" {
		where = append(where, "status = ?")
		args = append(args, status)
	}
	if term != "" {
		where = append(where, "(INSTR(id, ?) > 0 OR INSTR(COALESCE(provider_tx,''), ?) > 0)")
		args = append(args, term, term)
	}
	cond := strings.Join(where, " AND ")

	var total int64
	if err := h.db.Raw("SELECT COUNT(*) FROM billing_orders WHERE "+cond, args...).Scan(&total).Error; err != nil {
		return nil, fmt.Errorf("台账计数失败: %w", err)
	}

	// 注意：不 JOIN users。历史库里 billing_lots.user_id 与 users.id 的
	// collation 不一致（见 admin.go Users 里的注释），JOIN 会直接 1267 报错。
	// 这里先取订单再单独查用户名，代价是多一次小查询，换来的是不会整块 500。
	rows := []cashflowRow{}
	// data 里的商品名用 JSON_VALID 兜一层：历史订单的 data 万一不是合法 JSON，
	// 直接 JSON_EXTRACT 会让整条 SQL 报错。
	if err := h.db.Raw(`SELECT id, channel, status, total_fen, refunded_fen, COALESCE(provider_tx,'') AS provider_tx,
		COALESCE(paid_at,'') AS paid_at, created_at, user_id,
		CASE WHEN JSON_VALID(data) THEN COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data,'$.product.name')),'') ELSE '' END AS product
		FROM billing_orders WHERE `+cond+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		append(args, pageSize, (page-1)*pageSize)...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("台账明细查询失败: %w", err)
	}
	if rows == nil {
		rows = []cashflowRow{}
	}
	names := h.usernamesOf(rows)
	for i := range rows {
		rows[i].Username = names[rows[i].UserID]
	}

	return map[string]any{
		"days":    days,
		"kind":    kind,
		"series":  series,
		"monthly": monthly,
		"totals": map[string]any{
			"incomeFen":   totalIncome,
			"refundFen":   totalRefund,
			"netFen":      totalIncome - totalRefund,
			"credits":     totalCredits,
			"orders":      totalOrders,
			"avgOrderFen": avgFen(totalIncome, totalOrders),
			"days":        days,
		},
		"channels": chans,
		"rows":     rows,
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	}, nil
}

// cashflowSeriesRow 趋势图上的一天（或一个月）。
type cashflowSeriesRow struct {
	Date        string `json:"date"`
	IncomeFen   int64  `json:"incomeFen"`
	RefundFen   int64  `json:"refundFen"`
	NetFen      int64  `json:"netFen"`
	Credits     int64  `json:"credits"`
	Orders      int64  `json:"orders"`
	RefundCount int64  `json:"refundCount"`
}

// usernamesOf 批量取用户名：空 id 直接跳过，避免 IN (”) 扫全表。
func (h *AdminHandler) usernamesOf(rows []cashflowRow) map[string]string {
	out := map[string]string{}
	ids := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		if r.UserID == "" || seen[r.UserID] {
			continue
		}
		seen[r.UserID] = true
		ids = append(ids, r.UserID)
	}
	if len(ids) == 0 {
		return out
	}
	type nameRow struct {
		ID       string `gorm:"column:id"`
		Username string `gorm:"column:username"`
	}
	list := []nameRow{}
	h.db.Raw("SELECT id, COALESCE(username,'') AS username FROM users WHERE id IN (?)", ids).Scan(&list)
	for _, r := range list {
		out[r.ID] = r.Username
	}
	return out
}

func avgFen(total, n int64) int64 {
	if n <= 0 {
		return 0
	}
	return total / n
}
