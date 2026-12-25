package billing

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

// 套餐的「生效权限」。
//
// 为什么要有这一层：
//   benefits 只是给前台看的一段多行文案，运行时没有任何地方读它 ——
//   运营在后台给基础套餐写「仅限使用 glm-5.2」，用户照样能用全站模型。
//   这里把真正要拦的东西结构化：模型白名单、功能开关、数量额度，
//   和展示文案分开存（data.entitlements），互不影响。
//
// 分组口径与 benefits 完全一致：`<kind>:<档位>`，同档位的月付与年付共享一份，
// 运营改一次两个周期一起生效（ProductIDsOfGroup）。
//
// 空的语义一律是「不限」：
//   模型为空 → 用全局 .env 里配的模型，且不拦；
//   额度为 0 → 用全局配置；MaxResolution 为空 → 不限清晰度。
// 这样没配过的套餐行为与改造前完全一致，不会一上线把老用户锁死。

// An empty list inherits the site's models. The first model is the default
// for tasks without a model selector.
type EntitlementModels struct {
	Text   []string `json:"text"`
	Image  []string `json:"image"`
	Speech []string `json:"speech"`
	Video  []string `json:"video"`
}

// EntitlementFeatures 功能开关。目前只放「真的执行得起来」的两项：
//   - Canvas：创建项目时选「画布模式」
//   - MaxResolution：视频生成清晰度上限（480p / 720p / 768p / 1080p / 2k / 4k）
//
// 刻意没有放「去水印」「1080P 导出」这类：当前流水线里根本没有加水印、
// 也没有按清晰度导出的代码，做成开关就是给运营一个假按钮。
type EntitlementFeatures struct {
	Canvas        bool   `json:"canvas"`
	MaxResolution string `json:"maxResolution"`
}

// UnlimitedQuota explicitly opts out of the per-user cap.
const UnlimitedQuota = -1

// ResolveQuota returns zero for an unlimited quota and a positive value for a cap.
func ResolveQuota(packageLimit, fallback int) int {
	if packageLimit == UnlimitedQuota {
		return 0
	}
	if packageLimit > 0 {
		return packageLimit
	}
	return max(0, fallback)
}

// EntitlementLimits 数量额度，0 表示沿用全局配置，-1 表示不设个人上限。
type EntitlementLimits struct {
	Projects  int `json:"projects"`
	StorageMB int `json:"storageMB"`
	DailyAI   int `json:"dailyAI"`
	// 并发数量：0 = 沿用全局配置 / 不限。
	// ImageParallel / VideoParallel 管「一键批量」；CanvasParallel 管画布一次运行多个节点。
	ImageParallel  int `json:"imageParallel"`
	VideoParallel  int `json:"videoParallel"`
	CanvasParallel int `json:"canvasParallel"`
}

// Entitlements 某一档套餐的完整权限。
type Entitlements struct {
	// Source 命中的分组键（`membership:2` / `free`），报错与日志用。
	Source   string              `json:"source"`
	Models   EntitlementModels   `json:"models"`
	Features EntitlementFeatures `json:"features"`
	Limits   EntitlementLimits   `json:"limits"`
}

// 清晰度档位表。768p 是网关给出的中间档，2k 按 1440 算。
var resolutionRanks = map[string]int{
	"480p": 480, "720p": 720, "768p": 768, "1080p": 1080, "2k": 1440, "4k": 2160,
}

// DefaultEntitlements 未配置时的权限：什么都不限。
func DefaultEntitlements() Entitlements {
	return Entitlements{Features: EntitlementFeatures{Canvas: true}}
}

