package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config 对应原项目通过 env 注入的全部配置项。
type Config struct {
	Env          string
	Port         int
	PublicOrigin string
	BasePath     string
	TrustProxy   bool

	MySQLDSN  string
	RedisAddr string
	RedisPass string
	RedisDB   int

	JWTSecret    string
	SessionTTL   time.Duration
	MaxAccounts  int
	RegEnabled   bool
	GuestEnabled bool

	// 腾讯云短信（手机号注册/登录验证码）。
	// 六项全齐才算开通；缺任何一项发码接口直接回「短信服务未配置」，
	// 不会出现「前端显示已发送、用户永远收不到」这种半开状态。
	SMSProvider   string // 目前只实现 tencent，留空按 tencent 处理
	SMSSecretID   string
	SMSSecretKey  string
	SMSSdkAppID   string
	SMSSignName   string
	SMSTemplateID string
	SMSRegion     string
	BonnieBaseURL string

	DataDir     string
	MediaDir    string
	FFmpegPath  string
	FFprobePath string

	// OSS：配置齐全即启用；任一为空则全部走本地磁盘。
	OSSEndpoint        string
	StorageKind        string // cos / oss，留空按 endpoint 自动判断
	OSSBucket          string
	OSSAccessKeyID     string
	OSSAccessKeySecret string
	// OSSPublicBase CDN 或自定义域名（https://cdn.example.com），留空用 bucket.endpoint
	OSSPublicBase string
	// OSSPrefix 对象前缀，默认 media/
	OSSPrefix string
	// MediaLocalRetention 本地媒体热缓存保留期（启用云端存储后才生效，0=不清理）。
	// 超过这个时间且已确认存在于云端的本地文件会被后台清理，服务器磁盘才不会无限增长。
	MediaLocalRetention time.Duration
	// MediaBackfill 是否在启动后把本地存量素材补传到云端（补完才清得掉）。
	MediaBackfill bool
	// CacheTTL 热点读缓存的基准秒数，非正数使用默认值。
	CacheTTL int

	TextModel      string
	ImageModel     string
	SpeechModel    string
	VideoProviders string

	// DramaAPIBaseURL 短剧数据源（小影 API 红果短剧）。
	// 留空 = 关闭短剧模块，前端入口自动隐藏、接口回 503。
	// 可以只写到域名，客户端会自己补 /api/dramas/hongguo。
	DramaAPIBaseURL string
	// DramaEnabled 短剧模块总开关。默认开；关掉后 /config 会告知前端隐藏入口。
	DramaEnabled bool

	WorkerConcurrency          int
	GenerationSubmitsPerMinute int
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		return v == "true" || v == "1"
	}
	return def
}

func Load() (*Config, error) {
	c := &Config{
		Env:          env("APP_ENV", "local"),
		Port:         envInt("PORT", 8080),
		PublicOrigin: env("PUBLIC_ORIGIN", "http://localhost:5173"),
		BasePath:     env("APP_BASE_PATH", ""),
		TrustProxy:   envBool("TRUST_PROXY", false),
		MySQLDSN:     env("MYSQL_DSN", "root:123456@tcp(127.0.0.1:3306)/qianfilm?charset=utf8mb4&parseTime=True&loc=Local"),
		RedisAddr:    redisAddress(),
		RedisPass:    env("REDIS_PASSWORD", ""),
		RedisDB:      envInt("REDIS_DB", 0),

		JWTSecret:    env("JWT_SECRET", ""),
		SessionTTL:   time.Duration(envInt("SESSION_TTL_HOURS", 168)) * time.Hour,
		MaxAccounts:  envInt("MAX_ACCOUNTS", 50),
		RegEnabled:   envBool("REGISTRATION_ENABLED", true),
		GuestEnabled: envBool("GUEST_LOGIN_ENABLED", false),

		// 腾讯云短信。TENCENT_SMS_* 是部署模板里的正式命名；
		// 旧的 SMS_* 是历史写法，两者都认，避免旧机器升级后突然发不出码。
		SMSProvider:   env("SMS_PROVIDER", "tencent"),
		SMSSecretID:   env("TENCENT_SMS_SECRET_ID", env("SMS_SECRET_ID", "")),
		SMSSecretKey:  env("TENCENT_SMS_SECRET_KEY", env("SMS_SECRET_KEY", "")),
		SMSSdkAppID:   env("TENCENT_SMS_SDK_APP_ID", env("SMS_SDK_APP_ID", "")),
		SMSSignName:   env("TENCENT_SMS_SIGN_NAME", env("SMS_SIGN_NAME", "")),
		SMSTemplateID: env("TENCENT_SMS_TEMPLATE_ID", env("SMS_TEMPLATE_ID", "")),
		SMSRegion:     env("TENCENT_SMS_REGION", env("SMS_REGION", "ap-guangzhou")),
		BonnieBaseURL: env("BONNIE_BASE_URL", "https://iam.yuanjet.com"),

		DataDir:     env("DATA_DIR", "./data"),
		MediaDir:    "",
		FFmpegPath:  env("FFMPEG_PATH", "ffmpeg"),
		FFprobePath: env("FFPROBE_PATH", "ffprobe"),

		StorageKind:         env("STORAGE_KIND", ""),
		OSSEndpoint:         env("OSS_ENDPOINT", ""),
		OSSBucket:           env("OSS_BUCKET", ""),
		OSSAccessKeyID:      env("OSS_ACCESS_KEY_ID", ""),
		OSSAccessKeySecret:  env("OSS_ACCESS_KEY_SECRET", ""),
		OSSPublicBase:       env("OSS_PUBLIC_BASE", ""),
		OSSPrefix:           env("OSS_PREFIX", "media/"),
		MediaLocalRetention: time.Duration(envInt("MEDIA_LOCAL_RETENTION_MINUTES", 1440)) * time.Minute,
		MediaBackfill:       envBool("MEDIA_BACKFILL", true),
		CacheTTL:            envInt("CACHE_TTL_SECONDS", 60),

		TextModel:      env("TEXT_MODEL", "deepseek-flash"),
		ImageModel:     env("IMAGE_MODEL", "doubao-seedream-5.0-pro"),
		SpeechModel:    env("TTS_MODEL", "qwen-tts-latest"),
		VideoProviders: env("VIDEO_PROVIDERS", ""),

		// 红果短剧接口当前免签名，所以默认就指向官方地址。
		// 关掉整个模块用 DRAMA_ENABLED=false（比清空 URL 更明确，
		// 因为 env() 把空值当成「未设置」，写空字符串清不掉）。
		DramaAPIBaseURL: env("DRAMA_API_URL", "https://www.xiaoyingapi.com"),
		DramaEnabled:    envBool("DRAMA_ENABLED", true),

		// 0 = 不设上限：有多少排队任务就并行多少（用户数决定并发）。
		// 想限流再改成 1（全局串行）或 N（硬上限）。
		WorkerConcurrency:          envInt("WORKER_CONCURRENCY", 0),
		GenerationSubmitsPerMinute: envInt("GENERATION_SUBMITS_PER_MINUTE", 30),
	}
	c.MediaDir = c.DataDir + "/media"

	if c.JWTSecret == "" {
		if c.Env == "local" {
			c.JWTSecret = "local-dev-only-secret-change-me"
		} else {
			return nil, fmt.Errorf("JWT_SECRET 未配置")
		}
	}
	return c, nil
}

func redisAddress() string {
	if address, ok := os.LookupEnv("REDIS_ADDR"); ok {
		return address
	}
	return "127.0.0.1:6379"
}
