package billing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
	modeldb "qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

const directorImageCredits = 20

// asAnySlice 兼容 []any / []map[string]any 两种切片。
// JS 里数组没有元素类型，Go 里 []map[string]any 断言不到 []any，
// 直接在 NormalizePricing 里用 .([]any) 会把 ReferencePricing 产出的
// 规则整批静默丢成空数组（参考计价点了没反应、支付永远不 ready）。
func asAnySlice(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []map[string]any:
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = item
		}
		return out
	}
	return nil
}

// NormalizePricing also reads historical snapshots that predate separate mode pricing.
func NormalizePricing(source map[string]any) (map[string]any, error) {
	return normalizePricing(source, true)
}

// NormalizeScopedPricing is used for new administrative writes.
func NormalizeScopedPricing(source map[string]any) (map[string]any, error) {
	return normalizePricing(source, false)
}

func normalizePricing(source map[string]any, allowLegacy bool) (map[string]any, error) {
	rulesRaw := asAnySlice(source["rules"])
	if len(rulesRaw) > 4000 {
		return nil, apperr.New("积分计价规则无效")
	}
	seen := map[string]bool{}
	rules := make([]any, 0, len(rulesRaw))
	for _, rr := range rulesRaw {
		rule, ok := rr.(map[string]any)
		if !ok {
			return nil, apperr.New("积分计价规则无效")
		}
		kind := strOf(rule["kind"])
		feature := pricingFeatureOf(kind)
		model := strings.TrimSpace(strOf(rule["model"]))
		if feature.Kind == "" ||
			model == "" || len([]rune(model)) > 100 {
			return nil, apperr.New("积分计价规则无效")
		}
		rawResolution, isString := rule["resolution"].(string)
		if rule["resolution"] != nil && !isString {
			return nil, apperr.New("积分计价规则无效")
		}
		res := strings.ToLower(strings.TrimSpace(rawResolution))
		if res != "" && resolutionRanks[res] == 0 {
			return nil, apperr.New("积分计价规则无效")
		}
		workspace, workspaceIsString := rule["workspace"].(string)
		if (rule["workspace"] != nil && !workspaceIsString) || !inSet(workspace, "", "canvas", "story", "whole", "episodic") {
			return nil, apperr.New("计价工作区无效")
		}
		basePrice := rule["basePrice"] == true
		if (workspace == "" && !allowLegacy) || (basePrice && workspace != "story" && workspace != "canvas") {
			return nil, apperr.New("请选择计价适用的创作模式")
		}
		if workspace != "" && !basePrice && feature.LegacyKind != "" && feature.Workspace != "" && workspaceRank(feature.Workspace, workspace) < 0 {
			return nil, apperr.New("此功能不适用所选创作模式")
		}
		out := map[string]any{"kind": kind, "model": model}
		if fu := strOf(rule["freeUntil"]); fu != "" {
			out["freeUntil"] = fu
		}
		if rule["exactModel"] == true && model != AllPricingModels {
			out["exactModel"] = true
		}
		if rule["flatRate"] == true {
			if rule["inputPerThousand"] != nil || rule["outputPerThousand"] != nil ||
				intVal(rule["creditsPerSecond"]) != 0 || intVal(rule["creditsPerInputSecond"]) != 0 {
				return nil, apperr.New("固定积分不能同时设置按秒或按 token 计价")
			}
			out["flatRate"] = true
			if kind == "video" {
				out["creditsPerInputSecond"] = 0
			}
		}
		if v, ok := rule["inputPerThousand"]; ok && v != nil {
			n, err := pricingInteger(v, "输入千 token 积分", 1000)
			if err != nil {
				return nil, err
			}
			out["inputPerThousand"] = n
			n2, err := pricingInteger(rule["outputPerThousand"], "输出千 token 积分", 1000)
			if err != nil {
				return nil, err
			}
			out["outputPerThousand"] = n2
		}
		if res != "" {
			out["resolution"] = res
		}
		if v, ok := rule["creditsPerInputSecond"]; ok && v != nil {
			n, err := pricingInteger(v, "参考视频每秒积分", 1000000)
			if err != nil {
				return nil, err
			}
			out["creditsPerInputSecond"] = n
		}
		cpc, err := pricingInteger(rule["creditsPerCall"], "每次调用积分", 1000000)
		if err != nil {
			return nil, err
		}
		out["creditsPerCall"] = cpc
		cps, err := pricingInteger(rule["creditsPerSecond"], "每秒积分", 1000000)
		if err != nil {
			return nil, err
		}
		out["creditsPerSecond"] = cps
		workspaces := []string{workspace}
		if workspace == "" {
			// Copy by value so subsequent edits cannot affect the other mode. Retain
			// its lower priority even against a less specific price in that mode.
			workspaces = []string{"story", "canvas"}
			basePrice = true
		}
		for _, mode := range workspaces {
			scoped := maps.Clone(out)
			scoped["workspace"] = mode
			if basePrice {
				scoped["basePrice"] = true
			}
			key := ruleKey(scoped)
			if seen[key] {
				return nil, apperr.New("积分计价规则重复")
			}
			seen[key] = true
			rules = append(rules, scoped)
		}
	}
	if len(rules) > 4000 {
		return nil, apperr.New("积分计价规则无效")
	}
	rulesJSON, _ := json.Marshal(rules)
	sum := sha256.Sum256(rulesJSON)
	return map[string]any{"version": hex.EncodeToString(sum[:])[:20], "rules": rules}, nil
}

