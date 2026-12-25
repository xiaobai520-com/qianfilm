package domain

import "time"

// Project 项目实体。原项目把整个项目存成一行 JSON（projects.data），
// 结构变更不需要 DDL。迁移到 MySQL 后保留同样的 Data JSON 列，
// 但另外抽出高频查询字段单独建列，避免每次列表都要反序列化全量 JSON。
type Project struct {
	ID                      string `json:"id"`
	Title                   string `json:"title"`
	Prompt                  string `json:"prompt"`
	InputMode               string `json:"inputMode"` // idea | novel | adapt | script
	Style                   string `json:"style"`
	SceneGridCount          int    `json:"sceneGridCount,omitempty"`
	SceneImageTemplateID    string `json:"sceneImageTemplateId,omitempty"`
	SceneImageTemplateName  string `json:"sceneImageTemplateName,omitempty"`
	CharacterTemplateID     string `json:"characterTemplateId,omitempty"`
	CharacterTemplateName   string `json:"characterTemplateName,omitempty"`
	CharacterTemplatePrompt string `json:"characterTemplatePrompt,omitempty"`
	CreationMode            string `json:"creationMode"` // whole | episodic | canvas
	TextModel               string `json:"textModel,omitempty"`
	ImageModel              string `json:"imageModel,omitempty"`
	VideoModel              string `json:"videoModel,omitempty"`
	Language                string `json:"language"`
	Ratio                   string `json:"ratio"`
	Duration                int    `json:"duration"`
	EpisodeCount            int    `json:"episodeCount"`
	Outline                 string `json:"outline"`
	// OutlineAnalysis 提炼故事概要的结果（summary 任务写回）。
	// 原项目 p.outlineAnalysis = {source, model, createdAt}，用于判断「剧本已修改，请重新提炼」。
	OutlineAnalysis any `json:"outlineAnalysis,omitempty"`
	// CoverImage 项目封面（原项目 p.coverImage）。没有时列表页退到首个有图的资产。
	CoverImage       string                   `json:"coverImage,omitempty"`
	OutlineConfirmed bool                     `json:"outlineConfirmed"`
	Episodes         []Episode                `json:"episodes"`
	Canvas           *Canvas                  `json:"canvas,omitempty"`
	EpisodeMerges    map[string]*EpisodeMerge `json:"episodeMerges,omitempty"`
	Assets           []Asset                  `json:"assets"`
	// TextDrafts AI 创作建议（rewrite 任务产出，最多保留 5 份）。
	TextDrafts []any `json:"textDrafts,omitempty"`
	// OriginalScript 全项目原文快照（inputMode=script 时）。
	OriginalScript any       `json:"originalScript,omitempty"`
	Revision       int64     `json:"revision"`
	Archived       bool      `json:"archived"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

const DefaultSceneGridCount = 9
const SingleSceneImage = 1

const EpisodeMergeTimelineID = "episode-merge-timeline"
const EpisodeMergeJob = "episode-merge"
const EpisodeMergePrefix = "merge-"

type EpisodeMerge struct {
	ID             string  `json:"id"`
	Revision       int64   `json:"revision"`
	Board          Canvas  `json:"board"`
	Export         *Export `json:"export,omitempty"`
	ExportRevision int64   `json:"exportRevision,omitempty"`
	ExportRatio    string  `json:"exportRatio,omitempty"`
	Skipped        int     `json:"skipped"`
}

func ValidSceneGridCount(count int) bool {
	return count == SingleSceneImage || count == 6 || count == DefaultSceneGridCount || count == 12
}

func IsOneClickCreationMode(mode string) bool { return mode == "whole" || mode == "episodic" }

// Episode 分集。stage 0-4 对应大纲/剧本/资产/镜头/导出。
type Episode struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Script          string   `json:"script"`
	ScriptConfirmed bool     `json:"scriptConfirmed"`
	AssetsConfirmed bool     `json:"assetsConfirmed"`
	AssetIDs        []string `json:"assetIds"`
	ManualAssetIDs  []string `json:"manualAssetIds,omitempty"`
	// RecognizedAssetIDs is the result for the current script, before adding any shot references.
	RecognizedAssetIDs *[]string `json:"recognizedAssetIds,omitempty"`
	// UsedAssetIDs is populated on project responses. A non-nil empty list means this episode has no assets in use.
	UsedAssetIDs *[]string `json:"usedAssetIds,omitempty"`
	Shots        []Shot    `json:"shots"`
	// VideoSegments 分段起点划分：每个元素是一段里连续镜头的 id 列表。
	// 缺它 segmentGroups() 就退化成「一镜一段」，分段标题和按钮全都对不上。
	VideoSegments         []ShotIDs              `json:"videoSegments,omitempty"`
	PreviousSegmentVideos []PreviousSegmentVideo `json:"previousSegmentVideos,omitempty"`
	LastAssetReplacement  *ShotAssetReplacement  `json:"lastAssetReplacement,omitempty"`
	ShotTiming            *ShotTiming            `json:"shotTiming,omitempty"`
	Generation            map[string]any         `json:"generation,omitempty"`
	Export                *Export                `json:"export"`
	Dubbing               *Dubbing               `json:"dubbing,omitempty"`
	SubtitleAnalysis      any                    `json:"subtitleAnalysis,omitempty"`
	Summary               string                 `json:"summary,omitempty"`
	// OriginalScript 原文快照（inputMode=script 时保存的原始剧本）。
	OriginalScript any `json:"originalScript,omitempty"`
	// NarrationVoice 旁白音色 {voiceId,speed}。
	NarrationVoice any `json:"narrationVoice,omitempty"`
	// Delivery 导出设置（分辨率/字幕样式/配音音乐轨），open 结构。
	Delivery any `json:"delivery,omitempty"`
	// RemovedAssetIds 本集曾移除的资产，供「恢复资产」使用。
	RemovedAssetIDs []string `json:"removedAssetIds,omitempty"`
}

type PreviousSegmentVideo struct {
	URL        string `json:"url"`
	Segment    int    `json:"segment"`
	ArchivedAt string `json:"archivedAt"`
}

// ShotAssetReplacement points to the two project revisions used for a targeted undo.
type ShotAssetReplacement struct {
	Revision      int64    `json:"revision"`
	FromAssetID   string   `json:"fromAssetId"`
	ToAssetID     string   `json:"toAssetId"`
	ShotIDs       []string `json:"shotIds"`
	AffectedShots int      `json:"affectedShots"`
}

func (e *Episode) SetScript(script string) {
	if e.Script == script {
		return
	}
	e.Script = script
	e.ScriptConfirmed = false
	e.AssetsConfirmed = false
	e.RecognizedAssetIDs = nil
	e.Export = nil
}

// ShotIDs 用于 videoSegments 这种「数组的数组」。
type ShotIDs []string

// Shot 镜头。原项目的镜头既承载描述也承载生成结果版本。
type Shot struct {
	ID          string `json:"id"`
	Index       int    `json:"index"`
	Description string `json:"description"`
	Dialogue    string `json:"dialogue,omitempty"`
	Camera      string `json:"camera,omitempty"`
	// Duration 是秒，原项目允许 0.001 精度（编辑器 step="0.001"），
	// 用 int 会把 3.5 秒截成 3 秒，时间轴和字幕偏移全错。
	Duration float64  `json:"duration"`
	AssetIDs []string `json:"assetIds,omitempty"`
	// ReferenceAssetIDs 对应原项目的 shot.referenceAssetIds：
	// 有值时优先于 AssetIDs（见原 resolvedAssetIds），镜头用哪几个资产以它为准。
	ReferenceAssetIDs []string `json:"referenceAssetIds,omitempty"`
	References        []string `json:"references,omitempty"`
	// SceneViews 应用场景多视角参考图后写入的图片 URL。
	// 生成视频时由 selectedReferences() 作为额外参考图带上。
	SceneViews []string `json:"sceneViews,omitempty"`
	// SceneCell is the single grid cell used as this shot's staging background.
	SceneCell     *ShotSceneCell     `json:"sceneCell,omitempty"`
	StagingFusion *ShotStagingFusion `json:"stagingFusion,omitempty"`
	Segment       string             `json:"segment,omitempty"`
	// Video / Image 对齐原版 JSON：URL 字符串（worker.mjs 写回 '/media/xxx.mp4'），
	// 版本历史才用 MediaRef 数组。定义成对象会让 worker 写回的字符串
	// 在下一次反序列化时直接把项目打成 500。
	Video string `json:"video,omitempty"`
	// VideoSource 原项目用来区分 live/upload，出片后置 "live"。
	VideoSource string `json:"videoSource,omitempty"`
	// PreviewVideo 带配音的预览副本（worker/autodub.go 写）。
	//
	// 【必须声明】项目 JSON 每次读写都要过这个结构体，没声明的字段会在
	// 序列化时被静默丢掉：worker 明明产出了带配音的副本，用户一刷新/一改镜头，
	// previewVideo 就没了，播放器回落到原始片 —— 表现成「绑定的音色根本没生效」。
	// 与 domain.Export 缺字段是同一类坑。
	PreviewVideo string `json:"previewVideo,omitempty"`
	// SourceStart 分段视频里本镜头在视频内的起点秒数。
	SourceStart float64 `json:"sourceStart,omitempty"`
	// LastFrame / GeneratedLastFrame 首尾帧接续用的关键帧图。
	LastFrame          string     `json:"lastFrame,omitempty"`
	GeneratedLastFrame string     `json:"generatedLastFrame,omitempty"`
	Image              string     `json:"image,omitempty"`
	Versions           []MediaRef `json:"versions,omitempty"`
	VideoVersions      []MediaRef `json:"videoVersions,omitempty"`
	// Subtitle 对齐原版 subtitle-core.js 的 Cue 对象 {text,start,end,hidden}，
	// 不是 string——Cue 反序列化进 string 会把整集打成 500。
	Subtitle  any   `json:"subtitle,omitempty"`
	Subtitles []any `json:"subtitles,omitempty"`
	// SubtitleAnalysis 原声人声识别结果 {cues,source,model,language,createdAt}。
	// 挂在 shot 级（对齐 worker.mjs:290），不是 episode 级——缺它会让 worker
	// 写回的识别结果在 handler 反序列化时被静默丢弃，字幕「按原声识别」永远读不到。
	SubtitleAnalysis any    `json:"subtitleAnalysis,omitempty"`
	Status           string `json:"status,omitempty"`
	SegmentStatus    string `json:"segmentStatus,omitempty"`
	// Staging 出场安排（剧情时段/灯光/每个资产的出入场），渲染 .staging-summary。
	Staging *Staging `json:"staging,omitempty"`
	// AppearanceSelections 资产 id → 造型 id。同一角色换装后要选具体造型。
	AppearanceSelections map[string]string `json:"appearanceSelections,omitempty"`
	// ImageVersions 镜头分镜图版本列表（selectImage 用，对齐原 shot.imageVersions）。
	ImageVersions []MediaRef `json:"imageVersions,omitempty"`
	// Direction / Continuity 导演提示词与连续性设置，全 open 结构，
	// 原项目由 prompt-core/continuity-core 定义字段，这里不做强类型以免丢字段。
	Direction  map[string]any `json:"direction,omitempty"`
	Continuity map[string]any `json:"continuity,omitempty"`
	// Transition 与上一镜的转场。cut 是硬切，其余类型按 duration 计算时间轴重叠。
	Transition any `json:"transition,omitempty"`
	// ReferenceVideo 参考视频（URL 字符串）。
	ReferenceVideo any `json:"referenceVideo,omitempty"`
	// AssetAssociations AI 识别镜头资产结果的快照。
	AssetAssociations any `json:"assetAssociations,omitempty"`
	// Dubbing 镜头级配音 {enabled,originalVolume,lines[],needsReview,holdLastFrame}。
	Dubbing any `json:"dubbing,omitempty"`
	// Generation 镜头级生成设置（从分集设置传播而来）。
	Generation map[string]any `json:"generation,omitempty"`
	// Capture 截帧来源信息 {video,sourceTime}。
	Capture any `json:"capture,omitempty"`
	// Narration 旁白配置 {enabled,voiceId,speed,text,url,name,updatedAt}。
	//
	// url 是已经合成好的旁白音频（speech 任务写回）。enabled 且 url 非空时，
	// 生成视频会把这段音频作为 reference_audio 一起发给视频模型 ——
	// 让模型用这个嗓子把旁白念进成片，而不是我们后期再混一条音轨。
	// 字段必须在这里声明：Shot 是定长结构，没声明的字段保存时会被整个丢掉。
	Narration any `json:"narration,omitempty"`
}

type ShotSceneCell struct {
	AssetID string `json:"assetId"`
	GridURL string `json:"gridUrl"`
	Count   int    `json:"count"`
	Index   int    `json:"index"` // zero-based, row-major
	URL     string `json:"url"`   // cropped image, generated by the server
}

type ShotStagingFusion struct {
	AssetID        string         `json:"assetId"`
	Background     string         `json:"background"`
	URL            string         `json:"url"`
	Animated       bool           `json:"animated,omitempty"`
	CameraURL      string         `json:"cameraUrl,omitempty"`
	CameraAnimated bool           `json:"cameraAnimated,omitempty"`
	CameraCell     *ShotSceneCell `json:"cameraCell,omitempty"`
	Signature      string         `json:"signature"`
}

type SceneOverhead struct {
	URL    string `json:"url"`
	Source string `json:"source,omitempty"`
}

// Staging 镜头内的出场安排。时间相对本镜头 0 秒起算。
type Staging struct {
	TimeOfDay string  `json:"timeOfDay"`
	Lighting  string  `json:"lighting"`
	Duration  float64 `json:"duration,omitempty"`
	// Source 是生成依据的快照文本，原项目用它判断是否 stale：
	// staging.text !== stagingSource(shot) 就要重算。
	Source  string         `json:"source,omitempty"`
	Text    string         `json:"text,omitempty"`
	Entries []StagingEntry `json:"entries"`
	Speech  []StagingCue   `json:"speech"`
}

// StagingEntry 某个资产在本镜头里的出场片段。
type StagingEntry struct {
	AssetID  string  `json:"assetId"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Position string  `json:"position"`
	Action   string  `json:"action"`
	// X/Y are percentages measured from the top-left of the staging image.
	X             *float64 `json:"x,omitempty"`
	Y             *float64 `json:"y,omitempty"`
	PlacementNote string   `json:"placementNote,omitempty"`
	// Path 是站位草图绘制的人物走位，坐标是画面百分比，Time 为镜头内秒数。
	Path []StagingPathPoint `json:"path,omitempty"`
	// CameraX/CameraY 是同一人物在当前机位画面上的落脚点，用于生成相机视角合成参考。
	CameraX *float64 `json:"cameraX,omitempty"`
	CameraY *float64 `json:"cameraY,omitempty"`
	// CameraPath 是当前机位画面上的走位轨迹（可选）。
	CameraPath []StagingPathPoint `json:"cameraPath,omitempty"`
}

