package handler

// 视频搭景和 AI 识图共用场景规格。视频先由 FFmpeg 抽帧，单图使用独立的计费任务。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

// SetMedia 注入媒体目录与 ffmpeg 路径。
//
// 不放进 NewAIGatewayHandler 的构造参数：那边被 router 以 `(rt, db)` 调用，
// 改签名会牵动所有引用点（含测试）。这里用可选注入，没注入时本接口直接报
// 「媒体工具未配置」，其它 /ai/* 接口不受影响。
func (h *AIGatewayHandler) SetMedia(mediaDir, ffmpeg, ffprobe string) {
	h.mediaDir = mediaDir
	h.ffmpeg = ffmpeg
	h.ffprobe = ffprobe
}

type sceneFromVideoRequest struct {
	// Video 是规范媒体地址（/media/xxx.mp4），也接受完整 CDN 地址（会经 Canonical 还原）。
	Video string `json:"video"`
	// Image 识别旧客户端的单图请求，并引导到计费入口。
	Image string `json:"image"`
	// Frames 抽帧数量，1~8，默认 4。太多帧模型上下文会爆，太少看不清空间关系。
	Frames int `json:"frames"`
	// Hint 用户补充说明（「这是夜戏」「主角在左边」），会拼进提示词。
	Hint string `json:"hint"`
	// Model 可选，覆盖当前生效的文本模型（需要该模型支持图片输入）。
	Model string `json:"model"`
}

// sceneFrame 一帧的落盘结果。url 回给前端展示「我看了这几帧」。
type sceneFrame struct {
	URL   string  `json:"url"`
	At    float64 `json:"at"`
	Bytes int     `json:"bytes"`
}

// sceneCharacter 人物。字段刻意扁平（x/z 而不是 position 对象）：
// 模型写扁平字段的准确率明显更高，嵌套对象经常漏括号。
//
// species 区分「人」和「动物」：引擎的 person 是**胶囊人**（有头/身/腿三段），
// 把它压扁当小羊、小狗用，看着就是个畸形的人，比没有还糟。
// 动物改走几何体（见前端 buildScenePlan 的 animalSteps）。
type sceneCharacter struct {
	Name    string              `json:"name"`
	Species string              `json:"species"`
	X       float64             `json:"x"`
	Z       float64             `json:"z"`
	FacingX float64             `json:"facingX"`
	FacingZ float64             `json:"facingZ"`
	Height  float64             `json:"height"`
	Width   float64             `json:"width,omitempty"`
	Depth   float64             `json:"depth,omitempty"`
	Build   string              `json:"build"`
	Skin    string              `json:"skin"`
	Top     string              `json:"top"`
	Bottom  string              `json:"bottom"`
	Note    string              `json:"note,omitempty"`
	Look    *sceneCharacterLook `json:"look,omitempty"`
	Parts   []sceneModelPart    `json:"parts,omitempty"`
}

// sceneProp 场景静物/建筑。shape 限定在引擎 createModel 支持的 10 种之内。
type sceneProp struct {
	Name  string           `json:"name"`
	Shape string           `json:"shape"`
	X     float64          `json:"x"`
	Y     float64          `json:"y"`
	Z     float64          `json:"z"`
	SX    float64          `json:"sx"`
	SY    float64          `json:"sy"`
	SZ    float64          `json:"sz"`
	RotY  float64          `json:"rotY"`
	Color string           `json:"color"`
	Parts []sceneModelPart `json:"parts,omitempty"`
}

type sceneSpec struct {
	Title      string           `json:"title"`
	Indoor     bool             `json:"indoor"`
	TimeOfDay  string           `json:"timeOfDay"`
	Weather    string           `json:"weather"`
	Ground     sceneGround      `json:"ground"`
	Lighting   *sceneLighting   `json:"lighting,omitempty"`
	Lights     []sceneLight     `json:"lights,omitempty"`
	Characters []sceneCharacter `json:"characters"`
	Props      []sceneProp      `json:"props"`
	Summary    string           `json:"summary"`
}

type sceneGround struct {
	Color string  `json:"color"`
	Width float64 `json:"width"`
	Depth float64 `json:"depth"`
}

// sceneLighting 是整场基础光的强度，前端映射到环境光/主光/曝光。
type sceneLighting struct {
	Ambient  *float64 `json:"ambient,omitempty"`
	Sun      *float64 `json:"sun,omitempty"`
	Exposure *float64 `json:"exposure,omitempty"`
}