func pricingInteger(value any, label string, max int) (int, error) {
	if value == nil {
		return 0, nil
	}
	// Settings saved by older versions can still contain numeric strings.
	n, err := strconv.ParseFloat(fmt.Sprint(value), 64)
	if err != nil || math.IsNaN(n) || n != math.Trunc(n) || n < 0 || n > float64(max) {
		return 0, apperr.New(fmt.Sprintf("%s须为 0–%d 的整数", label, max))
	}
	return int(n), nil
}

func inSet(v string, set ...string) bool {
	for _, s := range set {
		if v == s {
			return true
		}
	}
	return false
}

// RulesOf 取计价规则列表，兼容 []any / []map[string]any。
func RulesOf(pricing map[string]any) []any {
	if pricing == nil {
		return nil
	}
	return asAnySlice(pricing["rules"])
}

// MergeMissingRules 把参考计价里「当前还没有」的规则补进去，已有规则一条不动。
//
// 背景：老库里的计价表往往只覆盖最初那几个模型（实测只有 video/minimax-h3），
// 后来 .env 换成 cdance* 之后，报价就会 409「模型尚未配置积分计价」，
// /config 的 videoCatalog 也是空的 —— 前端连「多少积分一秒」都显示不出来。
// 而原版「导入参考计价」在已有规则时直接 409，用户只能一条条手填。
//
// 判重维度与 NormalizePricing 的 seen 一致：(kind, model, resolution, workspace)。
// 返回补了几条；0 条说明价目表已经齐全。
func MergeMissingRules(current, reference map[string]any) (map[string]any, int) {
	rules := append([]any{}, RulesOf(current)...)
	seen := map[string]bool{}
	for _, r := range rules {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		seen[ruleKey(rm)] = true
	}
	added := 0
	for _, r := range RulesOf(reference) {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		if seen[ruleKey(rm)] || ruleCovers(rules, rm) {
			continue
		}
		seen[ruleKey(rm)] = true
		rules = append(rules, rm)
		added++
	}
	out := map[string]any{}
	for k, v := range current {
		out[k] = v
	}
	out["rules"] = rules
	return out, added
}

// ruleCovers 判断已有规则是否已经能覆盖候选规则，避免补出一堆语义重复的行。
//
// 已有通用规则有效时，不要导入一条更具体的参考价覆盖它。
func ruleCovers(existing []any, candidate map[string]any) bool {
	for _, r := range existing {
		c, ok := r.(map[string]any)
		if !ok {
			continue
		}
		m := strOf(c["model"])
		if strOf(c["kind"]) != strOf(candidate["kind"]) || (m != strOf(candidate["model"]) && m != AllPricingModels) {
			continue
		}
		if res := strOf(c["resolution"]); res != "" && res != strOf(candidate["resolution"]) {
			continue
		}
		if cw := strOf(c["workspace"]); workspaceRank(cw, strOf(candidate["workspace"])) < 0 {
			continue
		}
		return true
	}
	return false
}

// A workspace can carry both its migrated base price and an explicit override.
func ruleKey(rule map[string]any) string {
	return fmt.Sprintf("%s:%s:%s:%s:%t", strOf(rule["kind"]), strOf(rule["model"]), strOf(rule["resolution"]), strOf(rule["workspace"]), rule["basePrice"] == true)
}

// PricingWorkspace 返回任务所使用的工作区价目。
func PricingWorkspace(creationMode, kind string) string {
	if creationMode == "canvas" || kind == "canvas-node" {
		return "canvas"
	}
	if creationMode == "whole" || creationMode == "episodic" {
		return creationMode
	}
	return "story"
}

// Whole and episodic projects inherit from their own family, never from canvas.
func workspaceRank(rule, requested string) int {
	switch {
	case rule == "" || requested == "":
		return -1
	case rule == requested:
		return 2
	case rule == "story" && (requested == "whole" || requested == "episodic"):
		return 1
	default:
		return -1
	}
}

func priceRuleRank(rule map[string]any, workspace string) int {
	rank := workspaceRank(strOf(rule["workspace"]), workspace)
	if rank >= 0 && rule["basePrice"] == true {
		return 0
	}
	return rank
}

