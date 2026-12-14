package billing

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
)

const (
	forever = "9999-12-31T23:59:59.999Z"
	dayMS   = int64(86400000)
	// OrderTTL is the local ceiling; Bonnie or the channel may expire sooner.
	OrderTTL = 30 * time.Minute
)

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Events 业务钩子，由 service 层注入（promotion/teams 的返佣与受益方结算）。
type Events struct {
	Paid        func(order map[string]any)
	Consumed    func(user string, lot map[string]any, amount int, spentBefore int, reference string)
	Refunded    func(order map[string]any)
	Beneficiary func(order map[string]any) string
	Offer       func(user string, product map[string]any, input map[string]any) map[string]any
}

// Store 账务数据访问层。方法均接收 *sql.Tx（事务由 service 层统一管理），
// 对应原 billing/store.mjs createBillingStore 的纯函数集合。
type Store struct {
	DB     *sql.DB
	Events *Events
}

var identifierRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)

func identifier(value, label string) (string, error) {
	if !identifierRe.MatchString(value) {
		return "", apperr.New(label + "无效")
	}
	return value, nil
}

// ---- JSON 辅助 ----

func parseData(data string) map[string]any {
	var m map[string]any
	if data != "" {
		_ = json.Unmarshal([]byte(data), &m)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m
}

// dataOf 取一条记录里的 data/json 字段，兼容两种形态：
//   - 直接来自数据库扫描时是原始 JSON 字符串（[]byte 或 string）
//   - 已经过 Order()/Refund() 等构造函数时是解好的 map[string]any
//
// 之前所有调用点统一写成 parseData(strOf(x))：一旦 x 已经是 map，
// strOf 返回空串，parse 出空 map，后续 od["product"].(map[string]any)
// 就会 nil 断言 panic —— 微信/支付宝拉起支付时 500 且无错误信息的根因。
func dataOf(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return x
	case string:
		return parseData(x)
	case []byte:
		return parseData(string(x))
	}
	return map[string]any{}
}

func marshalData(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// ---- 通用扫描 ----

func scanAll(rows *sql.Rows) ([]map[string]any, error) {
	if rows == nil {
		return []map[string]any{}, nil
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return []map[string]any{}, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return out, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			m[c] = normVal(values[i])
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func normVal(v any) any {
	switch x := v.(type) {
	case []byte:
		return string(x)
	case sql.NullString:
		if x.Valid {
			return x.String
		}
		return nil
	}
	return v
}

func parseInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case []byte:
		var out int64
		fmt.Sscanf(string(n), "%d", &out)
		return out
	case string:
		var out int64
		fmt.Sscanf(n, "%d", &out)
		return out
	}
	return 0
}

func intVal(v any) int { return int(parseInt64(v)) }

// ---- 策略与会员 ----

func (s *Store) Policy(tx *sql.Tx) map[string]any {
	var data string
	err := tx.QueryRow("SELECT data FROM billing_commerce_policy WHERE slot=1").Scan(&data)
	if err != nil {
		return map[string]any{}
	}
	policy := parseData(data)
	// 旧库仍可能保存这些字段，注册赠分现由 Bonnie 管理。
	delete(policy, "registrationEnabled")
	delete(policy, "registrationCredits")
	delete(policy, "registrationDays")
	return policy
}

func (s *Store) PolicyRevision(tx *sql.Tx) int {
	var rev int
	_ = tx.QueryRow("SELECT revision FROM billing_commerce_policy WHERE slot=1").Scan(&rev)
	return rev
}

// MembershipState 当前生效中的会员。
//
// 一个用户可能同时有多条（月度续了两次、月付又叠了年付），前端要显示
// 「当前套餐」就必须知道**哪一条算数**：取等级最高、同级取到期最晚的那条，
// 把 name / endsAt 一并带出去。只有 active/annual/tier 的话，账单页只能
// 显示「会员权益」列表，用户看到的仍然是「我现在到底是什么套餐」不清楚。
func (s *Store) MembershipState(tx *sql.Tx, user string) map[string]any {
	now := stamp()
	rows, err := tx.Query(`SELECT m.name, m.ends_at, JSON_EXTRACT(o.data, '$.product.membershipDays') md,
		COALESCE(JSON_EXTRACT(o.data, '$.product.tier'), 1) tier,
		COALESCE(JSON_UNQUOTE(JSON_EXTRACT(o.data, '$.product.kind')), '') kind
		FROM billing_memberships m JOIN billing_orders o ON m.order_id=o.id
		WHERE m.user_id=? AND m.starts_at<=? AND m.ends_at>?`, user, now, now)
	if err != nil {
		return map[string]any{"active": false, "annual": false, "tier": 0, "kind": ""}
	}
	defer rows.Close()
	active, annual := false, false
	tier, days := 0, 0
	name, endsAt, kind := "", "", ""
	for rows.Next() {
		var n, end, k string
		var md int
		var t int
		if err := rows.Scan(&n, &end, &md, &t, &k); err != nil {
			continue
		}
		active = true
		if md == 365 {
			annual = true
		}
		if t > tier || (t == tier && end > endsAt) {
			tier, days, name, endsAt, kind = t, md, n, end, k
		}
	}
	// kind 决定权限落在哪个分组（membership / team / partner），
	// 老订单没有 kind 时按 membership 兜底，与改造前的行为一致。
	if kind == "" && active {
		kind = "membership"
	}
	return map[string]any{"active": active, "annual": annual, "tier": tier, "name": name, "endsAt": endsAt, "kind": kind, "membershipDays": days}
}

func (s *Store) PurchaseTerms(tx *sql.Tx, user string, product map[string]any) map[string]any {
	membership := s.MembershipState(tx, user)
	rules := s.Policy(tx)
	annual := membership["annual"] == true
	percent := 0
	if annual {
		percent = intVal(product["annualBonusPercent"])
		if percent == 0 {
			percent = intVal(product["regularBonusPercent"])
		}
	} else {
		percent = intVal(product["regularBonusPercent"])
	}
	first := false
	if rules["enabled"] == true && product["kind"] == "membership" {
		var created string
		if err := tx.QueryRow("SELECT created_at FROM users WHERE id=?", user).Scan(&created); err == nil && created != "" {
			ct, err := time.Parse("2006-01-02T15:04:05.000Z", created)
			if err == nil {
				ct2, err2 := time.Parse(time.RFC3339, created)
				if err2 == nil {
					ct = ct2
				}
				if time.Since(ct) < time.Duration(intVal(rules["firstPurchaseHours"]))*time.Hour {
					var n int
					_ = tx.QueryRow("SELECT COUNT(*) FROM billing_orders WHERE user_id=? AND provider_tx IS NOT NULL", user).Scan(&n)
					if n == 0 {
						first = true
					}
				}
			}
		}
	}
	bonusPercent := percent
	if first {
		bonusPercent += intVal(rules["firstPurchaseBonusPercent"])
	}
	credits := intVal(product["credits"])
	bonusCredits := credits * bonusPercent / 100
	return map[string]any{
		"amountFen":          intVal(product["amountFen"]),
		"credits":            credits + bonusCredits,
		"bonusCredits":       bonusCredits,
		"annual":             annual,
		"eligible":           product["requiresMembership"] != true || membership["active"] == true,
		"firstPurchaseBonus": first,
	}
}

// ---- 赠送与积分 ----

func requireLocalWallet(tx *sql.Tx, user string) error {
	var shared bool
	if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM users WHERE id=? AND LENGTH(bonnie_sub)>0)", user).Scan(&shared); err != nil {
		return err
	}
	if shared {
		return apperr.Conflict("该账号使用 Bonnie 共享积分")
	}
	return nil
}

func (s *Store) Grant(tx *sql.Tx, user, reference string, credits int, expires, kind, note string) (map[string]any, error) {
	if credits <= 0 {
		return nil, nil
	}
	if err := requireLocalWallet(tx, user); err != nil {
		return nil, err
	}
	var old string
	_ = tx.QueryRow("SELECT reference FROM billing_grants WHERE reference=?", reference).Scan(&old)
	if old != "" {
		return map[string]any{"lot_id": old, "credits": credits}, nil
	}
	lot := newID()
	if expires == "" {
		expires = forever
	}
	if _, err := tx.Exec("INSERT INTO billing_lots(id,user_id,order_id,credits,expires_at) VALUES(?,?,?,?,?)",
		lot, user, "grant:"+reference, credits, expires); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("INSERT INTO billing_grants VALUES(?,?,?,?,?,?)",
		reference, user, lot, credits, kind, stamp()); err != nil {
		return nil, err
	}
	s.Record(tx, user, "grant", credits, 0, reference, note)
	return map[string]any{"lot_id": lot, "credits": credits}, nil
}

func (s *Store) SetPolicy(tx *sql.Tx, actor string, data map[string]any) (map[string]any, error) {
	current := s.PolicyRevision(tx)
	if _, err := tx.Exec("INSERT INTO billing_commerce_policy VALUES(1,?,?) ON DUPLICATE KEY UPDATE data=VALUES(data),revision=VALUES(revision)",
		marshalData(data), current+1); err != nil {
		return nil, err
	}
	s.Audit(tx, actor, "commerce_policy", fmt.Sprintf("%d", current+1), "")
	return data, nil
}

func (s *Store) Personal(tx *sql.Tx, user string) error {
	var disabled bool
	err := tx.QueryRow("SELECT disabled FROM users WHERE id=?", user).Scan(&disabled)
	if err != nil || disabled {
		return apperr.Forbidden("购买与积分仅支持个人账号，guest 可继续免费体验")
	}
	return nil
}

func (s *Store) Audit(tx *sql.Tx, actor, action, reference, note string) {
	if note == "" {
		note = ""
	}
	_, _ = tx.Exec("INSERT INTO billing_admin_audit VALUES(?,?,?,?,?,?)", newID(), actor, action, reference, note, stamp())
}

func (s *Store) RawBalance(tx *sql.Tx, user string) map[string]any {
	now := stamp()
	var available, held int
	_ = tx.QueryRow(`SELECT COALESCE(SUM(CASE WHEN expires_at>? THEN credits-spent-reserved-revoked ELSE 0 END),0),
		COALESCE(SUM(reserved),0) FROM billing_lots WHERE user_id=?`, now, user).Scan(&available, &held)
	return map[string]any{"available": available, "held": held, "total": available + held}
}

func (s *Store) Record(tx *sql.Tx, user, kind string, credits, reserved int, reference, note string) {
	balance := s.RawBalance(tx, user)
	_, _ = tx.Exec("INSERT INTO billing_ledger VALUES(?,?,?,?,?,?,?,?,?,?)",
		newID(), user, kind, credits, reserved, reference,
		intVal(balance["available"]), intVal(balance["held"]), note, stamp())
}

