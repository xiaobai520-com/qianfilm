package provider

import (
	"encoding/json"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
)

// 本文件 1:1 移植原项目 public/prompt-core.js + prop-core.js + appearance-core.js
// + continuity-core.js + shot-assets-core.js 中「图片/视频提示词组装」相关逻辑。
// 浏览器预览与 provider 请求使用同一套 prompt 组装，保证出图/出视频的提示词
// 与原项目完全一致（而不是之前简化成「角色：描述」一行）。

// directionFields 对齐 prompt-core.js 的 directionFields（不含 sound，图片/视频各自筛选）。
var directionFields = [][2]string{
	{"action", "动作节奏"},
	{"emotion", "表演与情绪"},
	{"lighting", "光线与色彩"},
	{"sound", "环境声与音效"},
	{"avoid", "避免出现"},
}

const characterClothing = "若穿上衣与长裤，裤腰保持在自然腰部，上衣覆盖胸腹、下摆与裤腰边界清晰；不能把裤腰抬到胸口或腋下。"
const characterStructure = "角色结构与服装：按角色设定保持完整的头颈、肩胸、腰腹和四肢，躯干不能压缩、拉伸或与他人融合。" + characterClothing + "动作中保持身体结构和衣服部件稳定。"

// ---- appearance-core.js ----

var appearanceFields = []string{"image", "versions", "imageLayout", "imagePrompt", "source"}

// appearanceAsset 对齐 appearanceAsset(asset,id)：把角色资产投影到指定造型的
// image/versions/imageLayout/imagePrompt/source，并把造型 description 拼进资产描述。
func appearanceAsset(asset map[string]any, id string) map[string]any {
	if strOf(asset["kind"]) != "character" {
		return asset
	}
	looks := appearancesOf(asset)
	var look map[string]any
	if id != "" {
		for _, l := range looks {
			if strOf(l["id"]) == id {
				look = l
				break
			}
		}
	} else {
		active := strOf(asset["activeAppearanceId"])
		if active == "" {
			active = "initial"
		}
		for _, l := range looks {
			if strOf(l["id"]) == active {
				look = l
				break
			}
		}
		if look == nil && len(looks) > 0 {
			look = looks[0]
		}
	}
	if look == nil {
		return asset
	}
	out := map[string]any{}
	for k, v := range asset {
		out[k] = v
	}
	for _, f := range appearanceFields {
		out[f] = look[f]
	}
	baseDesc := strOf(asset["description"])
	// 「形象描述」是单独写给画面看的文字（资产弹窗里可单独编辑）：有它时并进
	// 描述末尾，这样出图、分镜、视频三条链路都自动带上，不用各写一遍。
	visualDesc := strOf(asset["visualDescription"])
	lookDesc := strOf(look["description"])
	lookName := strOf(look["name"])
	parts := []string{baseDesc}
	if visualDesc != "" && visualDesc != baseDesc {
		parts = append(parts, visualDesc)
	}
	if lookDesc != "" && lookDesc != baseDesc {
		// 造型说明与资产说明一模一样时不再重复拼一遍。
		// 真实数据里很常见（用户改主描述时把造型说明一起改了），
		// 老写法会把同一段话拼两次，模型容易把它当成「两个不同的要求」。
		parts = append(parts, "造型「"+lookName+"」："+lookDesc)
	}
	out["description"] = joinNonEmpty("\n", parts...)
	return out
}

// appearancesOf 对齐 appearances(asset)：非角色返回空；角色返回 appearances 或
// 用资产自身字段合成的「初始造型」。
func appearancesOf(asset map[string]any) []map[string]any {
	if strOf(asset["kind"]) != "character" {
		return nil
	}
	if apps, ok := asset["appearances"].([]any); ok && len(apps) > 0 {
		out := make([]map[string]any, 0, len(apps))
		for _, a := range apps {
			if am, ok := a.(map[string]any); ok {
				out = append(out, am)
			}
		}
		return out
	}
	return []map[string]any{{
		"id":          "initial",
		"name":        "初始造型",
		"description": "",
		"image":       strOf(asset["image"]),
		"versions":    asset["versions"],
		"imageLayout": func() string {
			if v := strOf(asset["imageLayout"]); v != "" {
				return v
			}
			return "portrait"
		}(),
		"imagePrompt": strOf(asset["imagePrompt"]),
		"source":      strOf(asset["source"]),
	}}
}

// ---- prop-core.js ----

// propVisualDescription 对齐 propVisualDescription(asset)：道具只保留无歧义的
// 物体属性，剔除叙事性的人/手/环境/灯光等描述。
func propVisualDescription(asset map[string]any) string {
	return normalizeProfileKeys(propVisualDescriptionRaw(asset))
}

func propVisualDescriptionRaw(asset map[string]any) string {
	kind := strOf(asset["kind"])
	// 场景也有独立的「形象描述」：剧本里的场景小传会写剧情用途（谁在这里干了什么），
	// 那些字进画面提示词只会让模型往空镜里塞人。有单独的场景外观描述就用它。
	if kind == "scene" {
		if v := strings.TrimSpace(strOf(asset["visualDescription"])); v != "" {
			return v
		}
	}
	if kind != "prop" {
		return strOf(asset["description"])
	}
	if strings.TrimSpace(strOf(asset["visualDescription"])) != "" {
		return strings.TrimSpace(strOf(asset["visualDescription"]))
	}
	desc := strOf(asset["description"])
	parts := strings.FieldsFunc(desc, func(r rune) bool {
		return r == '。' || r == '；' || r == ';' || r == '\n'
	})
	var keep []string
	for _, s := range parts {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if propNoiseRe.MatchString(s) {
			continue
		}
		keep = append(keep, s)
	}
	return truncate(strings.Join(keep, "；"), 4000)
}

// appearanceFreeDescription 在「已有首帧/参考图定妆」时，把资产文字描述里的
// 外貌词整段剔除，只留下身份、性格、说话习惯这类不影响长相的信息。
//
// 为什么不是只写一句"请忽略外貌词"：实测（2026-11-14）首帧完全正确，
// 但提示词里"体格高大壮实、圆脸、鼻子微塌、旗头歪斜"分别出现在资产身份设定、
// 子镜头出场资产、角色与场景设定三处，模型照样按文字把精瘦青年捏成圆脸胖子，
// 还凭空加了首帧没有的旗头发髻。叮嘱是"减法"，模型经常减不干净；
// 干脆不提供这些词才是可靠做法。
// 2026-11-17 修正：发型 / 发色不再属于「必须剔除的外貌词」。
// 用户口径是「形象描述里写到了的，就用我写的」——「头发盘起，红色头发」是造型，
// 不是长相；把它当外貌词删掉，用户就永远改不动头发。现在这里只剔
// 脸/五官/肤色/胡须/体格/年龄，头发交由提示词正文明说（见 lookFromMainInstruction）。
func appearanceFreeDescription(asset map[string]any) string {
	raw := strOf(asset["description"])
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	// 按句切分，再对命中的句子按逗号切一层。
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '。' || r == '；' || r == ';' || r == '\n'
	})
	var keep []string
	for _, s := range parts {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		// 「造型「粗布围裙」：…」这一行是**服装**信息，参考图里穿的就是这身，
		// 必须保留。前缀里的「造型」二字会命中外貌词表，所以先把前缀摘出来，
		// 只过滤冒号后面的子句。
		prefix := ""
		if m := lookPrefixRe.FindString(s); m != "" {
			prefix = m
			s = strings.TrimSpace(strings.TrimPrefix(s, m))
		}
		if s == "" {
			continue
		}
		// 整句命中就整句丢，会把「洗得发白的粗布围裙，内衬素色短衣，头发挽起
		// 略显凌乱，手臂露出」里的服装一起删掉 —— 只剔描述长相的子句。
		subs := splitByComma(s)
		kept := make([]string, 0, len(subs))
		for _, sub := range subs {
			if appearanceWordRe.MatchString(sub) {
				continue
			}
			// 服装子句只剥朝代前缀，不能整句删。
			//
			// 「清代侍卫甲服」里其实只有「清代」两字有先验风险，
			// 整子句丢掉会把「甲服」这件衣服一起删了 —— 衣服正是参考图管不到、
			// 必须靠文字说清的部分。剥成「侍卫甲服」就够：模型知道是什么款式，
			// 但拿不到「清代」这个会激活标准长相的锚点。
			if garmentWordRe.MatchString(sub) {
				if stripped := strings.TrimSpace(dynastyPrefixRe.ReplaceAllString(sub, "")); stripped != "" {
					kept = append(kept, stripped)
				}
				continue
			}
			// 纯身份/朝代标签整句剔掉。
			//
			// 2026-11-16 用户第二次投诉（皇上参考图「还是不一样」）复查发现：
			// 「清代皇帝」不在外貌词表里，所以逐字留了下来，而模型对这四个字的
			// 先验极强 —— 直接画出清宫剧标准皇帝脸（瘦长脸、细眼、三绺须），
			// 把参考图里那张方脸浓眉的脸整个盖掉。
			// 更糟的是旧版提示词末尾那句反例又写了一遍「清代皇帝」，等于提示两次。
			//
			// 所以：只要这个角色有参考图，身份/朝代标签不许出现在文字里。
			// 角色名（皇上）仍留在标签上让模型认人，但长相只能从图里取。
			if identityPriorRe.MatchString(sub) {
				continue
			}
			kept = append(kept, sub)
		}
		body := strings.Join(kept, "，")
		if body == "" {
			continue
		}
		keep = append(keep, prefix+body)
	}
	return normalizeProfileKeys(strings.Join(keep, "；"))
}

// lookPrefixRe 摘出「造型「名字」：」这一层服装前缀。
var lookPrefixRe = regexp.MustCompile(`^造型「[^」]*」：`)

// ---- 结构化角色资料 → 提示词 ----

// profileFieldLabels 对应资产弹窗里那五格资料，顺序即提示词里的顺序。
var profileFieldLabels = [][2]string{
	{"gender", "性别"},
	{"age", "年龄"},
	{"era", "时代"},
	{"class", "阶层"},
	{"occupation", "职业"},
}

// profileKeyLabels 英文资料字段名 → 中文标签。
//
// 为什么需要这一层（用户 2026-11-18 反馈原文）：
//
//	gender：女；age：青年（约26岁）；era：当代中国；class：城市中产，遭遇家族企业危机；
//	occupation：公司负责人（公司濒临倒闭）；personality：倔强、自尊心强、隐忍；
//	traits：身形纤瘦挺拔，黑长直发… ——「为啥是英文啊」
//
// 这些字段名是**给程序看的 key**，模型识别资产时被要求按这个结构输出，
// 它有时会把「gender：女；age：…」整串当成人设文字写进 description / visualDescription，
// 于是一路进到提示词和界面。用户看到的是一行英文 key，完全不像人话。
//
// 处理：凡是搜索到「英文 key + 冒号」，一律换成中文标签（值不动）。
// 只替换**字段名**，不删任何内容 —— 换个标签读起来就是正常中文人设。
var profileKeyLabels = [][2]string{
	{"gender", "性别"},
	{"age", "年龄"},
	{"era", "时代"},
	{"class", "阶层"},
	{"occupation", "职业"},
	{"personality", "性格"},
	{"traits", "固定辨识特征"},
}

// profileKeyPrefixRe 匹配「英文 key + 中/英文冒号」，要求前面是行首或分隔符，
// 免得把 `vintage：`、`package：` 这种正常英文词误当字段名。
var profileKeyPrefixRe = regexp.MustCompile(
	`(?i)(^|[\n；;。，,、|｜(（\s])` +
		`(gender|age|era|class|occupation|personality|traits)\s*[:：]`)

// normalizeProfileKeys 把文本里的英文字段名换成中文标签。
func normalizeProfileKeys(text string) string {
	if text == "" {
		return text
	}
	if !profileKeyPrefixRe.MatchString(text) {
		return text
	}
	label := map[string]string{}
	for _, f := range profileKeyLabels {
		label[f[0]] = f[1]
	}
	return profileKeyPrefixRe.ReplaceAllStringFunc(text, func(m string) string {
		lower := strings.ToLower(m)
		for _, f := range profileKeyLabels {
			if strings.Contains(lower, f[0]) {
				// 保留原分隔符前缀，只换 key + 冒号。
				prefix := m[:strings.Index(lower, f[0])]
				return prefix + label[f[0]] + "："
			}
		}
		return m
	})
}

// assetProfileText 把结构化资料拼成一行，附在角色名后面进提示词。
//
// 为什么要单独成函数：这些字段是**逐项**写死的，模型不需要从长段小传里
// 自己抓「他多大、干什么的」。实测同一份小传，写成「年龄 儿童（8岁）」时
// 模型稳定按 8 岁画；混在两百字简介里时经常飘成十来岁的少年。
//
// withTraits 控制「固定辨识特征」是否参与：
//   - 出形象图（还没有图，文字就是唯一依据）→ true，全部特征写进去；
//   - 有参考图/首帧的镜头 → false，只保留非面部特征（见 appearanceFreeTraits）。
func assetProfileText(asset map[string]any, withTraits bool) string {
	if strOf(asset["kind"]) != "character" {
		return ""
	}
	var parts []string
	// profile 既可能是 map[string]any（内存里构建出来的），也可能是
	// map[string]string / domain.AssetProfile 序列化后的形态。统一走 profileMapOf，
	// 否则会出现「库里明明有性别年龄、提示词却一个字都没有」的静默丢失。
	profile := profileMapOf(asset["profile"])
	for _, f := range profileFieldLabels {
		if v := strings.TrimSpace(profile[f[0]]); v != "" {
			parts = append(parts, f[1]+" "+normalizeProfileKeys(v))
		}
	}
	if tags := cleanTags(stringsOfAny(asset["personality"])); len(tags) > 0 {
		for i := range tags {
			tags[i] = normalizeProfileKeys(tags[i])
		}
		parts = append(parts, "性格 "+strings.Join(tags, "、"))
	}
	traits := stringsOfAny(asset["traits"])
	if !withTraits {
		traits = appearanceFreeTraits(traits)
	}
	if tags := cleanTags(traits); len(tags) > 0 {
		for i := range tags {
			tags[i] = normalizeProfileKeys(tags[i])
		}
		parts = append(parts, "固定辨识特征 "+strings.Join(tags, "、"))
	}
	return strings.Join(parts, "；")
}

// toAnyMap 把任意结构体/map 转成 map[string]any（走 JSON，字段名按 json tag）。
func toAnyMap(v any) (map[string]any, bool) {
	raw := mustJSON(v)
	if raw == "" || raw == "null" {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, false
	}
	return m, true
}