// PricedModels 返回在工作区内能为指定任务类型报价的模型，优先保留已配置的默认模型。
func PricedModels(pricing map[string]any, preferred, workspace, kind string, otherKinds ...string) []string {
	models := []string{}
	seen := map[string]bool{}
	rules := RulesOf(pricing)
	now := stamp()
	kinds := append([]string{kind}, otherKinds...)
	add := func(model string) {
		if model == "" || model == AllPricingModels || seen[model] {
			return
		}
		seen[model] = true
		for _, kind := range kinds {
			if !activeRate(matchRule(rules, kind, model, "", workspace), now) {
				return
			}
		}
		models = append(models, model)
	}
	add(preferred)
	for _, raw := range rules {
		rule, _ := raw.(map[string]any)
		if strOf(rule["kind"]) == kind {
			add(strOf(rule["model"]))
		}
	}
	return models
}

// TextModelOptions checks the same rate selection used when creating a quote.
// Story workflows may start from an idea or an existing script and use different tasks.
func TextModelOptions(pricing map[string]any, candidates []string, workspace string) []string {
	if pricing == nil {
		return candidates
	}
	kinds := []string{"outline", "assets", "shots", "rewrite"}
	if workspace == "canvas" {
		kinds = []string{"rewrite"}
	}
	rules := RulesOf(pricing)
	now := stamp()
	return slices.DeleteFunc(slices.Clone(candidates), func(model string) bool {
		for _, kind := range kinds {
			if activeRate(textPriceRule(rules, kind, model, workspace), now) {
				return false
			}
		}
		return true
	})
}

// VideoOptions returns the model and resolution pairs available in one workspace.
// A nil price list means the current account does not need a priced option.
func VideoOptions(pricing map[string]any, ent Entitlements, cfg *provider.Config, workspace string) map[string][]string {
	options := map[string][]string{}
	rules := RulesOf(pricing)
	now := stamp()
	for _, model := range append([]string{cfg.VideoModel}, cfg.VideoModels...) {
		if _, found := options[model]; found || !cfg.VideoModelEnabled(model) || !ent.AllowsVideoModel(model) {
			continue
		}
		available := []string{}
		for _, resolution := range cfg.VideoModelResolutions(model) {
			if ent.AllowsResolution(resolution) && (pricing == nil || activeRate(matchRule(rules, "video", model, resolution, workspace), now)) {
				available = append(available, resolution)
			}
		}
		if len(available) > 0 {
			options[model] = available
		}
	}
	return options
}

// UsePricedVideoDefaults chooses defaults from the same options shown to users.
func UsePricedVideoDefaults(pricing map[string]any, ent Entitlements, cfg *provider.Config, workspace string) {
	model, resolution := provider.ResolveVideoSelection(nil, cfg)
	options := VideoOptions(pricing, ent, cfg, workspace)
	defaults := map[string]string{}
	defaultModel, defaultResolution := "", ""
	for _, candidate := range append([]string{model}, cfg.VideoModels...) {
		available := options[candidate]
		if defaults[candidate] != "" || len(available) == 0 {
			continue
		}
		_, preferred := provider.ResolveVideoSelection(map[string]any{"model": candidate}, cfg)
		if !slices.Contains(available, preferred) {
			preferred = available[0]
		}
		defaults[candidate] = preferred
		if defaultModel == "" {
			defaultModel, defaultResolution = candidate, preferred
		}
	}
	if defaultModel != "" {
		model, resolution = defaultModel, defaultResolution
	}
	cfg.VideoModel, cfg.VideoResolution = model, resolution
	cfg.VideoDefaultResolutions = defaults
}

func activeRate(rule map[string]any, now string) bool {
	until := strOf(rule["freeUntil"])
	return rule != nil && (until == "" || until > now)
}

type GenerationRate struct {
	Rule     map[string]any
	Kind     string
	PricedAs string
	Fallback bool
}

func (rate GenerationRate) Active() bool { return activeRate(rate.Rule, stamp()) }