// ParseEntitlements 从商品数据里的 data.entitlements 解析。
// 兼容 map、JSON 字符串、nil —— 老数据没有这个字段时要安静地退化成「不限」。
func ParseEntitlements(raw any) Entitlements {
	out := DefaultEntitlements()
	var obj map[string]any
	switch v := raw.(type) {
	case map[string]any:
		obj = v
	case string:
		if strings.TrimSpace(v) == "" {
			return out
		}
		if err := json.Unmarshal([]byte(v), &obj); err != nil {
			return out
		}
	case []byte:
		if err := json.Unmarshal(v, &obj); err != nil {
			return out
		}
	default:
		return out
	}
	if obj == nil {
		return out
	}

	if m, ok := obj["models"].(map[string]any); ok {
		out.Models.Text = stringsOf(m["text"])
		out.Models.Image = stringsOf(m["image"])
		out.Models.Speech = stringsOf(m["speech"])
		out.Models.Video = stringsOf(m["video"])
	}
	if f, ok := obj["features"].(map[string]any); ok {
		// canvas 缺省为 true：只有显式写了 false 才算关掉
		if v, exists := f["canvas"]; exists && v != nil {
			out.Features.Canvas = truthy(v)
		}
		out.Features.MaxResolution = normalizeResolution(strOf(f["maxResolution"]))
	}
	if l, ok := obj["limits"].(map[string]any); ok {
		out.Limits.Projects = normalizeQuota(l["projects"], 100000)
		out.Limits.StorageMB = normalizeQuota(l["storageMB"], 10000000)
		out.Limits.DailyAI = normalizeQuota(l["dailyAI"], 1000000)
		out.Limits.ImageParallel = clampInt(intVal(l["imageParallel"]), 0, 100)
		out.Limits.VideoParallel = clampInt(intVal(l["videoParallel"]), 0, 100)
		out.Limits.CanvasParallel = clampInt(intVal(l["canvasParallel"]), 0, 100)
	}
	return out
}

func normalizeQuota(raw any, ceiling int) int {
	value := intVal(raw)
	if value == UnlimitedQuota {
		return UnlimitedQuota
	}
	return clampInt(value, 0, ceiling)
}

// EntitlementsMap 写回商品数据用的形态（字段名与 ParseEntitlements 对应）。
func EntitlementsMap(e Entitlements) map[string]any {
	return map[string]any{
		"models": map[string]any{
			"text": append([]string{}, e.Models.Text...), "image": append([]string{}, e.Models.Image...),
			"speech": append([]string{}, e.Models.Speech...), "video": append([]string{}, e.Models.Video...),
		},
		"features": map[string]any{
			"canvas": e.Features.Canvas, "maxResolution": e.Features.MaxResolution,
		},
		"limits": map[string]any{
			"projects": e.Limits.Projects, "storageMB": e.Limits.StorageMB,
			"dailyAI":       e.Limits.DailyAI,
			"imageParallel": e.Limits.ImageParallel, "videoParallel": e.Limits.VideoParallel,
			"canvasParallel": e.Limits.CanvasParallel,
		},
	}
}

// NormalizeEntitlements 校验后台提交的权限。
// 只做形状与取值范围的清洗（模型名长度、清晰度档位、额度上下限），
// 不做「模型是否存在」的校验 —— 网关模型清单会变，写死会误伤。
func NormalizeEntitlements(raw any) (map[string]any, error) {
	ent := ParseEntitlements(raw)
	for label, models := range map[string][]string{
		"文本模型": ent.Models.Text, "图片模型": ent.Models.Image, "配音模型": ent.Models.Speech, "视频模型": ent.Models.Video,
	} {
		if len(models) > 100 {
			return nil, apperr.New(label + "最多选择 100 个")
		}
		for _, id := range models {
			if len([]rune(id)) > 100 {
				return nil, apperr.New(label + "名称过长")
			}
		}
	}
	// 校验看原文才能区分「写错的值」与「空」；大小写不算写错（1080P 与 1080p 同义），
	// 归一化交给 normalizeResolution 统一转小写。
	if raw, exists := resolutionRaw(raw); exists {
		if v := strings.ToLower(raw); v != "" && resolutionRanks[v] == 0 {
			return nil, apperr.New("清晰度上限只能选 480p / 720p / 768p / 1080p / 2k / 4k，或留空表示不限")
		}
	}
	return EntitlementsMap(ent), nil
}

// resolutionRaw 取原始提交里的 maxResolution，用于区分「写错的值」与「空」。
// ParseEntitlements 会把不认识的值静默归一成空串，校验时必须看原文。
func resolutionRaw(raw any) (string, bool) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return "", false
	}
	f, ok := obj["features"].(map[string]any)
	if !ok {
		return "", false
	}
	v, ok := f["maxResolution"]
	if !ok {
		return "", false
	}
	return strings.TrimSpace(strOf(v)), true
}

func normalizeResolution(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if resolutionRanks[v] > 0 {
		return v
	}
	return ""
}

