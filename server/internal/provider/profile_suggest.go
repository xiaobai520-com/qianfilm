package provider

import (
	"context"
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
)

// 人物资料识别的 system prompt。
//
// 这一条是「一个人 + 一段简介 → 五项资料 + 性格 + 标志」的小任务，
// 和整剧资产识别（text.go 里那份）不是一回事：整剧识别一次要出几十个资产，
// 每项只能写很短；这里只有一个角色，可以要求它更克制。
//
// 为什么反复强调「读不到就留空」：这几项会**原样拼进提示词**
// （prompt.go::assetProfileText）。模型一旦根据常识补全，画出来的东西就跑偏，
// 而且用户看不出是哪一步错了 —— 线上就出现过「阶层：长沙」这种把地名当阶层。
const profileSuggestSystem = `你是剧本人物资料整理员。只读下面这段人物简介，把它里面**明确写了**的信息拆成结构化字段。

硬规则：
1. 只提取文字里能直接读到的信息。不要推测，不要补全，不要用常识联想。
2. 读不到的字段一律返回空字符串（数组给 []），不要写「未知」「不详」「暂无」。
3. gender 只能是「男」或「女」。
4. age 写成「阶段（数字岁）」，例如「儿童（8岁）」「青年（20岁）」「中年（45岁）」；只写了阶段就只写阶段，只写了数字就按数字推阶段。
5. era 是时代背景，例如「20世纪90年代」「民国」「当代」。
6. class 是**社会阶层**，例如「城市工薪」「底层贫民」「中层白领」「官宦」「富商」。地名、城市名、省份不是阶层；简介里没写阶层就留空。
7. occupation 是职业或身份，例如「学生」「长工」「账房先生」。
8. personality 给 2-5 个性格词，每个词都要能在简介里找到依据，不要写「善良」「勇敢」这类放在谁身上都成立的套话；也不要写年龄、外貌、身份、关系词（「年长」「清瘦」「太监」「父亲」都不是性格）。
9. traits 给 1-4 条固定辨识特征（体态、随身物件、习惯穿着），写成短句；简介与外形描述都没提到就留空。同一件事不要既写进 personality 又写进 traits。

只输出 JSON，不要解释：
{"gender":"","age":"","era":"","class":"","occupation":"","personality":[],"traits":[]}`

// SuggestAssetProfile 从角色简介里识别资料、性格与标志。
//
// 只读不写：结果回给前端填进编辑表单，用户确认后走原来的 PATCH 落库。
// 这样模型猜错的地方用户能当场改掉，而不是被静默写进提示词。
//
// visual 是「形象描述」，只作为 traits 的补充依据（长相类描述会被
// appearanceFreeTraits 在出图时剔掉，留着不影响参考图）。
func SuggestAssetProfile(ctx context.Context, client *http.Client, cfg *Config, name, description, visual string) (map[string]any, error) {
	empty := map[string]any{
		"gender": "", "age": "", "era": "", "class": "", "occupation": "",
		"personality": []string{}, "traits": []string{},
	}
	description = strings.TrimSpace(description)
	if description == "" {
		return empty, apperr.New("这个角色还没有简介，先写简介再识别")
	}
	// 演示模式没有真模型：直接返回空建议，前端会显示「没识别到，手动填写」。
	if cfg == nil || cfg.Mode == "demo" {
		return empty, nil
	}
	if err := cfg.AssertReady("text"); err != nil {
		return nil, err
	}

	var user strings.Builder
	user.WriteString("人物姓名：")
	user.WriteString(strings.TrimSpace(name))
	user.WriteString("\n\n人物简介：\n")
	user.WriteString(description)
	if v := strings.TrimSpace(visual); v != "" {
		user.WriteString("\n\n外形描述（只用来补充「标志」一项，不要据此推断阶层或职业）：\n")
		user.WriteString(v)
	}

	body := TextBody(cfg, []map[string]any{
		{"role": "system", "content": profileSuggestSystem},
		{"role": "user", "content": user.String()},
	}, false)
	resp, err := RequestChatCompletions(ctx, client, cfg, body)
	if err != nil {
		return nil, err
	}
	choices, _ := resp["choices"].([]any)
	if len(choices) == 0 {
		return nil, apperr.WithStatus(502, "模型服务返回缺少 choices，请核查服务商调用记录")
	}
	completion, _ := choices[0].(map[string]any)
	message, _ := completion["message"].(map[string]any)
	content, _ := message["content"].(string)
	if strings.TrimSpace(content) == "" {
		return nil, apperr.WithStatus(502, "模型返回空内容，请稍后重试")
	}
	parsed, err := parseStructuredJSON(content)
	if err != nil {
		return nil, apperr.WithStatus(502, "模型没有返回有效的结构化结果，请稍后重试")
	}
	return normalizeProfileSuggestion(parsed), nil
}