// ResolveGenerationRate is shared by task quotes and the read-only admin preview.
func ResolveGenerationRate(rules []any, feature, model, resolution, workspace, imageModel string) GenerationRate {
	price := GenerationRate{Kind: feature, Rule: matchRule(rules, feature, model, resolution, workspace)}
	localUpscale := feature == "image-upscale" && model == provider.RealESRGANModel
	if price.Rule == nil && localUpscale {
		price.Rule = matchRule(rules, feature, imageModel, resolution, workspace)
		if price.Rule == nil {
			price.Rule = fallbackUpscalePrice(rules, workspace)
		}
	}
	if price.Rule == nil {
		if legacy := pricingFeatureOf(feature).LegacyKind; legacy != "" {
			price.Kind = legacy
			price.Rule = matchRule(rules, legacy, model, resolution, workspace)
			if price.Rule == nil && localUpscale {
				price.Rule = matchRule(rules, legacy, imageModel, resolution, workspace)
			}
		}
	}
	if price.Rule == nil && feature == provider.DirectorImageJob {
		price.Rule = map[string]any{"creditsPerCall": directorImageCredits}
	}
	if localUpscale && price.Rule != nil && strOf(price.Rule["model"]) != AllPricingModels {
		price.PricedAs = strOf(price.Rule["model"])
	}
	if price.Rule == nil {
		switch {
		case isTextPricingKind(price.Kind):
			price.Rule = textPriceRule(rules, price.Kind, model, workspace)
		case price.Kind == "image" || price.Kind == "shot-image" || price.Kind == "speech":
			price.Rule = matchRuleAnyKind(rules, price.Kind, workspace)
			if price.Rule == nil && price.Kind == "shot-image" {
				price.Rule = matchRuleAnyKind(rules, "image", workspace)
			}
		}
		if price.Rule != nil {
			price.Fallback = true
			price.PricedAs = strOf(price.Rule["model"])
		}
	}
	return price
}

func GenerationBaseCredits(rule map[string]any, seconds, inputSeconds int) int {
	credits := intVal(rule["creditsPerCall"])
	if rule["flatRate"] != true {
		credits += seconds*intVal(rule["creditsPerSecond"]) + inputSeconds*intVal(rule["creditsPerInputSecond"])
	}
	return credits
}

