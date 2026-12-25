package provider

import (
	"fmt"
	"regexp"
	"strings"

	"qianfilm/internal/apperr"
)

// 本文件对应 public/video-model-core.js 的纯函数：
// videoModelName / videoResolutions / videoDurationBounds / videoModelRetired / availableVideoModels。

var (
	cdance25Re         = regexp.MustCompile(`^cdance2\.5-`)
	cdanceMiniRe       = regexp.MustCompile(`^cdance2\.0-mini-`)
	cdanceFastRe       = regexp.MustCompile(`^cdance2\.0-fast-`)
	cdance20Re         = regexp.MustCompile(`^cdance2\.0-`)
	wan27Re            = regexp.MustCompile(`^wan2\.7-t2v`)
	cdanceRe           = regexp.MustCompile(`^cdance`)
	cdanceVideoModelRe = regexp.MustCompile(`^cdance2\.[05](?:-fast|-mini)?-\d{4}$`)
	// Yuanjet 网关上的另外两个视频模型。上游 /models 只返回 openai
	// endpoint，没有 type/capabilities，必须在这里维护能力。
	// 模型 ID 大小写以用户配置为准，匹配时忽略大小写；官方 ID 只有
	// happywan / happywan-prime，不要放宽到任意前缀，避免误吃别的模型。
	happywanRe  = regexp.MustCompile(`(?i)^happywan(?:-|$)`)
	museVideoRe = regexp.MustCompile(`^(?:muse-video(?:-cdn)?|magi-2)$`)

	// 火山方舟原生模型 ID（doubao-seedance-*）。
	//
	// 与 cdance* 是两套**逻辑 ID → 上游模型**的映射：cdance2.5-0807 是网关内部
	// 的逻辑名，doubao-seedance-2-5-260628 是方舟官方 ID。用户明确要求「原来的
	// 其他模型请求参数不要改，只适配这几个」，所以这两族在请求体构造上走**不同分支**，
	// 不能把 doubao-* 塞进 cdance 的规则里合并处理。
	//
	// 形状卡死成 `2-<大版本>[-能力]-<6位日期>`，而不是宽松的 `^doubao-seedance-`：
	// 后者会把 doubao-seedance-9-9-999999 这种拼错的 ID 一起放行，
	// 于是一个手抖的模型名能一路通过校验、到上游才炸，报错还指不到配置项。
	arkSeedanceRe = regexp.MustCompile(`^doubao-seedance-2-(?:0|5)(?:-(?:fast|mini|flash))?-\d{6}$`)
	// doubao-seedance-2-5-* / 2-5-flash-*：4–30 秒、支持参考音频、ratio 可自适应。
	arkSeedance25Re = regexp.MustCompile(`^doubao-seedance-2-5-`)
	// doubao-seedance-2-0-*：4–15 秒。
	arkSeedance20Re = regexp.MustCompile(`^doubao-seedance-2-0-`)
)

// isArkSeedance 判断是不是方舟原生 Seedance 模型 ID。
//
// 单独抽成函数而不是内联正则：请求体构造、能力判定、分辨率校验、日志
// 一共四处在用，散着写迟早有一处漏改（历史事故：分辨率校验与请求体用了
// 两套判据，前端能选、后端发出去被 400）。
func isArkSeedance(id string) bool { return arkSeedanceRe.MatchString(id) }

// videoModelName 对齐 videoModelName(id)。
func videoModelName(id string) string {
	if id == "minimax-h3" {
		return "MiniMax H3"
	}
	if happywanRe.MatchString(id) {
		return "HappyWan"
	}
	if museVideoRe.MatchString(id) {
		return "Muse Video"
	}
	// 方舟原生 ID 精确匹配：这几个名字是官方文档里的固定串，不要用正则拼，
	// 免得将来 2.6 / 2.7 撞上前缀被错认成 2.5。
	switch id {
	case "doubao-seedance-2-5-flash-261115":
		return "Seedance 2.5 Flash"
	case "doubao-seedance-2-5-260628":
		return "Seedance 2.5"
	case "doubao-seedance-2-0-260128":
		return "Seedance 2.0"
	}
	if cdance25Re.MatchString(id) {
		return "Seedance 2.5"
	}
	if cdanceMiniRe.MatchString(id) {
		return "Seedance 2.0 Mini"
	}
	if cdanceFastRe.MatchString(id) {
		return "Seedance 2.0 Fast"
	}
	if cdance20Re.MatchString(id) {
		return "Seedance 2.0"
	}
	if wan27Re.MatchString(id) {
		return "Wan 2.7"
	}
	return id
}