// sceneLight 是一盏场景灯。字段保持扁平，模型写 x/y/z 比嵌套对象稳。
type sceneLight struct {
	Type      string   `json:"type"`
	Name      string   `json:"name,omitempty"`
	Color     string   `json:"color"`
	Intensity float64  `json:"intensity"`
	X         float64  `json:"x"`
	Y         float64  `json:"y"`
	Z         float64  `json:"z"`
	TargetX   *float64 `json:"targetX,omitempty"`
	TargetY   *float64 `json:"targetY,omitempty"`
	TargetZ   *float64 `json:"targetZ,omitempty"`
	Distance  *float64 `json:"distance,omitempty"`
	Angle     *float64 `json:"angle,omitempty"`
	Penumbra  *float64 `json:"penumbra,omitempty"`
}

// characterBuilds 只让模型在这三档里选，避免「偏瘦高」这种自由描述没法落到几何体。
var characterBuilds = map[string]bool{"slim": true, "normal": true, "heavy": true}

// propShapes 与 modelGeometry.ts::partSchema 的 shape 枚举逐字一致。
// 多一个都会被 zod 拒掉并整条 createModel 失败，所以这里必须硬拦。
var propShapes = map[string]bool{
	"box": true, "sphere": true, "cylinder": true, "cone": true,
	"torus": true, "capsule": true, "lathe": true, "mesh": true, "extrude": true, "tube": true,
}

var hexColorRe = regexp.MustCompile(`^#[\da-fA-F]{6}$`)

const sceneSpecSystemPrompt = `你是影视三维预演的搭景师。看给定画面（可能是同一段镜头的多个时间点），把画面还原成一份可直接搭建的三维场景规格。

严格输出一个 JSON 对象，不要任何解释、不要 markdown 代码块。字段如下：

{
  "title": "一句话场景名",
  "indoor": true/false,
  "timeOfDay": "day" | "sunset" | "night",
  "weather": "clear" | "cloudy" | "rain" | "snow" | "fog",
  "ground": { "color": "#rrggbb", "width": 20, "depth": 20 },
  "lighting": { "ambient": 1.15, "sun": 1.2, "exposure": 1 },
  "lights": [
    { "type": "point|spot|directional|ambient", "name": "窗光", "color": "#ffd9a8", "intensity": 6,
      "x": 1.5, "y": 2.4, "z": 1.2, "targetX": 0, "targetY": 1, "targetZ": -2,
      "distance": 8, "angle": 45, "penumbra": 0.35 }
  ],
  "characters": [
    { "name": "人物称呼", "species": "human|animal", "x": 0, "z": 0, "facingX": 0, "facingZ": 1,
      "height": 1.72, "build": "slim|normal|heavy",
      "skin": "#rrggbb", "top": "#rrggbb", "bottom": "#rrggbb", "note": "姿态或动作" }
  ],
  "props": [
    { "name": "物件名", "shape": "box|cylinder|cone|sphere|torus|capsule",
      "x": 0, "y": 0, "z": 0, "sx": 1, "sy": 1, "sz": 1, "rotY": 0, "color": "#rrggbb" }
  ],
  "summary": "两三句话说清画面内容与空间关系"
}

坐标系与单位（必须严格遵守）：
- 单位是米。Y 轴向上，地面 y=0。
- 原点 (0,0,0) 是画面主体（主要人物或画面中央的地面落点）在真实世界里的位置。
- X 向右为正（观众视角右），Z 朝向镜头为正（离观众近为 +Z，往画面深处为 -Z）。
- 人物 x/z 是**脚底落点**，不要填 0,0 敷衍：按画面里各人的相对站位铺开，画面左右跨约 6 米、纵深跨约 8 米。
- facingX/facingZ 是人物**面朝方向**的向量（不是角度），必须是单位向量。朝镜头 = (0,1)，背对镜头 = (0,-1)，面朝画面右 = (1,0)。
- 人物 height 是真实身高（米）：成人 1.6~1.85，儿童 0.9~1.3。
- characters 里除了人，画面里的**动物**（羊、狗、猫、鸡、马…）也写进来，
  但必须把 species 填成 "animal"，height 按该动物的真实肩高/体高填（羊约 0.6，狗约 0.5，马约 1.6）。
  人和动物都要填 species，人是 "human"。不要把动物当成人来写身高。
- 动物的 skin 填它身上的主色（羊毛白、狗黄、马棕），top/bottom 可以留同名颜色。
- 物件 x/y/z 是**几何中心**；sx/sy/sz 是包围盒**实际尺寸（米）**，不是缩放倍数。
  例如 1.8 米宽的桌子写 sx=1.8，不要写 sx=1.8 又给一个 1 米的基准。

数量与取舍：
- characters 只写画面里**看得清的人**，最多 6 个；看不清脸的路人合并成 1~2 个「路人」即可。
- props 写构成空间关系的**大件**：地面、墙、门、窗、桌、椅、床、柜台、车、树、柱子、台阶、栏杆。
  最多 18 件。不要写杯子、手机这类小道具，不要写天空和云。
- 每件 props 都要能解释画面里看得见的一块区域。宁可少写，不要凑数。

颜色：
- 所有颜色都是 #rrggbb 十六进制，取画面里该物体**实际观感色**（考虑光照），不要一律给灰色。
- 皮肤用真实肤色（偏暖），衣服用画面主色，地面用真实材质色（水泥灰、木色、草地绿、地毯红）。

灯光：
- lighting 是整场基础光：ambient 默认 1.15，sun 默认 1.2，exposure 默认 1。
  白天室内通常 ambient 0.3~0.6、sun 0.8~1.5；夜景把 ambient 降到 0.15~0.5、sun 降到 0~0.4。
- lights 按参考图补 1~4 盏灯（最多 6 盏）：窗光用 directional 或 spot，吊灯/台灯/灯泡用 point，射灯用 spot。
- 颜色取灯的实际色温：日光 #fff2dd、暖灯 #ffc98a、冷光 #dceaff、霓虹按画面颜色。
- 强度：point 3~20，spot 2~20，directional 0.3~2，ambient 0~1；环境光已经由 lighting.ambient 承担，一般不要再加 ambient 灯。
- spot 要填 targetX/targetY/targetZ（照向哪里）、angle（15~60 度）和 penumbra（0.2~0.6）；directional 也填 target。
- 每盏灯都要有 x/y/z 位置，单位米，Y 向上：吊灯 2.2~3.0，台灯 0.8~1.1，窗光取窗中心高度。

判断规则：
- indoor：画面四周被墙/顶棚围合为 true，能看到天空/远景为 false。
- 光源方向、明暗反差大的为 night；暖橙低角度为 sunset；其余 day。
- 有雨丝/地面积水写 rain，有雪写 snow，雾蒙蒙写 fog，阴天无直射光写 cloudy，否则 clear。
- indoor 时 ground.width/depth 取房间实际尺度（常见 6~12 米）；室外街道取 20~40 米。`

