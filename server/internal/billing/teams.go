package billing

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"regexp"
	"time"

	"qianfilm/internal/apperr"
)

var emailRe = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func teamHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ---- 团队协作（对齐 teams.mjs createTeams） ----

func (s *Store) Team(tx *sql.Tx, id string) (map[string]any, error) {
	row := tx.QueryRow("SELECT id,owner_id,name,created_at FROM commerce_teams WHERE id=?", id)
	m, err := scanRowCols(row, []string{"id", "owner_id", "name", "created_at"})
	if err != nil {
		return nil, apperr.NotFound("团队不存在")
	}
	return m, nil
}

func (s *Store) TeamTerms(tx *sql.Tx, id string) map[string]any {
	now := stamp()
	rows, _ := tx.Query("SELECT seats,tier,ends_at FROM commerce_team_terms WHERE team_id=? AND starts_at<=? AND ends_at>?", id, now, now)
	active := false
	seats, tier := 0, 0
	endsAt := ""
	for rows.Next() {
		var se, ti int
		var ea string
		if rows.Scan(&se, &ti, &ea) == nil {
			active = true
			if se > seats {
				seats = se
			}
			if ti > tier {
				tier = ti
			}
			if ea > endsAt {
				endsAt = ea
			}
		}
	}
	rows.Close()
	return map[string]any{"active": active, "seats": seats, "tier": tier, "endsAt": endsAt}
}

func (s *Store) TeamMember(tx *sql.Tx, user, id string, manage bool) (map[string]any, error) {
	if _, err := s.Team(tx, id); err != nil {
		return nil, err
	}
	row := tx.QueryRow("SELECT m.team_id,m.user_id,m.role,m.budget,m.joined_at FROM commerce_team_members m JOIN users u ON m.user_id=u.id WHERE m.team_id=? AND m.user_id=? AND u.disabled=0", id, user)
	m, err := scanRowCols(row, []string{"team_id", "user_id", "role", "budget", "joined_at"})
	if err != nil {
		return nil, apperr.Forbidden("没有此团队的访问权限")
	}
	if manage && strOf(m["role"]) != "owner" && strOf(m["role"]) != "manager" {
		return nil, apperr.Forbidden("仅团队所有者或管理员可操作")
	}
	return m, nil
}

