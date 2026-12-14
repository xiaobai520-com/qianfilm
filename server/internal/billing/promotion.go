package billing

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"time"

	"qianfilm/internal/apperr"
)

const scale = 10000

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func chinaDay() int { return time.Now().Add(8 * time.Hour).UTC().Day() }

// ---- 推广分销（对齐 promotion.mjs createPromotion） ----

func (s *Store) PromoProfile(tx *sql.Tx, user string) map[string]any {
	_ = s.Personal(tx, user)
	var code, inviter, boundAt, payout string
	err := tx.QueryRow("SELECT code,COALESCE(inviter,''),COALESCE(bound_at,''),payout FROM promotion_profiles WHERE user_id=?", user).
		Scan(&code, &inviter, &boundAt, &payout)
	if err == nil {
		return map[string]any{"user_id": user, "code": code, "inviter": inviter, "bound_at": boundAt, "payout": payout}
	}
	code = upperHex(randHex(8))
	_, _ = tx.Exec("INSERT INTO promotion_profiles(user_id,code) VALUES(?,?)", user, code)
	return map[string]any{"user_id": user, "code": code, "inviter": "", "bound_at": "", "payout": "{}"}
}

func upperHex(s string) string {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'f' {
			c -= 32
		}
		out[i] = c
	}
	return string(out)
}

func (s *Store) PromoBind(tx *sql.Tx, user, code string) (map[string]any, error) {
	p := s.PromoProfile(tx, user)
	if strOf(p["inviter"]) != "" {
		return nil, apperr.WithStatus(409, "邀请人已绑定，不能重复修改")
	}
	code = upperHex(code)
	if len([]rune(code)) > 32 {
		return nil, apperr.New("邀请码无效")
	}
	var parent string
	err := tx.QueryRow("SELECT p.user_id FROM promotion_profiles p JOIN users u ON p.user_id=u.id WHERE p.code=? AND u.disabled=0", code).Scan(&parent)
	if err != nil || parent == "" || parent == user {
		return nil, apperr.New("邀请码无效或不能邀请自己")
	}
	var paid int
	_ = tx.QueryRow("SELECT COUNT(*) FROM billing_orders WHERE user_id=? AND provider_tx IS NOT NULL", user).Scan(&paid)
	if paid > 0 {
		return nil, apperr.WithStatus(409, "首次付款后不能补填邀请人")
	}
	// 循环邀请检测
	cursor := parent
	seen := map[string]bool{user: true}
	for cursor != "" {
		if seen[cursor] {
			return nil, apperr.WithStatus(409, "不能形成循环邀请关系")
		}
		seen[cursor] = true
		var inv string
		_ = tx.QueryRow("SELECT COALESCE(inviter,'') FROM promotion_profiles WHERE user_id=?", cursor).Scan(&inv)
		cursor = inv
	}
	if _, err := tx.Exec("UPDATE promotion_profiles SET inviter=?,bound_at=? WHERE user_id=?", parent, stamp(), user); err != nil {
		return nil, err
	}
	s.Audit(tx, user, "bind_inviter", parent, "")
	return map[string]any{"bound": true}, nil
}

func (s *Store) PromoQualified(tx *sql.Tx, user string) int {
	var n int
	_ = tx.QueryRow(`SELECT COUNT(DISTINCT p.user_id) FROM promotion_profiles p
		JOIN promotion_partners m ON m.user_id=p.user_id
		JOIN billing_orders o ON o.id=m.order_id
		WHERE p.inviter=? AND o.refunded_fen=0 AND m.ends_at>?`, user, stamp()).Scan(&n)
	return n
}

func (s *Store) PromoPartner(tx *sql.Tx, user string) map[string]any {
	now := stamp()
	var tier int
	var endsAt string
	_ = tx.QueryRow("SELECT tier,ends_at FROM promotion_partners WHERE user_id=? AND starts_at<=? AND ends_at>? ORDER BY tier DESC,ends_at DESC LIMIT 1", user, now, now).Scan(&tier, &endsAt)
	var upTier, upEnds string
	_ = tx.QueryRow("SELECT starts_at,ends_at FROM promotion_upgrades WHERE user_id=? AND ends_at>?", user, now).Scan(&upTier, &upEnds)
	if upEnds != "" && s.PromoQualified(tx, user) >= intVal(s.Policy(tx)["freeSuperThreshold"]) {
		tier = 2
		endsAt = upEnds
	}
	if tier == 0 {
		endsAt = ""
	}
	return map[string]any{"tier": tier, "endsAt": endsAt}
}