// normalizeProfileSuggestion 兜住模型的两类常见毛病：
//   - gender 写成「男性 / 男孩 / 女娃」——统一成男 / 女，其余丢弃；
//   - age 只回一个数字（线上真出现过「年龄 8」）——补成「儿童（8岁）」这种
//     能直接进提示词的写法。
//
// 其余字段保持模型原文，只做去空白与长度限制；读不到就是空串，前端显示「未识别」。
func normalizeProfileSuggestion(in map[string]any) map[string]any {
	out := map[string]any{
		"gender": "", "age": "", "era": "", "class": "", "occupation": "",
		"personality": []string{}, "traits": []string{},
	}
	out["gender"] = normalizeGender(strOf(in["gender"]))
	out["age"] = normalizeAge(strOf(in["age"]))
	out["era"] = limitField(strOf(in["era"]), 40)
	out["class"] = limitField(strOf(in["class"]), 40)
	out["occupation"] = limitField(strOf(in["occupation"]), 40)
	out["personality"] = cleanTags(clipList(stringsOfAny(in["personality"]), 40, 6))
	out["traits"] = cleanTags(clipList(stringsOfAny(in["traits"]), 40, 5))
	return out
}

func normalizeGender(s string) string {
	s = strings.TrimSpace(s)
	switch {
	case strings.Contains(s, "女"), strings.Contains(s, "girl"), strings.Contains(s, "female"):
		return "女"
	case strings.Contains(s, "男"), strings.Contains(s, "boy"), strings.Contains(s, "male"):
		return "男"
	}
	return ""
}

// normalizeAge 把「8」「8岁」补成「儿童（8岁）」；已经是「儿童（8岁）」这类直接留用。
func normalizeAge(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// 允许「8」「8岁」「（8岁）」这类只有年龄数字的写法，其余当文本处理。
	num, seen, pure := 0, false, true
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			num = num*10 + int(r-'0')
			seen = true
		case r == '岁' || r == ' ' || r == '（' || r == '）' || r == '(' || r == ')':
			// 单位与括号忽略
		default:
			pure = false
		}
		if !pure {
			break
		}
	}
	if !pure || !seen || num <= 0 || num > 130 {
		// 不是纯年龄：当作模型已经给了阶段或完整写法，限长后直接用。
		return limitField(s, 40)
	}
	stage := "青年"
	switch {
	case num <= 3:
		stage = "幼儿"
	case num <= 12:
		stage = "儿童"
	case num <= 17:
		stage = "少年"
	case num <= 30:
		stage = "青年"
	case num <= 45:
		stage = "中年"
	case num <= 60:
		stage = "中老年"
	default:
		stage = "老年"
	}
	return stage + "（" + itoaStr(num) + "岁）"
}

func limitField(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

func clipList(list []string, maxLen, maxCount int) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		s = limitField(s, maxLen)
		if s == "" {
			continue
		}
		out = append(out, s)
		if len(out) >= maxCount {
			break
		}
	}
	return out
}
