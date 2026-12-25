package handler

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

// validateJob 对齐原 index.mjs 的 validateJob：入队前的前置校验。
// 只迁移与数据/确认态相关的守卫；纯 provider 请求构造（imageRequest 等）
// 由 worker 执行阶段完成，不在此重复。
func validateJob(p *domain.Project, cfg *provider.Config, kind string, input map[string]any) error {
	if _, hasReferenceMode := input["imageReferenceMode"]; hasReferenceMode && kind != "image" {
		return apperr.New("参考图模式用于单个资产的图片生成")
	}
	switch kind {
	case "batch":
		return validateBatch(p, cfg, input)
	case "canvas-node":
		return validateCanvasNodes(p, cfg, input)
	case domain.EpisodeMergeJob:
		draft := p.EpisodeMerges[strOf(input["mergeId"])]
		if p.Archived || p.CreationMode == "canvas" || draft == nil {
			return apperr.NotFound("找不到可导出的合并草稿")
		}
		if input["mergeRevision"] != float64(draft.Revision) {
			return apperr.Conflict("合并草稿已更新，请重新打开后再导出")
		}
		if input["recognizeTimelineSubtitles"] == true && !cfg.AsrReady() {
			return apperr.Conflict(cfg.AsrHint())
		}
		_, err := canvas.ResolveRun(&domain.Project{Canvas: &draft.Board, Ratio: p.Ratio}, domain.EpisodeMergeTimelineID)
		return err
	case provider.DirectorImageJob:
		if p.CreationMode != "canvas" || p.Archived || strOf(input["image"]) == "" {
			return apperr.New("请在创作中的自由画布选择识图素材")
		}
		if err := validateDirectorImageTarget(input); err != nil {
			return err
		}
		return validateDirectorImageModel(cfg)
	case provider.CanvasStructureJob, provider.CanvasPromptOptimizeJob, provider.CanvasSubtitleTranslateJob:
		if p.CreationMode != "canvas" || p.Archived {
			return apperr.WithStatus(409, "请在创作中的自由画布使用此功能")
		}
		if _, err := provider.CanvasTextMessages(input); err != nil {
			return err
		}
		if cfg.Mode != "live" {
			return apperr.WithStatus(503, "演示模式未连接文本模型，请先配置文本服务")
		}
		return cfg.AssertReady("text")
	case provider.VoiceDesignJob:
		if p.Archived || cfg.Mode != "live" {
			return apperr.Conflict("AI 生成音色需要可编辑的角色和已启用的语音服务")
		}
		project := projectToMap(p)
		asset, err := provider.VoiceDesignCharacter(project, strOf(input["assetId"]))
		if err != nil {
			return err
		}
		if voice := provider.BoundRoleVoice(asset, cfg.SpeechModel); voice.ID != "" {
			return cfg.ValidateBoundRoleVoice(voice)
		}
		if provider.IsSeedAudioModel(cfg.SpeechModel) {
			if _, refs, err := provider.SeedAudioJobInputs(input); err != nil {
				return err
			} else if err := refs.Validate(""); err != nil {
				return err
			}
			return cfg.AssertReady("speech")
		}
		if _, err := provider.VoiceDesignInput(project, input); err != nil {
			return err
		}
		if err := cfg.AssertReady("text"); err != nil {
			return err
		}
		return cfg.AssertReady("speech")
	case "speech":
		// 台词配音：对齐 dubbing.mjs dubbingTarget 的入队前校验；
		// 试听类任务（preview / 无 lineId）不经过台词校验。
		if lineID := strOf(input["lineId"]); lineID != "" {
			e, err := episodeOf(p, strOf(input["episodeId"]))
			if err != nil {
				return err
			}
			s, err := shotOf(e, strOf(input["shotId"]))
			if err != nil {
				return err
			}
			dub, _ := s.Dubbing.(map[string]any)
			var lines []any
			if dub != nil {
				lines, _ = dub["lines"].([]any)
			}
			var line map[string]any
			for _, raw := range lines {
				if lm, ok := raw.(map[string]any); ok && lm["id"] == lineID {
					line = lm
					break
				}
			}
			if line == nil {
				return apperr.NotFound("配音台词不存在")
			}
			if (dub != nil && dub["enabled"] == false) || line["enabled"] == false {
				return apperr.New("请先启用镜头和台词配音")
			}
			var versions []any
			versions, _ = line["versions"].([]any)
			if len(versions) >= 20 {
				return apperr.New("每句最多保留 20 个配音版本，请新增台词继续")
			}
			voice, err := dubLineVoice(p, e, line)
			if err != nil {
				return err
			}
			if fp, ok := input["speechFingerprint"]; ok && strOf(fp) != dubFingerprint(line, voice) {
				return apperr.WithStatus(409, "台词或音色已变化，请重新规划配音，已完成结果保留")
			}
		}
		if cfg.Mode == "live" {
			if err := cfg.AssertReady("speech"); err != nil {
				return err
			}
		}
		return nil
	case "shot-image", "video":
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		shotID := strOf(input["shotId"])
		if kind == "video" {
			shotID = worker.VideoShotID(input)
		}
		shot, err := shotOf(e, shotID)
		if err != nil {
			return err
		}
		if p.CreationMode != "canvas" && (!e.ScriptConfirmed || !e.AssetsConfirmed) {
			return apperr.WithStatus(409, "请先确认剧本与资产")
		}
		if kind == "video" {
			settings := provider.ShotVideoSettings(map[string]any{"videoModel": p.VideoModel},
				map[string]any{"generation": e.Generation}, map[string]any{"generation": shot.Generation})
			model, resolution := provider.ResolveVideoSelection(settings, cfg)
			if err := cfg.CheckVideoPlatform(model); err != nil {
				return err
			}
			if cfg.Mode == "live" {
				selected := *cfg
				selected.VideoModel, selected.VideoResolution = model, resolution
				if err := selected.AssertReady("video"); err != nil {
					return err
				}
			}
		} else if cfg.Mode == "live" {
			if err := cfg.AssertReady("image"); err != nil {
				return err
			}
		}
		return nil
	case "rewrite":
		if p.InputMode == "script" {
			return apperr.WithStatus(409, "原版剧本不进行 AI 改编或优化，请使用剧本改编模式创建项目")
		}
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		if _, err := apperr.Text(e.Script, "剧本", 50000, true); err != nil {
			return err
		}
		mode := strOf(input["mode"])
		if _, err := apperr.Choice(mode, []string{"polish", "expand", "shorten", "adapt"}, "创作方式"); err != nil {
			return err
		}
		if original, ok := input["original"]; ok && strOf(original) != e.Script {
			return apperr.WithStatus(409, "剧本已变化，请重新发起创作建议")
		}
		if len(p.TextDrafts) >= 5 {
			return apperr.WithStatus(409, "请先采用或放弃已有建议，最多保留 5 份")
		}
		return nil
	case "subtitle-align":
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		// ASR 环境先判：用户点「按原声识别字幕」时最先要知道的是「功能没装」，
		// 而不是「这个镜头还没视频」——后者会让他以为做了视频就行。
		if !cfg.AsrReady() {
			return apperr.WithStatus(409, cfg.AsrHint())
		}
		if lang := strOf(input["language"]); lang != "" && !contains([]string{"auto", "zh", "en", "ja", "ko"}, lang) {
			return apperr.New("不支持的字幕识别语言")
		}
		if segment := strOf(input["segmentId"]); segment != "" {
			for _, ids := range groupShotIDs(e.Shots, e.VideoSegments) {
				if ids[0] != segment {
					continue
				}
				for _, id := range ids {
					if shot, err := shotOf(e, id); err == nil && provider.IsLocalMediaVideo(shot.Video) {
						return nil
					}
				}
				return apperr.WithStatus(409, "请先生成当前分段的视频")
			}
			return apperr.NotFound("视频分段不存在")
		}
		s, err := shotOf(e, strOf(input["shotId"]))
		if err != nil {
			return err
		}
		if !provider.IsLocalMediaVideo(s.Video) {
			return apperr.WithStatus(409, "请先准备当前镜头视频")
		}
		return nil
	case "summary":
		any := false
		for _, e := range p.Episodes {
			if e.Script != "" {
				any = true
				break
			}
		}
		if !any {
			return apperr.WithStatus(409, "请先导入剧本")
		}
		return nil
	case "shot-links":
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		if _, err := shotOf(e, strOf(input["shotId"])); err != nil {
			return err
		}
		return nil
	case "image":
		if raw, exists := input["sceneOverhead"]; exists {
			if raw != true || input["sceneViewCount"] != nil || input["imageReferenceMode"] != nil {
				return apperr.New("俯视图生成设置无效")
			}
			asset, err := assetOf(p, strOf(input["assetId"]))
			if err != nil {
				return err
			}
			if asset.Kind != "scene" || asset.Archived {
				return apperr.New("请选择本集的场景资产")
			}
			return nil
		}
		// 场景多视角：走 image 任务复用计价/权限，但不覆盖主场景图。
		if value, exists := input["sceneViewCount"]; exists {
			if _, hasReferenceMode := input["imageReferenceMode"]; hasReferenceMode {
				return apperr.New("请选择一种图片生成方式")
			}
			n, ok := value.(float64)
			if !ok || (n != 3 && n != 6 && n != 9 && n != 12) {
				return apperr.New("场景多视角只能生成 3、6、9 或 12 宫格")
			}
			asset, err := assetOf(p, strOf(input["assetId"]))
			if err != nil {
				return err
			}
			if asset.Kind != "scene" {
				return apperr.New("只有场景资产可以生成多视角参考图")
			}
			if asset.Image == "" {
				return apperr.WithStatus(409, "场景还没有参考图")
			}
			return nil
		}
		asset, err := assetOf(p, strOf(input["assetId"]))
		if err != nil {
			return err
		}
		if asset.Kind == "voice" {
			return apperr.WithStatus(409, "语音模型尚未接入")
		}
		// 子形象生图：appearanceId 必须真实存在，否则任务跑完写回时找不到造型
		// （finish 侧会报「生成的角色造型已不存在」，但那时积分已经扣了）。
		if lookID := strOf(input["appearanceId"]); lookID != "" {
			if asset.Kind != "character" {
				return apperr.New("只有角色资产有造型")
			}
			if len(asset.Appearances) == 0 && lookID == "initial" {
				// 兜底造型「初始造型」由前端提供，尚未落库也算合法。
			} else if !appearanceExists(asset, lookID) {
				return apperr.New("角色造型不存在")
			}
			// 造型自身版本上限同样卡 40，避免单套造型无限堆积。
			if look := appearanceByID(asset, lookID); look != nil && len(look.Versions) >= 40 {
				return apperr.New("本造型已保存 40 个形象版本，请新建造型继续生成")
			}
		}
		if len(asset.Versions) >= 40 {
			return apperr.New("本资产已保存 40 个形象版本，请新建资产继续生成")
		}
		if _, hasReferenceMode := input["imageReferenceMode"]; hasReferenceMode {
			return validateAssetReference(asset, cfg, input)
		}
		if cfg.Mode == "live" {
			if err := cfg.AssertReady("image"); err != nil {
				return err
			}
		}
		return nil
	case "outline":
		// 大纲生成：确认过的大纲不重复生成（对齐 isOriginalOutline 的简化分支）
		return nil
	case "next-episode":
		// AI 续写下一集：把新一集追加到现有分集末尾。
		//
		// 校验三件事，都是「跑了也白跑」的前置：
		//  1. 至少有 1 集且该集有正文 —— 没有上文可承接，AI 只能凭空编，
		//     那不是「连贯集数」而是又开一部新剧；
		//  2. 分集数没到上限（finish 侧追加会撞 120 集硬顶）；
		//  3. 文本模型就绪（live 模式下没配密钥时报在入队阶段，不扣积分）。
		if p.CreationMode == "canvas" {
			return apperr.WithStatus(409, "画布模式不使用分集续写")
		}
		if len(p.Episodes) == 0 {
			return apperr.WithStatus(409, "请先添加一集并写好剧本，AI 才能接着写下一集")
		}
		if len(p.Episodes) >= 120 {
			return apperr.New("每个项目最多 120 集")
		}
		// 续写锚点：显式传 episodeId 就用它，否则取最后一集。
		anchorID := strOf(input["episodeId"])
		if anchorID == "" {
			anchorID = p.Episodes[len(p.Episodes)-1].ID
		}
		e, err := episodeOf(p, anchorID)
		if err != nil {
			return err
		}
		// 允许「只有占位标题」的极端情况吗？不行：没有正文就没有承接对象，
		// 模型会自己造一套人物关系，用户拿到的第 N 集和前面完全对不上。
		if _, err := apperr.Text(e.Script, "剧本", 50000, true); err != nil {
			return apperr.WithStatus(409, "请先写好当前分集的剧本，AI 需要承接已有剧情")
		}
		if cfg.Mode == "live" {
			if err := cfg.AssertReady("text"); err != nil {
				return err
			}
		}
		return nil
	case "assets":
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		if !e.ScriptConfirmed {
			return apperr.WithStatus(409, "请先确认本集剧本")
		}
		return nil
	case "shots", "shot-layout":
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		if kind == "shots" && !e.AssetsConfirmed {
			return apperr.WithStatus(409, "请先确认本集资产")
		}
		if kind == "shot-layout" && len(e.Shots) == 0 {
			return apperr.WithStatus(409, "请先添加或生成分镜")
		}
		// 按段重排：范围必须落在本集现存的镜头里，且连续。
		// 不校验就只能等到执行期才发现这一段没了，任务白排一次。
		if input["segmentShotIds"] != nil {
			ids := stringIDsOf(input["segmentShotIds"])
			if kind != "shot-layout" || len(ids) == 0 {
				return apperr.Conflict("未找到要重新识别的分段，请刷新后重试")
			}
			if cfg.Mode != "live" {
				return apperr.Conflict("重新识别本段需要启用文字模型")
			}
			if err := cfg.AssertReady("text"); err != nil {
				return err
			}
			pos := map[string]int{}
			for i, s := range e.Shots {
				pos[s.ID] = i
			}
			first, ok := pos[ids[0]]
			if !ok {
				return apperr.WithStatus(409, "这一段镜头已经被修改过，请刷新后重试")
			}
			for i, id := range ids {
				if at, ok := pos[id]; !ok || at != first+i {
					return apperr.WithStatus(409, "这一段镜头已经被修改过，请刷新后重试")
				}
			}
		}
		return nil
	case "render":
		e, err := episodeOf(p, strOf(input["episodeId"]))
		if err != nil {
			return err
		}
		// 对齐原版 assertDubbingReady：配音未就绪/超时/过期都不能合成。
		for i := range e.Shots {
			_, issues, _ := dubTiming(p, e, &e.Shots[i])
			if len(issues) > 0 {
				return apperr.WithStatus(409, fmt.Sprintf("镜头 %d：%s，请在角色配音中处理", i+1, issues[0].message))
			}
		}
		if p.CreationMode != "canvas" && (!e.ScriptConfirmed || !e.AssetsConfirmed) {
			return apperr.WithStatus(409, "请重新确认修改后的剧本与资产")
		}
		total := 0.0
		for _, s := range e.Shots {
			total += s.Duration
		}
		if total > 600 {
			return apperr.WithStatus(409, "单次合成最多 10 分钟，请拆分为多集")
		}
		if len(e.Shots) == 0 {
			return apperr.WithStatus(409, "请为每个镜头上传 MP4 视频")
		}
		for _, s := range e.Shots {
			if s.Video == "" {
				return apperr.WithStatus(409, "请为每个镜头上传 MP4 视频")
			}
		}
		return nil
	}
	return nil
}

