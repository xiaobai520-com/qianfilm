package billing

import "strconv"

func fmtInt(n int) string { return strconv.Itoa(n) }

// ReferencePolicy 运营规则默认值（对齐 catalog.mjs referencePolicy）。
func ReferencePolicy() map[string]any {
	return map[string]any{
		"schema":                    1,
		"firstPurchaseBonusPercent": 15, "firstPurchaseHours": 48,
		"referralFixedCredits": 100, "superReferralFixedCredits": 150,
		"referralUsagePercent": 1, "superReferralUsagePercent": 2,
		"directCashPercent": 10, "indirectCashPercent": 3,
		"partnerBonusFen": 9800, "partnerSuperBonusFen": 19800,
		"superPartnerBonusFen": 14800, "superSuperBonusFen": 29800,
		"observationDays": 15, "withdrawalDay": 15, "freeSuperThreshold": 20,
	}
}

// ReferencePricing 对齐 catalog.mjs referencePricing：按当前模型配置生成默认计价规则。
// 注意 rules 必须是 []any：后续 NormalizePricing / JSON 序列化都按 []any 处理。
func ReferencePricing(textModel, imageModel, speechModel string) map[string]any {
	rules := make([]any, 0, 16)
	// 文本类：按**当前实际配置的** TEXT_MODEL 生成规则。
	// 原版只认死 "deepseek-flash"，换 kimi-k3 / glm-* 后点「参考定价」一条文本规则都拿不到，
	// 报价直接 409「尚未配置积分计价」——模型换了却没计价，属于必然踩的坑。
	if textModel != "" {
		for _, kind := range []string{"outline", "assets", "shots", "rewrite"} {
			for _, workspace := range []string{"story", "canvas"} {
				rules = append(rules, map[string]any{
					"kind": kind, "model": textModel, "workspace": workspace,
					"creditsPerCall": 0, "inputPerThousand": 1, "outputPerThousand": func() int {
						if workspace == "canvas" {
							return 1
						}
						return 4
					}(),
				})
			}
		}
	}
	if imageModel == "doubao-seedream-5.0-pro" {
		for _, kind := range []string{"image", "shot-image"} {
			for _, workspace := range []string{"story", "canvas"} {
				cpc := 50
				if workspace == "canvas" {
					cpc = 44
				}
				rules = append(rules, map[string]any{"kind": kind, "model": imageModel, "workspace": workspace, "creditsPerCall": cpc})
			}
		}
	}
	videoPricing := []struct {
		model  string
		prices []int
	}{
		{"cdance2.0-mini-0807", []int{26, 56}},
		{"cdance2.0-fast-0807", []int{49, 103}},
		{"cdance2.0-0807", []int{76, 160, 375}},
		{"cdance2.5-0807", []int{108, 242, 599}},
	}
	for _, v := range videoPricing {
		for i, cps := range v.prices {
			res := []string{"480p", "720p", "1080p"}[i]
			for _, workspace := range []string{"story", "canvas"} {
				rules = append(rules, map[string]any{"kind": "video", "model": v.model, "resolution": res, "workspace": workspace, "creditsPerCall": 0, "creditsPerSecond": cps})
			}
		}
	}
	if speechModel == "minimax-speech-2.8-hd" {
		// 原来是 `creditsPerCall:0 + freeUntil:'2026-10-30'`（原版的限时免费活动）。
		// 活动一过，报价直接 409「配音免费活动已结束」，整个配音功能不可用；
		// 新环境点一次「参考定价」还会把这个过期配置重新灌回来。
		// 现在改成付费规则，与图片同档的 50 积分/条，管理员可后台再调。
		for _, workspace := range []string{"story", "canvas"} {
			rules = append(rules, map[string]any{"kind": "speech", "model": speechModel, "workspace": workspace, "creditsPerCall": 50})
		}
	}
	return map[string]any{"rules": rules}
}

const refundPolicyText = "可在订单页申请退款，由管理员依据实际使用情况审核，退款成功后撤回对应积分与会员权益；已消费或已结算权益需人工核对。"