// QuoteJob 对齐 quotes.mjs quoteJob：按计价规则估算任务积分。
func QuoteJob(pricing map[string]any, cfg *provider.Config, project map[string]any, kind string, input map[string]any) (map[string]any, error) {
	rules := RulesOf(pricing)
	var assistantMessages []map[string]any
	var voiceMessages []map[string]any
	directVoice := false
	if kind == provider.VoiceDesignJob {
		asset, err := provider.VoiceDesignCharacter(project, strOf(input["assetId"]))
		if err != nil {
			return nil, err
		}
		directVoice = provider.IsSeedAudioModel(cfg.SpeechModel) || provider.BoundRoleVoice(asset, cfg.SpeechModel).ID != ""
		if !directVoice {
			request, err := provider.VoiceDesignInput(project, input)
			if err != nil {
				return nil, err
			}
			voiceMessages = provider.VoiceDesignMessages(request)
		}
	}
	if provider.IsCanvasTextJob(kind) {
		var err error
		assistantMessages, err = provider.CanvasTextMessages(input)
		if err != nil {
			return nil, err
		}
	}
	if kind == modeldb.JobInlineCanvasText {
		assistantMessages, _ = input["messages"].([]map[string]any)
	}
	item := func(target map[string]any, index int) (map[string]any, error) {
		p := project
		tk := strOf(target["kind"])
		if tk == "render" || tk == "subtitle-align" {
			return map[string]any{"index": index, "kind": "render", "credits": 0, "label": "视频合成", "model": "ffmpeg", "units": 1}, nil
		}
		// 画布多轨时间线：纯 ffmpeg 剪辑，不调任何模型，所以不扣积分。
		// 必须在这里短路 —— 走到下面会把时间线当模型任务计价，
		// 找不到就抛「模型 尚未配置积分计价」，用户连免费拼接都用不了。
		if tk == "timeline" {
			if strOf(target["canvasNodeKind"]) == "clip" {
				return map[string]any{"index": index, "kind": "timeline", "credits": 0, "label": "多轨剪辑", "model": "ffmpeg", "units": 1}, nil
			}
			return map[string]any{"index": index, "kind": "timeline", "credits": 0, "label": "多轨剪辑", "model": "ffmpeg", "units": 1}, nil
		}
		// 画布 image / text / speech 节点同样不吃 shot：它们的模型在节点自己身上。
		canvasNode := kind == "canvas-node"
		episodeID := strOf(target["episodeId"])
		if episodeID == "" && kind == "batch" {
			episodeID = strOf(input["episodeId"])
		}
		episode := findEpisode(p, episodeID)
		var shot map[string]any
		if tk == "video" && !canvasNode {
			shot = findShot(episode, worker.VideoShotID(target))
			if shot == nil {
				return nil, apperr.NotFound("计价镜头不存在")
			}
		}
		model := cfg.TextModel
		resolution := ""
		generation, _ := shot["generation"].(map[string]any)
		if tk == "speech" {
			model = cfg.SpeechModel
		} else if tk == "video" {
			// 分镜模型优先读镜头设置，再读已保存的分集模型；画布读节点设置。
			if canvasNode {
				generation = target
			} else {
				generation = provider.ShotVideoSettings(p, episode, shot)
			}
			model, resolution = provider.ResolveVideoSelection(generation, cfg)
		} else if tk == "image" || tk == "shot-image" {
			model = cfg.ImageModel
			// Batch asset jobs carry the project's chosen image model per target.
			if selected := strOf(target["model"]); selected != "" {
				model = selected
			}
		}
		// 画布节点的模型选择是一等公民：文本/图片节点都能在卡片上换模型，
		// 报价必须按用户实际选的那个算，否则「选了贵的模型、扣了便宜的积分」。
		if canvasNode && (tk == "image" || tk == "text" || tk == "speech") {
			if selected := strOf(target["model"]); selected != "" {
				model = selected
			}
		}
		workspace := PricingWorkspace(strOf(p["creationMode"]), kind)
		workspaceLabel := pricingWorkspaceLabel(workspace)
		feature := jobPricingFeature(kind, tk, p, target)
		price := ResolveGenerationRate(rules, feature, model, resolution, workspace, cfg.ImageModel)
		rule, pricingKind, pricedAs := price.Rule, price.Kind, price.PricedAs
		if price.Fallback {
			log.Printf("[billing] %s 任务没有 %s 的专用价目，暂按 %s 的价格计价（请在积分定价里补 %s）",
				pricingKind, model, pricedAs, model)
		}
		if rule == nil {
			if tk == "video" {
				return nil, apperr.WithStatus(409, fmt.Sprintf(
					"模型 %s 尚未配置积分计价（%s · %s），请选择已有计价的模型和清晰度",
					model, resolution, workspaceLabel))
			}
			return nil, apperr.WithStatus(409, fmt.Sprintf(
				"模型 %s 尚未配置积分计价%s，请选用当前工作区已有计价的模型，或联系管理员补充价目",
				model, pricingModelsHint(rules, pricingKind, workspace)))
		}
		if fu := strOf(rule["freeUntil"]); fu != "" && fu <= stamp() {
			return nil, apperr.WithStatus(409, "配音免费活动已结束，请管理员配置后续积分价格")
		}
		inputSeconds := 0
		if tk == "video" && strOf(generation["mode"]) == "video-reference" {
			refVideo, _ := shot["referenceVideo"].(map[string]any)
			inputSeconds = intVal(refVideo["duration"])
		}
		if inputSeconds > 0 && rule["flatRate"] != true && rule["creditsPerInputSecond"] == nil {
			return nil, apperr.WithStatus(409, fmt.Sprintf(
				"参考视频尚未配置积分计价（%s · %s · %s），请联系管理员填写「参考视频每秒积分」",
				model, resolution, workspaceLabel))
		}
		seconds := 0
		if tk == "video" {
			// 分段视频实际提交的是整段，报价也必须按整段时长计算；
			// 不能只按段首镜头计价，否则确认金额与执行成本不一致。
			if shot != nil && strOf(target["segmentId"]) != "" {
				seconds = segmentDuration(episode, strOf(target["segmentId"]))
				if seconds <= 0 {
					seconds = int(math.Ceil(floatOf(shot["duration"])))
				}
			} else if shot != nil {
				seconds = int(math.Ceil(floatOf(shot["duration"])))
			} else {
				seconds = intVal(target["duration"])
			}
			if seconds <= 0 {
				seconds = 5
			}
		}
		baseCredits := GenerationBaseCredits(rule, seconds, inputSeconds)
		var tokenPricing map[string]any
		if rule["inputPerThousand"] != nil && rule["flatRate"] != true {
			messages := assistantMessages
			if tk == provider.VoiceDesignJob {
				messages = voiceMessages
			}
			if canvasNode && strOf(target["canvasNodeKind"]) == "shot-breakdown" {
				request := provider.CanvasBreakdownInput{Script: strOf(target["prompt"]), Duration: intVal(target["duration"]), Language: strOf(project["language"]), Ratio: strOf(project["ratio"])}
				messages = request.Messages()
			}
			if messages == nil {
				messages = quoteMessages(cfg, tk, p, episode, target)
			}
			inputTokens := len(mustJSONBytes(messages)) + 2048 + index*(cfg.TextMaxTokens*4+4096)
			if tk == modeldb.JobInlineCanvasText {
				inputTokens += intVal(input["extraTokens"])
			}
			outputTokens := cfg.TextMaxTokens
			tokenPricing = map[string]any{
				"inputPerThousand":  intVal(rule["inputPerThousand"]),
				"outputPerThousand": intVal(rule["outputPerThousand"]),
				"inputTokens":       inputTokens,
				"outputTokens":      outputTokens,
			}
		}
		credits := baseCredits
		if tokenPricing != nil {
			credits += (intVal(tokenPricing["inputTokens"])*intVal(tokenPricing["inputPerThousand"]) + intVal(tokenPricing["outputTokens"])*intVal(tokenPricing["outputPerThousand"]) + 999) / 1000
		}
		if credits < 0 || credits > 10000000 {
			return nil, apperr.New("单项任务积分无效")
		}
		label := model
		if tk == "video" {
			label = fmt.Sprintf("视频 %ds · %s", seconds, model)
		}
		out := map[string]any{
			"index": index, "kind": tk, "model": model,
			"seconds": seconds, "credits": credits,
			"creditsPerCall": intVal(rule["creditsPerCall"]), "creditsPerSecond": intVal(rule["creditsPerSecond"]),
			"label": label, "units": 1,
		}
		// 画布节点带上 nodeId，前端据此把报价行对到画布上那一格。
		//
		// 刻意不放节点标题：报价 hash 是整份 items 的 sha256，
		// 标题一变用户确认过的报价就失效（409「报价已变化」），
		// 而「改个节点名字」跟花多少钱毫无关系。展示名由前端按 nodeId 查。
		if canvasNode {
			out["nodeId"] = strOf(target["canvasNodeId"])
			out["nodeKind"] = strOf(target["canvasNodeKind"])
		}
		if tokenPricing != nil {
			out["tokenPricing"] = tokenPricing
		}
		if rule["flatRate"] == true {
			out["flatRate"] = true
		}
		if featureRule := strOf(rule["kind"]); featureRule == feature && feature != tk {
			out["feature"] = feature
			out["featureLabel"] = pricingFeatureOf(feature).Label
		}
		if pricedAs != "" && pricedAs != model {
			// 告诉前端/日志：这次按哪个模型的价目表算的（UI 可据此提示「计价未同步」）。
			out["pricedAs"] = pricedAs
		}
		if fu := strOf(rule["freeUntil"]); fu != "" {
			out["freeUntil"] = fu
		}
		if resolution != "" {
			out["resolution"] = resolution
		}
		if inputSeconds > 0 {
			out["inputSeconds"] = inputSeconds
			out["creditsPerInputSecond"] = intVal(rule["creditsPerInputSecond"])
		}
		return out, nil
	}

	var items []any
	if kind == "canvas-node" {
		// 画布节点：与 batch 同构 —— 逐个 target 计价。
		//
		// 顺序即 canvas.Order 的拓扑顺序，与 worker 执行顺序一致；
		// 这样即使中途失败，也能对齐「前 N 项已计费」。
		targets, _ := input["targets"].([]any)
		if len(targets) > 200 {
			return nil, apperr.New("画布节点计价项目过多")
		}
		for i, raw := range targets {
			tm, ok := raw.(map[string]any)
			if !ok {
				return nil, apperr.New("画布节点计价项目无效")
			}
			it, e := item(tm, i)
			if e != nil {
				return nil, e
			}
			items = append(items, it)
		}
		if len(items) == 0 {
			return nil, apperr.WithStatus(409, "没有要计价画布节点")
		}
	} else if kind == "batch" {
		targets, _ := input["targets"].([]any)
		// 上限与 handler.validateBatch 的 batchTargetLimit 保持一致（200）。
		// 原来这里写 40，批次一放宽计价就会先报「批量计价项目无效」。
		if len(targets) > 200 {
			return nil, apperr.New("批量计价项目无效")
		}
		start := intVal(input["index"])
		for i := start; i < len(targets); i++ {
			tm, ok := targets[i].(map[string]any)
			if !ok {
				return nil, apperr.New("批量计价项目无效")
			}
			it, e := item(tm, i)
			if e != nil {
				return nil, e
			}
			items = append(items, it)
		}
	} else if kind == provider.VoiceDesignJob {
		steps := []string{provider.VoiceDesignJob, "speech"}
		if directVoice {
			steps = steps[1:]
		}
		for index, step := range steps {
			it, err := item(map[string]any{"kind": step}, index)
			if err != nil {
				return nil, err
			}
			items = append(items, it)
		}
	} else if kind == "outline" {
		episodes, _ := project["episodes"].([]any)
		// 故事大纲是一个用户动作，内部会按 4 集一批调用模型。
		// 报价只给一条明细，避免用户把“两批模型调用”看成“扣了两次费用”；
		// 实际结算仍按合并后的真实 token 用量计算。
		batches := (max(1, len(episodes), intVal(project["episodeCount"])) + 3) / 4
		it, e := item(map[string]any{"kind": kind}, 0)
		if e != nil {
			return nil, e
		}
		perCall := intVal(it["creditsPerCall"])
		if it["flatRate"] != true {
			perCall *= batches
		}
		if tokenPricing, ok := it["tokenPricing"].(map[string]any); ok {
			inputPerThousand := intVal(tokenPricing["inputPerThousand"])
			outputPerThousand := intVal(tokenPricing["outputPerThousand"])
			inputTokens := intVal(tokenPricing["inputTokens"])*batches +
				(batches-1)*batches/2*(cfg.TextMaxTokens*4+4096)
			outputTokens := cfg.TextMaxTokens * batches
			tokenPricing["inputTokens"] = inputTokens
			tokenPricing["outputTokens"] = outputTokens
			it["credits"] = perCall + (inputTokens*inputPerThousand+outputTokens*outputPerThousand+999)/1000
		} else {
			it["credits"] = perCall
		}
		it["creditsPerCall"] = perCall
		it["batches"] = batches
		it["label"] = "故事大纲"
		if batches > 1 && it["flatRate"] != true {
			it["label"] = fmt.Sprintf("故事大纲（合并 %d 批计费）", batches)
		}
		items = append(items, it)
	} else if kind == "shots" || kind == "shot-layout" {
		// 新后端文本生成为单次（无长分镜分批），对应原版 storyboardBatches 为 null 的单批分支。
		it, e := item(map[string]any{"kind": kind, "episodeId": strOf(input["episodeId"])}, 0)
		if e != nil {
			return nil, e
		}
		items = append(items, it)
	} else {
		target := map[string]any{"kind": kind}
		maps.Copy(target, input)
		target["kind"] = kind
		it, e := item(target, 0)
		if e != nil {
			return nil, e
		}
		items = append(items, it)
	}
	total := 0
	for _, it := range items {
		total += intVal(it.(map[string]any)["credits"])
	}
	if total < 0 || total > 10000000 {
		return nil, apperr.New("任务总积分无效")
	}
	quote := map[string]any{
		"version":   strOf(pricing["version"]),
		"projectId": strOf(project["id"]),
		"revision":  project["revision"],
		"kind":      kind,
		"items":     items,
		"total":     total,
		"currency":  "CNY",
	}
	if kind == "canvas-node" {
		// Other independent nodes may finish between quote and submission.
		// The accepted node list, models, durations and rates remain in the hash.
		delete(quote, "revision")
	}
	if assistantMessages != nil {
		// 只生成文字结果，画布自动保存不应使同一份报价失效。
		delete(quote, "revision")
		inputHash := sha256.Sum256(mustJSONBytes(assistantMessages))
		quote["inputHash"] = hex.EncodeToString(inputHash[:])
	}
	if kind == provider.DirectorImageJob {
		delete(quote, "revision")
		quote["inputHash"] = sha256hex(strOf(input["image"]))
		if targetKind := strOf(input["targetKind"]); targetKind != "" {
			quote["inputHash"] = sha256hex(string(mustJSONBytes([]string{strOf(input["image"]), targetKind, strOf(input["targetName"])})))
		}
	}
	if voiceMessages != nil {
		quote["inputHash"] = sha256hex(string(mustJSONBytes(voiceMessages)))
	}
	qj, _ := json.Marshal(quote)
	sum := sha256.Sum256(qj)
	quote["hash"] = hex.EncodeToString(sum[:])
	return quote, nil
}

