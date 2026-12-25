package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/jobtrace"
	"qianfilm/internal/storage"
)

// refs are the numbered images actually attached to the request.
func videoShotPrompt(project, shot map[string]any, refs []map[string]any, placement scenePlacementMode) (prompt string, usesOverride bool) {
	if saved := PromptOverride(shot); saved != "" {
		clean := placement == scenePlacementCaption && !boolOf(shot["canvasNode"])
		checked := saved
		if clean {
			// Scene bindings are refreshed below. Only user-authored references and
			// explicit reference declarations should make a saved prompt stale.
			saved = refreshSceneReferenceLines(refs, saved)
			lines := strings.Split(saved, "\n")
			checked = strings.Join(slices.DeleteFunc(lines, isScenePlacementLine), "\n")
		}
		if promptOverrideIsStale(shot, refs, checked) {
			return shotVideoPrompt(project, shot, refs), false
		}
		if boolOf(shot["canvasNode"]) {
			return saved, true
		}
		text := compactSavedVideoPrompt(project, shot, refs, saved)
		return applyVideoPromptPositions(project, shot, refs, text, clean), true
	}
	return shotVideoPrompt(project, shot, refs), false
}

func videoOutputRatio(project, shot map[string]any, model string) string {
	if !boolOf(shot["canvasNode"]) {
		return strOf(project["ratio"])
	}
	generation, _ := shot["generation"].(map[string]any)
	if ratio := strOf(generation["ratio"]); ratio != "" {
		return ratio
	}
	if isArkSeedance(model) {
		return "adaptive"
	}
	return "16:9"
}

// videoRequest 对齐 video-provider.mjs 的 videoRequest(project,shot,config)：
// 返回序列化后的请求体 map（DashScope 万相或 Seedance）。
func videoRequest(project, shot map[string]any, cfg *Config, placement scenePlacementMode) (map[string]any, error) {
	settings, _ := shot["generation"].(map[string]any)
	model, _ := ResolveVideoSelection(settings, cfg)
	selected := cfg.ForVideoModel(model)
	if boolOf(shot["canvasNode"]) && shotVideoMode(shot) == "frames" {
		if err := selected.ValidateCanvasVideoFrames(model); err != nil {
			return nil, err
		}
	}
	return videoRequestForRoute(project, shot, selected, placement, sandVideoRoute{arkFrames: sandArkFrameBase(shot, selected, model) != ""})
}

type sandVideoRoute struct {
	arkFrames                bool
	audioPrompt              sandAudioPromptStyle
	resumeWithoutEnhancement bool
}

func videoRequestForRoute(project, shot map[string]any, cfg *Config, placement scenePlacementMode, sand sandVideoRoute) (map[string]any, error) {
	duration := int(math.Ceil(floatOf(shot["duration"])))
	// 模型与分辨率设置（shot.generation 覆盖 config 默认）。
	setting := shot["generation"]
	var sm map[string]any
	if setting != nil {
		sm, _ = setting.(map[string]any)
	}
	_, model, resolution, audio, err := normalizeVideoSettings(sm, cfg)
	if err != nil {
		return nil, err
	}
	mode := shotVideoMode(shot)
	if err := cfg.ValidateCanvasAudioReferences(model, videoUsesFirstFrame(mode, shot), len(shotMapsOf(shot["canvasVoiceReferences"]))); err != nil {
		return nil, err
	}
	if err := validateSceneCellVideoModel(shot, cfg, model); err != nil {
		return nil, err
	}
	if cfg.VideoProvider == BeatAPIProvider {
		return beatAPIVideoBody(project, shot, cfg, mode, model, resolution, duration, audio, placement)
	}

	// HappyWan 只走官方 DashScope 契约：input.media[] + parameters。
	// 无论后台服务类型/接口格式是否还留着旧的 Seedance + yuanjet，都不允许
	// 再退回 flat reference_images / seconds / aspect_ratio。
	if happywanRe.MatchString(model) {
		return happyWanDashScopeBody(project, shot, cfg, duration, mode, model, resolution, audio, placement)
	}

	// Sand.ai 直连的画布首尾帧走官方 Ark 兼容接口，其他 Muse / MAGI 请求仍用原来的 parts。
	if museVideoRe.MatchString(model) {
		if sand.arkFrames {
			return sandArkFrameRequest(project, shot, cfg, model, duration, audio, placement)
		}
		return sandMuseRequest(project, shot, cfg, duration, mode, model, audio, placement, sand)
	}

	// 方舟原生 Seedance（doubao-seedance-*）走独立分支。
	//
	// 【用户要求】"原来的其他模型的请求参数格式不要改，只适配这几个"。
	// 所以这里不是把 doubao-* 塞进下面的 cdance 分支，而是**另起一条路**：
	// cdance 分支的全部行为（含首帧与参考图互斥、minimax 扁平字段等历史坑）
	// 一个字都不动，方舟这条只服务这三个模型。
	if isArkSeedance(model) {
		return arkSeedanceRequest(project, shot, cfg, duration, mode, model, resolution, audio, placement)
	}

	if cfg.VideoProvider == "seedance" {
		// Seedance 风格：/contents/generations/tasks
		refs, err := referenceAssets(project, shot, placement)
		if err != nil {
			return nil, err
		}
		if err := cfg.ValidateVideoDuration(model, duration); err != nil {
			return nil, err
		}
		if len(cfg.VideoModels) > 0 && !containsStr(cfg.VideoModels, model) {
			return nil, apperr.WithStatus(409, "视频模型未由管理员开通")
		}
		if !containsStr(cfg.VideoModelResolutions(model), resolution) {
			return nil, apperr.WithStatus(409, "当前模型不支持所选生成分辨率")
		}
		if !containsStr([]string{"auto", "text", "reference", "frames", "video-reference"}, mode) {
			return nil, apperr.WithStatus(409, "视频生成模式无效")
		}
		// 首帧模式判定要和 shotVideoPrompt 内部完全一致，否则会出现
		// 「提示词按首帧写、请求体却按参考图发」的错配（历史事故）。
		framesMode := videoUsesFirstFrame(mode, shot)
		// 首帧模式**只发首帧，绝不再带 reference_image**。
		//
		// 【r66 结论：推翻了 r64 的「首帧 + 参考图可用」】
		// 2026-11-14 09:xx 用户实际生成连报三次
		//   视频服务任务失败、取消或过期，请核查服务商记录后再新建任务。
		// 拿回 remoteTaskId 直接查服务商，三次都是同一个错误码：
		//   VIDEO_REFERENCE_MEDIA_CONFLICT
		//   「首尾帧模式不能与参考素材混用，请保留其中一种输入方式。」
		//
		// 根因判定（现场对照，排除猜错的可能）：
		//   - 用项目**真实** 首帧图 + 2 张角色图 → 渲染阶段立刻报冲突；
		//   - 同一张首帧只发 first_frame → 正常进 in_progress，能出片；
		//   - 换成**编造的** URL（服务商下载不到素材）→ 提交通过、卡在 queued，
		//     **不会**报这个冲突码。
		// 所以这条冲突是「首帧 + 参考素材」这个组合本身触发的，
		// 而且只在素材真能下载、进入渲染前校验时才暴露 —— 这正是 r64 当时
		// 误判成「可用」的原因：那一次请求恰好没走到真实校验。
		//
		// 这个报错文案还极容易误导人：「请核查服务商记录后再新建任务」听起来像
		// 偶发的排队/过期，让人反复重试白烧额度。实际是**组合非法，重试必然再失败**。
		//
		// 因此：frames 模式 promptRefs 恒为 nil（提示词不提参考图编号），
		// 请求体也只有 first_frame（+ 可选 last_frame）。锁脸靠首帧本身，
		// 而不是靠首帧之外的参考图 —— 后者服务商根本不接受。
		promptRefs := refs
		if framesMode || mode == "text" {
			promptRefs = nil
		}
		prompt, usesOverride := videoShotPrompt(project, shot, promptRefs, placement)
		prompt = applyReferenceVideoPrompt(prompt, shot, mode, usesOverride)
		// 旁白：先把「这段音频是旁白」写进提示词，再把音频塞进 content 末尾。
		// 必须在 prompt 定稿前拼，否则 content[0].text 里没有这段说明。
		narrationURL, narrationText, hasNarration := shotNarration(shot)
		assetAudios := assetReferenceAudios(project, shot)
		canvasAudios := referenceAudioURLs(shot)
		if len(assetAudios) > 0 && !videoModelSupportsAssetAudio(model) {
			return nil, apperr.WithStatus(409, videoModelName(model)+" 不支持资产参考音频")
		}
		if framesMode && (len(assetAudios)+len(canvasAudios) > 0 || hasNarration) {
			return nil, apperr.Conflict("首尾帧模式不能同时使用参考音频")
		}
		if (hasNarration || len(canvasAudios) > 0) && !videoModelCarriesRefAudio(model) && model != "minimax-h3" {
			return nil, apperr.WithStatus(409,
				videoModelName(model)+" 不支持参考音频，旁白/音频传不过去；请改用 Seedance 2.5 / 2.0")
		}
		audioCount := len(assetAudios) + len(canvasAudios)
		if hasNarration {
			audioCount++
		}
		if err := validateVideoAudioCount(model, audioCount); err != nil {
			return nil, err
		}
		if model == "minimax-h3" && len(refs) > 9 {
			return nil, apperr.WithStatus(409, "MiniMax H3 每次最多支持 9 张参考图")
		}
		if model == "minimax-h3" && !framesMode && mode != "text" && len(refs)+len(referenceVideoURLs(shot))+audioCount > 12 {
			return nil, apperr.Conflict("MiniMax H3 的参考素材合计不能超过 12 个")
		}
		if hasNarration {
			// 手改过提示词就原样发：他的稿子就是最终稿（语音说明已在他的文本里）。
			if !usesOverride {
				prompt = prompt + "\n\n" + narrationPromptLine("", narrationText)
			}
		}
		if len(canvasAudios) > 0 && !usesOverride {
			prompt = prompt + "\n\n" + canvasAudioPromptLine(canvasAudios, 0)
		}
		prompt = applyAudioReferencePrompt(prompt, shot, assetAudios, "音频")
		if len([]rune(prompt)) > 5000 {
			return nil, apperr.WithStatus(409, "镜头和资产描述总长度超过 5000 字，请精简后生成")
		}
		content := []map[string]any{{"type": "text", "text": prompt}}
		if mode == "video-reference" {
			// 【画布节点不受这个开关限制】`canvasNode` 是 worker.runCanvasVideo
			// 打的标记：视频是用户自己在画布上连进来的（3D 导演台导出的白模预演），
			// 不是「分镜参考视频」那个运营开关管的商业能力。
			//
			// 那个开关（VIDEO_REFERENCE_ENABLED）的语义是「这个功能对用户开放多少」，
			// 而画布上用户已经把视频连好了 —— 这时再报「参考视频生成尚未开放」，
			// 他看到的是「我明明连了视频，它说没开放」，完全无从下手。
			if !cfg.VideoReferenceEnabled && !boolOf(shot["canvasNode"]) {
				return nil, apperr.WithStatus(409, "参考视频生成尚未开放")
			}
			rv, _ := shot["referenceVideo"].(map[string]any)
			if rv == nil || strOf(rv["url"]) == "" {
				return nil, apperr.WithStatus(409, "请先上传参考视频")
			}
			// 多段参考视频：用户可能把 3D 导演台导出的好几段白模视频一起连到
			// 一个视频节点上（「全部按顺序发」是他明确的诉求）。
			// 必须保持连线顺序 —— 白模片段的先后就是叙事顺序，打乱等于重排片子。
			for _, u := range referenceVideoURLs(shot) {
				content = append(content, map[string]any{"type": "video_url", "video_url": map[string]any{"url": u}, "role": "reference_video"})
			}
			for _, a := range refs {
				content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": strOf(a["image"])}, "role": "reference_image"})
			}
		} else if framesMode {
			if strOf(shot["image"]) == "" {
				return nil, apperr.WithStatus(409, "请先生成或上传镜头首帧")
			}
			content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": strOf(shot["image"])}, "role": "first_frame"})
			if strOf(shot["lastFrame"]) != "" {
				content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": strOf(shot["lastFrame"])}, "role": "last_frame"})
			}
			// 首帧模式到此为止：**不发 reference_image**。
			//
			// 【r66 最终结论，推翻 r64】
			// 服务商（yuanjet /v1/videos）对 first_frame / last_frame 与
			// reference_image 是**互斥**关系，混发必报：
			//   VIDEO_REFERENCE_MEDIA_CONFLICT
			//   「首尾帧模式不能与参考素材混用，请保留其中一种输入方式。」
			// r63 当年那条「互斥」判断其实是对的；r64 之所以能测出「可用」，
			// 是因为那一次请求没走到服务商的真实素材校验（实测：用编造的 URL
			// 提交能过、会卡在 queued，不报冲突；换成真实可下载的图，渲染前
			// 立刻判冲突）。判据必须建立在真实素材上。
			//
			// 代价与取舍：首帧模式无法再额外用参考图「复核长相」。
			// 但首帧本身就是从角色设定图生成的分镜图，长相已经锁死在首帧里；
			// 提示词里那句「长相以首帧为唯一标准、与首帧不符的外貌词一律忽略」
			// 才是真正起作用的那一层。硬塞参考图只会让整个请求作废。
			//
			// 要额外锁脸时用 reference 模式（纯参考图、无首帧），
			// 那条路径服务商是接受的。
			log.Printf("[video] %s 首帧模式：只发 first_frame(+last_frame)，不附加参考图（服务商互斥）", model)
		} else if mode != "text" {
			if mode == "reference" && len(refs)+audioCount == 0 {
				return nil, apperr.Conflict("参考素材模式至少需要一张图片、一段视频或一段音频")
			}
			// 【r62 修正】这里原来有一条相反的拦截：「cdance 一次只认一张图，
			// 多塞一张就 failed」——**这是把问题彻底搞反了**。
			//
			// 实测（2026-11-14 黑玉双珠分段10，5 张参考图，同一份提示词）：
			//   cdance2.5-0807 → 三个角色 + 鞭子 + 土豆筐全部与参考图一致，一次成功。
			//   minimax-h3     → 图片被静默丢弃，画面按文字重捏（剔掉外貌词总管就变瘦）。
			//
			// 也就是说这条拦截正好把唯一能用的模型挡在门外，而放行了没用的那个。
			// 现在改成正确的判据：模型不吃多图就明确报错，绝不静默降级。
			if len(refs) > 0 && !supportsMultiRefImage(model) {
				return nil, apperr.WithStatus(409, refUnsupportedModelMsg(model))
			}
			for _, a := range refs {
				content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": strOf(a["image"])}, "role": "reference_image"})
			}
		}
		if err := cfg.ValidateVideoAudioInputs(model, audioCount, !framesMode && mode != "text" && len(refs) > 0, mode == "video-reference"); err != nil {
			return nil, err
		}
		ratio := videoOutputRatio(project, shot, model)
		// Seedance 首帧/首尾帧模式：比例自适应。
		// Seedance 文档的首帧/首尾帧示例统一使用 adaptive，2.0 与 2.5 都遵循。
		if framesMode {
			for _, c := range content {
				if strOf(c["role"]) == "first_frame" {
					ratio = "adaptive"
					break
				}
			}
		}
		// 参考视频模式：比例必须跟随输入视频（服务商 TaskTypeConstraint 硬要求，
		// 见方舟分支同一处的实测记录）。
		if mode == "video-reference" {
			ratio = "adaptive"
		}
		// 旁白音频排最后：文字 → 首帧/参考图 → 音频。顺序与方舟分支一致，
		// 网关按「同类素材出现顺序」编号，混排会让提示词里的音频编号错位。
		for _, a := range assetAudios {
			content = append(content, map[string]any{
				"type": "audio_url", "audio_url": map[string]any{"url": a.URL}, "role": "reference_audio",
			})
		}
		if hasNarration {
			content = append(content, map[string]any{
				"type":      "audio_url",
				"audio_url": map[string]any{"url": narrationURL},
				"role":      "reference_audio",
			})
			log.Printf("[video] %s 携带旁白参考音频 -> %s（首帧模式=%v）", videoModelName(model), narrationURL, framesMode)
		}
		for _, u := range canvasAudios {
			content = append(content, map[string]any{
				"type":      "audio_url",
				"audio_url": map[string]any{"url": u},
				"role":      "reference_audio",
			})
			log.Printf("[video] %s 携带画布参考音频 -> %s（首帧模式=%v）", videoModelName(model), u, framesMode)
		}
		return map[string]any{
			"model": model, "content": content, "duration": duration,
			"resolution": resolution, "ratio": ratio,
			"generate_audio": audio, "return_last_frame": true,
			"watermark": cfg.VisibleWatermark,
		}, nil
	}

	// dashscope 风格（默认）：/services/aigc/video-generation/video-synthesis
	if boolOf(shot["canvasNode"]) && len(stringsOfAny(shot["referenceImages"])) > 0 {
		return nil, apperr.WithStatus(409, "当前视频服务通道不支持参考图，请使用支持多图参考的 Seedance 模型")
	}
	if err := cfg.ValidateVideoDuration(model, duration); err != nil {
		return nil, err
	}
	prompt, _ := videoShotPrompt(project, shot, nil, placement)
	// dashscope 风格（minimax-h3 等）的请求体里根本没有音频槽位。配了旁白却发不出去，
	// 用户只会看到「成片里没有旁白」—— 这里直接说明原因，别静默丢。
	if _, _, ok := shotNarration(shot); ok && !videoModelCarriesRefAudio(model) {
		return nil, apperr.WithStatus(409,
			videoModelName(model)+" 不支持参考音频，旁白传不过去；请改用 Seedance 2.5 / 2.0")
	}
	if len(referenceAudioURLs(shot)) > 0 && !videoModelCarriesRefAudio(model) {
		return nil, apperr.WithStatus(409,
			videoModelName(model)+" 不支持参考音频，画布音频传不过去；请改用 Seedance 2.5 / 2.0")
	}
	assetAudios := assetReferenceAudios(project, shot)
	if len(assetAudios) > 0 {
		if !videoModelSupportsAssetAudio(model) {
			return nil, apperr.WithStatus(409, videoModelName(model)+" 不支持资产参考音频")
		}
		if err := validateVideoAudioCount(model, len(assetAudios)); err != nil {
			return nil, err
		}
		prompt += "\n\n" + assetAudioPromptLine(assetAudios)
	}
	input := map[string]any{"prompt": prompt}
	if len(assetAudios) == 1 {
		input["audio_url"] = assetAudios[0].URL
	}
	if len([]rune(prompt)) > 5000 {
		return nil, apperr.WithStatus(409, "镜头和资产描述总长度超过 5000 字，请精简后生成")
	}
	return map[string]any{
		"model": model,
		"input": input,
		"parameters": map[string]any{
			"resolution":    resolution,
			"ratio":         videoOutputRatio(project, shot, model),
			"duration":      duration,
			"prompt_extend": false,
			"watermark":     cfg.VisibleWatermark,
		},
	}, nil
}

// VideoRequestBody 导出 videoRequest 供回归测试使用：分段视频必须把参考图
// 真正塞进 content（reference_image），不能在 mode=text 下悄悄丢掉。
func VideoRequestBody(project, shot map[string]any, cfg *Config) (map[string]any, error) {
	return videoRequest(project, withoutStagingSketch(withoutMainImageSceneCrops(project, shot)), cfg, scenePlacementCaption)
}