func (s *Store) PromoAdd(tx *sql.Tx, user, source, order, kind, unit string, amount int, ready, reference string) {
	if amount <= 0 {
		return
	}
	_, _ = tx.Exec("INSERT IGNORE INTO promotion_rewards VALUES(?,?,?,?,?,?,0,?,?,?)",
		reference, user, source, order, unit, amount, ready, kind, stamp())
}

// promoPaid 订单支付后的返佣（对齐 paid()）。
func (s *Store) PromoPaid(tx *sql.Tx, order map[string]any) {
	rules := s.Policy(tx)
	if rules["enabled"] != true {
		return
	}
	od := dataOf(order["data"])
	product, _ := od["product"].(map[string]any)
	userID := strOf(order["user_id"])
	// 合伙人
	if intVal(product["partnerTier"]) > 0 {
		pt := intVal(product["partnerTier"])
		start := stamp()
		end := time.Now().Add(time.Duration(intVal(product["partnerDays"])) * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
		_, _ = tx.Exec("INSERT IGNORE INTO promotion_partners VALUES(?,?,?,?,?,?)", strOf(order["id"]), userID, pt, start, end, end)
	}
	inviter := ""
	_ = tx.QueryRow("SELECT COALESCE(inviter,'') FROM promotion_profiles WHERE user_id=?", userID).Scan(&inviter)
	if inviter == "" {
		return
	}
	level := intVal(s.PromoPartner(tx, inviter)["tier"])
	ready := time.Now().Add(time.Duration(intVal(rules["observationDays"])) * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	fixed := intVal(rules["referralFixedCredits"])
	if level == 2 {
		fixed = intVal(rules["superReferralFixedCredits"])
	}
	s.PromoAdd(tx, inviter, userID, strOf(order["id"]), "paid_order", "points", fixed*scale, ready, strOf(order["id"])+":fixed")
	if level > 0 {
		direct := intVal(order["total_fen"]) * intVal(rules["directCashPercent"]) / 100 * scale
		s.PromoAdd(tx, inviter, userID, strOf(order["id"]), "direct", "cash", direct, ready, strOf(order["id"])+":direct")
		if intVal(product["partnerTier"]) > 0 {
			pt := intVal(product["partnerTier"])
			bonus := intVal(rules["partnerBonusFen"])
			if level == 2 {
				if pt == 2 {
					bonus = intVal(rules["superSuperBonusFen"])
				} else {
					bonus = intVal(rules["superPartnerBonusFen"])
				}
			} else if pt == 2 {
				bonus = intVal(rules["partnerSuperBonusFen"])
			}
			s.PromoAdd(tx, inviter, userID, strOf(order["id"]), "partner_bonus", "cash", bonus*scale, ready, strOf(order["id"])+":partner")
		}
	}
	var second string
	_ = tx.QueryRow("SELECT COALESCE(inviter,'') FROM promotion_profiles WHERE user_id=?", inviter).Scan(&second)
	if second != "" && intVal(s.PromoPartner(tx, second)["tier"]) == 2 {
		indirect := intVal(order["total_fen"]) * intVal(rules["indirectCashPercent"]) / 100 * scale
		s.PromoAdd(tx, second, userID, strOf(order["id"]), "indirect", "cash", indirect, ready, strOf(order["id"])+":indirect")
	}
}

// promoConsumed 积分消费后的返佣（对齐 consumed()）。
func (s *Store) PromoConsumed(tx *sql.Tx, user string, lot map[string]any, amount, spentBefore int, reference string) {
	rules := s.Policy(tx)
	if rules["enabled"] != true {
		return
	}
	var inviter string
	_ = tx.QueryRow("SELECT COALESCE(inviter,'') FROM promotion_profiles WHERE user_id=?", user).Scan(&inviter)
	if inviter == "" {
		return
	}
	orderID := strOf(lot["order_id"])
	var data string
	if err := tx.QueryRow("SELECT data FROM billing_orders WHERE id=?", orderID).Scan(&data); err != nil {
		return
	}
	od := parseData(data)
	paidCredits := intVal(od["paidCredits"])
	if paidCredits == 0 {
		if product, ok := od["product"].(map[string]any); ok {
			paidCredits = intVal(product["credits"])
		}
	}
	qualified := amount
	if limit := paidCredits - spentBefore; limit < qualified {
		qualified = limit
	}
	if qualified <= 0 {
		return
	}
	rate := intVal(rules["referralUsagePercent"])
	if intVal(s.PromoPartner(tx, inviter)["tier"]) == 2 {
		rate = intVal(rules["superReferralUsagePercent"])
	}
	nowChina := time.Now().Add(8 * time.Hour).UTC()
	ready := time.Date(nowChina.Year(), nowChina.Month()+1, intVal(rules["withdrawalDay"]), 0, 0, 0, 0, time.UTC).Add(-8 * time.Hour).Format("2006-01-02T15:04:05.000Z")
	s.PromoAdd(tx, inviter, user, orderID, "usage", "points", qualified*rate*100, ready, reference+":usage")
}

// promoRefunded 退款扣回返佣（对齐 refunded()）。
func (s *Store) PromoRefunded(tx *sql.Tx, order map[string]any) {
	totalFen := intVal(order["total_fen"])
	if totalFen == 0 {
		return
	}
	refundedFen := intVal(order["refunded_fen"])
	rows, _ := tx.Query("SELECT reference,amount FROM promotion_rewards WHERE order_id=?", strOf(order["id"]))
	type rw struct {
		ref    string
		amount int
	}
	var rewards []rw
	for rows.Next() {
		var r rw
		if rows.Scan(&r.ref, &r.amount) == nil {
			rewards = append(rewards, r)
		}
	}
	rows.Close()
	for _, r := range rewards {
		revoked := int(math.Ceil(float64(r.amount) * float64(refundedFen) / float64(totalFen)))
		_, _ = tx.Exec("UPDATE promotion_rewards SET revoked=? WHERE reference=?", revoked, r.ref)
	}
	var starts, ends, orig string
	if err := tx.QueryRow("SELECT starts_at,ends_at,original_end FROM promotion_partners WHERE order_id=?", strOf(order["id"])).Scan(&starts, &ends, &orig); err == nil {
		st, _ := time.Parse("2006-01-02T15:04:05.000Z", starts)
		oe, _ := time.Parse("2006-01-02T15:04:05.000Z", orig)
		length := oe.Sub(st)
		newEnd := oe.Add(-time.Duration(float64(length) * float64(refundedFen) / float64(totalFen)))
		_, _ = tx.Exec("UPDATE promotion_partners SET ends_at=? WHERE order_id=?", newEnd.UTC().Format("2006-01-02T15:04:05.000Z"), strOf(order["id"]))
	}
}

func (s *Store) PromoBalance(tx *sql.Tx, user, unit string) map[string]any {
	now := stamp()
	var total, ready int
	_ = tx.QueryRow(`SELECT COALESCE(SUM(amount-revoked),0),COALESCE(SUM(CASE WHEN ready_at<=? THEN amount-revoked ELSE 0 END),0)
		FROM promotion_rewards WHERE user_id=? AND unit=?`, now, user, unit).Scan(&total, &ready)
	var claimed int
	_ = tx.QueryRow("SELECT COALESCE(SUM(amount),0) FROM promotion_claims WHERE user_id=? AND unit=? AND status IN ('requested','approved','paid')", user, unit).Scan(&claimed)
	return map[string]any{
		"total": total / scale, "pending": (total - ready) / scale,
		"available": ready/scale - claimed, "claimed": claimed,
	}
}

func (s *Store) PromoPayout(tx *sql.Tx, user string, input map[string]any) (map[string]any, error) {
	method := strOf(input["method"])
	if method != "alipay" && method != "wechat" && method != "bank" {
		return nil, apperr.New("请选择收款方式")
	}
	name, err := text(strOf(input["name"]), "收款姓名", 80, true)
	if err != nil {
		return nil, err
	}
	account, err := text(strOf(input["account"]), "收款账号", 160, true)
	if err != nil {
		return nil, err
	}
	bank, err := text(strOf(input["bank"]), "开户银行", 160, false)
	if err != nil {
		return nil, err
	}
	s.PromoProfile(tx, user)
	data := marshalData(map[string]any{"method": method, "name": name, "account": account, "bank": bank})
	if _, err := tx.Exec("UPDATE promotion_profiles SET payout=? WHERE user_id=?", data, user); err != nil {
		return nil, err
	}
	s.Audit(tx, user, "promotion_payout_account", user, "")
	return map[string]any{"saved": true}, nil
}

func (s *Store) PromoClaim(tx *sql.Tx, user string, input map[string]any) (map[string]any, error) {
	s.PromoProfile(tx, user)
	key := strOf(input["key"])
	var oldID string
	_ = tx.QueryRow("SELECT id FROM promotion_claims WHERE user_id=? AND request_key=?", user, key).Scan(&oldID)
	if oldID != "" {
		return s.PromoClaimRow(tx, oldID), nil
	}
	if chinaDay() != intVal(s.Policy(tx)["withdrawalDay"]) {
		return nil, apperr.WithStatus(409, fmt.Sprintf("每月 %d 日可领取或申请提现，未领取收益自动保留", intVal(s.Policy(tx)["withdrawalDay"])))
	}
	unit := strOf(input["unit"])
	if unit != "cash" && unit != "points" {
		return nil, apperr.New("收益类型无效")
	}
	available := intVal(s.PromoBalance(tx, user, unit)["available"])
	amount, err := integer(intVal(input["amount"]), "领取数量", 1, maxInt(1, available))
	if err != nil {
		return nil, err
	}
	if amount > available {
		return nil, apperr.WithStatus(409, "可领取收益不足")
	}
	profile := s.PromoProfile(tx, user)
	payout := dataOf(profile["payout"])
	if unit == "cash" && strOf(payout["account"]) == "" {
		return nil, apperr.WithStatus(409, "请先填写收款账户")
	}
	id := newID()
	status := "requested"
	if unit == "points" {
		status = "paid"
	}
	data := "{}"
	if unit == "cash" {
		data = marshalData(map[string]any{"account": payout})
	}
	if _, err := tx.Exec("INSERT INTO promotion_claims VALUES(?,?,?,?,?,?,?,?,?)", id, user, key, unit, amount, status, data, stamp(), stamp()); err != nil {
		return nil, err
	}
	if unit == "points" {
		if _, err := s.Grant(tx, user, "promotion:"+id, amount, "", "promotion", "推广积分领取"); err != nil {
			return nil, err
		}
	}
	s.Audit(tx, user, "promotion_claim", id, "")
	return s.PromoClaimRow(tx, id), nil
}

func (s *Store) PromoClaimRow(tx *sql.Tx, id string) map[string]any {
	row := tx.QueryRow("SELECT id,user_id,request_key,unit,amount,status,data,created_at,updated_at FROM promotion_claims WHERE id=?", id)
	m, err := scanRowCols(row, []string{"id", "user_id", "request_key", "unit", "amount", "status", "data", "created_at", "updated_at"})
	if err != nil {
		return nil
	}
	m["data"] = dataOf(m["data"])
	return m
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (s *Store) PromoReview(tx *sql.Tx, actor, id string, input map[string]any) (map[string]any, error) {
	row := s.PromoClaimRow(tx, id)
	if row == nil || strOf(row["unit"]) != "cash" {
		return nil, apperr.NotFound("提现申请不存在")
	}
	action := strOf(input["action"])
	allowed := map[string][]string{"approve": {"requested"}, "reject": {"requested", "approved"}, "paid": {"approved"}}
	if !contains(allowed[action], strOf(row["status"])) {
		return nil, apperr.WithStatus(409, "提现状态已变化，请刷新")
	}
	note, err := text(strOf(input["note"]), "审核或付款凭据说明", 2000, true)
	if err != nil {
		return nil, err
	}
	if action != "reject" && intVal(s.PromoBalance(tx, strOf(row["user_id"]), "cash")["available"]) < 0 {
		return nil, apperr.WithStatus(409, "收益因退款被扣回，请驳回后重新申请可用金额")
	}
	status := map[string]string{"approve": "approved", "reject": "rejected", "paid": "paid"}[action]
	rd := dataOf(row["data"])
	rd["note"] = note
	rd["actor"] = actor
	if _, err := tx.Exec("UPDATE promotion_claims SET status=?,data=?,updated_at=? WHERE id=?", status, marshalData(rd), stamp(), id); err != nil {
		return nil, err
	}
	s.Audit(tx, actor, "promotion_"+action, id, note)
	return map[string]any{"status": status}, nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func (s *Store) PromoUpgrade(tx *sql.Tx, user string) (map[string]any, error) {
	s.PromoProfile(tx, user)
	if intVal(s.PromoPartner(tx, user)["tier"]) == 2 {
		return nil, apperr.WithStatus(409, "已拥有超级合伙人权益")
	}
	if s.PromoQualified(tx, user) < intVal(s.Policy(tx)["freeSuperThreshold"]) {
		return nil, apperr.WithStatus(409, "有效直接邀请合伙人数不足")
	}
	start := stamp()
	end := time.Now().Add(365 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := tx.Exec("INSERT INTO promotion_upgrades VALUES(?,?,?) ON DUPLICATE KEY UPDATE starts_at=VALUES(starts_at),ends_at=VALUES(ends_at)", user, start, end); err != nil {
		return nil, err
	}
	s.Audit(tx, user, "promotion_free_upgrade", user, "")
	return s.PromoPartner(tx, user), nil
}

func (s *Store) PromoEnquire(tx *sql.Tx, user string, input map[string]any) (map[string]any, error) {
	s.PromoProfile(tx, user)
	var pending int
	_ = tx.QueryRow("SELECT COUNT(*) FROM promotion_enquiries WHERE user_id=? AND status='new'", user).Scan(&pending)
	if pending > 0 {
		return nil, apperr.WithStatus(409, "已有需求待处理，请等待管理员回复")
	}
	brand, err := text(strOf(input["brand"]), "品牌或公司", 100, true)
	if err != nil {
		return nil, err
	}
	contact, err := text(strOf(input["contact"]), "联系渠道", 160, true)
	if err != nil {
		return nil, err
	}
	request, err := text(strOf(input["request"]), "定制需求", 3000, true)
	if err != nil {
		return nil, err
	}
	id := newID()
	data := marshalData(map[string]any{"brand": brand, "contact": contact, "request": request})
	if _, err := tx.Exec("INSERT INTO promotion_enquiries VALUES(?,?,?,?,?,?)", id, user, data, "new", stamp(), stamp()); err != nil {
		return nil, err
	}
	return map[string]any{"id": id}, nil
}

func (s *Store) PromoEnquiryReview(tx *sql.Tx, actor, id string, input map[string]any) (map[string]any, error) {
	var data, status string
	if err := tx.QueryRow("SELECT data,status FROM promotion_enquiries WHERE id=?", id).Scan(&data, &status); err != nil {
		return nil, apperr.NotFound("定制需求不存在")
	}
	newStatus := strOf(input["status"])
	if newStatus != "contacted" && newStatus != "completed" && newStatus != "closed" {
		return nil, apperr.New("状态无效")
	}
	reply, err := text(strOf(input["reply"]), "处理说明", 2000, true)
	if err != nil {
		return nil, err
	}
	rd := parseData(data)
	rd["reply"] = reply
	if _, err := tx.Exec("UPDATE promotion_enquiries SET status=?,data=?,updated_at=? WHERE id=?", newStatus, marshalData(rd), stamp(), id); err != nil {
		return nil, err
	}
	s.Audit(tx, actor, "promotion_enquiry", id, "")
	return map[string]any{"updated": true}, nil
}

func maskAccount(a string) string {
	if a == "" {
		return ""
	}
	if len([]rune(a)) <= 4 {
		return "****"
	}
	return "****" + string([]rune(a)[len([]rune(a))-4:])
}

func (s *Store) PromoSummary(tx *sql.Tx, user string, page int) map[string]any {
	p := s.PromoProfile(tx, user)
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * 20
	rules := s.Policy(tx)
	offers := []map[string]any{}
	for _, x := range s.Products(tx, false) {
		if strOf(x["data"].(map[string]any)["kind"]) == "partner" {
			offers = append(offers, x)
		}
	}
	payout := dataOf(p["payout"])
	if strOf(payout["account"]) != "" {
		payout["account"] = maskAccount(strOf(payout["account"]))
	}
	var totalInvited, totalPaid int
	_ = tx.QueryRow("SELECT COUNT(*) FROM promotion_profiles WHERE inviter=?", user).Scan(&totalInvited)
	_ = tx.QueryRow(`SELECT COUNT(DISTINCT p.user_id) FROM promotion_profiles p JOIN billing_orders o ON p.user_id=o.user_id
		WHERE p.inviter=? AND o.provider_tx IS NOT NULL AND o.total_fen>o.refunded_fen`, user).Scan(&totalPaid)
	invites, _ := scanAll(txQuery(tx, `SELECT u.display_name name,p.bound_at,EXISTS(SELECT 1 FROM billing_orders o WHERE o.user_id=u.id AND o.provider_tx IS NOT NULL AND o.total_fen>o.refunded_fen) paid
		FROM promotion_profiles p JOIN users u ON u.id=p.user_id WHERE p.inviter=? ORDER BY p.bound_at DESC LIMIT 20 OFFSET ?`, user, offset))
	rewards, _ := scanAll(txQuery(tx, "SELECT reference,unit,amount,revoked,ready_at,kind,created_at FROM promotion_rewards WHERE user_id=? ORDER BY created_at DESC,reference DESC LIMIT 20 OFFSET ?", user, offset))
	var totalRewards int
	_ = tx.QueryRow("SELECT COUNT(*) FROM promotion_rewards WHERE user_id=?", user).Scan(&totalRewards)
	claims, _ := scanAll(txQuery(tx, "SELECT * FROM promotion_claims WHERE user_id=? ORDER BY created_at DESC LIMIT 100", user))
	for i := range claims {
		cd := dataOf(claims[i]["data"])
		cd["account"] = maskAccount(strOf(cd["account"]))
		claims[i]["data"] = cd
	}
	enquiries, _ := scanAll(txQuery(tx, "SELECT * FROM promotion_enquiries WHERE user_id=? ORDER BY created_at DESC LIMIT 20", user))
	for i := range enquiries {
		enquiries[i]["data"] = dataOf(enquiries[i]["data"])
	}
	return map[string]any{
		"offers": offers, "code": strOf(p["code"]), "bound": strOf(p["inviter"]) != "",
		"partner": s.PromoPartner(tx, user), "qualified": s.PromoQualified(tx, user),
		"policy": rules, "canClaim": chinaDay() == intVal(rules["withdrawalDay"]),
		"payout": payout, "cash": s.PromoBalance(tx, user, "cash"), "points": s.PromoBalance(tx, user, "points"),
		"page": page, "totalInvited": totalInvited, "totalPaid": totalPaid,
		"invites": invites, "rewards": rewards, "totalRewards": totalRewards,
		"claims": claims, "enquiries": enquiries,
	}
}

func (s *Store) PromoAdmin(tx *sql.Tx) map[string]any {
	claims, _ := scanAll(txQuery(tx, `SELECT c.*,u.username FROM promotion_claims c JOIN users u ON u.id=c.user_id WHERE c.unit='cash' ORDER BY c.created_at DESC LIMIT 200`))
	for i := range claims {
		claims[i]["data"] = dataOf(claims[i]["data"])
	}
	enquiries, _ := scanAll(txQuery(tx, `SELECT e.*,u.username FROM promotion_enquiries e JOIN users u ON u.id=e.user_id ORDER BY e.created_at DESC LIMIT 200`))
	for i := range enquiries {
		enquiries[i]["data"] = dataOf(enquiries[i]["data"])
	}
	return map[string]any{
		"claims": claims, "enquiries": enquiries,
		"policy": s.Policy(tx), "policyRevision": s.PolicyRevision(tx),
	}
}

// promoSetPolicy 对齐 setPolicy()：只更新推广相关运营规则字段。
func (s *Store) PromoSetPolicy(tx *sql.Tx, actor string, input map[string]any) (map[string]any, error) {
	revision := intVal(input["revision"])
	if revision != s.PolicyRevision(tx) {
		return nil, apperr.WithStatus(409, "运营规则已更新，请刷新后重试")
	}
	next := s.Policy(tx)
	// 会员每日积分功能已下线，顺手清掉历史策略里的旧字段。
	delete(next, "dailyMemberCredits")
	fields := map[string]int{
		"firstPurchaseBonusPercent": 100, "firstPurchaseHours": 720, "referralFixedCredits": 10000,
		"superReferralFixedCredits": 10000, "referralUsagePercent": 100, "superReferralUsagePercent": 100,
		"directCashPercent": 100, "indirectCashPercent": 100, "partnerBonusFen": 100000,
		"partnerSuperBonusFen": 100000, "superPartnerBonusFen": 100000, "superSuperBonusFen": 100000,
		"observationDays": 365, "withdrawalDay": 28, "freeSuperThreshold": 10000}
	for key, max := range fields {
		min := 0
		if key == "withdrawalDay" || key == "freeSuperThreshold" {
			min = 1
		}
		v, err := integer(intVal(input[key]), key, min, max)
		if err != nil {
			return nil, err
		}
		next[key] = v
	}
	if intVal(next["directCashPercent"])+intVal(next["indirectCashPercent"]) > 100 {
		return nil, apperr.New("现金返佣比例合计不能超过 100%")
	}
	return s.SetPolicy(tx, actor, next)
}
