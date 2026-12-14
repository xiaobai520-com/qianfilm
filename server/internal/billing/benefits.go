package billing

import (
	"strings"

	"qianfilm/internal/apperr"
)

// 会员权益的分组与模板。
//
// 为什么需要这一层：
//   原来「权益说明」只有 products.data.benefits 一个多行字符串，默认值写死在
//   ReferenceCatalog() 里，而且基础/高级/旗舰三个档位共用同一段文案 ——
//   运营想给旗舰档多加一条「优先生成队列」，只能改 Go 代码发版，或者去数据库改 JSON。
//   这里把「按档位成组」和「内置模板」抽出来，后台「支付配置」就能按套餐增删条目，
//   而 storefront 那边仍然只是读一个多行字符串，前端渲染逻辑完全不用动。
//
// 分组键的形态：`<kind>:<档位>`，档位取自商品数据的 tier / partnerTier。
// 同一个键下的商品（例如基础套餐的月付与年付）共享一份权益文案 ——
// 运营改一次就同步到两个周期，不必逐条改六遍。

// benefitTierNames 旧商品的档位名称兜底。
// 新商品优先用 data.tierName，所以后台可以新增任意档位，不再受这张表限制。
var benefitTierNames = map[string][]string{
	"membership": {"基础套餐", "高级套餐", "旗舰套餐"},
	"team":       {"团队基础", "团队高级", "团队旗舰"},
	"partner":    {"平台合伙人", "超级合伙人"},
}

// benefitKindOrder 后台展示顺序：会员 → 团队 → 积分包 → 合伙人。
var benefitKindOrder = map[string]int{"membership": 0, "team": 1, "credits": 2, "partner": 3}

// BenefitDefaults 内置权益模板（按分组键）。
// 「后台恢复默认」与「导入原站套餐」都读这一份，避免 Go 与 Vue 各写一遍文案。
func BenefitDefaults() map[string][]string {
	return map[string][]string{
		"membership:1": {
			"可单独购买积分包",
			"作品不添加品牌水印",
			"支持 1080P 导出",
			"使用画布模式",
		},
		"membership:2": {
			"包含基础套餐全部权益",
			"使用已接入的高级视频模型",
			"分镜与资产库不限量保存",
			"支持 9:16 竖屏与 16:9 横屏导出",
		},
		"membership:3": {
			"包含高级套餐全部权益",
			"优先生成队列，高峰期不排队",
			"团队工作区与成员协作席位",
			"专属客服与创作指导",
		},
		"team:1": {
			"成员邀请与角色权限",
			"团队项目、素材与画布",
			"共享积分与成员月度额度",
		},
		"team:2": {
			"包含团队基础全部权益",
			"团队级任务与消费记录",
			"统一订单与发票申请",
		},
		"team:3": {
			"包含团队高级全部权益",
			"20 席位上限与独立工作区",
			"专属服务与结算对接",
		},
		"credits": {
			"已购积分自支付成功起 30 天内有效",
			"年度会员按对应档位加赠，替代常规加赠、不叠加",
		},
		"partner:1": {
			"邀请返佣与收益明细",
			"提现申请和结算记录",
		},
		"partner:2": {
			"包含平台合伙人全部权益",
			"更高返佣比例与优先结算",
		},
	}
}

// BenefitTextOf 把条目数组拼成 storefront 用的多行字符串。
func BenefitTextOf(items []string) string { return strings.Join(items, "\n") }

// BenefitItemsOf 把多行字符串拆成条目（丢掉空行，保证前后端口径一致）。
func BenefitItemsOf(text string) []string {
	out := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if v := strings.TrimSpace(line); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// NormalizeBenefitItems 校验后台提交的条目：去首尾空白、丢空行、限条数与单条长度。
// 总长度必须留在 ProductInput 的 2000 字上限内（20 × 60 = 1200，安全）。
func NormalizeBenefitItems(items []string) ([]string, error) {
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if len([]rune(v)) > 60 {
			return nil, apperr.New("单条权益说明不能超过 60 字")
		}
		out = append(out, v)
	}
	if len(out) > 20 {
		return nil, apperr.New("每个套餐最多 20 条权益")
	}
	return out, nil
}

// benefitGroupKey 由商品数据算出分组键。返回空字符串表示该类商品不参与权益配置。
func benefitGroupKey(data map[string]any) string {
	kind := strOf(data["kind"])
	switch kind {
	case "membership", "team":
		tier := intVal(data["tier"])
		if tier < 1 {
			tier = 1
		}
		return kind + ":" + fmtInt(tier)
	case "partner":
		tier := intVal(data["partnerTier"])
		if tier < 1 {
			tier = 1
		}
		return "partner:" + fmtInt(tier)
	case "credits":
		return "credits"
	default:
		return ""
	}
}

// benefitGroupName 分组显示名。
func benefitGroupName(key string) string {
	parts := strings.SplitN(key, ":", 2)
	kind := parts[0]
	tier := 0
	if len(parts) == 2 {
		for _, ch := range parts[1] {
			tier = tier*10 + int(ch-'0')
		}
	}
	if names, ok := benefitTierNames[kind]; ok && tier >= 1 && tier <= len(names) {
		return names[tier-1]
	}
	switch kind {
	case "credits":
		return "积分包"
	case "membership":
		return "会员套餐（未分级）"
	case "team":
		return "团队套餐（未分级）"
	case "partner":
		return "合伙人"
	}
	return key
}