func (s *Store) Expire(tx *sql.Tx, user string) {
	now := stamp()
	rows, err := tx.Query("SELECT id,credits,spent,reserved,revoked FROM billing_lots WHERE user_id=? AND expires_at<=? AND credits>spent+reserved+revoked", user, now)
	if err != nil {
		return
	}
	type lot struct {
		id                                string
		credits, spent, reserved, revoked int
	}
	var lots []lot
	for rows.Next() {
		var l lot
		if rows.Scan(&l.id, &l.credits, &l.spent, &l.reserved, &l.revoked) == nil {
			lots = append(lots, l)
		}
	}
	rows.Close()
	for _, l := range lots {
		amount := l.credits - l.spent - l.reserved - l.revoked
		_, _ = tx.Exec("UPDATE billing_lots SET revoked=revoked+? WHERE id=?", amount, l.id)
		s.Record(tx, user, "expire", -amount, 0, fmt.Sprintf("expire:%s:%d", l.id, l.revoked+amount), "积分到期")
	}
}

func (s *Store) Wallet(tx *sql.Tx, user string) map[string]any {
	s.Expire(tx, user)
	now := stamp()
	out := s.RawBalance(tx, user)
	out["currency"] = "CNY"
	ms, _ := scanAll(txQuery(tx, "SELECT name,starts_at,ends_at FROM billing_memberships WHERE user_id=? AND ends_at>? ORDER BY starts_at", user, now))
	out["memberships"] = ms
	ex, _ := scanAll(txQuery(tx, "SELECT expires_at,SUM(credits-spent-reserved-revoked) credits FROM billing_lots WHERE user_id=? AND expires_at>? AND credits>spent+reserved+revoked GROUP BY expires_at ORDER BY expires_at LIMIT 20", user, now))
	out["expiring"] = ex
	return out
}

// txQuery 在已开事务上查询；出错返回 nil（调用方 scanAll 兼容 nil）。
func txQuery(tx *sql.Tx, q string, args ...any) *sql.Rows {
	rows, _ := tx.Query(q, args...)
	return rows
}

// ---- 订单与商品 ----

var orderCols = []string{"id", "user_id", "request_key", "channel", "status", "total_fen",
	"refunded_fen", "provider_tx", "data", "created_at", "expires_at", "paid_at"}

func (s *Store) Order(tx *sql.Tx, orderID string, user ...string) (map[string]any, error) {
	return s.order(tx, orderID, false, user...)
}

// OrderLocked 与 Order 相同，但加 FOR UPDATE 行锁。
//
// 支付到账（Received）必须走这个：微信/支付宝会重复投递同一个回调，
// 两个并发事务都读到 provider_tx=” 的话，会各自给同一个订单插一条积分批次
// （billing_lots.order_id 虽有唯一键，但撞键的那一方是「整笔报错」而不是
// 「幂等返回」，渠道会一直重试）。加锁后第二笔等第一笔提交，直接走幂等分支。
func (s *Store) OrderLocked(tx *sql.Tx, orderID string, user ...string) (map[string]any, error) {
	return s.order(tx, orderID, true, user...)
}

func (s *Store) order(tx *sql.Tx, orderID string, lock bool, user ...string) (map[string]any, error) {
	q := "SELECT id,user_id,request_key,channel,status,total_fen,refunded_fen,provider_tx,data,created_at,expires_at,paid_at FROM billing_orders WHERE id=?"
	if lock {
		q += " FOR UPDATE"
	}
	row := tx.QueryRow(q, orderID)
	m, err := scanRowCols(row, orderCols)
	if err != nil {
		return nil, apperr.NotFound("订单不存在")
	}
	if len(user) > 0 && user[0] != "" && strOf(m["user_id"]) != user[0] {
		return nil, apperr.NotFound("订单不存在")
	}
	m["data"] = dataOf(m["data"])
	return m, nil
}

func strOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return ""
}

func (s *Store) Products(tx *sql.Tx, all bool) []map[string]any {
	q := `SELECT p.* FROM billing_products p WHERE version=(SELECT MAX(version) FROM billing_products WHERE id=p.id)`
	if !all {
		q += ` AND published=1`
	}
	q += ` ORDER BY created_at DESC`
	rows, err := tx.Query(q)
	if err != nil {
		return []map[string]any{}
	}
	out, _ := scanAll(rows)
	for i := range out {
		out[i]["data"] = dataOf(out[i]["data"])
	}
	return out
}

// ProductInput 校验商品输入（对齐 productInput）。
func ProductInput(input map[string]any) (map[string]any, error) {
	kind, _ := input["kind"].(string)
	if kind != "credits" && kind != "membership" && kind != "partner" && kind != "team" {
		return nil, apperr.New("商品类型无效")
	}
	if kind == "credits" && intVal(input["credits"]) < 1 {
		return nil, apperr.New("积分包必须包含积分")
	}
	compare := intVal(input["compareAmountFen"])
	if compare > 0 && compare < intVal(input["amountFen"]) {
		return nil, apperr.New("参考价格不能低于实际价格")
	}
	partnerTier := 0
	partnerDays := 0
	if kind == "partner" {
		partnerTier = intVal(input["partnerTier"])
		if partnerTier < 1 || partnerTier > 2 {
			return nil, apperr.New("合伙人等级无效")
		}
		partnerDays = 365
	}
	name, err := text(strOf(input["name"]), "商品名称", 80, true)
	if err != nil {
		return nil, err
	}
	// tierName 是套餐档位的展示名。tier 仍是排序/权限分组用的数字，
	// 这样后台新增「专业版」「旗舰版」等档位时不用改代码，套餐配置也能按名字联动。
	tierName, err := text(strOf(input["tierName"]), "套餐名称", 40, false)
	if err != nil {
		return nil, err
	}
	desc, err := text(strOf(input["description"]), "商品说明", 1000, false)
	if err != nil {
		return nil, err
	}
	amountFen, err := integer(intVal(input["amountFen"]), "人民币金额（分）", 1, 100000000)
	if err != nil {
		return nil, err
	}
	credits, err := integer(intVal(input["credits"]), "商品积分", 0, 10000000)
	if err != nil {
		return nil, err
	}
	membershipDays := 0
	if kind == "membership" || kind == "partner" || kind == "team" {
		membershipDays, err = integer(intVal(input["membershipDays"]), "会员天数", 1, 3660)
		if err != nil {
			return nil, err
		}
	}
	// 积分包有效期：**留空默认 30 天**（运营口径：从支付当天起算），
	// 显式填 0 才是永久。原来这里把下限直接设成 0 并当作默认值 ——
	// 后台不填就变成「永不过期」，与运营规则不符。
	validityMin := 1
	if kind == "credits" {
		validityMin = 0
	}
	validityDays := 0
	if kind == "credits" {
		validityDays = 30
	}
	if raw, exists := input["creditValidityDays"]; exists && raw != nil {
		validityDays = intVal(raw)
	}
	creditValidityDays, err := integer(validityDays, "积分有效天数", validityMin, 3660)
	if err != nil {
		return nil, err
	}
	refundPolicy, err := text(strOf(input["refundPolicy"]), "退款说明", 2000, true)
	if err != nil {
		return nil, err
	}
	benefits, err := text(strOf(input["benefits"]), "权益说明", 2000, false)
	if err != nil {
		return nil, err
	}
	badge, err := text(strOf(input["badge"]), "卡片角标", 32, false)
	if err != nil {
		return nil, err
	}
	// 小程序虚拟支付的「道具 ID」：MP 虚拟支付 → 道具管理里发布后的 ID。
	// 现金道具直购要求商品价格与 MP 后台道具价格一致，这里只校验长度；
	// 下单时再把订单金额作为 goodsPrice 传给微信做二次校验。
	xpayProductID := strings.TrimSpace(strOf(input["xpayProductId"]))
	if len([]rune(xpayProductID)) > 64 {
		return nil, apperr.New("微信虚拟支付道具 ID 不能超过 64 字")
	}
	showOnWeb, showOnMini := true, true
	if value, exists := input["showOnWeb"]; exists {
		showOnWeb, _ = value.(bool)
	}
	if value, exists := input["showOnMini"]; exists {
		showOnMini, _ = value.(bool)
	}
	return map[string]any{
		"partnerTier": partnerTier, "partnerDays": partnerDays, "badge": badge,
		"featured": input["featured"] == true, "sortOrder": intVal(input["sortOrder"]),
		"compareAmountFen": compare, "name": name, "description": desc, "kind": kind,
		"currency": "CNY", "amountFen": amountFen, "credits": credits, "tierName": tierName,
		"tier": intVal(input["tier"]), "requiresMembership": input["requiresMembership"] == true,
		"regularBonusPercent": intVal(input["regularBonusPercent"]), "annualBonusPercent": intVal(input["annualBonusPercent"]),
		"creditValidityDays": creditValidityDays, "membershipDays": membershipDays,
		"refundPolicy": refundPolicy, "benefits": benefits,
		"showOnWeb": showOnWeb, "showOnMini": showOnMini,
		"xpayProductId": xpayProductID,
	}, nil
}

func text(value, label string, max int, required bool) (string, error) {
	if len([]rune(value)) > max || (required && strings.TrimSpace(value) == "") {
		return "", apperr.New(label + "无效")
	}
	return value, nil
}

func integer(v int, label string, min, max int) (int, error) {
	if v < min || v > max {
		return 0, apperr.New(fmt.Sprintf("%s须在 %d–%d 之间", label, min, max))
	}
	return v, nil
}