// SceneFromVideo POST /ai/scene/from-video
func (h *AIGatewayHandler) SceneFromVideo(c *gin.Context) {
	var req sceneFromVideoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}
	video := strings.TrimSpace(req.Video)
	if video == "" && strings.TrimSpace(req.Image) != "" {
		apperr.Fail(c, apperr.Conflict("请在 3D 导演台通过 AI 识图提交图片任务"))
		return
	}
	video = directorImageKey(video)
	if !strings.HasSuffix(video, ".mp4") {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请先连接 MP4 视频节点"))
		return
	}

	cfg := h.effectiveModel(middleware.UserID(c), req.Model)
	if cfg == nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "文本模型未配置，请到后台「服务商配置」填写文本模型"))
		return
	}
	if cfg.Mode == "demo" {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "当前是本地演示模式，未接真实模型，无法分析画面"))
		return
	}
	if strings.TrimSpace(h.mediaDir) == "" || strings.TrimSpace(h.ffmpeg) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusServiceUnavailable, "服务端未配置媒体目录或 FFmpeg，无法抽帧"))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Minute+30*time.Second)
	defer cancel()
	user := middleware.CurrentUser(c)
	allowed, err := repo.OwnsMedia(h.db.WithContext(ctx), user.ID, video)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if !allowed {
		apperr.Fail(c, apperr.NotFound("找不到视频素材"))
		return
	}
	quoteCfg := *cfg
	quoteCfg.TextMaxTokens = max(4096, cfg.TextMaxTokens)
	frameCount := req.Frames
	if frameCount <= 0 {
		frameCount = 4
	}
	finish, err := h.beginTextCall(ctx, user, &quoteCfg, billing.DirectorVideoPricing, []map[string]any{
		{"role": "system", "content": sceneSpecSystemPrompt}, {"role": "user", "content": req.Hint},
	}, nil, min(frameCount, 8)*2048)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var usage map[string]any
	delivered := false
	defer func() { finish(usage, delivered) }()
	ctx = repo.TrackMedia(ctx, h.db, user.ID)

	images, frames, err := h.extractFrames(ctx, video, req.Frames)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if len(images) == 0 {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnprocessableEntity, "没能从素材里取到有效画面，请确认视频可播放"))
		return
	}

	// 2) 让模型看帧
	raw, usage, err := describeScene(ctx, cfg, images, req.Hint, true, "", "", false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	// 3) 解析 + 规范化（模型给的东西一律当作不可信输入）
	spec, err := normalizeSceneSpec(raw, false)
	if err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadGateway, "模型返回的场景结构无法解析，请重试或更换模型"))
		return
	}

	data := gin.H{
		"spec":   spec,
		"frames": frames,
		"model":  cfg.TextModel,
		"source": "live",
	}
	if usage != nil {
		data["usage"] = usage
	}
	delivered = true
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": data})
}