// arkRefAudio 一条可以塞进 content 的参考音频。
//
// Seedance 2.5 的音频参考语义是「继承音色 / 旋律 / 对话内容」，
// 也就是用户说的"绑定对应角色的音频和音色"：角色资产上挂的那段样音
// 传上去，模型生成时就会照着这个嗓子说话。所以这里必须带上角色名，
// 提示词里要靠名字把「音频N」和「图片M」绑到同一个人身上。
type arkRefAudio struct {
	Kind    string
	Name    string // 资产名（提示词里用来对应「音频N」）
	URL     string // 音频地址（/media/... 或绝对 URL）
	AssetID string
}

// assetReferenceAudios 收集镜头关联角色、场景和道具绑定的声音样本。
// 顺序与 content 中参考音频的顺序一致，提示词编号据此生成。
func assetReferenceAudios(project map[string]any, shot map[string]any) []arkRefAudio {
	return collectAssetReferenceAudios(project, shot, nil)
}

func collectAssetReferenceAudios(project, shot map[string]any, pending *[]arkRefAudio) []arkRefAudio {
	var out []arkRefAudio
	seen := map[string]bool{}
	boundRoles := map[string]bool{}
	for _, sample := range shotMapsOf(shot["canvasVoiceReferences"]) {
		name, url := strOf(sample["name"]), strOf(sample["url"])
		if url == "" || seen[url] {
			continue
		}
		kind := "canvas-character"
		switch strOf(sample["kind"]) {
		case "audio-mention":
			kind = "canvas-audio-mention"
		case "audio-reference":
			kind = "canvas-audio-reference"
		default:
			boundRoles[name] = true
		}
		out = append(out, arkRefAudio{Kind: kind, Name: name, URL: url})
		seen[url] = true
	}
	if boolOf(shot["canvasNode"]) {
		return out
	}
	assets := assetsOf(project)
	byID := make(map[string]map[string]any, len(assets))
	charactersByName := map[string]map[string]any{}
	for _, asset := range assets {
		byID[strOf(asset["id"])] = asset
		if strOf(asset["kind"]) == "character" && !boolOf(asset["archived"]) {
			name := strings.TrimSpace(strOf(asset["name"]))
			if name != "" && charactersByName[name] == nil {
				charactersByName[name] = asset
			}
		}
	}
	appendOne := func(a map[string]any) {
		if a == nil || boolOf(a["archived"]) {
			return
		}
		kind := strOf(a["kind"])
		if kind != "character" && kind != "scene" && kind != "prop" {
			return
		}
		name := strOf(a["name"])
		if kind == "character" && boundRoles[name] {
			return
		}
		id := strings.TrimSpace(strOf(a["id"]))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		u := arkAssetAudioURL(a)
		if u == "" {
			if pending != nil && kind == "character" && IsSeedAudioVoice(strOf(a["seedAudioVoice"])) {
				*pending = append(*pending, arkRefAudio{Kind: kind, Name: name})
			}
			return
		}
		out = append(out, arkRefAudio{Kind: kind, Name: name, URL: u, AssetID: id})
	}

	// Whole-episode and per-episode segment targets carry the union of their
	// associated assets. Also inspect each child shot for older saved segments.
	shots := append(segmentShots(shot), shot)
	for _, target := range shots {
		for _, id := range ResolvedAssetIDs(project, target) {
			appendOne(byID[id])
		}
		for _, asset := range shotMentionedAssets(project, target) {
			if strOf(asset["kind"]) == "character" {
				appendOne(asset)
			}
		}
		for _, asset := range selectedReferences(project, target) {
			appendOne(asset)
		}
	}
	for _, cue := range speechCuesOf(shot) {
		character := byID[strOf(cue["speakerId"])]
		if character == nil {
			character = charactersByName[strings.TrimSpace(strOf(cue["speaker"]))]
		}
		if strOf(character["kind"]) == "character" {
			appendOne(character)
		}
	}
	// Characters who speak in the shot are relevant even when older storyboard
	// data has no explicit asset association.
	for _, name := range arkDialogueSpeakers(shot) {
		appendOne(charactersByName[name])
	}
	return out
}

func arkRefAudios(project map[string]any, shot map[string]any) []arkRefAudio {
	return assetReferenceAudios(project, shot)
}

// ---------- 旁白音频（shot.narration） ----------
//
// 用户在「镜头视频 → 旁白配置」里选音色、写词、点生成，得到一段音频
// （worker 的 speech 任务写回 shot.narration.url）。这段音频要随视频请求
// 一起发给模型：Seedance 的 reference_audio 语义包含「继承音色 + 对话内容」，
// 模型会照这个嗓子把旁白念进成片。我们不后期混音，只做参考输入。
//
// 覆盖范围（用户点名）：cdance2.5 / cdance2.0 全系 + 方舟原生 Seedance 2.5/2.0。
// MiniMax H3 与 Wan 2.7 的资产参考声音使用模型专属字段；旁白仍不在这两种
// 请求格式中，因此遇到它们明确报错，而不是静默丢弃。

// shotNarration 读镜头的旁白配置，返回可直接发出去的音频地址与文本。
//
// 判据与 worker/narrationReady 保持一致：enabled 不能是 false，url 不能为空。
// 只填了文字还没合成音频的镜头返回 ok=false —— 用户可以先存草稿再生成。
func shotNarration(shot map[string]any) (url, text string, ok bool) {
	if shot == nil {
		return "", "", false
	}
	m, _ := shot["narration"].(map[string]any)
	if m == nil {
		// 也可能被存成 JSON 字符串（老数据 / 前端整段回传）。
		s := strings.TrimSpace(strOf(shot["narration"]))
		if s == "" || !strings.Contains(s, "{") {
			return "", "", false
		}
		var parsed map[string]any
		if json.Unmarshal([]byte(s), &parsed) != nil {
			return "", "", false
		}
		m = parsed
	}
	if v, exists := m["enabled"]; exists && v == false {
		return "", "", false
	}
	url = strings.TrimSpace(strOf(m["url"]))
	if url == "" {
		return "", "", false
	}
	return url, strings.TrimSpace(strOf(m["text"])), true
}

// videoModelCarriesRefAudio 旁白和画布直连音频是否支持 Seedance content[].type=audio_url。
// 资产声音样本另走各模型自己的适配格式。
func videoModelCarriesRefAudio(model string) bool {
	return cdanceRe.MatchString(model) || isArkSeedance(model) || happywanRe.MatchString(model) || museVideoRe.MatchString(model)
}

func videoModelSupportsAssetAudio(model string) bool {
	return videoModelCarriesRefAudio(model) || model == "minimax-h3" || wan27Re.MatchString(model)
}

// ValidateCanvasAudioReferences checks the input capability independently of the
// output audio switch. Admission also calls it for pending upstream samples.
func (c *Config) ValidateCanvasAudioReferences(model string, frames bool, count int) error {
	if count == 0 {
		return nil
	}
	if frames {
		return apperr.Conflict("首尾帧模式不能同时使用参考音频")
	}
	cfg := c.ForVideoModel(model)
	capability := cfg.VideoModelCapability(model)
	if !capability.AllowsReference("audio") {
		return apperr.Conflict("当前视频模型或服务不支持参考音频")
	}
	if cfg.VideoProvider == BeatAPIProvider {
		if capability.MaxAudios < count {
			return apperr.Conflict(fmt.Sprintf("当前 BeatAPI 模型最多接受 %d 段参考音频", capability.MaxAudios))
		}
		return nil
	}
	if capability.MaxAudios > 0 && count > capability.MaxAudios {
		return apperr.Conflict(fmt.Sprintf("当前视频模型最多接受 %d 段参考音频", capability.MaxAudios))
	}
	return validateVideoAudioCount(model, count)
}

// ValidateVideoAudioInputs checks mode combinations that vary between providers.
// The handler can use graph edges before the upstream jobs have run; the request
// builder checks the actual attachments again.
func (c *Config) ValidateVideoAudioInputs(model string, count int, hasImages, hasVideos bool) error {
	if count == 0 {
		return nil
	}
	selected := c.ForVideoModel(model)
	if !hasImages && !hasVideos && selected.VideoModelCapability(model).AudioNeedsVisual {
		return apperr.Conflict(videoModelName(model) + " 的参考音频必须搭配至少一张参考图或一段参考视频")
	}
	return nil
}

func videoAudioReferenceLimit(model string) int {
	switch {
	case model == "minimax-h3":
		return 3
	case happywanRe.MatchString(model):
		return 10
	case museVideoRe.MatchString(model):
		return 5
	case wan27Re.MatchString(model):
		return 1
	case cdance20Re.MatchString(model), arkSeedance20Re.MatchString(model):
		return 3
	case arkSeedance25Re.MatchString(model) && strings.Contains(model, "-flash-"):
		return 5
	case cdance25Re.MatchString(model), arkSeedance25Re.MatchString(model):
		return 10
	default:
		return 0
	}
}

func validateVideoAudioCount(model string, count int) error {
	limit := videoAudioReferenceLimit(model)
	if count > limit {
		return apperr.WithStatus(409, fmt.Sprintf("%s 每次最多接受 %d 段参考音频，本镜关联了 %d 段", videoModelName(model), limit, count))
	}
	return nil
}

func assetAudioPromptLine(audios []arkRefAudio) string {
	return numberedAudioPromptLine(audios, "音频")
}

func numberedAudioPromptLine(audios []arkRefAudio, prefix string) string {
	if len(audios) == 0 {
		return ""
	}
	parts := make([]string, 0, len(audios))
	for i, audio := range audios {
		label := prefix + itoaStr(i+1)
		name := strings.TrimSpace(audio.Name)
		if name == "" {
			name = "关联资产"
		}
		switch audio.Kind {
		case "scene":
			parts = append(parts, label+"是场景「"+name+"」的环境声参考")
		case "prop":
			parts = append(parts, label+"是道具「"+name+"」的音效参考")
		case "canvas-character":
			parts = append(parts, label+"只用于角色「"+name+"」的音色参考：按本镜提示词中的台词、时序和口型重新生成声音；不要朗读、播放或复用样本原句")
		case "canvas-audio-mention":
			parts = append(parts, label+"只参考本镜提示词要求的声线、节奏或声音特征，按镜头重新生成声音；不要播放或混入样本原声，不要照读样本台词，也不要添加未要求的对白或旁白")
		case "canvas-audio-reference":
			parts = append(parts, label+"用作声音参考；按镜头描述生成声音和台词")
		default:
			parts = append(parts, label+"是角色「"+name+"」的音色参考")
		}
	}
	return "资产声音对应：" + strings.Join(parts, "；") + "。按对应资产使用声音，不要互换角色音色，也不要把环境声或道具音效当作台词。"
}

// User-facing canvas names are replaced with the provider's positional labels.
// The numbering comes from the same list that is attached to the request.
func applyAudioReferencePrompt(prompt string, shot map[string]any, audios []arkRefAudio, prefix string) string {
	if len(audios) == 0 {
		return prompt
	}
	prompt = replaceCanvasAudioNames(prompt, shot, audios, prefix)
	return appendPromptLine(prompt, numberedAudioPromptLine(audios, prefix))
}

func replaceCanvasAudioNames(prompt string, shot map[string]any, audios []arkRefAudio, prefix string) string {
	names, _ := shot["canvasAudioNames"].(map[string]string)
	if len(names) == 0 {
		return prompt
	}
	labels := make(map[string]string, len(audios))
	for i, audio := range audios {
		labels[audio.URL] = prefix + itoaStr(i+1)
	}
	return replaceCanvasMediaNames(prompt, names, func(url string) string { return labels[url] })
}

// narrationPromptLine 把「这段音频是旁白音色参考」写进提示词。
//
// audioLabel 是方舟那套「音频N」编号（按 content 里音频出现的先后从 1 数）；
// cdance 分支没有编号概念，传空串。不写这一句，模型不知道该拿这段声音干什么，
// 表现就是「传了音频但成片里没有旁白」。
//
// 【语义是「音色」不是「稿子」】2026-11-24 用户口径：音频只是让模型参考这个
// 嗓子的音色，台词照分镜里的对白/画外解说走，绝不能把样音里的那句话再念一遍。
// 以前这里写「旁白内容为「…」，用这个音色完整念出」——等于把样音台词当成了
// 旁白稿，模型照读一遍，用户听到的就是一句莫名其妙的话。
func narrationPromptLine(audioLabel, _ string) string {
	var sb strings.Builder
	if audioLabel != "" {
		sb.WriteString(audioLabel + "是旁白音色参考")
	} else {
		sb.WriteString("参考音频是旁白音色参考")
	}
	sb.WriteString("：这段音频只用来确定音色（声线、音高、语速、口音），**不要照读音频里的内容**。")
	sb.WriteString("成片里的旁白/画外解说请用这个音色、按分镜画面与对白重新演绎；")
	sb.WriteString("念旁白的人不需要入镜，也不要给旁白分配口型或动作。")
	return sb.String()
}

// arkAssetAudioURL resolves a published voice sample to a playable file, never a Seed-Audio preset ID.
func arkAssetAudioURL(a map[string]any) string {
	sample, _ := a["voiceSample"].(map[string]any)
	if raw, ok := a["voiceSample"].(string); ok {
		_ = json.Unmarshal([]byte(raw), &sample)
	}
	sampleURL := strings.TrimSpace(strOf(sample["url"]))
	if sampleURL != "" && strOf(sample["name"]) != VoiceSampleName {
		return sampleURL
	}
	if strOf(a["kind"]) == "character" {
		preset := strings.TrimSpace(strOf(a["seedAudioVoice"]))
		if IsSeedAudioVoice(preset) {
			preview, _ := a["seedAudioPreview"].(map[string]any)
			if strOf(preview["voiceId"]) == preset && IsSeedAudioModel(strOf(preview["model"])) {
				return strings.TrimSpace(strOf(preview["url"]))
			}
			// An unrendered preset is not a URL the video provider can play.
			return ""
		}
		if sampleURL != "" {
			return sampleURL
		}
		return strings.TrimSpace(strOf(a["audio"]))
	}
	return sampleURL
}