type StagingPathPoint struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Time float64 `json:"time"`
}

// StagingCue 一句对白/旁白。
type StagingCue struct {
	SpeakerID string  `json:"speakerId"`
	Speaker   string  `json:"speaker"`
	Mode      string  `json:"mode"` // onscreen | offscreen | narration
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	Text      string  `json:"text"`
}

// ShotTiming 自动编排分段的时长区间。存在时工作台会在 .sv-notes 里多出一行提示。
type ShotTiming struct {
	Mode       string  `json:"mode"` // auto | legacy
	MinSeconds float64 `json:"minSeconds"`
	MaxSeconds float64 `json:"maxSeconds"`
	Model      string  `json:"model,omitempty"`
}

// Asset 角色/场景/道具/音色。
type Asset struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"` // character | scene | prop | voice
	Name              string `json:"name"`
	Description       string `json:"description"`
	VisualDescription string `json:"visualDescription,omitempty"`
	UsageContext      string `json:"usageContext,omitempty"`
	// Profile 结构化资料（性别/年龄/时代/阶层/职业）。与 Description 不同：
	// 它是「逐项字段」，出图/出视频时会被拼成一行设定写进提示词，
	// 而不是混在长段小传里等模型自己去抓。仅角色使用。
	Profile AssetProfile `json:"profile,omitempty"`
	// Personality 性格标签（自由词，如「贪玩」「率真」）。写进提示词影响表演。
	Personality []string `json:"personality,omitempty"`
	// Traits 固定辨识特征（标志，如「微凸的小肚腩」「脚边塑料凉鞋」）。
	// 出图时作为一致性锚点；有参考图的镜头里只保留非面部特征（见 prompt.go）。
	Traits           []string          `json:"traits,omitempty"`
	Image            string            `json:"image"`
	ImageAnnotations *ImageAnnotations `json:"imageAnnotations,omitempty"`
	ImageLayout      string            `json:"imageLayout"` // turnaround | portrait
	Versions         []MediaRef        `json:"versions"`
	Audio            string            `json:"audio,omitempty"`
	AudioName        string            `json:"audioName,omitempty"`
	SpeechPreview    any               `json:"speechPreview,omitempty"`
	CreatedAt        time.Time         `json:"createdAt"`
	Source           string            `json:"source"`
	// SpeechVoice 角色音色 {voiceId,speed}，配音按它合成。
	SpeechVoice      any    `json:"speechVoice,omitempty"`
	SeedAudioVoice   string `json:"seedAudioVoice,omitempty"`
	SeedAudioPreview any    `json:"seedAudioPreview,omitempty"`
	// Accent 角色口音（如「非洲口音浓重」「东北口音」）。填了它就以它为准，
	// 否则从 Description 里识别。视频提示词会把它提升成独立的发音指令 ——
	// 只写在 Description 里，模型基本当背景资料忽略，成片仍是标准普通话。
	Accent string `json:"accent,omitempty"`
	// VoiceSample 资产参考声音 {url,name}，用于角色音色、场景环境声和道具音效。
	VoiceSample any `json:"voiceSample,omitempty"`
	// VoiceHistory 角色音色历史。每次保存音色（AI 设计或手动选择）时把当时的
	// speechVoice 快照推入头部，最多保留 12 条。对齐 Tago 的 voice-history，
	// 让用户能回滚到之前试过的嗓子，而不是只能记住最近一把。
	VoiceHistory []VoiceHistoryEntry `json:"voiceHistory,omitempty"`
	// ActiveAppearanceId 当前选中的造型（画布参考/镜头选装需要对齐）。
	ActiveAppearanceID string `json:"activeAppearanceId,omitempty"`
	// Appearances 角色造型列表（最多 20 套）。非角色资产为空；角色至少有一档
	// 「初始造型」（由前端 appearances() 兜底，后端 editAppearance 时 syncAppearance 落库）。
	Appearances []Appearance `json:"appearances,omitempty"`
	// ImageStyle 生图画面风格（原版 imageSettings.imageStyle）。
	ImageStyle string `json:"imageStyle,omitempty"`
	// ImagePrompt 生图补充要求（原版 imageSettings.imagePrompt）。
	ImagePrompt string `json:"imagePrompt,omitempty"`
	// SceneViews 场景资产的多视角参考图，按格数保存（含旧版 3 格）。
	SceneViews    map[string]any `json:"sceneViews,omitempty"`
	SceneOverhead *SceneOverhead `json:"sceneOverhead,omitempty"`
	// Capture 截帧来源 {video,sourceTime}。
	Capture any `json:"capture,omitempty"`
	// Archived 对应原项目资产的软删除标记。镜头工作台的资产栏会过滤掉已归档的资产，
	// 缺这个字段前端就永远拿不到 false，滤不掉旧形象。
	Archived bool `json:"archived"`
}

type ImageAnnotationPosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type ImageAnnotation struct {
	ImageAnnotationPosition
	ID   string                   `json:"id"`
	Name string                   `json:"name"`
	Tail *ImageAnnotationPosition `json:"tail,omitempty"`
}

type ImageAnnotations struct {
	Source string            `json:"source"`
	Points []ImageAnnotation `json:"points"`
}

// AssetProfile 结构化角色资料。字段都是「可以直接写进提示词」的短标签，
// 不做自由文本解析：性别/年龄/时代/阶层/职业 各占一格，缺哪格就不写哪格。
type AssetProfile struct {
	Gender     string `json:"gender,omitempty"`
	Age        string `json:"age,omitempty"`
	Era        string `json:"era,omitempty"`
	Class      string `json:"class,omitempty"`
	Occupation string `json:"occupation,omitempty"`
}

// VoiceHistoryEntry 角色音色历史快照，每次保存音色时追加一条。
// 保存在 Asset.VoiceHistory 切片头部，最多保留 12 条。
type VoiceHistoryEntry struct {
	ID      string    `json:"id"`
	Voice   any       `json:"voice"` // 与 speechVoice 格式一致：{voiceId,speed,pitch,style,reason,voice}
	SavedAt time.Time `json:"savedAt"`
	Source  string    `json:"source,omitempty"` // "ai" | "manual"
}