// AnalyzeDirectorImage runs the same scene parser for a billed, single-image job.
func AnalyzeDirectorImage(ctx context.Context, cfg *provider.Config, mediaDir, image, targetKind, targetName string, enhanced bool) (map[string]any, error) {
	path, err := provider.MediaFile(image, mediaDir)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, apperr.New("读取识图素材失败")
	}
	defer file.Close()
	const maxImageBytes = 20 << 20
	content, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil || len(content) > maxImageBytes {
		return nil, apperr.New("识图图片无法读取或超过 20 MB")
	}
	ext, err := provider.DetectMedia(content, "image")
	if err != nil {
		return nil, err
	}
	raw, usage, err := describeScene(ctx, cfg, []string{dataURL(mimeOfPath("image."+ext), content)}, "", false, targetKind, targetName, enhanced)
	if err != nil {
		return nil, err
	}
	spec, err := normalizeSceneSpec(raw, enhanced)
	if err != nil {
		return nil, apperr.WithStatus(http.StatusBadGateway, "DeepSeek 返回的场景结构无法解析，请重试")
	}
	if len(spec.Characters) == 0 && len(spec.Props) == 0 && spec.Summary == "" {
		return nil, apperr.WithStatus(http.StatusBadGateway, "未识别到有效的场景和资源，请换一张图片")
	}
	if err := selectDirectorSubject(spec, targetKind); err != nil {
		return nil, err
	}
	result, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": string(result), "model": cfg.TextModel, "usage": usage}, nil
}

// extractFrames 用 ffmpeg 均匀抽帧，落到 media 目录并上传云端存储。
//
// 为什么不用 `-vf fps=1/N`：整条片均匀取点更可控，且能精确避开首尾黑场
// （片头片尾各 5% 不取，否则模型会把黑帧理解成夜戏）。
func (h *AIGatewayHandler) extractFrames(ctx context.Context, video string, want int) ([]string, []sceneFrame, error) {
	if want <= 0 {
		want = 4
	}
	if want > 8 {
		want = 8
	}
	src, err := provider.MediaFile(video, h.mediaDir)
	if err != nil {
		return nil, nil, err
	}

	duration := 0.0
	if strings.TrimSpace(h.ffprobe) != "" {
		duration = provider.ProbeDuration(ctx, h.ffprobe, src)
	}
	if duration <= 0.2 {
		// ffprobe 不可用或时长读不出来：退回「只取第 0.5 秒」。
		// 比直接报错强 —— 单帧也足以让模型给出大致场景。
		duration = 1.0
		want = 1
	}

	// 首尾各留 5%（至少 0.25 秒），在这段里均匀取点。
	start := math.Min(0.25, duration*0.05)
	end := duration - start
	if end <= start {
		start, end = 0, duration
	}
	times := make([]float64, 0, want)
	if want == 1 {
		times = append(times, (start+end)/2)
	} else {
		step := (end - start) / float64(want-1)
		for i := 0; i < want; i++ {
			times = append(times, start+step*float64(i))
		}
	}

	var urls []string
	var frames []sceneFrame
	for _, at := range times {
		name := newID() + ".jpg"
		dst := filepath.Join(h.mediaDir, name)
		// scale 宽度封顶 960：再大对空间理解没帮助，只是白烧 token。
		// -2 保证高度按比例取偶数（奇数高度会让部分编码器报错）。
		args := []string{
			"-y", "-ss", strconv.FormatFloat(at, 'f', 3, 64), "-i", src,
			"-frames:v", "1", "-vf", "scale='min(960,iw)':-2", "-q:v", "4", dst,
		}
		if _, stderr, runErr := provider.RunProcessDetail(ctx, h.ffmpeg, args); runErr != nil {
			// 单帧失败不整单作废：跳到下一个时间点。全失败才算错。
			_ = stderr
			_ = os.Remove(dst)
			continue
		}
		if info, statErr := os.Stat(dst); statErr != nil || info.Size() == 0 {
			_ = os.Remove(dst)
			continue
		}
		raw, readErr := os.ReadFile(dst)
		if readErr != nil || len(raw) == 0 {
			_ = os.Remove(dst)
			continue
		}
		storage.Upload(ctx, dst, "/media/"+name, "image/jpeg")
		urls = append(urls, dataURL("image/jpeg", raw))
		frames = append(frames, sceneFrame{URL: "/media/" + name, At: math.Round(at*100) / 100, Bytes: len(raw)})
	}
	if len(urls) == 0 {
		return nil, nil, apperr.WithStatus(http.StatusUnprocessableEntity, "抽帧全部失败，请确认视频文件完整可播放")
	}
	return urls, frames, nil
}