// arkDialogueSpeakers 取本镜头台词里出现的说话人（按首次出现顺序去重）。
//
// 分段镜头（segmentPlan=true）要把每个子镜头的台词都算上，否则段里
// 第二个角色永远拿不到参考音频。
func arkDialogueSpeakers(shot map[string]any) []string {
	subs := segmentShots(shot)
	if len(subs) == 0 {
		subs = []map[string]any{shot}
	}
	var out []string
	seen := map[string]bool{}
	for _, sub := range subs {
		dialogue := strings.ReplaceAll(strOf(sub["dialogue"]), "\r", "")
		for _, rawLine := range strings.Split(dialogue, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			name := dialogueLineSpeaker(line)
			if name == "" || seen[name] || isNarratorName(name) {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// arkAudioPromptLine 拼「音频N 是谁的嗓子」这段提示词。
//
// 火山官方提示词指南明确要求用「音频1」「图片1」这种带序号的指代把素材
// 绑到具体人物上（"图片1是主角张三，图片1使用音频1音色"）。只把音频塞进
// content 而不写这句，模型不知道该拿这段声音去演谁，等于白传。
//
// 返回空串表示这个镜头没有参考音频，调用方就不追加。
func arkAudioPromptLine(audios []arkRefAudio) string {
	return assetAudioPromptLine(audios)
}

// referenceAudioURLs 取画布视频节点上游连进来的音频。
//
// 与角色资产自带的 voiceSample/audio 分开：那是「角色 -> 声音」的绑定，
// 这里只是用户显式连过来的参考音频，没有角色归属，提示词里只能声明
// 「只参考音色、不要照读内容」。
func referenceAudioURLs(shot map[string]any) []string {
	var out []string
	seen := map[string]bool{}
	push := func(u string) {
		u = strings.TrimSpace(u)
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, u := range stringsOfAny(shot["referenceAudios"]) {
		push(u)
	}
	push(strOf(shot["referenceAudio"]))
	return out
}

// canvasAudioPromptLine 声明上游音频是「音色参考」而不是台词稿。
//
// 用户把音频生成节点连到视频节点时，音频内容可能是一整段剧本/旁白；
// 不写这句，模型会把音频里的台词当成要念的稿子，成片音轨就会多出一段
// 与画面无关的朗读。numbered=true 时按 content 里的音频序号编号，
// 必须排在角色样音/旁白之后。
func canvasAudioPromptLine(urls []string, start int) string {
	if len(urls) == 0 {
		return ""
	}
	labels := make([]string, 0, len(urls))
	for i := range urls {
		if start > 0 {
			labels = append(labels, "音频"+itoaStr(start+i))
		} else {
			labels = append(labels, "参考音频")
		}
	}
	return strings.Join(labels, "、") + "是用户提供的本镜声音参考：按音频里的台词、说话人变化、语气和音色生成对应的口型与表演；" +
		"成片台词与音频保持一致，不要额外添加或删减音频里没有的台词；音频里若有导演说明，它不是台词，不要念出来。"
}

// referenceVideoURLs 取本镜要发的全部参考视频地址，**顺序即连线顺序**。
//
// 两个字段都要认：
//   - `referenceVideos`（多段）：worker.runCanvasVideo 把画布上连的多段白模视频
//     按顺序全部写进来。用户的原话是「全部按顺序发」—— 白模片段的前后就是
//     叙事顺序，重排等于把片子重剪一遍。
//   - `referenceVideo`（单段）：分镜/旧调用点还在用的老字段，兜底兼容。
//
// 去重只去「完全相同的相邻重复」，不重排：用户在画布上可能不小心连了两次同一段，
// 但两段不同视频的先后必须原样保留。
func referenceVideoURLs(shot map[string]any) []string {
	var out []string
	seen := map[string]bool{}
	push := func(u string) {
		if u = strings.TrimSpace(u); u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, u := range stringsOfAny(shot["referenceVideos"]) {
		push(u)
	}
	if rv, _ := shot["referenceVideo"].(map[string]any); rv != nil {
		push(strOf(rv["url"]))
	}
	return out
}

func applyReferenceVideoPrompt(prompt string, shot map[string]any, mode string, usesOverride bool) string {
	if mode != "video-reference" || usesOverride || boolOf(shot["canvasNode"]) {
		return prompt
	}
	urls := referenceVideoURLs(shot)
	if len(urls) == 0 {
		return prompt
	}
	labels := make([]string, len(urls))
	for i := range urls {
		labels[i] = "参考视频" + itoaStr(i+1)
	}
	return appendPromptLine(prompt, strings.Join(labels, "、")+"用于参考人物动作、节奏与镜头运动。")
}

// arkSeedanceRequest 构造方舟原生 Seedance（doubao-seedance-*）的请求体。
//
// 契约与 cdance 分支的差异（依据方舟官方「视频生成教程」「Seedance 2.0 系列」
// 「Seedance 2.5 提示词指南」三份文档）：
//
//	                    cdance（旧分支，不动）        doubao-seedance-*（本函数）
//	参考音频            ✗ 完全没有                    ✓ content[].type=audio_url / role=reference_audio
//	参考视频            仅 video-reference 模式       ✓ 可与图片、音频任意组合
//	音频+纯文本         —                             2.5 可以；2.0 必须搭配图片或视频
//	ratio 自适应        仅 cdance2.5 首帧              ✓ 首帧 / 首尾帧 / 编辑任务一律 adaptive
//	duration            int                            ✓ int，另接受 -1（模型自选）
//
// 素材顺序有强约束：提示词里的「图片N」「音频N」是按 content 数组里**同类素材
// 出现的先后**从 1 开始数的。所以下面必须严格按「场景→人物→道具」写图片、
// 按 arkRefAudios 的顺序写音频，不能重排。
func arkSeedanceRequest(project, shot map[string]any, cfg *Config, duration int, mode, model, resolution string, audio bool, placement scenePlacementMode) (map[string]any, error) {
	// duration=-1 是官方规定的「由模型自选时长」，不能被区间校验拦下。
	// 本项目的分镜都会算出确定秒数，这里只在用户/上游显式给了 -1 时放行。
	if duration != -1 {
		if err := cfg.ValidateVideoDuration(model, duration); err != nil {
			return nil, err
		}
	}
	if len(cfg.VideoModels) > 0 && !containsStr(cfg.VideoModels, model) {
		return nil, apperr.WithStatus(409, "视频模型未由管理员开通")
	}
	if !containsStr(cfg.VideoModelResolutions(model), resolution) {
		return nil, apperr.WithStatus(409, "当前模型不支持所选生成分辨率")
	}
	if !containsStr([]string{"auto", "text", "reference", "frames", "video-reference"}, mode) {
		return nil, apperr.WithStatus(409, "视频生成模式无效")
	}

	framesMode := videoUsesFirstFrame(mode, shot)
	refs, err := referenceAssets(project, shot, placement)
	if err != nil {
		return nil, err
	}
	// 首帧模式：提示词不提「参考图N」——和 cdance 分支同一个理由，
	// 这里请求体也确实不发 reference_image。
	promptRefs := refs
	if framesMode || mode == "text" {
		promptRefs = nil
	}
	prompt, usesOverride := videoShotPrompt(project, shot, promptRefs, placement)
	prompt = applyReferenceVideoPrompt(prompt, shot, mode, usesOverride)

	// 参考音频：只有 2.5 系列能「纯文本 + 音频」，2.0 系列音频必须搭配图片/视频。
	assetAudios := assetReferenceAudios(project, shot)
	audios := append([]arkRefAudio(nil), assetAudios...)
	// 旁白排最后：它在提示词里就是「音频N 是旁白音色」，编号跟着 audios 走，
	// 所以必须与下面写进 content 的顺序完全一致。
	narrationURL, narrationText, hasNarration := shotNarration(shot)
	if hasNarration {
		if !videoModelCarriesRefAudio(model) {
			return nil, apperr.WithStatus(409,
				videoModelName(model)+" 不支持参考音频，旁白传不过去；请改用 Seedance 2.5 / 2.0")
		}
		audios = append(audios, arkRefAudio{Name: "旁白", URL: narrationURL})
	}
	// 画布视频节点上游连进来的音频：没有角色归属，单独编号排在角色样音/旁白之后。
	canvasAudios := referenceAudioURLs(shot)
	if framesMode && (len(assetAudios)+len(canvasAudios) > 0 || hasNarration) {
		return nil, apperr.Conflict("首尾帧模式不能同时使用参考音频")
	}
	if len(canvasAudios) > 0 && !videoModelCarriesRefAudio(model) {
		return nil, apperr.WithStatus(409,
			videoModelName(model)+" 不支持参考音频，画布音频传不过去；请改用 Seedance 2.5 / 2.0")
	}
	audioCount := len(audios) + len(canvasAudios)
	if err := validateVideoAudioCount(model, audioCount); err != nil {
		return nil, err
	}
	// 保留手改提示词，同时明确指出每段资产参考音频的归属。
	prompt = applyAudioReferencePrompt(prompt, shot, assetAudios, "音频")
	if !usesOverride {
		if hasNarration {
			prompt = prompt + "\n\n" + narrationPromptLine("音频"+itoaStr(len(audios)), narrationText)
		}
		if line := canvasAudioPromptLine(canvasAudios, len(audios)+1); line != "" {
			prompt = prompt + "\n\n" + line
		}
	}
	if len([]rune(prompt)) > 5000 {
		return nil, apperr.WithStatus(409, "镜头和资产描述总长度超过 5000 字，请精简后生成")
	}

	content := []map[string]any{{"type": "text", "text": prompt}}

	// ---- 参考视频 ----
	if mode == "video-reference" {
		// 画布节点例外，理由同上面 cdance 分支：视频是用户自己连进来的，
		// 不该被「分镜参考视频」那个运营开关挡住。
		if !cfg.VideoReferenceEnabled && !boolOf(shot["canvasNode"]) {
			return nil, apperr.WithStatus(409, "参考视频生成尚未开放")
		}
		rv, _ := shot["referenceVideo"].(map[string]any)
		if rv == nil || strOf(rv["url"]) == "" {
			return nil, apperr.WithStatus(409, "请先上传参考视频")
		}
		// 多段按连线顺序全部发出，理由同 cdance 分支同一处。
		for _, u := range referenceVideoURLs(shot) {
			content = append(content, map[string]any{
				"type":      "video_url",
				"video_url": map[string]any{"url": u},
				"role":      "reference_video",
			})
		}
	}

	// ---- 图片 ----
	if framesMode {
		// 首尾帧：方舟这两个模型都支持 first_frame / last_frame。
		if strOf(shot["image"]) == "" {
			return nil, apperr.WithStatus(409, "请先生成或上传镜头首帧")
		}
		content = append(content, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": strOf(shot["image"])},
			"role":      "first_frame",
		})
		if strOf(shot["lastFrame"]) != "" {
			content = append(content, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": strOf(shot["lastFrame"])},
				"role":      "last_frame",
			})
		}
	} else if mode != "text" {
		if mode == "reference" && len(refs)+audioCount == 0 {
			return nil, apperr.Conflict("参考素材模式至少需要一张图片、一段视频或一段音频")
		}
		// 图片数量上限按官方能力表卡住，避免超限被上游整单打回。
		//   2.5            30 张
		//   2.5 flash      10 张
		//   2.0 系列        9 张
		limit := 9
		switch {
		case strings.Contains(model, "flash"):
			limit = 10
		case arkSeedance25Re.MatchString(model):
			limit = 30
		}
		if len(refs) > limit {
			return nil, apperr.WithStatus(409,
				fmt.Sprintf("%s 最多支持 %d 张参考图，本镜有 %d 张", videoModelName(model), limit, len(refs)))
		}
		for _, a := range refs {
			content = append(content, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": strOf(a["image"])},
				"role":      "reference_image",
			})
		}
	}

	// ---- 参考音频 ----
	//
	if err := cfg.ValidateVideoAudioInputs(model, audioCount, !framesMode && mode != "text" && len(refs) > 0, mode == "video-reference"); err != nil {
		return nil, err
	}
	for _, a := range audios {
		content = append(content, map[string]any{
			"type":      "audio_url",
			"audio_url": map[string]any{"url": a.URL},
			"role":      "reference_audio",
		})
	}
	for _, u := range canvasAudios {
		content = append(content, map[string]any{
			"type":      "audio_url",
			"audio_url": map[string]any{"url": u},
			"role":      "reference_audio",
		})
		log.Printf("[video] %s 携带画布参考音频 -> %s", videoModelName(model), u)
	}

	// ratio：首帧 / 首尾帧任务在方舟侧必须自适应（保持与输入图一致的宽高比），
	// 这一点与 cdance2.5 首帧的处理一致，所以判定条件直接复用 framesMode。
	//
	// 参考视频模式同理，而且**更强制**：实测（2026-11-26，真实素材）
	// 带 video_url 时服务商把任务判成「视频编辑」类，自定义 ratio 会被直接拒绝：
	//   InvalidParameter.TaskTypeConstraint
	//   「ratio must be adaptive, duration must be -1
	//     （output ratio and duration follow the input video）」
	// 所以这条路上不用用户选的比例，一律交给输入视频。
	ratio := videoOutputRatio(project, shot, model)
	if framesMode || mode == "video-reference" {
		ratio = "adaptive"
	}

	body := map[string]any{
		"model":             model,
		"content":           content,
		"duration":          duration,
		"resolution":        resolution,
		"ratio":             ratio,
		"generate_audio":    audio,
		"return_last_frame": true,
		"watermark":         cfg.VisibleWatermark,
	}
	if boolOf(shot["canvasNode"]) && audioCount > 0 && arkSeedance25Re.MatchString(model) && cfg.VideoAPIStyle != "yuanjet" {
		body["omni_reference_task_type"] = "reference"
	}
	if len(audios) > 0 {
		log.Printf("[video] %s 携带 %d 段参考音频：%s", videoModelName(model), len(audios), arkAudioNames(audios))
	}
	return body, nil
}

// arkGatewayBody 把方舟原生请求体改写成 yuanjet 网关（New API）认的形态。
//
// 【为什么必须改写：2026-11-23 线上实测，顶层 content 会被网关整个丢掉】
//
// 直接用官方原生体打 https://api.yuanjet.com/v1/videos：
//
//	顶层 content + 顶层 prompt  → 任务成功，但**参考图完全不生效**
//	                               (给的是一张纯紫色渐变图，成片却是海边奔跑的白裙女子，
//	                                说明图片根本没进模型)
//	只给顶层 content、不给 prompt → 400
//	  InvalidParameter: The parameter `content[0].text.text` ... text content must
//	  contain a prompt description when no image is provided
//	用坏图/坏音频地址打顶层 content → 照样 completed
//	                               (真读过了就必然失败，说明字段被静默跳过)
//
// 网关自己把答案写在报错里：
//
//	Doubao requires image and video references to be URLs inside metadata.content
//
// 换成 metadata.content 之后立刻见效（都是实测，不是推断）：
//
//	坏图片地址 → `content[0].image_url.url ... resource not found`
//	1 秒音频   → `audio duration must be greater than or equal to 1.8`
//	             (说明 reference_audio 真的被解析了)
//	真图片     → 成片首帧就是那张图
//
// 【参数位置也分两层，只有放对才生效】
//
//	顶层 prompt     → 必须。网关用它的非空来判定「无图也要有描述」
//	顶层 duration   → 必须。放 metadata 里无效
//	metadata 里      → content[]、resolution、ratio
//
// 实测依据（同一张图、只改字段位置）：
//
//	顶层 ratio=9:16  → 输出 1280x720（横屏，被忽略）
//	metadata.ratio   → 输出 720x1280（竖屏，生效）
//	顶层 1080p + metadata → 走到插件的分辨率校验，flash 明确只收 480p/720p
//
// 所以顶层只留 prompt 与 duration，其余全塞 metadata。
func arkGatewayBody(native map[string]any, content []map[string]any) map[string]any {
	var texts []string
	media := make([]map[string]any, 0, len(content))
	for _, c := range content {
		if strOf(c["type"]) == "text" {
			if t := strOf(c["text"]); t != "" {
				texts = append(texts, t)
			}
			continue
		}
		media = append(media, c)
	}
	// prompt 必须是字符串标量。方舟在没有图片时会校验它非空，
	// 所以哪怕空串也要显式给出，别让网关猜。
	body := map[string]any{
		"model":    strOf(native["model"]),
		"prompt":   strings.Join(texts, "\n"),
		"duration": int(floatOf(native["duration"])),
	}

	md := map[string]any{}
	if len(media) > 0 {
		md["content"] = media
	}
	// resolution / ratio 只有放进 metadata 才被网关读到。
	for _, k := range []string{"resolution", "ratio"} {
		if v := strOf(native[k]); v != "" {
			md[k] = v
		}
	}
	if len(md) > 0 {
		body["metadata"] = md
	}

	// generate_audio / watermark / return_last_frame 顶层照发：
	// 这几个没观察到「放 metadata 才生效」的现象，且官方原生体就是顶层，
	// 保留原位置才能和文档一一对上，排查时不用二次翻译。
	for _, k := range []string{"generate_audio", "watermark", "return_last_frame"} {
		if v, ok := native[k]; ok && v != nil {
			body[k] = v
		}
	}
	return body
}

// videoSubmitError 把「提交阶段」的失败翻译成人能看懂的一句话。
//
// 【为什么需要：方舟这三个模型的失败分两类，前端原来都只看到同一句话】
//
//  1. 网关没配渠道（运营问题）
//     2026-11-23 实测 doubao-seedance-2-5-260628：
//     `No available channel for model ... the model is claimed by a task plugin,
//     which has no enabled channel serving it`
//     这个模型**出现在 /v1/models 列表里**，所以后台能勾、前端能选，
//     但一提交就失败。不翻译的话用户只会看到「视频服务未返回任务编号」，
//     自然会去反复重试、反复改提示词，问题却始终在网关侧。
//
//  2. 请求参数被上游拒绝（我们的问题）
//     例如 flash 用 1080p：`resolution must be one of 480p, 720p`。
//
// 两类都保留原始信息（截断到 300 字），因为排查时那句英文才是唯一线索。
func videoSubmitError(model string, err error) error {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "no available channel"),
		strings.Contains(low, "model_not_found"),
		strings.Contains(low, "does not exist"):
		return WithGenerationFailure(apperr.WithStatus(502, fmt.Sprintf(
			"网关没有为 %s 配置可用渠道，请联系管理员在网关后台启用该模型（模型列表里能看到，不代表能调用）：%s",
			model, truncateRunes(msg, 300))), GenerationFailureCode(err))
	case strings.Contains(low, "resolution must be one of"):
		return WithGenerationFailure(apperr.WithStatus(409, fmt.Sprintf(
			"%s 不支持当前清晰度，请改用支持的分辨率：%s", model, truncateRunes(msg, 300))), GenerationFailureCode(err))
	}
	return err
}

// truncateRunes 按「字符」截断（不是字节），避免把中文或 emoji 切成乱码。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// arkAudioNames 只给日志用：把参考音频的角色名连成一句，方便排查「配错嗓子」。
func arkAudioNames(audios []arkRefAudio) string {
	names := make([]string, 0, len(audios))
	for _, a := range audios {
		if a.Name == "" {
			names = append(names, "未命名")
			continue
		}
		names = append(names, a.Name)
	}
	return strings.Join(names, "、")
}

// VideoPromptForShot 返回**实际会发给服务商的那段提示词**。
//
// 为什么要单独开一个出口：前端原来在镜头卡片里自己拼了一份「镜头N（0–3秒），中景：描述；对白：…」，
// 与后端真实提示词（场景锚定、发型约束、逐秒出场、对白完整性、参考图编号…）完全不同。
// 用户看不到完整提示词，就无法判断「生成的视频为什么不像参考图」—— 用户 2026-11-18 原话：
// 「镜头都可以放到对应镜头里面展示出来，不然用户都看不到完整的提示词」。
//
// 分支必须与 videoRequest 完全一致（同一次判断、同一个函数），
// 否则预览是一份、实际发出去是另一份，比不给预览更糟。
type VideoPromptPreview struct {
	Text       string
	References []VideoPromptReference
	Stale      bool
}

// Index is scoped to the current generation and to the media type.
type VideoPromptReference struct {
	Index       int            `json:"index"`
	MediaType   string         `json:"mediaType"`
	AssetID     string         `json:"assetId,omitempty"`
	Kind        string         `json:"kind,omitempty"`
	Name        string         `json:"name,omitempty"`
	URL         string         `json:"url"`
	PreviewOnly bool           `json:"previewOnly,omitempty"`
	Footings    []sceneFooting `json:"footings,omitempty"`
}

func VideoPromptForShot(project, shot map[string]any, cfg *Config) (VideoPromptPreview, error) {
	shot = withoutStagingSketch(withoutMainImageSceneCrops(project, shot))
	generation, _ := shot["generation"].(map[string]any)
	mode := shotVideoMode(shot)
	model := strOf(generation["model"])
	var sandStoryboard bool
	selected := cfg
	if cfg != nil {
		model, _ = ResolveVideoSelection(generation, cfg)
		selected = cfg.ForVideoModel(model)
		sandStoryboard = selected.VideoAPIStyle == "sand" && selected.VideoProvider != BeatAPIProvider &&
			museVideoRe.MatchString(model) && !boolOf(shot["canvasNode"])
	}
	if err := validateSceneCellVideoModel(shot, cfg, model); err != nil {
		return VideoPromptPreview{}, err
	}
	ark := isArkSeedance(model)
	usesSeedanceContent := cfg == nil || cfg.VideoProvider == "seedance" || ark || sandStoryboard
	acceptsReferences := mode != "text" && !videoUsesFirstFrame(mode, shot)
	var refs []map[string]any
	if acceptsReferences && usesSeedanceContent {
		var err error
		refs, err = referenceAssets(project, shot, scenePlacementCaption)
		if err != nil {
			return VideoPromptPreview{}, err
		}
	}
	prompt, usesOverride := videoShotPrompt(project, shot, refs, scenePlacementCaption)
	videoRefs := referenceVideoURLs(shot)
	useVideo := len(videoRefs) > 0 && mode == "video-reference" && usesSeedanceContent &&
		(cfg == nil || cfg.VideoReferenceEnabled || boolOf(shot["canvasNode"]))
	if sandStoryboard {
		useVideo = acceptsReferences && len(videoRefs) > 0 && selected.VideoReferenceEnabled && selected.VideoModelAllowsReference(model, "video")
		if useVideo {
			prompt = appendSandVideoReferences(prompt, len(videoRefs))
		}
	} else if useVideo {
		prompt = applyReferenceVideoPrompt(prompt, shot, mode, usesOverride)
	}
	if len(videoRefs) == 0 {
		// Workbench uploads can also be stored in the old URL-only form.
		if saved := strings.TrimSpace(strOf(shot["referenceVideo"])); saved != "" {
			videoRefs = []string{saved}
		}
	}
	preview := VideoPromptPreview{Stale: !usesOverride && PromptOverride(shot) != ""}
	for i, image := range refs {
		ref := VideoPromptReference{
			Index: i + 1, MediaType: "image", AssetID: strOf(image["id"]), Kind: strOf(image["kind"]),
			Name: strOf(image["name"]), URL: strOf(image["image"]),
		}
		if stagingImage, ok := image["stagingImage"].(stagingSceneImage); ok && boolOf(image["sceneCell"]) {
			ref.URL, ref.Footings = stagingImage.Original, stagingImage.Footings
		}
		preview.References = append(preview.References, ref)
	}
	for i, url := range videoRefs {
		preview.References = append(preview.References, VideoPromptReference{Index: i + 1, MediaType: "video", URL: url, PreviewOnly: !useVideo})
	}
	var pendingAudios []arkRefAudio
	assetAudios := collectAssetReferenceAudios(project, shot, &pendingAudios)
	previewOnlyAudio := cfg != nil && (!videoModelSupportsAssetAudio(model) || videoUsesFirstFrame(mode, shot))
	if sandStoryboard {
		assetAudios = sandReferenceAudios(shot, assetAudios)
		previewOnlyAudio = !acceptsReferences || !selected.VideoModelAllowsReference(model, "audio")
	}
	for i, audio := range assetAudios {
		preview.References = append(preview.References, VideoPromptReference{
			Index: i + 1, MediaType: "audio", Kind: audio.Kind, Name: audio.Name, URL: audio.URL,
			PreviewOnly: previewOnlyAudio,
		})
	}
	narrationURL, narrationText, hasNarration := shotNarration(shot)
	canvasAudios := referenceAudioURLs(shot)
	nextAudio := len(assetAudios) + 1
	if !sandStoryboard && videoModelCarriesRefAudio(model) && usesSeedanceContent {
		if hasNarration {
			preview.References = append(preview.References, VideoPromptReference{
				Index: nextAudio, MediaType: "audio", Kind: "narration", Name: "旁白", URL: narrationURL,
			})
			nextAudio++
		}
		for i, url := range canvasAudios {
			preview.References = append(preview.References, VideoPromptReference{Index: nextAudio + i, MediaType: "audio", URL: url})
		}
		nextAudio += len(canvasAudios)
	}
	for i, audio := range pendingAudios {
		preview.References = append(preview.References, VideoPromptReference{
			Index: nextAudio + i, MediaType: "audio", Kind: audio.Kind, Name: audio.Name + "（已选 Seed-Audio 音色，待生成样音）", PreviewOnly: true,
		})
	}
	if sandStoryboard {
		if previewOnlyAudio {
			assetAudios = nil
		}
		preview.Text = sandStoryboardAudioPrompt(prompt, refs, assetAudios, sandAudioNamedReferences)
		return preview, nil
	}

	assetLine := assetAudioPromptLine(assetAudios)
	if ark && assetLine != "" {
		prompt = appendPromptLine(prompt, assetLine)
	}
	if !usesOverride && usesSeedanceContent && videoModelCarriesRefAudio(model) {
		label := ""
		start := 0
		if ark {
			label = "音频" + itoaStr(len(assetAudios)+1)
			start = nextAudio
		}
		if hasNarration {
			prompt = appendPromptLine(prompt, narrationPromptLine(label, narrationText))
		}
		if line := canvasAudioPromptLine(canvasAudios, start); line != "" {
			prompt = appendPromptLine(prompt, line)
		}
	}
	if !ark && assetLine != "" {
		prompt = appendPromptLine(prompt, assetLine)
	}
	preview.Text = prompt
	return preview, nil
}

func validateSceneCellVideoModel(shot map[string]any, cfg *Config, model string) error {
	if cfg != nil && cfg.VideoProvider == BeatAPIProvider && cfg.VideoModelAllowsReference(model, "image") {
		return nil
	}
	if cfg != nil && (hasSceneCell(shot) || hasStagingFusion(shot)) && !isArkSeedance(model) &&
		(cfg.VideoProvider != "seedance" || !supportsMultiRefImage(model)) {
		return apperr.Conflict("当前视频模型无法接收场景/俯视参考图，请选择支持参考图的模型")
	}
	return nil
}

func appendPromptLine(prompt, line string) string {
	if strings.TrimSpace(prompt) == "" {
		return line
	}
	return prompt + "\n\n" + line
}

// GenerateVideo 对应 video-provider.mjs 的 generateVideo() 主链路：
// demo 生成彩条；live 按 VIDEO_PROVIDER 走 DashScope 万相或 Seedance。
// resume 为跨 tick 续接的远端任务（id/fingerprint），当前实现先支持同一次调用内轮询。
// VideoOptions 对齐原版 generate*(..., options) 里 worker 注入的那几项。
//
// Resume 是上次失败时留在 job.input.remoteTask 里的快照。有它就别重新提交，
// 直接接着轮询/下载同一条服务商任务（原版 seedance-provider.mjs:43 `let remote=options.resume`）。
// OnCreated 在**首次提交成功后立刻**回调，让 worker 把 remoteTask 写进 job.input ——
// 这正是历史上缺失的一环：写完之前任何失败都只能靠「再提交一次」，等于重复计费。
type VideoOptions struct {
	Resume         any
	OnCreated      func(map[string]any)
	IdempotencyKey string
}

// videoOpts 取第一个传入的选项（调用方不传就是零值，行为与旧版一致）。
func videoOpts(opts []VideoOptions) VideoOptions {
	if len(opts) > 0 {
		return opts[0]
	}
	return VideoOptions{}
}

func videoRunConfig(cfg *Config, model string, remote any) (*Config, error) {
	run := cfg.ForVideoModel(model)
	if RemoteTaskID(remote) == "" {
		return run, nil
	}
	checkpoint, _ := remote.(map[string]any)
	platform := run.VideoPlatformFor(model)
	selected := *run
	if original := strOf(checkpoint["videoPlatform"]); original != "" {
		if boolOf(checkpoint["videoPlatformBound"]) && KnownVideoPlatform(original) {
			if original != platform || !run.videoRouteBound {
				selected = cfg.forVideoPlatform(model, original)
			}
			platform = original
		} else if original != platform {
			return nil, apperr.Conflict("原任务使用的视频平台已变化，请先在原平台核对任务状态")
		}
	}
	// Only existing upstream tasks may poll a closed platform. The adapters
	// still verify the original request and endpoint before polling.
	selected.videoRouteModel, selected.videoRoutePlatform = model, platform
	selected.videoRouteResume = true
	return &selected, nil
}

func GenerateVideo(ctx context.Context, httpc *http.Client, cfg *Config, ffmpegPath, mediaDir string, project, shot map[string]any, opts ...VideoOptions) (map[string]any, error) {
	id := NewID()
	vo := videoOpts(opts)
	setting, _ := shot["generation"].(map[string]any)
	selectedModel, _ := ResolveVideoSelection(setting, cfg)
	if cfg.Mode == "demo" {
		if err := cfg.CheckVideoPlatform(selectedModel); err != nil {
			return nil, err
		}
		duration := 4
		if boolOf(shot["canvasNode"]) {
			generation, _ := shot["generation"].(map[string]any)
			model, _ := ResolveVideoSelection(generation, cfg)
			duration = int(math.Ceil(floatOf(shot["duration"])))
			if err := cfg.ValidateVideoDuration(model, duration); err != nil {
				return nil, err
			}
		}
		out := filepath.Join(mediaDir, id+".mp4")
		if ffmpegPath == "" {
			ffmpegPath = "ffmpeg"
		}
		if _, err := RunProcess(ctx, ffmpegPath, []string{
			"-y", "-nostdin", "-f", "lavfi",
			"-i", fmt.Sprintf("testsrc2=size=1280x720:rate=24:duration=%d", duration),
			"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
			"-shortest", "-c:v", "libx264", "-preset", "ultrafast",
			"-crf", "30", "-pix_fmt", "yuv420p", "-c:a", "aac", out,
		}); err != nil {
			return nil, err
		}
		storage.Upload(ctx, out, "/media/"+id+".mp4", "video/mp4")
		return map[string]any{
			"video": "/media/" + id + ".mp4", "lastFrame": "",
			"source": "demo", "model": "demo", "generatedAudio": false,
		}, nil
	}
	checkpoint := beatAPIJobOptions(ctx, "video")
	if vo.Resume == nil {
		vo.Resume = checkpoint.Resume
	}
	runCfg, err := videoRunConfig(cfg, selectedModel, vo.Resume)
	if err != nil {
		return nil, err
	}
	selected := *runCfg
	selected.VideoModel, selected.VideoResolution = ResolveVideoSelection(setting, runCfg)
	runCfg = &selected
	if err := runCfg.AssertReady("video"); err != nil {
		return nil, err
	}
	if runCfg.VideoProvider == BeatAPIProvider {
		if vo.OnCreated == nil {
			vo.OnCreated = checkpoint.OnCreated
		}
		if vo.IdempotencyKey == "" {
			vo.IdempotencyKey = checkpoint.IdempotencyKey
		}
	}

	resume, _ := vo.Resume.(map[string]any)
	resuming := RemoteTaskID(vo.Resume) != ""
	if !resuming && boolOf(shot["canvasNode"]) && shotVideoMode(shot) == "frames" {
		if err := runCfg.ValidateCanvasVideoFrames(selectedModel); err != nil {
			return nil, err
		}
	}
	if !resuming || boolOf(resume["savedSceneGridsOnly"]) {
		shot = withoutMainImageSceneCrops(project, shot)
	}
	if !resuming || boolOf(resume["withoutStagingSketch"]) {
		shot = withoutStagingSketch(shot)
	}
	placement := scenePlacementCaption
	if resuming && intOf(resume["scenePlacementVersion"]) != int(scenePlacementCaption) {
		placement = scenePlacementOriginal
		if boolOf(resume["sceneFootings"]) {
			placement = scenePlacementDots
		}
	}
	// Older Sand frame jobs used native parts and must keep polling that API.
	sandFrameBase := ""
	if !resuming || boolOf(resume["sandArkFrames"]) {
		sandFrameBase = sandArkFrameBase(shot, runCfg, selectedModel)
	}
	if resuming && boolOf(resume["sandArkFrames"]) && sandFrameBase == "" {
		return nil, apperr.Conflict("原首尾帧任务的 Sand.ai 平台或生成模式已变化，请先核对原任务")
	}
	sandRoute := sandVideoRoute{
		arkFrames:   sandFrameBase != "",
		audioPrompt: sandAudioNamedReferences,
		// Only older audio-reference tasks were submitted with enhancement disabled.
		resumeWithoutEnhancement: resuming && boolOf(resume["sandAudioReferencePrompt"]) &&
			!boolOf(resume["sandDefaultPromptEnhancement"]),
	}
	if resuming && !boolOf(resume["sandNamedAudioReferences"]) {
		sandRoute.audioPrompt = sandAudioGenericSummary
		if boolOf(resume["sandAudioReferencePrompt"]) {
			sandRoute.audioPrompt = sandAudioDescriptiveNotes
		}
	}
	body, err := videoRequestForRoute(project, shot, runCfg, placement, sandRoute)
	if err != nil {
		return nil, err
	}
	if !resuming {
		if created := vo.OnCreated; created != nil {
			vo.OnCreated = func(checkpoint map[string]any) {
				checkpoint["videoPlatform"] = runCfg.VideoPlatformFor(selectedModel)
				checkpoint["videoPlatformBound"] = runCfg.videoRouteBound
				if sandFrameBase != "" {
					checkpoint["sandArkFrames"] = true
				}
				if runCfg.VideoAPIStyle == "sand" && museVideoRe.MatchString(selectedModel) && !sandRoute.arkFrames {
					checkpoint["sandAudioReferencePrompt"] = true
					checkpoint["sandNamedAudioReferences"] = true
					checkpoint["sandDefaultPromptEnhancement"] = true
				}
				checkpoint["scenePlacementVersion"] = int(placement)
				checkpoint["savedSceneGridsOnly"] = true
				checkpoint["withoutStagingSketch"] = true
				created(checkpoint)
			}
		}
	}
	if runCfg.VideoProvider == BeatAPIProvider {
		return generateBeatAPIVideo(ctx, httpc, runCfg, ffmpegPath, mediaDir, id, body, vo)
	}
	logicalModel := strOf(body["model"])
	log.Printf("[video] 任务路由 model=%s provider=%s style=%s base=%s", logicalModel, runCfg.VideoProvider, runCfg.VideoAPIStyle, runCfg.VideoBase)
	if happywanRe.MatchString(logicalModel) &&
		!strings.Contains(runCfg.VideoBase, "qianwenaiapi.com") &&
		!strings.HasSuffix(hostOf(runCfg.VideoBase), ".maas.aliyuncs.com") {
		// 不直接拦截：可能有自建 DashScope 兼容网关。但这行日志能直接看出
		// HappyWan 是不是错用了全局 Yuanjet 配置。
		log.Printf("[video] HappyWan 未使用百炼业务空间专属域名：%s", runCfg.VideoBase)
	}

	if happywanRe.MatchString(logicalModel) {
		return generateDashscope(ctx, httpc, runCfg, ffmpegPath, mediaDir, body, logicalModel, id, vo)
	}
	// 接口格式和接口地址是两件事：
	//   apiStyle= 决定请求体形状、追加的路径、轮询/解析方式；
	//   VideoBase= 指定服务地址，Sand 官方首尾帧沿用该地址的同源兼容接口。
	style := strings.ToLower(strings.TrimSpace(runCfg.VideoAPIStyle))
	if museVideoRe.MatchString(selectedModel) {
		if style == "sand" {
			if sandFrameBase != "" {
				framesCfg := *runCfg
				framesCfg.VideoBase = sandFrameBase
				return generateSeedance(ctx, httpc, &framesCfg, ffmpegPath, mediaDir, body, selectedModel, id, vo)
			}
			// Sand.ai 契约：<base>/v2/generations。
			return generateSandAI(ctx, httpc, runCfg, ffmpegPath, mediaDir, body, selectedModel, id, vo)
		}
		if style == "yuanjet" {
			// Yuanjet 契约：<base>/videos。
			return generateYuanjet(ctx, httpc, runCfg, ffmpegPath, mediaDir, body, logicalModel, id, vo)
		}
		return nil, apperr.WithStatus(409, "magi-2 / muse-video 请选择 sand 或 yuanjet 接口格式")
	}
	// 非 Muse 模型完全保持原行为：yuanjet 走网关 /videos，其余走原生/DashScope。
	if runCfg.VideoProvider == "seedance" {
		if style == "yuanjet" {
			return generateYuanjet(ctx, httpc, runCfg, ffmpegPath, mediaDir, body, logicalModel, id, vo)
		}
		return generateSeedance(ctx, httpc, runCfg, ffmpegPath, mediaDir, body, logicalModel, id, vo)
	}
	return generateDashscope(ctx, httpc, runCfg, ffmpegPath, mediaDir, body, logicalModel, id, vo)
}

func videoDownloadLimit(resolution string) int64 {
	if resolution == "4k" {
		return 128 * 1024 * 1024
	}
	return 64 * 1024 * 1024
}

// downloadYuanjetContent 走网关鉴权的 /videos/{id}/content，
// 拒绝重定向和 JSON/HTML 响应。
func downloadYuanjetContent(ctx context.Context, httpc *http.Client, base, key, taskID string, limit int64) ([]byte, error) {
	target := strings.TrimRight(base, "/") + "/videos/" + url.PathEscape(taskID) + "/content"
	if u, err := url.Parse(target); err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, apperr.WithStatus(409, "视频下载接口配置无效")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, apperr.WithStatus(502, "视频下载接口配置无效")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	cl := *httpc
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return nil, apperr.WithStatus(502, "视频文件下载中断，请稍后重试")
	}
	defer resp.Body.Close()
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || strings.Contains(ct, "json") || strings.Contains(ct, "text/html") {
		return nil, apperr.WithStatus(502, "视频文件暂不可下载，请稍后重试")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, apperr.WithStatus(502, "视频文件下载中断，请稍后重试")
	}
	if int64(len(data)) > limit {
		return nil, apperr.WithStatus(413, "生成文件超过存储限制")
	}
	return data, nil
}