// BenefitGroups 把商品列表按档位聚成「权益分组」。
// products 来自 store.Products(tx, true)，每项形如 {id, version, published, data}。
// 同一组里取**版本最高**的那条商品的权益作为当前值（也就是列表展示出来的那份）。
func BenefitGroups(products []map[string]any) []map[string]any {
	type acc struct {
		key       string
		tierName  string
		ids       []string
		names     []string
		details   []map[string]any
		published int
		items     []string
		picked    bool
	}
	order := []string{}
	byKey := map[string]*acc{}

	for _, p := range products {
		data, ok := p["data"].(map[string]any)
		if !ok {
			continue
		}
		key := benefitGroupKey(data)
		if key == "" {
			continue
		}
		a, exists := byKey[key]
		if !exists {
			a = &acc{key: key}
			byKey[key] = a
			order = append(order, key)
		}
		id := strOf(p["id"])
		a.ids = append(a.ids, id)
		a.names = append(a.names, strOf(data["name"]))
		isPublished := truthy(p["published"])
		if isPublished {
			a.published++
		}
		// 套餐名称跟商品走：新增档位时运营在商品表单里填「专业版」，
		// 「支付配置」里就显示同名卡片，不需要再维护一份固定档位表。
		tierName := strings.TrimSpace(strOf(data["tierName"]))
		if tierName != "" && (a.tierName == "" || isPublished) {
			a.tierName = tierName
		}
		// 价格与积分是「逐商品」的（月付/年付金额本就不同），所以原样带上每个商品的
		// 金额、参考价、积分与天数，后台才能在同一张卡里分别改。
		showOnWeb, hasWeb := data["showOnWeb"].(bool)
		if !hasWeb {
			showOnWeb = true
		}
		showOnMini, hasMini := data["showOnMini"].(bool)
		if !hasMini {
			showOnMini = true
		}
		a.details = append(a.details, map[string]any{
			"id": id, "name": strOf(data["name"]), "kind": strOf(data["kind"]),
			"tierName":           tierName,
			"tier":               intVal(data["tier"]),
			"partnerTier":        intVal(data["partnerTier"]),
			"amountFen":          intVal(data["amountFen"]),
			"compareAmountFen":   intVal(data["compareAmountFen"]),
			"credits":            intVal(data["credits"]),
			"membershipDays":     intVal(data["membershipDays"]),
			"creditValidityDays": intVal(data["creditValidityDays"]),
			"xpayProductId":      strOf(data["xpayProductId"]),
			"description":        strOf(data["description"]),
			"benefits":           strOf(data["benefits"]),
			"refundPolicy":       strOf(data["refundPolicy"]),
			"badge":              strOf(data["badge"]),
			"featured":           truthy(data["featured"]),
			"requiresMembership": truthy(data["requiresMembership"]),
			"sortOrder":          intVal(data["sortOrder"]),
			"published":          isPublished,
			"showOnWeb":          showOnWeb,
			"showOnMini":         showOnMini,
			"version":            intVal(p["version"]),
		})
		// 优先用已上架的商品作为「当前权益」：草稿改了不该让前台变样
		better := !a.picked || isPublished
		if better {
			a.items = BenefitItemsOf(strOf(data["benefits"]))
			a.picked = true
		}
	}

	out := make([]map[string]any, 0, len(order))
	for _, key := range order {
		a := byKey[key]
		entitlements, _ := entitlementsOfGroup(products, key)
		name := benefitGroupName(key)
		if a.tierName != "" {
			name = a.tierName
		}
		out = append(out, map[string]any{
			"key": key, "name": name, "tierName": a.tierName, "tier": groupTier(key),
			"kind": strings.SplitN(key, ":", 2)[0],
			"ids":  a.ids, "products": a.names, "published": a.published,
			"items": a.items, "entitlements": EntitlementsMap(ParseEntitlements(entitlements)),
			// products 明细：后台「支付配置」里改金额/积分用
			"details": a.details,
		})
	}
	// 稳定的展示顺序：kind 顺序 → 档位数字 → 键名
	sortBenefitGroups(out)
	return out
}

// ProductIDsOfGroup 取某个分组下的全部商品编号（月付 + 年付都会命中）。
// 保存权益时要把同档位的每个周期都写一遍，否则「改了基础套餐，年付那栏还是旧文案」。
func ProductIDsOfGroup(products []map[string]any, key string) []string {
	for _, g := range BenefitGroups(products) {
		if strOf(g["key"]) != key {
			continue
		}
		if ids, ok := g["ids"].([]string); ok {
			return ids
		}
	}
	return nil
}

func sortBenefitGroups(groups []map[string]any) {
	for i := 1; i < len(groups); i++ {
		for j := i; j > 0; j-- {
			if benefitGroupLess(groups[j], groups[j-1]) {
				groups[j], groups[j-1] = groups[j-1], groups[j]
				continue
			}
			break
		}
	}
}

func benefitGroupLess(a, b map[string]any) bool {
	ka, kb := strOf(a["kind"]), strOf(b["kind"])
	oa, okA := benefitKindOrder[ka]
	ob, okB := benefitKindOrder[kb]
	if !okA {
		oa = 9
	}
	if !okB {
		ob = 9
	}
	if oa != ob {
		return oa < ob
	}
	ta, tb := groupTier(strOf(a["key"])), groupTier(strOf(b["key"]))
	if ta != tb {
		return ta < tb
	}
	return strOf(a["key"]) < strOf(b["key"])
}

func groupTier(key string) int {
	parts := strings.SplitN(key, ":", 2)
	if len(parts) != 2 {
		return 0
	}
	n := 0
	for _, ch := range parts[1] {
		if ch < '0' || ch > '9' {
			return 0
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

// truthy 兼容 bool / 0-1 数字 / "1"：商品行来自两套驱动扫表，
// published 可能是 bool（Go bool 列）也可能是 int64（SQLite 的 0/1）。
func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x == "1" || x == "true"
	}
	return false
}