// Appearance 角色造型，对应原版 appearance-core.js 的 look 结构。
// 每套造型独立保存图片与生成设置，最多 20 套。
type Appearance struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Image       string     `json:"image"`
	Versions    []MediaRef `json:"versions"`
	ImageLayout string     `json:"imageLayout"` // portrait | turnaround
	ImagePrompt string     `json:"imagePrompt,omitempty"`
	Source      string     `json:"source"`
}

// MediaRef 媒体引用。统一表示一张图或一段视频的存储位置与元信息。
type MediaRef struct {
	URL       string    `json:"url"`
	Name      string    `json:"name,omitempty"`
	Label     string    `json:"label,omitempty"`
	Source    string    `json:"source,omitempty"`
	Model     string    `json:"model,omitempty"`
	CreatedAt time.Time `json:"createdAt,omitempty"`
	Meta      any       `json:"meta,omitempty"`
}

// 画布草稿中提示词和文本正文的存储上限，按 Unicode 字符计算。
const (
	CanvasPromptMaxChars = 8000
	CanvasTextMaxChars   = 20000
)

// Canvas 画布模式的节点图。
//
// 两代结构共存，为的是老数据不丢、老逻辑不走：
//   - 1 代：type=note/asset/shot，靠 ref 指向项目里的资产与镜头，连线只是"关系展示"；
//   - 2 代：type 为空、data.kind=text/image/imageEdit/video/audio/storyboard，
//     节点自带素材与生成结果，连线决定"谁是输入"，可以直接在画布上跑生成。
//
// Node.Kind 与 Node.Data 是 2 代的主字段；老前端写出来的节点没有这两个字段，
// 加载时由 normalize 按 Type 补齐（见 canvas.Normalize），所以两边能混用。
type Canvas struct {
	Nodes []CanvasNode `json:"nodes"`
	Edges []CanvasEdge `json:"edges"`
	// Viewport 画布视口（缩放/平移），2 代才有；老数据为 nil。
	Viewport *CanvasViewport `json:"viewport,omitempty"`
}