// profileMapOf 把任意形态的 profile 值读成 map[string]string。
//
// 三种真实来源：
//  1. map[string]any（provider 内部组装、JSON 反序列化）；
//  2. domain.AssetProfile（落库结构，经 mustJSON 后也许仍是 struct）；
//  3. map[string]string（单元测试 / 手写）。
//
// 早先只认第 1 种，第 2、3 种会让五项资料**静默丢失**（提示词里没有性别年龄），
// 而且不报错、没人发现 —— 属于最坏的一类 bug。
func profileMapOf(v any) map[string]string {
	out := map[string]string{}
	switch p := v.(type) {
	case map[string]any:
		for _, f := range profileFieldLabels {
			if s := strings.TrimSpace(strOf(p[f[0]])); s != "" {
				out[f[0]] = s
			}
		}
	case map[string]string:
		for _, f := range profileFieldLabels {
			if s := strings.TrimSpace(p[f[0]]); s != "" {
				out[f[0]] = s
			}
		}
	case nil:
		return out
	default:
		// struct（domain.AssetProfile 等）：转成 map 再取。
		if m, ok := toAnyMap(v); ok {
			for _, f := range profileFieldLabels {
				if s := strings.TrimSpace(strOf(m[f[0]])); s != "" {
					out[f[0]] = s
				}
			}
		}
	}
	return out
}