// extractTailFrame 抽最后一帧存成 JPEG，供下一镜头做衔接首帧。
//
// **抽不到帧不算任务失败**。这里踩过一个很隐蔽的坑（r54）：
//
//	上游 minimax-h3 出片时音轨常比视频轨长约 0.1s（容器时长取两者最大值），
//	于是 `-sseof -0.1` 从「活到结尾」的位置往前 seek，落进只有音频、没有画面的
//	区间。ffmpeg 在 seek 窗口里找不到可解码的视频帧时**既不报错也不写文件，
//	退出码还是 0**。旧代码只在「退出码非 0」时才兜底，于是直接去读那个从不存在的
//	jpg，报出「尾帧文件无效」——用户看到的像视频坏了，实际视频是好的。
//
// 现在改成：每一档都**校验产物文件**而不是只看退出码，三档依次降级；
// 全部失败只记日志并返回空字符串，调用方照常保存视频、把 lastFrame 置空。
// 尾帧只是衔接用的辅助产物，不能因为它扔掉一条已经付过费的正片。
func extractTailFrame(ctx context.Context, ffmpegPath, videoPath, framePath string) string {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	if st, err := os.Stat(videoPath); err != nil || st.Size() < 1024 {
		var size int64
		if st != nil {
			size = st.Size()
		}
		log.Printf("[video] 抽帧前检查失败：%s 大小 %d，err=%v", videoPath, size, err)
		return ""
	}
	attempts := []struct {
		label string
		args  []string
	}{
		{
			label: "-sseof -0.1",
			args: []string{
				"-nostdin", "-hide_banner", "-loglevel", "error",
				"-sseof", "-0.1", "-i", videoPath,
				"-frames:v", "1", "-q:v", "2", "-threads", "2", framePath,
			},
		},
		{
			// 部分容器 / 短片段用 -sseof -0.1 定位会越界：从结尾往前 1 秒 + 允许覆盖写入。
			label: "-sseof -1",
			args: []string{
				"-nostdin", "-hide_banner", "-loglevel", "error",
				"-sseof", "-1", "-i", videoPath,
				"-update", "1", "-q:v", "2", "-threads", "2", framePath,
			},
		},
		{
			// 最后一档：完全不解 seek，全解码 + 持续覆盖写同一张图，
			// 最终留在文件里的就是最后一帧。音画时长不一致时唯一可靠的办法。
			label: "全解码",
			args: []string{
				"-nostdin", "-hide_banner", "-loglevel", "error",
				"-i", videoPath,
				"-map", "0:v:0", "-update", "1", "-q:v", "2", "-threads", "2", framePath,
			},
		},
	}
	for _, a := range attempts {
		// 每一档都先删掉上一档可能留下的半成品，否则「文件存在」判定会假阳性。
		_ = os.Remove(framePath)
		_, stderr, err := RunProcessDetail(ctx, ffmpegPath, a.args)
		if err != nil {
			// 上下文被取消时要原样上报，不能被当成「抽帧失败、继续出片」。
			if ctx.Err() != nil {
				return ""
			}
			log.Printf("[video] %s 抽帧报错：%v｜stderr=%s", a.label, err, clipText(stderr, 200))
			continue
		}
		if !isJPEGFile(framePath) {
			log.Printf("[video] %s 抽帧无产物（ffmpeg 静默成功但未写文件）｜stderr=%s", a.label, clipText(stderr, 200))
			continue
		}
		if a.label != attempts[0].label {
			log.Printf("[video] 尾帧由「%s」兜底取得（%s）", a.label, framePath)
		}
		return "/media/" + filepath.Base(framePath)
	}
	log.Printf("[video] 三档抽帧全部失败，视频保留、尾帧留空：%s", videoPath)
	return ""
}