// videoResolutions 对齐 videoResolutions(id)。
func videoResolutions(id string) []string {
	if id == "minimax-h3" {
		return []string{"768p", "2k"}
	}
	if happywanRe.MatchString(id) {
		return []string{"480p", "720p", "1080p"}
	}
	if museVideoRe.MatchString(id) {
		// Sand.ai Muse / MAGI 原生接口只支持 1080p。
		return []string{"1080p"}
	}
	// 方舟原生 Seedance 的档位来自官方模型能力表。
	if isArkSeedance(id) {
		if strings.Contains(id, "-flash-") || strings.Contains(id, "-fast-") || strings.Contains(id, "-mini-") {
			return []string{"480p", "720p"}
		}
		return []string{"480p", "720p", "1080p", "4k"}
	}
	if cdanceRe.MatchString(id) {
		if strings.Contains(id, "mini") || strings.Contains(id, "fast") {
			return []string{"480p", "720p"}
		}
		return []string{"480p", "720p", "1080p"}
	}
	if id == "" || wan27Re.MatchString(id) {
		return []string{"720p", "1080p"}
	}
	return nil
}

// QualityChoices exposes only the resolution values supported by a specific video model.
func QualityChoices(id string) []string { return videoResolutions(id) }

// VideoResolutions 导出 videoResolutions 给 handler 复用。
//
// 清晰度白名单只允许有一份定义。handler 曾经自己抄了一份「720p / 1080p」，
// 结果 Seedance Mini/Fast 的 480p（以及 minimax-h3 的 768p / 2k）在前端能选、
// 保存时报「视频清晰度无效」—— 现在统一走这里。
func VideoResolutions(id string) []string { return videoResolutions(id) }

// videoDurationBounds 对齐 videoDurationBounds(id, apiStyle)。
func videoDurationBounds(id string) (min, max int) {
	if id == "minimax-h3" {
		return 4, 15
	}
	if happywanRe.MatchString(id) {
		// 官方 DashScope 契约是 2–45 秒。Yuanjet 的兼容层可能更严（4 秒起），
		// 后台「模型能力」里可以按当前网关覆盖成 4–45。
		return 2, 45
	}
	if museVideoRe.MatchString(id) {
		// Sand.ai 原生接口 4–30 秒；duration=-1 由模型自选。
		return 4, 30
	}
	// cdance 全线最短 4 秒 —— 不管走哪种通道。
	//
	// 若把 2–3 秒的分段在本地校验里放行，会被原样发给上游，
	// 再由服务商按「时长须为 4–15 秒」打回。2026-11-16「分段5 生成 3 秒」
	// 那次就是这么漏出去的：后端因 id 重复把 4 镜段降级成单镜 3 秒，
	// 本地校验放行，用户看到的却是界面上的 12 秒。
	// 校验器存在的意义就是「别把注定失败的请求发出去」，所以下限必须
	// 按服务商的真实下限来。
	if cdanceRe.MatchString(id) {
		if cdance25Re.MatchString(id) {
			return 4, 30
		}
		return 4, 15
	}
	// 方舟原生 Seedance 的时长区间按官方能力表：
	//   2.5 系列（含 flash）4–30 秒；2.0 系列 4–15 秒。
	// 另外两族都接受 duration=-1（由模型自选时长），那是请求体层面的事，
	// 校验区间仍然按真实上下限卡住，避免把注定失败的请求发出去。
	if isArkSeedance(id) {
		if arkSeedance25Re.MatchString(id) {
			return 4, 30
		}
		return 4, 15
	}
	return 2, 15
}

// ValidateVideoDuration 校验当前模型支持的固定输出时长。
func ValidateVideoDuration(model string, duration int) error {
	minSec, maxSec := videoDurationBounds(model)
	if duration < minSec || duration > maxSec {
		return apperr.WithStatus(409, fmt.Sprintf("AI 视频时长须为 %d–%d 秒（收到 %d 秒）", minSec, maxSec, duration))
	}
	return nil
}