// isTextPricingKind 判断是否是「按 token 计费、与具体模型弱相关」的文本类目。
// 这类目缺对应模型规则时允许退化到同类目规则。
//
// 图片/配音也允许同类目兜底：套餐可以先把新模型开放给用户，价目表稍后补。
// 兜底价格会在报价项里标 pricedAs，并写日志提醒管理员补精确价。视频不兜底：
// 视频按秒计价且模型差价很大，静默套用别的模型价格会把账算错。
func isTextPricingKind(kind string) bool {
	switch kind {
	case "outline", "assets", "shots", "rewrite", "next-episode":
		return true
	}
	return false
}

func textPriceRule(rules []any, kind, model, workspace string) map[string]any {
	if rule := matchRule(rules, kind, model, "", workspace); rule != nil {
		return rule
	}
	return matchRuleAnyKind(rules, kind, workspace)
}

// matchRuleAnyKind 保留剧本工作台的文本计价兜底，只使用当前工作区或通用规则。
func matchRuleAnyKind(rules []any, kind, workspace string) map[string]any {
	var best map[string]any
	bestRank := -1
	now := stamp()
	for _, r := range rules {
		rm, _ := r.(map[string]any)
		if strOf(rm["kind"]) != kind || strOf(rm["resolution"]) != "" || rm["exactModel"] == true || !activeRate(rm, now) {
			continue
		}
		if rank := priceRuleRank(rm, workspace); rank > bestRank {
			best, bestRank = rm, rank
		}
	}
	return best
}