type CanvasViewport struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

// CanvasNode 画布节点。
//
// 2 代节点的 Type 一律留空，靠 Kind 区分（与 Tago 一致：type 是渲染外壳，
// kind 才是业务种类）。老节点 Type 有值、Kind 为空。
type CanvasNode struct {
	ID    string `json:"id"`
	Type  string `json:"type,omitempty"` // 老结构：note | asset | shot
	X     int    `json:"x"`
	Y     int    `json:"y"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"` // 老结构 note 专用
	Ref   string `json:"ref,omitempty"`  // 老结构 asset/shot 引用

	// ---- 2 代 ----
	Kind   string         `json:"kind,omitempty"`   // text | image | imageEdit | video | audio | storyboard
	Data   map[string]any `json:"data,omitempty"`   // 节点自身状态（提示词、素材、运行结果…）
	Width  int            `json:"width,omitempty"`  // 0 = 用默认宽度
	Height int            `json:"height,omitempty"` // 0 = 用默认高度
	// GroupID 所属分组（分组节点 id）。分组节点本身 Kind=group。
	GroupID string `json:"groupId,omitempty"`
	// Collapsed 子画布折叠态：节点内嵌 nodes/edges，点开才展开。
	Subflow *CanvasSubflow `json:"subflow,omitempty"`
}