// isJPEGFile 判断文件存在且确实是 JPEG（SOI 标记 FF D8）。
// makeFastStart 把 mp4 的索引（moov atom）从文件尾搬到文件头，即 `-movflags +faststart`。
//
// 【为什么必须做】2026-11-20 用户第三次反馈「播放器只放 1-3 秒就暂停」。
// 查数据都是好的：素材真实 15.1s、镜头 duration 6s、sourceStart 0/6/11、
// COS 和 /media 的 Range 都返回 206。病灶在**容器本身**：
// 模型返回的原片把 moov 放在文件 99.8% 的位置（非 faststart），
// 浏览器要边下边播就必须先拿到文件尾部那份索引才能知道时长/关键帧位置；
// 索引没到之前只能把已缓冲的那一小段解出来（正好 1~3 秒），然后卡住。
// 而 `_dub.mp4` 副本被 ffmpeg 重封装过，天然是 faststart，所以「配音版能播完、
// 原片播一半」——这正好解释了为什么看起来像播放器逻辑的问题。
//
// 【为什么是重封装不是重编码】`-c copy` 只搬 box，不碰像素，秒级且无损；
// 唯一代价是 moov 变大时文件尺寸微调。失败不能判死：正片已经付过费，
// 大不了退回非 faststart（能下载完再看），绝不能因此丢掉视频。
func makeFastStart(ctx context.Context, ffmpegPath, videoPath string) {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	if st, err := os.Stat(videoPath); err != nil || st.Size() < 1024 {
		return
	}
	if mp4IsFastStart(videoPath) {
		return
	}
	tmp := videoPath + ".fs.mp4"
	_ = os.Remove(tmp)
	_, stderr, err := RunProcessDetail(ctx, ffmpegPath, []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", videoPath,
		"-c", "copy", "-movflags", "+faststart",
		tmp,
	})
	if err != nil || ctx.Err() != nil {
		_ = os.Remove(tmp)
		log.Printf("[video] faststart 重封装失败（保留原片）：%v｜stderr=%s", err, clipText(stderr, 200))
		return
	}
	if st, err := os.Stat(tmp); err != nil || st.Size() < 1024 {
		_ = os.Remove(tmp)
		log.Printf("[video] faststart 重封装无产物（保留原片）｜stderr=%s", clipText(stderr, 200))
		return
	}
	if err := os.Rename(tmp, videoPath); err != nil {
		_ = os.Remove(tmp)
		log.Printf("[video] faststart 产物替换失败（保留原片）：%v", err)
	}
}

// MP4IsFastStartForTool 是 mp4IsFastStart 的导出包装，给 cmd/fastfix 这类
// 存量修补工具用。业务代码请直接用 mp4IsFastStart，别从这里绕。
func MP4IsFastStartForTool(path string) bool { return mp4IsFastStart(path) }

// mp4IsFastStart 判断 moov 是否在 mdat 之前。
//
// 只读 box 头逐级跳过，不把整个文件读进内存（成片动辄几十 MB）。
// 判不出来（结构不认识、原子跨过末尾）时**返回 false** —— 宁可多跑一次
// 无意义的 `-c copy`，也不要漏掉一个真·非 faststart 的文件。
func mp4IsFastStart(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var offset int64
	for i := 0; i < 64; i++ {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return false
		}
		var head [8]byte
		if _, err := io.ReadFull(f, head[:]); err != nil {
			return false
		}
		box := string(head[4:8])
		size := int64(binaryBigEndianUint32(head[0:4]))
		switch {
		case box == "moov":
			return true // 还没遇到 mdat 就见到 moov = 索引在前
		case box == "mdat":
			return false
		case size == 1:
			// 64 位 largesize，紧跟在 8 字节头后面。
			var big [8]byte
			if _, err := io.ReadFull(f, big[:]); err != nil {
				return false
			}
			size = int64(binaryBigEndianUint64(big[0:8]))
		}
		if size < 8 {
			return false // 0 表示「到文件末尾」，结构不认识就放弃判断
		}
		offset += size
	}
	return false
}

// binaryBigEndianUint32 / Uint64 手写解析，避免为两个 box 头引入 encoding/binary
// 之外的新依赖（encoding/binary 本身就在标准库里，这里只是图省事不 import）。
func binaryBigEndianUint32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func binaryBigEndianUint64(b []byte) uint64 {
	return uint64(binaryBigEndianUint32(b[0:4]))<<32 | uint64(binaryBigEndianUint32(b[4:8]))
}

func isJPEGFile(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.Size() < 4 {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 2 {
		return false
	}
	return data[0] == 0xff && data[1] == 0xd8
}

// ffmpegHint 把 ffmpeg 的 stderr 翻译成一句人能直接照做的提示。
func ffmpegHint(stderr string) string {
	s := strings.ToLower(stderr)
	switch {
	case strings.Contains(s, "no such file") || strings.Contains(s, "not found"):
		return "FFmpeg 未安装或 FFMPEG_PATH 配置错误"
	case strings.Contains(s, "permission denied"):
		return "媒体目录没有写入权限"
	case strings.Contains(s, "moov atom") || strings.Contains(s, "invalid data") ||
		strings.Contains(s, "could not find codec") || strings.Contains(s, "end of file"):
		return "下载到的文件不是有效视频"
	case strings.TrimSpace(stderr) == "":
		return "FFmpeg 执行失败且无输出"
	default:
		return "FFmpeg：" + clipText(strings.TrimSpace(stderr), 100)
	}
}

// imageFieldStyle 描述「这个模型怎么接受图片」。
//
// 2026-11-14 实测（逐一提交同一张角色设定表，看生成视频的首帧是不是它）：
//
//	模型             first_frame_url   image     content[]+role:first_frame
//	minimax-h3            ✗ 忽略        ✓ 生效            ✓ 生效（且可与 prompt 共存）
//	cdance2.0-fast        ✗ 忽略        ✗ 忽略            ✓ 生效（必须单独用，不能再带 prompt）
//	cdance2.5-*           ✗ 忽略        ✗ 忽略            ✓ 生效
//
// 也就是说：用户投诉的「首帧明明对上了，视频里却换了个人 / 变成另一个人」，
// 根因不在提示词，而是首帧图从来没进过模型 —— 老代码统一发 first_frame_url，
// 网关两个模型都当未知字段丢掉，模型只能按文字从头编一张脸。
//
// 更致命的组合规则：**扁平图片字段与 content 数组不能同时出现**，
// 混着发网关会直接 400/任务 failed（实测 image+content 两种组合都 failed）。
// 所以这里只选一条路走，不图省事两头发。
//
// 【r62 补充·决定性实测】minimax-h3 只认 `image`（=首帧，单张），
// **完全不认 `reference_images`（多张参考图）**：
//   - 连续两次真实生成同一分段（黑玉双珠分段10，5 张参考图、编号全对）：
//     第一次带「肥头大耳」文字 → 总管是胖子；第二次把外貌词剔干净 → 总管变瘦子。
//     丑的长相跟着文字变，证明图根本没参与画面。
//   - 换成 cdance2.5-0807（同样 5 张图、同一份提示词）→ 三个角色、
//     鞭子、土豆筐**全部与参考图一致**，脸也完全对得上。
//   - MiniMax 官方的参考图字段是 `subject_reference`，且仅 S2V-01 支持；
//     原版项目也正是因为这个直接停用了 minimax-h3（`seedance-provider.mjs:13`）。
//
// 结论：minimax-h3 只能用来「单图定首帧」，不能用来做多角色一致性。
type imageFieldStyle int

const (
	// imageStyleFlat minimax-h3：prompt + image [+ reference_images]
	imageStyleFlat imageFieldStyle = iota
	// imageStyleContent cdance 系：content 数组（text + image_url/role），不带顶层 prompt
	imageStyleContent
)

func imageStyleFor(model string) imageFieldStyle {
	if strings.HasPrefix(model, "minimax") {
		return imageStyleFlat
	}
	return imageStyleContent
}

// supportsMultiRefImage 已合并进 videoModelSupportsMultiImage（prompt.go），
// 保留此别名只为兼容老引用，避免两处判定再次分叉。
func supportsMultiRefImage(model string) bool {
	return videoModelSupportsMultiImage(model)
}

// refUnsupportedModelMsg 给用户的提示：说清「为什么不能生成」+「怎么改」。
//
// 不能让用户自己去猜「为什么给了参考图人物还是不像」—— 历史上就是因为
// 静默丢弃，才反复出现「改了提示词、加了编号绑定都没用」的循环排查。
func refUnsupportedModelMsg(model string) string {
	return "当前视频模型（" + videoModelName(model) + "）不支持多张参考图，" +
		"生成的人物会和参考图不一致。请改用 Seedance 2.5 / 2.0 系列模型，" +
		"或先把该镜头生成首帧（首帧模式可以锁住人物）后再生成视频"
}

// bodyImageSlot 指向请求体里某一个「URL 形态的媒体位置」。
// get/set 成对出现，调用方不必关心它是扁平字段、数组元素还是 content[i].image_url。
//
// 名字里的 Image 是历史包袱（最初只收图片），现在也收 audio_url：
// 网关对音频同样要求公网绝对地址。两种语义的差别只体现在 `audio` 上 ——
// **绝对化时音频绝不能走 imageData() 的图片魔数校验**，否则 mp3 必然被判成
// 「参考图须为已保存的 PNG、JPEG 或 WebP 图片」（2026-11-24 真实故障）。
type bodyImageSlot struct {
	name  string
	get   func() string
	set   func(string)
	audio bool // true = 音频槽位（audio_url），不做图片校验
	// video = true 表示这是视频槽位（video_url）。
	//
	// 【2026-11-26 真实故障，和 audio 是同一个病的第二例】
	// 画布节点接了 4 段白模参考视频后，节点直接失败：
	//   「参考图「47f2a26e-….mp4」是 MP4 格式，视频/图片模型只认 PNG、JPEG、WebP」
	// 用户根本没选过任何 mp4 当图 —— 是 metadata.content 里的 video_url 被
	// metadataContentSlots 一起收进了图片槽位，然后 absolutizeBodyImages 拿
	// imageData() 的扩展名白名单（只有 png/jpg/webp）去校验它。
	// 只要「请求体里有视频」，这条链路就必然在提交前自杀，和视频内容无关。
	video bool
}

// bodyImageSlots 找出请求体里所有图片地址位置。
//
// 不写死某一条链路的字段名：yuanjet 按模型走扁平字段（image）或 content 数组。
// 统一在这里收口，避免再次出现「请求体改了、素材处理还指着旧字段」导致
// 图根本没发出去（r59 的病根）。
//
// 顺序固定为 扁标量 → reference_images → content[]，与改写顺序一一对应。
func bodyImageSlots(body map[string]any) []bodyImageSlot {
	var slots []bodyImageSlot
	for _, k := range []string{"image", "first_frame", "last_frame", "first_frame_url", "last_frame_url"} {
		key := k
		if strOf(body[key]) == "" {
			continue
		}
		slots = append(slots, bodyImageSlot{
			name: key,
			get:  func() string { return strOf(body[key]) },
			set:  func(v string) { body[key] = v },
		})
	}
	if arr, ok := body["reference_images"].([]string); ok {
		for i := range arr {
			i := i
			if arr[i] == "" {
				continue
			}
			slots = append(slots, bodyImageSlot{
				name: fmt.Sprintf("reference_images[%d]", i),
				get: func() string {
					a, _ := body["reference_images"].([]string)
					if i < len(a) {
						return a[i]
					}
					return ""
				},
				set: func(v string) {
					a, _ := body["reference_images"].([]string)
					if i >= len(a) {
						return
					}
					a[i] = v
					body["reference_images"] = a
				},
			})
		}
	}
	// HappyWan/Muse 的参考视频也必须换成网关能下载的公网地址；视频不能走
	// imageData 的图片魔数校验，所以单独标记 video。
	if arr, ok := body["reference_videos"].([]string); ok {
		for i := range arr {
			i := i
			if arr[i] == "" {
				continue
			}
			slots = append(slots, bodyImageSlot{
				name: fmt.Sprintf("reference_videos[%d]", i),
				get: func() string {
					a, _ := body["reference_videos"].([]string)
					if i < len(a) {
						return a[i]
					}
					return ""
				},
				set: func(v string) {
					a, _ := body["reference_videos"].([]string)
					if i >= len(a) {
						return
					}
					a[i] = v
					body["reference_videos"] = a
				},
				video: true,
			})
		}
	}
	content, _ := body["content"].([]map[string]any)
	slots = append(slots, videoContentSlots(content, "content")...)
	// Sand.ai 原生契约：素材在 parts[]，type 决定嵌套字段（image/video/audio.url）。
	if parts, ok := body["parts"].([]map[string]any); ok {
		for i := range parts {
			i := i
			kind := strOf(parts[i]["type"])
			field := ""
			switch kind {
			case "reference_image":
				field = "image"
			case "reference_video":
				field = "video"
			case "reference_audio":
				field = "audio"
			}
			if field == "" {
				continue
			}
			container, _ := parts[i][field].(map[string]any)
			if container == nil || strOf(container["url"]) == "" {
				continue
			}
			slot := bodyImageSlot{
				name: fmt.Sprintf("parts[%d].%s.url", i, field),
				get: func() string {
					list, _ := body["parts"].([]map[string]any)
					if i >= len(list) {
						return ""
					}
					item, _ := list[i][field].(map[string]any)
					return strOf(item["url"])
				},
				set: func(v string) {
					list, _ := body["parts"].([]map[string]any)
					if i >= len(list) {
						return
					}
					item, _ := list[i][field].(map[string]any)
					if item != nil {
						item["url"] = v
					}
				},
				video: field == "video",
				audio: field == "audio",
			}
			slots = append(slots, slot)
		}
	}
	// HappyWan 官方 DashScope 契约：素材在 input.media[]，每个元素带 type/url。
	// 图片要转公网地址，视频/音频只换地址、不做图片校验。
	if input, ok := body["input"].(map[string]any); ok {
		if media, ok := input["media"].([]map[string]any); ok {
			for i := range media {
				i := i
				if strOf(media[i]["url"]) == "" {
					continue
				}
				kind := strOf(media[i]["type"])
				slot := bodyImageSlot{
					name: fmt.Sprintf("input.media[%d].url", i),
					get: func() string {
						items, _ := body["input"].(map[string]any)
						list, _ := items["media"].([]map[string]any)
						if i < len(list) {
							return strOf(list[i]["url"])
						}
						return ""
					},
					set: func(v string) {
						items, _ := body["input"].(map[string]any)
						list, _ := items["media"].([]map[string]any)
						if i < len(list) {
							list[i]["url"] = v
							items["media"] = list
						}
					},
				}
				switch kind {
				case "reference_video", "reference_audio":
					slot.video = kind == "reference_video"
					slot.audio = kind == "reference_audio"
				}
				slots = append(slots, slot)
			}
		}
	}
	// metadata.content：方舟原生模型走网关时的素材位置。
	//
	// 必须单独认这一处，否则 absolutizeBodyImages 看不到这些图，
	// 库里存的 /media/xxx.jpg 相对路径会被原样发给网关 —— 网关在服务端
	// 下载不到相对路径，报「resource not found」，而本地预览一切正常。
	metadata, _ := body["metadata"].(map[string]any)
	content, _ = metadata["content"].([]map[string]any)
	return append(slots, videoContentSlots(content, "metadata.content")...)
}

func videoContentSlots(items []map[string]any, path string) []bodyImageSlot {
	var slots []bodyImageSlot
	for i, item := range items {
		kind := strOf(item["type"])
		if kind != "image_url" && kind != "video_url" && kind != "audio_url" {
			continue
		}
		payload, _ := item[kind].(map[string]any)
		if strOf(payload["url"]) == "" {
			continue
		}
		slots = append(slots, bodyImageSlot{
			name:  fmt.Sprintf("%s[%d].%s.url", path, i, kind),
			audio: kind == "audio_url",
			video: kind == "video_url",
			get:   func() string { return strOf(payload["url"]) },
			set:   func(v string) { payload["url"] = v },
		})
	}
	return slots
}

func bodyAudioSlots(body map[string]any) []bodyImageSlot {
	var slots []bodyImageSlot
	addScalar := func(container map[string]any, field, name string) {
		if strOf(container[field]) == "" {
			return
		}
		slots = append(slots, bodyImageSlot{
			name:  name,
			get:   func() string { return strOf(container[field]) },
			set:   func(value string) { container[field] = value },
			audio: true,
		})
	}
	addArray := func(container map[string]any, field string) {
		values, ok := container[field].([]string)
		if !ok {
			return
		}
		for i := range values {
			i := i
			slots = append(slots, bodyImageSlot{
				name:  fmt.Sprintf("%s[%d]", field, i),
				get:   func() string { return stringAt(container[field], i) },
				set:   func(value string) { setStringAt(container, field, i, value) },
				audio: true,
			})
		}
	}
	addScalar(body, "audio_url", "audio_url")
	addScalar(body, "audio", "audio")
	addArray(body, "audio_urls")
	addArray(body, "audios")
	addArray(body, "reference_audios")
	if input, ok := body["input"].(map[string]any); ok {
		addScalar(input, "audio_url", "input.audio_url")
	}
	for _, slot := range bodyImageSlots(body) {
		if slot.audio {
			slots = append(slots, slot)
		}
	}
	return slots
}

func stringAt(value any, index int) string {
	values, _ := value.([]string)
	if index >= len(values) {
		return ""
	}
	return values[index]
}

func setStringAt(container map[string]any, field string, index int, value string) {
	values, _ := container[field].([]string)
	if index < len(values) {
		values[index] = value
		container[field] = values
	}
}

func prepareVideoAudio(ctx context.Context, body map[string]any, mediaDir string, allowInline bool) error {
	inlineBudget := 63_000_000
	if _, ark := body["content"]; allowInline && ark {
		for _, slot := range bodyImageSlots(body) {
			if !slot.audio && isDataURL(slot.get()) {
				inlineBudget -= len(slot.get())
			}
		}
	}
	resolved := make(map[string]string)
	for _, slot := range bodyAudioSlots(body) {
		url := slot.get()
		if strings.HasPrefix(url, "/media/") {
			key := strings.SplitN(url, "?", 2)[0]
			url = resolved[key]
			if url == "" {
				if _, err := MediaPath(key, mediaDir); err != nil {
					return err
				}
				url = storage.RemoteURL(key)
				if url == "" {
					if !allowInline {
						return apperr.Conflict("当前视频通道需要可直接下载的公网参考音频地址")
					}
					var err error
					url, err = inlineVideoAudio(ctx, key, mediaDir)
					if err != nil {
						return fmt.Errorf("参考音频 %s：%w", slot.name, err)
					}
				}
				resolved[key] = url
			}
			slot.set(url)
		}
		if isDataURL(url) {
			if !allowInline {
				return apperr.Conflict("当前视频通道需要可直接下载的公网参考音频地址")
			}
			inlineBudget -= len(url)
			if inlineBudget < 0 {
				return apperr.Conflict("内联参考素材超过服务商请求大小限制，请使用公网素材地址")
			}
		}
	}
	return nil
}

func inlineVideoAudio(ctx context.Context, key, mediaDir string) (string, error) {
	mime := storage.MimeByExt(filepath.Ext(key))
	if mime != "audio/wav" && mime != "audio/mpeg" {
		return "", apperr.Conflict("参考音频须为 WAV 或 MP3")
	}
	path, err := storage.LocalizeFile(ctx, mediaDir, key)
	if err != nil {
		return "", apperr.Conflict("参考音频无法读取，请重新上传")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", apperr.Conflict("参考音频无法读取，请重新上传")
	}
	defer f.Close()
	const limit = 15_000_000
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return "", apperr.Conflict("参考音频须可读取且每段不超过 15 MB")
	}
	if ext, err := DetectMedia(data, "audio"); err != nil || storage.MimeByExt("."+ext) != mime {
		return "", apperr.Conflict("参考音频文件内容与 WAV 或 MP3 格式不符")
	}
	return "data:" + mime + ";base64," + base64Encode(data), nil
}

