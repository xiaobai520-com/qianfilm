package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/storage"
)

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func regexpMatch(source, pattern, fallback string) string {
	re := regexp.MustCompile(pattern)
	if m := re.FindStringSubmatch(source); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return fallback
}

func atoiDefault(s string, def int) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int(c-'0')
	}
	if n == 0 {
		return def
	}
	return n
}

// WritingDemo 对应 workflow-core.js 的 writingDemo()：演示改写。
// 原版返回「【演示建议，未调用 AI】」+ 各 mode 的建议说明 + 原文，
// 明确标注这是本地演示、未调用 AI，且截断到 50000 字。
func WritingDemo(script, mode string) string {
	hints := map[string]string{
		"adapt":   "改编建议：把本章分为场次，补充人物动作和对白，保留原文因果。",
		"polish":  "润色建议：压缩重复描述，用动作表现情绪。",
		"expand":  "扩写建议：补充人物行动前的动机、场景细节与冲突后的反应。",
		"shorten": "精简建议：保留人物目标、关键行动与结局。",
	}
	hint := hints[mode]
	if hint == "" {
		hint = hints["polish"]
	}
	out := "【演示建议，未调用 AI】\n" + hint + "\n\n" + script
	return truncate(out, 50000)
}

// EscapeXML 对应 escapeXml()。
func EscapeXML(value string) string {
	r := strings.NewReplacer(
		"<", "&lt;", ">", "&gt;", "&", "&amp;",
		`"`, "&quot;", "'", "&apos;",
	)
	return r.Replace(value)
}

