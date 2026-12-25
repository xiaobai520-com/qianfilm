package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/jobtrace"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/render"
	"qianfilm/internal/storage"
)

// canvasNodeID 本项任务指向的画布节点 id（非画布任务返回空串）。
//
// 判据必须只看这个字段：画布图片节点与资产生图的 kind 都是 "image"，
// 视频节点与镜头视频都是 "video"，靠 kind 分不开两类完全不同的输入来源。
func canvasNodeID(input map[string]any) string {
	if s, ok := input["canvasNodeId"].(string); ok && s != "" {
		return s
	}
	if s, ok := input["nodeId"].(string); ok && s != "" {
		return s
	}
	return ""
}

// Executor 实现 worker.JobExecutor：按 kind 分派到 provider 各生成函数。
// 对应原 worker.tick() 里的大分派表。
type Executor struct {
	RT       *provider.Runtime
	Client   *http.Client
	MediaDir string
	FFmpeg   string
	FFprobe  string
	// force 本次任务的模型覆盖（套餐权限指定的模型）。
	// 放在 Executor 上的副本里而不是字段赋值，避免并发任务互相串模型。
	force *provider.Config
	// OnRemoteTask 首次提交成功后把服务商任务快照写回 job.input.remoteTask。
	// 由 worker 注入（Store.SetJobRemote / SetJobTargetRemote）。没有它，
	// 任务中途失败就只能重新提交，上游再收一次钱 —— 这就是 r54 那条
	// 「重试查询原任务」形同虚设的原因。
	//
	// targetIndex：批次任务里是当前项下标，非批次为 -1。快照必须按项落库，
	// 否则同一批次里第 2 项会继承第 1 项的服务商任务号，指纹校验必挂。
	OnRemoteTask         func(jobID string, targetIndex int, remote map[string]any)
	BeforeImageSubmit    func(context.Context, string, string) error
	AnalyzeDirectorImage func(context.Context, *provider.Config, string, string, string, string, bool) (map[string]any, error)
	SceneImageRule       func(context.Context, string) (model.CanvasTemplate, error)
	// notifyRemote 由 Execute 按单次任务装配（闭包已绑定 jobID 与 input）。
	notifyRemote func(remote map[string]any)
}

// cfg 取当前配置快照（每次任务执行前取一次，模型/密钥后台改了立即生效）。
// 有套餐覆盖时用覆盖值：否则「报价按套餐模型算、执行按全局模型跑」，两边对不上。
func (e *Executor) cfg() *provider.Config {
	if e.force != nil {
		return e.force
	}
	return e.RT.Get()
}

// withJobModels 按 job input 里的 models 克隆一份执行器。
// 只在确实有覆盖时才复制，其他情况直接复用原实例（零开销）。
func (e *Executor) withJobModels(input map[string]any) *Executor {
	raw, ok := input["models"].(map[string]any)
	if !ok || len(raw) == 0 {
		return e
	}
	base := e.RT.Get()
	if base == nil {
		return e
	}
	cfg := *base
	cfg.ApplyJobModels(raw)
	local := *e
	local.force = &cfg
	return &local
}

