package provider

import (
	"os"
	"regexp"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
)

// Config 对应 providers.mjs 的 providerConfig()：全部由环境变量注入。
type Config struct {
	Mode string // demo | live

	TextProvider  string // compatible | deepseek
	TextBase      string
	TextKey       string
	TextModel     string
	TextModels    []string
	TextMaxTokens int
	TextTimeout   int // 秒
	// PublicOrigin 对外站点源地址，用于把 /media 相对路径补成视觉模型可访问的绝对地址。
	PublicOrigin string

	// TextReasoningEffort 覆盖 GLM 系列的思考档位（TEXT_REASONING_EFFORT）。
	//
	// 空串 = 默认 "none"（关掉思考）。原因：GLM 在这条兼容网关上不认
	// thinking:{type:"disabled"}，只有 reasoning_effort 生效，而思考 token 和
	// 正文共用 max_tokens —— 大剧本下正文会被砍成半截 JSON（finish_reason=length）。
	// 填 "auto" 表示不传该参数、保留服务商默认思考；也可填 low/medium/high。
	TextReasoningEffort string

	// StoryboardStreamPersist 分镜分批的「中间落库」开关，默认 false（原子入库）。
	//
	// true ：每完成一批就把累计镜头写进项目，用户能边生成边看到（代价是
	//        生成过程中项目里会出现时长未平衡的半成品，失败后会残留）。
	// false：全部批次成功后才一次性写回，要么全有要么全无。
	StoryboardStreamPersist bool

	ImageProvider string // compatible | seedream
	ImageBase     string
	ImageKey      string
	ImageModel    string
	ImageModels   []string
	ImageSize     string
	ImageQuality  string
	ImageHosts    []string

	VideoProvider   string
	VideoAPIStyle   string
	VideoBase       string
	VideoKey        string
	VideoModel      string
	VideoModels     []string
	VideoHosts      []string
	VideoTimeout    int // 毫秒
	VideoPollMs     int // 毫秒
	VideoResolution string
	// VideoDefaultResolutions 保存各模型在当前工作区的已计价默认清晰度。
	VideoDefaultResolutions map[string]string
	// 参考视频生成开关（对应 env.VIDEO_REFERENCE_ENABLED）。
	VideoReferenceEnabled bool

	SpeechBase   string
	SpeechKey    string
	SpeechModel  string
	SpeechModels []string
	// SpeechGatewayModel 对齐原版 speechGatewayModel：真正发给网关的 model 名
	// （TTS_API_MODEL），为空时回退到 SpeechModel（TTS_MODEL）。
	SpeechGatewayModel string
	SpeechVoices       []string

	// ASR 原声字幕识别（本地 faster-whisper），对应原项目 env.ASR_PYTHON / ASR_MODEL_PATH。
	ASRPython    string
	ASRModelPath string

	// 配额相关，对应原项目 access.mjs 用到的 env。
	// 设置页的「存储空间 / AI 创作服务」直接展示这些值，默认值与旧版保持一致。
	UserStorageMB        int
	TotalStorageMB       int
	UserProjectLimit     int
	UserDailyAILimit     int
	TotalDailyAILimit    int
	AIUsageLimitsEnabled bool

	VisibleWatermark bool
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// LoadConfig 对应 providerConfig(env)。
// normalizeVideoAPIStyle 只保留两种现役格式：Seedance 原生（native）和
// Yuanjet 统一网关（yuanjet）。旧部署里可能存着早已下线的第三种格式，
// 这里统一回落到 yuanjet，避免升级后因为历史配置启动失败。
func normalizeVideoAPIStyle(style string) string {
	style = strings.ToLower(strings.TrimSpace(style))
	if style == "native" || style == "yuanjet" {
		return style
	}
	return "yuanjet"
}

func LoadConfig() (*Config, error) {
	textProvider := envStr("TEXT_PROVIDER", "compatible")
	if textProvider != "compatible" && textProvider != "deepseek" {
		return nil, apperr.New("TEXT_PROVIDER 只支持 compatible 或 deepseek")
	}
	deepseek := textProvider == "deepseek"
	textBase := envStr("TEXT_API_BASE_URL", "")
	if deepseek {
		textBase = envStr("DEEPSEEK_API_BASE_URL", "https://api.deepseek.com")
	}
	textModel := envStr("TEXT_MODEL", "")
	if textModel == "" && deepseek {
		textModel = "deepseek-flash"
	}
	// 默认 32768：这条网关（api.yuanjet.com）是多上游通道，约 1/8 的请求会
	// 落到强制思考的通道，kimi-k3 单次 reasoning 实测可达 7.6k token。默认
	// 8192 时这些请求必然把正文截断（「本次响应因输出截断」反复出现）。
	// deepseek 官方模型支持更大，单独给 65536。
	maxTokens := 32768
	if strings.HasPrefix(strings.ToLower(textModel), "deepseek-") {
		maxTokens = 65536
	}
	if v := os.Getenv("TEXT_MAX_TOKENS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			maxTokens = n
		}
	}
	textTimeout := 180
	if v := os.Getenv("TEXT_TIMEOUT_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			textTimeout = n
		}
	}

	splitHosts := func(key string) []string {
		out := []string{}
		for _, part := range strings.Split(os.Getenv(key), ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
		return out
	}
	splitModels := func(key string) []string {
		out := []string{}
		for _, part := range strings.Split(os.Getenv(key), ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
		return out
	}

	videoTimeout := 15 * 60 * 1000
	if v := os.Getenv("VIDEO_TIMEOUT_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			videoTimeout = n * 1000
		}
	}
	// 轮询间隔：原项目用 VIDEO_POLL_SECONDS（秒），v2 也兼容 VIDEO_POLL_MS（毫秒）。
	videoPoll := 5000
	if v := os.Getenv("VIDEO_POLL_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			videoPoll = n * 1000
		}
	}
	if v := os.Getenv("VIDEO_POLL_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1000 {
			videoPoll = n
		}
	}

	voices := []string{"male-qn-qingse", "female-yujie", "male-qn-jingying"}
	if v := os.Getenv("TTS_VOICES"); v != "" {
		if parsed := splitModels("TTS_VOICES"); len(parsed) > 0 {
			voices = parsed
		}
	}

	return &Config{
		Mode: func() string {
			if os.Getenv("GENERATION_MODE") == "live" {
				return "live"
			}
			return "demo"
		}(),
		TextProvider: textProvider,
		TextBase:     strings.TrimRight(textBase, "/"),
		// provider=deepseek 时允许只填 DEEPSEEK_API_KEY（与原项目 env 习惯一致），
		// 否则统一用 TEXT_API_KEY。
		TextKey:             envStr("TEXT_API_KEY", envStr("DEEPSEEK_API_KEY", "")),
		TextModel:           textModel,
		TextMaxTokens:       maxTokens,
		TextTimeout:         textTimeout,
		PublicOrigin:        strings.TrimRight(os.Getenv("PUBLIC_ORIGIN"), "/"),
		TextReasoningEffort: os.Getenv("TEXT_REASONING_EFFORT"),
		// 默认关闭：分镜要「要么全有要么全无」，中间态会残留半成品分镜。
		StoryboardStreamPersist: strings.EqualFold(os.Getenv("STORYBOARD_STREAM_PERSIST"), "true"),

		ImageProvider: envStr("IMAGE_PROVIDER", "compatible"),
		ImageBase:     strings.TrimRight(os.Getenv("IMAGE_API_BASE_URL"), "/"),
		ImageKey:      os.Getenv("IMAGE_API_KEY"),
		ImageModel:    os.Getenv("IMAGE_MODEL"),
		ImageSize: func() string {
			if v := os.Getenv("IMAGE_SIZE"); v != "" {
				return v
			}
			if os.Getenv("IMAGE_PROVIDER") == "seedream" {
				return "1K"
			}
			return "1024x1024"
		}(),
		ImageHosts: splitHosts("IMAGE_DOWNLOAD_HOSTS"),

		VideoProvider: envStr("VIDEO_PROVIDER", "none"),
		VideoAPIStyle: normalizeVideoAPIStyle(envStr("VIDEO_API_STYLE", "native")),
		VideoBase:     strings.TrimRight(os.Getenv("VIDEO_API_BASE_URL"), "/"),
		VideoKey:      os.Getenv("VIDEO_API_KEY"),
		VideoModel: func() string {
			if v := os.Getenv("VIDEO_MODEL"); v != "" {
				return v
			}
			if os.Getenv("VIDEO_PROVIDER") == "seedance" {
				return "cdance2.0-mini-0807"
			}
			return "wan2.7-t2v"
		}(),
		VideoModels: func() []string {
			raw := os.Getenv("VIDEO_MODELS")
			if raw == "" {
				raw = os.Getenv("VIDEO_MODEL")
			}
			if raw == "" {
				if os.Getenv("VIDEO_PROVIDER") == "seedance" {
					raw = "cdance2.0-mini-0807"
				} else {
					raw = "wan2.7-t2v"
				}
			}
			parts := []string{}
			for _, p := range strings.Split(raw, ",") {
				if p = strings.TrimSpace(p); p != "" {
					parts = append(parts, p)
				}
			}
			return availableVideoModels(parts)
		}(),
		VideoHosts:   splitHosts("VIDEO_DOWNLOAD_HOSTS"),
		VideoTimeout: videoTimeout,
		VideoPollMs:  videoPoll,
		VideoResolution: func() string {
			if v := os.Getenv("VIDEO_RESOLUTION"); v != "" {
				return v
			}
			if os.Getenv("VIDEO_PROVIDER") == "seedance" {
				return "480p"
			}
			return "720P"
		}(),
		VideoReferenceEnabled: os.Getenv("VIDEO_REFERENCE_ENABLED") == "true",

		SpeechBase:         strings.TrimRight(os.Getenv("TTS_API_BASE_URL"), "/"),
		SpeechKey:          os.Getenv("TTS_API_KEY"),
		SpeechModel:        envStr("TTS_MODEL", "qwen-tts-latest"),
		SpeechGatewayModel: envStr("TTS_API_MODEL", ""),
		// 内置音色库补在后面：AI 按人物资料挑出的音色必须能被校验放行。
		SpeechVoices: MergeCatalogVoices(voices),

		ASRPython:    envStr("ASR_PYTHON", ""),
		ASRModelPath: envStr("ASR_MODEL_PATH", ""),

		UserStorageMB:        envInt("USER_STORAGE_MB", 100),
		TotalStorageMB:       envInt("TOTAL_STORAGE_MB", 4096),
		UserProjectLimit:     envInt("USER_PROJECT_LIMIT", 30),
		UserDailyAILimit:     envInt("USER_DAILY_AI_LIMIT", 20),
		TotalDailyAILimit:    envInt("TOTAL_DAILY_AI_LIMIT", 200),
		AIUsageLimitsEnabled: os.Getenv("AI_USAGE_LIMITS_ENABLED") != "false",

		VisibleWatermark: os.Getenv("GENERATION_VISIBLE_WATERMARK") == "true",
	}, nil
}