// absolutizeBodyImages 把请求体里的图片地址统一成「网关能直接下载的公网地址」。
//
// 【2026-11-19 定稿：yuanjet 网关不接受 data URL，视频链路必须发公网地址】
//
// 线上实测（同一张图、同一组参数，只换 image_url.url 的形态）：
//
//	data:image/jpeg;base64,…(336 KB) → HTTP 400
//	  {"error":{"message":"upload content[0].image_url url: 文件服务器暂时不可用，请联系管理员处理"}}
//	https://<bucket>.cos.ap-guangzhou.myqcloud.com/media/xxx.jpg → HTTP 200，task 直接排队
//
// 也就是网关拿到 data URL 后会「把它上传到自己的文件服务器」，这一步必失败；
// 而拿到公网 http 地址时它自己就能取图。所有视频模型（cdance 系 / minimax）
// 都走这台网关，所以首帧、尾帧、参考图一律改发绝对地址。
//
// 返回 inlined>0 表示没有对象存储可用、退回了内联（本地部署才会走到）。
func absolutizeBodyImages(ctx context.Context, body map[string]any, mediaDir, ffmpegPath, model string) (inlined int, err error) {
	normalized := map[string]string{}
	for _, slot := range bodyImageSlots(body) {
		u := slot.get()
		if u == "" || isDataURL(u) {
			continue
		}
		key := storage.Canonical(u)
		if !strings.HasPrefix(key, "/media/") {
			// 外链素材原样发（网关能不能取到是它的事，我们无法转存）
			continue
		}
		if slot.audio {
			// Audio is handled by the selected adapter after image preparation.
			continue
		}
		// 视频槽位同理，只换地址、绝不做图片校验。
		//
		// 【2026-11-26 真实故障】画布节点接了 4 段白模视频，提交前就被自己拒掉：
		//   「参考图「47f2a26e-….mp4」是 MP4 格式，视频/图片模型只认 PNG/JPEG/WebP」
		// 用户会以为是自己误把视频选成了图，实际是这段校验把 video_url 当成了图。
		// 视频只能发公网地址（网关要在服务端下载）：没有对象存储时留相对路径，
		// 让它明确报「取不到素材」，也不要转成 base64（几十 MB 必然超限）。
		if slot.video {
			if abs := storage.RemoteURL(key); abs != "" {
				slot.set(abs)
			}
			continue
		}
		safe, ok := normalized[key]
		if !ok {
			var normalizeErr error
			safe, _, normalizeErr = NormalizeVideoImage(ctx, key, mediaDir, ffmpegPath, model)
			if normalizeErr != nil {
				return 0, normalizeErr
			}
			normalized[key] = safe
		}
		key = safe
		// 先用内联那条路的同一套校验把图读一遍：本地缺失自动回源、魔数验真身。
		// 宁可这里报「参考图 xxx 不是有效图片」，也不要让网关回一句
		// 「文件服务器暂时不可用」—— 那句话完全指不出是哪张图、什么毛病。
		inline, err := imageData(key, mediaDir)
		if err != nil {
			return 0, err
		}
		abs := storage.RemoteURL(key)
		if abs == "" {
			slot.set(inline)
			inlined++
			continue
		}
		slot.set(abs)
		log.Printf("[video] 图片改发公网地址 %s -> %s", slot.name, abs)
	}
	return inlined, nil
}

// isDataURL 已经是内联过的跳过，避免二次读取。
func isDataURL(s string) bool { return strings.HasPrefix(s, "data:") }

// yuanjetVideoRequest 把 Seedance 原生请求体转换为 Yuanjet /videos 契约，模型名保持不变。
func yuanjetVideoRequest(native map[string]any) (map[string]any, error) {
	return yuanjetVideoRequestWithConfig(native, nil)
}

func yuanjetVideoRequestWithConfig(native map[string]any, cfg *Config) (map[string]any, error) {
	logical := strOf(native["model"])
	if logical == "" {
		return nil, apperr.WithStatus(409, "视频模型未指定")
	}
	// Sand.ai 原生 parts[] 已经是对外契约；走 Yuanjet /videos 兼容层时
	// 不要再拆成 content[]/reference_images 的旧形状。
	if _, ok := native["parts"]; ok {
		return native, nil
	}
	content, _ := native["content"].([]map[string]any)
	var texts []string
	for _, c := range content {
		if strOf(c["type"]) == "text" {
			texts = append(texts, strOf(c["text"]))
		}
	}
	prompt := strings.Join(texts, "\n")

	// 方舟原生 Seedance（doubao-seedance-*）：**必须改写成网关契约**，不能原样透传。
	//
	// 原样透传（顶层 content）实测的结果是「任务成功、素材全丢」：
	// 参考图、参考音频都被网关静默跳过，用户看到的是模型按文字自由发挥，
	// 而且日志里一句提示都没有。详见 arkGatewayBody 的注释。
	//
	// 也不能走下面那套「拆成 firstFrame / refImages 再拼回去」的扁平化——
	// 那是 minimax / cdance 的字段形状，不认识 audio_url。
	if isArkSeedance(logical) {
		return arkGatewayBody(native, content), nil
	}
	// HappyWan 不允许走 Yuanjet 扁平契约。即使 GenerateVideo 的调度被旧配置
	// 带到这里，也直接拒绝，避免发出 reference_images / seconds / aspect_ratio。
	if happywanRe.MatchString(logical) {
		return nil, apperr.WithStatus(409, "HappyWan 必须使用官方 DashScope 接口，不支持 Yuanjet 扁平格式")
	}
	// Muse 走 New API 的标准扁平视频字段，不是 cdance 的 content[] 契约。
	if museVideoRe.MatchString(logical) {
		return museVideoGatewayBody(native, content, prompt)
	}
	if logical == "minimax-h3" {
		return map[string]any{
			"model":          logical,
			"content":        content,
			"duration":       int(floatOf(native["duration"])),
			"resolution":     videoGatewayResolution(logical, native["resolution"]),
			"ratio":          native["ratio"],
			"generate_audio": native["generate_audio"],
			"watermark":      native["watermark"],
		}, nil
	}

	var firstFrame, lastFrame string
	var refImages, videoURLs, audioURLs []string
	for _, c := range content {
		switch strOf(c["type"]) {
		case "image_url":
			iu, _ := c["image_url"].(map[string]any)
			u := strOf(iu["url"])
			switch strOf(c["role"]) {
			case "first_frame":
				firstFrame = u
			case "last_frame":
				lastFrame = u
			default:
				refImages = append(refImages, u)
			}
		case "video_url":
			vu, _ := c["video_url"].(map[string]any)
			videoURLs = append(videoURLs, strOf(vu["url"]))
		case "audio_url":
			au, _ := c["audio_url"].(map[string]any)
			audioURLs = append(audioURLs, strOf(au["url"]))
		}
	}

	// 参考视频必须作为 video_url 素材随请求发送。
	//
	// 【为什么走 arkGatewayBody 而不是下面 cdance 的顶层 content】
	// 2026-12-01 线上链路是 Yuanjet 的 /v1/videos（New API 的 openai_video
	// 协议）。它的 doubao 任务插件只从 metadata.content 读取图片/视频/音频，
	// 顶层 content 会被静默丢弃；把 video_url 留在顶层，用户看到的就是
	// 「任务成功、但参考视频根本没参与生成」。
	//
	// 同时 arkGatewayBody 会把 prompt / duration 放到顶层、resolution /
	// ratio 放进 metadata —— 这套位置关系是 2026-11-23 实测过的（见该函数
	// 注释）。absolutizeBodyImages 也已经能处理 metadata.content 里的
	// video_url，会把 /media/… 换成对象存储公网地址。
	//
	// 2026-12-01 之前这里直接返回「参考视频传输尚未配置」，导致画布接了
	// 参考视频的视频节点永远提交不出去。
	if len(videoURLs) > 0 {
		return arkGatewayBody(native, content), nil
	}

	body := map[string]any{
		"model":    logical,
		"duration": int(floatOf(native["duration"])),
	}

	switch imageStyleFor(logical) {
	case imageStyleFlat:
		// minimax：prompt 必填，图片走扁平字段。
		body["prompt"] = prompt
		if firstFrame != "" {
			body["image"] = firstFrame
		}
		if lastFrame != "" {
			body["last_frame_url"] = lastFrame
		}
		if len(refImages) > 0 {
			body["reference_images"] = refImages
		}
	default:
		// cdance：必须在 content 数组里给图，顶层 prompt 不参与。
		// 纯文字模式（没有任何图）仍要发 prompt，否则网关报 prompt or input is required。
		if firstFrame == "" && lastFrame == "" && len(refImages) == 0 {
			body["prompt"] = prompt
			break
		}
		arr := []map[string]any{}
		if prompt != "" {
			arr = append(arr, map[string]any{"type": "text", "text": prompt})
		}
		if firstFrame != "" {
			arr = append(arr, map[string]any{
				"type": "image_url", "image_url": map[string]any{"url": firstFrame}, "role": "first_frame"})
		}
		if lastFrame != "" {
			arr = append(arr, map[string]any{
				"type": "image_url", "image_url": map[string]any{"url": lastFrame}, "role": "last_frame"})
		}
		for _, u := range refImages {
			arr = append(arr, map[string]any{
				"type": "image_url", "image_url": map[string]any{"url": u}, "role": "reference_image"})
		}
		body["content"] = arr
	}

	if len(audioURLs) > 0 {
		body["audio_urls"] = audioURLs
	}
	body["resolution"] = videoGatewayResolution(logical, native["resolution"])
	body["ratio"] = native["ratio"]
	body["generate_audio"] = native["generate_audio"]
	body["watermark"] = native["watermark"]
	body["return_last_frame"] = true
	return body, nil
}

type gatewayMediaParts struct {
	firstFrame string
	lastFrame  string
	images     []string
	videos     []string
	audios     []string
}

func parseGatewayContentMedia(content []map[string]any) gatewayMediaParts {
	var media gatewayMediaParts
	for _, item := range content {
		switch strOf(item["type"]) {
		case "image_url":
			payload, _ := item["image_url"].(map[string]any)
			url := strOf(payload["url"])
			if url == "" {
				continue
			}
			switch strOf(item["role"]) {
			case "first_frame":
				media.firstFrame = url
			case "last_frame":
				media.lastFrame = url
			default:
				media.images = append(media.images, url)
			}
		case "video_url":
			payload, _ := item["video_url"].(map[string]any)
			if url := strOf(payload["url"]); url != "" {
				media.videos = append(media.videos, url)
			}
		case "audio_url":
			payload, _ := item["audio_url"].(map[string]any)
			if url := strOf(payload["url"]); url != "" {
				media.audios = append(media.audios, url)
			}
		}
	}
	return media
}

// happyWanDashScopeBody 组装 HappyWan 官方 DashScope 契约：
//
//	{ model, input: { prompt, media: [{type,url}] }, parameters: {
//	    reference_task_type, resolution, ratio, duration, audio, return_last_frame } }
//
// 与 Yuanjet 的扁平字段（seconds / reference_images）不同，这里必须用
// input.media[]；任务提交/轮询仍走 generateDashscope。
func happyWanDashScopeBody(project, shot map[string]any, cfg *Config, duration int, mode, model, resolution string, audio bool, placement scenePlacementMode) (map[string]any, error) {
	capability := cfg.VideoModelCapability(model)
	if err := cfg.ValidateVideoDuration(model, duration); err != nil {
		return nil, err
	}
	framesMode := videoUsesFirstFrame(mode, shot)
	refs, err := referenceAssets(project, shot, placement)
	if err != nil {
		return nil, err
	}
	promptRefs := refs
	if framesMode || mode == "text" {
		promptRefs = nil
	}
	prompt, _ := videoShotPrompt(project, shot, promptRefs, placement)

	media := []map[string]any{}
	videoURLs := []string{}
	audioURLs := []string{}

	if framesMode {
		if !capability.AllowsReference("first_frame") {
			return nil, apperr.WithStatus(409, "当前 HappyWan 模型配置不允许首帧")
		}
		firstFrame := strOf(shot["image"])
		if firstFrame == "" {
			return nil, apperr.WithStatus(409, "请先生成或上传镜头首帧")
		}
		media = append(media, map[string]any{"type": "first_frame", "url": firstFrame})
		if lastFrame := strOf(shot["lastFrame"]); lastFrame != "" {
			if !capability.AllowsReference("last_frame") {
				return nil, apperr.WithStatus(409, "当前 HappyWan 模型配置不允许尾帧")
			}
			media = append(media, map[string]any{"type": "last_frame", "url": lastFrame})
		}
	} else if mode != "text" {
		if len(refs) > 0 {
			if !capability.AllowsReference("image") {
				return nil, apperr.WithStatus(409, "当前 HappyWan 模型配置不允许参考图")
			}
			if capability.MaxImages > 0 && len(refs) > capability.MaxImages {
				return nil, apperr.WithStatus(409, "HappyWan 参考图超过后台配置上限")
			}
			for _, asset := range refs {
				if image := strOf(asset["image"]); image != "" {
					media = append(media, map[string]any{"type": "reference_image", "url": image})
				}
			}
		}
		videoURLs = referenceVideoURLs(shot)
		if len(videoURLs) > 0 {
			if !capability.AllowsReference("video") {
				return nil, apperr.WithStatus(409, "当前 HappyWan 模型配置不允许参考视频")
			}
			if !cfg.VideoReferenceEnabled && !boolOf(shot["canvasNode"]) {
				return nil, apperr.WithStatus(409, "参考视频生成尚未开放")
			}
			if capability.MaxVideos > 0 && len(videoURLs) > capability.MaxVideos {
				return nil, apperr.WithStatus(409, "HappyWan 参考视频超过后台配置上限")
			}
			for _, url := range videoURLs {
				media = append(media, map[string]any{"type": "reference_video", "url": url})
			}
			videoLabels := make([]string, len(videoURLs))
			for i := range videoURLs {
				videoLabels[i] = "视频" + itoaStr(i+1)
			}
			prompt = appendPromptLine(prompt, strings.Join(videoLabels, "、")+"用于参考人物动作、节奏与镜头运动。")
		}
		assetAudios := assetReferenceAudios(project, shot)
		for _, item := range assetAudios {
			audioURLs = append(audioURLs, item.URL)
		}
		if narrationURL, narrationText, ok := shotNarration(shot); ok {
			audioURLs = append(audioURLs, narrationURL)
			if narrationText != "" {
				prompt = appendPromptLine(prompt, narrationPromptLine("音频"+itoaStr(len(audioURLs)), narrationText))
			}
		}
		audioURLs = append(audioURLs, referenceAudioURLs(shot)...)
		if len(audioURLs) > 0 {
			if !capability.AllowsReference("audio") {
				return nil, apperr.WithStatus(409, "当前 HappyWan 模型配置不允许参考音频")
			}
			if capability.MaxAudios > 0 && len(audioURLs) > capability.MaxAudios {
				return nil, apperr.WithStatus(409, "HappyWan 参考音频超过后台配置上限")
			}
			for _, url := range audioURLs {
				media = append(media, map[string]any{"type": "reference_audio", "url": url})
			}
			prompt = applyAudioReferencePrompt(prompt, shot, assetAudios, "@音频")
		}
	}

	if (mode == "reference" || mode == "video-reference") && len(media) == 0 {
		return nil, apperr.WithStatus(409, "参考生视频请至少选择一个参考图、参考视频或参考音频")
	}
	if len([]rune(prompt)) > 25000 {
		return nil, apperr.Conflict("HappyWan 提示词不能超过 25000 个字符")
	}

	taskType := "auto"
	if mode == "reference" || mode == "video-reference" || (len(media) > 0 && !framesMode) {
		taskType = "reference"
	}
	ratio := videoOutputRatio(project, shot, model)
	if framesMode {
		// Reference generation can keep the selected ratio; frame generation follows its input.
		ratio = "adaptive"
	}
	parameters := map[string]any{
		"reference_task_type": taskType,
		"resolution":          strings.ToUpper(resolution),
		"ratio":               ratio,
		"duration":            duration,
		"audio":               audio,
		"return_last_frame":   true,
		"watermark":           cfg.VisibleWatermark,
	}
	input := map[string]any{"prompt": prompt}
	if len(media) > 0 {
		input["media"] = media
	}
	return map[string]any{"model": model, "input": input, "parameters": parameters}, nil
}