// describeScene 把帧喂给多模态模型，返回原始 JSON 文本。
func describeScene(ctx context.Context, cfg *provider.Config, images []string, hint string, isVideo bool, targetKind, targetName string, enhanced bool) (string, map[string]any, error) {
	ask := "把这些画面还原成三维场景规格，直接输出 JSON。"
	system := sceneSpecSystemPrompt
	maxTokens := 4096
	if isVideo {
		ask = fmt.Sprintf("这是同一段镜头的 %d 个时间点。先判断它们是不是同一个空间，再把空间还原成三维场景规格，直接输出 JSON。", len(images))
		maxTokens = max(maxTokens, cfg.TextMaxTokens)
	} else {
		system += directorImageShapePrompt
		if enhanced {
			system += directorImageEnhancedPrompt
			maxTokens = 24000
		} else {
			maxTokens = 12000
		}
		if targetKind == "character" {
			ask = fmt.Sprintf("仅塑造参考图里的一个人，目标名称为 %q。如图里有多人，找最符合名称的主体。只填一个 human 及其 look，props 留空。", targetName)
		} else if targetKind == "model" {
			ask = fmt.Sprintf("仅塑造参考图里的一个主体模型，目标名称为 %q。只填一个带 parts 的物件或动物。小件若是主体也要建模。其他人物和道具全部留空。", targetName)
		}
	}
	if strings.TrimSpace(hint) != "" {
		ask += "\n用户补充说明（优先采信）：" + strings.TrimSpace(hint)
	}

	content := make([]any, 0, len(images)+1)
	content = append(content, map[string]any{"type": "text", "text": ask})
	for _, url := range images {
		content = append(content, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": url},
		})
	}

	body := map[string]any{
		"model":      cfg.TextModel,
		"stream":     false,
		"max_tokens": maxTokens,
		"messages": []map[string]any{
			{"role": "system", "content": system},
			{"role": "user", "content": content},
		},
	}
	// 视觉任务不要思维链：思考会吃掉大量 token 且拖慢首字节。
	provider.ApplyReasoningOff(body, cfg, true)

	resp, err := provider.RequestChatCompletions(ctx, provider.HTTPClient, cfg, body)
	if err != nil {
		return "", nil, err
	}
	text := strings.TrimSpace(firstChoiceText(resp))
	if text == "" {
		return "", nil, apperr.WithStatus(http.StatusBadGateway, "模型没有返回内容，请重试或换一个支持图片输入的模型")
	}
	usage, _ := resp["usage"].(map[string]any)
	return text, usage, nil
}