func (s *Store) SaveProduct(tx *sql.Tx, actor string, input map[string]any) (map[string]any, error) {
	product, err := ProductInput(input)
	if err != nil {
		return nil, err
	}
	sku := strOf(input["id"])
	if sku == "" {
		sku = newID()
	} else if _, err := identifier(sku, "商品编号"); err != nil {
		return nil, err
	}
	// 生效权限不是商品表单里的字段（表单只管价格/积分/天数），
	// 所以这里单独挂上去：表单保存时若没带 entitlements，**沿用当前版本的**，
	// 否则运营改个价格就会把整个套餐的模型白名单清空。
	prev := s.latestProductData(tx, sku)
	currentRevision := 1
	if prev != nil && intVal(prev["revision"]) > 0 {
		currentRevision = intVal(prev["revision"])
	}
	if prev != nil {
		if v, ok := input["revision"]; ok && intVal(v) != currentRevision {
			return nil, apperr.WithStatus(409, "商品已更新，请刷新后重试")
		}
	}
	entRaw, hasEnt := input["entitlements"]
	if !hasEnt || entRaw == nil {
		if prev != nil {
			if v, ok := prev["entitlements"]; ok && v != nil {
				entRaw, hasEnt = v, true
			}
		}
	}
	if hasEnt && entRaw != nil {
		normalized, e := NormalizeEntitlements(entRaw)
		if e != nil {
			return nil, e
		}
		product["entitlements"] = normalized
	}
	var latest int
	_ = tx.QueryRow("SELECT COALESCE(MAX(version),0) FROM billing_products WHERE id=?", sku).Scan(&latest)
	if v, ok := input["version"]; ok && intVal(v) != latest {
		return nil, apperr.WithStatus(409, "商品已更新，请刷新后重试")
	}
	published := 0
	if input["published"] == true {
		published = 1
	}
	product["revision"] = currentRevision
	if latest > 0 {
		product["revision"] = currentRevision + 1
	}
	// 商品版本只用于「新增商品」和已有订单的价格快照。编辑现有商品时
	// 原地更新当前行，避免运营每保存一次就产生 vN+1，迫使 Bonnie 重新登记
	// 套餐版本，最终在支付前报 PACKAGE_MISMATCH。
	if latest == 0 {
		if _, err := tx.Exec("INSERT INTO billing_products VALUES(?,?,?,?,?)", sku, 1, marshalData(product), published, stamp()); err != nil {
			return nil, err
		}
		s.Audit(tx, actor, "product_create", fmt.Sprintf("%s:%d", sku, 1), "")
	} else {
		result, err := tx.Exec("UPDATE billing_products SET data=?,published=? WHERE id=? AND version=?", marshalData(product), published, sku, latest)
		if err != nil {
			return nil, err
		}
		if affected, err := result.RowsAffected(); err != nil {
			return nil, err
		} else if affected == 0 && !productRowExists(tx, sku, latest) {
			return nil, apperr.WithStatus(409, "商品已更新，请刷新后重试")
		}
		s.Audit(tx, actor, "product_update", fmt.Sprintf("%s:%d", sku, latest), "")
	}
	// 同一档位的月付/年付是两条商品，但套餐名应该只有一个。
	// 运营在任意一条商品上改「套餐名称」，同组其它周期一起改名；
	// 只改价格或改档位时不触发，避免误改别的套餐。
	nextKey := benefitGroupKey(product)
	if planName := strings.TrimSpace(strOf(product["tierName"])); planName != "" && nextKey != "" && (prev == nil || benefitGroupKey(prev) == nextKey) {
		if err := s.propagatePlanTierName(tx, actor, nextKey, planName); err != nil {
			return nil, err
		}
	}
	var rowData string
	var version int
	var pub int
	var createdAt string
	if err := tx.QueryRow("SELECT id,version,data,published,created_at FROM billing_products WHERE id=? AND version=?", sku, latestOrOne(latest)).Scan(&sku, &version, &rowData, &pub, &createdAt); err != nil {
		return nil, err
	}
	out := map[string]any{"id": sku, "version": version, "revision": intVal(product["revision"]), "published": pub == 1, "created_at": createdAt}
	out["data"] = parseData(rowData)
	return out, nil
}

// propagatePlanTierName 把套餐名称同步到同一分组下的所有商品（月付/年付）。
// revision 一起递增：其它后台表单如果还拿着旧版本保存，会收到 409 而不是把旧名字写回去。
func (s *Store) propagatePlanTierName(tx *sql.Tx, actor, groupKey, tierName string) error {
	if groupKey == "" || strings.TrimSpace(tierName) == "" {
		return nil
	}
	changed := 0
	for _, p := range s.Products(tx, true) {
		data, ok := p["data"].(map[string]any)
		if !ok || benefitGroupKey(data) != groupKey {
			continue
		}
		if strings.TrimSpace(strOf(data["tierName"])) == tierName {
			continue
		}
		data["tierName"] = tierName
		data["revision"] = intVal(data["revision"]) + 1
		id := strOf(p["id"])
		version := intVal(p["version"])
		if _, err := tx.Exec("UPDATE billing_products SET data=? WHERE id=? AND version=?", marshalData(data), id, version); err != nil {
			return err
		}
		changed++
	}
	if changed > 0 {
		s.Audit(tx, actor, "plan_rename", groupKey, tierName)
	}
	return nil
}

// DeleteProducts 删除套餐分组下的全部商品（含历史版本）。
// 订单里保存的是下单时的商品快照，删商品不会改动已有订单；
// 但生效中的会员会失去该档位的权益，所以 handler 会先拦有活跃会员的套餐。
func (s *Store) DeleteProducts(tx *sql.Tx, actor string, ids []string) error {
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if _, err := tx.Exec("DELETE FROM billing_products WHERE id=?", id); err != nil {
			return err
		}
		s.Audit(tx, actor, "product_delete", id, "")
	}
	return nil
}

func latestOrOne(version int) int {
	if version <= 0 {
		return 1
	}
	return version
}

// MySQL reports zero affected rows when an UPDATE writes identical values.
// The product row still exists, so that is not a concurrent-edit conflict.
func productRowExists(tx *sql.Tx, id string, version int) bool {
	var found int
	return tx.QueryRow("SELECT 1 FROM billing_products WHERE id=? AND version=?", id, version).Scan(&found) == nil
}

// SetProductBenefits 只改「权益说明」：读当前版本 → 合并 → 原地更新。
//
// 走 SaveProduct 而不是直接 UPDATE，是为了复用同一套字段校验、乐观锁与审计记录 ——
// 后台「支付配置」改权益不能变成绕过商品规则的后门。
func (s *Store) SetProductBenefits(tx *sql.Tx, actor, id, benefits string) (map[string]any, error) {
	var dataJSON string
	var version, published int
	err := tx.QueryRow(
		`SELECT data, version, published FROM billing_products WHERE id=? ORDER BY version DESC LIMIT 1`, id,
	).Scan(&dataJSON, &version, &published)
	if err != nil {
		return nil, apperr.New("商品不存在：" + id)
	}
	input := parseData(dataJSON)
	input["id"] = id
	input["version"] = version
	input["published"] = published == 1
	input["benefits"] = benefits
	return s.SaveProduct(tx, actor, input)
}

// SetProductEntitlements 只改「生效权限」：读当前版本 → 合并 → 原地更新。
// 与 SetProductBenefits 同一套路：权限变更同样要校验与审计。
func (s *Store) SetProductEntitlements(tx *sql.Tx, actor, id string, ent map[string]any) (map[string]any, error) {
	data := s.latestProductData(tx, id)
	if data == nil {
		return nil, apperr.New("商品不存在：" + id)
	}
	var version, published int
	if err := tx.QueryRow(
		`SELECT version, published FROM billing_products WHERE id=? ORDER BY version DESC LIMIT 1`, id,
	).Scan(&version, &published); err != nil {
		return nil, apperr.New("商品不存在：" + id)
	}
	data["id"] = id
	data["version"] = version
	data["published"] = published == 1
	data["entitlements"] = ent
	return s.SaveProduct(tx, actor, data)
}

// SetProductPricing 只改「金额 / 参考价 / 积分」：读当前版本 → 合并 → 原地更新。
//
// 和权益/权限同一套路，绝不绕过 SaveProduct：价格变更同样要过 ProductInput 的校验
// （金额 ≥ 1 分、积分包必须有积分、参考价不能低于现价）与审计。
// 已有订单不受影响 —— 订单行存的是下单时的价格快照。
func (s *Store) SetProductPricing(tx *sql.Tx, actor, id string, amountFen, compareAmountFen, credits int, showOnWeb, showOnMini *bool) (map[string]any, error) {
	data := s.latestProductData(tx, id)
	if data == nil {
		return nil, apperr.New("商品不存在：" + id)
	}
	var version, published int
	if err := tx.QueryRow(
		`SELECT version, published FROM billing_products WHERE id=? ORDER BY version DESC LIMIT 1`, id,
	).Scan(&version, &published); err != nil {
		return nil, apperr.New("商品不存在：" + id)
	}
	data["id"] = id
	data["version"] = version
	data["published"] = published == 1
	data["amountFen"] = amountFen
	data["compareAmountFen"] = compareAmountFen
	data["credits"] = credits
	if showOnWeb != nil {
		data["showOnWeb"] = *showOnWeb
	}
	if showOnMini != nil {
		data["showOnMini"] = *showOnMini
	}
	return s.SaveProduct(tx, actor, data)
}

func ProductShownOn(data map[string]any, client string) bool {
	switch client {
	case "mini":
		if visible, exists := data["showOnMini"].(bool); exists {
			return visible
		}
	case "web", "":
		if visible, exists := data["showOnWeb"].(bool); exists {
			return visible
		}
	}
	return true
}

// latestProductData 最新版本的商品数据（不含 version/published），没有则 nil。
func (s *Store) latestProductData(tx *sql.Tx, id string) map[string]any {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	var dataJSON string
	err := tx.QueryRow(
		`SELECT data FROM billing_products WHERE id=? ORDER BY version DESC LIMIT 1`, id,
	).Scan(&dataJSON)
	if err != nil {
		return nil
	}
	return parseData(dataJSON)
}