// sandMuseRequest 组装 Sand.ai 原生 /v2/generations 契约：
//
//	{ model, parts: [{type:"text",text}, {type:"reference_image",image:{url}}, ...],
//	  duration, aspectRatio, resolution, generateAudio }
//
// parts[] 没有首尾帧角色；使用这个旧格式的任务按顺序发送参考图。
func sandMuseRequest(project, shot map[string]any, cfg *Config, duration int, mode, model string, audio bool, placement scenePlacementMode, route sandVideoRoute) (map[string]any, error) {
	capability := cfg.VideoModelCapability(model)
	// Sand.ai 允许 duration=-1 由模型自选；其余正整数仍按能力区间校验。
	if duration != -1 {
		if err := cfg.ValidateVideoDuration(model, duration); err != nil {
			return nil, err
		}
	}
	framesMode := videoUsesFirstFrame(mode, shot)
	refs, err := referenceAssets(project, shot, placement)
	if err != nil {
		return nil, err
	}
	promptRefs := refs
	if framesMode || mode == "text" {
		promptRefs = nil
	}
	prompt, _ := videoShotPrompt(project, shot, promptRefs, placement)
	canvas := boolOf(shot["canvasNode"])
	useAudioNotes := cfg.VideoAPIStyle == "sand" && route.audioPrompt != sandAudioGenericSummary

	parts := []map[string]any{{"type": "text", "text": prompt}}
	imageURLs := []string{}
	videoURLs := []string{}
	var audioRefs []arkRefAudio
	var assetAudios []arkRefAudio

	if framesMode {
		// Keep the old native request body for tasks already submitted this way.
		frameCapability := DefaultVideoCapability(model).Overlay(cfg.VideoCapabilities[model])
		imageURLs, err = sandFrameImages(shot, frameCapability)
		if err != nil {
			return nil, err
		}
	} else if mode != "text" {
		for _, asset := range refs {
			if image := strOf(asset["image"]); image != "" {
				imageURLs = append(imageURLs, image)
			}
		}
		videoURLs = referenceVideoURLs(shot)
		if len(videoURLs) > 0 {
			if !capability.AllowsReference("video") {
				return nil, apperr.WithStatus(409, "当前 Muse 模型配置不允许参考视频")
			}
			if !cfg.VideoReferenceEnabled && !boolOf(shot["canvasNode"]) {
				return nil, apperr.WithStatus(409, "参考视频生成尚未开放")
			}
		}
		assetAudios = assetReferenceAudios(project, shot)
		audioRefs = sandReferenceAudios(shot, assetAudios)
	}
	if (mode == "reference" || mode == "video-reference") && len(imageURLs)+len(videoURLs)+len(audioRefs) == 0 {
		return nil, apperr.Conflict("参考素材模式至少需要一张图片、一段视频或一段音频")
	}

	if len(imageURLs) > 0 {
		if !capability.AllowsReference("image") {
			return nil, apperr.WithStatus(409, "当前 Muse 模型配置不允许参考图")
		}
		if capability.MaxImages > 0 && len(imageURLs) > capability.MaxImages {
			return nil, apperr.WithStatus(409, "Muse 参考图超过后台配置上限")
		}
		for _, url := range imageURLs {
			parts = append(parts, map[string]any{"type": "reference_image", "image": map[string]any{"url": url}})
		}
	}
	if len(videoURLs) > 0 {
		if capability.MaxVideos > 0 && len(videoURLs) > capability.MaxVideos {
			return nil, apperr.WithStatus(409, "Muse 参考视频超过后台配置上限")
		}
		for _, url := range videoURLs {
			parts = append(parts, map[string]any{"type": "reference_video", "video": map[string]any{"url": url}})
		}
	}
	if len(audioRefs) > 0 {
		if !capability.AllowsReference("audio") {
			return nil, apperr.WithStatus(409, model+" 不支持参考音频。请在后台「模型与密钥 → 视频 → 模型能力」中为该模型开启「参考音频」。")
		}
		if capability.MaxAudios > 0 && len(audioRefs) > capability.MaxAudios {
			return nil, apperr.WithStatus(409, model+" 的参考音频超过后台配置上限")
		}
		for _, ref := range audioRefs {
			parts = append(parts, map[string]any{"type": "reference_audio", "audio": map[string]any{"url": ref.URL}})
		}
	}
	prompt = appendSandVideoReferences(prompt, len(videoURLs))
	switch {
	case !canvas && useAudioNotes:
		prompt = sandStoryboardAudioPrompt(prompt, promptRefs, audioRefs, route.audioPrompt)
	case canvas:
		if useAudioNotes && len(audioRefs) > 0 {
			prompt = sandCanvasAudioPrompt(prompt, shot, assetAudios, route.audioPrompt)
		} else {
			prompt = applyAudioReferencePrompt(prompt, shot, assetAudios, "音频")
		}
		if first := slices.IndexFunc(audioRefs, func(ref arkRefAudio) bool { return ref.Kind == "unbound" }); first >= 0 {
			prompt = appendSandLegacyAudioReferences(prompt, first+1, len(audioRefs)-first)
		}
	default:
		prompt = appendSandLegacyAudioReferences(prompt, 1, len(audioRefs))
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, apperr.WithStatus(409, "Muse 需要至少一句非空的镜头描述")
	}
	parts[0]["text"] = prompt
	if len(parts) > 21 {
		return nil, apperr.WithStatus(409, "Muse 单次请求最多 21 项素材（含文本）")
	}
	if len([]rune(prompt)) > 15000 {
		return nil, apperr.WithStatus(409, "Muse 提示词超过 15000 个字符")
	}

	ratio := videoOutputRatio(project, shot, model)
	if framesMode {
		ratio = "adaptive"
	}
	if !validSandRatio(ratio) {
		ratio = "16:9"
	}
	upstreamModel := model
	if cfg.VideoAPIStyle == "sand" {
		// Sand.ai 官方模型名是 magi-2；后台仍用 muse-video-cdn 作为逻辑名。
		switch model {
		case "muse-video", "muse-video-cdn":
			upstreamModel = "magi-2"
		}
	}
	body := map[string]any{
		"model":         upstreamModel,
		"parts":         parts,
		"duration":      duration,
		"aspectRatio":   ratio,
		"resolution":    "1080p",
		"generateAudio": audio,
	}
	if route.resumeWithoutEnhancement && useAudioNotes && len(audioRefs) > 0 {
		// Keep the saved request fingerprint for tasks submitted before the default was restored.
		body["enhancePrompt"] = false
	}
	if origin := officialSandOrigin(cfg.VideoBase); cfg.VisibleWatermark && origin != nil && strings.EqualFold(origin.Hostname(), "api.sandai.cn") {
		body["watermark"] = true // Documented by Sand's China endpoint.
	}
	return body, nil
}

func validSandRatio(value string) bool {
	switch value {
	case "21:9", "16:9", "4:3", "1:1", "3:4", "9:16", "adaptive":
		return true
	}
	return false
}

// museVideoGatewayBody uses Muse's flat OpenAI video fields. Muse has no
// first_frame/last_frame fields; frames are passed as ordered reference images.
func museVideoGatewayBody(native map[string]any, content []map[string]any, prompt string) (map[string]any, error) {
	media := parseGatewayContentMedia(content)
	if len(media.videos) > 0 || len(media.audios) > 0 {
		return nil, apperr.WithStatus(409, "Muse Video 不支持参考视频或参考音频")
	}
	images := append([]string{}, media.images...)
	if media.firstFrame != "" {
		images = append([]string{media.firstFrame}, images...)
	}
	if media.lastFrame != "" {
		images = append(images, media.lastFrame)
	}
	if len(images) > 10 {
		return nil, apperr.WithStatus(409, "Muse Video 每次最多支持 10 张参考图")
	}
	body := map[string]any{
		"model":   strOf(native["model"]),
		"prompt":  prompt,
		"seconds": int(floatOf(native["duration"])),
		"ratio":   museVideoRatio(strOf(native["ratio"])),
	}
	if resolution := strings.ToLower(strOf(native["resolution"])); resolution != "" {
		body["resolution"] = resolution
	}
	if len(images) > 0 {
		body["reference_images"] = images
	}
	return body, nil
}

func museVideoRatio(value string) string {
	if strings.TrimSpace(value) == "9:16" {
		return "9:16"
	}
	return "16:9"
}

// videoGatewayResolution 网关对分辨率的书写要求不一致：yuanjet 的 minimax-h3
// 只认大写的 768P / 2K，传小写会被 400 拒绝（resolution must be 768P or 2K），
// 而 cdance 系列只认小写。这里按模型统一收口，避免调用方到处判断。
func videoGatewayResolution(model string, value any) any {
	res := strOf(value)
	if model == "minimax-h3" {
		return strings.ToUpper(res)
	}
	return value
}

// generateYuanjet 走 api.yuanjet.com 网关（OpenAI 标准 /videos 契约）：
// 内联参考图 → POST /videos 提交 → GET /videos/{id} 轮询 → /videos/{id}/content 下载 → 抽尾帧。
// 提交/轮询路径是 /videos，响应无 data 包装、无 code 字段，模型名保持逻辑名不变。
func generateYuanjet(ctx context.Context, httpc *http.Client, cfg *Config, ffmpegPath, mediaDir string, native map[string]any, logicalModel, id string, vo VideoOptions) (map[string]any, error) {
	body, err := yuanjetVideoRequestWithConfig(native, cfg)
	if err != nil {
		return nil, err
	}
	// 指纹只用「配置 + 请求体」，不含内联后的 data URL（base64 每次一样但太大）。
	base := strings.TrimRight(cfg.VideoBase, "/")
	fingerprint, err := GenerationCheckpoint(base, body, vo.Resume,
		"镜头或生成配置已发生变化，不能复用上次的服务商任务；请先核查服务商记录，再决定是否新建任务")
	if err != nil {
		return nil, err
	}

	taskID := RemoteTaskID(vo.Resume)
	// resume 是否命中，决定要不要重新提交。命中时直接进轮询。
	if taskID == "" {
		// 所有图片统一改发公网绝对地址（/media/ → https://<cdn>/media/…）。
		// 必须在「按模型组装好请求体」之后做，所以按结构取图：
		//   minimax → 扁平字段 image / last_frame_url / reference_images
		//   cdance  → content[] 里每个 image_url.url
		// 这里**不能**内联成 data URL：yuanjet 网关对 data URL 必报
		// 「upload content[0].image_url url: 文件服务器暂时不可用」（2026-11-19 实测）。
		if inlined, err := absolutizeBodyImages(ctx, body, mediaDir, ffmpegPath, logicalModel); err != nil {
			return nil, err
		} else if inlined > 0 {
			log.Printf("[video] 未配置对象存储，%d 张图片退回内联 data URL（yuanjet 网关可能拒绝）", inlined)
		}
		if err := prepareVideoAudio(ctx, body, mediaDir, false); err != nil {
			return nil, err
		}

		submitURL := base + "/videos"
		// 把提交目标和模型写进日志：任务报「超时」时能立刻区分是网关没响应、
		// 地址配错，还是请求根本没发出去（RequestRaw 会补充「请求尚未发出」）。
		log.Printf("[video] 提交任务 model=%s endpoint=%s", logicalModel, submitURL)
		resp, err := RequestJSON(ctx, httpc, submitURL, cfg.VideoKey, body, 120*time.Second, 1024*1024)
		if err != nil {
			return nil, videoSubmitError(logicalModel, err)
		}
		// OpenAI 标准契约：顶层直接返回 id，无 data 包装。
		taskID = strOf(resp["id"])
		if taskID == "" {
			taskID = strOf(resp["task_id"])
		}
		if !validTaskID(taskID) {
			if err := generationResponseError(resp, cfg.VideoKey); err != nil {
				return nil, err
			}
			return nil, apperr.WithStatus(502, "视频服务未返回任务编号；为避免重复计费，请先核查服务商记录")
		}
		// 提交成功立刻把快照交给 worker 落库：此后无论下载/抽帧成不成功，
		// 重试都能接上这条任务，而不是重新提交一次（r54 修的正是这里）。
		if vo.OnCreated != nil {
			vo.OnCreated(map[string]any{
				"id": taskID, "fingerprint": fingerprint, "kind": "video",
				"createdAt": time.Now().UTC().Format(time.RFC3339Nano),
			})
		}
		if err := videoSubmissionFailure(resp, taskID, cfg.VideoKey); err != nil {
			return nil, err
		}
	} else {
		log.Printf("[video] 复用已提交的服务商任务 %s（未重新提交）", taskID)
	}

	reportProgress(ctx, 20)
	deadline := time.Now().Add(time.Duration(cfg.VideoTimeout) * time.Millisecond)
	pollURL := strings.TrimRight(cfg.VideoBase, "/") + "/videos/" + url.PathEscape(taskID)
	for {
		if ctx.Err() != nil {
			return nil, apperr.New("任务已取消")
		}
		if time.Now().After(deadline) {
			return nil, videoPollingTimeout()
		}
		time.Sleep(time.Duration(cfg.VideoPollMs) * time.Millisecond)
		result, err := RequestJSON(ctx, httpc, pollURL, cfg.VideoKey, nil, 30*time.Second, 1024*1024)
		if err != nil {
			continue
		}
		rawStatus, _ := videoTaskStatusFrom(result)
		switch normalizeVideoTaskStatus(rawStatus) {
		case "SUCCEEDED":
			reportProgress(ctx, 85)
			bytes, err := downloadYuanjetContent(ctx, httpc, cfg.VideoBase, cfg.VideoKey, taskID, videoDownloadLimit(strOf(native["resolution"])))
			if err != nil {
				return nil, err
			}
			if len(bytes) < 12 || string(bytes[4:8]) != "ftyp" {
				return nil, apperr.WithStatus(502, "生成结果不是有效的 MP4 文件")
			}
			filename := id + ".mp4"
			videoPath := filepath.Join(mediaDir, filename)
			if err := os.WriteFile(videoPath, bytes, 0o600); err != nil {
				return nil, err
			}
			// 索引搬到文件头再挂尾帧/上传：浏览器边下边播才要得到时长与关键帧。
			makeFastStart(ctx, ffmpegPath, videoPath)
			frameName := id + ".jpg"
			framePath := filepath.Join(mediaDir, frameName)
			// 抽尾帧失败不再判死：视频已经付过费，必须先保住它。
			lastFrame := ""
			if f := extractTailFrame(ctx, ffmpegPath, videoPath, framePath); f != "" {
				storage.Upload(ctx, framePath, f, "image/jpeg")
				lastFrame = f
			} else {
				_ = os.Remove(framePath)
			}
			storage.Upload(ctx, videoPath, "/media/"+filename, "video/mp4")
			genAudio := true
			if v, ok := body["generate_audio"].(bool); ok {
				genAudio = v
			}
			return map[string]any{
				"video": "/media/" + filename, "lastFrame": lastFrame,
				"source": "live", "model": logicalModel,
				"remoteTaskId": taskID, "generatedAudio": genAudio,
			}, nil
		case "FAILED", "CANCELED", "EXPIRED":
			return nil, videoTaskFailure(rawStatus, taskID, result, cfg.VideoKey)
		case "RUNNING":
			reportProgress(ctx, 50)
		}
	}
}

// generateSandAI 走 Sand.ai 原生契约：POST /v2/generations 返回 {id}，
// GET /v2/generations/{id} 返回 status / output.videoUrl。
func generateSandAI(ctx context.Context, httpc *http.Client, cfg *Config, ffmpegPath, mediaDir string, body map[string]any, logicalModel, id string, vo VideoOptions) (map[string]any, error) {
	base := strings.TrimRight(cfg.VideoBase, "/")
	if origin := officialSandOrigin(cfg.VideoBase); origin != nil {
		base = origin.String()
	}
	fingerprint, err := GenerationCheckpoint(base, body, vo.Resume,
		"镜头或生成配置已发生变化，不能复用上次的服务商任务；请先核查服务商记录，再决定是否新建任务")
	if err != nil {
		return nil, err
	}

	taskID := RemoteTaskID(vo.Resume)
	if taskID == "" {
		if err := prepareSandMedia(ctx, httpc, cfg, body, mediaDir); err != nil {
			return nil, err
		}
		submitURL := base + "/v2/generations"
		resp, err := RequestJSON(ctx, httpc, submitURL, cfg.VideoKey, body, 60*time.Second, 1024*1024)
		if err != nil {
			return nil, err
		}
		taskID = strOf(resp["id"])
		if taskID == "" {
			if err := generationResponseError(resp, cfg.VideoKey); err != nil {
				return nil, err
			}
			return nil, apperr.WithStatus(502, "Muse 未返回任务 ID；为避免重复计费，请先核查服务商记录")
		}
		if vo.OnCreated != nil {
			vo.OnCreated(map[string]any{
				"id": taskID, "fingerprint": fingerprint, "kind": "video",
				"createdAt": time.Now().UTC().Format(time.RFC3339Nano),
			})
		}
		if err := videoSubmissionFailure(resp, taskID, cfg.VideoKey); err != nil {
			return nil, err
		}
	} else {
		log.Printf("[video] 复用已提交的 Muse 任务 %s（未重新提交）", taskID)
	}

	reportProgress(ctx, 20)
	deadline := time.Now().Add(time.Duration(cfg.VideoTimeout) * time.Millisecond)
	pollURL := base + "/v2/generations/" + url.PathEscape(taskID)
	for {
		if ctx.Err() != nil {
			return nil, apperr.New("任务已取消")
		}
		if time.Now().After(deadline) {
			return nil, videoPollingTimeout()
		}
		time.Sleep(time.Duration(cfg.VideoPollMs) * time.Millisecond)
		statusResp, err := RequestJSON(ctx, httpc, pollURL, cfg.VideoKey, nil, 30*time.Second, 1024*1024)
		if err != nil {
			continue
		}
		rawStatus, _ := videoTaskStatusFrom(statusResp)
		switch normalizeVideoTaskStatus(rawStatus) {
		case "SUCCEEDED":
			reportProgress(ctx, 85)
			output, _ := statusResp["output"].(map[string]any)
			videoURL := strOf(output["videoUrl"])
			if videoURL == "" {
				return nil, apperr.WithStatus(502, "Muse 未返回视频地址，请核查服务商记录")
			}
			bytes, err := DownloadMedia(ctx, httpc, videoURL, append(cfg.VideoHosts, hostOf(videoURL)), 128*1024*1024)
			if err != nil {
				return nil, err
			}
			if len(bytes) < 12 || string(bytes[4:8]) != "ftyp" {
				return nil, apperr.WithStatus(502, "Muse 生成结果不是有效的 MP4 文件")
			}
			filename := id + ".mp4"
			path := filepath.Join(mediaDir, filename)
			if err := os.WriteFile(path, bytes, 0o600); err != nil {
				return nil, err
			}
			makeFastStart(ctx, ffmpegPath, path)
			storage.Upload(ctx, path, "/media/"+filename, "video/mp4")
			return map[string]any{
				"video": "/media/" + filename, "lastFrame": "",
				"source": "live", "model": logicalModel,
				"remoteTaskId": taskID, "generatedAudio": body["generateAudio"] != false,
			}, nil
		case "FAILED", "CANCELED", "EXPIRED":
			return nil, videoTaskFailure(rawStatus, taskID, statusResp, cfg.VideoKey)
		case "RUNNING":
			reportProgress(ctx, 50)
		}
	}
}

// videoTaskObject 从响应里取对象字段；个别中转网关会把 output/data 再序列化成字符串。
func videoTaskObject(response map[string]any, key string) map[string]any {
	if response == nil {
		return nil
	}
	switch value := response[key].(type) {
	case map[string]any:
		return value
	case string:
		var nested map[string]any
		if json.Unmarshal([]byte(value), &nested) == nil {
			return nested
		}
	}
	return nil
}

// videoTaskStatusFrom 统一读取视频任务查询状态。
//
// 官方 DashScope / HappyWan 是 output.task_status；但中转网关可能只回顶层
// status，或者包一层 data。之前只认 output.task_status，网关稍一变形就会把
// 已经提交成功的任务判成「状态无法识别」。
func videoTaskStatusFrom(response map[string]any) (string, map[string]any) {
	if response == nil {
		return "", nil
	}
	sources := make([]map[string]any, 0, 4)
	for _, key := range []string{"output", "data", "result"} {
		if source := videoTaskObject(response, key); source != nil {
			sources = append(sources, source)
		}
	}
	sources = append(sources, response)
	for _, source := range sources {
		for _, key := range []string{"task_status", "taskStatus", "status", "state"} {
			raw := strings.TrimSpace(strOf(source[key]))
			if raw != "" {
				code, _ := codeOf(source)
				switch strings.ToLower(code) {
				case "fail_to_fetch_task", "task_not_found", "invalidtaskid":
					// The gateway reports a lookup failure, not a task result.
					return "", nil
				}
				return strings.ToUpper(raw), source
			}
		}
	}
	return "", nil
}

// normalizeVideoTaskStatus 把各网关的状态别名归并成稳定的几个终态/中间态。
func normalizeVideoTaskStatus(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "SUCCESS", "SUCCESSFUL", "SUCCEEDED", "COMPLETE", "COMPLETED", "FINISH", "FINISHED", "DONE", "OK":
		return "SUCCEEDED"
	case "FAILED", "FAILURE", "FAIL", "ERROR", "ERRORED":
		return "FAILED"
	case "CANCELED", "CANCELLED":
		return "CANCELED"
	case "EXPIRED":
		return "EXPIRED"
	case "UNKNOWN":
		return "UNKNOWN"
	case "PENDING", "QUEUED", "QUEUEING", "SUBMITTED", "NOT_START", "NOTSTARTED", "WAITING", "CREATED":
		return "PENDING"
	case "RUNNING", "IN_PROGRESS", "INPROGRESS", "PROCESSING", "GENERATING", "STARTED", "SUSPENDED":
		return "RUNNING"
	}
	return ""
}

// videoSuccessCode 判断网关是不是把 code 字段当 HTTP 状态/成功标记返回。
func videoSuccessCode(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "0", "200", "ok", "success", "succeeded":
		return true
	}
	return false
}