// normalizeSceneSpec 把模型输出收敛成**一定能用**的规格。
//
// 模型给的坐标/颜色/尺寸一律当作不可信：
//   - 越界坐标 clamp（引擎坐标上限 ±10000，但搭景超过 ±60 米就没意义了）
//   - 非法颜色换默认色，非法 shape 直接丢（否则 createModel 整条失败）
//   - 人物数量/物件数量截断，避免一次灌几百个物体把引擎拖死
func normalizeSceneSpec(raw string, enhanced bool) (*sceneSpec, error) {
	text := extractJSONObject(raw)
	if text == "" {
		return nil, fmt.Errorf("no json object")
	}
	var parsed sceneSpec
	dec := json.NewDecoder(strings.NewReader(text))
	// 模型偶尔会多塞一个字段，不要因此整条失败。
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		// 有未知字段就退化成宽松解析再来一次。
		if err2 := json.Unmarshal([]byte(text), &parsed); err2 != nil {
			return nil, err2
		}
	}

	spec := &sceneSpec{
		Title:     clampText(parsed.Title, 60, "三维还原场景"),
		Indoor:    parsed.Indoor,
		TimeOfDay: oneOf(parsed.TimeOfDay, []string{"day", "sunset", "night"}, "day"),
		Weather:   oneOf(parsed.Weather, []string{"clear", "cloudy", "rain", "snow", "fog"}, "clear"),
		Summary:   clampText(parsed.Summary, 300, ""),
	}
	spec.Ground = sceneGround{
		Color: colorOr(parsed.Ground.Color, map[bool]string{true: "#6b6a66", false: "#5c6b4f"}[parsed.Indoor]),
		Width: clampFloat(parsed.Ground.Width, 6, 60, 20),
		Depth: clampFloat(parsed.Ground.Depth, 6, 60, 20),
	}

	// 基础光：AI 不填就保持前端默认值，填了 0 表示真的不要这层光。
	if parsed.Lighting != nil {
		spec.Lighting = &sceneLighting{
			Ambient:  clampOptionalFloat(parsed.Lighting.Ambient, 0, 3, 1.15),
			Sun:      clampOptionalFloat(parsed.Lighting.Sun, 0, 5, 1.2),
			Exposure: clampOptionalFloat(parsed.Lighting.Exposure, 0.2, 3, 1),
		}
	}

	// 场景灯：最多 8 盏，类型/颜色/强度/位置全部收敛到引擎能渲染的范围。
	lightNames := map[string]string{"ambient": "环境光", "directional": "主光", "point": "点光", "spot": "射光"}
	for _, l := range parsed.Lights {
		if len(spec.Lights) >= 8 {
			break
		}
		kind := oneOf(strings.ToLower(strings.TrimSpace(l.Type)), []string{"ambient", "directional", "point", "spot"}, "")
		if kind == "" {
			continue
		}
		light := sceneLight{
			Type:      kind,
			Name:      clampText(l.Name, 24, lightNames[kind]),
			Color:     colorOr(l.Color, "#ffffff"),
			Intensity: clampFloat(l.Intensity, 0.001, 60, 1),
			X:         clampFloat(l.X, -40, 40, 0),
			Y:         clampFloat(l.Y, -5, 30, 2),
			Z:         clampFloat(l.Z, -40, 40, 0),
		}
		if kind == "directional" || kind == "spot" {
			tx, ty, tz := 0.0, 1.0, 0.0
			if l.TargetX != nil {
				tx = clampFloat(*l.TargetX, -40, 40, tx)
			}
			if l.TargetY != nil {
				ty = clampFloat(*l.TargetY, -5, 30, ty)
			}
			if l.TargetZ != nil {
				tz = clampFloat(*l.TargetZ, -40, 40, tz)
			}
			light.TargetX, light.TargetY, light.TargetZ = &tx, &ty, &tz
		}
		if kind == "point" || kind == "spot" {
			light.Distance = clampOptionalFloat(l.Distance, 0, 60, 8)
		}
		if kind == "spot" {
			light.Angle = clampOptionalFloat(l.Angle, 1, 90, 45)
			light.Penumbra = clampOptionalFloat(l.Penumbra, 0, 1, 0.35)
		}
		spec.Lights = append(spec.Lights, light)
	}

	// 人物：普通模式最多 6 个，增强模式 8 个；同名合并（模型经常把一个人在两帧里写两遍）。
	maxCharacters, maxProps, maxPartsPerModel, maxTotalParts := 6, 18, 16, 112
	if enhanced {
		maxCharacters, maxProps, maxPartsPerModel, maxTotalParts = 8, 40, 32, 320
	}
	seenNames := map[string]bool{}
	remainingParts := maxTotalParts
	for _, ch := range parsed.Characters {
		if len(spec.Characters) >= maxCharacters {
			break
		}
		name := clampText(ch.Name, 24, "人物")
		if seenNames[name] {
			continue
		}
		seenNames[name] = true
		fx, fz := normalizeFacing(ch.FacingX, ch.FacingZ)
		top := colorOr(ch.Top, "#4a5568")
		species := oneOf(ch.Species, []string{"human", "animal"}, "human")
		// skin 的语义按物种分叉：
		//   人   → 必须是「像皮肤」的色，衣服色要拒绝（skinOr）
		//   动物 → skin 就是**身上的主色**（羊毛白、狗黄、马棕），白/黑/灰都是合法值，
		//          绝不能过 skinOr，否则一只小白羊会被判成“非法肤色”回退成肉色 #e0b090。
		skin := colorOr(ch.Skin, top)
		if species == "human" {
			skin = skinOr(ch.Skin, top)
			if ch.Look != nil {
				skin = colorOr(ch.Skin, skin)
			}
		}
		// 动物比人矮得多，下限放宽到 0.2（猫、鸡），上限仍 2.2（马、牛）。
		// 兜底值也分物种：模型漏填 height 时，人给 1.72，动物给 0.6（羊/狗的量级），
		// 别把一只羊当成 1.72 米高的大动物。
		heightFallback := 1.72
		var width, depth float64
		if species == "animal" {
			heightFallback = 0.6
			if ch.Width > 0 {
				width = clampFloat(ch.Width, 0.02, 6, 0.5)
			}
			if ch.Depth > 0 {
				depth = clampFloat(ch.Depth, 0.02, 6, 0.8)
			}
		}
		spec.Characters = append(spec.Characters, sceneCharacter{
			Name:    name,
			Species: species,
			X:       clampFloat(ch.X, -30, 30, 0),
			Z:       clampFloat(ch.Z, -30, 30, 0),
			FacingX: fx,
			FacingZ: fz,
			Height:  clampFloat(ch.Height, 0.2, 2.2, heightFallback),
			Width:   width,
			Depth:   depth,
			Build:   oneOf(ch.Build, []string{"slim", "normal", "heavy"}, "normal"),
			Skin:    skin,
			Top:     top,
			Bottom:  colorOr(ch.Bottom, "#2d3748"),
			Note:    clampText(ch.Note, 40, ""),
			Look:    normalizeCharacterLook(ch.Look),
			Parts:   normalizeDirectorParts(ch.Parts, skin, &remainingParts, maxPartsPerModel),
		})
	}

	// 物件：普通模式最多 18 件，增强模式 40 件；非法 shape 直接丢。
	for _, p := range parsed.Props {
		if len(spec.Props) >= maxProps {
			break
		}
		shape := strings.ToLower(strings.TrimSpace(p.Shape))
		color := colorOr(p.Color, "#8a8f98")
		parts := normalizeDirectorParts(p.Parts, color, &remainingParts, maxPartsPerModel)
		if !propShapes[shape] {
			if len(parts) == 0 {
				continue
			}
			shape = "box"
		}
		// 视频搭景和旧场景导入使用简单几何体，单图的精细轮廓走 parts。
		if shape == "lathe" || shape == "extrude" || shape == "tube" || shape == "mesh" {
			shape = "box"
		}
		spec.Props = append(spec.Props, sceneProp{
			Name:  clampText(p.Name, 24, "物件"),
			Shape: shape,
			X:     clampFloat(p.X, -40, 40, 0),
			Y:     clampFloat(p.Y, -2, 30, 0),
			Z:     clampFloat(p.Z, -40, 40, 0),
			SX:    clampFloat(p.SX, 0.02, 60, 1),
			SY:    clampFloat(p.SY, 0.02, 30, 1),
			SZ:    clampFloat(p.SZ, 0.02, 60, 1),
			RotY:  clampFloat(p.RotY, -360, 360, 0),
			Color: color,
			Parts: parts,
		})
	}
	return spec, nil
}