// CreateOrder 用户下单
func (s *Store) CreateOrder(tx *sql.Tx, user string, input map[string]any) (map[string]any, error) {
	if err := s.Personal(tx, user); err != nil {
		return nil, err
	}
	key := strOf(input["key"])
	if _, err := identifier(key, "下单请求标识"); err != nil {
		return nil, err
	}
	channel := strOf(input["channel"])
	if channel != "wechat" && channel != "alipay" {
		return nil, apperr.New("支付渠道无效")
	}
	var oldID string
	_ = tx.QueryRow("SELECT id FROM billing_orders WHERE user_id=? AND request_key=?", user, key).Scan(&oldID)
	if oldID != "" {
		old, err := s.Order(tx, oldID)
		if err != nil {
			return nil, err
		}
		od := dataOf(old["data"])
		if strOf(od["productId"]) != strOf(input["productId"]) || strOf(old["channel"]) != channel {
			return nil, apperr.WithStatus(409, "请求标识已用于其他订单")
		}
		// custom 下单：同一 key 但 credits 不同，视为新订单意图，拒绝复用旧单
		if strOf(input["productId"]) == "custom" && intVal(od["expectedCredits"]) != intVal(input["credits"]) {
			return nil, apperr.WithStatus(409, "请求标识已用于其他积分数量的订单，请刷新后重试")
		}
		return old, nil
	}
	productId := strOf(input["productId"])
	now := stamp()
	var pending int
	_ = tx.QueryRow("SELECT COUNT(*) FROM billing_orders WHERE user_id=? AND status IN ('pending','creating') AND expires_at>?", user, now).Scan(&pending)
	if pending >= 10 {
		return nil, apperr.WithStatus(429, "待支付订单过多，请先处理已有订单")
	}

	var configured map[string]any
	var productVersion any

	if productId == "custom" {
		// 按量购买：从 policy 读单价，用户传 credits（积分数量）自定义金额。
		policy := s.Policy(tx)
		unitFen := intVal(policy["creditUnitFen"])
		if unitFen <= 0 {
			return nil, apperr.WithStatus(409, "按量购买未启用，请联系管理员配置单价")
		}
		credits := intVal(input["credits"])
		minC := intVal(policy["customMinCredits"])
		maxC := intVal(policy["customMaxCredits"])
		if minC <= 0 {
			minC = 100
		}
		if maxC <= 0 {
			maxC = 100000
		}
		if credits < minC || credits > maxC {
			return nil, apperr.New(fmt.Sprintf("购买积分数量须在 %d ~ %d 之间", minC, maxC))
		}
		amountFen := credits * unitFen
		validityDays := intVal(policy["customCreditValidityDays"])
		if validityDays <= 0 {
			validityDays = 365
		}
		configured = map[string]any{
			"id":                 "custom",
			"kind":               "credits",
			"name":               fmt.Sprintf("%d 积分（按量购买）", credits),
			"credits":            credits,
			"amountFen":          amountFen,
			"creditValidityDays": validityDays,
		}
	} else {
		product := s.FindProduct(tx, productId)
		if product == nil {
			return nil, apperr.NotFound("商品尚未上架")
		}
		configured = product["data"].(map[string]any)
		productVersion = product["version"]
		if !ProductShownOn(configured, strOf(input["client"])) {
			return nil, apperr.NotFound("商品尚未上架")
		}
		if s.Events != nil && s.Events.Offer != nil {
			configured = s.Events.Offer(user, configured, input)
		}
		terms := s.PurchaseTerms(tx, user, configured)
		if terms["eligible"] != true {
			return nil, apperr.Forbidden("请先开通会员后再购买积分包")
		}
	}
	orderID := newID()
	expires := time.Now().Add(OrderTTL).UTC().Format("2006-01-02T15:04:05.000Z")
	// custom 下单没有 productVersion；普通商品把 id/version 一起存档。
	orderData := map[string]any{
		"productId": productId, "product": configured,
		"expectedCredits": intVal(configured["credits"]),
	}
	if productVersion != nil {
		orderData["productVersion"] = productVersion
	}
	if _, err := tx.Exec(`INSERT INTO billing_orders(id,user_id,request_key,channel,status,total_fen,data,created_at,expires_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, orderID, user, key, channel, "pending",
		intVal(configured["amountFen"]),
		marshalData(orderData), stamp(), expires); err != nil {
		return nil, err
	}
	return s.Order(tx, orderID)
}

func (s *Store) FindProduct(tx *sql.Tx, id string) map[string]any {
	for _, p := range s.Products(tx, false) {
		if strOf(p["id"]) == id {
			return p
		}
	}
	return nil
}

func (s *Store) Checkout(tx *sql.Tx, orderID string, data map[string]any) (map[string]any, error) {
	current, err := s.Order(tx, orderID)
	if err != nil {
		return nil, err
	}
	if strOf(current["status"]) != "pending" {
		return current, nil
	}
	cd := dataOf(current["data"])
	cd["checkout"] = data
	if _, err := tx.Exec("UPDATE billing_orders SET data=? WHERE id=?", marshalData(cd), orderID); err != nil {
		return nil, err
	}
	return s.Order(tx, orderID)
}

func (s *Store) CheckoutAttempt(tx *sql.Tx, orderID string) error {
	current, err := s.Order(tx, orderID)
	if err != nil {
		return err
	}
	cd := dataOf(current["data"])
	cd["checkoutAttempted"] = true
	return s.SetOrderData(tx, orderID, cd)
}

// OrderPaymentDeadline caps the order lifetime by the Bonnie binding and by
// the actual channel deadline, if already available.
func OrderPaymentDeadline(order map[string]any) time.Time {
	expires, _ := time.Parse(time.RFC3339Nano, strOf(order["expires_at"]))
	data := dataOf(order["data"])
	if ms := parseInt64(data["bonniePaymentExpiresAt"]); ms > 0 {
		deadline := time.UnixMilli(ms)
		if expires.IsZero() || deadline.Before(expires) {
			expires = deadline
		}
	}
	if checkout, ok := data["checkout"].(map[string]any); ok {
		if deadline, err := time.Parse(time.RFC3339Nano, strOf(checkout["expiresAt"])); err == nil && (expires.IsZero() || deadline.Before(expires)) {
			expires = deadline
		}
	}
	return expires
}

// resolveWalletUser 决定这笔订单的积分该记到谁的钱包。
//
// 默认是下单人；团队套餐（product.kind == "team"）则记到团队虚拟用户 id 上，
// 由 Events.Beneficiary 给出。**只有它返回非空时才覆盖**：
// TeamBeneficiary 对普通订单返回 product.teamId，也就是空字符串，
// 早期版本无条件覆盖 → 普通充值订单的 billing_lots.user_id / billing_ledger.user_id
// 全是 ”，用户钱包永远停在注册赠送的积分上（钱付了、积分不到账）。
func resolveWalletUser(order map[string]any, beneficiary func(map[string]any) string) string {
	user := strOf(order["user_id"])
	if beneficiary == nil {
		return user
	}
	if b := strings.TrimSpace(beneficiary(order)); b != "" {
		return b
	}
	return user
}

// received 支付到账（幂等，含积分入账/会员/事件）。
func (s *Store) Received(tx *sql.Tx, payment map[string]any) (map[string]any, error) {
	// 先锁订单行：渠道重复投递 / 用户主动查单 + 回调同时到达时，
	// 只有第一个事务能走到「插积分批次」，其余走幂等返回。
	current, err := s.OrderLocked(tx, strOf(payment["orderId"]))
	if err != nil {
		return nil, err
	}
	if strOf(payment["channel"]) != strOf(current["channel"]) ||
		strOf(payment["currency"]) != "CNY" ||
		intVal(payment["amountFen"]) != intVal(current["total_fen"]) ||
		strOf(payment["state"]) != "paid" {
		return nil, apperr.WithStatus(409, "支付结果与订单不一致")
	}
	transactionID := strOf(payment["transactionId"])
	eventID := strOf(payment["eventId"])
	if transactionID == "" || eventID == "" {
		return nil, apperr.WithStatus(409, "支付结果缺少渠道流水或事件编号")
	}
	digest := sha256hex(fmt.Sprintf(`{"order":%q,"amount":%d,"transactionId":%q,"state":%q}`,
		current["id"], intVal(payment["amountFen"]), transactionID, strOf(payment["state"])))
	var priorHash string
	_ = tx.QueryRow("SELECT payload_hash FROM billing_events WHERE channel=? AND event_id=?",
		strOf(payment["channel"]), eventID).Scan(&priorHash)
	if priorHash != "" {
		if priorHash != digest {
			return nil, apperr.WithStatus(409, "支付事件内容冲突")
		}
		return current, nil
	}
	if curTx := strOf(current["provider_tx"]); curTx != "" && curTx != transactionID {
		return nil, apperr.WithStatus(409, "同一订单收到不同支付流水，请人工核对")
	}
	if strOf(current["provider_tx"]) == "" {
		var dup string
		_ = tx.QueryRow("SELECT id FROM billing_orders WHERE channel=? AND provider_tx=?", strOf(payment["channel"]), transactionID).Scan(&dup)
		if dup != "" {
			return nil, apperr.WithStatus(409, "支付流水已关联其他订单")
		}
		cd := dataOf(current["data"])
		product, _ := cd["product"].(map[string]any)
		terms := s.PurchaseTerms(tx, strOf(current["user_id"]), product)
		paid := stamp()
		if channelPaidAt := intVal(payment["paidAt"]); channelPaidAt > 0 {
			// The provider's success time is the contractual payment time. Keep
			// it separate from paid_at (our receipt time) so Bonnie can enforce
			// the quote's payment window without being fooled by callback delay.
			cd["channelPaidAt"] = channelPaidAt
		}
		recharge, err := s.BonnieRecharge(tx, strOf(current["id"]))
		if err != nil {
			return nil, err
		}
		if recharge == nil && cd["bonnieCreditStatus"] == "awaiting_payment" {
			return nil, apperr.Conflict("充值订单缺少 Bonnie 入账快照")
		}
		if recharge != nil {
			if intVal(payment["paidAt"]) <= 0 {
				return nil, apperr.WithStatus(http.StatusBadGateway, "支付渠道未返回真实付款时间，请稍后查询原订单")
			}
			if strOf(payment["merchantId"]) != recharge.Terms.MerchantID || strOf(payment["channel"]) != recharge.Terms.Channel {
				return nil, apperr.WithStatus(409, "支付商户与 Bonnie 充值订单不一致")
			}
			// 两端都按下单快照发放，不受付款期间的会员或套餐变更影响。
			terms["credits"] = recharge.Terms.PrincipalCredits + recharge.Terms.GiftCredits
			terms["bonusCredits"] = recharge.Terms.GiftCredits
			cd["bonnieCreditStatus"] = "pending"
			if err := s.enqueueBonnieRecharge(tx, strOf(current["user_id"]), strOf(current["id"]), *recharge); err != nil {
				return nil, err
			}
		}
		var beneficiary func(map[string]any) string
		if s.Events != nil {
			beneficiary = s.Events.Beneficiary
		}
		walletUser := resolveWalletUser(current, beneficiary)
		if _, err := tx.Exec("UPDATE billing_orders SET status='paid',provider_tx=?,paid_at=? WHERE id=?", transactionID, paid, current["id"]); err != nil {
			return nil, err
		}
		cd["walletUser"] = walletUser
		cd["grantedCredits"] = terms["credits"]
		paidCredits := 0
		if product["kind"] != "partner" {
			paidCredits = intVal(product["credits"])
		}
		if recharge != nil {
			paidCredits = recharge.Terms.PrincipalCredits
		}
		cd["paidCredits"] = paidCredits
		cd["bonusCredits"] = terms["bonusCredits"]
		if err := s.SetOrderData(tx, strOf(current["id"]), cd); err != nil {
			return nil, err
		}
		if credits := intVal(terms["credits"]); credits > 0 && recharge == nil {
			if err := s.creditOrderLot(tx, current, walletUser, paid, credits); err != nil {
				return nil, err
			}
		}
		if intVal(product["membershipDays"]) > 0 && product["skipMembership"] != true {
			last := ""
			_ = tx.QueryRow(`SELECT MAX(m.ends_at) FROM billing_memberships m JOIN billing_orders o ON o.id=m.order_id
				WHERE m.user_id=? AND JSON_EXTRACT(o.data,'$.product.kind')=? AND COALESCE(JSON_EXTRACT(o.data,'$.product.tier'),0)=?
				AND JSON_EXTRACT(o.data,'$.product.membershipDays')=?`,
				walletUser, strOf(product["kind"]), intVal(product["tier"]), intVal(product["membershipDays"])).Scan(&last)
			startT := time.Now()
			if last != "" {
				if t, err := time.Parse("2006-01-02T15:04:05.000Z", last); err == nil && t.After(startT) {
					startT = t
				}
			}
			start := startT.UTC().Format("2006-01-02T15:04:05.000Z")
			end := startT.Add(time.Duration(intVal(product["membershipDays"])) * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
			if _, err := tx.Exec("INSERT INTO billing_memberships VALUES(?,?,?,?,?,?)", current["id"], walletUser, strOf(product["name"]), start, end, end); err != nil {
				return nil, err
			}
		}
		if s.Events != nil && s.Events.Paid != nil {
			s.Events.Paid(mustOrder(tx, s, strOf(current["id"])))
		}
	}
	if _, err := tx.Exec("INSERT INTO billing_events VALUES(?,?,?,?,?)", strOf(payment["channel"]), eventID, digest, current["id"], stamp()); err != nil {
		return nil, err
	}
	return s.Order(tx, strOf(current["id"]))
}

func (s *Store) creditOrderLot(tx *sql.Tx, order map[string]any, user, paid string, credits int) error {
	product := dataOf(dataOf(order["data"])["product"])
	expires := forever
	if days := intVal(product["creditValidityDays"]); days != 0 {
		base, err := time.Parse(time.RFC3339Nano, paid)
		if err != nil {
			return err
		}
		expires = base.UTC().AddDate(0, 0, days).Format("2006-01-02T15:04:05.000Z")
	}
	if _, err := tx.Exec("INSERT INTO billing_lots(id,user_id,order_id,credits,expires_at) VALUES(?,?,?,?,?)",
		newID(), user, order["id"], credits, expires); err != nil {
		return err
	}
	balance := s.RawBalance(tx, user)
	_, err := tx.Exec(`INSERT INTO billing_ledger VALUES(?,?,?,?,?,?,?,?,?,?)`, newID(), user, "purchase", credits, 0,
		"order:"+strOf(order["id"]), intVal(balance["available"]), intVal(balance["held"]), strOf(product["name"]), stamp())
	return err
}

func mustOrder(tx *sql.Tx, s *Store, id string) map[string]any {
	o, _ := s.Order(tx, id)
	return o
}

func (s *Store) CloseOrder(tx *sql.Tx, orderID, status string) (map[string]any, error) {
	if status == "" {
		status = "closed"
	}
	current, err := s.Order(tx, orderID)
	if err != nil {
		return nil, err
	}
	if strOf(current["provider_tx"]) == "" {
		if _, err := tx.Exec("UPDATE billing_orders SET status=? WHERE id=?", status, orderID); err != nil {
			return nil, err
		}
	}
	return s.Order(tx, orderID)
}

// allocate 冻结积分（FIFO 按到期时间）。
//
// 批次行必须 FOR UPDATE：可用额度是「读出来算的」，不加锁的话两个并发入队
// （同一个用户连点两次生成、或两个标签页同时提交）会读到同一份余额，
// 各自 UPDATE reserved=reserved+? 都成功，于是可用积分被冻结成负数 ——
// 也就是「300 积分却跑了两笔 200 的任务」。加行锁后第二笔会等第一笔提交，
// 再按最新余额判断，余额不足直接 402。
func (s *Store) Allocate(tx *sql.Tx, user string, amount int) ([]map[string]any, error) {
	s.Expire(tx, user)
	if intVal(s.RawBalance(tx, user)["available"]) < amount {
		return nil, apperr.WithStatus(402, "可用积分不足，请先充值或减少生成数量")
	}
	left := amount
	var allocations []map[string]any
	rows, err := tx.Query("SELECT id,credits,spent,reserved,revoked FROM billing_lots WHERE user_id=? AND expires_at>? AND credits>spent+reserved+revoked ORDER BY expires_at,id FOR UPDATE", user, stamp())
	if err != nil {
		return nil, err
	}
	type lotRow struct {
		id                                string
		credits, spent, reserved, revoked int
	}
	var lots []lotRow
	for rows.Next() {
		var l lotRow
		if rows.Scan(&l.id, &l.credits, &l.spent, &l.reserved, &l.revoked) == nil {
			lots = append(lots, l)
		}
	}
	rows.Close()
	for _, l := range lots {
		avail := l.credits - l.spent - l.reserved - l.revoked
		take := left
		if take > avail {
			take = avail
		}
		if take <= 0 {
			continue
		}
		if _, err := tx.Exec("UPDATE billing_lots SET reserved=reserved+? WHERE id=?", take, l.id); err != nil {
			return nil, err
		}
		allocations = append(allocations, map[string]any{"lot": l.id, "credits": take})
		left -= take
		if left <= 0 {
			break
		}
	}
	return allocations, nil
}

// Charge 直接扣费（v42 起替代 Allocate 的冻结语义）。
//
// 用户口径原话：「冻结积分去掉这个功能，直接就是如果当用户生成的任务生成了一段
// 时间，他取消了那么就按照他 token 去退积分，还有任务失败了就直接返回全部的积分」。
//
// 所以入队时就把积分真的从批次里花掉（spent+x，而不是 reserved+x）：
// 前端「可用积分」当场减少，流水里是一条正常的 consume，不再有「冻结」这个中间态。
// 失败 → 全额退回（spent-x），取消 → 按已用 token 结算后把余额退回。
//
// 余额判断和 Allocate 一样必须在行锁里做：两个标签页同时提交时，第二笔要看到
// 第一笔已经扣掉之后的余额，否则会出现「300 积分跑了两笔 200 的任务」。
func (s *Store) Charge(tx *sql.Tx, user string, amount int) ([]map[string]any, error) {
	if amount <= 0 {
		return nil, nil
	}
	s.Expire(tx, user)
	if intVal(s.RawBalance(tx, user)["available"]) < amount {
		return nil, apperr.WithStatus(402, "可用积分不足，请先充值或减少生成数量")
	}
	left := amount
	var allocations []map[string]any
	rows, err := tx.Query("SELECT id,credits,spent,reserved,revoked FROM billing_lots WHERE user_id=? AND expires_at>? AND credits>spent+reserved+revoked ORDER BY expires_at,id FOR UPDATE", user, stamp())
	if err != nil {
		return nil, err
	}
	type lotRow struct {
		id                                string
		credits, spent, reserved, revoked int
	}
	var lots []lotRow
	for rows.Next() {
		var l lotRow
		if rows.Scan(&l.id, &l.credits, &l.spent, &l.reserved, &l.revoked) == nil {
			lots = append(lots, l)
		}
	}
	rows.Close()
	for _, l := range lots {
		avail := l.credits - l.spent - l.reserved - l.revoked
		take := left
		if take > avail {
			take = avail
		}
		if take <= 0 {
			continue
		}
		if _, err := tx.Exec("UPDATE billing_lots SET spent=spent+? WHERE id=?", take, l.id); err != nil {
			return nil, err
		}
		allocations = append(allocations, map[string]any{"lot": l.id, "credits": take})
		left -= take
		if left <= 0 {
			break
		}
	}
	if left > 0 {
		// 并发抢光的极端情况：已经扣掉的部分不能留在内存里，让事务回滚即可。
		return nil, apperr.WithStatus(402, "可用积分不足，请先充值或减少生成数量")
	}
	return allocations, nil
}

// refundLots 把已扣的积分退回批次（spent-x），逆序退还 —— 先退最晚到期的，
// 让用户的长期积分留到最后，符合 FIFO 消费的最优解。
func (s *Store) refundLots(tx *sql.Tx, item map[string]any, amount int) int {
	if amount <= 0 {
		return 0
	}
	allocs, _ := item["allocations"].([]any)
	left := amount
	for i := len(allocs) - 1; i >= 0 && left > 0; i-- {
		am, _ := allocs[i].(map[string]any)
		if am == nil {
			continue
		}
		take := intVal(am["credits"])
		if take > left {
			take = left
		}
		if take <= 0 {
			continue
		}
		lotID := strOf(am["lot"])
		s.ensureLotUsable(tx, lotID)
		if _, err := tx.Exec("UPDATE billing_lots SET spent=spent-? WHERE id=?", take, lotID); err != nil {
			break
		}
		left -= take
	}
	return amount - left
}

// ensureLotUsable 保证退款不会退进一个已经过期的批次。
//
// 过期批次在 Expire 后 available 恒为 0（RawBalance 的 CASE WHEN expires_at>now），
// 只把 spent 减回去，用户看到的是「任务失败了但积分没回来」。任务最多跑几分钟，
// 这里顺延 7 天就够了，也不会让「已过期积分」被无限反复使用。
func (s *Store) ensureLotUsable(tx *sql.Tx, lotID string) {
	var exp string
	if err := tx.QueryRow("SELECT expires_at FROM billing_lots WHERE id=?", lotID).Scan(&exp); err != nil {
		return
	}
	if exp > stamp() {
		return
	}
	_, _ = tx.Exec("UPDATE billing_lots SET expires_at=? WHERE id=?",
		time.Now().UTC().Add(7*24*time.Hour).Format("2006-01-02T15:04:05.000Z"), lotID)
}

// ---- 冻结（holds） ----
//
// v42 起新任务不再走冻结，改用 Charge 直接扣费；holds 表仍保留，
// 一是作为「这笔扣费对应哪个任务、实际用了多少 token」的凭据，
// 二是让历史上还没结算完的老任务能按原逻辑收尾（item.mode != "charge"）。

func (s *Store) GetHold(tx *sql.Tx, jobID string) map[string]any {
	return s.getHold(tx, jobID, false)
}

// GetHoldLocked 与 GetHold 相同，但加 FOR UPDATE 行锁。
//
// 结算由任务状态变化驱动，而进度心跳每 2 秒就会触发一次，同一份 hold 的
// 两次 reconcile 完全可能并发：两边都读到 state=reserved，就会把同一笔积分
// 结算两次。结算入口统一走这里，靠行锁串行化。
func (s *Store) GetHoldLocked(tx *sql.Tx, jobID string) map[string]any {
	return s.getHold(tx, jobID, true)
}

func (s *Store) getHold(tx *sql.Tx, jobID string, lock bool) map[string]any {
	q := "SELECT h.id,h.job_id,h.user_id,h.data,h.created_at,h.updated_at FROM billing_holds h JOIN billing_hold_jobs j ON j.hold_id=h.id WHERE j.job_id=?"
	if lock {
		q += " FOR UPDATE"
	}
	row := tx.QueryRow(q, jobID)
	m, err := scanRowCols(row, []string{"id", "job_id", "user_id", "data", "created_at", "updated_at"})
	if err != nil {
		return nil
	}
	m["data"] = dataOf(m["data"])
	return m
}

func (s *Store) WriteHold(tx *sql.Tx, hold map[string]any) {
	_, _ = tx.Exec("UPDATE billing_holds SET job_id=?,data=?,updated_at=? WHERE id=?",
		strOf(hold["job_id"]), marshalData(hold["data"].(map[string]any)), stamp(), strOf(hold["id"]))
}

// ReserveJob 任务入队时的费用处理。
//
// v42 起语义变了：不再「冻结」，而是直接扣费（Charge）。方法的调用方与返回结构
// 保持不变，这样 handler / worker / outbox 都不用改；区别只在批次行的写法上：
// Charge 把 spent 加上去，FinishItem 的 settled 分支就不再动批次（已经扣过了），
// released 分支负责把积分退回去。
//
// canResume/retryOf 那套「复用上次 hold」的逻辑保留：老任务（mode 不是 charge）
// 仍在冻结语义下，恢复时不能重复扣。
func (s *Store) ReserveJob(tx *sql.Tx, user, jobID string, quote map[string]any, retryOf string, canResume bool) (map[string]any, error) {
	if err := requireLocalWallet(tx, user); err != nil {
		return nil, err
	}
	if err := s.Personal(tx, user); err != nil {
		return nil, err
	}
	if existing := s.GetHold(tx, jobID); existing != nil {
		return existing, nil
	}
	prior := s.GetHold(tx, retryOf)
	if prior != nil {
		items := prior["data"].(map[string]any)["items"].([]any)
		hasActive := false
		for _, it := range items {
			state := strOf(it.(map[string]any)["state"])
			if state == "reserved" || state == "dispatched" || state == "review" {
				hasActive = true
				break
			}
		}
		if hasActive {
			if strOf(prior["user_id"]) != user || !canResume {
				return nil, apperr.WithStatus(409, "上次任务的费用待核对，暂不能重复生成")
			}
			for _, it := range items {
				im := it.(map[string]any)
				if strOf(im["state"]) == "reserved" {
					return nil, apperr.WithStatus(409, "原任务尚未结束")
				}
			}
			prior["job_id"] = jobID
			added := 0
			quoteItems, _ := quote["items"].([]any)
			for _, it := range items {
				im := it.(map[string]any)
				if strOf(im["state"]) == "review" {
					im["state"] = "reserved"
				} else if strOf(im["state"]) == "released" && quoteHasIndex(quoteItems, intVal(im["index"])) {
					allocs, err := s.rechargeItem(tx, user, im)
					if err != nil {
						return nil, err
					}
					im["allocations"] = allocs
					im["cycle"] = intVal(im["cycle"]) + 1
					im["state"] = "reserved"
					added += intVal(im["credits"])
				}
			}
			if added > 0 {
				s.Record(tx, user, "hold", 0, added, "resume:"+jobID, "恢复后续任务预扣")
			}
			s.WriteHold(tx, prior)
			if _, err := tx.Exec("INSERT INTO billing_hold_jobs VALUES(?,?)", jobID, strOf(prior["id"])); err != nil {
				return nil, err
			}
			return prior, nil
		}
	}
	quoteItems, _ := quote["items"].([]any)
	items := make([]any, 0, len(quoteItems))
	totalCharged := 0
	for _, qi := range quoteItems {
		qm := qi.(map[string]any)
		credits := intVal(qm["credits"])
		allocs, err := s.Charge(tx, user, credits)
		if err != nil {
			return nil, err
		}
		qm["state"] = "reserved"
		qm["mode"] = "charge"
		qm["allocations"] = allocs
		items = append(items, qm)
		totalCharged += credits
	}
	holdID := newID()
	holdData := map[string]any{
		"quoteVersion": quote["version"],
		"actorId":      quote["actorId"],
		"items":        items,
	}
	if _, err := tx.Exec("INSERT INTO billing_holds VALUES(?,?,?,?,?,?)", holdID, jobID, user, marshalData(holdData), stamp(), stamp()); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("INSERT INTO billing_hold_jobs VALUES(?,?)", jobID, holdID); err != nil {
		return nil, err
	}
	if totalCharged > 0 {
		s.Record(tx, user, "consume", -totalCharged, 0, "charge:"+holdID, "生成任务扣除")
		balance := intVal(s.RawBalance(tx, user)["available"])
		if err := s.EnqueueBonniePoint(tx, user, "charge:"+holdID, "consume", -totalCharged, balance); err != nil {
			return nil, err
		}
	}
	return map[string]any{"id": holdID, "job_id": jobID, "user_id": user, "data": holdData, "created_at": stamp(), "updated_at": stamp()}, nil
}

// rechargeItem 重试时给「已退回」的条目重新扣费（老冻结语义下是重新冻结）。
func (s *Store) rechargeItem(tx *sql.Tx, user string, item map[string]any) ([]map[string]any, error) {
	if strOf(item["mode"]) == "charge" {
		return s.Charge(tx, user, intVal(item["credits"]))
	}
	return s.Allocate(tx, user, intVal(item["credits"]))
}

func quoteHasIndex(items []any, index int) bool {
	for _, it := range items {
		if intVal(it.(map[string]any)["index"]) == index {
			return true
		}
	}
	return false
}

// FinishItem 结束一条报价条目的费用处理。
//
// 两套语义并存，靠 item.mode 区分：
//
//	mode = "charge"（v42 起）：入队时已经真的扣了 credits，这里只做「多退少不补」——
//	  settled 时按实际用量（token）把差价退回，released 时全额退回；
//	无 mode（历史任务）：老冻结语义，settled 把 reserved 转成 spent，released 只释放 reserved。
//
// actual 只在 token 计价时有意义；失败/取消时传 0。
func (s *Store) FinishItem(tx *sql.Tx, hold map[string]any, item map[string]any, state string, actual int) error {
	if state == "settled" || state == "released" {
		if st := strOf(item["state"]); st == "settled" || st == "released" {
			return nil
		}
	}
	if actual == 0 {
		actual = intVal(item["credits"])
	}
	charged := intVal(item["credits"])
	direct := strOf(item["mode"]) == "charge"

	if direct {
		// 直接扣费：应扣多少 = settled 时的 actual，其余退回。
		keep := charged
		if state == "settled" {
			keep = actual
			if keep > charged {
				keep = charged
			}
		} else {
			keep = 0
		}
		refund := charged - keep
		ref := fmt.Sprintf("hold:%s:%d:%d:%s", strOf(hold["id"]), intVal(item["index"]), intVal(item["cycle"]), state)
		refunded := refund
		if refund > 0 {
			refunded = s.refundLots(tx, item, refund)
			// 本地扣费已在 charge:<holdID> 消息里同步到 Bonnie；这里按实际
			// 退回的本地积分写一条退分消息。退分 worker 会先确认原扣款已落账，
			// 再用独立的退分单号幂等调用 Bonnie，避免重复退分。
			if refunded > 0 {
				if err := s.EnqueueBonnieRefund(tx, strOf(hold["user_id"]),
					"charge:"+strOf(hold["id"]), "refund:"+ref, refunded); err != nil {
					return err
				}
			}
		}
		item["state"] = state
		item["actualCredits"] = keep
		kind := "refund"
		creditDelta := refunded
		if state == "settled" && refund == 0 {
			// 全额消耗：入队时已经记过 consume，这里不再重复记一条。
			kind = "consume"
			creditDelta = 0
		}
		if creditDelta != 0 || kind != "consume" {
			s.Record(tx, strOf(hold["user_id"]), kind, creditDelta, 0, ref, strOf(item["label"]))
		}
		s.Expire(tx, strOf(hold["user_id"]))
		return nil
	}

	left := actual
	allocs, _ := item["allocations"].([]any)
	for _, a := range allocs {
		am := a.(map[string]any)
		allocation := intVal(am["credits"])
		taken := 0
		if state == "settled" {
			taken = left
			if taken > allocation {
				taken = allocation
			}
			left -= taken
		}
		lotID := strOf(am["lot"])
		var lot map[string]any
		if state == "settled" && s.Events != nil && s.Events.Consumed != nil {
			lot = s.LotRow(tx, lotID)
			s.Events.Consumed(strOf(hold["user_id"]), lot, taken, intVal(lot["spent"]),
				fmt.Sprintf("hold:%s:%d:%d:%s", strOf(hold["id"]), intVal(item["index"]), intVal(item["cycle"]), lotID))
		}
		if state == "settled" {
			_, _ = tx.Exec("UPDATE billing_lots SET reserved=reserved-?,spent=spent+? WHERE id=?", allocation, taken, lotID)
		} else {
			// 释放 = 真退还。原版 store.mjs:88 这里写的是 revoked=revoked+?，
			// 而 available = credits-spent-reserved-revoked —— 换句话说「任务失败
			// 释放冻结」实际是把这笔积分**永久烧掉**：用户既没拿到结果，积分也不回来，
			// 批量任务里第 2、3 段还没开始跑就被作废。运营明确要求「任务失败不能扣积分」，
			// 所以这里只减 reserved，让积分回到可用余额（retry 也才能正当地重新冻结）。
			// revoked 只保留给「积分到期」和「退款撤回」两处语义。
			_, _ = tx.Exec("UPDATE billing_lots SET reserved=reserved-? WHERE id=?", allocation, lotID)
		}
	}
	item["state"] = state
	if state == "settled" {
		item["actualCredits"] = actual
	} else {
		item["actualCredits"] = 0
	}
	kind := "consume"
	if state != "settled" {
		kind = "release"
	}
	creditDelta := 0
	if state == "settled" {
		creditDelta = -actual
	}
	s.Record(tx, strOf(hold["user_id"]), kind, creditDelta, -intVal(item["credits"]),
		fmt.Sprintf("hold:%s:%d:%d:%s", strOf(hold["id"]), intVal(item["index"]), intVal(item["cycle"]), state), strOf(item["label"]))
	s.Expire(tx, strOf(hold["user_id"]))
	return nil
}

func (s *Store) LotRow(tx *sql.Tx, id string) map[string]any {
	row := tx.QueryRow("SELECT * FROM billing_lots WHERE id=?", id)
	// 已知列：id,user_id,order_id,credits,spent,reserved,revoked,expires_at
	var lotID, userID, orderID string
	var credits, spent, reserved, revoked int
	var expiresAt string
	if err := row.Scan(&lotID, &userID, &orderID, &credits, &spent, &reserved, &revoked, &expiresAt); err != nil {
		return map[string]any{}
	}
	return map[string]any{"id": lotID, "user_id": userID, "order_id": orderID, "credits": credits,
		"spent": spent, "reserved": reserved, "revoked": revoked, "expires_at": expiresAt}
}

func (s *Store) ReconcileJob(tx *sql.Tx, job map[string]any) error {
	hold := s.GetHoldLocked(tx, strOf(job["id"]))
	if hold == nil || strOf(hold["job_id"]) != strOf(job["id"]) {
		return nil
	}
	status := strOf(job["status"])
	completed := int(^uint(0) >> 1) // MaxInt
	if status != "completed" {
		input := dataOf(job["input"])
		if strOf(job["kind"]) == "batch" {
			completed = intVal(input["index"])
		} else if strOf(job["kind"]) == "outline" {
			plan, _ := input["outlinePlan"].(map[string]any)
			eps, _ := plan["episodes"].([]any)
			completed = (len(eps) + 3) / 4
		} else {
			completed = 0
		}
	}
	items := hold["data"].(map[string]any)["items"].([]any)
	for _, it := range items {
		im := it.(map[string]any)
		index := intVal(im["index"])
		if index < completed {
			if _, hasToken := im["tokenPricing"]; hasToken {
				usage := findUsage(job, index)
				tp := im["tokenPricing"].(map[string]any)
				pt := intVal(usage["prompt_tokens"])
				ct := intVal(usage["completion_tokens"])
				if usage == nil || pt < 0 || ct < 0 {
					im["state"] = "review"
					continue
				}
				cost := intVal(im["creditsPerCall"]) + (pt*intVal(tp["inputPerThousand"])+ct*intVal(tp["outputPerThousand"])+999)/1000
				if cost > intVal(im["credits"]) {
					im["state"] = "review"
					continue
				}
				im["usage"] = usage
				if err := s.FinishItem(tx, hold, im, "settled", cost); err != nil {
					return err
				}
			} else {
				if err := s.FinishItem(tx, hold, im, "settled", 0); err != nil {
					return err
				}
			}
		} else if status == "running" && index == completed && strOf(im["state"]) == "reserved" {
			im["state"] = "dispatched"
		} else if status == "failed" || status == "cancelled" {
			state := strOf(im["state"])
			if status == "failed" || strOf(job["kind"]) == provider.DirectorImageJob {
				// 失败一律全额退回。运营口径：「任务失败了就直接返回全部的积分」——
				// 不在这条路径上按 token 折算，否则用户看到的是「失败了还扣了一点」。
				// 已 settled/released 的条目 FinishItem 自己幂等跳过。
				if err := s.FinishItem(tx, hold, im, "released", 0); err != nil {
					return err
				}
				continue
			}
			// 取消：还没开始的全退；已经开始跑的按实际用量（token）结算，剩余退回。
			if state == "reserved" {
				if err := s.FinishItem(tx, hold, im, "released", 0); err != nil {
					return err
				}
				continue
			}
			if index == completed && (state == "dispatched" || state == "review") {
				usage := findUsage(job, index)
				if usage == nil {
					// 文字任务中途被取消时，模型已经把 token 烧掉了，用量记在
					// input.textFailure 里（finishReason=length/stop 才算有效）。
					usage = failedTextUsage(dataOf(job["input"]))
				}
				if cost := tokenCost(im, usage); cost >= 0 {
					im["usage"] = usage
					if err := s.FinishItem(tx, hold, im, "settled", cost); err != nil {
						return err
					}
					continue
				}
				// 拿不到用量：文字类退回（证明不了消耗），图像/视频类保留下单时的扣费
				// —— 服务商那边已经执行完，钱实际花出去了，无法按量折算。
				if _, hasToken := im["tokenPricing"]; hasToken {
					if err := s.FinishItem(tx, hold, im, "released", 0); err != nil {
						return err
					}
				} else {
					if err := s.FinishItem(tx, hold, im, "settled", 0); err != nil {
						return err
					}
				}
				continue
			}
			if state == "review" {
				if err := s.FinishItem(tx, hold, im, "released", 0); err != nil {
					return err
				}
			}
		}
	}
	s.WriteHold(tx, hold)
	return nil
}

func findUsage(job map[string]any, index int) map[string]any {
	input := dataOf(job["input"])
	lists := [][]any{}
	if r, ok := input["results"].([]any); ok {
		lists = append(lists, r)
	}
	if r, ok := input["storyboardUsage"].([]any); ok {
		lists = append(lists, r)
	}
	if r, ok := input["outlineUsage"].([]any); ok {
		lists = append(lists, r)
	}
	for _, list := range lists {
		if index < len(list) {
			if m, ok := list[index].(map[string]any); ok {
				if u, ok := m["usage"].(map[string]any); ok {
					return u
				}
			}
		}
	}
	return nil
}

func failedTextUsage(input map[string]any) map[string]any {
	f, _ := input["textFailure"].(map[string]any)
	if f == nil {
		return nil
	}
	fr, _ := f["finishReason"].(string)
	if fr != "length" && fr != "stop" {
		return nil
	}
	pt := intVal(f["promptTokens"])
	ct := intVal(f["completionTokens"])
	if pt < 0 || ct < 0 {
		return nil
	}
	return map[string]any{"prompt_tokens": pt, "completion_tokens": ct}
}

func tokenCost(item map[string]any, usage map[string]any) int {
	r, ok := item["tokenPricing"].(map[string]any)
	if !ok || r == nil || usage == nil {
		return -1
	}
	pt := intVal(usage["prompt_tokens"])
	ct := intVal(usage["completion_tokens"])
	if pt < 0 || ct < 0 {
		return -1
	}
	cost := intVal(item["creditsPerCall"]) + (pt*intVal(r["inputPerThousand"])+ct*intVal(r["outputPerThousand"])+999)/1000
	if cost > intVal(item["credits"]) {
		return -1
	}
	return cost
}

func (s *Store) ResolveHold(tx *sql.Tx, actor, jobID, action, note string) (map[string]any, error) {
	if action != "settle" && action != "release" {
		return nil, apperr.New("费用核对操作无效")
	}
	if _, err := text(note, "核对依据", 2000, true); err != nil {
		return nil, err
	}
	hold := s.GetHold(tx, jobID)
	if hold == nil {
		return nil, apperr.NotFound("冻结记录不存在")
	}
	var running int
	_ = tx.QueryRow("SELECT COUNT(*) FROM jobs WHERE id=? AND status IN ('queued','running')", strOf(hold["job_id"])).Scan(&running)
	if running > 0 {
		return nil, apperr.WithStatus(409, "请等待任务结束后再核对费用")
	}
	items := hold["data"].(map[string]any)["items"].([]any)
	for _, it := range items {
		im := it.(map[string]any)
		if strOf(im["state"]) == "review" {
			state := "released"
			if action == "settle" {
				state = "settled"
			}
			if err := s.FinishItem(tx, hold, im, state, 0); err != nil {
				return nil, err
			}
		}
	}
	s.WriteHold(tx, hold)
	s.Audit(tx, actor, "resolve_hold_"+action, strOf(hold["id"]), note)
	return hold, nil
}

// ---- 退款 ----

func (s *Store) Refund(tx *sql.Tx, refundID string, user ...string) (map[string]any, error) {
	return s.refund(tx, refundID, false, user...)
}

func (s *Store) refund(tx *sql.Tx, refundID string, lock bool, user ...string) (map[string]any, error) {
	query := "SELECT * FROM billing_refunds WHERE id=?"
	if lock {
		query += " FOR UPDATE"
	}
	row := tx.QueryRow(query, refundID)
	cols := []string{"id", "order_id", "user_id", "request_key", "status", "amount_fen", "credits", "data", "created_at", "updated_at"}
	m, err := scanRowCols(row, cols)
	if err != nil {
		return nil, apperr.NotFound("退款申请不存在")
	}
	if len(user) > 0 && user[0] != "" && strOf(m["user_id"]) != user[0] {
		return nil, apperr.NotFound("退款申请不存在")
	}
	m["data"] = dataOf(m["data"])
	return m, nil
}

func scanRowCols(row *sql.Row, cols []string) (map[string]any, error) {
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := row.Scan(ptrs...); err != nil {
		return nil, err
	}
	m := make(map[string]any, len(cols))
	for i, c := range cols {
		m[c] = normVal(vals[i])
	}
	return m, nil
}

func (s *Store) RequestRefund(tx *sql.Tx, user, orderID string, input map[string]any) (map[string]any, error) {
	if err := s.Personal(tx, user); err != nil {
		return nil, err
	}
	key := strOf(input["key"])
	if _, err := identifier(key, "退款请求标识"); err != nil {
		return nil, err
	}
	current, err := s.OrderLocked(tx, orderID, user)
	if err != nil {
		return nil, err
	}
	var oldID string
	if err := tx.QueryRow("SELECT id FROM billing_refunds WHERE user_id=? AND request_key=? FOR UPDATE", user, key).Scan(&oldID); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if oldID != "" {
		old, err := s.Refund(tx, oldID)
		if err != nil {
			return nil, err
		}
		if strOf(old["order_id"]) != orderID || intVal(old["amount_fen"]) != intVal(input["amountFen"]) {
			return nil, apperr.WithStatus(409, "请求标识已用于其他退款")
		}
		return old, nil
	}
	if strOf(current["provider_tx"]) == "" {
		return nil, apperr.WithStatus(409, "订单尚未支付")
	}
	if dataOf(current["data"])["bonnieCreditStatus"] == "pending" {
		return nil, apperr.Conflict("积分待到账，请在到账后发起退款")
	}
	maxAmount := intVal(current["total_fen"]) - intVal(current["refunded_fen"])
	amount, err := integer(intVal(input["amountFen"]), "退款金额（分）", 1, maxAmount)
	if err != nil {
		return nil, err
	}
	var active string
	if err := tx.QueryRow(`SELECT id FROM billing_refunds WHERE order_id=? AND status IN ('requested','approved','processing','review')
		LIMIT 1 FOR UPDATE`, orderID).Scan(&active); err == nil {
		return nil, apperr.WithStatus(409, "已有退款申请处理中")
	} else if err != sql.ErrNoRows {
		return nil, err
	}
	reason, err := text(strOf(input["reason"]), "退款原因", 1000, true)
	if err != nil {
		return nil, err
	}
	refundID := newID()
	if _, err := tx.Exec("INSERT INTO billing_refunds VALUES(?,?,?,?,?,?,?,?,?,?)",
		refundID, orderID, user, key, "requested", amount, 0, marshalData(map[string]any{"reason": reason}), stamp(), stamp()); err != nil {
		return nil, err
	}
	return s.Refund(tx, refundID)
}

func (s *Store) ApproveRefund(tx *sql.Tx, actor, refundID, note string) (map[string]any, error) {
	request, err := s.Refund(tx, refundID)
	if err != nil {
		return nil, err
	}
	current, err := s.OrderLocked(tx, strOf(request["order_id"]))
	if err != nil {
		return nil, err
	}
	request, err = s.refund(tx, refundID, true)
	if err != nil {
		return nil, err
	}
	if strOf(request["status"]) == "approved" || strOf(request["status"]) == "processing" {
		return request, nil
	}
	if strOf(request["status"]) != "requested" {
		return nil, apperr.WithStatus(409, "退款申请状态已变化")
	}
	recharge, err := s.BonnieRecharge(tx, strOf(current["id"]))
	if err != nil {
		return nil, err
	}
	cd := dataOf(current["data"])
	if recharge != nil && cd["bonnieCreditStatus"] != "credited" {
		return nil, apperr.Conflict("Bonnie 积分尚未到账，暂不能审核退款")
	}
	granted := intVal(cd["grantedCredits"])
	if granted == 0 {
		if product, ok := cd["product"].(map[string]any); ok {
			granted = intVal(product["credits"])
		}
	}
	totalFen := intVal(current["total_fen"])
	refundedFen := intVal(current["refunded_fen"])
	credits := (granted*(refundedFen+intVal(request["amount_fen"]))+totalFen-1)/totalFen - (granted*refundedFen+totalFen-1)/totalFen
	if recharge != nil && recharge.SharedWallet {
		credits = 0
	}
	lot := s.LotByOrder(tx, strOf(current["id"]))
	if credits > 0 {
		if lot == nil || intVal(lot["credits"])-intVal(lot["spent"])-intVal(lot["reserved"])-intVal(lot["revoked"]) < credits {
			return nil, apperr.WithStatus(409, "订单积分已使用、冻结或到期，请人工核对退款规则")
		}
		result, err := tx.Exec(`UPDATE billing_lots SET reserved=reserved+? WHERE id=? AND expires_at>?
			AND credits-spent-reserved-revoked>=?`, credits, strOf(lot["id"]), stamp(), credits)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, apperr.Conflict("订单积分已使用、冻结或到期")
		}
		walletUser := strOf(cd["walletUser"])
		if walletUser == "" {
			walletUser = strOf(request["user_id"])
		}
		s.Record(tx, walletUser, "refund_hold", 0, credits, "refund_hold:"+refundID, "退款审核通过，冻结对应积分")
	}
	rd := dataOf(request["data"])
	rd["lot"] = lotID(lot)
	rd["note"] = note
	if _, err := tx.Exec("UPDATE billing_refunds SET status='approved',credits=?,data=?,updated_at=? WHERE id=?",
		credits, marshalData(rd), stamp(), refundID); err != nil {
		return nil, err
	}
	s.Audit(tx, actor, "approve_refund", refundID, note)
	if recharge != nil {
		if err := s.QueueBonnieRechargeRefund(tx, request, *recharge); err != nil {
			return nil, err
		}
	}
	return s.Refund(tx, refundID)
}

func lotID(lot map[string]any) string {
	if lot == nil {
		return ""
	}
	return strOf(lot["id"])
}

func (s *Store) LotByOrder(tx *sql.Tx, orderID string) map[string]any {
	row := tx.QueryRow("SELECT * FROM billing_lots WHERE order_id=?", orderID)
	var id, userID, oid, expiresAt string
	var credits, spent, reserved, revoked int
	if err := row.Scan(&id, &userID, &oid, &credits, &spent, &reserved, &revoked, &expiresAt); err != nil {
		return nil
	}
	return map[string]any{"id": id, "user_id": userID, "order_id": oid, "credits": credits,
		"spent": spent, "reserved": reserved, "revoked": revoked, "expires_at": expiresAt}
}

func (s *Store) RefundState(tx *sql.Tx, refundID, state string, event map[string]any) (map[string]any, error) {
	if state != "processing" && state != "review" && state != "completed" && state != "failed" {
		return nil, apperr.New("退款状态无效")
	}
	request, err := s.Refund(tx, refundID)
	if err != nil {
		return nil, err
	}
	current, err := s.OrderLocked(tx, strOf(request["order_id"]))
	if err != nil {
		return nil, err
	}
	request, err = s.refund(tx, refundID, true)
	if err != nil {
		return nil, err
	}
	if strOf(request["status"]) == "completed" || (strOf(request["status"]) == "failed" && state == "failed") {
		return request, nil
	}
	st := strOf(request["status"])
	if st != "approved" && st != "processing" && st != "review" {
		return nil, apperr.WithStatus(409, "退款尚未批准")
	}
	cd := dataOf(current["data"])
	rd := dataOf(request["data"])
	walletUser := strOf(cd["walletUser"])
	if walletUser == "" {
		walletUser = strOf(request["user_id"])
	}
	if state == "completed" {
		if intVal(event["amountFen"]) != intVal(request["amount_fen"]) ||
			strOf(event["orderId"]) != strOf(request["order_id"]) ||
			strOf(event["currency"]) != "CNY" {
			return nil, apperr.WithStatus(409, "退款结果金额不一致")
		}
		credits := intVal(request["credits"])
		if credits > 0 {
			lot := strOf(rd["lot"])
			if _, err := tx.Exec("UPDATE billing_lots SET reserved=reserved-?,revoked=revoked+? WHERE id=?", credits, credits, lot); err != nil {
				return nil, err
			}
			s.Record(tx, walletUser, "refund", -credits, -credits, "refund:"+refundID, "已原路退款")
		}
		refunded := intVal(current["refunded_fen"]) + intVal(request["amount_fen"])
		if refunded > intVal(current["total_fen"]) {
			return nil, apperr.WithStatus(409, "退款总额超过订单金额")
		}
		orderStatus := "partially_refunded"
		if refunded == intVal(current["total_fen"]) {
			orderStatus = "refunded"
		}
		if _, err := tx.Exec("UPDATE billing_orders SET refunded_fen=?,status=? WHERE id=?", refunded, orderStatus, strOf(current["id"])); err != nil {
			return nil, err
		}
		if membership := s.MembershipByOrder(tx, strOf(current["id"])); membership != nil {
			starts, _ := time.Parse("2006-01-02T15:04:05.000Z", strOf(membership["starts_at"]))
			orig, _ := time.Parse("2006-01-02T15:04:05.000Z", strOf(membership["original_end"]))
			length := orig.Sub(starts)
			newEnd := orig.Add(-time.Duration(float64(length) * float64(refunded) / float64(intVal(current["total_fen"]))))
			_, _ = tx.Exec("UPDATE billing_memberships SET ends_at=? WHERE order_id=?", newEnd.UTC().Format("2006-01-02T15:04:05.000Z"), strOf(current["id"]))
		}
		if s.Events != nil && s.Events.Refunded != nil {
			s.Events.Refunded(mustOrder(tx, s, strOf(current["id"])))
		}
		if cd["bonnieCreditStatus"] == "credited" {
			channelRefundID := strOf(event["channelRefundId"])
			if channelRefundID == "" {
				return nil, apperr.Conflict("渠道结果缺少退款流水号")
			}
			rd["channelRefundId"] = channelRefundID
			rd["confirmedAt"] = time.Now().UnixMilli()
		}
	} else if state == "failed" {
		if st == "approved" && event["bonnieReservationRejected"] == true {
			rd["bonnieReservationRejected"] = true
			rd["note"] = "Bonnie 原单积分不足，未发起渠道退款"
		}
		credits := intVal(request["credits"])
		if credits > 0 {
			lot := strOf(rd["lot"])
			if _, err := tx.Exec("UPDATE billing_lots SET reserved=reserved-? WHERE id=?", credits, lot); err != nil {
				return nil, err
			}
			s.Record(tx, walletUser, "refund_release", 0, -credits, "refund_release:"+refundID, "退款未成功，解冻积分")
			s.Expire(tx, walletUser)
		}
	}
	if _, err := tx.Exec("UPDATE billing_refunds SET status=?,data=?,updated_at=? WHERE id=?", state, marshalData(rd), stamp(), refundID); err != nil {
		return nil, err
	}
	return s.Refund(tx, refundID)
}

func (s *Store) MembershipByOrder(tx *sql.Tx, orderID string) map[string]any {
	row := tx.QueryRow("SELECT * FROM billing_memberships WHERE order_id=?", orderID)
	var oid, userID, name, starts, ends, orig string
	if err := row.Scan(&oid, &userID, &name, &starts, &ends, &orig); err != nil {
		return nil
	}
	return map[string]any{"order_id": oid, "user_id": userID, "name": name, "starts_at": starts, "ends_at": ends, "original_end": orig}
}

func (s *Store) RejectRefund(tx *sql.Tx, actor, refundID, note string) (map[string]any, error) {
	request, err := s.Refund(tx, refundID)
	if err != nil {
		return nil, err
	}
	if strOf(request["status"]) != "requested" {
		return nil, apperr.WithStatus(409, "仅待审核申请可以拒绝")
	}
	rd := dataOf(request["data"])
	rd["note"] = note
	result, err := tx.Exec("UPDATE billing_refunds SET status='rejected',data=?,updated_at=? WHERE id=? AND status='requested'",
		marshalData(rd), stamp(), refundID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, apperr.Conflict("退款申请状态已变化")
	}
	s.Audit(tx, actor, "reject_refund", refundID, note)
	return s.Refund(tx, refundID)
}

// ---- 查询 ----

type OrderCounts struct {
	Total   int `json:"total"`
	Pending int `json:"pending"`
	Paid    int `json:"paid"`
}

func (s *Store) OrderCounts(tx *sql.Tx, user string) (OrderCounts, error) {
	var counts OrderCounts
	err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(status IN ('pending','creating')),0), COALESCE(SUM(status='paid'),0)
		FROM billing_orders WHERE user_id=?`, user).Scan(&counts.Total, &counts.Pending, &counts.Paid)
	return counts, err
}