func stringsOf(v any) []string {
	out := []string{}
	add := func(value string) {
		if value = strings.TrimSpace(value); value != "" && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	switch list := v.(type) {
	case string:
		add(list) // Existing plans stored one model as a string.
	case []string:
		for _, s := range list {
			add(s)
		}
	case []any:
		for _, item := range list {
			add(strOf(item))
		}
	}
	return out
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// AllowsVideoModel 视频模型是否在授权内。空列表 = 不限制。
func (e Entitlements) AllowsVideoModel(model string) bool {
	return e.AllowsModel("video", model)
}

func (e Entitlements) ModelsFor(kind string) []string {
	switch kind {
	case "text":
		return e.Models.Text
	case "image":
		return e.Models.Image
	case "speech":
		return e.Models.Speech
	case "video":
		return e.Models.Video
	}
	return nil
}

func (e Entitlements) AllowsModel(kind, model string) bool {
	allowed := e.ModelsFor(kind)
	return len(allowed) == 0 || slices.Contains(allowed, model)
}

// AllowsResolution 清晰度是否在上限内。空上限 = 不限制。
func (e Entitlements) AllowsResolution(res string) bool {
	limit := e.Features.MaxResolution
	if limit == "" {
		return true
	}
	rank := resolutionRanks[strings.ToLower(strings.TrimSpace(res))]
	// 没填清晰度 = 走全局默认，默认档位不再额外拦（否则等于悄悄换档）
	if rank == 0 {
		return true
	}
	return rank <= resolutionRanks[limit]
}

// Active 是否有任何一项真的配了限制（用于前端提示「本套餐受限」）。
func (e Entitlements) Active() bool {
	return len(e.Models.Text)+len(e.Models.Image)+len(e.Models.Speech) > 0 ||
		len(e.Models.Video) > 0 || !e.Features.Canvas ||
		e.Features.MaxResolution != "" ||
		e.Limits.Projects > 0 || e.Limits.StorageMB > 0 || e.Limits.DailyAI > 0 ||
		e.Limits.ImageParallel > 0 || e.Limits.VideoParallel > 0 || e.Limits.CanvasParallel > 0
}

// ResolveEntitlements 解析某个用户的生效权限。
//
//	member 来自 store.MembershipState（active / kind / tier）；
//	没有生效会员时用 policy 里的 freeEntitlements（「免费档」）；
//	分组在 products 里找不到时同样退化成免费档 —— 商品被删掉不该让老会员直接失去权限判定。
func ResolveEntitlements(products []map[string]any, policy, member map[string]any) Entitlements {
	if member != nil && truthy(member["active"]) {
		kind := strOf(member["kind"])
		tier := intVal(member["tier"])
		if kind != "" && tier > 0 {
			key := kind + ":" + fmtInt(tier)
			if raw, ok := entitlementsOfGroup(products, key); ok {
				ent := ParseEntitlements(raw)
				ent.Source = key
				return ent
			}
		}
		// 老订单里没有 kind 字段时，按会员套餐兜底
		if tier > 0 {
			if raw, ok := entitlementsOfGroup(products, "membership:"+fmtInt(tier)); ok {
				ent := ParseEntitlements(raw)
				ent.Source = "membership:" + fmtInt(tier)
				return ent
			}
		}
	}
	ent := DefaultEntitlements()
	if policy != nil {
		ent = ParseEntitlements(policy["freeEntitlements"])
	}
	ent.Source = "free"
	return ent
}

// entitlementsOfGroup 取某分组**已上架**商品的权限（没有已上架的就取版本最高的）。
// 与 BenefitGroups 的取值口径一致：草稿改了不该立刻影响线上用户。
func entitlementsOfGroup(products []map[string]any, key string) (any, bool) {
	var picked any
	var pickedPublished bool
	var pickedVersion int
	found := false
	for _, p := range products {
		data, ok := p["data"].(map[string]any)
		if !ok {
			continue
		}
		if benefitGroupKey(data) != key {
			continue
		}
		raw, exists := data["entitlements"]
		if !exists || raw == nil {
			continue
		}
		published := truthy(p["published"])
		version := intVal(p["version"])
		better := !found || (published && !pickedPublished) || (published == pickedPublished && version > pickedVersion)
		if better {
			picked, pickedPublished, pickedVersion, found = raw, published, version, true
		}
	}
	return picked, found
}

// EntitlementsOfProduct 供后台编辑页使用：直接读某个商品的权限。
func EntitlementsOfProduct(data map[string]any) map[string]any {
	ent := ParseEntitlements(data["entitlements"])
	return EntitlementsMap(ent)
}

// ---- 任务侧：把权限落到「这次到底调哪个模型」 ----

// EffectiveConfig 按权限覆盖全局模型配置。
// 只覆盖有配置的类目；没配就沿用 .env 里的全局值 —— 所以未配置的套餐行为不变。
func EffectiveConfig(ent Entitlements, base *provider.Config) *provider.Config {
	if base == nil {
		return nil
	}
	cfg := *base
	if len(ent.Models.Text) > 0 {
		cfg.TextModel = ent.Models.Text[0]
	}
	if len(ent.Models.Image) > 0 {
		cfg.ImageModel = ent.Models.Image[0]
	}
	if len(ent.Models.Speech) > 0 {
		cfg.SelectSpeechModel(ent.Models.Speech[0])
	}
	return &cfg
}

// CheckJobModels 校验这次任务涉及的模型与清晰度是否在套餐权限内。
//
// 文本/图片/配音不存在「用户选模型」的动作，所以不校验、直接覆盖；
// 视频是用户在生成设置里真的会挑的（shot.generation.model），必须拦在这里 ——
// 前端下拉被过滤只是体验，真正的门在这里。
func CheckJobModels(ent Entitlements, cfg *provider.Config, project map[string]any, kind string, input map[string]any) error {
	if kind == "video" {
		return checkVideoTarget(ent, cfg, project, input, strOf(input["episodeId"]), false)
	}
	if kind == "batch" || kind == "canvas-node" {
		list, _ := input["targets"].([]any)
		for _, item := range list {
			target, _ := item.(map[string]any)
			targetKind := strOf(target["kind"])
			if kind == "canvas-node" && targetKind != "video" {
				chosen := strOf(target[canvas.TargetModel])
				if chosen == provider.RealESRGANModel && strOf(target[canvas.TargetOperation]) == "image-upscale" {
					continue
				}
				if chosen != "" && !ent.AllowsModel(targetKind, chosen) {
					if target[canvas.TargetImageReferenceRequired] == true {
						return apperr.Forbidden(fmt.Sprintf("当前套餐未开放此功能使用的图片模型 %s，请联系管理员", chosen))
					}
					return apperr.WithStatus(403, fmt.Sprintf("当前套餐未开放模型 %s，请在画布节点中重新选择", chosen))
				}
			}
			if targetKind != "video" {
				continue
			}
			episodeID := strOf(target["episodeId"])
			if episodeID == "" {
				episodeID = strOf(input["episodeId"])
			}
			if err := checkVideoTarget(ent, cfg, project, target, episodeID, kind == "canvas-node"); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkVideoTarget(ent Entitlements, cfg *provider.Config, project, target map[string]any, episodeID string, canvasNode bool) error {
	generation := target
	location := "画布节点"
	if !canvasNode {
		episode := findEpisode(project, episodeID)
		shot := findShot(episode, worker.VideoShotID(target))
		if shot == nil {
			return nil // 镜头不存在由 validateJob 处理。
		}
		generation = provider.ShotVideoSettings(project, episode, shot)
		location = "生成设置"
	}
	model, res := provider.ResolveVideoSelection(generation, cfg)
	if err := cfg.CheckVideoPlatform(model); err != nil {
		return err
	}
	workspace := PricingWorkspace(strOf(project["creationMode"]), "video")
	if canvasNode {
		workspace = "canvas"
	}
	if policy := cfg.WorkspaceModelPolicy(workspace, "video"); policy.Configured() &&
		(!cfg.VideoModelEnabled(model) || (len(policy.Models) > 0 && !slices.Contains(policy.Models, model))) {
		return apperr.Forbidden("当前创作模式未开放此视频模型，请重新选择")
	}
	if !ent.AllowsVideoModel(model) {
		return apperr.WithStatus(403, fmt.Sprintf(
			"当前套餐不支持视频模型 %s，可用模型：%s", model, strings.Join(ent.Models.Video, "、")))
	}
	if !ent.AllowsResolution(res) {
		return apperr.WithStatus(403, fmt.Sprintf(
			"当前套餐最高支持 %s 清晰度，请在%s里调低后再试", ent.Features.MaxResolution, location))
	}
	if cfg.Mode == "live" {
		return cfg.ValidateVideoSelection(model, res)
	}
	return nil
}