// extractJSONObject 从模型输出里挖出第一个完整的 JSON 对象。
//
// 模型常见违规：套一层 ```json 代码块、前面加一句「好的，以下是…」、
// 后面补一段解释。按花括号配平扫描（跳过字符串内的括号）比正则可靠。
func extractJSONObject(text string) string {
	start := strings.Index(text, "{")
	if start < 0 {
		return ""
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(text); i++ {
		ch := text[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	return ""
}

func dataURL(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

func mimeOfPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	}
	return ""
}

// normalizeFacing 把方向向量收成单位向量；零向量默认朝镜头 (0,1)。
func normalizeFacing(x, z float64) (float64, float64) {
	length := math.Hypot(x, z)
	if length < 1e-6 || math.IsNaN(length) || math.IsInf(length, 0) {
		return 0, 1
	}
	return math.Round(x/length*1000) / 1000, math.Round(z/length*1000) / 1000
}

func clampFloat(value, min, max, fallback float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fallback
	}
	if value == 0 && min > 0 {
		// 需要正数的字段（尺寸 / 身高 / 边长）给 0，几乎一定是模型漏填，
		// 而不是「真的想要 0 米宽」。这类字段直接落到 fallback。
		// 坐标类字段（min 为负）的 0 是合法原点，不走这里。
		return fallback
	}
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return math.Round(value*1000) / 1000
}

// clampOptionalFloat 保留「没填」和「填了 0」的区别。
func clampOptionalFloat(value *float64, min, max, fallback float64) *float64 {
	if value == nil {
		return nil
	}
	clamped := clampFloat(*value, min, max, fallback)
	return &clamped
}

func colorOr(value, fallback string) string {
	v := strings.TrimSpace(value)
	if hexColorRe.MatchString(v) {
		return strings.ToLower(v)
	}
	return fallback
}

// skinOr 校验「肤色」到底像不像皮肤。
//
// 真实踩到的问题：模型把**衣服颜色**填进了 skin —— 画面里一群红衣顾客，
// 于是每个角色的 skin 都成了 #a04a3a（暗红）；紫衣摊主成了 #5a2a4a。
// 直接拿去建胶囊人，人就成了「红皮肤小人」，一眼假。
//
// 判据用「皮肤应当暖、且不能比衣服还饱和」这一条常识：
// 肤色在 HSV 里色相集中在 10°~45°（橙到黄），饱和度通常 0.15~0.55。
// 蓝/紫/绿/高饱和红一律不认，退回默认肤色；同时把「和上衣几乎同色」
// 也判为抄错了字段，避免模型把衣服色原样填两遍。
func skinOr(value, top string) string {
	const fallback = "#e0b090"
	v := strings.TrimSpace(strings.ToLower(value))
	if !hexColorRe.MatchString(v) {
		return fallback
	}
	h, s, l := rgbToHSL(v)
	// 亮度太极端：纯黑/纯白不是肤色。
	if l < 0.18 || l > 0.92 {
		return fallback
	}
	// 色相不在橙黄区间 → 一定不是皮肤（蓝紫绿粉）。
	if h < 5 || h > 55 {
		return fallback
	}
	// 饱和度太高（>0.72）说明是染色的布料而非皮肤。
	if s > 0.72 {
		return fallback
	}
	// 与上衣颜色几乎一致 → 模型抄了同一格。
	if nearSameColor(v, top) {
		return fallback
	}
	return v
}

// nearSameColor 判断两个 #rrggbb 是否肉眼几乎同色（每通道差都 <24）。
func nearSameColor(a, b string) bool {
	ar, ag, ab, ok1 := parseHex(a)
	br, bg, bb, ok2 := parseHex(b)
	if !ok1 || !ok2 {
		return false
	}
	d := func(x, y int) int {
		if x > y {
			return x - y
		}
		return y - x
	}
	return d(ar, br) < 24 && d(ag, bg) < 24 && d(ab, bb) < 24
}

func parseHex(v string) (int, int, int, bool) {
	if len(v) != 7 || v[0] != '#' {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(v[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(n >> 16 & 0xff), int(n >> 8 & 0xff), int(n & 0xff), true
}

// rgbToHSL 转成 h∈[0,360), s/l∈[0,1]。
func rgbToHSL(v string) (float64, float64, float64) {
	r8, g8, b8, ok := parseHex(v)
	if !ok {
		return 0, 0, 0
	}
	r := float64(r8) / 255
	g := float64(g8) / 255
	b := float64(b8) / 255
	max := math.Max(r, math.Max(g, b))
	min := math.Min(r, math.Min(g, b))
	l := (max + min) / 2
	if max == min {
		return 0, 0, l
	}
	d := max - min
	s := d / (1 - math.Abs(2*l-1))
	var h float64
	switch max {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h, s, l
}

func oneOf(value string, allowed []string, fallback string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	for _, candidate := range allowed {
		if v == candidate {
			return v
		}
	}
	return fallback
}

func clampText(value string, max int, fallback string) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return fallback
	}
	runes := []rune(v)
	if len(runes) > max {
		return string(runes[:max])
	}
	return v
}

// 保留 sort 引用：后续若要按 z 排序摆放（先远后近）会用到。现在避免空导入。
var _ = sort.Strings