// videoSegmentBounds 返回当前视频模型支持的「单个视频分段」时长区间（秒）。
//
// 一个分段 = 一次视频生成请求（worker 把段内子镜头拼成一条脚本、duration 取段总和），
// 所以分段上限必须是模型能生成的时长，超过上游直接拒绝（videoDurationBounds 就是
// 请求前的校验）。以前分镜规划不认这个区间，写死 5–15 秒：Seedance 2.5 明明支持
// 30 秒，也被压到 15 秒，一句 17 秒的对白当场判死。这里统一取模型的真实区间。
func videoSegmentBounds(cfg *Config) (int, int) {
	model := ""
	if cfg != nil {
		model = cfg.VideoModel
	}
	minSec, maxSec := videoDurationBounds(model) // 未匹配到型号时返回 2–15
	if cfg != nil {
		minSec, maxSec = cfg.VideoModelDurationBounds(model)
	}
	if minSec < 2 {
		minSec = 2
	}
	if maxSec < minSec {
		maxSec = minSec
	}
	if maxSec > 60 {
		maxSec = 60
	}
	return minSec, maxSec
}

// videoModelRetired 对齐原 video-model-core.js 的 videoModelRetired。
//
// 原版把 minimax-h3 标为停用（seedance-provider.mjs:13 直接 409），原因是
// 该模型不吃多张参考图，做不了角色一致性。本项目一度因为「cdance 通道全部 502」
// 而放开它来保证能出片 —— **那个前提在 2026-11-14 已不成立**：
// cdance2.5-0807 实测正常出片，且三个角色 + 道具全部与参考图一致。
//
// 但这里仍然返回 false（继续放开），理由不是能力，而是**存量数据**：
// 库里有 74 个镜头把 generation.model 钉死成 minimax-h3，一旦标停用，
// 这些镜头点重新生成会直接 409，用户手上的项目当场打不开。
// 它们全部已有首帧、走 frames 模式，只靠首帧锁人仍可出片，不会硬失败。
//
// 真正该做的拦截在别处，不要在这里补：minimax 带多张参考图时由
// videoRequest 明确报错（refUnsupportedModelMsg），绝不静默降级。
// 等存量镜头自然淘汰、或做一次数据迁移之后，再把这里改回 `id == "minimax-h3"`。
func videoModelRetired(id string) bool { return false }

// availableVideoModels 对齐 availableVideoModels(models)。
func availableVideoModels(models []string) []string {
	var out []string
	for _, id := range models {
		if !videoModelRetired(id) {
			out = append(out, id)
		}
	}
	return out
}

// ResolveVideoSelection 供报价、套餐校验和执行共用。只有未指定清晰度时才取默认档。
func ResolveVideoSelection(value map[string]any, cfg *Config) (model, resolution string) {
	model = strings.TrimSpace(strOf(value["model"]))
	if model == "" {
		model = strings.TrimSpace(cfg.VideoModel)
	}
	resolution = strings.ToLower(strings.TrimSpace(strOf(value["resolution"])))
	if resolution == "" {
		allowed := videoResolutions(model)
		if cfg != nil {
			allowed = cfg.VideoModelResolutions(model)
		}
		resolution = cfg.VideoDefaultResolutions[model]
		if resolution == "" {
			resolution = strings.ToLower(strings.TrimSpace(cfg.VideoResolution))
		}
		if len(allowed) > 0 && !containsStr(allowed, resolution) {
			resolution = allowed[0]
		}
	}
	return model, resolution
}

// ShotVideoSettings supplies the episode's model and resolution when a shot
// has no override. An explicit shot model never inherits another model's resolution.
func ShotVideoSettings(project, episode, shot map[string]any) map[string]any {
	generation, _ := shot["generation"].(map[string]any)
	defaults, _ := episode["generation"].(map[string]any)
	model := strings.TrimSpace(strOf(generation["model"]))
	episodeModel := strings.TrimSpace(strOf(defaults["model"]))
	if episodeModel == "" {
		if model != "" || strings.TrimSpace(strOf(project["videoModel"])) == "" {
			return generation
		}
		settings := cloneMap(generation)
		settings["model"] = strOf(project["videoModel"])
		return settings
	}
	if model != "" && model != episodeModel {
		return generation
	}
	settings := cloneMap(generation)
	if model == "" {
		settings["model"] = episodeModel
	}
	if strings.TrimSpace(strOf(settings["resolution"])) == "" && strings.TrimSpace(strOf(defaults["resolution"])) != "" {
		settings["resolution"] = defaults["resolution"]
	}
	return settings
}