func fallbackUpscalePrice(rules []any, workspace string) map[string]any {
	var best map[string]any
	bestRank := -1
	now := stamp()
	for _, raw := range rules {
		rule, _ := raw.(map[string]any)
		if strOf(rule["kind"]) != "image-upscale" || strOf(rule["resolution"]) != "" || !activeRate(rule, now) {
			continue
		}
		if rank := priceRuleRank(rule, workspace); rank > bestRank {
			best, bestRank = rule, rank
		}
	}
	return best
}

// pricingModelsHint 列出某个类目下已配置计价的模型，供报错时点名。
// 没有任何规则时返回空串（调用方拼进整句也不会出现空的括号）。
func pricingModelsHint(rules []any, kind, workspace string) string {
	seen := map[string]bool{}
	var models []string
	for _, r := range rules {
		rm, _ := r.(map[string]any)
		if strOf(rm["kind"]) != kind || priceRuleRank(rm, workspace) < 0 {
			continue
		}
		m := strOf(rm["model"])
		if m == "" || m == AllPricingModels || seen[m] {
			continue
		}
		seen[m] = true
		models = append(models, m)
	}
	if len(models) == 0 {
		return "（该任务类型下一条计价规则都没有）"
	}
	sort.Strings(models)
	return "（" + kind + " 类目现有：" + strings.Join(models, "、") + "）"
}