func (s *Store) Orders(tx *sql.Tx, user, cursor, status string, limit int) ([]map[string]any, string, error) {
	query := "SELECT * FROM billing_orders WHERE user_id=?"
	args := []any{user}
	if cursor != "" {
		var created string
		if err := tx.QueryRow("SELECT created_at FROM billing_orders WHERE user_id=? AND id=?", user, cursor).Scan(&created); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, "", apperr.New("订单分页已失效，请刷新")
			}
			return nil, "", err
		}
		query += " AND (created_at < ? OR (created_at = ? AND id < ?))"
		args = append(args, created, created, cursor)
	}
	switch status {
	case "pending":
		query += " AND status IN ('pending','creating')"
	case "paid":
		query += " AND status='paid'"
	case "other":
		query += " AND status NOT IN ('pending','creating','paid')"
	}
	args = append(args, limit+1)
	rows, err := tx.Query(query+" ORDER BY created_at DESC,id DESC LIMIT ?", args...)
	if err != nil {
		return nil, "", err
	}
	out, err := scanAll(rows)
	if err != nil {
		return nil, "", err
	}
	if out == nil {
		out = []map[string]any{}
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = strOf(out[limit-1]["id"])
	}
	for i := range out {
		out[i]["data"] = dataOf(out[i]["data"])
	}
	return out, next, nil
}