// batchTargetLimit 一个批次最多收多少项。
//
// 【2026-11-24 用户要求：有多少就生成多少】原来是硬编码 40，
// 一集分镜多的时候会被截断，用户得点好几次「继续」。
// 现在放宽到 200（与画布节点同口径），仍然留一道上限——
// 这是为了防「前端算错把上万项塞进来」把内存和数据库打满，不是业务限量。
const batchTargetLimit = 200

// validateBatch 对齐 validateJob 的 batch 分支：1–200 项、身份去重。
func validateBatch(p *domain.Project, cfg *provider.Config, input map[string]any) error {
	targets, _ := input["targets"].([]any)
	if len(targets) == 0 || len(targets) > batchTargetLimit {
		return apperr.New("每批请选择 1–" + strconv.Itoa(batchTargetLimit) + " 项生成任务")
	}
	index := int(numOr(input["index"], 0))
	if index < 0 || index >= len(targets) {
		return apperr.New("批次进度无效")
	}
	identities := map[string]bool{}
	for _, t := range targets {
		tm, ok := t.(map[string]any)
		if !ok {
			return apperr.New("批量任务类型无效")
		}
		tk := strOf(tm["kind"])
		if tk != "image" && tk != "shot-image" && tk != "video" && tk != "speech" {
			return apperr.New("批量任务类型无效")
		}
		if _, hasReferenceMode := tm["imageReferenceMode"]; hasReferenceMode {
			return apperr.New("参考图模式用于单个资产的图片生成")
		}
		shotID := strOf(tm["shotId"])
		if tk == "video" {
			shotID = worker.VideoShotID(tm)
		}
		id := tk + ":" + strOf(tm["assetId"]) + shotID + ":" + strOf(tm["appearanceId"]) + ":" + strOf(tm["lineId"])
		if identities[id] {
			return apperr.New("批量任务不能重复选择同一素材")
		}
		identities[id] = true
	}
	// 展开后的每个子任务走单任务校验（简化：只校验确认态守卫，不递归 batch）
	for _, t := range targets {
		tm := t.(map[string]any)
		episodeID := strOf(tm["episodeId"])
		if episodeID == "" {
			episodeID = strOf(input["episodeId"])
		}
		sub := map[string]any{
			"episodeId": episodeID,
			"assetId":   tm["assetId"], "shotId": tm["shotId"], "segmentId": tm["segmentId"],
			"lineId": tm["lineId"],
			// appearanceId 必须透传：批量补子形象时每个 target 指向不同造型，
			// 漏传会让校验放过不存在的造型，执行阶段才报错（积分已扣）。
			"appearanceId": tm["appearanceId"],
		}
		if err := validateJob(p, cfg, strOf(tm["kind"]), sub); err != nil {
			return err
		}
	}
	return nil
}