// TextIssues 对应 providerStatus 的 textIssues。
func (c *Config) TextIssues() []string {
	issues := []string{}
	if !validBase(c.TextBase) {
		issues = append(issues, "请配置有效的文本 API 根地址")
	}
	if c.TextModel == "" {
		issues = append(issues, "请配置 TEXT_MODEL")
	}
	if c.TextProvider == "deepseek" && c.TextKey == "" {
		issues = append(issues, "请在本机 .env 填写 DEEPSEEK_API_KEY（或 TEXT_API_KEY），然后重启服务")
	}
	// live 模式下没有 key 只会在生成时报 401，这里提前暴露，避免用户以为"生成了但没内容"。
	if c.Mode == "live" && c.TextKey == "" && c.TextProvider != "deepseek" {
		issues = append(issues, "请在本机 .env 填写 TEXT_API_KEY，然后重启服务")
	}
	return issues
}

// ImageIssues 对应 providerStatus 的 imageIssues。
func (c *Config) ImageIssues() []string {
	issues := []string{}
	if !validBase(c.ImageBase) || c.ImageModel == "" || c.ImageKey == "" {
		issues = append(issues, "图片模型尚未配置，可直接上传图片")
	}
	if c.ImageProvider != "compatible" && c.ImageProvider != "seedream" {
		issues = append(issues, "图片接口类型无效")
	}
	return issues
}