func (s *Store) Refunds(tx *sql.Tx, user string) []map[string]any {
	rows, _ := tx.Query("SELECT * FROM billing_refunds WHERE user_id=? ORDER BY created_at DESC LIMIT 100", user)
	out, _ := scanAll(rows)
	for i := range out {
		out[i]["data"] = dataOf(out[i]["data"])
	}
	return out
}

func (s *Store) Ledger(tx *sql.Tx, user string) []map[string]any {
	rows, _ := tx.Query("SELECT * FROM billing_ledger WHERE user_id=? ORDER BY created_at DESC,id DESC LIMIT 200", user)
	out, _ := scanAll(rows)
	return out
}

func (s *Store) Holds(tx *sql.Tx, user string) []map[string]any {
	rows, _ := tx.Query("SELECT * FROM billing_holds WHERE user_id=? ORDER BY created_at DESC LIMIT 100", user)
	out, _ := scanAll(rows)
	for i := range out {
		out[i]["data"] = dataOf(out[i]["data"])
	}
	return out
}

func (s *Store) AdminOverview(tx *sql.Tx) map[string]any {
	orders, _ := scanAll(txQuery(tx, "SELECT * FROM billing_orders ORDER BY created_at DESC LIMIT 200"))
	for i := range orders {
		orders[i]["data"] = dataOf(orders[i]["data"])
	}
	refunds, _ := scanAll(txQuery(tx, "SELECT * FROM billing_refunds ORDER BY created_at DESC LIMIT 100"))
	for i := range refunds {
		refunds[i]["data"] = dataOf(refunds[i]["data"])
	}
	holds, _ := scanAll(txQuery(tx, "SELECT * FROM billing_holds ORDER BY updated_at DESC LIMIT 100"))
	for i := range holds {
		holds[i]["data"] = dataOf(holds[i]["data"])
	}
	audit, _ := scanAll(txQuery(tx, "SELECT * FROM billing_admin_audit ORDER BY created_at DESC LIMIT 100"))
	return map[string]any{"orders": orders, "refunds": refunds, "holds": holds, "audit": audit}
}

// ApplyRefundResult 对齐 service.mjs applyRefund：退款回调结果校验并落库。
func (s *Store) ApplyRefundResult(tx *sql.Tx, refundID, state string, event map[string]any) error {
	request, err := s.Refund(tx, refundID)
	if err != nil {
		return err
	}
	order, err := s.Order(tx, strOf(request["order_id"]))
	if err != nil {
		return err
	}
	if strOf(event["orderId"]) != strOf(order["id"]) || strOf(event["currency"]) != "CNY" ||
		intVal(event["amountFen"]) != intVal(request["amount_fen"]) {
		return apperr.WithStatus(409, "退款结果与订单不一致")
	}
	_, err = s.RefundState(tx, refundID, state, event)
	return err
}