func matchRule(rules []any, kind, model, resolution, workspace string) map[string]any {
	var best map[string]any
	bestScore := -1
	for _, r := range rules {
		rm, _ := r.(map[string]any)
		m := strOf(rm["model"])
		if strOf(rm["kind"]) != kind || (m != model && m != AllPricingModels) {
			continue
		}
		res := strOf(rm["resolution"])
		if res != "" && res != resolution {
			continue
		}
		rank := priceRuleRank(rm, workspace)
		if rank < 0 {
			continue
		}
		// Uniform pricing takes priority over saved model prices in the same scope.
		score := rank * 4
		if m == AllPricingModels {
			score += 2
		}
		if res != "" {
			score++
		}
		if score > bestScore {
			best, bestScore = rm, score
		}
	}
	return best
}

func VideoPriceRule(pricing map[string]any, model, resolution, workspace string) map[string]any {
	return matchRule(RulesOf(pricing), "video", model, resolution, workspace)
}

func findEpisode(project map[string]any, id string) map[string]any {
	eps, _ := project["episodes"].([]any)
	for _, e := range eps {
		em, _ := e.(map[string]any)
		if strOf(em["id"]) == id {
			return em
		}
	}
	return nil
}

func segmentDuration(episode map[string]any, segmentID string) int {
	total := 0.0
	for _, id := range worker.SegmentShotIDs(episode, segmentID) {
		total += floatOf(findShot(episode, id)["duration"])
	}
	return int(math.Ceil(total))
}

func findShot(episode map[string]any, id string) map[string]any {
	shots, _ := episode["shots"].([]any)
	for _, s := range shots {
		sm, _ := s.(map[string]any)
		if strOf(sm["id"]) == id {
			return sm
		}
	}
	return nil
}

func mustJSONBytes(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// quoteMessages 复用 provider.TextMessages 估算 token 输入（与 GenerateText 同源）。
func quoteMessages(cfg *provider.Config, kind string, project, episode, target map[string]any) []map[string]any {
	return provider.TextMessages(kind, toTextProject(project), toTextEpisode(episode), target)
}

func toTextProject(project map[string]any) provider.TextProject {
	tp := provider.TextProject{}
	tp.ID = strOf(project["id"])
	tp.Title = strOf(project["title"])
	tp.Prompt = strOf(project["prompt"])
	tp.InputMode = strOf(project["inputMode"])
	tp.CreationMode = strOf(project["creationMode"])
	tp.Language = strOf(project["language"])
	tp.Style = strOf(project["style"])
	tp.Ratio = strOf(project["ratio"])
	tp.Duration = intVal(project["duration"])
	tp.EpisodeCount = intVal(project["episodeCount"])
	tp.Outline = strOf(project["outline"])
	if eps, ok := project["episodes"].([]any); ok {
		for _, e := range eps {
			if em, ok := e.(map[string]any); ok {
				tp.Episodes = append(tp.Episodes, toTextEpisode(em))
			}
		}
	}
	if assets, ok := project["assets"].([]any); ok {
		for _, a := range assets {
			if am, ok := a.(map[string]any); ok {
				tp.Assets = append(tp.Assets, provider.TextAsset{
					ID: strOf(am["id"]), Name: strOf(am["name"]), Kind: strOf(am["kind"]),
					Description: strOf(am["description"]), Archived: am["archived"] == true,
				})
			}
		}
	}
	return tp
}

func toTextEpisode(episode map[string]any) provider.TextEpisode {
	if episode == nil {
		return provider.TextEpisode{}
	}
	te := provider.TextEpisode{}
	te.ID = strOf(episode["id"])
	te.Title = strOf(episode["title"])
	te.Script = strOf(episode["script"])
	if shots, ok := episode["shots"].([]any); ok {
		for _, s := range shots {
			if sm, ok := s.(map[string]any); ok {
				te.Shots = append(te.Shots, provider.TextShot{
					ID: strOf(sm["id"]), Description: strOf(sm["description"]),
					Dialogue: strOf(sm["dialogue"]), Camera: strOf(sm["camera"]),
					Duration: floatOf(sm["duration"]),
				})
			}
		}
	}
	return te
}

func floatOf(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0
}