func orAny(v, def any) any {
	if v == nil {
		return def
	}
	return v
}

// stringIDsOf 把 input 里的 id 列表取成 []string，容忍 []any / []string / 单个字符串。
// 前端提交的 segmentShotIds 是 JSON 数组，解码后一定是 []any；测试里可能直接给 []string。
func stringIDsOf(v any) []string {
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, it := range arr {
			if s := strOf(it); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if arr == "" {
			return nil
		}
		return []string{arr}
	}
	return nil
}

// validateCanvasNodes 校验 2 代画布的节点运行任务。
//
// 和 batch 的区别：画布节点**没有** assetId / episodeId / shotId，
// 输入全靠连线从上游节点取。所以这里不能走 validateJob 的
// image / shot-image / video 分支（那些强依赖资产与镜头，必然找不到而报错）。
//
// 只校验「这次到底有没有东西要跑」+ provider 是否就绪；
// 节点自身条件（有没有提示词、上游素材够不够）在入队展开时
// 已由 canvas.CheckRunnableFromMap 判过，执行时再用 ResolveRun 严判一次。
func validateCanvasNodes(p *domain.Project, cfg *provider.Config, input map[string]any) error {
	targets, _ := input["targets"].([]any)
	if len(targets) == 0 {
		return apperr.WithStatus(409, "没有要运行的画布节点")
	}
	if len(targets) > 200 {
		return apperr.New("单次最多运行 200 个画布节点")
	}
	needText := false
	// 节点还在不在：入队到执行之间用户可能刚删掉它。
	//
	// 这里只做「存在性」检查，不重跑 CheckRunnable —— 那一层在 expandCanvasTargets
	// 里已经做过，而且那时拿到的提示词可能比现在新（用户删完提示词又填回去）。
	// 真正的严谨校验在执行那一刻（ResolveRun），这里提前拦住「节点已删除」
	// 是为了避免任务跑到一半才发现目标不存在。
	if p != nil {
		for _, t := range targets {
			tm, ok := t.(map[string]any)
			if !ok {
				continue
			}
			nodeID := strOf(tm[canvas.TargetNodeID])
			if nodeID == "" {
				return apperr.WithStatus(409, "画布节点编号缺失，请刷新画布后重试")
			}
			// SpecOf 只读节点自身配置：节点被删 / 变成旧卡片 / 是分组，
			// 都会在这里报出准确原因，比「执行到一半找不到节点」好得多。
			spec, err := canvas.SpecOf(p, nodeID)
			if err != nil {
				return err
			}
			if spec.TaskKind == "text" && cfg.Mode == "live" && cfg.TextModels != nil {
				model := orDefault(strOf(tm[canvas.TargetModel]), cfg.TextModel)
				if spec.PromptReverse && model != provider.CanvasPromptReverseModel {
					return apperr.Conflict("提示词反推目前仅支持 qwen4-max，其它模型仍在灰度中")
				}
				if !slices.Contains(cfg.TextModels, model) && !(spec.PromptReverse && model == provider.CanvasPromptReverseModel) {
					return apperr.Conflict("当前画布无法使用文本模型「" + model + "」，请重新选择或检查该工作区的文本计价")
				}
			}
			if spec.TaskKind == "image" {
				if spec.ImageUpscale {
					if err := cfg.AssertCanvasUpscaleReady(); err != nil {
						return err
					}
					continue
				}
				model := orDefault(strOf(tm[canvas.TargetModel]), cfg.ImageModel)
				if _, err := cfg.ImageModelQuality(model).Resolve(spec.ImageQuality, spec.ImageSize); err != nil {
					return err
				}
				selected := *cfg
				selected.ImageModel = model
				if spec.ImageReferenceRequired {
					if selected.Mode != "live" || !selected.ImageSupportsReference() {
						if spec.Operation == "image-edit" {
							return apperr.Conflict("元素编辑需要支持参考图的图片模型，请检查后台默认模型")
						}
						return apperr.Conflict("多角度生成需要支持参考图的图片模型，请检查后台默认模型")
					}
				}
				if selected.Mode == "live" {
					if err := selected.AssertReady("image"); err != nil {
						return err
					}
				}
			}
			if spec.TaskKind == "video" && cfg.Mode == "live" {
				model, resolution := provider.ResolveVideoSelection(tm, cfg)
				if err := cfg.ValidateVideoSelection(model, resolution); err != nil {
					return err
				}
				if spec.VideoMode == "frames" {
					if err := cfg.ValidateCanvasVideoFrames(model); err != nil {
						return err
					}
				}
				refs, err := canvas.VideoAudioReferences(*p.Canvas, nodeID)
				if err != nil {
					return err
				}
				if err := cfg.ValidateCanvasAudioReferences(model, spec.VideoMode == "frames", len(refs)); err != nil {
					return err
				}
				if len(refs) > 0 {
					images, videos := canvas.VideoHasReferenceVisuals(*p.Canvas, nodeID)
					if err := cfg.ValidateVideoAudioInputs(model, len(refs), images, videos); err != nil {
						return err
					}
				}
				duration := int(intValMap(tm[canvas.TargetDuration]))
				if duration <= 0 {
					duration = spec.Duration
				}
				if seconds := canvas.VideoPromptDuration(spec.Prompt); seconds > 0 && seconds != float64(int(seconds)) {
					return apperr.Conflict(fmt.Sprintf("提示词中的视频时长为 %g 秒，请改成整数秒。", seconds))
				}
				if err := cfg.ValidateVideoDuration(model, duration); err != nil {
					min, max := cfg.VideoModelDurationBounds(model)
					return apperr.Conflict(fmt.Sprintf("当前模型「%s」不支持 %d 秒（支持 %d–%d 秒）。请选择支持该时长的模型，或修改视频时长。", model, duration, min, max))
				}
			}
		}
	}
	// provider 就绪：按本次涉及的能力分别断言。缺哪类就报哪类，
	// 别等到跑了几个节点之后才在中间失败（前面的已经扣费了）。
	if cfg.Mode != "live" {
		return nil
	}
	for _, t := range targets {
		tm, ok := t.(map[string]any)
		if !ok {
			continue
		}
		switch strOf(tm["kind"]) {
		case "text":
			needText = true
		case "video":
			model, resolution := provider.ResolveVideoSelection(tm, cfg)
			selected := *cfg
			selected.VideoModel, selected.VideoResolution = model, resolution
			if err := selected.AssertReady("video"); err != nil {
				return err
			}
		case "speech":
			selected := *cfg
			selected.SelectSpeechModel(strOf(tm[canvas.TargetModel]))
			if err := selected.AssertReady("speech"); err != nil {
				return err
			}
		}
	}
	if needText {
		return cfg.AssertReady("text")
	}
	return nil
}