// teamOffer 对齐 offer()：团队/积分商品的下单前处理。
func (s *Store) TeamOffer(tx *sql.Tx, user string, p map[string]any, input map[string]any) map[string]any {
	if strOf(p["kind"]) == "team" {
		seats := intVal(input["seats"])
		if seats < 2 {
			seats = 2
		}
		if seats > 20 {
			seats = 20
		}
		teamID := strOf(input["teamId"])
		if teamID != "" {
			if _, err := s.TeamMember(tx, user, teamID, true); err != nil {
				return p
			}
			var n int
			_ = tx.QueryRow("SELECT COUNT(*) FROM commerce_team_members WHERE team_id=?", teamID).Scan(&n)
			if n > seats {
				return p
			}
		}
		unit := intVal(p["amountFen"])
		unitCredits := intVal(p["credits"])
		out := cloneMap(p)
		out["seats"] = seats
		out["teamId"] = teamID
		out["unitAmountFen"] = unit
		out["unitCredits"] = unitCredits
		out["amountFen"] = unit * seats
		out["credits"] = unitCredits * seats
		name := strOf(input["teamName"])
		if name == "" {
			name = "我的创作团队"
		}
		out["teamName"] = name
		return out
	}
	if strOf(p["kind"]) == "credits" && strOf(input["teamId"]) != "" {
		if _, err := s.TeamMember(tx, user, strOf(input["teamId"]), true); err != nil {
			return p
		}
		if s.TeamTerms(tx, strOf(input["teamId"]))["active"] != true {
			return p
		}
		out := cloneMap(p)
		out["teamId"] = strOf(input["teamId"])
		out["requiresMembership"] = false
		return out
	}
	return p
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// teamBeneficiary 对齐 beneficiary()：团队订单支付后创建/确认团队工作区。
func (s *Store) TeamBeneficiary(tx *sql.Tx, order map[string]any) string {
	od := dataOf(order["data"])
	product, _ := od["product"].(map[string]any)
	if strOf(product["kind"]) != "team" {
		return strOf(product["teamId"])
	}
	teamID := strOf(product["teamId"])
	if teamID == "" {
		teamID = newID()
		teamName := strOf(product["teamName"])
		if teamName == "" {
			teamName = "创作团队"
		}
		// 团队作为"用户"持有钱包/项目：插入 users 行。
		_, _ = tx.Exec("INSERT INTO users(id,username,display_name,salt,password_hash,created_at) VALUES(?,?,?,?,?,?)",
			teamID, "team_"+randHex(8), teamName, randHex(16), randHex(64), stamp())
		_, _ = tx.Exec("INSERT INTO commerce_teams VALUES(?,?,?,?)", teamID, strOf(order["user_id"]), teamName, stamp())
		_, _ = tx.Exec("INSERT INTO commerce_team_members VALUES(?,?,?,?,?)", teamID, strOf(order["user_id"]), "owner", 0, stamp())
	} else {
		_, _ = s.Team(tx, teamID)
	}
	seats := intVal(product["seats"])
	tier := intVal(product["tier"])
	days := intVal(product["membershipDays"])
	start := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	end := time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	_, _ = tx.Exec("INSERT INTO commerce_team_terms VALUES(?,?,?,?,?,?,?)", strOf(order["id"]), teamID, seats, tier, start, end, end)
	return teamID
}

// teamRefund 对齐 refund()：退款调整团队权益与发票。
func (s *Store) TeamRefund(tx *sql.Tx, order map[string]any) {
	var starts, ends, orig string
	if err := tx.QueryRow("SELECT starts_at,ends_at,original_end FROM commerce_team_terms WHERE order_id=?", strOf(order["id"])).Scan(&starts, &ends, &orig); err == nil {
		st, _ := time.Parse("2006-01-02T15:04:05.000Z", starts)
		oe, _ := time.Parse("2006-01-02T15:04:05.000Z", orig)
		length := oe.Sub(st)
		total := intVal(order["total_fen"])
		refunded := intVal(order["refunded_fen"])
		newEnd := oe.Add(-time.Duration(float64(length) * float64(refunded) / float64(total)))
		_, _ = tx.Exec("UPDATE commerce_team_terms SET ends_at=? WHERE order_id=?", newEnd.UTC().Format("2006-01-02T15:04:05.000Z"), strOf(order["id"]))
	}
	_, _ = tx.Exec("UPDATE commerce_invoices SET status='refund_review',updated_at=? WHERE order_id=? AND status!='rejected'", stamp(), strOf(order["id"]))
}

func (s *Store) TeamUsage(tx *sql.Tx, id, user, exclude string) map[string]any {
	spent, held := 0, 0
	month := time.Now().Add(8 * time.Hour).UTC().Format("2006-01")
	rows, _ := tx.Query("SELECT id,data,updated_at FROM billing_holds WHERE user_id=?", id)
	for rows.Next() {
		var hid, data, updated string
		if rows.Scan(&hid, &data, &updated) != nil {
			continue
		}
		if hid == exclude {
			continue
		}
		hd := parseData(data)
		if user != "" && strOf(hd["actorId"]) != user {
			continue
		}
		items, _ := hd["items"].([]any)
		for _, it := range items {
			im, _ := it.(map[string]any)
			state := strOf(im["state"])
			if state == "reserved" || state == "dispatched" || state == "review" {
				held += intVal(im["credits"])
			}
			if state == "settled" {
				ut, _ := time.Parse("2006-01-02T15:04:05.000Z", updated)
				if ut.Add(8*time.Hour).UTC().Format("2006-01") == month {
					c := intVal(im["actualCredits"])
					if c == 0 {
						c = intVal(im["credits"])
					}
					spent += c
				}
			}
		}
	}
	rows.Close()
	return map[string]any{"spent": spent, "held": held}
}

// teamQueued 对齐 queued()：入队时团队额度校验。
func (s *Store) TeamQueued(tx *sql.Tx, id, actor string, quote map[string]any, retryOf string) error {
	var exists int
	_ = tx.QueryRow("SELECT COUNT(*) FROM commerce_teams WHERE id=?", id).Scan(&exists)
	if exists == 0 {
		return nil
	}
	m, err := s.TeamMember(tx, actor, id, false)
	if err != nil {
		return err
	}
	t := s.TeamTerms(tx, id)
	if t["active"] != true || strOf(m["role"]) == "viewer" {
		return apperr.Forbidden("团队权益或角色不允许生成")
	}
	prior := ""
	if retryOf != "" {
		if h := s.GetHold(tx, retryOf); h != nil {
			prior = strOf(h["id"])
		}
	}
	u := s.TeamUsage(tx, id, actor, prior)
	budget := intVal(m["budget"])
	if budget > 0 && intVal(u["spent"])+intVal(u["held"])+intVal(quote["total"]) > budget {
		return apperr.WithStatus(402, "本次生成超出团队分配的月度积分额度")
	}
	return nil
}

func (s *Store) TeamInvite(tx *sql.Tx, user, id string, input map[string]any) (map[string]any, error) {
	if _, err := s.TeamMember(tx, user, id, true); err != nil {
		return nil, err
	}
	if s.TeamTerms(tx, id)["active"] != true {
		return nil, apperr.WithStatus(409, "团队会员已到期")
	}
	var n int
	_ = tx.QueryRow("SELECT COUNT(*) FROM commerce_team_members WHERE team_id=?", id).Scan(&n)
	if n >= intVal(s.TeamTerms(tx, id)["seats"]) {
		return nil, apperr.WithStatus(409, "团队席位已满")
	}
	role := strOf(input["role"])
	if role != "manager" && role != "editor" && role != "viewer" {
		return nil, apperr.New("成员角色无效")
	}
	token := randHex(24)
	inviteID := newID()
	expires := time.Now().Add(7 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := tx.Exec("INSERT INTO commerce_team_invites VALUES(?,?,?,?,?,NULL,?)", inviteID, id, teamHash(token), role, expires, stamp()); err != nil {
		return nil, err
	}
	s.Audit(tx, user, "team_invite", id, "")
	return map[string]any{"id": inviteID, "token": token, "expires": expires}, nil
}

func (s *Store) TeamJoin(tx *sql.Tx, user, token string) (map[string]any, error) {
	if err := s.Personal(tx, user); err != nil {
		return nil, err
	}
	hash := teamHash(token)
	var id, teamID, role, expires, usedBy string
	err := tx.QueryRow("SELECT id,team_id,role,expires_at,COALESCE(used_by,'') FROM commerce_team_invites WHERE token_hash=?", hash).
		Scan(&id, &teamID, &role, &expires, &usedBy)
	if err != nil || usedBy != "" || expires <= stamp() {
		return nil, apperr.WithStatus(409, "邀请已失效")
	}
	if s.TeamTerms(tx, teamID)["active"] != true {
		return nil, apperr.WithStatus(409, "团队会员已到期")
	}
	var existing int
	_ = tx.QueryRow("SELECT COUNT(*) FROM commerce_team_members WHERE team_id=? AND user_id=?", teamID, user).Scan(&existing)
	if existing > 0 {
		return nil, apperr.WithStatus(409, "你已在此团队")
	}
	var n int
	_ = tx.QueryRow("SELECT COUNT(*) FROM commerce_team_members WHERE team_id=?", teamID).Scan(&n)
	if n >= intVal(s.TeamTerms(tx, teamID)["seats"]) {
		return nil, apperr.WithStatus(409, "团队席位已满")
	}
	if _, err := tx.Exec("INSERT INTO commerce_team_members VALUES(?,?,?,?,?)", teamID, user, role, 0, stamp()); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("UPDATE commerce_team_invites SET used_by=? WHERE id=?", user, id); err != nil {
		return nil, err
	}
	s.Audit(tx, user, "team_join", teamID, "")
	return map[string]any{"teamId": teamID}, nil
}

func (s *Store) TeamUpdate(tx *sql.Tx, user, id string, input map[string]any) (map[string]any, error) {
	actor, err := s.TeamMember(tx, user, id, true)
	if err != nil {
		return nil, err
	}
	target, err := s.TeamMember(tx, strOf(input["userId"]), id, false)
	if err != nil {
		return nil, err
	}
	if strOf(target["role"]) == "owner" || (strOf(actor["role"]) != "owner" && strOf(target["role"]) == "manager") {
		return nil, apperr.Forbidden("不能修改此成员")
	}
	if input["remove"] == true {
		if _, err := tx.Exec("DELETE FROM commerce_team_members WHERE team_id=? AND user_id=?", id, strOf(input["userId"])); err != nil {
			return nil, err
		}
		s.Audit(tx, user, "team_remove", id+":"+strOf(input["userId"]), "")
		return map[string]any{"updated": true}, nil
	}
	role := strOf(input["role"])
	if role != "manager" && role != "editor" && role != "viewer" {
		return nil, apperr.New("角色无效或无权授予管理员")
	}
	if strOf(actor["role"]) != "owner" && role == "manager" {
		return nil, apperr.Forbidden("角色无效或无权授予管理员")
	}
	budget, err := integer(intVal(input["budget"]), "月度积分额度，0 为不限", 0, 10000000)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec("UPDATE commerce_team_members SET role=?,budget=? WHERE team_id=? AND user_id=?", role, budget, id, strOf(input["userId"])); err != nil {
		return nil, err
	}
	s.Audit(tx, user, "team_member_update", id+":"+strOf(input["userId"]), "")
	return map[string]any{"updated": true}, nil
}

func (s *Store) TeamList(tx *sql.Tx, user string) []map[string]any {
	rows, _ := tx.Query("SELECT t.*,m.role FROM commerce_teams t JOIN commerce_team_members m ON m.team_id=t.id WHERE m.user_id=?", user)
	out, _ := scanAll(rows)
	for i := range out {
		// 对齐原版 list()：terms 展开到顶层（active/seats/tier/endsAt）。
		for k, v := range s.TeamTerms(tx, strOf(out[i]["id"])) {
			out[i][k] = v
		}
	}
	return out
}

func (s *Store) TeamDetails(tx *sql.Tx, user, id string) (map[string]any, error) {
	m, err := s.TeamMember(tx, user, id, false)
	if err != nil {
		return nil, err
	}
	t, err := s.Team(tx, id)
	if err != nil {
		return nil, err
	}
	members, _ := scanAll(txQuery(tx, "SELECT m.*,u.display_name,u.username FROM commerce_team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=?", id))
	for i := range members {
		u := s.TeamUsage(tx, id, strOf(members[i]["user_id"]), "")
		members[i]["spent"] = u["spent"]
		members[i]["held"] = u["held"]
		// 对齐原版 details() 的成员字段映射（userId/name/username 驼峰）。
		members[i]["userId"] = members[i]["user_id"]
		members[i]["name"] = members[i]["display_name"]
		members[i]["username"] = members[i]["username"]
	}
	projects, _ := scanAll(txQuery(tx, "SELECT id,title,created_at,updated_at FROM projects WHERE owner_id=? AND archived=0", id))
	jobs, _ := scanAll(txQuery(tx, "SELECT id,kind,status,updated_at,input FROM jobs WHERE owner_id=? ORDER BY updated_at DESC LIMIT 30", id))
	var invitations []map[string]any
	if strOf(m["role"]) == "owner" || strOf(m["role"]) == "manager" {
		invitations, _ = scanAll(txQuery(tx, "SELECT id,role,expires_at,used_by FROM commerce_team_invites WHERE team_id=? ORDER BY created_at DESC LIMIT 100", id))
	}
	terms := s.TeamTerms(tx, id)
	out := cloneMap(t)
	// 对齐原版 {...t, ...terms(id), role, ...}：terms 展开到顶层。
	for k, v := range terms {
		out[k] = v
	}
	out["terms"] = terms
	out["role"] = strOf(m["role"])
	out["wallet"] = s.Wallet(tx, id)
	out["usage"] = s.TeamUsage(tx, id, "", "")
	out["projects"] = projects
	out["members"] = members
	out["jobs"] = jobs
	out["ledger"] = s.Ledger(tx, id)
	out["invitations"] = invitations
	return out, nil
}

// TeamRename 对齐 teams.mjs rename：修改团队名称（仅 owner/manager）。
func (s *Store) TeamRename(tx *sql.Tx, user, id string, input map[string]any) (map[string]any, error) {
	if _, err := s.TeamMember(tx, user, id, true); err != nil {
		return nil, err
	}
	name, err := text(strOf(input["name"]), "团队名称", 80, true)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec("UPDATE commerce_teams SET name=? WHERE id=?", name, id); err != nil {
		return nil, err
	}
	return map[string]any{"updated": true}, nil
}

// TeamRevokeInvite 对齐 teams.mjs revoke-invite：撤销未使用的邀请（立刻过期）。
func (s *Store) TeamRevokeInvite(tx *sql.Tx, user, id string, input map[string]any) (map[string]any, error) {
	if _, err := s.TeamMember(tx, user, id, true); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("UPDATE commerce_team_invites SET expires_at=? WHERE id=? AND team_id=?", stamp(), strOf(input["id"]), id); err != nil {
		return nil, err
	}
	return map[string]any{"updated": true}, nil
}

func (s *Store) TeamInvoice(tx *sql.Tx, user string, input map[string]any) (map[string]any, error) {
	order, err := s.Order(tx, strOf(input["orderId"]), user)
	if err != nil {
		return nil, err
	}
	if strOf(order["provider_tx"]) == "" || intVal(order["refunded_fen"]) > 0 {
		return nil, apperr.WithStatus(409, "仅已支付且未退款订单可申请发票")
	}
	var oldID string
	_ = tx.QueryRow("SELECT id FROM commerce_invoices WHERE order_id=?", strOf(order["id"])).Scan(&oldID)
	if oldID != "" {
		return map[string]any{"id": oldID}, nil
	}
	title, err := text(strOf(input["title"]), "发票抬头", 120, true)
	if err != nil {
		return nil, err
	}
	taxID, err := text(strOf(input["taxId"]), "纳税人识别号", 80, false)
	if err != nil {
		return nil, err
	}
	email, err := text(strOf(input["email"]), "接收邮箱", 160, true)
	if err != nil {
		return nil, err
	}
	if !emailRe.MatchString(email) {
		return nil, apperr.New("邮箱格式无效")
	}
	id := newID()
	data := marshalData(map[string]any{"title": title, "taxId": taxID, "email": email, "amountFen": intVal(order["total_fen"])})
	if _, err := tx.Exec("INSERT INTO commerce_invoices VALUES(?,?,?,?,?,?,?)", id, strOf(order["id"]), user, data, "requested", stamp(), stamp()); err != nil {
		return nil, err
	}
	return map[string]any{"id": id}, nil
}

func (s *Store) TeamInvoiceList(tx *sql.Tx, user string) []map[string]any {
	var rows *sql.Rows
	if user == "" {
		rows, _ = tx.Query("SELECT * FROM commerce_invoices ORDER BY created_at DESC LIMIT 100")
	} else {
		rows, _ = tx.Query("SELECT * FROM commerce_invoices WHERE user_id=? ORDER BY created_at DESC LIMIT 100", user)
	}
	out, _ := scanAll(rows)
	for i := range out {
		out[i]["data"] = dataOf(out[i]["data"])
	}
	return out
}

func (s *Store) TeamInvoiceReview(tx *sql.Tx, actor, id string, input map[string]any) (map[string]any, error) {
	var orderID, data, status string
	if err := tx.QueryRow("SELECT order_id,data,status FROM commerce_invoices WHERE id=?", id).Scan(&orderID, &data, &status); err != nil {
		return nil, apperr.NotFound("发票申请不存在")
	}
	newStatus := strOf(input["status"])
	if newStatus != "issued" && newStatus != "rejected" && newStatus != "red_issued" {
		return nil, apperr.New("发票状态无效")
	}
	if newStatus == "issued" {
		order, _ := s.Order(tx, orderID)
		if intVal(order["refunded_fen"]) > 0 {
			return nil, apperr.WithStatus(409, "订单已有退款，请核对并处理红冲")
		}
	}
	note, err := text(strOf(input["note"]), "处理说明与发票号码", 2000, true)
	if err != nil {
		return nil, err
	}
	rd := parseData(data)
	rd["note"] = note
	if _, err := tx.Exec("UPDATE commerce_invoices SET status=?,data=?,updated_at=? WHERE id=?", newStatus, marshalData(rd), stamp(), id); err != nil {
		return nil, err
	}
	s.Audit(tx, actor, "invoice_"+newStatus, id, "")
	return map[string]any{"updated": true}, nil
}