// VideoIssues 对应 video-provider.mjs 的 videoIssues()。
func (c *Config) VideoIssues() []string {
	issues := []string{}
	if c.VideoAPIStyle != "native" && c.VideoAPIStyle != "yuanjet" {
		issues = append(issues, "视频接口格式配置无效")
	}
	if c.VideoProvider != "dashscope" && c.VideoProvider != "seedance" {
		issues = append(issues, "视频生成服务尚未配置，可先上传 MP4")
		return issues
	}
	if !validBase(c.VideoBase) || c.VideoKey == "" {
		issues = append(issues, "视频接口配置不完整，请核对服务地址与密钥")
	}
	if c.VideoProvider == "seedance" {
		// yuanjet 的 /videos 契约除 cdance 外还提供 minimax-h3 与方舟原生
		// doubao-seedance-* 系列，模型名不在 cdance 规则里。
		//
		// 方舟原生 ID 单独放行：它们的形状是 doubao-seedance-2-5-flash-261115
		// 这种「版本-能力-日期」，塞进 cdance 的正则只会互相污染
		// （cdance 那条要求 `-\d{4}` 结尾，方舟这条要求 `-\d{6}`）。
		okModel := regexp.MustCompile(`^cdance2\.[05](?:-fast|-mini)?-\d{4}$`).MatchString(c.VideoModel) ||
			isArkSeedance(c.VideoModel)
		if !okModel && !(c.VideoModel == "minimax-h3" && c.VideoAPIStyle == "yuanjet") {
			issues = append(issues, "Seedance 模型名称无效")
		}
	} else if !regexp.MustCompile(`^wan2\.7-t2v(?:-\d{4}-\d{2}-\d{2})?$`).MatchString(c.VideoModel) {
		issues = append(issues, "当前视频适配器支持万相 2.7 文生视频模型")
	}
	resolutions := videoResolutions(c.VideoModel)
	if !containsStr(resolutions, strings.ToLower(c.VideoResolution)) && !containsStr(resolutions, c.VideoResolution) {
		issues = append(issues, "视频分辨率配置无效")
	}
	return issues
}