// parseJobInput 从原始 JSON 构造 map 输入。
func parseJobInput(raw json.RawMessage) (map[string]any, error) {
	input := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &input); err != nil || input == nil {
			return nil, apperr.New("任务参数无效")
		}
	}
	return input, nil
}

// appearanceByID 按 id 找造型；找不到返回 nil。
func appearanceByID(a *domain.Asset, lookID string) *domain.Appearance {
	for i := range a.Appearances {
		if a.Appearances[i].ID == lookID {
			return &a.Appearances[i]
		}
	}
	return nil
}

// appearanceExists 造型是否可用（含尚未落库时前端兜底的 initial）。
func appearanceExists(a *domain.Asset, lookID string) bool {
	if lookID == "initial" {
		return true
	}
	return appearanceByID(a, lookID) != nil
}

// isMainLook 判断目标是不是「主形象」（用户眼里的第一张：主图）。
// 两种情况都算主形象：
//  1. 空 appearanceId —— 后端会投影到 activeAppearance，通常是主形象；
//  2. initial —— 前端兜底的第一套造型，就是用户说的「主形象图」。
//
// 第三套以后才是真正的子形象。识别子图任务只允许落在子形象上。
func isMainLook(a *domain.Asset, lookID string) bool {
	if strings.TrimSpace(lookID) == "" {
		return true
	}
	if lookID == "initial" {
		return true
	}
	// 没有造型数组时，任何 lookID 都是前端兜底造出来的「初始造型」等价物。
	if len(a.Appearances) == 0 {
		return true
	}
	if appearanceByID(a, "initial") != nil {
		return false
	}
	// 没有 initial 的旧资产以第一套造型为主形象。
	return a.Appearances[0].ID == lookID
}