// Execute 执行单个（已展开 batch 的）任务。
// input 由 worker.runJob 展开传入：batch 时 targets[index] 的字段
// （kind/shotId/assetId 等）已合并进顶层，这里直接用，不再解析 job.Input。
func (e *Executor) Execute(ctx context.Context, job *model.Job, project map[string]any, input map[string]any) (map[string]any, error) {
	kind := job.Kind
	if kind == "batch" || kind == "canvas-node" {
		// runJob 展开后子任务 kind 已写进 input（无则视为参数无效）。
		k, ok := input["kind"].(string)
		if !ok || k == "" || k == "batch" || k == "canvas-node" {
			return nil, fmt.Errorf("批次任务展开失败")
		}
		kind = k
	}
	beatAPIKind := kind
	// 画布节点走独立分支：判据是「带 canvasNodeId」，而不是 kind。
	//
	// 为什么不能用 kind 判：画布图片节点和资产生图的 kind 都是 "image"、
	// 视频节点和镜头视频都是 "video"。同一个 kind 有两种完全不同的输入来源
	// （assetId/shotId vs 连线上游），只能靠 canvasNodeId 这个标记区分。
	if canvasNodeID(input) != "" {
		kind = "canvas-node"
	}
	episodeID, _ := input["episodeId"].(string)
	episode := workerFindEpisode(project, episodeID)

	// 套餐权限：本次任务按哪个模型跑，由入队时写进 input 的 models 决定。
	local := e.withJobModels(input)
	// 保留原始 input 指针：dispatch 内部的 OnCreated 回调要把 remoteTask 写回
	// 同一个 map，finish 之后的 SetJobInput 才能把它一起落库。
	jobID := job.ID
	if local.BeforeImageSubmit != nil {
		ctx = provider.WithImageSubmission(ctx, func(ctx context.Context) error {
			return local.BeforeImageSubmit(ctx, jobID, job.RunID)
		})
	}
	switch kind {
	case "canvas-node", "video", "image", "shot-image", "batch-image", "speech", model.JobBonnieAudio:
		targetIndex := -1
		if _, isBatch := input["targets"]; isBatch {
			if v, ok := input["index"].(float64); ok {
				targetIndex = int(v)
			}
		}
		if local.OnRemoteTask != nil {
			// 同一执行器可并发使用，任务回调只挂在本次执行副本上。
			instance := *local
			persistRemote := local.OnRemoteTask
			instance.notifyRemote = func(remote map[string]any) {
				input["remoteTask"] = remote
				if targetIndex >= 0 {
					setTargetRemote(input, targetIndex, remote)
				}
				persistRemote(jobID, targetIndex, remote)
			}
			local = &instance
		}
		switch beatAPIKind {
		case "speech", model.JobBonnieAudio:
			beatAPIKind = "audio"
		case "shot-image", "batch-image":
			beatAPIKind = "image"
		}
		ctx = provider.WithBeatAPIJobOptions(ctx, beatAPIKind, provider.VideoOptions{
			Resume: provider.RemoteTaskFrom(input), OnCreated: local.notifyRemote,
			IdempotencyKey: fmt.Sprintf("qianfilm-%s-%d", jobID, targetIndex),
		})
	}
	var result map[string]any
	var err error
	if kind == "canvas-node" {
		result, err = local.executeCanvasNode(ctx, project, input)
	} else {
		result, err = local.dispatch(ctx, kind, project, episode, input)
	}
	if err != nil {
		return nil, err
	}
	// JSON round-trip：把结果里的 []map[string]any 等具体类型统一成 []any，
	// finish() 的类型断言才能成立（live 路径天然是 []any，不受影响）。
	b, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (e *Executor) dispatch(ctx context.Context, kind string, project, episode, input map[string]any) (map[string]any, error) {
	switch kind {
	case model.JobSegmentEnhance:
		segment, _ := input["enhanceSegment"].(map[string]any)
		if segment == nil {
			return nil, apperr.New("高清化分段参数缺失")
		}
		name := provider.NewID() + ".mp4"
		path := filepath.Join(e.MediaDir, name)
		if err := render.RenderSegment(ctx, project, segment, e.MediaDir, e.FFmpeg, e.FFprobe, path, true); err != nil {
			_ = os.Remove(path)
			return nil, err
		}
		key := "/media/" + name
		storage.Upload(ctx, path, key, "video/mp4")
		return map[string]any{"video": key}, nil
	case domain.EpisodeMergeJob:
		stored, err := canvas.ProjectFromMap(project)
		if err != nil {
			return nil, err
		}
		draft := stored.EpisodeMerges[str(input["mergeId"])]
		if stored.Archived || draft == nil || input["mergeRevision"] != float64(draft.Revision) {
			return nil, apperr.Conflict("合并草稿已更新，请重新导出")
		}
		spec, err := canvas.ResolveRun(&domain.Project{Canvas: &draft.Board, Ratio: stored.Ratio}, domain.EpisodeMergeTimelineID)
		if err != nil {
			return nil, err
		}
		result, err := e.runCanvasMerge(ctx, project, spec, input["recognizeTimelineSubtitles"] == true)
		if err == nil {
			result["ratio"] = spec.TimelineAspect
		}
		return result, err
	case "outline", "assets", "shots", "shot-layout", "rewrite", "summary", "shot-links", "next-episode":
		return e.executeText(ctx, kind, project, episode, input)
	case provider.CanvasStructureJob, provider.CanvasPromptOptimizeJob, provider.CanvasSubtitleTranslateJob:
		return provider.GenerateCanvasAssistantText(ctx, e.Client, e.cfg(), input)
	case provider.DirectorImageJob:
		if e.AnalyzeDirectorImage == nil {
			return nil, fmt.Errorf("AI 识图服务未配置")
		}
		image, _ := input["image"].(string)
		enhanced, _ := input["enhanced"].(bool)
		return e.AnalyzeDirectorImage(ctx, e.cfg(), e.MediaDir, image, strVal(input["targetKind"]), strVal(input["targetName"]), enhanced)
	case "image", "shot-image", "batch-image":
		return e.executeImage(ctx, kind, project, episode, input)
	case "speech":
		return e.executeSpeech(ctx, project, input)
	case model.JobBonnieAudio:
		return e.executeBonnieAudio(ctx, input)
	case provider.VoiceDesignJob:
		return e.executeVoiceDesign(ctx, project, input)
	case "video":
		return e.executeVideo(ctx, project, episode, input)
	case "subtitle-align":
		return e.executeSubtitleAlign(ctx, episode, input)
	case "render":
		return e.executeRender(ctx, project, episode, input)
	case "batch":
		return nil, fmt.Errorf("批次任务展开失败")
	default:
		return nil, fmt.Errorf("未知任务类型 %s", kind)
	}
}

func (e *Executor) executeBonnieAudio(ctx context.Context, input map[string]any) (map[string]any, error) {
	cfg := e.cfg()
	if cfg.Mode != "live" {
		return nil, apperr.WithStatus(503, "音频模型尚未连接")
	}
	if !provider.IsSeedAudioModel(cfg.SpeechModel) {
		if input["seedAudioRefs"] != nil {
			return nil, apperr.Conflict("当前音频模型不支持参考素材")
		}
		return e.executeSpeech(ctx, nil, input)
	}
	prompt, refs, err := provider.SeedAudioJobInputs(input)
	if err != nil {
		return nil, err
	}
	return provider.GenerateSeedAudio(ctx, e.Client, cfg, e.MediaDir, prompt, str(input["voiceId"]), floatOf(input["speed"]), floatOf(input["pitch"]), refs)
}

// 画布节点执行：nodeKind → 底层能力的二次分派。
//
// 为什么不用 dispatch 里那几个 kind 直接跑：画布节点的输入不是 assetId/shotId，
// 而是「连线指向的上游节点产出」。差别足以让 executeImage / executeVideo
// 全部失效（它们第一件事就是去找资产或镜头，必然找不到）。
// 所以单独一个 executeCanvasNode，先按 RunSpec 解析出素材，再直接调 provider。
func (e *Executor) executeCanvasNode(ctx context.Context, project, input map[string]any) (map[string]any, error) {
	nodeID := canvasNodeID(input)
	if nodeID == "" {
		return nil, fmt.Errorf("画布节点编号缺失，请刷新画布后重试")
	}
	// 严格解析：此刻上游节点已经跑完并写回了结果，缺素材就是真缺。
	// 入队时用的是宽松版（CheckRunnable），这里必须用严格版重新算一遍提示词 ——
	// 入队那份提示词里上游素材还是空的。
	snapshot, err := canvas.ProjectFromMap(project)
	if err != nil {
		return nil, err
	}
	// The prompt can still change between submission and execution. Use the
	// accepted limit, and don't re-check submissions the provider already started.
	if input["remoteTask"] == nil {
		if err := canvas.CheckPromptLimit(snapshot, nodeID, intOf(input[canvas.TargetPromptLimit])); err != nil {
			return nil, err
		}
	}
	selectedModel := str(input[canvas.TargetModel])
	speechModel := selectedModel
	if speechModel == "" {
		speechModel = e.cfg().SpeechModel
	}
	spec, err := canvas.ResolveRunWithSpeechModel(snapshot, nodeID, speechModel)
	if err == nil {
		// Execute with the model accepted in the quote; prompt and media still follow the graph.
		if selectedModel != "" {
			spec.Model = selectedModel
		}
	}
	if err == nil && spec.TaskKind == "video" {
		if resolution, ok := input[canvas.TargetRes].(string); ok {
			spec.Resolution = resolution
		}
		if duration := intOf(input[canvas.TargetDuration]); duration > 0 {
			spec.Duration = duration
		}
	}
	if snapshot.Canvas != nil {
		if inputDetails := canvas.GenerationInput(*snapshot.Canvas, nodeID); inputDetails != nil {
			if err == nil {
				inputDetails["resolved"] = spec
			}
			jobtrace.RecordInput(ctx, inputDetails)
		}
	}
	if err != nil {
		return nil, err
	}
	if operation := str(input[canvas.TargetOperation]); operation != "" && operation != spec.Operation {
		return nil, apperr.Conflict("画布节点的生成方式已改变，请重新确认积分后提交")
	}
	switch spec.TaskKind {
	case "image":
		return e.runCanvasImage(ctx, spec)
	case "video":
		return e.runCanvasVideo(ctx, project, spec)
	case "speech":
		return e.runCanvasSpeech(ctx, spec)
	case "text":
		if spec.NodeKind == "shot-breakdown" {
			cfg := *e.cfg()
			if spec.Model != "" {
				cfg.TextModel = spec.Model
			}
			return provider.GenerateCanvasBreakdown(ctx, e.Client, &cfg, provider.CanvasBreakdownInput{
				Script: spec.Text, Duration: spec.Duration, Language: str(project["language"]), Ratio: str(project["ratio"]),
			})
		}
		return e.runCanvasText(ctx, spec)
	case "timeline":
		return e.runCanvasMerge(ctx, project, spec, input["recognizeTimelineSubtitles"] == true)
	}
	return nil, fmt.Errorf("画布节点类型 %s 暂不支持运行", spec.NodeKind)
}

func (e *Executor) runCanvasImage(ctx context.Context, spec canvas.RunSpec) (map[string]any, error) {
	if spec.ImageUpscale {
		if len(spec.Images) != 1 {
			return nil, apperr.Conflict("高清放大需要一张原图")
		}
		return provider.UpscaleCanvasImage(ctx, e.cfg(), spec.Images[0], e.MediaDir)
	}
	if spec.Prompt == "" {
		return nil, fmt.Errorf("这个图片节点还没有提示词")
	}
	cfg := *e.cfg()
	// 节点上选了模型就以节点为准。
	//
	// 这里用**值拷贝**而不是改全局 cfg：Runtime 里的配置是所有任务共享的，
	// 就地改会让同一时刻别的任务（另一个项目的资产图）也用上这个模型。
	// 拷贝一份只改模型字段，其余字段（key/base/size/水印）完全不变。
	if spec.Model != "" {
		cfg.ImageModel = spec.Model
	}
	name := spec.NodeKind
	if spec.NodeKind == "imageEdit" {
		name = "图片编辑"
	}
	if spec.NodeKind == "storyboard" {
		name = "分镜图"
	}
	// 参考图是上游节点给的真实产出（可能是另一个节点刚生成的图）。
	// 直接交给 GenerateImage，它会内联成 base64 送给服务商。
	return provider.GenerateCanvasImage(ctx, e.Client, &cfg, "character", name, spec.Prompt, spec.Images, e.MediaDir, provider.CanvasImageSettings{
		Aspect: spec.Aspect, Size: spec.ImageSize, Quality: spec.ImageQuality, RequireReference: spec.ImageReferenceRequired,
	})
}

func (e *Executor) runCanvasVideo(ctx context.Context, project map[string]any, spec canvas.RunSpec) (map[string]any, error) {
	tracks, duck, err := e.canvasDubbingTracks(ctx, spec.Dubbing)
	if err != nil {
		return nil, err
	}
	shot := canvasVideoShot(spec)
	opts := provider.VideoOptions{
		Resume:    nil,
		OnCreated: e.notifyRemote,
	}
	result, err := provider.GenerateVideo(ctx, e.Client, e.cfg(), e.FFmpeg, e.MediaDir, project, shot, opts)
	if err != nil || len(tracks) == 0 {
		return result, err
	}
	source, err := provider.MediaFile(str(result["video"]), e.MediaDir)
	if err != nil {
		return nil, fmt.Errorf("读取视频成片以合入配音：%w", err)
	}
	name := provider.NewID() + ".mp4"
	output := filepath.Join(e.MediaDir, name)
	if err := render.MuxDubbing(ctx, e.FFmpeg, e.FFprobe, source, output, tracks, 1, 0, duck); err != nil {
		return nil, fmt.Errorf("视频配音合成失败：%w", err)
	}
	url := "/media/" + name
	storage.Upload(ctx, output, url, "video/mp4")
	result["video"] = url
	result["generatedAudio"] = true
	return result, nil
}

func (e *Executor) canvasDubbingTracks(ctx context.Context, sources []string) ([]render.DubTrack, []render.DuckRange, error) {
	var tracks []render.DubTrack
	var duck []render.DuckRange
	start := 0.0
	for _, url := range sources {
		path, err := provider.MediaFile(url, e.MediaDir)
		if err != nil {
			return nil, nil, fmt.Errorf("无法读取上游配音：%w", err)
		}
		duration := provider.ProbeDuration(ctx, e.FFprobe, path)
		if duration <= 0 {
			return nil, nil, apperr.Conflict("无法读取上游配音时长，请检查音频节点的产物")
		}
		tracks = append(tracks, render.DubTrack{Path: path, Start: start, Volume: 1, Rate: 1})
		duck = append(duck, render.DuckRange{Start: start, End: start + duration})
		start += duration
	}
	return tracks, duck, nil
}

// canvasVideoShot 把节点选定的模式、参数与素材转换为视频服务使用的镜头结构。
func canvasVideoShot(spec canvas.RunSpec) map[string]any {
	shot := map[string]any{
		"id":          "canvas-" + spec.NodeID,
		"description": spec.Prompt,
		"duration":    float64(spec.Duration),
		"dialogue":    "",
		// provider 侧用它区分「画布节点」与「分镜」：参考视频的运营开关
		// 不该拦住用户自己在画布上连的视频（见 videogen.go 的 video-reference 分支）。
		"canvasNode": true,
	}
	imageNames := make(map[string]string)
	for _, ref := range spec.Mentions {
		if ref.Kind == "image" {
			imageNames[ref.Name] = ref.URL
		}
	}
	if len(imageNames) > 0 {
		shot["canvasImageNames"] = imageNames
	}
	if spec.Duration <= 0 {
		shot["duration"] = float64(5)
	}
	gen := map[string]any{}
	if spec.Model != "" {
		gen["model"] = spec.Model
	}
	if spec.Resolution != "" {
		gen["resolution"] = spec.Resolution
	}
	if spec.Aspect != "" {
		gen["ratio"] = spec.Aspect
	}
	// normalizeVideoSettings 读 generation.audio=false 时关闭模型自带声音。
	gen["audio"] = spec.GenerateAudio

	shot["generation"] = gen
	if spec.VideoMode == "frames" {
		first := strings.TrimSpace(spec.FirstFrame)
		if first == "" {
			for _, image := range spec.Images {
				if !slices.Contains(spec.StyleImages, image) {
					first = image
					break
				}
			}
		}
		if first != "" {
			shot["image"] = first
		}
		if last := strings.TrimSpace(spec.LastFrame); last != "" {
			shot["lastFrame"] = last
		}
		gen["mode"] = "frames"
		return shot
	}

	if len(spec.VoiceReferences) > 0 {
		voices := make([]map[string]any, 0, len(spec.VoiceReferences))
		for _, ref := range spec.VoiceReferences {
			voices = append(voices, map[string]any{"name": ref.Name, "url": ref.URL, "kind": ref.Kind})
		}
		shot["canvasVoiceReferences"] = voices
	}
	if spec.ExplicitAudioReferences {
		audioNames := make(map[string]string)
		for _, ref := range spec.Mentions {
			if ref.Kind == "audio" {
				audioNames[ref.Name] = ref.URL
			}
		}
		shot["canvasAudioNames"] = audioNames
	}

	refImages := spec.Images
	if len(spec.ReferenceImages) > 0 {
		// 先保留正文明确 @ 的图，避免手选清单漏掉新引用。
		refImages = nil
		for _, ref := range spec.Mentions {
			if ref.Kind == "image" && !slices.Contains(refImages, ref.URL) {
				refImages = append(refImages, ref.URL)
			}
		}
		for _, url := range spec.ReferenceImages {
			if !slices.Contains(refImages, url) {
				refImages = append(refImages, url)
			}
		}
	}
	if len(refImages) > 0 {
		shot["referenceImages"] = refImages
		shot["description"] = spec.Prompt + canvas.StyleReferenceNote(refImages, spec.StyleImages)
	}
	refVideos := spec.ReferenceVideos
	if len(refVideos) == 0 {
		refVideos = spec.Videos
	}

	switch {
	case len(refVideos) > 0:
		// 参考视频模式：视频当「动作/运镜模板」，图当「人物长相」。
		//
		// 【为什么不许首帧同时出现】服务商对 first_frame + 参考素材是**互斥**的，
		// 混发必报 VIDEO_REFERENCE_MEDIA_CONFLICT（videogen.go 里有完整实测记录）。
		// 所以这条路绝不设 shot["image"]，图一律走 reference_image。
		//
		// 【时长必须保留用户设置】2026-12-01 现场记录：以前这里无条件把
		// duration 改成 -1（跟随输入视频），但 cdance2.0-fast 的合法区间是
		// 4–15 秒，-1 在请求前就被本地校验判成越界，画面明明设了 15 秒却报
		// 「AI 视频时长须为 4–15 秒」。Seedance 2.0 的参考视频生成支持自定义
		// duration（官方示例就是 duration=5 + reference_video），所以这里保留
		// 节点上实际选择的秒数，把 -1 留给显式要求模型自选的调用方。
		shot["referenceVideo"] = map[string]any{
			"url":      refVideos[0],
			"duration": 0, // 0 = 未知；计费按 0 秒输入算，避免多收
		}
		// 多段全部按顺序发。用户明确要求「全部按顺序发」——他接的是 3D 导演台
		// 导出的分镜白模片段，一段一个镜头的运镜，顺序就是叙事顺序。
		// 只取第一段等于把后面三镜的走法全丢了。
		if len(refVideos) > 1 {
			shot["referenceVideos"] = refVideos
		}
		gen["mode"] = "video-reference"
	case len(refImages) > 0 || len(spec.VoiceReferences) > 0:
		gen["mode"] = "reference"
	default:
		gen["mode"] = "text"
	}
	return shot
}

func (e *Executor) runCanvasSpeech(ctx context.Context, spec canvas.RunSpec) (map[string]any, error) {
	// 【2026-11-25 用户要求恢复】配音节点重新可用，这里不再按 CustomVoiceEnabled 拦截。
	//
	// 原来这里有两道门，都是 2026-11-20「成片只用视频模型原声」时留下的：
	//   1) !provider.CustomVoiceEnabled → 直接报「配音节点已停用」
	//   2) spec.VoiceID == "" → 返回空 audioUrl（节点显示运行成功、但没有声音）
	// 那时配音节点本身也从菜单下架了，两道门是一致的。现在节点恢复了，
	// 门还留着就变成「前端可点、后端必拒」的矛盾状态。
	//
	// 语义边界要记清：
	//   CustomVoiceEnabled 管的是「**视频**这条片子要不要后期补配音合成」，
	//   也就是成片音轨要不要被 TTS 覆盖；
	//   它不管「用户主动放了一个音频节点、要求单独生成一段声音」。
	// 后者是显式意图，与成片混音是两回事（render 侧仍然只看视频模型原声）。
	if strings.TrimSpace(spec.Text) == "" {
		return nil, fmt.Errorf("配音节点需要一段台词")
	}
	// 音色兜底：canvas.ResolveRun 已补过默认音色，这里再兜一次是为了
	// 老任务重放 / 绕过 handler 直接调执行器的场景。
	// 绝不能返回空 audioUrl —— 那会让节点「运行成功但没声音」，用户完全无从排查。
	voice := strings.TrimSpace(spec.VoiceID)
	if voice == "" {
		voice = provider.DefaultSpeechVoice()
	}
	speed := spec.Speed
	if speed <= 0 {
		speed = 1
	}
	// pitch / style 来自资产设计音色。旧节点没有这两个字段时 pitch=0 / style="" 保持原行为。
	cfg := *e.cfg()
	cfg.SelectSpeechModel(spec.Model)
	if provider.IsSeedAudioModel(cfg.SpeechModel) {
		if cfg.Mode != "live" {
			return nil, apperr.Conflict("Seed-Audio 需要启用正式语音服务，演示模式不会生成音频")
		}
		return provider.GenerateSeedAudio(ctx, e.Client, &cfg, e.MediaDir, spec.Text, voice, speed, spec.Pitch,
			provider.SeedAudioReferences{Audio: spec.Audios, Images: spec.Images, Videos: spec.Videos})
	}
	return provider.GenerateSpeech(ctx, e.Client, &cfg, e.FFmpeg, e.MediaDir, spec.Text, voice, speed, spec.Pitch)
}

func (e *Executor) runCanvasText(ctx context.Context, spec canvas.RunSpec) (map[string]any, error) {
	base := e.cfg()
	// 与图片节点同理：模型值拷一份配置，不动共享的 Runtime 配置。
	cfg := *base
	if spec.Model != "" {
		cfg.TextModel = spec.Model
	}
	if spec.PromptReverse {
		if cfg.TextModel != provider.CanvasPromptReverseModel {
			return nil, fmt.Errorf("提示词反推目前仅支持 qwen4-max，其它模型仍在灰度中")
		}
		return provider.GenerateCanvasPromptReverse(ctx, e.Client, &cfg, spec.Prompt, spec.ReverseVideos, spec.ReverseImages)
	}
	if spec.Prompt == "" {
		return nil, fmt.Errorf("文本节点还没有提示词")
	}
	return provider.GeneratePlainText(ctx, e.Client, &cfg, spec.Prompt)
}

// runCanvasMerge renders the timeline snapshot or a single clip.
func (e *Executor) runCanvasMerge(ctx context.Context, project map[string]any, spec canvas.RunSpec, recognize bool) (map[string]any, error) {
	if recognize && spec.NodeKind != "timeline" {
		return nil, apperr.New("字幕识别只能运行时间线节点")
	}
	if recognize && !e.cfg().AsrReady() {
		return nil, apperr.WithStatus(409, e.cfg().AsrHint())
	}
	clips := make([]render.MergeClip, len(spec.JoinClips))
	for i, clip := range spec.JoinClips {
		clips[i] = render.MergeClip{Start: clip.Start, End: clip.End, Speed: clip.Speed, Volume: clip.Volume, HoldStart: clip.HoldStart, HoldEnd: clip.HoldEnd}
	}
	audio := make([]render.TimelineAudio, len(spec.TimelineAudio))
	for i, clip := range spec.TimelineAudio {
		audio[i] = render.TimelineAudio{URL: clip.URL, At: clip.At, MergeClip: render.MergeClip{Start: clip.Start, End: clip.End, Speed: clip.Speed, Volume: clip.Volume}}
	}
	options := render.MergeOptions{
		Clip: spec.NodeKind == "clip", Start: spec.ClipStart, End: spec.ClipEnd,
		Transition: spec.Transition, Overlap: spec.TransitionLength, Clips: clips, Audio: audio,
		Aspect: spec.TimelineAspect,
	}
	var cues []map[string]any
	if recognize {
		options.Inspect = func(filename string, duration float64) error {
			var err error
			cues, err = provider.AnalyzeTimelineSubtitles(ctx, e.cfg(), e.FFmpeg, e.MediaDir, "/media/"+filename, duration)
			return err
		}
	} else {
		options.Subtitles = spec.TimelineSubtitles
	}
	result, err := render.MergeVideos(ctx, project, e.MediaDir, e.FFmpeg, e.FFprobe, spec.Videos, options)
	if err == nil && recognize {
		result["timelineSubtitles"] = cues
	}
	return result, err
}

func (e *Executor) executeText(ctx context.Context, kind string, project, episode, input map[string]any) (map[string]any, error) {
	// 续写下一集：集号由服务端算，不信前端传的值。
	//
	// 原因是「下一集是第几集」取决于末尾有没有空占位集（有就填它、集号不变，
	// 没有才 +1）。前端若按 `episodes.length + 1` 猜，在「先加了 3 个占位集」
	// 的项目上会算出「第 4 集」，写回去却填在第 1 个占位里，标题和位置对不上。
	// 这里统一按 appendNextEpisode 的同一套规则算一次，demo、live、校验兜底三处共用。
	if kind == "next-episode" {
		input = cloneMap(input)
		if intOf(input["episodeNumber"]) <= 0 {
			input["episodeNumber"] = nextEpisodeNumber(project)
		}
	}
	// A scoped task must never fall through to whole-episode replacement.
	if kind == "shot-layout" && input["segmentShotIds"] != nil {
		scope := provider.ShotLayoutScopeOf(episode, input)
		if scope == nil || !slices.Equal(scope.ShotIDs, SegmentShotIDs(episode, scope.ShotIDs[0])) {
			return nil, apperr.Conflict("这一段镜头已经被修改过，请刷新后重试")
		}
		if e.cfg().Mode != "live" {
			return nil, apperr.Conflict("重新识别本段需要启用文字模型")
		}
		return provider.GenerateStoryboardSegment(ctx, e.Client, e.cfg(), project, episode, input, scope)
	}
	// 长剧本按 token 分批调 AI + wire 紧凑协议 + 对白覆盖校验 + 分镜自动识别 + 时长校准。
	if e.cfg().Mode == "live" && (kind == "shots" || kind == "shot-layout") {
		return provider.GenerateStoryboard(ctx, e.Client, e.cfg(), kind, project, episode, input)
	}
	if e.cfg().Mode == "live" && kind == "outline" {
		return provider.GenerateOutline(ctx, e.Client, e.cfg(), project, episode, input)
	}
	tp := toTextProject(project)
	var te provider.TextEpisode
	if episode != nil {
		te = toTextEpisode(episode)
	}
	options := input
	result, err := provider.GenerateText(ctx, e.Client, e.cfg(), kind, tp, te, options)
	if err != nil {
		return nil, err
	}
	// rewrite/summary 等需要原文快照的 kind 透出附加信息。
	if kind == "rewrite" {
		if te.Script != "" {
			result["original"] = te.Script
		}
	}
	return result, nil
}

// sceneViewPrompt 保留旧调用方的本地辅助函数名，实际提示词统一由 provider
// 生成，确保 3/6/9/12 宫格的服务端与前端预览顺序一致。
func sceneViewPrompt(count int) string {
	return provider.SceneViewPrompt(count)
}

// imageConfig keeps the job-level image model but honors a per-target model.
// Batch asset generation carries the project's chosen model on every target;
// without this override the whole batch silently used the global default.
func (e *Executor) imageConfig(input map[string]any) *provider.Config {
	cfg := e.cfg()
	if cfg == nil {
		return nil
	}
	model := strings.TrimSpace(str(input["model"]))
	if model == "" || model == cfg.ImageModel {
		return cfg
	}
	local := *cfg
	local.ImageModel = model
	return &local
}

func (e *Executor) executeImage(ctx context.Context, kind string, project, episode, input map[string]any) (map[string]any, error) {
	imageCfg := e.imageConfig(input)
	var sceneRule string
	sceneCount := intOf(project["sceneGridCount"])
	if kind != "shot-image" && !libraryInput(input) && domain.IsOneClickCreationMode(str(project["creationMode"])) {
		asset := workerFindAsset(project, str(input["assetId"]))
		if str(asset["kind"]) == "scene" {
			if e.SceneImageRule == nil {
				return nil, apperr.WithStatus(503, "场景生图规则暂不可读取")
			}
			rule, err := e.SceneImageRule(ctx, str(project["sceneImageTemplateId"]))
			if err != nil {
				return nil, err
			}
			sceneRule = "\n场景生图规则：" + rule.Prompt
			sceneCount = rule.SceneGridCount
		}
	}
	if !domain.ValidSceneGridCount(sceneCount) {
		sceneCount = domain.DefaultSceneGridCount
	}
	if kind == "image" && boolFlag(input["sceneOverhead"]) {
		asset := workerFindAsset(project, str(input["assetId"]))
		if str(asset["kind"]) != "scene" || boolFlag(asset["archived"]) {
			return nil, fmt.Errorf("场景不存在")
		}
		source := str(asset["image"])
		var refs []string
		if source != "" {
			refs = []string{source}
		}
		result, err := provider.GenerateImageSized(ctx, e.Client, imageCfg, "scene", str(asset["name"])+" · 俯视图",
			provider.SceneOverheadPrompt(asset, project)+sceneRule, refs, e.MediaDir, "16:9")
		if err == nil {
			result["overheadSource"] = source
		}
		return result, err
	}
	// 场景多视角：仍是 image 任务（计价/权限/轮询都复用），只是提示词和参考图
	// 换成「以场景图生成 3/6/9 宫格方位参考图」，写回 asset.sceneViews。
	if count := intOf(input["sceneViewCount"]); count > 0 {
		assetID, _ := input["assetId"].(string)
		asset := workerFindAsset(project, assetID)
		if asset == nil {
			return nil, fmt.Errorf("场景不存在")
		}
		if str(asset["kind"]) != "scene" {
			return nil, fmt.Errorf("只有场景资产可以生成多视角参考图")
		}
		image := str(asset["image"])
		if image == "" {
			return nil, fmt.Errorf("场景还没有参考图")
		}
		name, _ := asset["name"].(string)
		return provider.GenerateImageSized(
			ctx, e.Client, imageCfg, "scene", name+" · 场景多视角",
			sceneViewPrompt(count)+sceneRule, []string{image}, e.MediaDir, "",
		)
	}

	var name, prompt string
	var refs []string
	// assetForRatio 只用来判版式（三视图 → 固定 16:9），出图逻辑仍用上面加工过的 asset。
	var assetForRatio map[string]any
	var characterLayout string
	if kind == "shot-image" {
		shotID, _ := input["shotId"].(string)
		shot := workerFindShot(episode, shotID)
		if shot == nil {
			return nil, fmt.Errorf("分镜不存在")
		}
		name = "镜头"
		// 对齐原项目 shotPrompts(project,shot).image：走完整镜头提示词组装。
		prompt = provider.ShotImagePrompt(project, shot)
		// 参考图：原版 imageRequest 的 options.shot 分支。缺它 = 首帧图按文字凭空画，
		// 而首帧又是视频 frames 模式锁脸的唯一依据，一致性从源头就断了。
		refs = provider.ShotImageRefs(project, shot)
	} else {
		assetID, _ := input["assetId"].(string)
		asset := workerFindAsset(project, assetID)
		if asset == nil {
			return nil, fmt.Errorf("资产不存在")
		}
		name, _ = asset["name"].(string)
		if str(asset["kind"]) == "character" {
			characterLayout = provider.ProjectCharacterLayout(project)
		}
		// 子形象：任务带 appearanceId 时按那一套造型出图（原版 image-target-core.js
		// imageTargetAsset(asset,id) → appearanceAsset(asset,id)）。缺这一步，
		// 批量生成「缺少形象的造型」会把每一套都渲染成当前造型，子形象永远填不满。
		lookID, _ := input["appearanceId"].(string)
		if mode := str(input["imageReferenceMode"]); mode != "" {
			prompt := provider.AssetReferencePrompt(asset, lookID, sceneCount, mode, characterLayout, str(project["characterTemplatePrompt"])) + sceneRule
			result, err := provider.GenerateImageFromReference(ctx, e.Client, imageCfg, str(asset["kind"]), name,
				prompt, str(input["referenceImage"]), e.MediaDir)
			if err == nil && characterLayout != "" {
				result["imageLayout"] = characterLayout
			}
			return result, err
		}
		if lookID != "" {
			if lookName := workerLookName(asset, lookID); lookName != "" {
				name = name + " · " + lookName
			}
			// 对齐原版 imageTargetAsset：角色要同时切 activeAppearanceId，
			// 否则 appearanceAsset 里再取一次 activeAppearance 仍会落到主形象。
			if str(asset["kind"]) == "character" {
				asset = workerWithLook(asset, lookID)
			}
		}
		// 角色和场景的图片版式由阶段 2 的统一图片设置决定；道具继续使用单幅资产图。
		switch str(asset["kind"]) {
		case "scene":
			prompt = provider.ProjectSceneGridPrompt(asset, project, sceneCount) + sceneRule
			refs = provider.AssetImageRefs(asset, lookID)
		case "character":
			fromMain := lookID != "" && lookID != provider.MainLookID(asset)
			if fromMain {
				if mainRefs := provider.AssetLookFromMainRefs(asset, lookID); len(mainRefs) > 0 {
					prompt = provider.ProjectCharacterPrompt(asset, project, lookID, true)
					refs = mainRefs
					break
				}
				// 主图缺失时仍按固定四格生成，但不要使用会省略脸部文字的
				// 「主图识别」提示词。
			}
			prompt = provider.ProjectCharacterPrompt(asset, project, lookID, false)
			refs = provider.AssetImageRefs(asset, lookID)
		default:
			prompt = provider.AssetAppearancePrompt(asset, project, lookID)
			refs = provider.AssetImageRefs(asset, lookID)
		}
		assetForRatio = asset
	}
	if prompt == "" {
		return nil, fmt.Errorf("提示词为空，无法生成图片")
	}
	// 画幅规则（用户口径）：
	//   分镜图/首帧 → 项目画幅（竖屏短剧 9:16）；
	//   角色三视图/形象设定表 → 固定 16:9（"角色资产默认都是三面图 16:9"）；
	//   其它资产 → 由参考图自己决定（读了不出来的再退回 16:9）。
	ratio := ""
	if kind == "shot-image" {
		ratio = str(project["ratio"])
	} else if assetForRatio != nil && (str(assetForRatio["kind"]) == "character" || str(assetForRatio["kind"]) == "scene") {
		// 阶段 2 的角色四格和场景宫格都是横向设定图，不能沿用旧资产的
		// imageLayout 或项目竖屏比例。
		ratio = "16:9"
	} else if isTurnaroundAsset(assetForRatio) {
		ratio = "16:9"
	}
	result, err := provider.GenerateImageSized(ctx, e.Client, imageCfg, imageKindOf(kind), name, prompt, refs, e.MediaDir, ratio)
	if err == nil && characterLayout != "" {
		result["imageLayout"] = characterLayout
	}
	return result, err
}

// isTurnaroundAsset 这套资产是不是「三视图 / 设定表」版式（横版四格）。
//
// 版式存在 asset.imageLayout（个别子形象在 appearance.imageLayout），
// 值形如 turnaround / three-view / sheet；portrait 之类的单人版式不算。
func isTurnaroundAsset(asset map[string]any) bool {
	if asset == nil {
		return false
	}
	layout := strings.ToLower(str(asset["imageLayout"]))
	switch layout {
	case "turnaround", "three-view", "threeview", "sheet", "character-sheet":
		return true
	}
	return false
}

func (e *Executor) executeSpeech(ctx context.Context, project, input map[string]any) (map[string]any, error) {
	// 对齐原版 index.mjs 入队字段：speechText（不是 text）、voiceId、speed。
	text, _ := input["speechText"].(string)
	voice, _ := input["voiceId"].(string)
	speed := float64(1)
	if v, ok := input["speed"].(float64); ok && v > 0 {
		speed = v
	}
	pitch, _ := input["pitch"].(float64)
	if text == "" {
		return nil, fmt.Errorf("合成文本不能为空")
	}
	if len([]rune(text)) > 1000 {
		return nil, fmt.Errorf("配音文字不能超过 1000 个字符")
	}
	if provider.IsSeedAudioModel(e.cfg().SpeechModel) && input["preview"] == true && str(input["assetId"]) != "" {
		return e.generateSeedAudioCharacter(ctx, findAsset(project, str(input["assetId"])), "", text, speed, pitch, provider.SeedAudioReferences{}, true)
	}
	return provider.GenerateSpeech(ctx, e.Client, e.cfg(), e.FFmpeg, e.MediaDir, text, voice, speed, pitch)
}

func (e *Executor) executeVideo(ctx context.Context, project, episode, input map[string]any) (map[string]any, error) {
	shotID := VideoShotID(input)
	if shotID == "" {
		return nil, fmt.Errorf("分镜编号缺失，请刷新页面后重试；若仍失败请重新生成分镜")
	}
	shot := workerFindShot(episode, shotID)
	if shot == nil {
		return nil, fmt.Errorf("分镜不存在")
	}
	// resume：上次失败时留下的服务商任务快照。有它就接着轮询/下载，
	// 不重新提交 —— 否则同一个镜头每次都再收一次费。
	opts := provider.VideoOptions{
		Resume:    input["remoteTask"],
		OnCreated: e.notifyRemote,
	}
	// 分段视频：把段内镜头拼成一条带时间轴的脚本，由段首镜决定生成设置。
	if segID, ok := input["segmentId"].(string); ok && segID != "" {
		group := workerSegmentGroup(episode, segID)
		if len(group) == 0 {
			return nil, fmt.Errorf("视频分段不存在或起始镜头不一致")
		}
		target := workerSegmentTargetFor(project, episode, shot, group, e.cfg())
		// 有人声要由配音接管时，模型必须照常出声演说话（口型来源），
		// 绑定角色的嗓子在混音阶段替换，见 provider/videovoice.go。
		provider.ApplyVoiceSource(project, episode, target)
		res, err := provider.GenerateVideo(ctx, e.Client, e.cfg(), e.FFmpeg, e.MediaDir, project, target, opts)
		if err != nil {
			return nil, err
		}
		// 把执行时的段内镜头 id 一并带回 finish：
		// 任务跑完时项目可能又被改过（加镜头 / 重新分段），
		// 写回阶段据此仍能落到当时的镜头上，不会因为「找不到当前分段」把已出片的任务判失败。
		ids := make([]string, 0, len(group))
		for _, s := range group {
			if id, ok := s["id"].(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
		res["segmentShotIds"] = ids
		// 被剔除的台词要有人念：按角色绑定音色补 TTS，并出一份带配音的预览副本。
		attachAutoDubbing(ctx, e, project, episode, target, res)
		return res, nil
	}
	// 单镜头：完整走 shot 结构，支持参考图/首帧/尾帧/参考视频四种模式。
	//
	// 人声来源先判一次：台词说话人绑了音色的镜头，模型不许自己出声
	// （否则成片里是模型编的嗓子，和角色绑定音色完全无关）。
	shot = cloneMap(shot)
	shot["generation"] = cloneMap(provider.ShotVideoSettings(project, episode, shot))
	provider.ApplyVoiceSource(project, episode, shot)
	res, err := provider.GenerateVideo(ctx, e.Client, e.cfg(), e.FFmpeg, e.MediaDir, project, shot, opts)
	if err != nil {
		return nil, err
	}
	attachAutoDubbing(ctx, e, project, episode, shot, res)
	return res, nil
}

// VideoShotID 返回视频任务读取生成设置的镜头。分段任务始终用段首镜。
func VideoShotID(input map[string]any) string {
	if id := strVal(input["segmentId"]); id != "" {
		return id
	}
	return strVal(input["shotId"])
}

// narrationReady 判断一个镜头上的旁白是否「可以发出去」：
// 必须是启用状态、且音频已经合成好（有 url）。只填了文字还没点生成的，
// 视频请求侧会跳过它 —— 这里用同一套判据，避免两处理解不一致。
func narrationReady(shot map[string]any) bool {
	m, _ := shot["narration"].(map[string]any)
	if m == nil {
		return false
	}
	if v, ok := m["enabled"].(bool); ok && !v {
		return false
	}
	url, _ := m["url"].(string)
	return url != ""
}

// attachAutoDubbing 把自动配音结果挂到任务结果上（失败静默：视频已经成功）。
func attachAutoDubbing(ctx context.Context, e *Executor, project, episode, target, res map[string]any) {
	if res == nil {
		return
	}
	video, _ := res["video"].(string)
	if auto := e.autoDubbing(ctx, project, episode, target, video); auto != nil {
		res["autoDubbing"] = auto
	}
}

// workerSegmentGroup 对齐前端 segmentGroups().find(g => g.id === segmentId)。
//
// 必须**完整复刻前端的切段算法**，不能只查 episode.videoSegments：
//  1. 采信保存的分段（id 必须存在、不能重复占用、必须连续）；
//  2. 没被任何分段覆盖的镜头（典型场景：用户刚「添加镜头」，还没去分段编排里分组）
//     自己就是一段。
//
// 早先的实现只有第 1 步，于是新加的镜头在这里查不到分组 → 返回 nil →
// 上层报「视频分段不存在或起始镜头不一致」，用户以为「加了镜头却生成不出来 /
// 成片里没有我加的内容」。
func workerSegmentGroup(episode map[string]any, segmentID string) []map[string]any {
	byID, segments := workerSegmentLayout(episode)
	for _, ids := range segments {
		if ids[0] != segmentID {
			continue
		}
		group := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			if sm := byID[id]; sm != nil {
				group = append(group, sm)
			}
		}
		return group
	}
	return nil
}

// SegmentIDForShot 返回包含该镜头的分段 id（段 id = 段内首镜 id）。
//
// 单个镜头被「分段」后，真正发给视频模型的是一条**整段**的提示词，
// 只预览这一个镜头的单镜提示词会和实际生成完全不是一回事。
// 找不到所属分段（或该镜头孤成一镜未存分段）时返回空串。
func SegmentIDForShot(episode map[string]any, shotID string) string {
	_, segments := workerSegmentLayout(episode)
	for _, ids := range segments {
		for _, id := range ids {
			if id == shotID {
				return ids[0]
			}
		}
	}
	return ""
}

// SegmentShotIDs 返回分段内的镜头 id 列表（顺序即段内顺序）。
func SegmentShotIDs(episode map[string]any, segmentID string) []string {
	_, segments := workerSegmentLayout(episode)
	for _, ids := range segments {
		if ids[0] == segmentID {
			return ids
		}
	}
	return nil
}

// workerSegmentLayout 是切段算法的唯一实现：返回「镜头 id → 镜头 map」与
// 「按顺序切好的分段（每组是一串连续镜头 id）」。
//
// workerSegmentGroup / SegmentIDForShot / SegmentShotIDs 全部走它，
// 保证「生成时按哪一段算」和「预览时按哪一段算」永远是同一套切法。
func workerSegmentLayout(episode map[string]any) (map[string]map[string]any, [][]string) {
	shots, _ := episode["shots"].([]any)
	byID := map[string]map[string]any{}
	var order []string
	pos := map[string]int{}
	for _, s := range shots {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		id, _ := sm["id"].(string)
		if id == "" {
			continue
		}
		// pos 只记**首次出现**的位置，但 order 必须把重复 id 的镜头也留下。
		//
		// 早先这里对有重复 id 的镜头直接 `continue` 跳过，于是「扫哪些镜头」
		// 这一层就和前端 shots 数组对不上了：同一份脏数据（13 个重复 id 镜头）
		// 前端切出 42 段、后端切出 29 段，用户界面上看到的分段和实际提交的
		// 完全不是同一批。现在按前端的 shots 数组逐个走，pos 用 findIndex
		// 语义（首个命中），两边切段步长才真正一致。
		if _, exists := pos[id]; !exists {
			pos[id] = len(order)
			byID[id] = sm
		}
		order = append(order, id)
	}
	if len(order) == 0 {
		return byID, nil
	}

	// 第 1 步：校验并收下保存的分段。
	valid := map[string][]string{}
	used := map[string]bool{}
	if saved, ok := episode["videoSegments"].([]any); ok {
		for _, seg := range saved {
			idsRaw, ok := seg.([]any)
			if !ok {
				continue
			}
			var ids []string
			for _, raw := range idsRaw {
				sid, _ := raw.(string)
				if _, exists := pos[sid]; exists {
					ids = append(ids, sid)
				}
			}
			if len(ids) == 0 {
				continue
			}
			// 段内 id 有重复就整段作废（对齐前端 segmentGroups 的同一条判据）。
			// 重复 id 的分段 [a,a,a,a] 连续性校验本来也会失败，这里显式写出来，
			// 免得以后有人放宽连续性时又把这种脏分组放进去 —— 那会让段时长
			// 变成 N 倍假值（3s×4=12s），再被服务商按「4–15 秒」打回。
			dup := false
			seen := map[string]bool{}
			for _, id := range ids {
				if seen[id] {
					dup = true
					break
				}
				seen[id] = true
			}
			if dup {
				continue
			}
			shared := false
			for _, id := range ids {
				if used[id] {
					shared = true
					break
				}
			}
			if shared {
				continue
			}
			start := pos[ids[0]]
			contiguous := true
			for i, id := range ids {
				if pos[id] != start+i {
					contiguous = false
					break
				}
			}
			if !contiguous {
				continue
			}
			valid[ids[0]] = ids
			for _, id := range ids {
				used[id] = true
			}
		}
	}

	// 第 2 步：与前端同样地按顺序切段。
	var segments [][]string
	for i := 0; i < len(order); {
		startID := order[i]
		ids := valid[startID]
		if len(ids) == 0 {
			ids = []string{startID}
		}
		segments = append(segments, ids)
		i += len(ids)
	}
	return byID, segments
}

func round3Exec(n float64) float64 {
	return math.Round(n*1000) / 1000
}

// workerSegmentTarget 对齐 segment-core.js 的 segmentTarget(episode,input,config,project)。
//
// 早先的分段分支有三处致命偏差，导致「分段视频里有台词但一句都不念」：
//  1. 只把段内脚本塞进 target["description"]，然后 target["dialogue"]=""、没有
//     segmentPlan / segmentShots —— 提示词走的是单镜头分支，stagingPrompt 看不到
//     段内时间轴，逐句对白整段丢失，最后渲染成「无对白。」。
//  2. generation 里写死 audio:false，模型被明确要求不生成声音。
//  3. 没带 referenceAssetIds / appearanceSelections，人物造型无从约束。
//
// 现在按原版原样产出：segmentPlan + segmentShots（每个子镜头保留 description /
// dialogue / camera / duration / staging 等），dialogue 置空（台词已经逐句写进
// 子镜头），duration 取段总和，generation 默认 audio:true。
//
// 与原版的两处有意放宽（都会把「能生成」变成「不许生成」，不值得照抄）：
//   - 同段换造型 / 参考形象 >8 项：原版 fail，这里不拦，交给下游参考图接口报错。
//   - 分段脚本超过 3800 字：原版 fail，这里截断在提示词长度校验处统一处理。
func workerSegmentTarget(episode, first map[string]any, group []map[string]any, cfg *provider.Config) map[string]any {
	return workerSegmentTargetFor(nil, episode, first, group, cfg)
}

// workerSegmentTargetFor 是带项目的版本：绑了音色角色的台词不进提示词。
//
// 分段脚本自己拼一份「镜头N（a–b秒）…；对白：X：…」，与 stagingPrompt 是两条路，
// 只在 staging 里剔台词（dropBoundCues）会漏掉这一份 —— 模型照样看得到林晚那句，
// 只是它未必念（实测 15 秒里只念了第一句），用户听到的就是「她没说话」。
// stagedSpeechPresent 该镜头在「出场安排」里有没有逐句台词行。
//
// 有的话，台词由 provider 的时间轴负责写进提示词（带秒、带说话人、带画内/画外），
// 分段脚本不能再重复一遍，否则模型会重读同一句。
func stagedSpeechPresent(shot map[string]any) bool {
	st, _ := shot["staging"].(map[string]any)
	if st == nil {
		return false
	}
	rows, _ := st["speech"].([]any)
	return len(rows) > 0
}

func workerSegmentTargetFor(project, episode, first map[string]any, group []map[string]any, cfg *provider.Config) map[string]any {
	target := cloneMap(first)

	// 旁白配置：段首镜优先，其次段内任意一镜。
	//
	// 观众听到的是整段一条旁白，用户配的时候也只会配一次；但工作台的
	// 「旁白配置」按钮作用于**当前选中的镜头**，换过镜头之后配置可能落在
	// 段中间某一镜上。只读段首镜会让「我明明配了，生成出来却没有旁白」。
	if !narrationReady(target) {
		for _, s := range group {
			if narrationReady(s) {
				target["narration"] = s["narration"]
				break
			}
		}
	}

	// segmentShots：段内每个子镜头只保留原版白名单字段，避免把 video/export 等
	// 整片时间轴相关的东西带进分段请求。
	keepFields := []string{"id", "description", "dialogue", "camera", "duration",
		"staging", "assetIds", "referenceAssetIds", "assetAssociations", "appearanceSelections",
		"direction", "continuity", "image", "lastFrame", "generation", "sceneCell", "stagingFusion"}
	segShots := make([]any, 0, len(group))
	for _, s := range group {
		sub := make(map[string]any, len(keepFields))
		for _, k := range keepFields {
			if v, ok := s[k]; ok && v != nil {
				sub[k] = v
			}
		}
		segShots = append(segShots, sub)
	}

	// 段内脚本（保留给前端 .segment-script 展示与排查日志用；提示词另走
	// stagingPrompt，逐秒时间轴与逐句对白从 segmentShots 生成）。
	var sb strings.Builder
	sb.WriteString("按以下时间顺序生成连贯的多镜头视频，人物、服装、道具和灯光保持一致。每个镜头按标注时间切换，不增加片头、黑场或文字。\n")
	at := 0.0
	for i, s := range group {
		sd, _ := s["description"].(string)
		sc, _ := s["camera"].(string)
		start := round3Exec(at)
		at = round3Exec(at + floatOf(s["duration"]))
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(fmt.Sprintf("镜头%d（%s–%s秒），%s：%s", i+1, trimZero(start), trimZero(at), sc, sd))
		// 台词只能出现一次。
		//
		// stagingPrompt 的时间轴（provider/staging.go）已经逐句写了「第几秒、谁、
		// 画内/画外、说什么」。脚本里再写一遍「对白：林晚：戒指还你」，模型就把
		// 同一句念两遍 —— 2026-11-19 实测原片 9.38s 与 11.28s 各念了一遍
		// 「戒指还你」，用户听到的就是重复台词。这里只在该镜头没有出场安排的
		// 台词行时兜底（纯手工镜头、staging 缺失的情况）。
		dl := provider.ModelDialogueLines(project, s)
		if dl != "" && !stagedSpeechPresent(s) {
			sb.WriteString("；对白：" + dl)
		}
	}

	target["description"] = sb.String()
	target["dialogue"] = ""
	target["duration"] = round3Exec(at)

	// 段内资产并集 + 造型并集（对齐原版 references / appearanceSelections 合并）。
	//
	// references 必须用 resolvedAssetIds 的完整三级回退链
	// （referenceAssetIds → assetAssociations.ids → assetIds）。
	//
	// 2026-11-14 用户投诉「分段视频和参考图不一样」，真正的技术根因就在这里：
	// 早先只认 referenceAssetIds 和 assetAssociations，漏掉了 assetIds。
	// 而 AI 自动编排出来的镜头**只有 assetIds**（referenceAssetIds 是 undefined），
	// 于是段内从第 2 个镜头起的出场人物/道具/场景全都没进参考图列表 ——
	// 提示词里写着「林默（参考图1）」，请求体里却只有第 1 个镜头的参考图，
	// 模型只能照着文字凭空画一个人，成片自然和参考图不像。
	// 实测该项目的 231 种分段组合里，有 917 次出场资产拿不到参考图。
	refSeen := map[string]bool{}
	var refIDs []any
	addRef := func(id string) {
		if id != "" && !refSeen[id] {
			refSeen[id] = true
			refIDs = append(refIDs, id)
		}
	}
	kindByID := map[string]string{}
	for _, a := range assetsOfWorker(project) {
		kindByID[strOfNode(a, "id")] = strOfNode(a, "kind")
	}
	charIDs := map[string]bool{}
	var sceneViews []any
	seenViews := map[string]bool{}
	for _, s := range group {
		views, _ := s["sceneViews"].([]any)
		cell, _ := s["sceneCell"].(map[string]any)
		if strOfNode(cell, "url") != "" || s["stagingFusion"] != nil {
			views = nil
		}
		for _, raw := range views {
			url := strVal(raw)
			if url != "" && !seenViews[url] {
				seenViews[url] = true
				sceneViews = append(sceneViews, url)
			}
		}
		// resolvedAssetIDs 只读 shot 自身的字段，不依赖 project（与原版一致）。
		for _, id := range provider.ResolvedAssetIDs(nil, s) {
			addRef(id)
			if kindByID[id] == "character" {
				charIDs[id] = true
			}
		}
		if sels, ok := s["appearanceSelections"].(map[string]any); ok {
			for id := range sels {
				if kindByID[id] == "character" {
					charIDs[id] = true
				}
			}
		}
	}
	// 一段只能有一套造型：段内逐镜打分后取总分最高的那一套。
	// 早先是「第一个镜头选了谁就用谁」，咖啡馆这种多镜同场戏里只要第 1 镜
	// 选错（模型经常默认初始造型），整段都会跟着穿错；不同段又各错各的，
	// 用户看到的就是衣服/发型跨段乱变。
	looks := make(map[string]any)
	for id := range charIDs {
		if look := provider.BestLookForShots(project, group, id); look != "" {
			looks[id] = look
		}
	}
	if len(refIDs) > 0 {
		target["referenceAssetIds"] = refIDs
	}
	if len(sceneViews) > 0 {
		target["sceneViews"] = sceneViews
	} else {
		delete(target, "sceneViews")
	}
	mergedLooks := map[string]any{}
	if sels, ok := target["appearanceSelections"].(map[string]any); ok {
		for k, v := range sels {
			mergedLooks[k] = v
		}
	}
	for k, v := range looks {
		mergedLooks[k] = v
	}
	if len(mergedLooks) > 0 {
		target["appearanceSelections"] = mergedLooks
	}
	// segmentShots 里的造型也同步成同一套：后续任何按子镜头读造型的路径
	// （提示词、诊断、导出）都不会再各拿一份旧值。
	for _, raw := range segShots {
		sub, _ := raw.(map[string]any)
		if sub == nil {
			continue
		}
		sels, _ := sub["appearanceSelections"].(map[string]any)
		copySels := map[string]any{}
		for k, v := range sels {
			copySels[k] = v
		}
		for id, look := range looks {
			if _, ok := copySels[id]; ok {
				copySels[id] = look
			}
		}
		if len(copySels) > 0 {
			sub["appearanceSelections"] = copySels
		}
	}

	// 尾帧取段内最后一个镜头的（对齐原版 last.lastFrame）。
	if lf, ok := group[len(group)-1]["lastFrame"].(string); ok && lf != "" {
		target["lastFrame"] = lf
	} else {
		delete(target, "lastFrame")
	}

	target["segmentPlan"] = true
	target["segmentShots"] = segShots
	delete(target, "staging")
	delete(target, "sceneCell")
	delete(target, "stagingFusion")

	// 相邻分段的镜头 id：本段描述里没写地点时，provider 用它推「还在同一个场景」。
	//
	// 分段 id 的约定就是段首镜头 id（见 workerSegmentLayout），所以直接取 first["id"]。
	// 不在这里算、而让 provider 自己重算分段的话，就会多出第二套切段算法 ——
	// 那是反复踩过的坑（前端/后端各一套，段时长与参考图并集全对不上）。
	if segID := strVal(first["id"]); segID != "" {
		prev, next := AdjacentSegmentShotIDs(episode, segID)
		if len(prev) > 0 {
			ids := make([]any, 0, len(prev))
			for _, id := range prev {
				ids = append(ids, id)
			}
			target["prevSegmentShotIds"] = ids
		}
		if len(next) > 0 {
			ids := make([]any, 0, len(next))
			for _, id := range next {
				ids = append(ids, id)
			}
			target["nextSegmentShotIds"] = ids
		}
	}

	// generation：默认 {model, resolution, mode:'auto', audio:true}，首镜 generation 覆盖。
	// 对应原版 segmentTarget 的
	//   generation:{model:config.videoModel,resolution:config.videoResolution,mode:'auto',audio:true,...first.generation}
	//
	// mode 必须是 auto，不能写死 text：videoRequest 里 mode==='text' 的分支
	// **一个 image_url 都不加**，参考图整包丢失，提示词也退回「角色与场景设定（文字）」。
	// 用户看到的就是「镜头里明明挂了主角/场景参考图，生成出来的人跟参考图完全不搭边」。
	// 早期这里还写死过 {"mode":"text","audio":false}，那是「有台词却不念」的另一个成因。
	gen := map[string]any{}
	gen["mode"] = "auto"
	gen["audio"] = true
	for k, v := range provider.ShotVideoSettings(project, episode, first) {
		if v != nil {
			gen[k] = v
		}
	}
	if cfg != nil {
		model, resolution := provider.ResolveVideoSelection(gen, cfg)
		gen["model"] = model
		gen["resolution"] = resolution
	}
	target["generation"] = gen
	return target
}

// SegmentTargetForPrompt 给「提示词预览」用：按 segmentId 复原分段合成镜头 target。
//
// 必须复用 executeVideo 的同一条路径（workerSegmentGroup + workerSegmentTarget），
// 否则预览看到的是单镜头提示词、实际生成走的是分段提示词，两套完全不同的文本。
// 返回 target 与子镜头数量；segmentId 为空或找不到时返回单镜头 shot 本身。
func SegmentTargetForPrompt(project, episode map[string]any, shotID, segmentID string, cfg *provider.Config) (map[string]any, int) {
	shot := workerFindShot(episode, shotID)
	if shot == nil {
		return nil, 0
	}
	if segmentID == "" {
		shot = cloneMap(shot)
		shot["generation"] = cloneMap(provider.ShotVideoSettings(project, episode, shot))
		provider.ApplyVoiceSource(project, episode, shot)
		return shot, 0
	}
	group := workerSegmentGroup(episode, segmentID)
	if len(group) == 0 {
		shot = cloneMap(shot)
		shot["generation"] = cloneMap(provider.ShotVideoSettings(project, episode, shot))
		provider.ApplyVoiceSource(project, episode, shot)
		return shot, 0
	}
	target := workerSegmentTargetFor(project, episode, shot, group, cfg)
	// 预览必须和实际生成一致：人声来源也会改提示词（audio:false 会追加「本次关闭生成声音」）。
	provider.ApplyVoiceSource(project, episode, target)
	return target, len(group)
}

// AdjacentSegmentShotIDs 返回本段前、后相邻分段的镜头 id。
//
// 用途：本段描述里完全没写地点（「Umu狂喜，急忙磕头谢恩」这种连续动作镜头）时，
// provider 可以从相邻段推「还在同一个地方」—— 否则整段没有场景图，
// 模型只能凭空编一个房间。
//
// 前后必须分开返回：只有两侧指向同一个场景才敢采用；两侧不一致说明这里正是换场处。
func AdjacentSegmentShotIDs(episode map[string]any, segmentID string) (prev, next []string) {
	_, segments := workerSegmentLayout(episode)
	for i, ids := range segments {
		if len(ids) == 0 || ids[0] != segmentID {
			continue
		}
		if i > 0 {
			prev = append(prev, segments[i-1]...)
		}
		if i+1 < len(segments) {
			next = append(next, segments[i+1]...)
		}
		return prev, next
	}
	return nil, nil
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// trimZero 去掉浮点尾部 0（5 → "5"，5.5 → "5.5"），贴近 JS Number→String。
func trimZero(n float64) string {
	s := strconv.FormatFloat(n, 'f', -1, 64)
	return s
}

// executeSubtitleAlign 对齐原 worker.mjs 的 subtitle-align 分支：
// 调 AnalyzeSubtitles 做本地 faster-whisper 人声识别。
func (e *Executor) executeSubtitleAlign(ctx context.Context, episode, input map[string]any) (map[string]any, error) {
	language, _ := input["language"].(string)
	if segmentID, _ := input["segmentId"].(string); segmentID != "" {
		group := workerSegmentGroup(episode, segmentID)
		if len(group) == 0 {
			return nil, fmt.Errorf("视频分段不存在")
		}
		results := map[string]any{}
		recognized := false
		for _, shot := range group {
			video, _ := shot["video"].(string)
			if !provider.IsLocalMediaVideo(video) {
				continue
			}
			analysis, err := provider.AnalyzeSubtitles(ctx, e.cfg(), e.FFmpeg, e.MediaDir, shot, language)
			if err == provider.ErrNoSubtitleSpeech {
				results[strOfNode(shot, "id")] = nil
				continue
			}
			if err != nil {
				return nil, err
			}
			results[strOfNode(shot, "id")] = analysis
			recognized = true
		}
		if !recognized {
			return nil, provider.ErrNoSubtitleSpeech
		}
		return map[string]any{"shots": results}, nil
	}
	shotID, _ := input["shotId"].(string)
	shot := workerFindShot(episode, shotID)
	if shot == nil {
		return nil, fmt.Errorf("分镜不存在")
	}
	return provider.AnalyzeSubtitles(ctx, e.cfg(), e.FFmpeg, e.MediaDir, shot, language)
}

// executeRender 对齐原 worker.mjs renderEpisode：本集镜头按时长/转场/
// 配音/音乐/字幕合成成片。具体实现在 internal/render（map 形态，
// 因 handler→worker 循环依赖无法复用 handler 的 domain 版）。
func (e *Executor) executeRender(ctx context.Context, project, episode, input map[string]any) (map[string]any, error) {
	if episode == nil {
		return nil, fmt.Errorf("分集不存在")
	}
	return render.RenderEpisode(ctx, project, episode, e.MediaDir, e.FFmpeg, e.FFprobe)
}

func imageKindOf(kind string) string {
	if kind == "shot-image" {
		return "shot"
	}
	return "character"
}

// ---------- domain map → provider 文本结构 ----------

func toTextProject(project map[string]any) provider.TextProject {
	tp := provider.TextProject{}
	tp.ID, _ = project["id"].(string)
	tp.Title, _ = project["title"].(string)
	tp.Prompt, _ = project["prompt"].(string)
	tp.InputMode, _ = project["inputMode"].(string)
	tp.CreationMode, _ = project["creationMode"].(string)
	tp.Language, _ = project["language"].(string)
	tp.Style, _ = project["style"].(string)
	tp.Ratio, _ = project["ratio"].(string)
	tp.Duration = intOf(project["duration"])
	tp.EpisodeCount = intOf(project["episodeCount"])
	tp.Outline, _ = project["outline"].(string)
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
				ta := provider.TextAsset{}
				ta.ID, _ = am["id"].(string)
				ta.Name, _ = am["name"].(string)
				ta.Kind, _ = am["kind"].(string)
				ta.Description, _ = am["description"].(string)
				ta.Archived, _ = am["archived"].(bool)
				// 造型必须一起传下去：多集识别时模型靠「已有哪些造型」决定是复用还是新增。
				if looks, ok := am["appearances"].([]any); ok {
					for _, l := range looks {
						lm, _ := l.(map[string]any)
						if lm == nil {
							continue
						}
						ta.Appearances = append(ta.Appearances, provider.TextAppearance{
							ID:          str(lm["id"]),
							Name:        str(lm["name"]),
							Description: str(lm["description"]),
						})
					}
				}
				tp.Assets = append(tp.Assets, ta)
			}
		}
	}
	if tp.EpisodeCount == 0 {
		tp.EpisodeCount = len(tp.Episodes)
	}
	return tp
}