// appearanceFreeTraits 剔掉「靠参考图才能保证、写出来反而会重画」的特征。
//
// 「被阳光晒得通红的小圆脸」这种标志，参考图里已经有了；再写一遍等于给了
// 模型一个按文字重画脸的理由 —— 与 appearanceFreeDescription 同一条铁律。
// 服装/配件/随身物件类的标志保留：那是图里容易被裁掉、模型又必须知道的部分。
func appearanceFreeTraits(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if appearanceWordRe.MatchString(t) && !garmentWordRe.MatchString(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// cleanTags 去空白、去重。
func cleanTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// joinProfile 把名字、描述和资料拼成「名字：描述；设定期：…」一行。
func joinProfile(name, text, profile string) string {
	line := name + "：" + normalizeProfileKeys(text)
	if profile != "" {
		line += "；设定期：" + profile
	}
	return line
}

// splitByComma 按中英文逗号切子句，保留非空项。
func splitByComma(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '，' || r == ',' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// appearanceWordRe 命中「脸 / 五官」—— 只有这一类在有参考图时被剔除。
//
// 2026-11-17 用户定稿口径（原话）：
// 「他这个参照图是参照脸部和五官啊，其他的在我写的形象描述里面」
// 即：**参考图只负责脸和五官；肤色、皮肤、胡须、发型、发色、体格、年龄，
// 用户写了的全部按描述执行，一个字都不许删。**
//
// 早期版本还剔「体格/身材/肤色/胡须/年龄」，出发点是不让文字盖掉参考脸；
// 但那样用户写的「肤色很差劲」「头发盘起」永远进不了提示词，等于描述写了白写。
// 现在边界收窄：脸型和五官（会长成另一个人的部分）听参考图，其余听描述。
//
// 必须用多字词而不是单字：单字「面」会误伤「场面」「见面」，「眼」会把
// 「眼神夸张自信」这种该保留的表演情绪一起删掉。
var appearanceWordRe = regexp.MustCompile(`脸型|圆脸|方脸|长脸|脸长|脸圆|瓜子脸|肥头大耳|五官|眉眼|眉毛|眉形|浓眉|粗眉|细眉|双眼皮|单眼皮|眼睛|小眼|大眼|细眼|鼻子|鼻梁|唇形|嘴唇|面孔|面部|面容|容貌|长相|相貌`)

var propNoiseRe = regexp.MustCompile(`人物|男孩|女孩|男士|女士|母亲|父亲|孩子|主角|手持|手里|双手|手指|握着|拿着|坐在|放在|摆在|桌上|夜市|庭院|房间|屋内|屋外|背景|镜头|剧情|象征|回忆|灯光|月光|阳光|黄昏|夜晚|窗边`)

// identityPriorRe 命中「朝代 / 身份」这类一写出来就会画出标准脸」的标签。
//
// 2026-11-16 用户第二次投诉「皇上参考图还是不一样」，复查真实提示词发现：
// 皇上资产 description 是「清代皇帝，表面威严庄重，实则对西洋花样充满好奇；
// 中年男子，面容端正，长须，…」。外貌词表把「中年男子/面容端正/长须」剔干净了，
// 但「清代皇帝」原样留了下来 —— 模型对这四个字的先验极强，直接画出清宫剧
// 标准皇帝脸（瘦长脸、细眼、三绺须），把参考图里那张方脸浓眉的脸整个盖掉。
// 更糟的是尾部那句反例又写了一遍「不得套用『清代皇帝』这类长相」，等于提示两次。
//
// 只在「有参考图」时生效（appearanceFreeDescription 的调用方保证这一点）。
// 角色名（皇上）不进这个正则：标签上仍然写着「皇上（参考图3）」，模型知道这是谁，
// 但长相只能从图里取。服装（龙袍/朝冠）也照样保留 —— 那正是图管不住的部分。
var identityPriorRe = regexp.MustCompile(`(?:清|明|唐|宋|元|汉|秦|隋|晋|魏|民国|古代|现代|当代|未来)(?:朝|代)?(?:皇帝|皇上|皇后|太后|贵妃|王爷|格格|公主|太子|太监|宫女|大臣|将军)|皇帝|皇上|皇后|太后|贵妃|太监|宫女|王爷|格格|酋长|国王|王子|公主`)

// ageLabelRe 命中「中年男子 / 五十来岁的老人 / 年轻的姑娘」这类**年龄+性别**标签。
//
// 2026-11-16 第三轮排查的最后一处真问题（镜头 02c8fde7…，皇上便服夜访吃香蕉）：
// 资产描述已经彻底脱敏了，但**镜头自己的 description** 里写着
// 「一位穿深色便服长袍、头戴便帽的中年男子在矮桌前坐下」。
// 这句话同时出现在三处 —— 图片的「画面：」、视频的「画面：」、staging 时间轴末尾 ——
// 而「中年男子」正是标准皇帝脸最直接的年龄锚点（四十来岁、方脸、三绺须）。
//
// 所以叙事文字也要过一遍：只摘掉年龄/性别标签本身，保留句子其余部分
// （「…穿深色便服长袍、头戴便帽的____在矮桌前坐下」→ 改成「人物」），
// 不能整句删 —— 那是一句有效的场面调度。
var ageLabelRe = regexp.MustCompile(`(?:青壮年|中青年|中年|老年|青年|壮年|年轻|年迈|苍老|年幼)\s*的?\s*` +
	`(?:男子|男人|男性|男童|女子|女性|妇人|女人|老人|人士|男孩|女孩|孩童)`)

// narrativeAppearanceFree 把镜头描述里的年龄/性别长相锚点换成中性词。
//
// 只在「本镜有角色参考图」时调用：没有参考图时必须保留完整描述，
// 否则画面里会出现一个谁都没设定过的人（见 appearanceFreeDescription 的注释）。
func narrativeAppearanceFree(desc string, hasCharacterRef bool) string {
	if desc == "" {
		return desc
	}
	// 英文字段名无论有没有参考图都要中文化 —— 那是给程序看的 key，
	// 出现在画面描述里只会变成「画一行 gender：女」这种脏东西。
	desc = normalizeProfileKeys(desc)
	if !hasCharacterRef {
		return desc
	}
	out := ageLabelRe.ReplaceAllString(desc, "人物")
	// 替换后可能撞出「人物人物」或「一位人物人物」，收一下。
	for strings.Contains(out, "人物人物") {
		out = strings.ReplaceAll(out, "人物人物", "人物")
	}
	// 「中年男子」被换成「人物」后，原来的「一位」还在，读起来是通的
	// （「一位穿深色便服长袍…的人物」）。只把叠字和病句收干净。
	out = strings.ReplaceAll(out, "的 人物", "的人物")
	out = strings.ReplaceAll(out, "人物 在", "人物在")
	return out
}

// shotHasCharacterRef 判断这一镜有没有「带图的角色资产」。
// 图片/视频/时间轴三处的叙事脱敏都以它为开关。
func shotHasCharacterRef(project, shot map[string]any) bool {
	for _, a := range selectedReferences(project, shot) {
		if strOf(a["kind"]) == "character" {
			return true
		}
	}
	return false
}

// garmentWordRe 判断子句是不是在讲**衣服**。
// 服装必须保留（参考图里穿的就是这身，且导演要能靠文字确认款式），
// 但它常常顶着朝代前缀（「清代侍卫甲服」），那句前缀得剥掉。
var garmentWordRe = regexp.MustCompile(`服|袍|褂|衫|衣|裙|裤|甲|冠|帽|靴|鞋|带|裳|巾|披风|马褂|围裙`)

// dynastyPrefixRe 剥掉服装前面的朝代/民族限定词，只留款式名。
// 「清代侍卫甲服」→「侍卫甲服」，「明黄色龙袍」不受影响（黄色不是朝代）。
var dynastyPrefixRe = regexp.MustCompile(`(?:清朝|清代|清式|明朝|明代|明式|唐代|唐式|宋代|宋式|元代|元式|汉代|汉式|秦代|民国|古代|现代|当代)`)
var screenPropRe = regexp.MustCompile(`^(?:智能|触屏|移动)?手机(?:[（(].*)?$|智能电话|平板电脑|电视(?:机)?$`)

func isScreenProp(asset map[string]any) bool {
	return screenPropRe.MatchString(strOf(asset["name"]))
}

// propImageDescription 对齐 propImageDescription(asset)：屏幕类道具把屏幕内容
// 替换为「简洁抽象界面占位」，避免把剧情里的聊天/新闻文字画进设定图。
func propImageDescription(asset map[string]any) string {
	desc := propVisualDescription(asset)
	if isScreenProp(asset) {
		desc = propScreenRe.ReplaceAllString(desc, "屏幕以简洁抽象界面占位")
	}
	return desc
}

var propScreenRe = regexp.MustCompile(`(?:屏幕(?:显示|亮起)[^，。；;\n]*|(?:显示|呈现)(?:文字|文本|聊天|新闻)[^，。；;\n]*)`)

// propShapeInstruction 对齐 propShapeInstruction(asset)：手机等道具的长宽比指令。
func propShapeInstruction(asset map[string]any) string {
	if strOf(asset["kind"]) != "prop" {
		return ""
	}
	details := strings.Join([]string{
		strOf(asset["name"]), strOf(asset["visualDescription"]), strOf(asset["imagePrompt"]),
	}, " ")
	explicit := propExplicitRe.MatchString(details)
	phone := propPhoneRe.MatchString(strOf(asset["name"]))
	lines := []string{"物体自身的长宽厚比例按真实物件保持稳定，画布宽高比不代表物体的比例；通过留白容纳完整物体，不挤压、拉宽或增厚主体。"}
	if phone && !explicit {
		lines = append(lines, "普通手持智能手机机身应为细长竖向矩形，正面高度约为宽度的2倍，机身纤薄、边框窄、圆角适度。不要方胖、鼓胀、厚重或玩具化；画风只影响笔触和材质表现，不改变机身结构。")
	} else {
		lines = append(lines, "用户已明确指定的尺寸、结构或特殊造型优先。")
	}
	if isScreenProp(asset) {
		lines = append(lines, "道具参考图只固定硬件外观，屏幕用纯色或抽象界面线块占位，不绘制可读聊天记录、新闻字样、游戏人物或剧情场景壁纸；不要把屏幕内容变成额外主体。")
	}
	return strings.Join(lines, "\n")
}

var propExplicitRe = regexp.MustCompile(`玩具|夸张|方形|大哥大|翻盖|折叠|古董|复古|厚度|比例|长宽|高宽|\d\s*[:：×x]\s*\d|毫米|厘米|\b(?:mm|cm)\b`)
var propPhoneRe = regexp.MustCompile(`^(?:智能|触屏|移动)?手机(?:[（(].*)?$|智能电话`)

// ---- continuity-core.js ----

var continuityFields = [][2]string{
	{"scene", "场景标识"},
	{"lighting", "固定光线"},
	{"props", "固定道具"},
	{"start", "开场状态"},
	{"end", "结束状态"},
	{"change", "变化原因"},
}

// continuityPrompt 对齐 continuityPrompt(project,shot)。
func continuityPrompt(project map[string]any, shot map[string]any) string {
	c := continuitySettings(shot["continuity"])
	hasAny := false
	for _, v := range c {
		if v != "" {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return ""
	}
	previous := previousShotOf(project, shot)
	var p map[string]string
	if previous != nil {
		p = continuitySettings(previous["continuity"])
	}
	same := c["scene"] != "" && c["scene"] == p["scene"]
	lines := []string{"逐镜连续性约束（固定设定优先于参考图中的偶然光线和道具）："}
	for _, f := range continuityFields {
		if c[f[0]] != "" {
			lines = append(lines, f[1]+"："+c[f[0]])
		}
	}
	if same && p["end"] != "" {
		lines = append(lines, "紧接上一镜的结束状态："+p["end"])
	}
	lines = append(lines, "只发生本镜描述的变化；不要让灯自行亮灭、道具变形、增减或瞬间换位。")
	return strings.Join(lines, "\n")
}

func continuitySettings(value any) map[string]string {
	out := map[string]string{}
	m, ok := value.(map[string]any)
	if !ok {
		return out
	}
	for _, f := range continuityFields {
		if s, ok := m[f[0]].(string); ok {
			out[f[0]] = strings.TrimSpace(s)
		}
	}
	return out
}

func previousShotOf(project map[string]any, shot map[string]any) map[string]any {
	eps, _ := project["episodes"].([]any)
	shotID := strOf(shot["id"])
	for _, e := range eps {
		em, _ := e.(map[string]any)
		shots, _ := em["shots"].([]any)
		for i, s := range shots {
			sm, _ := s.(map[string]any)
			if strOf(sm["id"]) == shotID && i > 0 {
				if prev, ok := shots[i-1].(map[string]any); ok {
					return prev
				}
			}
		}
	}
	return nil
}

// ---- shot-assets-core.js（仅 prompt 组装需要的部分）----

// associatedAssets 对齐 associatedAssets(project,shot)：返回镜头关联的入镜资产。
func associatedAssets(project map[string]any, shot map[string]any) []map[string]any {
	ids := resolvedAssetIDs(project, shot)
	assets := eligibleAssets(project)
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	var out []map[string]any
	for _, a := range assets {
		if set[strOf(a["id"])] {
			out = append(out, a)
		}
	}
	return out
}

func eligibleAssets(project map[string]any) []map[string]any {
	raw, _ := project["assets"].([]any)
	var out []map[string]any
	for _, a := range raw {
		am, _ := a.(map[string]any)
		if am == nil {
			continue
		}
		if archived, _ := am["archived"].(bool); archived {
			continue
		}
		if strOf(am["kind"]) == "voice" {
			continue
		}
		out = append(out, am)
	}
	return out
}

func resolvedAssetIDs(project map[string]any, shot map[string]any) []string {
	if refs, ok := shot["referenceAssetIds"].([]any); ok {
		out := make([]string, 0, len(refs))
		for _, r := range refs {
			if s, ok := r.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	if assoc, ok := shot["assetAssociations"].(map[string]any); ok {
		if ids, ok := assoc["ids"].([]any); ok {
			out := make([]string, 0, len(ids))
			for _, id := range ids {
				if s, ok := id.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
	}
	// 简化回退：用 shot.assetIds。
	if ids, ok := shot["assetIds"].([]any); ok {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			if s, ok := id.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// ---- prompt-core.js ----

// AssetPrompt 对齐 assetPrompt(asset,project)：组装资产设定图的提示词。
// 传空字符串表示按「当前造型」出图（原版 image-target-core 的 imageTargetAsset(asset,undefined)
// → appearanceAsset(asset,id||activeAppearance(asset).id)）。
func AssetPrompt(asset map[string]any, project map[string]any) string {
	return AssetAppearancePrompt(asset, project, "")
}

// AssetAppearancePrompt 按指定造型出图（原版 imageTargetAsset(asset,id) → appearanceAsset(asset,id)）。
// lookID 为空时回落当前造型。子形象（第二套以后的造型）必须走这里，否则
// appearanceAsset(asset,"") 永远投影到 activeAppearance —— 批量生成子形象会全部
// 覆盖到同一张图，用户看到的还是主形象。
func AssetAppearancePrompt(asset map[string]any, project map[string]any, lookID string) string {
	return assetAppearancePrompt(asset, project, lookID, false, "")
}

// ProjectCharacterPrompt uses the selected layout and official template snapshot.
// A selected template owns the composition; the built-in four-panel framing is
// only a fallback for projects that never picked one.
func ProjectCharacterPrompt(asset, project map[string]any, lookID string, fromMain bool) string {
	return assetAppearancePrompt(asset, project, lookID, fromMain, ProjectCharacterLayout(project))
}

func ProjectCharacterLayout(project map[string]any) string {
	switch strOf(project["characterTemplateId"]) {
	case "":
		return "turnaround"
	case "portrait":
		return "portrait"
	}
	if strings.TrimSpace(strOf(project["characterTemplatePrompt"])) != "" {
		return "template"
	}
	return "turnaround"
}

// lookFromMainInstruction 「AI 识别子图」的核心约束。
//
// 2026-11-17 用户最终口径（原话）：
// 「他这个参照图是参照脸部和五官啊，其他的在我写的形象描述里面」
//
// 即边界只有一条：**参考图只管脸和五官；其余一切以形象描述为准。**
// 中途还试过「发型发色听描述、肤色听参考图」「脸五官肤色听参考图、发型听描述」，
// 都是在替用户猜哪句话重要 —— 猜错一次就重画一次。现在不再猜：
// 剔除表里只剩脸/五官，描述写了的全部原样进提示词。
//
// 旧版写的是「脸型、五官、肤色、发际与发型发色一律照参考图」，并且只允许
// 「更换服装、配饰、姿态或视角」—— 于是用户写「头发盘起，红色头发」「肤色很差劲」，
// 模型全按参考图原样画，用户看到的是「我写的没执行」。
const lookFromMainInstruction = "参考图是本角色的主图，图中人物就是本角色本人：脸型、五官一律照参考图，不要按文字重新想象一张脸，也不要把主图里的人物换成另一个人。" +
	"这套造型的其他一切以文字描述为准：描述里写到的（肤色、肤质、发型、发色、胡须、体型、服装、配饰、妆容、姿态等）全部按描述执行，哪怕和参考图不一样也要改；描述里完全没提到的部分，才保持和参考图一致。" +
	"人物身份特征保持不变。"

// lookFromMainStyleInstruction 「AI 识别子图」的画风约束。
//
// 这条是 2026-11-16 用户带截图投诉后补的：原实现照旧拼了 `画风：<project.style>`，
// 项目画风是「2D精致国漫」，而主图是真人照片 —— 于是"以主图定长相"的子图
// 全被画成 2D 三视图，用户看到的原话是"这个原本的主图是真人照，点击就变成了 2d"。
//
// 子图的定义是「同一个人的另一套造型」，不是"同一个角色的另一种画风"：
// 写实度、材质、光比、色彩基调这些属于**这个人这张图**的属性，必须跟着主图走。
// 所以这里既不写项目画风，还要显式禁止模型自行改成动漫/插画/3D。
const lookFromMainStyleInstruction = "画风严格跟随参考图：保持与参考图相同的写实度、材质质感、光照方向与色彩基调；" +
	"参考图是实拍照片就必须仍是实拍照片，参考图是三渲二就仍是三渲二。禁止改成动漫、国漫、插画、2D 平涂、3D 渲染或卡通风格，也不要加滤镜、调色或换背景。"

// lookFromMainSheetInstruction 「AI 识别子图」的排版约束（2026-11-17 用户带截图投诉）。
//
// 症状：主图是「面部特写 + 正/侧/背」四格设定表，让它按同一版式出子形象，
// 生成的是一张**八格图** —— 上排把参考图原样复刻（旧服装），下排才是新造型。
// 用户原话：「我主图是三面图为啥生成出子形象是六面图啊」。
//
// 原因是参考图本身就是一张排版好的设定表，模型把"这张参考图"当成了画面内容的一部分。
// 光靠 framing 里的「横向排列」压不住，必须直说：输出是一张新的、只有一排四格的表，
// 参考图里的格子一格都不要复刻。
const lookFromMainSheetInstruction = "输出是一张新的设定表，横向只有一排四格：从左到右依次是这一版造型的面部特写、正面全身、侧面全身、背面全身。" +
	"参考图里的四格不要复刻、不要另起一排叠在上下，也不要把参考图里那套旧服装画进来；参考图只用来确认长相。" +
	"整张画面里只出现这一套新造型，不要出现第二个人、第二套衣服。"

func assetAppearancePrompt(asset map[string]any, project map[string]any, lookID string, fromMain bool, projectLayout string) string {
	// 主图版式必须在投影到造型**之前**取：appearanceAsset 会把顶层 imageLayout
	// 换成目标造型自己的值，而新建造型默认 portrait。
	//
	// 用户的口径是「主图是三面图，子图也是三面图」——子图的形态跟主图走，
	// 不是跟"这套造型新建时的默认值"走。不这么做，识别出来的子形象永远是一张
	// 单人图，和主图并排放着就像两个人。
	var mainLayout string
	if fromMain && strOf(asset["kind"]) == "character" {
		mainLayout = mainLookLayout(asset)
	}
	asset = appearanceAsset(asset, lookID)
	layout := strOf(asset["imageLayout"])
	if layout == "" {
		layout = "portrait"
	}
	if mainLayout != "" {
		layout = mainLayout
	}
	kind := strOf(asset["kind"])
	if projectLayout != "" {
		layout = projectLayout
	}
	// 选择了后台形象模板时，版式以模板为准：不能再追加内置四格设定表，
	// 否则「脸身分离 / 三视图不带头」这类模板会被后面的固定描述覆盖。
	template := ""
	if projectLayout == "template" {
		template = strings.TrimSpace(strOf(project["characterTemplatePrompt"]))
	}
	style := strOf(project["style"])
	ratio := strOf(project["ratio"])

	var framing string
	if kind == "character" && template != "" {
		framing = "角色形象模板要求：" + template
	} else if kind == "character" && layout == "turnaround" {
		// 左边那张面部特写是给后续取脸用的（见 videoRefText 的「取面部特写那一格」），
		// 不能删。但要防两件事：
		//  1. 模型把参考图（主图本身就是一张「特写+三视图」设定表）原样贴进画面，
		//     于是子形象的图看起来「左边还是主图那个人」；
		//  2. 特写只画旧衣服的领口 —— 换了造型却看不出来。
		framing = "输出一张角色设定表，横向只排一行四格。最左侧是面部特写，右侧依次是同一角色的正面、侧面、背面三个全身视图。" +
			"正面、侧面、背面均从头顶到脚底完整呈现，三个全身视图都保留完整头部，站姿和身高比例一致。若参考图的全身视图缺少头部，依据面部特写和角色描述补齐。" +
			"各个视图的服装、发型、头饰与配饰均按当前造型绘制。面部特写展示完整头部、领口和配饰。每格都是同一个角色，避免拼贴参考图或复刻旧造型。纯净浅灰背景、均匀光照。"
	} else if kind == "character" {
		// 单人图也要防「拼贴」：主图常常是一张多格设定表（左特写 + 正/侧/背），
		// 只写「单人完整形象」压不住模型，它会把参考图当成画面内容照着排一遍，
		// 结果出来两个人并排/面对面对视（2026-11-17 用户截图：主图是四格老太监，
		// 子形象生成出两个老太监对脸）。
		framing = "单幅画面、只画这一个人物：全身完整，清晰面部与服装细节，简洁背景；" +
			"不要并排两个或多个人物，不要把参考图里的多个视角拼贴进同一张图，也不要复刻参考图的排版。"
	} else if kind == "scene" {
		framing = "单幅场景全景，展示空间布局、固定陈设与环境光线，不放入无关人物。"
	} else {
		framing = "单个道具的独立产品设定图：仅展示所命名道具本身，完整轮廓居中，纯净浅灰背景、均匀柔光、材质形状和细节清晰。不要人物、手、身体局部、房间、街道、风景、桌面布景或无关物品；不表现剧情使用过程，不拼贴场景。物件自身的必要部件保持完整。"
	}

	// 空值不拼「画风：。」「画面比例 。」这类残句。
	// 资产中心的资产没有「所属项目」，style / ratio 都是空的；
	// 老写法会拼出「画风：。画面比例 。」，模型会把句号当成有内容，反而干扰判断。
	layoutLine := ""
	if projectLayout != "" {
		layoutLine = "画面采用横向 16:9 构图。"
	} else if layout == "turnaround" {
		layoutLine = "设定表横向构图。"
	} else if ratio != "" {
		layoutLine = "画面比例 " + ratio + "。"
	}

	lines := []string{}
	if fromMain && kind == "character" {
		// 「AI 识别子图」：画风跟着主图走，绝不注入项目画风（见 lookFromMainStyleInstruction）。
		lines = append(lines, layoutLine)
	} else {
		styleLine := ""
		if style != "" {
			styleLine = "画风：" + style + "。"
		}
		lines = append(lines, styleLine+layoutLine)
	}
	if fromMain && kind == "character" {
		// 「AI 识别子图」：主图定长相，文字只负责服装/配饰/姿态。
		// 这里**必须**用 appearanceFreeDescription 而不是 propImageDescription：
		// 后者会把整段 description 原样倒进去，而角色 description 里通常写着
		// 「中年男子，面容端正，长须」这类年龄外貌词 —— 那就是换脸的开关。
		lines = append(lines, joinProfile(strOf(asset["name"]), appearanceFreeDescription(asset), assetProfileText(asset, false)))
	} else {
		// 已经有图时，文字只补「图管不住」的部分：资料照旧写，长相类的标志不写。
		lines = append(lines, joinProfile(strOf(asset["name"]), propImageDescription(asset), assetProfileText(asset, strOf(asset["image"]) == "")))
	}
	if kind == "character" {
		lines = append(lines, characterStructure)
	}
	if fromMain && kind == "character" {
		lines = append(lines, lookFromMainInstruction)
		lines = append(lines, lookFromMainStyleInstruction)
		if layout == "turnaround" && template == "" {
			lines = append(lines, lookFromMainSheetInstruction)
		}
	} else if strOf(asset["image"]) != "" && kind != "prop" {
		lines = append(lines, "保持提供的参考图中的身份与主要特征。")
	}
	if v := strOf(asset["imagePrompt"]); v != "" {
		lines = append(lines, v)
	}
	if s := propShapeInstruction(asset); s != "" {
		lines = append(lines, s)
	}
	lines = append(lines, framing)
	lines = append(lines, "只生成画面，不添加标签、字幕或文字。")
	return strings.Join(compactStrings(lines), "\n")
}

// shotMentionedAssets 从镜头描述里解析出「被提到、但没写进 assetIds」的人物资产，
// 供出图时一并注入身份设定与参考图。
//
// 线上现象（2026-11-14，用户带截图投诉）：同一个项目里，场景「紫禁城宫墙」在描述里
// 出现就会被识别、注入设定并带参考图；而描述里的「Umuwewele」「总管」一个都不注入。
// 两种原因叠加：
//  1. 描述写的是简称（Umuwewele / 总管），资产卡上是全名（Umuwewele Kwembe / 御膳房总管），
//     任何人都按全名去找，必然找不到 → 直接漏掉；
//  2. 分镜 AI 偶发只把「画面主体」写进 assetIds，被俯视/被对话的另一方只出现在描述里
//     （如「总管瞪眼俯视Umuwewele」只关联了总管）。人不在 assetIds 里，
//     参考图和「本镜头资产设定」就都没有他，模型只能照文字凭空捏一个人。
//
// 补齐只发生在**出图/出视频时**，不改写用户数据：分镜还是原来的分镜，
// 只是把描述里已经写明的人物按资产卡还原出来。名册里没有的称呼一律不补（不乱造人）。
func shotMentionedAssets(project map[string]any, shot map[string]any) []map[string]any {
	desc := strOf(shot["description"])
	if strings.TrimSpace(desc) == "" {
		return nil
	}
	associated := associatedAssets(project, shot)
	have := map[string]bool{}
	for _, a := range associated {
		have[strOf(a["id"])] = true
	}
	// 注意：别名表要用**全部角色**去算，而不是只用本镜已关联的角色。
	// 只用已关联角色的话，「宫女甲」与「太监甲」撞出来的「宫女」「太监」这类
	// 共享简称判断会失真，容易把没入镜的人添进来。
	allNames := make([]string, 0, 16)
	for _, a := range eligibleAssets(project) {
		if strOf(a["kind"]) == "character" {
			allNames = append(allNames, strOf(a["name"]))
		}
	}
	aliases := speakerAliasMap(allNames)
	// 称呼 → 归属角色。用于排除「把别的人名的一截当成某人的简称」：
	// 真实数据里资产卡同时有「太监甲」和「老太监」，而「太监」是「老太监」的唯一简称，
	// 描述写「宫女甲和太监甲被香气吸引」时，按「太监」做子串匹配会命中「太监甲」的前两个字，
	// 于是把根本没入镜的「老太监」也注入了参考图。必须按更长的称呼优先占位来消歧。
	scan := newMentionScan(desc, mentionOwnerTable(allNames, aliases))
	// 反查：角色全名 → 它能被叫出来的所有写法（全名 + 唯一简称）。
	// 预先建好，避免对每个角色都把整张别名表遍历一遍。
	namesOf := map[string][]string{}
	for _, a := range allNames {
		if a != "" {
			namesOf[a] = append(namesOf[a], a)
		}
	}
	for alias, owner := range aliases {
		namesOf[owner] = append(namesOf[owner], alias)
	}

	var extra []map[string]any
	for _, a := range eligibleAssets(project) {
		if strOf(a["kind"]) != "character" {
			continue
		}
		id := strOf(a["id"])
		if have[id] {
			continue
		}
		name := strOf(a["name"])
		hit := false
		for _, key := range namesOf[name] {
			if scan.mentions(key, name) {
				hit = true
				break
			}
		}
		if hit {
			have[id] = true
			extra = append(extra, a)
		}
	}
	return extra
}

// mentionOwnerTable 返回「所有可识别称呼 → 归属角色全名」，含全名本身与唯一简称。
func mentionOwnerTable(names []string, aliases map[string]string) map[string]string {
	tbl := make(map[string]string, len(names)+len(aliases))
	for _, n := range names {
		if n != "" {
			tbl[n] = n
		}
	}
	for alias, owner := range aliases {
		tbl[alias] = owner
	}
	return tbl
}

// mentionScan 是「一段描述里谁入了镜」的一次性扫描结果。
//
// 候选称呼按长度降序预排，扫描时从每个位置起按最长匹配前进：
// 这样「太监甲」会整段占位，不会再把前两字「太监」让给「老太监」。
// 候选表与排序只做一次，避免在角色循环里反复重建。
type mentionScan struct {
	runes []rune
	keys  []string          // 长度降序
	tbl   map[string]string // 称呼 → 归属角色
}

func newMentionScan(desc string, tbl map[string]string) *mentionScan {
	keys := make([]string, 0, len(tbl))
	for k := range tbl {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if len([]rune(keys[i])) != len([]rune(keys[j])) {
			return len([]rune(keys[i])) > len([]rune(keys[j]))
		}
		return keys[i] < keys[j]
	})
	return &mentionScan{runes: []rune(desc), keys: keys, tbl: tbl}
}

// mentions 判断 key 这次出现是否属于「画面内入镜」，且必须归属于 owner。
func (s *mentionScan) mentions(key, owner string) bool {
	if key == "" || len(s.runes) == 0 {
		return false
	}
	if o, ok := s.tbl[key]; ok && owner != "" && o != owner {
		return false
	}
	for i := 0; i < len(s.runes); {
		matched := ""
		for _, c := range s.keys {
			n := len([]rune(c))
			if n > 0 && i+n <= len(s.runes) && string(s.runes[i:i+n]) == c {
				matched = c
				break
			}
		}
		if matched == "" {
			i++
			continue
		}
		if matched == key {
			head := string(s.runes[:i])
			if cut := strings.LastIndexAny(head, "，。；;、\n！？"); cut >= 0 {
				head = head[cut+1:]
			}
			if !offscreenLeadRe.MatchString(head) {
				return true
			}
		}
		i += len([]rune(matched))
	}
	return false
}

// offscreenLeadRe 命中「只被提及、并不在画面里」的前导词。
//
// 实际数据里就有反例：`Umu站在大锅前，面对总管方向激动地大声争辩` —— 这一镜只有 Umu
// 入镜（assetIds 与 staging.entries 都只有他）。如果只按「描述里出现了『总管』」补人，
// 就会把一个根本没进画面的人加进参考图和设定里，模型照做就会在画面里画出他。
// 所以朝向类提及要排除；而 `瞪眼俯视Umuwewele`、`指着两人怒吼` 这类同框描写必须保留。
var offscreenLeadRe = regexp.MustCompile(`(?:面对|面向|朝着|朝向|对着|望向|看向|看向|背对)[^\n。；;]{0,10}$`)

// mentionsInFrame 判断 desc 里对某个称呼的出现，是否属于「画面内入镜」。
//
// 逐个出现位置检查：若该称呼紧跟在「面对/朝向/望向…」之后（同一句内、中间无断句），
// 视为画面外提及，跳过这一次继续看后面还有没有同框出现；都没有则不算入镜。
// 宁可漏补（画面里少一个没设定长相的人）也不多补（画面里凭空多一个不该出现的人）。
func mentionsInFrame(desc, key string) bool {
	if key == "" || desc == "" {
		return false
	}
	at := 0
	for {
		i := strings.Index(desc[at:], key)
		if i < 0 {
			return false
		}
		i += at
		// 取称呼之前、最近一个断句之后的部分
		head := desc[:i]
		if cut := strings.LastIndexAny(head, "，。；;、\n！？"); cut >= 0 {
			head = head[cut+1:]
		}
		if !offscreenLeadRe.MatchString(head) {
			return true
		}
		at = i + len(key)
	}
}

// shotLookFallback 补进来的人物没有 appearanceSelections 时，借用本集里「离本镜最近、
// 且选过该角色造型」的镜头所用的造型。
//
// 不借用的话会退回角色的 activeAppearance —— 那是角色卡上「当前造型」，跟本集剧情无关：
// 实际数据里 Umu 的 activeLook 是「清代服装/portrait」，而这一镜在御膳房削土豆，
// 应该是「粗布围裙/turnaround」。造型错了，参考图跟着错，等于补了个人还是不像。
//
// 定位用**数组下标**，不用 shot.index / sourceStart：线上数据里 shot.index 每个镜头都是 0、
// sourceStart 也普遍缺失，按它们算距离会把「最近的镜头」错判成第 0 镜（还在撞墙那一场，
// 于是把「湿透石青旗装」当成本镜造型）。同距离优先前面那一镜（因果上更可能延续）。
func shotLookFallback(project map[string]any, shot map[string]any, assetID string) string {
	eps, _ := project["episodes"].([]any)
	shotID := strOf(shot["id"])
	for _, e := range eps {
		em, _ := e.(map[string]any)
		shots, _ := em["shots"].([]any)
		pos := -1
		for i, s := range shots {
			if sm, ok := s.(map[string]any); ok && strOf(sm["id"]) == shotID {
				pos = i
				break
			}
		}
		if pos < 0 {
			continue
		}
		best := ""
		bestDist := 0
		for i, s := range shots {
			if i == pos {
				continue
			}
			sm, _ := s.(map[string]any)
			sels, ok := sm["appearanceSelections"].(map[string]any)
			if !ok {
				continue
			}
			look := strOf(sels[assetID])
			if look == "" {
				continue
			}
			dist := i - pos
			if dist < 0 {
				dist = -dist
			}
			// 前面那一镜优先：造型变化通常发生在场景切换处，回溯比前瞻更可靠。
			score := dist*2 - 1
			if i < pos {
				score = dist * 2
			}
			if best == "" || score < bestDist {
				best = look
				bestDist = score
			}
		}
		return best
	}
	return ""
}

// ShotImagePrompt 对齐 shotPrompts(project,shot).image：组装镜头首帧/分镜图的提示词。
func ShotImagePrompt(project map[string]any, shot map[string]any) string {
	refs := selectedReferences(project, shot)
	style := strOf(project["style"])
	ratio := strOf(project["ratio"])
	desc := strOf(shot["description"])
	camera := strOf(shot["camera"])

	// 参考图编号：assets id → 第几张图。用于「这一位有参考图，长相不再由文字决定」。
	refIndexOf := make(map[string]int, len(refs))
	for i, a := range refs {
		refIndexOf[strOf(a["id"])] = i + 1
	}

	// 描述里提到却没进 assetIds 的人物：一并注入，否则画面里凭空多出一个陌生人。
	identities := append(associatedAssets(project, shot), shotMentionedAssets(project, shot)...)
	var identityParts []string
	for _, a := range identities {
		// 与参考图同一套解析：手选优先，自动镜头按场次匹配造型。
		lookID := EffectiveLookID(project, shot, strOf(a["id"]))
		aa := appearanceAsset(a, lookID)
		name := strOf(aa["name"])
		if n, ok := refIndexOf[strOf(a["id"])]; ok && n > 0 {
			name += "（参考图" + itoaStr(n) + "）"
		}
		// 与视频侧同一条铁律：只要这个资产**有参考图**，长相就由那张图决定，
		// 文字里不能再出现外貌词。
		//
		// 2026-11-16 线上实据（黑玉双珠第二集乾清宫那镜）：参考图 5 张、编号也对，
		// 但「本镜头资产设定」与「参考图3」两处各写了一遍
		// 「中年男子，面容端正，长须」，成片里的皇上就变成了标准清宫剧皇帝脸 ——
		// 脸型、眉形、须型全跟参考图不是一个人，只有龙袍和朝冠照做了。
		// 文字是「加法」，模型一定会执行；所以有图时必须先把外貌词删掉。
		text := propVisualDescription(aa)
		hasRef := false
		if _, ok := refIndexOf[strOf(a["id"])]; ok && strOf(aa["image"]) != "" {
			text = appearanceFreeDescription(aa)
			hasRef = true
		}
		if text == "" {
			// 描述通篇都是外貌、全被剔空时给一句兜底，不能留个空冒号。
			text = "外貌一律照参考图，不额外描述"
		}
		identityParts = append(identityParts, joinProfile(name, text, assetProfileText(aa, !hasRef)))
	}
	identity := strings.Join(identityParts, "\n")
	if identity == "" {
		identity = "没有明确关联的资产，以镜头画面描述为准，不自行加入其他角色或道具。"
	}

	var refParts []string
	for i, a := range refs {
		text := propVisualDescription(a)
		if strOf(a["kind"]) == "character" {
			text = appearanceFreeDescription(a)
		}
		// 全被剔空时不要留一个空冒号（「参考图3是皇上：。…」）。
		s := "参考图" + itoaStr(i+1) + "是" + strOf(a["name"])
		if strings.TrimSpace(text) != "" {
			s += "：" + text
		}
		if strOf(a["kind"]) == "prop" {
			// 道具描述本身以句号结尾，直接再接一句会变成「…厚约半指。。只提取…」。
			s = strings.TrimSuffix(s, "。") + "。只提取道具本身，不沿用参考图背景、手或人物。"
		} else if strOf(a["kind"]) == "scene" {
			s = strings.TrimSuffix(s, "。") + "。若参考图有多格，只从符合本镜头机位的一格提取空间与陈设。"
		} else if strOf(a["kind"]) == "character" && strOf(a["imageLayout"]) == "turnaround" {
			// 设定表一图多脸，图片模型和视频模型一样会误判成多个人。
			// 但上传的单张正面像也会被标成 turnaround，所以写成条件式而不是断言
			// 「这张就是设定表」—— 断言与实际图不符时，模型会按断言去补出多视图。
			//
			// 2026-11-16：这段原来比视频侧的 videoRefText 弱一档 —— 只说了
			// 「每一张脸都是同一个人」，没有说「该照哪一张」。图片模型于是自己挑，
			// 常常挑到侧面或背面那一格，脸就跟着歪。这里与视频侧对齐成同一句：
			// 明确要求取「面部特写那一格」，并明确禁止「按身份重新想象一张脸」。
			s += "。若参考图为角色设定表，面部特写用于确认身份，正面、侧面、背面用于确认服装和体型；" +
				"长相一律取图中**面部特写那一格**（一般是左侧最大那张脸），照它画脸，不要按设定表的版式复制出多个人，也不要按角色的身份或朝代重新想象一张脸。"
		}
		refParts = append(refParts, s)
	}
	refText := strings.Join(refParts, "\n")

	direction := directionSettingsOf(shot["direction"])
	var dirParts []string
	for _, f := range directionFields {
		if f[0] == "sound" {
			continue
		}
		if direction[f[0]] != "" {
			dirParts = append(dirParts, f[1]+"："+direction[f[0]])
		}
	}
	dirText := strings.Join(dirParts, "\n")

	cont := continuityPrompt(project, shot)

	commonParts := []string{
		"画风：" + style + "。画面比例 " + ratio + "。",
		// 镜头描述是剧本原文，可能自带「中年男子」这类年龄锚点；
		// 有角色参考图时把它换成中性词，否则文字会盖掉参考图的长相。
		"画面：" + narrativeAppearanceFree(desc, shotHasCharacterRef(project, shot)),
		"景别与运镜：" + camera + "。",
		"本镜头资产设定：" + identity,
	}
	if dirText != "" {
		commonParts = append(commonParts, dirText)
	}
	if cont != "" {
		commonParts = append(commonParts, cont)
	}
	hasCharacter := false
	for _, a := range identities {
		if strOf(a["kind"]) == "character" {
			hasCharacter = true
			break
		}
	}
	if hasCharacter {
		commonParts = append(commonParts, characterStructure)
	}
	common := strings.Join(commonParts, "\n")

	imageParts := []string{
		common,
		refText,
		// 「仅提取角色身份、服装和色彩」这句原来是「长相不重要」的意思 ——
		// 它把脸排除在要提取的内容之外，正好和「长相照参考图」相反。改成点名长相。
		"生成一个完整单幅电影分镜，不要拼图、多格、人物三视图、字幕或文字。参考图若为多视图设定表，只提取该角色的长相与这一套造型（服装/发型/配饰）和色彩，不把设定表布局带入镜头。",
		direction["imagePrompt"],
	}
	// 与视频侧同一条铁律：文字是剧本里的想象，参考图是已经定稿的形象。
	// 不写这句，Seedream 会按「体格高大壮实」之类的文字重新捏一张脸，
	// 哪怕参考图就在请求体里 —— 用户看到的就是「同一个人换了张脸」。
	if len(refs) > 0 {
		// 注意：这里**不能举具体身份做反例**。
		//
		// 原来写的是「不得套用『清代皇帝』这类该身份常见的长相」。实测（2026-11-16）
		// 这句话反而成了提示：模型读到「清代皇帝」四个字，先验立刻被激活，
		// 画出来的就是标准清宫剧皇帝脸 —— 用户第三次说「还是不一样」。
		// 反例只要点到「身份、朝代、职业」这层抽象就够了，一个字的具体身份都不能提。
		imageParts = append(imageParts, "人物长相（脸型、五官、肤色、发型、须型、体型）与服装款式、颜色、配饰只以参考图为准、逐项照图绘制，"+
			"不得按角色的身份、朝代、职业或民族去套用这类人物常见的长相，也不得根据文字描述另行发挥；"+
			"文字中与参考图不符的外貌词一律忽略，服装只补充参考图上看不清的材质、褶皱等细节。"+
			"同一个角色在多张参考图里是同一张脸、同一套造型，画面中只出现一个人。")
	}
	return strings.Join(compactStrings(imageParts), "\n")
}

// ShotImageRefs 对齐 image-provider.mjs imageRequest 的 `options.shot` 分支：
// `referenceAssets(project,shot).map(a=>a.image)` —— 本镜头关联且带图的资产，
// 作为 Seedream 的参考图一起发出。不传的话首帧图只能按文字描述凭空捏，
// 而这张首帧又是后续 frames 模式视频锁脸的唯一依据，等于一致性从源头断掉。
func ShotImageRefs(project, shot map[string]any) []string {
	refs := selectedReferences(project, shot)
	out := make([]string, 0, len(refs))
	for _, a := range refs {
		if u := strOf(a["image"]); u != "" {
			out = append(out, u)
		}
	}
	return out
}

// videoUsesFirstFrame 判断这一镜是不是「首帧模式」。
//
// 提示词组装（prompt.go）和请求体组装（videogen.go）都必须用这一个判定，
// 不能各写一遍 `mode=="frames" || (mode=="auto" && shot.image!="")` ——
// 两处一旦漂移，就会出现「提示词按首帧写、请求体按参考图发」的错配。
func shotVideoMode(shot map[string]any) string {
	generation, _ := shot["generation"].(map[string]any)
	mode := strOf(generation["mode"])
	// A saved staging image takes priority over an earlier text/first-frame selection.
	if (mode == "frames" || mode == "text") && (hasSceneCell(shot) || hasStagingFusion(shot)) {
		return "reference"
	}
	if mode == "" {
		return "auto"
	}
	return mode
}

func videoUsesFirstFrame(mode string, shot map[string]any) bool {
	return mode == "frames" || ((mode == "auto" || mode == "") && strOf(shot["image"]) != "" && !hasSceneCell(shot) && !hasStagingFusion(shot))
}

// videoModelSupportsMultiImage 参考图模式（reference）能不能一次带多张参考图。
//
// 【r63 定论·靠可判定实验，不再靠猜】
// 实验方法：参考图里画「品红长袍 + 胸口黄色五角星」，提示词一个字不提颜色、不提图案，
// 只写「以图为准」。成片里出现那块颜色与星星 ⇔ 图真进了模型；出个随机古装男 ⇔ 图被丢。
// 结果（yuanjet /v1/videos，2026-11-14）：
//
//	minimax-h3（旧 /v1/videos）reference_images → 随机古装男，无品红无星（静默丢弃）
//	minimax-h3（H3 V2）    content[] reference_image → 多模态参考输入
//	cdance 系    content+reference ×1 → 严格照图 ✓
//	            content+reference ×2 → 两张都照图，各就各位 ✓
//
// 所以：cdance 能收多图，minimax 只能靠单张首帧锁人。
func videoModelSupportsMultiImage(model string) bool {
	return model == "minimax-h3" || !strings.HasPrefix(model, "minimax")
}

// videoModelAcceptsFramePlusRefs 首帧和参考图能不能同时出现在一次请求里。
//
// 【r66 最终定论：不能。以下是三次反复的完整经过，别再改回去了】
//   - r63：断言 cdance 系「首帧 + 参考素材」会报 VIDEO_REFERENCE_MEDIA_CONFLICT，
//     据此把 frames 改成只发首帧。**这个判断是对的。**
//   - r64：一次实测「成功出片」推翻了它，改回首帧 + 角色参考图。
//     **那次测错了** —— 见下面 r66 的证据。
//   - r65：用户按 r64 的版本生成，连报三次
//     「视频服务任务失败、取消或过期，请核查服务商记录后再新建任务」。
//   - r66：把三次的 remoteTaskId 拿到服务商直接查，全是同一个码：
//     VIDEO_REFERENCE_MEDIA_CONFLICT ——「首尾帧模式不能与参考素材混用」。
//     现场对照实验（同一张项目真实首帧）：
//     first_frame + 2×reference_image（真实图）→ 渲染前即判冲突；
//     first_frame 单独（真实图）              → 正常 in_progress 出片；
//     first_frame + 2×reference_image（编造 URL）→ 能提交、卡 queued、不报冲突。
//     说明 r64 那次「成功」是因为请求没走到真实素材校验，结论不成立。
//
// 所以：frames 模式一律只发首帧（可加尾帧），永远不发 reference_image。
// 这里恒返回 false —— 保留函数是为了让 prompt.go 与 videogen.go 共用同一判据，
// 将来服务商真放开混用，只改这一个 return 即可。
func videoModelAcceptsFramePlusRefs(model string) bool {
	return false
}

// frameCharacterRefs 首帧模式下额外补发的参考图：只取角色资产。
//
// 为什么只取角色：
//   - 场景/道具已经由首帧画面定死了，再塞一张场景图只会让模型以为要「参考那张图的
//     构图」从而偏离首帧（实测首帧是全景、又给了场景参考图时，成片会切到另一个机位）；
//   - 角色图的作用是「核对长相」，和首帧不冲突，是互补关系。
//
// 模型不吃多图（minimax）时返回 nil —— 调用方据此既不插图、也不在图注里提「参考图N」。
// 两处必须共用这个函数，否则会出现「提示词说参考图1是X、请求体一张都没发」的错配。
func frameCharacterRefs(model string, refs []map[string]any) []map[string]any {
	if !videoModelAcceptsFramePlusRefs(model) {
		return nil
	}
	out := make([]map[string]any, 0, len(refs))
	for _, a := range refs {
		if strOf(a["kind"]) != "character" {
			continue
		}
		if strOf(a["image"]) == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// AssetImageRefs 对齐 image-provider.mjs imageRequest 的资产分支：
// `seedream && asset.image && (asset.kind!=='prop' || editInstruction) ? [asset.image] : []`。
// 道具不传参考图是原版的有意设计 —— 道具重绘时极易把原图背景、手一起带进来。
func AssetImageRefs(asset map[string]any, lookID string) []string {
	aa := appearanceAsset(asset, lookID)
	if strOf(aa["kind"]) == "prop" {
		return nil
	}
	if u := strOf(aa["image"]); u != "" {
		return []string{u}
	}
	return nil
}

// AssetLookFromMainRefs 「AI 识别子图」的参考图：**主图**（资产顶层 image），
//
// 为什么不能沿用 AssetImageRefs：那条路径对「子形象已经有图」的情形返回的是
// 子形象旧图。用户改完主图（重新上传/重新生成），子形象图还是上一张脸，
// 拿旧子图当参考 = 把旧脸再画一遍，用户看到的就是「改了主图也没变」。
//
// 顶层 image 在角色资产上**始终镜像当前造型的图**（syncAppearance 的 look→top
// 方向，见 handler/library.go::mirrorActiveAppearance）。所以：
//   - 当前停留在主形象上 → 顶层 image 就是主图，符合预期；
//   - 当前停在别的子形象上 → 顶层 image 是那套子形象的图。
//
// 第二种情况必须回落：否则「在主形象上传新图、切到子形象点识别」会拿子形象
// 的旧图当主图。这里显式取"第一套造型（初始造型）的图"作为主图兜底 ——
// 角色只有一套造型时它就是主图；多套造型时初始造型就是用户概念里的主形象。
//
// 主图本身为空时返回 nil：调用方据此退回 AssetImageRefs（没有主图可参考时，
// 拿造型自己的图仍然是更好的选择，总比一张参考图都没有强）。
func AssetLookFromMainRefs(asset map[string]any, lookID string) []string {
	if strOf(asset["kind"]) != "character" {
		return nil
	}
	looks := appearancesOf(asset)
	if len(looks) > 0 {
		initial := looks[0]
		for _, l := range looks {
			if strOf(l["id"]) == "initial" {
				initial = l
				break
			}
		}
		// 先认初始造型的图；它没图时再看顶层 image（顶层可能就是刚上传的新主图）。
		if u := strOf(initial["image"]); u != "" {
			return []string{u}
		}
	}
	if u := strOf(asset["image"]); u != "" {
		return []string{u}
	}
	return nil
}

// MainLookID 用户概念里的「主图造型」id：优先 initial，其次第一套造型。
// 没有任何造型数组时返回 ""（此时顶层字段就是主图）。
//
// 导出给 worker 用：判断「这一套是不是子形象」时必须以它为基准，
// 不能拿 activeAppearanceId 比 —— 出图前 worker 已经把 active 切到目标造型了。
func MainLookID(asset map[string]any) string {
	return mainLookID(asset)
}

// mainLookID 用户概念里的「主图造型」：优先 initial，其次第一套造型。
// 没有任何造型数组时返回 ""（此时顶层字段就是主图）。
func mainLookID(asset map[string]any) string {
	looks := appearancesOf(asset)
	if len(looks) == 0 {
		return ""
	}
	for _, l := range looks {
		if strOf(l["id"]) == "initial" {
			return "initial"
		}
	}
	return strOf(looks[0]["id"])
}

// mainLookLayout 主图的版式（turnaround 三视图 / portrait 单人）。
//
// 「AI 识别子图」要拿它当子图的版式：用户口径是「主图是三面图，子图也是三面图」。
// 取值顺序：主图造型自己的 imageLayout → 资产顶层 imageLayout → 角色默认三视图
// （与 asset.go newAsset 里「角色默认三视图」保持一致，别在这里另立一套默认值）。
func mainLookLayout(asset map[string]any) string {
	if id := mainLookID(asset); id != "" {
		if l := findLookByID(asset, id); l != nil {
			if v := strOf(l["imageLayout"]); v == "turnaround" || v == "portrait" {
				return v
			}
		}
	}
	if v := strOf(asset["imageLayout"]); v == "turnaround" || v == "portrait" {
		return v
	}
	return "turnaround"
}

// findLookByID 在造型数组里按 id 定位，找不到返回 nil。
func findLookByID(asset map[string]any, id string) map[string]any {
	for _, l := range appearancesOf(asset) {
		if strOf(l["id"]) == id {
			return l
		}
	}
	return nil
}

// referenceAssets 对齐 provider-media.mjs 的 referenceAssets(project,shot)：
// 校验 shot.referenceAssetIds（最多 8 项、不重复、都是本项目的图片资产），
// 返回 selectedReferences（带图片的入镜资产，最多 8 项）。
func referenceAssets(project, shot map[string]any, placement scenePlacementMode) ([]map[string]any, error) {
	// 【画布节点直传图片 URL】`referenceImages` 是一组已经上传好的媒体地址
	// （画布视频节点把自己接到的图塞进来），不是项目资产 id，因此不参与下面
	// 那套「id 必须存在于 assets 表」的校验。
	//
	// 为什么单独开一条通道而不是让画布去造虚假 assetId：画布节点是独立产物，
	// 它引用的图可能来自任何上游节点（刚生成的、用户上传的），根本没有资产记录。
	// 硬套 id 校验只会得到「参考资产无效」这种和实际原因无关的报错。
	//
	// 上限沿用同一档（8 张）：多出来的按场景/人物/道具优先级截断太武断
	// ——这里没有 kind 信息，就直接取前 8 张，顺序即用户 @ 的顺序。
	//
	// 取值必须用 stringsOfAny 而不是 stringSliceOf：worker 里 `shot["referenceImages"]
	// = spec.Images` 直接赋的就是 []string（decode 出来的形态），而 stringSliceOf
	// 只认 []any —— 用它会得到 nil，图被静默丢光，最后只有视频没有人物图。
	// 踩过：2026-11-26，画布连了「4 段白模视频 + 1 张人物图」，请求体里只有
	// reference_video，没有 reference_image，表现就是人物长相没跟着走。
	var fromCanvas []map[string]any
	if raw := shot["referenceImages"]; raw != nil {
		for _, u := range stringsOfAny(raw) {
			if u = strings.TrimSpace(u); u != "" {
				fromCanvas = append(fromCanvas, map[string]any{"image": u})
			}
		}
		if len(fromCanvas) > 8 {
			log.Printf("[prompt] 画布直传参考图 %d 张超过上限 8，取前 8 张", len(fromCanvas))
			fromCanvas = fromCanvas[:8]
		}
	}
	// 分段请求（segmentPlan=true）的 referenceAssetIds 不是用户手选的，
	// 而是 workerSegmentTarget 把段内 2~4 个镜头的资产取并集自动写进来的。
	// 段内每个镜头各自都不超过 8 项，并集却轻松超过 8 —— 拿「用户最多选 8 项」
	// 这条规则去卡它，整段直接 409，用户看到的就是「这一段莫名其妙生成不了」。
	// 线上真实故障（2026-11-18，第二集第 1 段 8 秒两镜）：并集 10 项，
	// 整段报「参考资产无效，请选择本项目最多 8 项图片资产」，而其它 19 段都正常。
	//
	// 对分段：失效 id 直接跳过、超限交给下面按优先级截断，绝不判死。
	segmented := boolOf(shot["segmentPlan"])
	if raw, ok := shot["referenceAssetIds"]; ok && raw != nil {
		ids := stringSliceOf(raw)
		if !segmented && (len(ids) > 8 || len(uniqueStrings(ids)) != len(ids)) {
			return nil, apperr.WithStatus(409, "参考资产无效，请选择本项目最多 8 项图片资产")
		}
		for _, id := range ids {
			valid := false
			for _, a := range assetsOf(project) {
				if strOf(a["id"]) == id && strOf(a["kind"]) != "voice" && !boolOf(a["archived"]) {
					valid = true
					break
				}
			}
			if !valid && !segmented {
				return nil, apperr.WithStatus(409, "参考资产无效，请选择本项目最多 8 项图片资产")
			}
		}
	}
	result := selectedReferences(project, shot)
	cameraScenes := stagingCameraSceneRefs(shot)
	var sceneAssetsWithoutCrop map[string]bool
	if len(cameraScenes) > 0 {
		croppedAssets := make(map[string]bool, len(cameraScenes))
		for _, ref := range cameraScenes {
			if id := strOf(ref["sceneAssetId"]); id != "" {
				croppedAssets[id] = true
			}
		}
		sceneAssetsWithoutCrop = make(map[string]bool)
		for _, sub := range stagingShots(shot) {
			if stagingCameraCellURL(sub) != "" || sceneCellURL(sub) != "" {
				continue
			}
			for _, asset := range associatedAssets(project, sub) {
				if id := strOf(asset["id"]); strOf(asset["kind"]) == "scene" && !croppedAssets[id] {
					sceneAssetsWithoutCrop[id] = true
				}
			}
		}
		filtered := result[:0]
		for _, ref := range result {
			if strOf(ref["kind"]) != "scene" || sceneAssetsWithoutCrop[strOf(ref["id"])] {
				filtered = append(filtered, ref)
			}
		}
		result = append(filtered, cameraScenes...)
	}
	cells, allSelected := sceneCellRefs(project, shot, placement)
	if len(cells) > 8 {
		return nil, apperr.WithStatus(409, "分段最多支持 8 张不同的场景机位图，请拆分此分段")
	}
	if len(cells) > 0 {
		if allSelected {
			filtered := result[:0]
			for _, ref := range result {
				if strOf(ref["kind"]) != "scene" || boolOf(ref["stagingCameraScene"]) {
					filtered = append(filtered, ref)
				}
			}
			result = filtered
		}
		result = append(result, cells...)
	}
	var fused []map[string]any
	if placement == scenePlacementCaption {
		fused = stagingFusionRefs(shot)
	}
	if len(cells)+len(fused) > 8 {
		return nil, apperr.Conflict("分段的场景与站位参考超过 8 张，请拆分分段")
	}
	limit := 8 - len(fused)
	if len(result) > limit {
		// 超限只截断、不判死。用户手动选的数量上面已经校验过（最多 8 项），
		// 这里多出来的只可能来自「描述里提到的人物」自动补齐，或分段请求
		// 把段内多个镜头的资产并起来 —— 那是补救，不该因为多一张图就整段失败。
		//
		// 截断优先级：场景 → 人物 → 道具。
		// 场景图决定「这是在哪拍的」，丢了它房间就变成模型瞎编的（这正是
		// 「参考图是咖啡厅、视频里却是房间」的根因）；人物图决定「这是谁」；
		// 单件道具丢了最多少画一个物件，代价最小。
		log.Printf("[prompt] 镜头参考资产 %d 项超过上限 8，按 场景/人物/道具 优先级截断后继续", len(result))
		result = trimRefsByPriority(result, limit)
	}
	// 画布直传的图排在**最前面**：用户是显式 @ 它们 / 显式连线的，
	// 优先级高于「从项目资产里自动补齐」的那些图。
	if len(fromCanvas) > 0 {
		result = append(fromCanvas, result...)
		if len(result) > limit {
			result = result[:limit]
		}
	}
	if placement == scenePlacementCaption && len(cells) > 0 && len(result) < limit {
		// A character can be placed in the sketch without being in the saved reference list.
		// Fill the remaining slots without changing the reference numbers already in use.
		indexes := stagingRefIndexes(result)
		for _, cell := range cells {
			view := cell["stagingImage"].(stagingSceneImage)
			for _, footing := range view.Footings {
				if len(result) == limit {
					return append(result, fused...), nil
				}
				id := footing.assetID
				if _, attached := indexes[id]; attached {
					continue
				}
				ref := appearanceAsset(lookAssetByID(project, id), EffectiveLookID(project, shot, id))
				if strOf(ref["image"]) != "" {
					indexes[id] = len(result)
					result = append(result, ref)
				}
			}
		}
	}
	return append(result, fused...), nil
}

// trimRefsByPriority 超限时按 场景 → 人物 → 道具 的顺序保留前 n 项。
//
// 同档内保持原始顺序（用户显式关联的排在前面），保证结果稳定可复现。
func trimRefsByPriority(refs []map[string]any, n int) []map[string]any {
	if n <= 0 {
		return nil
	}
	if len(refs) <= n {
		return refs
	}
	rank := func(a map[string]any) int {
		if boolOf(a["sceneCell"]) {
			return -1
		}
		if boolOf(a["blockingMap"]) {
			return 0
		}
		switch strOf(a["kind"]) {
		case "scene":
			return 0
		case "character":
			return 1
		default:
			return 2
		}
	}
	idx := make([]int, len(refs))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ra, rb := rank(refs[idx[a]]), rank(refs[idx[b]])
		if ra != rb {
			return ra < rb
		}
		return idx[a] < idx[b]
	})
	out := make([]map[string]any, 0, n)
	for _, i := range idx[:n] {
		out = append(out, refs[i])
	}
	return out
}

// ResolvedAssetIDs 导出 resolvedAssetIDs：三级回退链
// referenceAssetIds → assetAssociations.ids → assetIds。
//
// 分段视频的参考图并集必须用它，不能只认前两级 —— 自动编排产出的镜头通常
// 只有 assetIds（原版 segment-core.js:37 也是调 resolvedAssetIds）。
func ResolvedAssetIDs(project, shot map[string]any) []string {
	return resolvedAssetIDs(project, shot)
}

// ShotAssetIDsForReplacement includes associations and inferred references before
// image availability and provider limits determine which assets are sent.
func ShotAssetIDsForReplacement(project, shot map[string]any) []string {
	ids := resolvedAssetIDs(project, shot)
	for _, asset := range shotMentionedAssets(project, shot) {
		ids = append(ids, strOf(asset["id"]))
	}
	if !hasSceneRef(associatedAssets(project, shot)) {
		if scene := guessedSceneAsset(project, shot); scene != nil {
			ids = append(ids, strOf(scene["id"]))
		}
	}
	return ids
}

// ReferenceAssetsForTest 暴露参考图解析给跨包测试使用（生产代码不走这里）。
func ReferenceAssetsForTest(project, shot map[string]any) ([]map[string]any, error) {
	return referenceAssets(project, shot, scenePlacementCaption)
}

// ShotVideoPromptForTest 暴露视频提示词给跨包测试使用。
//
// refs 必须与 videoRequest 完全一致地传进来（由 referenceAssets 算出）。
// 传 nil 时提示词会把资产写成「（文字设定）」而不是「（参考图N）」——
// 那是 mode==text 的真实语义，不是 bug，但用它测编号绑定就会误报。
func ShotVideoPromptForTest(project, shot map[string]any, refs []map[string]any) string {
	prompt, _ := videoShotPrompt(project, shot, refs, scenePlacementCaption)
	return prompt
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func boolOf(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

// EnsureSceneAssociation 在分镜资产识别结果里补一个场景 id。
//
// 【为什么要在「识别阶段」就补，而不是只在生成视频时补】
// selectedReferences() 里的场景回填只在**组装视频请求体**那一刻生效，
// 库里 shot.assetAssociations.ids 仍然是模型返回的那几个 id。于是同一份数据
// 在三个地方显示不一致：
//   - 生成视频：有场景参考图（回填生效）；
//   - 镜头卡片「场景」行：没有 → 「未挂场景资产」；
//   - 用户手动改参考图后，保存的仍是那批没场景的 id，回填结论丢一次算一次。
//
// 用户 2026-11-19 的原话是「分段脚本里面的镜头为什么场景不能识别到」，
// 指的就是第二行。这里在识别落库前补一次，让三者对齐。
//
// 只补场景、只补「本镜一个场景都没有」的情况、只补唯一能认出来的那个 ——
// 与人物的 shotMentionedAssets 分开，判定规则各自独立。
func EnsureSceneAssociation(project, shot map[string]any) string {
	if shot == nil {
		return ""
	}
	ids := resolvedAssetIDs(project, shot)
	for _, id := range ids {
		for _, a := range assetsOf(project) {
			if strOf(a["id"]) == id && strOf(a["kind"]) == "scene" {
				return ""
			}
		}
	}
	sc := guessedSceneAsset(project, shot)
	if sc == nil {
		return ""
	}
	return strOf(sc["id"])
}

// selectedReferences 对齐 selectedReferences(project,shot)：返回有参考图的入镜资产。
//
// 除 shot 关联的资产外，还会补上「描述里写到、却没进 assetIds」的人物
// （见 shotMentionedAssets）。只补人物，不补道具和场景：描述里提到「鞭子」「宫墙」
// 常常只是比喻或背景提及，把它们的参考图塞进请求体会让模型在画面里多画一件东西；
// 而人物一旦漏掉，成片里就是一个长相完全陌生的人 —— 两者代价不对等。
func selectedReferences(project map[string]any, shot map[string]any) []map[string]any {
	associated := associatedAssets(project, shot)
	for _, a := range shotMentionedAssets(project, shot) {
		if strOf(a["kind"]) == "character" {
			associated = append(associated, a)
		}
	}
	// 场景回填：本段一张场景图都没有时，从段内描述里认出地点并补上场景参考图。
	//
	// 真实故障（2026-11-18，项目 2c6ab41c… 第二集后三段）：
	// 项目里明明有「医院病房」场景资产，但第 6–8 段的 22 个镜头**一个都没关联它**
	// （assetIds / referenceAssetIds 里都没有），于是这三段请求体里没有任何场景图，
	// 提示词里只剩「灯光：病房柔和灯光」这一句文字 —— 模型只能凭空画一个病房，
	// 画出来跟项目设定完全两回事。
	//
	// 只补场景、只补唯一命中的那一个：
	//   - 人物由 shotMentionedAssets 单独处理（那边要算别名，规则不同）；
	//   - 多个场景同时命中说明描述里提到了多个地点，硬选一个会把镜头搬错地方，
	//     交给用户自己调整更安全。
	if !hasSceneRef(associated) {
		if s := guessedSceneAsset(project, shot); s != nil {
			associated = append(associated, s)
		} else if s := neighborSceneAsset(project, shot); s != nil {
			// 描述里一个字都没提地点时（「Umu狂喜，急忙磕头谢恩」这种连续动作镜头），
			// 再看前后相邻分段：剧本是连续演下去的，换场几乎总会有一句地点交代。
			associated = append(associated, s)
		}
	}
	var out []map[string]any
	for _, a := range associated {
		// EffectiveLookID：手动选择优先；自动镜头按场次/灯光匹配造型，
		// 避免「咖啡馆戏里还穿退婚当日装」或同段不同镜换衣服。
		lookID := EffectiveLookID(project, shot, strOf(a["id"]))
		aa := appearanceAsset(a, lookID)
		if strOf(aa["image"]) != "" {
			out = append(out, aa)
		}
	}
	// 站位草图「应用到当前分镜」时写入的场景多视角参考图。
	// 它们不是项目资产，按伪资产追加，让编号参考图列表与提示词一致。
	if views, ok := shot["sceneViews"].([]any); ok && (boolOf(shot["segmentPlan"]) || sceneCellURL(shot) == "") {
		for i, raw := range views {
			url, _ := raw.(string)
			if strings.TrimSpace(url) == "" {
				continue
			}
			n := strconv.Itoa(i + 1)
			count := sceneViewCountForURL(project, url)
			out = append(out, map[string]any{
				"id":        "scene-view-" + n,
				"kind":      "scene",
				"name":      "场景方位参考" + n,
				"image":     url,
				"viewCount": count,
			})
		}
	}
	return out
}

func sceneViewCountForURL(project map[string]any, url string) int {
	for _, asset := range assetsOf(project) {
		views, _ := asset["sceneViews"].(map[string]any)
		for count, raw := range views {
			view, _ := raw.(map[string]any)
			if strOf(view["url"]) != url {
				continue
			}
			value, _ := strconv.Atoi(count)
			return value
		}
	}
	return 0
}

// hasSceneRef 判断这批资产里是否已经有场景。
func hasSceneRef(list []map[string]any) bool {
	for _, a := range list {
		if strOf(a["kind"]) == "scene" {
			return true
		}
	}
	return false
}

// guessedSceneAsset 从镜头描述里认出地点，返回对应的场景资产。
//
// 匹配口径：
//   - 只认资产全名，以及去掉「苏家/医院/城市」这类限定词后的主名词（客厅/病房/街道）；
//   - 主名词必须长度 ≥2 且不是常见泛词，避免「房间」这种把镜头乱搬；
//   - **先屏蔽角色与道具的资产名**：「御膳房总管端着粥」里的「御膳房」是人名的一部分，
//     不是地点。不屏蔽就会把总管出场的镜头全都当成在「御膳房」拍；
//   - 父子场景同时命中时折叠：只命中一个子场景就取子场景（「御膳房角落小灶」比
//     「御膳房」更准）；同时命中同一父级下**多个**子场景，说明这一镜（段）横跨
//     那几个地方，这时取父级场景才是对的；
//   - 剩下多个互不相关的场景时，取描述里**最先出现**的那个 —— 剧本总是先交代
//     地点再写动作（「夜色乾清宫台阶旁，Otumwewe凑近Umu…」），后文再提到别的地点
//     通常只是「朝御膳房方向比划」这种方向性提及，不是本镜所在地。
//
// 历史：这里原来是「命中两个及以上就返回 nil」。线上实测（2026-11-18，第二集）
// 20 个分段里有 10 段因此完全没有场景参考图，模型只能凭空编一个房间 ——
// 正是用户投诉的「背景变成了房间」的另一半成因。
//
// 段内合成镜头要把所有子镜头的描述拼起来找，因为分段请求是一条视频，
// 地点由整段共用。
func guessedSceneAsset(project, shot map[string]any) map[string]any {
	// 地点不总是写在 description 里：AI 编排常把它写进 staging.lighting
	// （「咖啡馆自然窗光，柔和明亮」），而 description 只有动作。
	// 只看 description 就会把咖啡馆戏判成「未挂场景资产」，生成时也没有场景参考图。
	var sb strings.Builder
	sb.WriteString(strOf(shot["description"]))
	appendStage := func(st map[string]any) {
		if st == nil {
			return
		}
		sb.WriteString("\n" + strOf(st["timeOfDay"]) + " " + strOf(st["lighting"]))
	}
	if st, ok := shot["staging"].(map[string]any); ok {
		appendStage(st)
	}
	if segs, ok := shot["segmentShots"].([]any); ok {
		for _, s := range segs {
			sm, ok := s.(map[string]any)
			if !ok {
				continue
			}
			sb.WriteString("\n" + strOf(sm["description"]))
			if st, ok := sm["staging"].(map[string]any); ok {
				appendStage(st)
			}
		}
	}
	desc := sb.String()
	if strings.TrimSpace(desc) == "" {
		return nil
	}
	// 屏蔽角色/道具名：它们是「谁」和「什么东西」，不是「在哪」。
	desc = maskNonSceneAssetNames(project, desc)
	// 泛词不进匹配表：它们在剧情描述里太常见，命中也不代表"镜头在这里拍"。
	generic := map[string]bool{
		"房间": true, "屋子": true, "室内": true, "室外": true, "场景": true,
		"地方": true, "环境": true, "背景": true,
	}
	type sceneHit struct {
		asset map[string]any
		name  string
		pos   int
	}
	var hits []sceneHit
	for _, a := range assetsOf(project) {
		if strOf(a["kind"]) != "scene" || boolOf(a["archived"]) {
			continue
		}
		if strOf(a["image"]) == "" {
			continue
		}
		name := strOf(a["name"])
		if name == "" {
			continue
		}
		pos := strings.Index(desc, name)
		if pos < 0 {
			// 主名词回退：「医院病房」→「病房」，「苏家客厅」→「客厅」。
			// 只取最后两个字，且必须够具体。
			r := []rune(name)
			if len(r) >= 4 {
				tail := string(r[len(r)-2:])
				if !generic[tail] {
					pos = strings.Index(desc, tail)
				}
			}
			if pos < 0 && sceneCueWordHit(r, desc) {
				// 标志物命中时没有明确位置，排在全名/主名词命中之后。
				pos = strings.Index(desc, name)
				if pos < 0 {
					pos = 1 << 20
				}
			}
		}
		if pos < 0 {
			continue
		}
		hits = append(hits, sceneHit{asset: a, name: name, pos: pos})
	}
	if len(hits) == 0 {
		return nil
	}
	// 父子场景折叠：同一父级下只命中一个子场景时丢掉父级（子场景更具体）；
	// 命中同一父级下多个子场景时反而丢掉子场景（这一镜横跨几处，父级才是共同地点）。
	keep := make([]sceneHit, 0, len(hits))
	for _, h := range hits {
		var children int
		for _, o := range hits {
			if o.name != h.name && strings.HasPrefix(o.name, h.name) {
				children++
			}
		}
		if children == 1 {
			// h 是父级且只有一个子场景命中 → 让位给子场景。
			continue
		}
		if children >= 2 {
			// h 是父级但多个子场景命中 → 保留父级。
			keep = append(keep, h)
			continue
		}
		// h 可能是子场景：若它的某个父级也命中且该父级下命中多个子场景，则让位给父级。
		shadowed := false
		for _, o := range hits {
			if o.name == h.name || !strings.HasPrefix(h.name, o.name) {
				continue
			}
			// 数「以父级开头的命中数」，必须排除父级自己 ——
			// 否则父子各命中一次时 n=2，父子会互相判对方让位，最后一个都不剩。
			n := 0
			for _, q := range hits {
				if q.name != o.name && strings.HasPrefix(q.name, o.name) {
					n++
				}
			}
			if n >= 2 {
				shadowed = true
				break
			}
		}
		if !shadowed {
			keep = append(keep, h)
		}
	}
	if len(keep) == 0 {
		keep = hits
	}
	// 取最先出现的那个。
	best := keep[0]
	for _, h := range keep[1:] {
		if h.pos < best.pos {
			best = h
		}
	}
	return best.asset
}

// maskNonSceneAssetNames 把角色/道具的资产名替换成占位符。
//
// 真实误判（2026-11-18，第二集第 4/12/19 段）：
//   - 「御膳房总管端着燕窝粥拦住老太监」→ 命中场景「御膳房」，而这一镜其实在走廊；
//   - 「面前摆着御膳房总管弹劾不烧心厨房的奏折」→ 场景被认成「御膳房」，
//     而这一镜在乾清宫大殿。
//
// 长名优先替换，避免「御膳房总管」被拆成「御膳房」+「总管」。
func maskNonSceneAssetNames(project map[string]any, desc string) string {
	names := make([]string, 0, len(assetsOf(project)))
	for _, a := range assetsOf(project) {
		if strOf(a["kind"]) == "scene" || strOf(a["kind"]) == "voice" {
			continue
		}
		if n := strings.TrimSpace(strOf(a["name"])); len([]rune(n)) >= 2 {
			names = append(names, n)
		}
	}
	sort.SliceStable(names, func(i, j int) bool {
		return len([]rune(names[i])) > len([]rune(names[j]))
	})
	for _, n := range names {
		if strings.Contains(desc, n) {
			desc = strings.ReplaceAll(desc, n, strings.Repeat("·", len([]rune(n))))
		}
	}
	return desc
}

// neighborSceneAsset 从前后相邻分段的镜头里推本段的场景。
//
// 适用场景：本段描述完全没写地点（「Umu狂喜，差点跳起来又急忙磕头谢恩」）。
// 这类镜头在剧本里是同一场戏的连续动作，地点由上一段交代过。不给场景图的话，
// 模型只能凭「磕头」猜一个宫殿，猜出来的空间跟上一段完全接不上 —— 用户看到的就是
// 「这一段背景突然换了个屋子」。
//
// 判定必须**两侧一致**才采用：
//   - 前后相邻镜头都指向同一个场景 → 采用；
//   - 两侧指向父子场景（「御膳房」与「御膳房角落小灶」）→ 采用更具体的子场景；
//   - 两侧指向互不相关的场景 → 说明这里正是换场处，放弃，交给用户自己确认。
//
// 数据来源是 worker 写进 target["adjacentShotIds"] 的相邻段镜头 id，
// 这样分段算法仍然只有 worker 里那一份。
func neighborSceneAsset(project, shot map[string]any) map[string]any {
	prevIDs := stringSliceOf(shot["prevSegmentShotIds"])
	nextIDs := stringSliceOf(shot["nextSegmentShotIds"])
	if len(prevIDs) == 0 && len(nextIDs) == 0 {
		return nil
	}
	prev, prevKnown := sceneAssetOfShots(project, prevIDs)
	next, nextKnown := sceneAssetOfShots(project, nextIDs)

	// 「已知但没定下来」= 那一侧自己就横跨多个地点，不能拿它当依据。
	// 这种情况必须拦住，不能因为另一侧有结果就当成"单侧可用"。
	if (prevKnown && prev == nil) || (nextKnown && next == nil) {
		return nil
	}
	if prev == nil && next == nil {
		return nil
	}
	if prev == nil {
		return next
	}
	if next == nil {
		return prev
	}
	if strOf(prev["id"]) == strOf(next["id"]) {
		return prev
	}
	// 父子场景（「御膳房」与「御膳房角落小灶」）→ 取更具体的子场景。
	a, b := strOf(prev["name"]), strOf(next["name"])
	if strings.HasPrefix(a, b) {
		return prev
	}
	if strings.HasPrefix(b, a) {
		return next
	}
	// 两侧互不相关 = 这里正是换场处，不猜。
	return nil
}

// sceneAssetOfShots 对一组相邻镜头先看显式关联、再看描述文字。
//
// 返回 (asset, known)：
//   - (nil, false)  这组镜头完全没线索（不是冲突，只是没信息）
//   - (a, true)     所有线索指向同一个场景
//   - (nil, true)   线索互相冲突（这组镜头横跨多个地点），known 为 true 表示"确定不确定"
func sceneAssetOfShots(project map[string]any, ids []string) (map[string]any, bool) {
	var found map[string]any
	for _, id := range ids {
		sm := shotByIDIn(project, id)
		if sm == nil {
			continue
		}
		sc := sceneRefOfShot(project, sm)
		if sc == nil {
			sc = guessedSceneAsset(project, sm)
		}
		if sc == nil {
			// 这一镜自己也没线索，跳过（它可能正是另一处缺场景的镜头）。
			continue
		}
		if found == nil {
			found = sc
			continue
		}
		if strOf(found["id"]) != strOf(sc["id"]) {
			return nil, true
		}
	}
	return found, false
}

// shotByIDIn 在项目的所有分集里按 id 找镜头。
func shotByIDIn(project map[string]any, id string) map[string]any {
	eps, _ := project["episodes"].([]any)
	for _, e := range eps {
		em, _ := e.(map[string]any)
		if em == nil {
			continue
		}
		shots, _ := em["shots"].([]any)
		for _, s := range shots {
			sm, _ := s.(map[string]any)
			if sm != nil && strOf(sm["id"]) == id {
				return sm
			}
		}
	}
	return nil
}

// sceneRefOfShot 取一个镜头自己显式关联到的场景资产（不做二次推断）。
func sceneRefOfShot(project, shot map[string]any) map[string]any {
	ids := resolvedAssetIDs(project, shot)
	for _, id := range ids {
		for _, a := range assetsOf(project) {
			if strOf(a["id"]) == id && strOf(a["kind"]) == "scene" &&
				strOf(a["image"]) != "" && !boolOf(a["archived"]) {
				return a
			}
		}
	}
	return nil
}

// sceneCueWords 场景名 → 描述里强指向该场景的标志物。
//
// 剧本描述经常写"奶奶躺在病床上"而不是"病房里"，只按场景名匹配会漏。
// 只收强指向名词：「病床/输液架/病房」只能是病房，「吧台/咖啡」只能是咖啡厅。
// 「桌子」「床上」这种跨场景通用的词决不放进来，否则会把咖啡厅的镜头搬去病房。
var sceneCueWords = map[string][]string{
	"病房":  {"病床", "输液", "护士站", "住院"},
	"客厅":  {"沙发", "茶几", "电视柜"},
	"咖啡厅": {"吧台", "咖啡杯", "卡座"},
	"办公室": {"办公桌", "文件柜", "工位"},
	"卧室":  {"双人床", "床头柜", "衣柜"},
}

// sceneCueWordHit 判断描述里是否出现指向该场景的标志物。
func sceneCueWordHit(nameRunes []rune, desc string) bool {
	for scene, cues := range sceneCueWords {
		if !strings.Contains(string(nameRunes), scene) {
			continue
		}
		for _, c := range cues {
			if strings.Contains(desc, c) {
				return true
			}
		}
	}
	return false
}

// ShotVideoPrompt 对齐 shotPrompts(project,shot,[]).video：组装视频生成提示词。
// refs 传空数组（对齐原项目 videoRequest 里 shotPrompts(project,shot,[]).video）。
func ShotVideoPrompt(project map[string]any, shot map[string]any) string {
	prompt, _ := videoShotPrompt(project, shot, nil, scenePlacementCaption)
	return prompt
}

// shotVideoPrompt 是 shotPrompts(project,shot,refs).video 的完整移植。
//
// 与早期 v2 版本的差别（每一处都直接决定「视频像不像描述」「台词念不念」）：
//  1. 非 staging 镜头走 common 分支，必须带「画面：<description>」和「景别与运镜」。
//     早期只拼了资产身份 + 对白，画面描述整段丢失 —— 模型等于在盲拍。
//  2. 加了 stagingPrompt(project,shot,videoRefs,details)：逐秒时间轴 + 逐句对白。
//     这是台词能被念出来的唯一来源；缺它时对白只剩一句标签，模型不会主动朗读。
//  3. segmentPlan 分支用「多镜头分段视频」开场白 + 「对白严格按每个镜头脚本」，
//     不再落进「无对白。」。
//  4. audio===false 时补一行「本次关闭生成声音。」，让提示词与 generate_audio 一致。
//
// PromptOverrideKey 是「用户在工作台里手改的整段提示词」在 shot.direction 里的键。
//
// 【为什么放在 direction 里，而不是 shot 的顶层字段】项目 JSON 每次读写都要过
// domain.Shot 这个强类型结构体，没声明的顶层字段会在序列化时被静默丢掉 ——
// 用户改完提示词、一刷新就没了。direction 是 map[string]any（open 结构），
// 加键不用动结构体，也不会被丢。
const PromptOverrideKey = "promptOverride"

// PromptOverride 取这一镜（分段时是段首镜）上手改过的提示词；没有就返回空。
func PromptOverride(shot map[string]any) string {
	d, _ := shot["direction"].(map[string]any)
	if d == nil {
		return ""
	}
	return strings.TrimSpace(strOf(d[PromptOverrideKey]))
}

var (
	promptRefNumRe  = regexp.MustCompile(`参考图\s*(\d+)`)
	promptRefDeclRe = regexp.MustCompile(`参考图\s*(\d+)\s*是\s*([^；。\n，,、：:]+)`)
	promptSubShotRe = regexp.MustCompile(`^\s*子镜头\s*(\d+)(?:[，,、：:.．\s]|$)`)
)

func normalizeRefName(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), "")
}

func refNameMatches(expected, actual string) bool {
	a := normalizeRefName(expected)
	b := normalizeRefName(actual)
	if a == "" || b == "" {
		return true
	}
	return a == b || strings.Contains(a, b) || strings.Contains(b, a)
}

// PromptOverrideIsStale 判断用户手改的整段提示词是否已经和当前镜头/参考图脱节。
//
// 两个最常见的事故：
//  1. 分段后来加/删了镜头，旧提示词里只有 2 个子镜头，第三镜的出场安排被
//     sections[0] 复制过去，草图和提示词全一样；
//  2. 参考图顺序变了（例如场景图排到了钻戒前面），旧提示词还写「参考图3是钻戒」，
//     模型拿到的参考图3其实是场景图，脸和道具都锁不住。
//
// 这里只做判断，不改用户文本。VideoPromptForShot 判定过期时回退自动拼装，
// 保证真正发给视频模型的参考图编号永远和文本一致。
func PromptOverrideIsStale(shot map[string]any, refs []map[string]any) bool {
	return promptOverrideIsStale(shot, refs, PromptOverride(shot))
}

func promptOverrideIsStale(shot map[string]any, refs []map[string]any, override string) bool {
	if override == "" {
		return false
	}
	if segs, ok := shot["segmentShots"].([]any); ok && len(segs) > 0 {
		headings := videoPromptHeadings(strings.Split(override, "\n"))
		if len(headings) > 0 {
			if len(headings) != len(segs) {
				return true
			}
			for i, heading := range headings {
				if heading.number != i+1 {
					return true
				}
			}
		}
	}
	maxRef := 0
	for _, m := range promptRefNumRe.FindAllStringSubmatch(override, -1) {
		n, _ := strconv.Atoi(m[1])
		if n > maxRef {
			maxRef = n
		}
	}
	if maxRef > len(refs) {
		return true
	}
	for _, m := range promptRefDeclRe.FindAllStringSubmatch(override, -1) {
		n, _ := strconv.Atoi(m[1])
		if n <= 0 || n > len(refs) {
			return true
		}
		expected := strOf(refs[n-1]["name"])
		if !refNameMatches(expected, m[2]) {
			return true
		}
	}
	return false
}

func shotVideoPrompt(project, shot map[string]any, refs []map[string]any) string {
	// 画布节点走独立组装：下面这套是给**分镜镜头**写的，直接套在画布节点上
	// 会产出大量自相矛盾的模板话术 —— 实测（2026-11-26 真实项目）：
	//
	//	生成 -1 秒连续单镜头，动作有自然起承收尾        ← duration 强制 -1 之后
	//	子镜头1，片段内0–-1秒，景别与运镜：。              ← 时间轴按 duration 算
	//	参考图1是：                                      ← 画布直传图没有 name/desc
	//	本镜头资产设定：没有明确关联的资产…                ← 节点不挂项目资产
	//
	// 这三类问题在请求体里都是「不影响出片但肉眼可见的胡说」，而且会让排查
	// 「为什么成片和描述不符」的人判错方向。画布节点的语义本来就比镜头简单
	// （节点自己写的提示词 + 连进来的素材），单独组装比在这套模板里加 if 更清楚。
	if boolOf(shot["canvasNode"]) {
		return canvasNodeVideoPrompt(shot, refs)
	}
	style := strOf(project["style"])
	ratio := strOf(project["ratio"])
	dialogue := strOf(shot["dialogue"])
	duration := floatOf(shot["duration"])

	generation, _ := shot["generation"].(map[string]any)
	mode := shotVideoMode(shot)
	// 首帧模式的判定必须与 videoRequest 共用同一个函数：两边各写一遍的话，
	// 「提示词按首帧写、请求体按参考图发」会悄悄错配（历史事故）。
	frames := videoUsesFirstFrame(mode, shot)
	frameAssets := firstFrameAssetIDs(project, shot)
	videoRefs := refs
	if mode == "text" {
		videoRefs = nil
	}
	// 首帧模式下 videoRequest 会把「首帧出场角色的设定图」作为 reference_image 一起发，
	// 与 reference 模式共用 videoRefs 的编号，所以不要在这里清空。
	//
	// r63 曾据一次失败判定「cdance 首帧 + 参考图 = VIDEO_REFERENCE_MEDIA_CONFLICT」，
	// 改成首帧只发首帧。r64 实测（cdance2.5-0807，first_frame + 5 张 reference_image）
	// 成功出片，该「互斥」结论不成立 —— 见 videogen.go frames 分支的注释。
	segmentPlan := boolOf(shot["segmentPlan"])
	segmentShots, _ := shot["segmentShots"].([]any)
	staged := false
	if st, ok := shot["staging"].(map[string]any); ok && st != nil {
		staged = true
	} else if len(segmentShots) > 0 {
		staged = true
		for _, s := range segmentShots {
			sm, _ := s.(map[string]any)
			if _, ok := sm["staging"].(map[string]any); !ok {
				staged = false
				break
			}
		}
	}

	identities := append(associatedAssets(project, shot), shotMentionedAssets(project, shot)...)
	pictured := make(map[string]bool, len(videoRefs))
	for _, ref := range videoRefs {
		pictured[strOf(ref["id"])] = true
	}
	var identityParts []string
	hasCharacter := false
	seen := map[string]bool{}
	for _, a := range identities {
		id := strOf(a["id"])
		if seen[id] {
			continue
		}
		seen[id] = true
		if frameAssets[id] || pictured[id] {
			continue
		}
		aa := appearanceAsset(a, EffectiveLookID(project, shot, id))
		identityParts = append(identityParts, joinProfile(strOf(aa["name"]), stripLookLocation(propVisualDescription(aa)), assetProfileText(aa, true)))
		hasCharacter = hasCharacter || strOf(a["kind"]) == "character"
	}
	identity := strings.Join(identityParts, "\n")

	direction := directionSettingsOf(shot["direction"])
	language := strOf(project["language"])

	durationStr := trimFloat(duration)
	head := "生成 " + durationStr + " 秒连续单镜头，动作有自然起承收尾，保持运动连贯。"
	if segmentPlan {
		head = "生成 " + durationStr + " 秒多镜头分段视频，严格按脚本标注的时间切换镜头，保持段内角色和场景连续。"
	}

	// common 对齐原版：非 staging 镜头用它当 videoContext，画面/景别/资产/导演提示全在这。
	var dirParts []string
	for _, f := range directionFields {
		if f[0] == "sound" {
			continue
		}
		if direction[f[0]] != "" {
			dirParts = append(dirParts, f[1]+"："+direction[f[0]])
		}
	}
	dirText := strings.Join(dirParts, "\n")
	cont := continuityPrompt(project, shot)

	styleLine := "画风：" + style + "。画面比例 " + ratio + "。"
	commonParts := []string{
		styleLine,
		"画面：" + narrativeAppearanceFree(strOf(shot["description"]), frames || hasAnyCharacter(videoRefs)),
		"景别与运镜：" + strOf(shot["camera"]) + "。",
	}
	if identity != "" {
		commonParts = append(commonParts, "本镜头资产设定："+identity)
	}
	if dirText != "" {
		commonParts = append(commonParts, dirText)
	}
	if cont != "" {
		commonParts = append(commonParts, cont)
	}
	if hasCharacter {
		commonParts = append(commonParts, characterStructure)
	}
	common := strings.Join(commonParts, "\n")

	videoContext := styleLine
	if identity != "" {
		videoContext += "\n资产身份设定（仅供安排的时间区间使用，不代表全程出场）：" + identity
	}
	if hasCharacter {
		videoContext += "\n" + characterStructure
	}
	if !staged {
		videoContext = common
	}

	// stagingDetails 对齐原版：每个子镜头额外附导演字段 + 自身连续性。
	stagingDetails := func(s map[string]any) string {
		d := directionSettingsOf(s["direction"])
		var parts []string
		for _, f := range directionFields {
			if d[f[0]] != "" {
				parts = append(parts, f[1]+"："+d[f[0]])
			}
		}
		if v := d["videoPrompt"]; v != "" {
			parts = append(parts, v)
		}
		if c := continuityPrompt(project, s); c != "" {
			parts = append(parts, c)
		}
		return strings.Join(parts, "\n")
	}

	dialogueLang := language
	// 口音段：角色描述里写了「非洲口音浓重」这类线索时，把它提升成独立的
	// 表演指令。埋在资产简介第 20 字后面，模型基本当没看见 —— 实测就是
	// 「剧本写了口音，成片全是标准普通话」的根因。
	//
	// 【r65】两处修正，都是「有口音却没口音」的真实成因：
	//  1. 口音段原本排在 stagingPrompt 的一长串时间轴之后、倒数第 6 位，
	//     前面还被「对白语言：自动」压着。模型把「自动」理解成「按默认说中文」，
	//     于是全程标准普通话 —— 文字权重再高也压不过一句明确的语言指令。
	//     现在把口音段**前置**到 parts 第 2 位（紧跟 head），与 frameAnchor 同级。
	//  2. 「对白语言：自动」本身与口音冲突，改用 accentLanguageLine 写成
	//     「中文（XX 的台词必须带下方标注的口音）」。
	accLine := accentLine(project, shot)
	accAnchor := ""
	if accLine != "" {
		accAnchor = "【最高优先级·口音】" + accLine
	}
	// 有口音时不能再写「对白语言：自动」—— 那等于让模型按默认说标准中文。
	dialogueLang = accentLanguageLine(language, project, shot)

	var dialogueLine string
	// 有角色绑了音色（后面由配音接管嗓子）：台词依旧全部写进提示词，
	// 但补一句「照常开口演」，否则模型可能只念到一半、或干脆不做口型。
	// 声音的替换发生在混音阶段（原声 duck + 配音轨）。
	mixedVoice := mixedVoiceShot(project, shot)
	modelDialogue := dialogue
	if mixedVoice {
		modelDialogue = ModelDialogue(project, shot)
	}
	switch {
	case segmentPlan:
		dialogueLine = "对白严格按每个镜头脚本，未写对白的镜头不自行添加对白。"
	case modelDialogue != "":
		// 旁白不能写进「角色对白」：那样模型会给旁白配口型，还容易把同一句念两遍。
		characterLines, narrationLines := splitNarrationDialogue(modelDialogue)
		switch {
		case characterLines != "":
			dialogueLine = "角色对白：“" + characterLines + "”。"
		case narrationLines != "":
			dialogueLine = ""
		}
		if narrationLines != "" {
			body := stripSpeechLabels(narrationLines)
			// staging 已经把每句旁白排进时间轴（带秒数）时不再重复一遍全文：
			// 同一句话在提示词里出现两次，模型容易念两遍。
			if !staged {
				if dialogueLine != "" {
					dialogueLine += "\n"
				}
				dialogueLine += "旁白（画外音）：“" + body + "”。旁白只出声音：念旁白的人不需要入镜，也不要给旁白分配口型或动作。"
			}
		}
		if mixedVoice {
			dialogueLine += "\n所有人按上面的对白开口说话，说出完整的句子并配合表情与口型；不要省略对白、不要只动嘴不出声。"
		}
	case mixedVoice:
		dialogueLine = "本镜按画面表演说话口型与情绪，台词由后期配音完成。"
	default:
		dialogueLine = "无对白。"
	}

	frameAnchor := ""
	if frames {
		frameAnchor = "以首帧为起点，延续其中的人物长相、服装和空间关系。"
		if strOf(shot["lastFrame"]) != "" {
			frameAnchor += "自然过渡到尾帧。"
		}
	}

	var soundLine string
	if staged {
		soundLine = "声音按各子镜头的对白及环境声安排。"
	} else if direction["sound"] != "" {
		soundLine = "声音：" + direction["sound"]
	} else {
		soundLine = "声音：与动作和场景相符的环境声。"
	}

	muteLine := ""
	if generation != nil && generation["audio"] == false {
		muteLine = "本次关闭生成声音。"
	}

	parts := []string{
		head,
		// 口音必须紧跟 head：放在时间轴之后就等于「人物背景」，模型一律按
		// 标准普通话念。实测（2026-11-14 黑玉双珠）放在倒数第 6 位时，
		// 提示词里 4 处提到「非洲口音」，成片仍是标准普通话。
		accAnchor,
		frameAnchor,
		videoRefText(videoRefs),
		videoContext,
		stagingPrompt(project, shot, videoRefs, frameAssets, stagingDetails),
		"对白语言：" + dialogueLang + "。",
		dialogueLine,
		soundLine,
		muteLine,
		"保持各镜头衔接自然，画面不出现拼图或文字字幕。",
	}
	if !staged {
		parts = append(parts, direction["videoPrompt"])
	}
	return strings.Join(compactStrings(parts), "\n")
}

// canvasNodeVideoPrompt 补充节点选定的画幅和清晰度，首帧及参考视频的画幅由素材决定。
func canvasNodeVideoPrompt(shot map[string]any, refs []map[string]any) string {
	prompt := strings.TrimSpace(strOf(shot["description"]))
	if names, _ := shot["canvasImageNames"].(map[string]string); len(names) > 0 && len(refs) > 0 {
		indices := make(map[string]int, len(refs))
		for i, ref := range refs {
			image := strOf(ref["image"])
			if _, exists := indices[image]; !exists {
				indices[image] = i + 1
			}
		}
		prompt = replaceCanvasMediaNames(prompt, names, func(url string) string {
			if number := indices[url]; number > 0 {
				return "图片" + itoaStr(number)
			}
			return ""
		})
	}
	generation, _ := shot["generation"].(map[string]any)
	ratio := strOf(generation["ratio"])
	mode := strOf(generation["mode"])
	if ratio != "" && mode != "video-reference" && !videoUsesFirstFrame(mode, shot) {
		prompt += "\n画面比例 " + ratio + "。"
	}
	if resolution := strOf(generation["resolution"]); resolution != "" {
		prompt += "\n视频清晰度 " + strings.ToUpper(resolution) + "。"
	}
	return prompt
}

func replaceCanvasMediaNames(prompt string, names map[string]string, label func(string) string) string {
	matched := make([]string, 0, len(names))
	for name, url := range names {
		if name != "" && label(url) != "" {
			matched = append(matched, name)
		}
	}
	// Match the longest known names first, as the canvas editor does.
	sort.Slice(matched, func(i, j int) bool { return len(matched[i]) > len(matched[j]) })
	pairs := make([]string, 0, 4*len(matched))
	for _, name := range matched {
		value := label(names[name])
		pairs = append(pairs, "@"+name, value, "＠"+name, value)
	}
	return strings.NewReplacer(pairs...).Replace(prompt)
}

// 有图的资产只绑定编号、名称和用途。角色档案和外貌描述不再和图争夺画面依据。
func videoRefText(refs []map[string]any) string {
	parts := make([]string, 0, len(refs))
	for i, a := range refs {
		parts = append(parts, videoRefLine(i+1, a))
	}
	return strings.Join(parts, "\n")
}

func videoRefLine(index int, ref map[string]any) string {
	label := "参考图" + itoaStr(index) + "是" + strOf(ref["name"])
	switch strOf(ref["kind"]) {
	case "character":
		label += "：长相、发型和服装以此图为准。"
		if strOf(ref["imageLayout"]) == "turnaround" {
			label += "若为设定表，面部特写定脸，正、侧、背三格定服装与体型；镜头中按正常人物全貌绘制。"
		}
	case "blocking":
		return label + "：当前子镜头的俯视调度示意。圆点为起点，方块为终点，连线为人物行进路线。只用于确认人物位置和路线，不要采用俯视视角，成片不要出现这张图里的网格、箭头、字母、文字或标记。"
	case "staging-fusion":
		return label + "：" + stagingFusionReferenceDescription
	case "staging-camera":
		return label + "：" + stagingCameraReferenceDescription
	case "scene":
		if boolOf(ref["stagingCameraScene"]) {
			return label + "：选定机位的场景空镜，保持该子镜头的构图、透视和陈设。"
		}
		if boolOf(ref["sceneCell"]) {
			if view, ok := ref["stagingImage"].(stagingSceneImage); ok && len(view.Footings) > 0 {
				if view.Mode == scenePlacementDots {
					return label + "：" + legacyFootingReferenceDescription
				}
				return label + "：" + sceneFootingReferenceDescription
			}
			return label + "：" + sceneCellReferenceDescription
		}
		if strings.HasPrefix(strOf(ref["id"]), "scene-view-") {
			count, _ := ref["viewCount"].(int)
			if numeric, ok := ref["viewCount"].(float64); ok {
				count = int(numeric)
			}
			if count > 0 {
				return label + "是同一场景的" + itoaStr(count) + "宫格机位联系表（" + SceneViewAngleSummary(count) + "）。依据当前分镜的机位与运镜，从联系表中选取方向最匹配的一格作为场景参考；保持建筑、陈设和空间布局一致，只输出当前机位的一幅画面，不输出宫格。"
			}
			return label + "是同一场景的多机位联系表。依据当前分镜的机位与运镜，从联系表中选取方向最匹配的一格作为场景参考；保持空间布局一致，只输出当前机位的一幅画面，不输出宫格。"
		}
		label += "：场景空间和陈设照图，按分镜安排人物和道具的位置。若参考图有多格，仅参考符合当前镜头方位的一格，输出单幅画面。"
	case "prop":
		label += "：只参考道具本身，位置按分镜安排。"
	}
	return label
}

func directionSettingsOf(value any) map[string]string {
	out := map[string]string{}
	m, ok := value.(map[string]any)
	if !ok {
		return out
	}
	keys := []string{"action", "emotion", "lighting", "sound", "avoid", "imagePrompt", "videoPrompt"}
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			out[k] = strings.TrimSpace(s)
		}
	}
	return out
}

// ---- 辅助 ----

func compactStrings(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func joinNonEmpty(sep string, parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, sep)
}

func itoaStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