// DemoSVG 对应 demoSvg()：本地演示占位图。
func DemoSVG(kind, name string) string {
	colors := map[string][2]string{
		"character": {"#f6d0a9", "#ffb867"},
		"scene":     {"#a8c9ba", "#54a695"},
		"prop":      {"#d3c6f4", "#9f8add"},
		"voice":     {"#afd5ed", "#64acd7"},
	}
	pair, ok := colors[kind]
	if !ok {
		pair = colors["character"]
	}
	light, accent := pair[0], pair[1]
	var drawing string
	switch kind {
	case "character":
		drawing = fmt.Sprintf(`<circle cx="240" cy="158" r="54" fill="%s"/><path d="M183 150 Q178 73 241 79 Q304 75 301 152 L281 126 Q234 150 199 116Z" fill="#36364a"/><path d="M149 360L169 248Q185 211 214 211L266 211Q303 214 313 248L332 360Z" fill="%s"/><path d="M239 215V362" stroke="#fff" stroke-opacity=".5" stroke-width="4"/>`, light, accent)
	case "scene":
		drawing = fmt.Sprintf(`<circle cx="327" cy="123" r="42" fill="%s"/><path d="M30 340L168 153L280 340Z" fill="%s"/><path d="M167 340L320 192L450 340Z" fill="%s"/><path d="M70 350H410" stroke="#fff" stroke-width="4" opacity=".3"/>`, accent, light, accent)
	default:
		drawing = fmt.Sprintf(`<rect x="150" y="148" width="180" height="160" rx="22" fill="%s"/><path d="M150 191L240 230L330 191M240 230V308" stroke="%s" stroke-width="7"/><path d="M190 150V118Q240 80 290 118V150" stroke="%s" stroke-width="8" fill="none"/>`, accent, light, light)
	}
	name16 := []rune(name)
	if len(name16) > 16 {
		name16 = name16[:16]
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="480" height="480" viewBox="0 0 480 480"><rect width="480" height="480" fill="#1b2230"/><circle cx="240" cy="227" r="173" fill="%s" opacity=".07"/>%s<text x="240" y="407" font-family="sans-serif" font-size="23" fill="#f0f2f6" text-anchor="middle">%s</text><text x="240" y="442" font-family="sans-serif" font-size="12" fill="#9ba7b7" text-anchor="middle">DEMO · 本地占位图，非 AI 生成</text></svg>`,
		accent, drawing, EscapeXML(string(name16)))
}

func hostOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		return u.Hostname()
	}
	return ""
}

// gptImageModelRe 识别 GPT Image 系列模型。
//
// 【必须按模型名判断，不能按 provider 判断】后台把「图片服务」留在 seedream、
// 只把模型换成 gpt-image 是很常见的组合（线上 provider_settings 里就是
// provider=seedream + model=gpt-image-2.6-cdn）。这时如果我们照 seedream 的
// 体去发，就会把 image[] 塞进 /images/generations，网关直接回
// 「HTTP 400 当前生图模式不接受参考图或蒙版，请使用图片编辑接口」。
var gptImageModelRe = regexp.MustCompile(`(?i)(gpt-image|chatgpt-image)`)

// IsGPTImageModel 判断模型是否属于 GPT Image 系列（含 -cdn / -日式快照后缀）。
func IsGPTImageModel(model string) bool {
	return gptImageModelRe.MatchString(strings.TrimSpace(model))
}

// ImageQualityOptions describes the API parameter and values used for a model's quality selector.
type ImageQualityOptions struct {
	Parameter string   `json:"parameter"`
	Values    []string `json:"values"`
}

var seedream5Tiers = regexp.MustCompile(`^seedream-5-(?:0-(?:pro|flash)|5)(?:-|$)`)
var seedream4Tiers = regexp.MustCompile(`^seedream-4-0(?:-|$)`)

func ImageQualityFor(model string) ImageQualityOptions {
	id := strings.ToLower(strings.TrimSpace(model))
	if IsGPTImageModel(id) {
		values := []string{"low", "medium", "high"}
		if strings.HasPrefix(id, "gpt-image-2.5-sunburst") || strings.HasPrefix(id, "gpt-image-2.5-flare") {
			values = append(values, "xhigh", "max")
		}
		return ImageQualityOptions{Parameter: "quality", Values: values}
	}
	id = strings.ReplaceAll(strings.TrimPrefix(id, "doubao-"), ".", "-")
	switch {
	case seedream5Tiers.MatchString(id):
		return ImageQualityOptions{Parameter: "size", Values: []string{"1K", "1.5K", "2K"}}
	case seedream4Tiers.MatchString(id):
		return ImageQualityOptions{Parameter: "size", Values: []string{"1K", "2K", "4K"}}
	default:
		return ImageQualityOptions{}
	}
}

// Resolve validates an explicit quality choice and returns the provider's canonical value.
func (options ImageQualityOptions) Resolve(quality, size string) (string, error) {
	quality = strings.TrimSpace(quality)
	if quality == "" || strings.EqualFold(quality, "auto") {
		return "", nil
	}
	for _, value := range options.Values {
		if strings.EqualFold(quality, value) {
			if options.Parameter == "size" && size != "" {
				return "", apperr.WithStatus(409, "当前模型的画质档位与固定尺寸不能同时设置")
			}
			return value, nil
		}
	}
	return "", apperr.WithStatus(409, "当前图片模型不支持所选画质，请在节点中重新选择")
}

// ImageSupportsReference 这张「图片服务」能不能吃参考图。
//
// seedream 用 body.image 锁脸；GPT Image 系列走 /images/edits 的 images[]。
// 其余 OpenAI 兼容服务商（dall-e 等）不吃参考图，前端就不该展示锁脸入口。
func (c *Config) ImageSupportsReference() bool {
	if c == nil {
		return false
	}
	c = c.ForModelPlatform("image", c.ImageModel)
	if c.ImageProvider == BeatAPIProvider {
		return beatAPIImages[c.ImageModel].maxImages > 0
	}
	return c.ImageProvider == "seedream" || IsGPTImageModel(c.ImageModel)
}

// gptImageSize 把后台那套「1K / 2K / 4K」换算成 GPT Image 认的 WIDTHxHEIGHT。
//
// 上游规则：宽高都要能被 16 整除、长宽比在 1:3 ~ 3:1 之间、最大 3840x2160。
// 直接发 "1K" 会被判非法尺寸，所以这里必须换算；认不出来就返回空串交给
// 服务端默认（auto），绝不猜一个可能超限的数字上去。
func gptImageSize(size string) string {
	s := strings.ToLower(strings.TrimSpace(size))
	if m := imageSizeWxH.FindStringSubmatch(s); m != nil {
		w, h := atoiDefault(m[1], 0), atoiDefault(m[2], 0)
		if w > 0 && h > 0 && w%16 == 0 && h%16 == 0 && w <= 3840 && h <= 2160 {
			if ratio := float64(w) / float64(h); ratio >= 1.0/3 && ratio <= 3 {
				return fmt.Sprintf("%dx%d", w, h)
			}
		}
		return ""
	}
	switch s {
	case "1k", "512", "720p":
		return "1024x1024"
	case "2k", "1080p":
		return "2048x2048"
	case "4k", "2160p":
		// 2160 是边长上限里能整除 16 且不超 3840x2160 像素量的方图
		return "2160x2160"
	}
	return ""
}

// imageSizeWxH 匹配「1536x1024」这类尺寸字面量。
var imageSizeWxH = regexp.MustCompile(`^(\d{2,5})x(\d{2,5})$`)

// ImageSizeForRatio 返回画幅对应的像素尺寸，供节点的自动尺寸和分镜生图使用。
func ImageSizeForRatio(ratio string) string {
	switch strings.TrimSpace(ratio) {
	case "16:9":
		return "1280x720"
	case "9:16":
		return "720x1280"
	case "1:1":
		return "1024x1024"
	case "4:3":
		return "1280x960"
	case "3:4":
		return "960x1280"
	case "21:9":
		return "1680x720"
	}
	return ""
}

// ImageOutputSize 从节点参数中读取明确选择的像素尺寸。
func ImageOutputSize(size string) string {
	value := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(size)), "×", "x")
	match := imageSizeWxH.FindStringSubmatch(value)
	if match == nil || atoiDefault(match[1], 0) == 0 || atoiDefault(match[2], 0) == 0 {
		return ""
	}
	return value
}

// ImageSizeMatchesRatio 判断指定尺寸能否与画幅一起使用。空画幅或空尺寸表示自动。
func ImageSizeMatchesRatio(size, ratio string) bool {
	if size == "" || ratio == "" {
		return true
	}
	width, height, _ := strings.Cut(size, "x")
	ratioWidth, ratioHeight, _ := strings.Cut(ratio, ":")
	return int64(atoiDefault(width, 0))*int64(atoiDefault(ratioHeight, 0)) ==
		int64(atoiDefault(height, 0))*int64(atoiDefault(ratioWidth, 0))
}

// gptImageBody 组装 GPT Image 的请求体。
//
// 与 seedream 的差异（doc/Create+image.md、Create+image+edit.md）：
//   - 不认 response_format / watermark：GPT Image 只回 b64_json 或有 url 的网关包装，
//     传 response_format=url 会被判「不支持该参数」；
//   - 参考图不在 body.image，而是 /images/edits 的 images: [{image_url}]，
//     且换成图片编辑接口时路径也要一起换（见 GenerateImage）；
//   - images 最多 16 张，单张 data URL 上限 20 MB。
//
// size 由调用方算好再传进来：有参考图时必须跟参考图同比例，否则上游会把
// 16:9 的设定表压成 1:1 方块 —— 用户看到的就是「生成出来是原图被截了一块」。
func gptImageBody(cfg *Config, prompt string, images []string, size string) map[string]any {
	body := map[string]any{
		"model": cfg.ImageModel, "prompt": prompt, "n": 1,
	}
	if size != "" {
		body["size"] = size
	}
	if len(images) > 0 {
		if len(images) > 16 {
			images = images[:16]
		}
		refs := make([]map[string]any, 0, len(images))
		for _, img := range images {
			refs = append(refs, map[string]any{"image_url": img})
		}
		body["images"] = refs
	}
	return body
}

// gptImageEditPreface 图片编辑接口的开场白。
//
// 【为什么必须有】/images/edits 的语义是「改这张图」，而我们的提示词是一大段
// 「脸照参考图、画风照参考图、没提到的都照参考图」—— 两边一叠加，模型最省事
// 的解就是**把参考图原样返回**（顶多裁一刀）。用户原话：「生成出来和原图一模一样，
// 而且还是被截取的图片」。
//
// 所以先把「这是照参考图重新画一张新图」摆在最前面，再明确禁止原样返回 / 裁切 /
// 改画幅。放在最前面是因为长提示词里，模型对末尾的约束更容易忽略。
//
// size 非空时直接把目标像素写进提示词：只靠 size 参数，模型有时仍会自己挑构图；
// 写成「输出必须是 1424x800」才能同时约束画幅与四格排布。
func gptImageEditPreface(size string, hasNodeSize bool) string {
	var sb strings.Builder
	sb.WriteString("【生成要求】本次请求带参考图，请以参考图确定人物长相与整体画风，")
	sb.WriteString("然后**重新绘制一张完整的新图**。这不是修图任务：不要把参考图原样返回，")
	sb.WriteString("不要只截取参考图的局部当作结果。")
	if hasNodeSize {
		sb.WriteString("按本次指定的画幅安排构图，画面内容须完整落在画幅内。")
	} else {
		sb.WriteString("不要改变画幅比例。")
		if size != "" {
			sb.WriteString("输出尺寸必须是 " + size + "，与参考图完全一致，画面内容要完整落在画幅内，不能裁掉任何一格。")
		} else {
			sb.WriteString("输出画幅必须与参考图一致。")
		}
	}
	sb.WriteString("下面的文字描述要覆盖参考图里的对应部分：描述里写到的（画风、服装、发型、妆容、姿态、场景等）一律按描述重画。")
	return sb.String()
}

// refImageSize 用参考图的真实像素算出「与参考图同比例」的输出尺寸。
//
// 优先读本地/云端回源的原图；读不出来就退到**已经内联好的 data URL** 上解码
// （同一批字节马上就要发给服务商，不可能再失败一次），最后才交给调用方兜底。
// 上游规则：宽高都要能被 16 整除、长宽比 1:3 ~ 3:1、最大 3840x2160。
func refImageSize(refs []string, mediaDir string, inlined []string) string {
	for _, dataURL := range inlined {
		if w, h, ok := dataURLSize(dataURL); ok {
			if size := sizeFromDims(w, h); size != "" {
				return size
			}
		}
	}
	if len(refs) == 0 {
		return ""
	}
	p, err := MediaFile(refs[0], mediaDir)
	if err != nil || p == "" {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	conf, _, err := image.DecodeConfig(f)
	if err != nil {
		return ""
	}
	return sizeFromDims(conf.Width, conf.Height)
}

// dataURLSize 从 "data:image/png;base64,xxx" 里解出宽高。
func dataURLSize(dataURL string) (int, int, bool) {
	comma := strings.IndexByte(dataURL, ',')
	if comma < 0 || !strings.Contains(dataURL[:comma], "base64") {
		return 0, 0, false
	}
	raw, err := base64.StdEncoding.DecodeString(dataURL[comma+1:])
	if err != nil {
		return 0, 0, false
	}
	conf, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return 0, 0, false
	}
	return conf.Width, conf.Height, true
}

// sizeFromDims 把任意宽高等比换算成上游接受的尺寸。
func sizeFromDims(w, h int) string {
	if w < 16 || h < 16 {
		return ""
	}
	ratio := float64(w) / float64(h)
	if ratio < 1.0/3 || ratio > 3.0 {
		// 极端长条（如 5:1 横幅）：上游会拒，交回服务端默认
		return ""
	}
	// 超过 2560 的一律缩到 2560 长边：再大属于实验尺寸，慢且不稳。
	const maxEdge = 2560
	if w > maxEdge || h > maxEdge {
		scale := float64(maxEdge) / float64(maxInt(w, h))
		w = roundTo16(float64(w) * scale)
		h = roundTo16(float64(h) * scale)
	}
	return fmt.Sprintf("%dx%d", roundTo16(float64(w)), roundTo16(float64(h)))
}

func roundTo16(v float64) int {
	n := int(math.Round(v/16)) * 16
	if n < 16 {
		n = 16
	}
	return n
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// imageRequestBody 对齐原版 image-provider.mjs 的 imageRequest()。
//
// 非 GPT Image 服务商的老路径：只有 seedream 支持 body.image 传入参考图，
// 其它服务商传了会直接报错，所以这里提前拦成 409（比等上游 400 更好懂）。
func imageRequestBody(cfg *Config, prompt string, refs []string) (map[string]any, error) {
	seedream := cfg.ImageProvider == "seedream"
	body := map[string]any{
		"model": cfg.ImageModel, "prompt": prompt, "size": cfg.ImageSize,
	}
	if seedream {
		body["response_format"] = "url"
		body["watermark"] = cfg.VisibleWatermark
	} else {
		body["response_format"] = "b64_json"
		body["n"] = 1
	}
	if len(refs) > 0 {
		if !seedream {
			return nil, apperr.WithStatus(409, "当前图片接口不支持参考图，请在管理员设置里配置 Seedream 或 gpt-image 图片服务")
		}
		body["image"] = refs
	}
	return body, nil
}

// imageRequest 决定「打到哪个接口、带什么体」以及内联参考图。
//
// 两条完全不同的路：
//   - GPT Image 系列（gpt-image / chatgpt-image）：有参考图就必须走 /images/edits，
//     把图放进 images[]；纯文字才走 /images/generations。走错接口上游就是这么回的：
//     「HTTP 400 当前生图模式不接受参考图或蒙版，请使用图片编辑接口」。
//   - seedream：一直走 /images/generations，参考图放 body.image。
//
// 参考图用宽松内联（坏图跳过），坏图清单会随结果返回给上层记进任务提示。
func imageRequest(cfg *Config, prompt string, refs []string, mediaDir string) (map[string]any, string, []string, error) {
	return imageRequestSized(cfg, prompt, refs, mediaDir, "", imageOutput{})
}

type imageOutput struct {
	size             string
	quality          string
	requireReference bool
}

func imageRequestSized(cfg *Config, prompt string, refs []string, mediaDir, ratio string, output imageOutput) (map[string]any, string, []string, error) {
	var inlined, skipped []string
	if len(refs) > 0 {
		// 第三方 OpenAI 兼容服务（既不 seedream 也不是 GPT Image）确实没有参考图入口，
		// 提前拦成 409，比等上游回一句看不懂的 400 好。
		if !cfg.ImageSupportsReference() {
			return nil, "", nil, apperr.WithStatus(409,
				"当前图片接口不支持参考图，请在管理员设置里配置 Seedream 或 gpt-image 图片服务")
		}
		if output.requireReference {
			var err error
			inlined, err = InlineImages(refs, mediaDir)
			if err != nil {
				return nil, "", nil, err
			}
		} else {
			inlined, skipped = InlineImagesLenient(refs, mediaDir)
		}
	}
	if output.requireReference && len(inlined) == 0 {
		return nil, "", nil, apperr.Conflict("无法读取参考图，请重新上传后生成")
	}

	if IsGPTImageModel(cfg.ImageModel) {
		var size string
		promptIn := prompt
		switch {
		case output.size != "":
			size = gptImageSize(output.size)
			if size == "" {
				return nil, "", nil, apperr.WithStatus(409, "当前图片模型不支持节点选择的输出尺寸")
			}
		case ratio != "" && ImageSizeForRatio(ratio) != "":
			// 分镜图：画幅由项目定（竖屏短剧就是 9:16）；角色三视图由调用方传 16:9。
			size = ImageSizeForRatio(ratio)
		case len(inlined) > 0:
			// 资产图 / 形象设定表：尺寸跟参考图同比例。
			size = refImageSize(refs, mediaDir, inlined)
			if size == "" {
				// 参考图是 webp 之类解不出宽高时，也别交给服务端「随便给个方形」：
				// 短剧的角色资产默认就是 16:9 三面图。
				size = ImageSizeForRatio("16:9")
			}
		default:
			size = gptImageSize(cfg.ImageSize)
		}
		if len(inlined) > 0 && !output.requireReference {
			// 资产参考图模式已明确重绘、版式和参考图优先级。
			promptIn = gptImageEditPreface(size, output.size != "") + "\n\n" + prompt
		}
		body := gptImageBody(cfg, promptIn, inlined, size)
		quality := output.quality
		if quality == "" {
			quality, _ = ImageQualityFor(cfg.ImageModel).Resolve(cfg.ImageQuality, "")
		}
		if quality != "" {
			body["quality"] = quality
		}
		endpoint := "/images/generations"
		if len(inlined) > 0 {
			// 有图 → 图片编辑接口；一张都没读出来就退回纯文字生成，
			// 否则会把空 images[] 发过去被判定参数非法。
			endpoint = "/images/edits"
		}
		return body, endpoint, skipped, nil
	}

	body, err := imageRequestBody(cfg, prompt, inlined)
	if err != nil {
		return nil, "", nil, err
	}
	if output.size != "" {
		body["size"] = output.size
	}
	if len(refs) > 0 && len(inlined) == 0 {
		// 参考图全坏：当纯文字生成，别把空 image[] 发上去
		delete(body, "image")
	}
	return body, "/images/generations", skipped, nil
}

// GenerateImage 对应 generateImage() + generateLiveImage() 主链路：
// demo 写 SVG 占位图；live 打 OpenAI 兼容图片接口（GPT Image 有参考图时走
// /images/edits，其余走 /images/generations），下载结果后做魔数校验再落盘。
//
// refs 是参考图的 media 相对路径（`/media/xxx.png`）。非空时会内联成 base64：
// seedream 塞 body.image（锁脸入口），GPT Image 塞 images[].image_url。
func GenerateImage(ctx context.Context, httpc *http.Client, cfg *Config, kind, name, prompt string, refs []string, mediaDir string) (map[string]any, error) {
	return GenerateImageSized(ctx, httpc, cfg, kind, name, prompt, refs, mediaDir, "")
}

type CanvasImageSettings struct {
	Aspect           string
	Size             string
	Quality          string
	RequireReference bool
}

// GenerateCanvasImage applies the node's output size and model-specific quality setting.
func GenerateCanvasImage(ctx context.Context, httpc *http.Client, cfg *Config, kind, name, prompt string, refs []string, mediaDir string, settings CanvasImageSettings) (map[string]any, error) {
	cfg = cfg.mediaRunConfig(ctx, "image", cfg.ImageModel, "image")
	if settings.RequireReference && (cfg.Mode != "live" || !cfg.ImageSupportsReference()) {
		return nil, apperr.Conflict("多角度生成需要支持参考图的图片模型")
	}
	options := cfg.ImageModelQuality(cfg.ImageModel)
	quality, err := options.Resolve(settings.Quality, settings.Size)
	if err != nil {
		return nil, err
	}
	if cfg.ImageProvider == BeatAPIProvider {
		output := imageOutput{size: settings.Size, quality: quality, requireReference: settings.RequireReference}
		if options.Parameter == "size" && quality != "" {
			output.size, output.quality = quality, ""
		}
		return generateImage(ctx, httpc, cfg, kind, name, prompt, refs, mediaDir, settings.Aspect, output)
	}
	if settings.Aspect == "" && settings.Size == "" && quality == "" && !settings.RequireReference {
		return GenerateImage(ctx, httpc, cfg, kind, name, prompt, refs, mediaDir)
	}
	output := imageOutput{size: settings.Size, quality: quality, requireReference: settings.RequireReference}
	if options.Parameter == "size" && quality != "" {
		// Seedream accepts either a resolution tier with the ratio in the prompt or exact pixels.
		output.size = quality
		output.quality = ""
	} else if output.size == "" {
		output.size = ImageSizeForRatio(settings.Aspect)
	}
	if quality != "" {
		prompt += "\n输出画质 " + quality + "。"
	}
	return generateImage(ctx, httpc, cfg, kind, name, prompt, refs, mediaDir, "", output)
}

// GenerateImageSized 与 GenerateImage 相同，但额外指定「按哪个画幅出图」。
//
// ratio 只在能确定目标画幅时才传（分镜图 = 项目画幅）。传空则由参考图决定：
// 形象设定表的画幅跟着主图走，硬塞 1:1 会把横向四格压成方块 —— 用户看到的就是
// 「生成的图是原图被截了一块」。
func GenerateImageSized(ctx context.Context, httpc *http.Client, cfg *Config, kind, name, prompt string, refs []string, mediaDir, ratio string) (map[string]any, error) {
	return generateImage(ctx, httpc, cfg, kind, name, prompt, refs, mediaDir, ratio, imageOutput{})
}

// GenerateImageFromReference requires the asset's selected reference to reach the image provider.
func GenerateImageFromReference(ctx context.Context, httpc *http.Client, cfg *Config, kind, name, prompt, reference, mediaDir string) (map[string]any, error) {
	if cfg.Mode != "live" {
		return nil, apperr.Conflict("请先连接支持参考图的图片模型")
	}
	return generateImage(ctx, httpc, cfg, kind, name, prompt, []string{reference}, mediaDir, "16:9", imageOutput{requireReference: true})
}

type imageSubmissionKey struct{}

// WithImageSubmission lets the job store guard the live request at dispatch time.
func WithImageSubmission(ctx context.Context, beforeSubmit func(context.Context) error) context.Context {
	return context.WithValue(ctx, imageSubmissionKey{}, beforeSubmit)
}

func generateImage(ctx context.Context, httpc *http.Client, cfg *Config, kind, name, prompt string, refs []string, mediaDir, ratio string, output imageOutput) (map[string]any, error) {
	cfg = cfg.mediaRunConfig(ctx, "image", cfg.ImageModel, "image")
	if err := cfg.CheckModelPlatform("image", cfg.ImageModel); err != nil {
		return nil, err
	}
	id := NewID()
	if cfg.Mode == "demo" {
		path := filepath.Join(mediaDir, id+".svg")
		if err := os.WriteFile(path, []byte(DemoSVG(kind, name)), 0o600); err != nil {
			return nil, err
		}
		// demo 占位图同样进 OSS，保证前端只有一种取图方式。
		storage.Upload(ctx, path, "/media/"+id+".svg", "image/svg+xml")
		return map[string]any{"url": "/media/" + id + ".svg", "source": "demo"}, nil
	}
	if err := cfg.AssertReady("image"); err != nil {
		return nil, err
	}
	if cfg.ImageProvider == BeatAPIProvider {
		body, err := beatAPIImageBody(cfg, prompt, refs, ratio, output)
		if err != nil {
			return nil, err
		}
		task, err := runBeatAPITask(ctx, httpc, cfg.BeatAPIKey, "image", mediaDir, body, cfg.ImageRequestTimeout(), beatAPIJobOptions(ctx, "image"))
		if err != nil {
			return nil, err
		}
		data, err := task.download(ctx, httpc, "image", 48<<20)
		if err != nil {
			return nil, err
		}
		result, err := storeGeneratedImage(ctx, id, mediaDir, cfg.ImageModel, data)
		if err == nil {
			result["remoteTaskId"] = task.ID
		}
		return result, err
	}
	body, endpoint, skippedRefs, err := imageRequestSized(cfg, prompt, refs, mediaDir, ratio, output)
	if err != nil {
		return nil, err
	}
	if beforeSubmit, _ := ctx.Value(imageSubmissionKey{}).(func(context.Context) error); beforeSubmit != nil {
		if err := beforeSubmit(ctx); err != nil {
			return nil, err
		}
	}
	resp, err := RequestJSON(ctx, httpc, cfg.ImageBase+endpoint, cfg.ImageKey, body, cfg.ImageRequestTimeout(), 32*1024*1024)
	if err != nil {
		return nil, err
	}
	data, _ := resp["data"].([]any)
	if len(data) == 0 {
		if err := generationResponseError(resp, cfg.ImageKey); err != nil {
			return nil, err
		}
		return nil, apperrImage("图片服务未返回结果，请核查服务商调用记录")
	}
	first, _ := data[0].(map[string]any)
	imageURL, _ := first["url"].(string)
	b64, _ := first["b64_json"].(string)
	var bytes []byte
	if b64 != "" {
		bytes, err = base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, apperrImage("图片服务返回内容无法解码")
		}
	} else if imageURL != "" {
		hosts := append(cfg.ImageHosts, hostOf(imageURL))
		// GPT Image 的 4K PNG 动辄十几 MB，给到 48 MB，免得「下回来一半就报错」
		bytes, err = DownloadMedia(ctx, httpc, imageURL, hosts, 48*1024*1024)
		if err != nil {
			return nil, err
		}
	} else {
		if err := generationResponseError(first, cfg.ImageKey); err != nil {
			return nil, err
		}
		if err := generationResponseError(resp, cfg.ImageKey); err != nil {
			return nil, err
		}
		return nil, apperrImage("图片服务返回内容无法识别")
	}
	result, err := storeGeneratedImage(ctx, id, mediaDir, cfg.ImageModel, bytes)
	if err != nil {
		return nil, err
	}
	if len(skippedRefs) > 0 {
		// 让上层能把「这张图的参考图有 N 张不可用」记进任务结果。
		result["skippedRefs"] = skippedRefs
	}
	return result, nil
}

func storeGeneratedImage(ctx context.Context, id, mediaDir, model string, data []byte) (map[string]any, error) {
	ext, err := DetectMedia(data, "image")
	if err != nil {
		return nil, err
	}
	filename := id + "." + ext
	path := filepath.Join(mediaDir, filename)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	storage.Upload(ctx, path, "/media/"+filename, storage.MimeByExt("."+ext))
	return map[string]any{"url": "/media/" + filename, "source": "live", "model": model}, nil
}