// CanvasSubflow 节点内嵌的子画布（对齐 Tago 的 subflow 节点）。
type CanvasSubflow struct {
	Nodes []CanvasNode `json:"nodes"`
	Edges []CanvasEdge `json:"edges"`
}

// CanvasEdge 连线。
//
// FromPort/ToPort 是端口标识（2 代）。老连线两者都为空，表示"整节点连接"。
// 端口命名对齐 Tago：out-text / out-image / out-video / out-audio，输入侧 in-text 等。
type CanvasEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Label    string `json:"label,omitempty"`
	FromPort string `json:"fromPort,omitempty"`
	ToPort   string `json:"toPort,omitempty"`
	ID       string `json:"id,omitempty"`
}

// Export 导出结果。
// 注意：render 任务写回的是 {video, subtitle, duration, ...}（见 worker/finish.go），
// 历史代码里也有用 {url, format} 的形态。这里两个键都收，URL 优先、Video 兜底，
// 避免「字段名对不上导致取不到成片地址」。
type Export struct {
	URL       string     `json:"url"`
	Video     string     `json:"video"`
	Subtitle  string     `json:"subtitle"`
	Format    string     `json:"format"`
	CreatedAt time.Time  `json:"createdAt"`
	Versions  []MediaRef `json:"versions,omitempty"`

	// render.RenderEpisode 还会写回这几个字段（见 internal/render/episode.go）。
	// 结构体里没有对应字段时它们会被 JSON 反序列化静默丢掉 —— 前端就读不到
	// 成片时长/分辨率，接口看起来「少了字段」而不是报错，很难查。
	// 类型必须和 render 写入的一致：resolution 是数字（720/1080/1440/2160），
	// 写成 string 会让整个项目 GET 直接 500
	// （json: cannot unmarshal number into ... .export.resolution of type string）。
	Duration     float64 `json:"duration,omitempty"`
	Width        int     `json:"width,omitempty"`
	Height       int     `json:"height,omitempty"`
	Resolution   float64 `json:"resolution,omitempty"`
	SubtitleMode string  `json:"subtitleMode,omitempty"`
}

// Dubbing 配音设置。
type Dubbing struct {
	Enabled  bool       `json:"enabled"`
	VoiceID  string     `json:"voiceId,omitempty"`
	Speed    float64    `json:"speed,omitempty"`
	Language string     `json:"language,omitempty"`
	Tracks   []MediaRef `json:"tracks,omitempty"`
}