// ReferenceCatalog 对齐 catalog.mjs referenceCatalog：内置商品目录。
//
// 权益文案不再写死在各分支里，而是取 BenefitDefaults() 的按档位模板 ——
// 后台「支付配置」的「恢复默认」用的是同一份，两边不会各说一套。
func ReferenceCatalog() []map[string]any {
	var products []map[string]any
	defaults := BenefitDefaults()
	benefitOf := func(key string) string { return BenefitTextOf(defaults[key]) }
	memberPrices := [][]int{{69, 209, 518}, {759, 2299, 5698}}
	memberCompare := [][]int{{89, 249, 588}, {828, 2508, 6216}}
	memberCredits := [][]int{{7200, 21500, 52800}, {86400, 258000, 633600}}
	memberNames := []string{"基础套餐", "高级套餐", "旗舰套餐"}
	for pi, period := range []string{"monthly", "annual"} {
		annual := period == "annual"
		days := 30
		if annual {
			days = 365
		}
		for i := 0; i < 3; i++ {
			prefix := ""
			if annual {
				prefix = "年度"
			}
			products = append(products, map[string]any{
				"id":                 "reference_" + period + "_" + fmtInt(i+1),
				"name":               prefix + memberNames[i],
				"kind":               "membership",
				"tier":               i + 1,
				"tierName":           memberNames[i],
				"amountFen":          memberPrices[pi][i] * 100,
				"compareAmountFen":   memberCompare[pi][i] * 100,
				"credits":            memberCredits[pi][i],
				"creditValidityDays": days,
				"membershipDays":     days,
				"description":        "按" + map[bool]string{true: "年", false: "月"}[annual] + "购买，到期需手动续费",
				"benefits":           benefitOf("membership:" + fmtInt(i+1)),
				"badge": func() string {
					if i == 2 {
						return "AI 短剧创作方案"
					}
					if annual {
						return "年付省一个月"
					}
					return ""
				}(),
				"featured": i == 2, "sortOrder": i, "published": true, "refundPolicy": refundPolicyText,
				"showOnWeb": true, "showOnMini": true,
			})
		}
	}
	creditPrices := []int{99, 199, 299, 499, 999, 1999, 2999, 4999}
	creditCredits := []int{10000, 20000, 30000, 50000, 100000, 200000, 300000, 500000}
	creditRegular := []int{0, 0, 0, 0, 0, 3, 5, 7}
	creditAnnual := []int{0, 0, 0, 5, 8, 10, 12, 15}
	for i, price := range creditPrices {
		products = append(products, map[string]any{
			"id":   "reference_credits_" + fmtInt(creditCredits[i]),
			"name": fmtInt(creditCredits[i]) + " 积分包",
			"kind": "credits", "amountFen": price * 100, "credits": creditCredits[i],
			"creditValidityDays": 30, "membershipDays": 0, "requiresMembership": true,
			"regularBonusPercent": creditRegular[i], "annualBonusPercent": creditAnnual[i],
			"description": "购买后 30 天内有效，仅限付费订阅用户购买",
			"benefits":    benefitOf("credits"),
			"sortOrder":   i, "published": true, "refundPolicy": refundPolicyText,
			"showOnWeb": true, "showOnMini": true,
		})
	}
	teamPrices := [][]int{{79, 229, 569}, {869, 2519, 6259}}
	teamCompare := [][]int{{99, 269, 619}, {948, 2748, 6828}}
	teamCredits := [][]int{{7900, 23300, 59300}, {94800, 279600, 711600}}
	teamNames := []string{"基础", "高级", "旗舰"}
	for pi, period := range []string{"monthly", "annual"} {
		annual := period == "annual"
		days := 30
		if annual {
			days = 365
		}
		for i := 0; i < 3; i++ {
			prefix := "月度"
			if annual {
				prefix = "年度"
			}
			products = append(products, map[string]any{
				"id":   "reference_team_" + period + "_" + fmtInt(i+1),
				"name": "团队" + prefix + teamNames[i],
				"kind": "team", "tier": i + 1, "tierName": "团队" + teamNames[i],
				"amountFen": teamPrices[pi][i] * 100, "compareAmountFen": teamCompare[pi][i] * 100,
				"credits": teamCredits[pi][i], "creditValidityDays": days, "membershipDays": days,
				"description": "每席位价格，2–20 席起购，团队独立工作区与共享积分",
				"benefits":    benefitOf("team:" + fmtInt(i+1)),
				"sortOrder":   i, "featured": i == 2, "badge": func() string {
					if i == 2 {
						return "团队旗舰"
					}
					return ""
				}(),
				"published": true, "refundPolicy": refundPolicyText,
				"showOnWeb": true, "showOnMini": true,
			})
		}
	}
	for tier := 1; tier <= 2; tier++ {
		name := "平台合伙人"
		if tier == 2 {
			name = "超级合伙人"
		}
		amountFen := 39800
		if tier == 2 {
			amountFen = 98000
		}
		products = append(products, map[string]any{
			"id": "reference_partner_" + fmtInt(tier), "name": name, "kind": "partner",
			"tierName": name, "partnerTier": tier, "amountFen": amountFen, "credits": 7200,
			"creditValidityDays": 30, "membershipDays": 30, "tier": 1,
			"description": "365 天合伙人权益，赠基础套餐或等额积分",
			"benefits":    benefitOf("partner:" + fmtInt(tier)),
			"sortOrder":   tier, "published": true, "refundPolicy": refundPolicyText,
			"showOnWeb": true, "showOnMini": true,
		})
	}
	return products
}