func toTextEpisode(episode map[string]any) provider.TextEpisode {
	te := provider.TextEpisode{}
	te.ID, _ = episode["id"].(string)
	te.Title, _ = episode["title"].(string)
	te.Script, _ = episode["script"].(string)
	if shots, ok := episode["shots"].([]any); ok {
		for _, s := range shots {
			if sm, ok := s.(map[string]any); ok {
				ts := provider.TextShot{}
				ts.ID, _ = sm["id"].(string)
				ts.Description, _ = sm["description"].(string)
				ts.Dialogue, _ = sm["dialogue"].(string)
				ts.Camera, _ = sm["camera"].(string)
				ts.Duration = floatOf(sm["duration"])
				te.Shots = append(te.Shots, ts)
			}
		}
	}
	return te
}

func workerFindEpisode(project map[string]any, id string) map[string]any {
	if id == "" {
		return nil
	}
	eps, _ := project["episodes"].([]any)
	for _, e := range eps {
		if em, ok := e.(map[string]any); ok && em["id"] == id {
			return em
		}
	}
	return nil
}

// FindEpisodeForPrompt 导出 workerFindEpisode：handler 的提示词预览需要
// 用**同一份 map 结构**（json tag 口径）来调分段/提示词，不能自己再拼一份。
func FindEpisodeForPrompt(project map[string]any, id string) map[string]any {
	return workerFindEpisode(project, id)
}