// ApplyJobModels 在配置副本上恢复入队时保存的模型和清晰度。
func (cfg *Config) ApplyJobModels(models map[string]any) {
	for key, field := range map[string]*string{"text": &cfg.TextModel, "image": &cfg.ImageModel} {
		if model := strOf(models[key]); model != "" {
			*field = model
		}
	}
	if model := strOf(models["speech"]); model != "" {
		cfg.SelectSpeechModel(model)
		if alias, ok := models["speechGatewayModel"].(string); ok {
			cfg.SpeechGatewayModel = alias
		}
	}
	if maxTokens := intOf(models["textMaxTokens"]); maxTokens > 0 {
		cfg.TextMaxTokens = maxTokens
	}
	if raw, ok := models["textModels"].([]any); ok {
		cfg.TextModels = make([]string, 0, len(raw))
		for _, value := range raw {
			if model := strOf(value); model != "" {
				cfg.TextModels = append(cfg.TextModels, model)
			}
		}
	}
	if raw, ok := models["imageModels"].([]any); ok {
		cfg.ImageModels = make([]string, 0, len(raw))
		for _, value := range raw {
			if model := strOf(value); model != "" {
				cfg.ImageModels = append(cfg.ImageModels, model)
			}
		}
	}
	if model, ok := models["video"].(string); ok {
		cfg.VideoModel = model
	}
	if resolution, ok := models["videoResolution"].(string); ok {
		cfg.VideoResolution = resolution
		cfg.VideoDefaultResolutions = nil
	}
	if raw, ok := models["videoDefaultResolutions"].(map[string]any); ok {
		cfg.VideoDefaultResolutions = make(map[string]string, len(raw))
		for model, value := range raw {
			cfg.VideoDefaultResolutions[model] = strOf(value)
		}
	}
}

func (cfg *Config) VideoModelEnabled(model string) bool {
	if model == "" || videoModelRetired(model) || !cfg.VideoPlatformEnabled(model) {
		return false
	}
	if selected := cfg.ForVideoModel(model); cfg.Mode == "live" && selected.videoRouteBound && !selected.boundVideoConnectionReady() {
		return false
	}
	if len(cfg.VideoModels) == 0 {
		return model == strings.TrimSpace(cfg.VideoModel)
	}
	return containsStr(cfg.VideoModels, model)
}

func (cfg *Config) ValidateVideoSelection(model, resolution string) error {
	if err := cfg.CheckVideoPlatform(model); err != nil {
		return err
	}
	if videoModelRetired(model) {
		return apperr.WithStatus(409, "此视频模型已停用，请重新选择视频模型")
	}
	if !cfg.VideoModelEnabled(model) {
		return apperr.WithStatus(409, "视频模型尚未开通")
	}
	if cfg.ForVideoModel(model).VideoProvider == BeatAPIProvider {
		return cfg.validateBeatAPIVideo(model, resolution)
	}
	if !containsStr(cfg.VideoModelResolutions(model), resolution) {
		return apperr.WithStatus(409, "当前模型不支持所选生成分辨率")
	}
	return nil
}

// normalizeVideoSettings 校验生成设置，返回 {mode, model, resolution, audio}。
func normalizeVideoSettings(value map[string]any, cfg *Config) (mode, model, resolution string, audio bool, err error) {
	model, resolution = ResolveVideoSelection(value, cfg)
	mode = strOf(value["mode"])
	if mode == "" {
		mode = "auto"
	}
	if err := cfg.ValidateVideoSelection(model, resolution); err != nil {
		return "", "", "", false, err
	}
	if !containsStr([]string{"auto", "text", "reference", "frames", "video-reference"}, mode) {
		return "", "", "", false, apperr.WithStatus(409, "视频生成模式无效")
	}
	audio = model == "minimax-h3" || value["audio"] != false
	return mode, model, resolution, audio, nil
}