// SpeechIssues 对应 speech-provider.mjs 的 speechIssues()。
// 原版校验：base 合法 + key + model + voices 非空，否则提示「独立配音尚未配置，可继续上传声音并混音」。
func (c *Config) SpeechIssues() []string {
	valid := validBase(c.SpeechBase) && c.SpeechKey != "" && c.SpeechModel != "" && len(c.SpeechVoices) > 0
	if valid {
		return []string{}
	}
	return []string{"独立配音尚未配置，可继续上传声音并混音"}
}

// TextReady 等便捷判定。
func (c *Config) TextReady() bool   { return len(c.TextIssues()) == 0 }
func (c *Config) ImageReady() bool  { return len(c.ImageIssues()) == 0 }
func (c *Config) VideoReady() bool  { return len(c.VideoIssues()) == 0 }
func (c *Config) SpeechReady() bool { return len(c.SpeechIssues()) == 0 }

// AsrReady 对应原项目 asrReady:Boolean(env.ASR_PYTHON && env.ASR_MODEL_PATH)：
// 本地 faster-whisper 的 Python 解释器与模型路径都配置才算就绪。
func (c *Config) AsrReady() bool {
	return c.ASRPython != "" && c.ASRModelPath != ""
}

// AsrHint 指出 ASR 到底缺哪一项，避免各处各自硬编码「尚未安装」。
// 入队校验（handler.validateJob）与识别执行（provider.AnalyzeSubtitles）
// 共用同一句提示，管理员看哪条报错都知道该配 .env 的哪一行。
func (c *Config) AsrHint() string {
	switch {
	case c.ASRPython == "" && c.ASRModelPath == "":
		return "原声字幕识别尚未安装：未配置 ASR_PYTHON 与 ASR_MODEL_PATH（本地 faster-whisper）"
	case c.ASRPython == "":
		return "原声字幕识别尚未安装：未配置 ASR_PYTHON（faster-whisper 环境的 python.exe 路径）"
	case c.ASRModelPath == "":
		return "原声字幕识别尚未安装：未配置 ASR_MODEL_PATH（faster-whisper 模型目录）"
	}
	return "原声字幕识别尚未安装"
}

// AssertReady 对应 assertProviderReady(config, kind)。
func (c *Config) AssertReady(kind string) error {
	var issues []string
	switch kind {
	case "text":
		issues = c.TextIssues()
	case "image":
		issues = c.ImageIssues()
	case "video":
		issues = c.VideoIssues()
	case "speech":
		issues = c.SpeechIssues()
	}
	if len(issues) > 0 {
		return apperr.WithStatus(409, joinIssues(issues))
	}
	return nil
}

func joinIssues(issues []string) string {
	out := ""
	for i, s := range issues {
		if i > 0 {
			out += "；"
		}
		out += s
	}
	return out
}

func validBase(value string) bool {
	if value == "" {
		return false
	}
	// Go 的 url.Parse 不抛异常但会宽松解析，这里校验协议即可；
	// 带账号密码或 query 的地址不合法。
	if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		return false
	}
	if strings.Contains(value, "@") || strings.Contains(value, "?") || strings.Contains(value, "#") {
		return false
	}
	return true
}