func workerFindShot(episode map[string]any, id string) map[string]any {
	if episode == nil || id == "" {
		return nil
	}
	shots, _ := episode["shots"].([]any)
	for _, s := range shots {
		if sm, ok := s.(map[string]any); ok && sm["id"] == id {
			return sm
		}
	}
	return nil
}

func workerFindAsset(project map[string]any, id string) map[string]any {
	assets, _ := project["assets"].([]any)
	for _, a := range assets {
		if am, ok := a.(map[string]any); ok && am["id"] == id {
			return am
		}
	}
	return nil
}

// workerLookName 返回资产指定造型的名字，找不到返回空串。
func workerLookName(asset map[string]any, lookID string) string {
	looks, _ := asset["appearances"].([]any)
	for _, l := range looks {
		if lm, ok := l.(map[string]any); ok && str(lm["id"]) == lookID {
			return str(lm["name"])
		}
	}
	return ""
}

// workerWithLook 复制一份资产并把 activeAppearanceId 指向指定造型，
// 对齐原版 imageTargetAsset：{...value, activeAppearanceId: id}。
// 不复制会污染项目里正在用的资产对象（生成中途改了用户数据）。
func workerWithLook(asset map[string]any, lookID string) map[string]any {
	out := make(map[string]any, len(asset)+1)
	for k, v := range asset {
		out[k] = v
	}
	out["activeAppearanceId"] = lookID
	return out
}

func floatOf(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

// boolFlag 读任务输入里的布尔开关。
//
// 任务 input 是从 JSON 反序列化来的（bool），但批次 target 展开、测试构造、
// 以及 handler 侧偶尔会用字符串 "true" 传，所以两种都认。
func boolFlag(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	case float64:
		return t != 0
	}
	return false
}