// videoTaskVideoURL 兼容 output.video_url / output.videoUrl / content.video_url / results[0].url。
func videoTaskVideoURL(statusSource, response map[string]any) string {
	sources := []map[string]any{statusSource, response}
	for _, key := range []string{"output", "data", "result"} {
		if source := videoTaskObject(response, key); source != nil {
			sources = append(sources, source)
		}
	}
	for _, source := range sources {
		if source == nil {
			continue
		}
		for _, key := range []string{"video_url", "videoUrl", "url"} {
			if value := strings.TrimSpace(strOf(source[key])); value != "" {
				return value
			}
		}
		if content := videoTaskObject(source, "content"); content != nil {
			for _, key := range []string{"video_url", "videoUrl", "url"} {
				if value := strings.TrimSpace(strOf(content[key])); value != "" {
					return value
				}
			}
		}
		if results, ok := source["results"].([]any); ok {
			for _, item := range results {
				entry, ok := item.(map[string]any)
				if !ok {
					continue
				}
				for _, key := range []string{"video_url", "videoUrl", "url"} {
					if value := strings.TrimSpace(strOf(entry[key])); value != "" {
						return value
					}
				}
			}
		}
	}
	return ""
}

// videoTaskLastFrameURL 读取尾帧地址。
func videoTaskLastFrameURL(statusSource, response map[string]any) string {
	sources := []map[string]any{statusSource, response}
	for _, key := range []string{"output", "data", "result"} {
		if source := videoTaskObject(response, key); source != nil {
			sources = append(sources, source)
		}
	}
	for _, source := range sources {
		if source == nil {
			continue
		}
		for _, key := range []string{"last_frame_url", "lastFrameUrl", "last_frame"} {
			if value := strings.TrimSpace(strOf(source[key])); value != "" {
				return value
			}
		}
		if content := videoTaskObject(source, "content"); content != nil {
			for _, key := range []string{"last_frame_url", "lastFrameUrl", "last_frame"} {
				if value := strings.TrimSpace(strOf(content[key])); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

// generateDashscope 对齐 generateVideo 的 dashscope 分支（异步提交 + 轮询 + 下载校验）。
func generateDashscope(ctx context.Context, httpc *http.Client, cfg *Config, ffmpegPath, mediaDir string, body map[string]any, logicalModel, id string, vo VideoOptions) (map[string]any, error) {
	base := strings.TrimRight(cfg.VideoBase, "/")
	fingerprint, err := GenerationCheckpoint(base, body, vo.Resume,
		"镜头或生成配置已发生变化，不能复用上次的服务商任务；请先核查服务商记录，再决定是否新建任务")
	if err != nil {
		return nil, err
	}

	taskID := RemoteTaskID(vo.Resume)
	if taskID == "" {
		if inlined, err := absolutizeBodyImages(ctx, body, mediaDir, ffmpegPath, logicalModel); err != nil {
			return nil, err
		} else if inlined > 0 {
			log.Printf("[video] 未配置对象存储，%d 张图片退回内联 data URL", inlined)
		}
		if err := prepareVideoAudio(ctx, body, mediaDir, happywanRe.MatchString(logicalModel)); err != nil {
			return nil, err
		}
		submitURL := base + "/services/aigc/video-generation/video-synthesis"
		resp, err := RequestJSONWithHeader(ctx, httpc, submitURL, cfg.VideoKey, body, 60*time.Second, 1024*1024,
			map[string]string{"X-DashScope-Async": "enable"})
		if err != nil {
			return nil, err
		}
		output, _ := resp["output"].(map[string]any)
		taskID, _ = output["task_id"].(string)
		if taskID == "" {
			if err := generationResponseError(resp, cfg.VideoKey); err != nil {
				return nil, err
			}
			return nil, apperr.WithStatus(502, "视频服务未返回任务编号；为避免重复计费，请先核查服务商记录")
		}
		if vo.OnCreated != nil {
			vo.OnCreated(map[string]any{
				"id": taskID, "fingerprint": fingerprint, "kind": "video",
				"createdAt": time.Now().UTC().Format(time.RFC3339Nano),
			})
		}
		if err := videoSubmissionFailure(resp, taskID, cfg.VideoKey); err != nil {
			return nil, err
		}
		log.Printf("[video] DashScope 已提交 model=%s base=%s task=%s", logicalModel, base, taskID)
	} else {
		log.Printf("[video] 复用已提交的服务商任务 %s（未重新提交）", taskID)
	}

	reportProgress(ctx, 20)
	deadline := time.Now().Add(time.Duration(cfg.VideoTimeout) * time.Millisecond)
	pollURL := base + "/tasks/" + taskID
	unknownPolls := 0
	for {
		if ctx.Err() != nil {
			return nil, apperr.New("任务已取消")
		}
		if time.Now().After(deadline) {
			return nil, videoPollingTimeout()
		}
		time.Sleep(time.Duration(cfg.VideoPollMs) * time.Millisecond)
		statusResp, err := RequestJSON(ctx, httpc, pollURL, cfg.VideoKey, nil, 30*time.Second, 1024*1024)
		if err != nil {
			// 任务已经提交成功，轮询网络抖动不能直接把任务判死。
			continue
		}
		rawStatus, statusSource := videoTaskStatusFrom(statusResp)
		status := normalizeVideoTaskStatus(rawStatus)
		if status == "" || status == "UNKNOWN" {
			// 任务刚建好时个别网关会先回 {} / 只有 request_id，不能第一拍就判死。
			unknownPolls++
			if unknownPolls <= 3 {
				raw, _ := json.Marshal(statusResp)
				log.Printf("[video] DashScope 查询状态缺失/未知 model=%s task=%s status=%q response=%s",
					logicalModel, taskID, rawStatus, clipText(jobtrace.Text(string(raw), cfg.VideoKey), 800))
			}
			continue
		}
		unknownPolls = 0
		switch status {
		case "SUCCEEDED":
			reportProgress(ctx, 85)
			videoURL := videoTaskVideoURL(statusSource, statusResp)
			var bytes []byte
			var err error
			if videoURL != "" {
				bytes, err = DownloadMedia(ctx, httpc, videoURL, append(cfg.VideoHosts, hostOf(videoURL)), 64*1024*1024)
			} else if strings.Contains(strings.ToLower(base), "yuanjet.com") {
				// Yuanjet 的 HappyWan 任务查询只返回 SUCCESS，不返回 video_url；
				// 成片通过网关鉴权的 /videos/{id}/content 获取。
				bytes, err = downloadYuanjetContent(ctx, httpc, base, cfg.VideoKey, taskID, 64*1024*1024)
			} else {
				return nil, apperr.WithStatus(502, "视频服务未返回结果地址，请核查服务商记录")
			}
			if err != nil {
				return nil, err
			}
			if len(bytes) < 12 || string(bytes[4:8]) != "ftyp" {
				return nil, apperr.WithStatus(502, "生成结果不是有效的 MP4 文件")
			}
			filename := id + ".mp4"
			path := filepath.Join(mediaDir, filename)
			if err := os.WriteFile(path, bytes, 0o600); err != nil {
				return nil, err
			}
			// 索引搬到文件头再上传：浏览器边下边播才要得到时长与关键帧。
			// 这个分支拿不到 ffmpegPath（签名里没有），传空即回退到裸名 ffmpeg。
			makeFastStart(ctx, "", path)
			storage.Upload(ctx, path, "/media/"+filename, "video/mp4")
			lastFrame := ""
			if lfu := videoTaskLastFrameURL(statusSource, statusResp); lfu != "" {
				img, err := DownloadMedia(ctx, httpc, lfu, append(cfg.VideoHosts, hostOf(lfu)), 16*1024*1024)
				if err == nil {
					if ext := detectImageExt(img); ext != "" {
						lfName := NewID() + "." + ext
						if os.WriteFile(filepath.Join(mediaDir, lfName), img, 0o600) == nil {
							storage.Upload(ctx, filepath.Join(mediaDir, lfName), "/media/"+lfName, storage.MimeByExt("."+ext))
							lastFrame = "/media/" + lfName
						}
					}
				}
			}
			parameters, _ := body["parameters"].(map[string]any)
			generatedAudio := happywanRe.MatchString(logicalModel) && parameters["audio"] != false
			return map[string]any{
				"video": "/media/" + filename, "lastFrame": lastFrame,
				"source": "live", "model": logicalModel,
				"remoteTaskId": taskID, "generatedAudio": generatedAudio,
			}, nil
		case "FAILED", "CANCELED", "EXPIRED":
			return nil, videoTaskFailure(rawStatus, taskID, statusResp, cfg.VideoKey)
		case "PENDING", "RUNNING":
			if status == "RUNNING" {
				reportProgress(ctx, 50)
			}
			continue
		}
	}
}

// generateSeedance 对齐 generateSeedance()：参考图内联 + 异步提交 + 轮询 + 尾帧下载。
func generateSeedance(ctx context.Context, httpc *http.Client, cfg *Config, ffmpegPath, mediaDir string, body map[string]any, logicalModel, id string, vo VideoOptions) (map[string]any, error) {
	base := strings.TrimRight(cfg.VideoBase, "/")
	fingerprint, err := GenerationCheckpoint(base, body, vo.Resume,
		"镜头或生成配置已发生变化，不能复用上次的服务商任务；请先核查服务商记录，再决定是否新建任务")
	if err != nil {
		return nil, err
	}

	taskID := RemoteTaskID(vo.Resume)
	if taskID == "" {
		switch {
		case cfg.VideoAPIStyle == "sand" && museVideoRe.MatchString(logicalModel):
			err = prepareSandMedia(ctx, httpc, cfg, body, mediaDir)
		case isArkSeedance(logicalModel):
			_, err = absolutizeBodyImages(ctx, body, mediaDir, ffmpegPath, logicalModel)
		default:
			err = inlineSeedanceImages(ctx, body, mediaDir, ffmpegPath, logicalModel)
		}
		if err != nil {
			return nil, err
		}

		if err := prepareVideoAudio(ctx, body, mediaDir, isArkSeedance(logicalModel)); err != nil {
			return nil, err
		}
		submitURL := base + "/contents/generations/tasks"
		resp, err := RequestJSON(ctx, httpc, submitURL, cfg.VideoKey, body, 120*time.Second, 1024*1024)
		if err != nil {
			return nil, err
		}
		taskID = strOf(resp["id"])
		if taskID == "" {
			taskID = strOf(resp["task_id"])
		}
		if taskID == "" || !validTaskID(taskID) {
			if err := generationResponseError(resp, cfg.VideoKey); err != nil {
				return nil, err
			}
			return nil, apperr.WithStatus(502, "视频服务未返回任务编号；为避免重复计费，请先核查服务商记录")
		}
		if vo.OnCreated != nil {
			vo.OnCreated(map[string]any{
				"id": taskID, "fingerprint": fingerprint, "kind": "video",
				"createdAt": time.Now().UTC().Format(time.RFC3339Nano),
			})
		}
		if err := videoSubmissionFailure(resp, taskID, cfg.VideoKey); err != nil {
			return nil, err
		}
	} else {
		log.Printf("[video] 复用已提交的服务商任务 %s（未重新提交）", taskID)
	}

	reportProgress(ctx, 20)
	deadline := time.Now().Add(time.Duration(cfg.VideoTimeout) * time.Millisecond)
	pollURL := strings.TrimRight(cfg.VideoBase, "/") + "/contents/generations/tasks/" + taskID
	unknownPolls := 0
	for {
		if ctx.Err() != nil {
			return nil, apperr.New("任务已取消")
		}
		if time.Now().After(deadline) {
			return nil, videoPollingTimeout()
		}
		time.Sleep(time.Duration(cfg.VideoPollMs) * time.Millisecond)
		result, err := RequestJSON(ctx, httpc, pollURL, cfg.VideoKey, nil, 30*time.Second, 1024*1024)
		if err != nil {
			continue
		}
		rawStatus, statusSource := videoTaskStatusFrom(result)
		status := normalizeVideoTaskStatus(rawStatus)
		if status == "" || status == "UNKNOWN" {
			// 兼容网关先回 {} / 只回 request_id 的情况，同时把无法识别的响应打进日志。
			unknownPolls++
			if unknownPolls <= 3 {
				raw, _ := json.Marshal(result)
				log.Printf("[video] Seedance 查询状态缺失/未知 model=%s task=%s status=%q response=%s",
					logicalModel, taskID, rawStatus, clipText(jobtrace.Text(string(raw), cfg.VideoKey), 800))
			}
			continue
		}
		unknownPolls = 0
		switch status {
		case "SUCCEEDED":
			reportProgress(ctx, 85)
			videoURL := videoTaskVideoURL(statusSource, result)
			if videoURL == "" {
				return nil, apperr.WithStatus(502, "视频服务未返回结果地址，请核查服务商记录")
			}
			bytes, err := DownloadMedia(ctx, httpc, videoURL, append(cfg.VideoHosts, hostOf(videoURL)), videoDownloadLimit(strOf(body["resolution"])))
			if err != nil {
				return nil, err
			}
			if len(bytes) < 12 || string(bytes[4:8]) != "ftyp" {
				return nil, apperr.WithStatus(502, "生成结果不是有效的 MP4 文件")
			}
			filename := id + ".mp4"
			path := filepath.Join(mediaDir, filename)
			if err := os.WriteFile(path, bytes, 0o600); err != nil {
				return nil, err
			}
			// 索引搬到文件头再上传（同上：签名里没有 ffmpegPath，传空回退裸名）。
			makeFastStart(ctx, "", path)
			storage.Upload(ctx, path, "/media/"+filename, "video/mp4")
			lastFrame := ""
			if lfu := videoTaskLastFrameURL(statusSource, result); lfu != "" {
				img, err := DownloadMedia(ctx, httpc, lfu, append(cfg.VideoHosts, hostOf(lfu)), 16*1024*1024)
				if err == nil {
					if ext := detectImageExt(img); ext != "" {
						lfName := NewID() + "." + ext
						if os.WriteFile(filepath.Join(mediaDir, lfName), img, 0o600) == nil {
							storage.Upload(ctx, filepath.Join(mediaDir, lfName), "/media/"+lfName, storage.MimeByExt("."+ext))
							lastFrame = "/media/" + lfName
						}
					}
				}
			}
			genAudio := true
			if v, ok := body["generate_audio"].(bool); ok {
				genAudio = v
			}
			return map[string]any{
				"video": "/media/" + filename, "lastFrame": lastFrame,
				"source": "live", "model": logicalModel,
				"remoteTaskId": taskID, "generatedAudio": genAudio,
			}, nil
		case "FAILED", "CANCELED", "EXPIRED":
			return nil, videoTaskFailure(rawStatus, taskID, result, cfg.VideoKey)
		case "PENDING", "RUNNING":
			if status == "RUNNING" {
				reportProgress(ctx, 50)
			}
			continue
		}
	}
}

func inlineSeedanceImages(ctx context.Context, body map[string]any, mediaDir, ffmpegPath, model string) error {
	content, _ := body["content"].([]map[string]any)
	var imageItems []map[string]any
	for _, item := range content {
		if strOf(item["type"]) == "image_url" {
			imageItems = append(imageItems, item)
		}
	}
	urls := make([]string, len(imageItems))
	normalized := make(map[string]string)
	for i, item := range imageItems {
		image, _ := item["image_url"].(map[string]any)
		urls[i] = strOf(image["url"])
		key := storage.Canonical(urls[i])
		if !strings.HasPrefix(key, "/media/") {
			continue
		}
		safe, ok := normalized[key]
		if !ok {
			var err error
			safe, _, err = NormalizeVideoImage(ctx, key, mediaDir, ffmpegPath, model)
			if err != nil {
				return err
			}
			normalized[key] = safe
		}
		urls[i] = safe
	}
	images, err := InlineImages(urls, mediaDir)
	if err != nil {
		return err
	}
	for i, item := range imageItems {
		if image, ok := item["image_url"].(map[string]any); ok {
			image["url"] = images[i]
		}
	}
	return nil
}

func videoPollingTimeout() error {
	return WithGenerationFailure(apperr.WithStatus(504, "等待视频生成结果超时，未能确认生成结果"), "result_query_timeout")
}

func videoSubmissionFailure(response map[string]any, taskID, apiKey string) error {
	status, _ := videoTaskStatusFrom(response)
	switch normalizeVideoTaskStatus(status) {
	case "FAILED", "CANCELED", "EXPIRED":
		return videoTaskFailure(status, taskID, response, apiKey)
	}
	return nil
}

func videoTaskFailure(status, taskID string, response map[string]any, apiKey string) error {
	state := "失败"
	switch strings.ToUpper(status) {
	case "CANCELLED", "CANCELED":
		state = "已取消"
	case "EXPIRED":
		state = "已过期"
	case "UNKNOWN":
		state = "状态未知"
	}
	code, reason := videoFailureDetail(response)
	return generationPayloadFailure("视频服务任务"+state, status, taskID, code, reason, apiKey)
}

func generationPayloadFailure(message, status, taskID, code, reason, apiKey string) error {
	category := upstreamGenerationCode(0, code, reason)
	if safeMessage := moderationMessage(category); safeMessage != "" {
		return WithGenerationFailure(apperr.WithStatus(http.StatusBadGateway, safeMessage), category)
	}
	if category == "" {
		switch strings.ToUpper(status) {
		case "CANCELLED", "CANCELED":
			category = "upstream_cancelled"
		case "EXPIRED":
			category = "upstream_expired"
		}
	}
	clean := func(text string, limit int) string {
		return clipText(strings.Join(strings.Fields(jobtrace.Text(text, apiKey)), " "), limit)
	}
	if detail := clean(reason, 350); detail != "" && !looksLikeHTML(detail) {
		message += "。" + detail
	}
	var identifiers []string
	if detail := clean(code, 80); detail != "" && !looksLikeHTML(detail) {
		identifiers = append(identifiers, "错误码 "+detail)
	}
	if validTaskID(taskID) {
		identifiers = append(identifiers, "服务商任务号 "+taskID)
	}
	if len(identifiers) > 0 {
		message += "（" + strings.Join(identifiers, "，") + "）"
	}
	return WithGenerationFailure(apperr.WithStatus(http.StatusBadGateway, message), category)
}

func videoFailureDetail(response map[string]any) (code, reason string) {
	for _, source := range []map[string]any{videoTaskObject(response, "output"), videoTaskObject(response, "data"), videoTaskObject(response, "result"), response} {
		if code == "" {
			code, _ = codeOf(source)
			if code == "" {
				code = strOf(source["error_code"])
			}
			if code == "" {
				if detail, ok := source["error"].(map[string]any); ok {
					code = strOf(detail["type"])
				}
			}
			if videoSuccessCode(code) {
				code = ""
			}
		}
		if reason != "" {
			continue
		}
		for _, field := range []string{"fail_reason", "failure_reason", "error_message", "errorMessage", "reason", "error"} {
			if detail := strings.TrimSpace(strOf(source[field])); detail != "" {
				reason = detail
				break
			}
		}
		if reason == "" {
			message := providerErrText(source)
			if !strings.EqualFold(message, "success") && !strings.EqualFold(message, "ok") {
				reason = message
			}
		}
	}
	return code, reason
}

func validTaskID(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func detectImageExt(b []byte) string {
	if len(b) >= 2 && b[0] == 0xff && b[1] == 0xd8 {
		return "jpg"
	}
	if len(b) >= 8 && b[0] == 137 && b[1] == 80 && b[2] == 78 && b[3] == 71 {
		return "png"
	}
	if len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return "webp"
	}
	return ""
}