func validateAssetReference(asset *domain.Asset, cfg *provider.Config, input map[string]any) error {
	mode := strOf(input["imageReferenceMode"])
	if mode != provider.AssetReferenceOnly && mode != provider.AssetReferenceWithPrompt {
		return apperr.New("请选择有效的参考图模式")
	}
	if cfg.Mode != "live" || !cfg.ImageSupportsReference() {
		return apperr.Conflict("当前图片模型不支持参考图生成")
	}
	if err := cfg.AssertReady("image"); err != nil {
		return err
	}
	reference := asset.Image
	if asset.Kind == "character" {
		lookID := strOf(input["appearanceId"])
		main := appearanceByID(asset, "initial")
		if main == nil && len(asset.Appearances) != 0 {
			main = &asset.Appearances[0]
		}
		if lookID == "" {
			lookID = "initial"
			if main != nil {
				lookID = main.ID
			}
			input["appearanceId"] = lookID
		}
		if main != nil && main.Image != "" {
			reference = main.Image
		}
		if look := appearanceByID(asset, lookID); look != nil && look.Image != "" {
			reference = look.Image
		}
		if mode == provider.AssetReferenceWithPrompt && isMainLook(asset, lookID) && len(asset.Appearances) >= 20 {
			return apperr.Conflict("已达 20 套形象上限，请选择一个子形象继续生成")
		}
	}
	if reference == "" {
		return apperr.Conflict("请先上传参考图")
	}
	reference = normalizeMediaRef(reference)
	if _, err := provider.MediaPath(reference, ""); err != nil || mimeOfPath(reference) == "" {
		return apperr.Conflict("请选择 PNG、JPEG 或 WebP 格式的参考图")
	}
	input["referenceImage"] = reference
	delete(input, "referencePrompt")
	return nil
}
