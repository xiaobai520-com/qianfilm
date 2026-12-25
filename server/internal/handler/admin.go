package handler

import (
	"context"
	"crypto/sha256"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/worker"
)

// AdminHandler 对应原 admin.mjs createAdmin：系统管理员控制台接口。
type AdminHandler struct {
	db   *gorm.DB
	auth *auth.Service
	rt   *provider.Runtime
	env  func(string) string
	// points 用于用户详情里读取共享钱包的实时余额；未配置时为 nil。
	points  *bonnie.PointsClient
	billing *BillingHandler
	jobs    *worker.Store
	// dataDir 用于放客户端安装包（DATA_DIR/apps）。没设置时上传接口直接报错，
	// 而不是把几百 MB 的包写进当前工作目录。
	dataDir string
	// mediaDir 用于小程序轮播图等后台上传的图片，落盘后同步到对象存储。
	mediaDir string
}

// NewAdminHandler 组装系统管理员接口。
func NewAdminHandler(db *gorm.DB, authSvc *auth.Service, rt *provider.Runtime) *AdminHandler {
	return &AdminHandler{db: db, auth: authSvc, rt: rt, env: os.Getenv}
}

// SetDataDir 指定安装包落盘目录（main.go 启动时注入 cfg.DataDir）。
func (h *AdminHandler) SetDataDir(dir string) { h.dataDir = dir }

// SetMediaDir 指定媒体目录（轮播图等后台上传图片）。
func (h *AdminHandler) SetMediaDir(dir string) { h.mediaDir = dir }

// SetBonniePoints 注入 Bonnie 共享积分客户端，供用户详情展示实时余额。
func (h *AdminHandler) SetBonniePoints(client *bonnie.PointsClient) { h.points = client }

func (h *AdminHandler) SetBilling(billing *BillingHandler) { h.billing = billing }

func (h *AdminHandler) SetJobs(jobs *JobHandler) {
	if jobs != nil {
		h.jobs = jobs.store
	}
}

// cfg 取当前配置快照：后台改模型/密钥后，这里拿到的是新值（Runtime 原子换指针）。
func (h *AdminHandler) cfg() *provider.Config { return h.rt.Get() }

// requireAdmin 对应原版 roles.isAdmin 校验：非管理员直接 403。
func (h *AdminHandler) requireAdmin(c *gin.Context) *model.User {
	user := middleware.CurrentUser(c)
	if user == nil || !h.auth.IsAdmin(user.ID) {
		apperr.Fail(c, apperr.WithStatus(403, "此操作仅限系统管理员"))
		return nil
	}
	return user
}

// gatewayModelsCache 缓存中转网关 /v1/models 的模型列表（10 分钟）。
// api.yuanjet.com 是用户自建中转，模型清单以网关实际返回为准；
// 管理后台的「模型名称」下拉候选需要它，写死清单会跟中转脱节。
type gatewayModelSnapshot struct {
	models  []provider.UpstreamModel
	fetched time.Time
}

var gatewayModelsCache = struct {
	sync.Mutex
	entries map[[32]byte]gatewayModelSnapshot
}{entries: make(map[[32]byte]gatewayModelSnapshot)}

func gatewayModels(cfg *provider.Config) []string {
	if cfg == nil {
		return nil
	}
	var ids []string
	base, key := cfg.TextEndpoint()
	for _, model := range gatewayUpstreamModels(base, key) {
		ids = append(ids, model.ID)
	}
	return ids
}

func isBeatAPITextGateway(base string) bool {
	return strings.EqualFold(strings.TrimSuffix(strings.TrimRight(base, "/"), "/models"), provider.BeatAPITextBase)
}

// clearGatewayModelsCache 在后台保存/拉取模型后清空网关清单缓存。
// 否则同一个 base/key 会命中 10 分钟旧快照，套餐权限下拉看起来「没有同步」。
func clearGatewayModelsCache() {
	gatewayModelsCache.Lock()
	gatewayModelsCache.entries = make(map[[32]byte]gatewayModelSnapshot)
	gatewayModelsCache.Unlock()
}

func rememberGatewayModels(base, key string, models []provider.UpstreamModel) {
	if base == "" || key == "" || len(models) == 0 {
		return
	}
	cacheKey := sha256.Sum256([]byte(base + "\x00" + key))
	gatewayModelsCache.Lock()
	gatewayModelsCache.entries[cacheKey] = gatewayModelSnapshot{models: models, fetched: time.Now()}
	gatewayModelsCache.Unlock()
}

func gatewayUpstreamModels(base, key string) []provider.UpstreamModel {
	if base == "" || key == "" {
		return nil
	}
	cacheKey := sha256.Sum256([]byte(base + "\x00" + key))
	gatewayModelsCache.Lock()
	entry := gatewayModelsCache.entries[cacheKey]
	gatewayModelsCache.Unlock()
	if time.Since(entry.fetched) < 10*time.Minute {
		return entry.models
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var models []provider.UpstreamModel
	var err error
	if isBeatAPITextGateway(base) {
		models, err = provider.FetchBeatAPICatalog(ctx, provider.HTTPClient, key, "text")
	} else {
		models, err = provider.FetchUpstreamModels(ctx, provider.HTTPClient, base, key)
	}
	ttlStart := time.Now()
	if err != nil {
		models = entry.models
		ttlStart = ttlStart.Add(-9 * time.Minute)
	}
	gatewayModelsCache.Lock()
	if len(gatewayModelsCache.entries) >= 16 {
		clear(gatewayModelsCache.entries)
	}
	gatewayModelsCache.entries[cacheKey] = gatewayModelSnapshot{models: models, fetched: ttlStart}
	gatewayModelsCache.Unlock()
	return models
}

// 网关模型的能力分类前缀。
//
// 为什么要分类而不是直接铺全量清单：画布的图片节点必须只看到能出图的模型，
// 把 cdance 视频模型放进图片下拉，用户选中后必然报错（而且是一次白跑）。
// 网关是自建中转、随时上新，所以分类用「认得出的前置」，认不出的归文本 ——
// 文本模型选错的代价只是重跑一句话，图片/视频选错是真金白银。
var imageModelPrefixes = []string{
	"doubao-seedream", "seedream", "flux", "dall-e", "gpt-image",
	"qwen-image", "ideogram", "stable-diffusion", "sdxl", "kolors", "hunyuan-image",
}

var videoModelPrefixes = []string{
	"cdance", "seedance", "kling", "hailuo", "minimax-h3", "veo", "runway", "sora", "wan", "vidu",
	// Yuanjet 网关上的 HappyWan / Muse Video：上游 /models 只给 openai
	// endpoint，不给 type/capabilities，必须在这里明确归到视频。
	"happywan", "muse-video", "magi-2",
	// 方舟原生 ID 是 doubao-seedance-* 开头，**不以 seedance 开头**，
	// 上面那条前缀匹配对它无效。漏了这一项，这三个模型会被归进「文本」
	// 下拉（走到 default 分支 addText），用户在画布视频节点根本选不到。
	"doubao-seedance",
}

var speechModelPrefixes = []string{
	"doubao-seed-audio-1-5",
	"minimax-speech", "speech", "tts", "cosyvoice", "fish-speech", "fish-audio",
	"qwen-tts", "qwen2.5-tts", "qwen3-tts", "qwen3.5-tts", "gpt-4o-mini-tts", "doubao-tts", "doubao-seed-tts", "seed-tts",
}

func hasAnyPrefix(id string, prefixes []string) bool {
	low := strings.ToLower(id)
	for _, p := range prefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

// ModelCandidates 把网关模型清单按能力分类，供画布节点下拉使用。
//
// 当前配置的模型一定排在第一位并保证在列 —— 网关拉取可能失败/超时，
// 那时若下拉是空的，用户会以为「这个站点没法选模型」。
func ModelCandidates(cfg *provider.Config) (text, image []string) {
	return configuredModelIDs(cfg, "text"), configuredModelIDs(cfg, "image")
}

func configuredModelIDs(cfg *provider.Config, kind string) []string {
	if kind == "text" && cfg.TextProvider == provider.BeatAPIProvider {
		models := slices.Clone(gatewayModels(cfg))
		for _, id := range append([]string{cfg.TextModel}, cfg.TextModels...) {
			if id != "" && cfg.ModelPlatformFor(kind, id) != provider.BeatAPIProvider && !slices.Contains(models, id) {
				models = append(models, id)
			}
		}
		return models
	}
	if kind == "video" {
		if len(cfg.VideoModels) > 0 {
			return cfg.VideoModels
		}
		if cfg.VideoModel != "" {
			return []string{cfg.VideoModel}
		}
		return []string{}
	}
	settings, _ := provider.SettingsFromConfig(cfg)[kind].(map[string]any)
	current := strOfMap(settings["model"])
	ids := []string{}
	add := func(id string) {
		if id == "" || slices.Contains(ids, id) {
			return
		}
		ids = append(ids, id)
	}
	if current != "" {
		add(current)
	}
	// 后台「拉取上游」后保存的启用模型清单优先并入。即使网关临时拉取失败，
	// 套餐权限下拉也不该丢掉运营已经勾选的模型。
	for _, id := range stringIDsOf(settings["models"]) {
		// 这是该类别下运营明确勾选的模型清单，已经按类别保存，不再二次猜测。
		add(id)
	}
	switch kind {
	case "text":
		for _, id := range cfg.TextModels {
			add(id)
		}
	case "image":
		for _, id := range cfg.ImageModels {
			add(id)
		}
	case "speech":
		for _, id := range cfg.SpeechModels {
			add(id)
		}
	}
	for _, model := range gatewayUpstreamModels(strOfMap(settings["base"]), strOfMap(settings["key"])) {
		if upstreamModelKind(model) == kind {
			add(model.ID)
		}
	}
	return ids
}

// providerStatusMap 对齐原版 providers.mjs providerStatus()：只输出非敏感字段。
func (h *AdminHandler) providerStatusMap() map[string]any {
	cfg := h.cfg()
	textLabel := "兼容文本接口"
	if cfg.TextProvider == "deepseek" {
		textLabel = "DeepSeek"
	}
	videoModels := cfg.VideoModels
	if videoModels == nil {
		videoModels = []string{}
	}
	speechVoices := cfg.SpeechVoices
	if speechVoices == nil {
		speechVoices = []string{}
	}
	return map[string]any{
		"asrReady":          cfg.AsrReady(),
		"mode":              cfg.Mode,
		"visibleWatermark":  cfg.VisibleWatermark,
		"textProvider":      cfg.TextProvider,
		"textProviderLabel": textLabel,
		"textReady":         cfg.TextReady(),
		"imageReady":        cfg.ImageReady(),
		"textModel":         cfg.TextModel,
		"imageModel":        cfg.ImageModel,
		// seedream 用 body.image，GPT Image 走 /images/edits —— 两者都吃参考图，
		// 只按 provider 判断会把 gpt-image 的锁脸入口误关掉。
		"imageReferenceReady": cfg.ImageSupportsReference(),
		"videoReferenceReady": cfg.VideoProvider == "seedance" && h.env("VIDEO_REFERENCE_ENABLED") == "true",
		"videoProvider":       cfg.VideoProvider,
		"videoApiStyle":       cfg.VideoAPIStyle,
		"videoModels":         videoModels,
		"textMaxTokens":       cfg.TextMaxTokens,
		"textIssues":          cfg.TextIssues(),
		"imageIssues":         cfg.ImageIssues(),
		"videoReady":          cfg.VideoReady(),
		"videoIssues":         cfg.VideoIssues(),
		"videoModel":          cfg.VideoModel,
		"videoResolution":     cfg.VideoResolution,
		"voiceReady":          cfg.SpeechReady(),
		"voiceIssues":         cfg.SpeechIssues(),
		"speechModel":         cfg.SpeechModel,
		"speechVoices":        speechVoices,
		"gatewayModels":       gatewayModels(cfg),
	}
}

// auditList 对应原版 audit()：最近 100 条系统管理员操作记录（带操作人用户名）。
func (h *AdminHandler) auditList() []map[string]any {
	rows, err := h.db.Raw(`SELECT a.id, a.action, a.target, a.created_at, COALESCE(u.username,'') actor
		FROM system_admin_audit a LEFT JOIN users u ON u.id=a.actor
		ORDER BY a.created_at DESC LIMIT 100`).Rows()
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, action, target, createdAt, actor string
		if e := rows.Scan(&id, &action, &target, &createdAt, &actor); e != nil {
			continue
		}
		out = append(out, map[string]any{"id": id, "action": action, "target": target, "created_at": createdAt, "actor": actor})
	}
	return out
}

// Dashboard 对应原版 GET /admin：全站统计 + 权限开关 + 模型服务状态 + 操作记录。
func (h *AdminHandler) Dashboard(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	count := func(sql string, args ...any) int64 {
		var n int64
		h.db.Raw(sql, args...).Scan(&n)
		return n
	}
	var mediaBytes int64
	h.db.Raw("SELECT COALESCE(SUM(bytes),0) FROM media_ownership").Scan(&mediaBytes)
	c.JSON(http.StatusOK, map[string]any{
		"users":          count("SELECT COUNT(*) FROM users"),
		"activeUsers":    count("SELECT COUNT(*) FROM users WHERE disabled=0"),
		"projects":       count("SELECT COUNT(*) FROM projects"),
		"mediaBytes":     mediaBytes,
		"activeJobs":     count("SELECT COUNT(*) FROM jobs WHERE status IN ('running','queued')"),
		"paidOrders":     count("SELECT COUNT(*) FROM billing_orders WHERE provider_tx IS NOT NULL"),
		"receivedFen":    count("SELECT COALESCE(SUM(total_fen),0) FROM billing_orders WHERE provider_tx IS NOT NULL"),
		"refundedFen":    count("SELECT COALESCE(SUM(refunded_fen),0) FROM billing_orders"),
		"pendingRefunds": count("SELECT COUNT(*) FROM billing_refunds WHERE status IN ('requested','processing','review')"),
		"auth": map[string]any{
			"guestEnabled":        h.env("GUEST_LOGIN_ENABLED") == "true",
			"registrationEnabled": h.env("REGISTRATION_ENABLED") != "false",
		},
		"billingEnabled":          h.env("BILLING_ENABLED") == "true",
		"freeRegistrationCredits": 0,
		"administratorUnlimited":  true,
		"providers":               h.providerStatusMap(),
		"audit":                   h.auditList(),
	})
}

// Stats 对应 GET /admin/stats：总览页图表的聚合数据。
//
// 只做聚合、不返回明细，数据量固定为「天数 × 几条」，随手刷新也不会拖库。
// 前端拿不到这个接口（老后端）时会退化成用 /admin/jobs 的最近 100 条自己算，
// 所以这里改字段名要同步 art-design-pro 的 src/api/qianfilm.ts。
func (h *AdminHandler) Stats(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	days := 14
	if n, err := strconv.Atoi(c.Query("days")); err == nil && n >= 3 && n <= 90 {
		days = n
	}
	since := time.Now().AddDate(0, 0, -(days-1)).Format("2006-01-02") + " 00:00:00"

	type dayRow struct {
		Date   string `json:"date"`
		Jobs   int64  `json:"jobs"`
		Done   int64  `json:"done"`
		Failed int64  `json:"failed"`
	}
	type signupRow struct {
		Date string `json:"date"`
		Num  int64  `json:"num"`
	}
	type kindRow struct {
		Kind  string `json:"kind"`
		Count int64  `json:"count"`
	}
	type statusRow struct {
		Status string `json:"status"`
		Count  int64  `json:"count"`
	}

	jobDays := []dayRow{}
	h.db.Raw(`SELECT DATE_FORMAT(created_at,'%Y-%m-%d') AS date, COUNT(*) AS jobs,
		COALESCE(SUM(status='completed'),0) AS done,
		COALESCE(SUM(status='failed'),0) AS failed
		FROM jobs WHERE created_at >= ? GROUP BY date ORDER BY date`, since).Scan(&jobDays)

	signupDays := []signupRow{}
	h.db.Raw(`SELECT DATE_FORMAT(created_at,'%Y-%m-%d') AS date, COUNT(*) AS num
		FROM users WHERE created_at >= ? GROUP BY date ORDER BY date`, since).Scan(&signupDays)

	kinds := []kindRow{}
	h.db.Raw(`SELECT COALESCE(NULLIF(kind,''),'unknown') AS kind, COUNT(*) AS count
		FROM jobs GROUP BY kind ORDER BY count DESC`).Scan(&kinds)

	statuses := []statusRow{}
	h.db.Raw(`SELECT COALESCE(NULLIF(status,''),'unknown') AS status, COUNT(*) AS count
		FROM jobs GROUP BY status ORDER BY count DESC`).Scan(&statuses)

	// 把注册数并进按天的行里，顺便补齐没有任务的那几天（前端就不用再做空档填充）
	type dailyOut struct {
		Date    string `json:"date"`
		Jobs    int64  `json:"jobs"`
		Done    int64  `json:"done"`
		Failed  int64  `json:"failed"`
		Signups int64  `json:"signups"`
	}
	byDate := map[string]*dailyOut{}
	out := make([]dailyOut, 0, days)
	start, _ := time.Parse("2006-01-02", time.Now().AddDate(0, 0, -(days-1)).Format("2006-01-02"))
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		out = append(out, dailyOut{Date: d})
		byDate[d] = &out[len(out)-1]
	}
	for _, r := range jobDays {
		if v, ok := byDate[r.Date]; ok {
			v.Jobs, v.Done, v.Failed = r.Jobs, r.Done, r.Failed
		}
	}
	for _, r := range signupDays {
		if v, ok := byDate[r.Date]; ok {
			v.Signups = r.Num
		}
	}

	c.JSON(http.StatusOK, map[string]any{
		"days":     days,
		"daily":    out,
		"kinds":    kinds,
		"statuses": statuses,
	})
}

// Users 对应原版 GET /admin/users：搜索 + 分页（每页 30，含项目数/媒体占用/管理员标记），
// 并补上积分三列（可用 / 冻结 / 已用），口径与 billing.Store.RawBalance 完全一致。
func (h *AdminHandler) Users(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	search := c.Query("search")
	if len(search) > 80 {
		search = search[:80]
	}
	page := 1
	if p, err := strconv.Atoi(c.Query("page")); err == nil && p >= 1 {
		page = p
	}
	const size = 30
	// 注意：这里**不能**传 "%"+search+"%" 再喂给 INSTR。
	// INSTR 不做通配符解析，空搜索时会去找字面子串 "%%"，永远不命中，
	// 用户管理就恒为「共 0 位用户」（线上实测：库里有 60+ 用户，接口返回 total:0）。
	// 传裸关键词即可：空串时 INSTR(x,'') 返回 1 > 0，相当于不过滤。
	term := search
	var total int64
	h.db.Raw("SELECT COUNT(*) FROM users WHERE INSTR(CONCAT(LOWER(username),' ',LOWER(display_name)), LOWER(?)) > 0", term).Scan(&total)
	type adminUserRow struct {
		ID           string `json:"id"`
		Username     string `json:"username"`
		DisplayName  string `json:"displayName"`
		CreatedAt    string `json:"createdAt"`
		Disabled     bool   `json:"disabled"`
		IsAdmin      bool   `json:"isAdmin"`
		Projects     int64  `json:"projects"`
		MediaBytes   int64  `json:"mediaBytes"`
		BonnieWallet bool   `json:"bonnieWallet"`
		// 积分三列。available = 未过期批次里 credits-spent-reserved-revoked 之和；
		// reserved = 全部批次的冻结量（含已过期批次，和 RawBalance 的 held 同口径）。
		Credits   int64 `json:"credits"`   // 累计发放（credits 之和，含过期）
		Available int64 `json:"available"` // 可用
		Reserved  int64 `json:"reserved"`  // 冻结
		Spent     int64 `json:"spent"`     // 已用（累计消费）
	}
	// 别名的写法有讲究：gorm 按 snake_case 匹配结构体字段，
	// 早先写成 `display_name displayName` / `created_at createdAt`，
	// 结果 DisplayName / CreatedAt 恒为空串（后台「昵称」「注册时间」全空白）。
	//
	// 积分子查询用 LEFT JOIN 聚合而不是 4 个标量子查询：一次扫 billing_lots，
	// 每页 30 行也不至于把批次表扫 120 遍。expires_at 是 varchar，写入时统一是
	// UTC ISO 串（stamp() 的 2006-01-02T15:04:05.000Z），定长 24 字符，
	// 字典序比较等价于时间比较。
	//
	// ⚠ 排序规则（2026-11-17 修）：这里**不能**写 `COLLATE utf8mb4_0900_ai_ci`。
	// 0900_ai_ci 是 MySQL 8.0 才有的排序规则，MySQL 5.7 / MariaDB 根本不认这个
	// 名字 —— 整条 SQL 直接报 "Unknown collation"，然后被下面的降级分支吃掉，
	// 表现就是「后台给用户加了积分、列表里所有人可用积分恒为 0」。
	//
	// 原来的写法是想解决 `users.id`(0900_ai_ci) 与 `billing_lots.user_id`
	// (unicode_ci，历史建表遗留) 的 ERROR 1267。用 CAST(... AS BINARY) 做比较
	// 同样能避开 1267，而且只依赖标准 SQL、不绑定 MySQL 8.0：
	// id 是固定格式的 hex/uuid，二进制逐字节比较与大小写不敏感比较结果一致。
	rows := []adminUserRow{}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	// ⚠ 这条 SQL 的失败必须**看得见**，不能吞。
	// 2026-11-16 用户报「用户管理里只看到共 N 位用户，列表一条数据都没有」：
	// 上面那条 COUNT 只查 users 表，永远成功 ⇒ total 有值；
	// 而这条要大查询 LEFT JOIN billing_lots —— BILLING_ENABLED=false 的部署里
	// billing.InitSchema 根本没跑，billing_lots 表不存在，整条查询直接报错。
	// 旧代码 `h.db.Raw(...).Scan(&rows)` 把 error 丢掉了，rows 保持空切片，
	// 接口照样 200 返回 {users: [], total: 103}，前端就只画出「共 103 位用户」。
	//
	// 现在：先试带积分的完整查询；只有「billing_lots 表不存在 / 排序规则不兼容」
	// 这类结构性缺失才降级成「不含积分」的基础查询，并且把原因写进响应
	// （creditsUnavailable），前端据此提示，而不是让人对着 0 猜。
	err := h.db.Raw(`SELECT u.id, u.username, u.display_name AS display_name, u.created_at AS created_at, u.disabled,
		EXISTS(SELECT 1 FROM system_admins a WHERE a.user_id=u.id) AS is_admin,
		(SELECT COUNT(*) FROM ownership o WHERE o.user_id=u.id AND o.kind='project') AS projects,
		(SELECT COALESCE(SUM(bytes),0) FROM media_ownership m WHERE m.user_id=u.id) AS media_bytes,
		COALESCE(LENGTH(u.bonnie_sub)>0,0) AS bonnie_wallet,
		COALESCE(l.credits,0) AS credits, COALESCE(l.available,0) AS available,
		COALESCE(l.reserved,0) AS reserved, COALESCE(l.spent,0) AS spent
		FROM users u
		LEFT JOIN (
			SELECT CAST(user_id AS BINARY) AS uid,
				SUM(credits) AS credits,
				SUM(CASE WHEN expires_at>? THEN credits-spent-reserved-revoked ELSE 0 END) AS available,
				SUM(reserved) AS reserved,
				SUM(spent) AS spent
			FROM billing_lots GROUP BY CAST(user_id AS BINARY)
		) l ON l.uid=CAST(u.id AS BINARY)
		WHERE INSTR(CONCAT(LOWER(u.username),' ',LOWER(u.display_name)), LOWER(?)) > 0
		ORDER BY u.created_at DESC LIMIT ? OFFSET ?`, now, term, size, (page-1)*size).Scan(&rows).Error
	// creditsUnavailable 标记「积分列不是真实余额」。
	// 降级时前端必须能看见，否则用户加完积分看到一片 0，只会以为发放没生效。
	creditsUnavailable := ""
	if err != nil {
		log.Printf("[admin] 用户列表（含积分）查询失败，回退为基础查询: %v", err)
		creditsUnavailable = err.Error()
		rows = []adminUserRow{}
		// 基础查询：只取用户自身的列 + 项目数/占用，不碰 billing_lots。
		// 积分列保持 0，前端会显示「0 可用」，比整张列表空白好得多。
		err = h.db.Raw(`SELECT u.id, u.username, u.display_name AS display_name, u.created_at AS created_at, u.disabled,
			EXISTS(SELECT 1 FROM system_admins a WHERE a.user_id=u.id) AS is_admin,
			(SELECT COUNT(*) FROM ownership o WHERE o.user_id=u.id AND o.kind='project') AS projects,
			(SELECT COALESCE(SUM(bytes),0) FROM media_ownership m WHERE m.user_id=u.id) AS media_bytes,
			COALESCE(LENGTH(u.bonnie_sub)>0,0) AS bonnie_wallet,
			0 AS credits, 0 AS available, 0 AS reserved, 0 AS spent
			FROM users u
			WHERE INSTR(CONCAT(LOWER(u.username),' ',LOWER(u.display_name)), LOWER(?)) > 0
			ORDER BY u.created_at DESC LIMIT ? OFFSET ?`, term, size, (page-1)*size).Scan(&rows).Error
	}
	if err != nil {
		// 连基础查询都失败：这不该再用「空列表」掩盖，直接把原因报给后台。
		log.Printf("[admin] 用户列表查询失败: %v", err)
		apperr.Fail(c, apperr.WithStatus(500, "用户列表查询失败："+err.Error()))
		return
	}
	if rows == nil {
		rows = []adminUserRow{}
	}
	for i := range rows {
		rows[i].Disabled = boolVal(rows[i].Disabled)
	}
	c.JSON(http.StatusOK, map[string]any{
		"users": rows, "total": total, "page": page, "pageSize": size,
		"creditsUnavailable": creditsUnavailable,
	})
}

func boolVal(b bool) bool { return b }

// UserPatch 对应原版 PATCH /admin/users/:id：停用/启用 + 改昵称。
//
// 2026-11-16 用户要求「用户列表要能编辑用户」：这里的「编辑」落在
// 昵称（display_name）与启用状态，密码仍然走一次性重置授权码（UserReset），
// 不在后台明文设置 —— 后台能看到明文密码是最不该留下的口子。
func (h *AdminHandler) UserPatch(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	// 用指针区分「没传这个字段」和「传了空值」：
	// 只传 displayName 时不碰 disabled，只传 disabled 时不碰昵称。
	var input struct {
		Disabled    *bool   `json:"disabled"`
		DisplayName *string `json:"displayName"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		apperr.Fail(c, apperr.New("参数无效"))
		return
	}
	if input.Disabled == nil && input.DisplayName == nil {
		apperr.Fail(c, apperr.New("没有需要更新的字段"))
		return
	}
	var name string
	if input.DisplayName != nil {
		name = strings.TrimSpace(*input.DisplayName)
		if name == "" || len([]rune(name)) > 64 {
			apperr.Fail(c, apperr.New("昵称须为 1–64 字"))
			return
		}
	}
	target := &model.User{}
	if err := h.db.Where("id = ?", c.Param("id")).First(target).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(404, "用户不存在"))
		return
	}
	// 停用相关分支只在真的传了 disabled 时才走
	hasDisabled := input.Disabled != nil
	disabled := false
	if hasDisabled {
		disabled = *input.Disabled
		if target.ID == actor.ID && disabled {
			apperr.Fail(c, apperr.WithStatus(409, "不能停用当前管理员账号"))
			return
		}
	}
	err := h.auth.UpdateAccount(c.Request.Context(), target.ID, func(tx *gorm.DB) error {
		if hasDisabled && disabled && h.auth.IsAdmin(target.ID) {
			var activeAdmins int64
			tx.Raw("SELECT COUNT(*) FROM system_admins a JOIN users u ON u.id=a.user_id WHERE u.disabled=0").Scan(&activeAdmins)
			if activeAdmins <= 1 {
				return apperr.WithStatus(409, "必须保留一个可用管理员")
			}
		}
		if hasDisabled && !disabled && target.Disabled {
			maxAccounts := int64(50)
			if v := h.env("MAX_ACCOUNTS"); v != "" {
				if n, e := strconv.ParseInt(v, 10, 64); e == nil {
					maxAccounts = n
				}
			}
			var activeUsers int64
			tx.Raw("SELECT COUNT(*) FROM users WHERE disabled=0").Scan(&activeUsers)
			if activeUsers >= maxAccounts {
				return apperr.WithStatus(409, "可用账号名额已满，请先停用其他账号或调整账号上限")
			}
		}
		if input.DisplayName != nil {
			if e := tx.Model(&model.User{}).Where("id = ?", target.ID).
				Update("display_name", name).Error; e != nil {
				return e
			}
		}
		if hasDisabled {
			if e := tx.Model(&model.User{}).Where("id = ?", target.ID).Update("disabled", disabled).Error; e != nil {
				return e
			}
		}
		if hasDisabled && disabled {
			if e := tx.Where("user_id = ?", target.ID).Delete(&model.Session{}).Error; e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	action := "rename-user"
	if hasDisabled {
		action = "enable-user"
		if disabled {
			action = "disable-user"
		}
	}
	h.auth.AdminAudit(actor.ID, action, target.ID)
	c.JSON(http.StatusOK, map[string]any{"ok": true, "displayName": name})
}

// UserReset 对应原版 POST /admin/users/:id/reset：签发一次性重置密码授权码。
func (h *AdminHandler) UserReset(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	target := &model.User{}
	if err := h.db.Where("id = ?", c.Param("id")).First(target).Error; err != nil || target.Disabled {
		apperr.Fail(c, apperr.WithStatus(404, "用户不存在或已停用"))
		return
	}
	grant, err := h.auth.IssueGrant("reset", target.Username)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	h.auth.AdminAudit(actor.ID, "issue-password-reset", target.ID)
	c.JSON(http.StatusOK, grant)
}

// JobsList 对应原版 GET /admin/jobs：最近 100 条任务（含用户名与项目标题）。
func (h *AdminHandler) JobsList(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	type adminJobRow struct {
		ID           string `json:"id"`
		RunID        string `json:"-"`
		Kind         string `json:"kind"`
		Status       string `json:"status"`
		Progress     int    `json:"progress"`
		Error        string `json:"error"`
		CreatedAt    string `json:"created_at"`
		UpdatedAt    string `json:"updated_at"`
		UserID       string `json:"userId"`
		Username     string `json:"username"`
		ProjectTitle string `json:"projectTitle"`
		AudioTask    bool   `json:"audioTask"`
	}
	rows := []adminJobRow{}
	// 注意两点：
	//  1) 不能用 `any` 承接联表字段。GORM 扫描 interface{} 列会报
	//     "unsupported data type" 并中断后续列赋值，表现就是 userId/username/
	//     projectTitle 全是 null。这里统一用 COALESCE 兜成字符串。
	//  2) 不要绕 ownership 表：本项目的归属直接落在 jobs.owner_id /
	//     projects.owner_id 上，ownership 表实际是空的，联它必然全 null。
	const audioTask = `(j.kind IN ('speech', 'voice-design') OR (j.kind IN ('batch', 'canvas-node') AND
		JSON_SEARCH(IF(JSON_VALID(j.input), j.input, '{}'), 'one', 'speech', NULL, '$.targets[*].kind') IS NOT NULL))`
	const projectTitle = `COALESCE(NULLIF(p.title,''), NULLIF(a.name,''),
		SUBSTRING(JSON_UNQUOTE(JSON_EXTRACT(IF(JSON_VALID(p.data), p.data, '{}'), '$.title')),1,80), '')`
	from := h.db.WithContext(c.Request.Context()).Table("jobs j").
		Joins("LEFT JOIN users u ON u.id=j.owner_id").
		Joins("LEFT JOIN projects p ON p.id=j.project_id").
		Joins("LEFT JOIN library a ON a.id=j.project_id AND a.owner_id=j.owner_id")
	if c.Query("category") == "audio" {
		from = from.Where(audioTask)
	}
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(keyword) + "%"
		from = from.Where(`(j.id LIKE ? ESCAPE '!' OR u.username LIKE ? ESCAPE '!' OR `+projectTitle+` LIKE ? ESCAPE '!' OR j.kind LIKE ? ESCAPE '!')`, pattern, pattern, pattern, pattern)
	}
	page := 0
	limit, offset := 100, 0
	var total int64
	if c.Query("page") != "" {
		var err error
		page, err = strconv.Atoi(c.Query("page"))
		if err != nil || page < 1 || page > 1000000 {
			apperr.Fail(c, apperr.New("无效的任务页码"))
			return
		}
		if err := from.Session(&gorm.Session{}).Count(&total).Error; err != nil {
			apperr.Fail(c, apperr.WithStatus(500, "读取生成任务数量失败"))
			return
		}
		limit = 20
		offset = (page - 1) * limit
	}
	if err := from.Select(`j.id, COALESCE(j.run_id,'') run_id, j.kind, j.status, j.progress, COALESCE(j.error,'') error,
		j.created_at, j.updated_at,
		COALESCE(j.owner_id,'') user_id, COALESCE(u.username,'') username,
		` + projectTitle + ` project_title, ` + audioTask + ` audio_task`).
		Order("j.created_at DESC, j.id DESC").Limit(limit).Offset(offset).Scan(&rows).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取生成任务失败"))
		return
	}
	if h.jobs != nil {
		for i := range rows {
			row := &rows[i]
			job := model.Job{ID: row.ID, RunID: row.RunID, Status: row.Status, Progress: row.Progress}
			h.jobs.ReadProgress(c.Request.Context(), &job)
			row.Progress = job.Progress
			if !job.UpdatedAt.IsZero() {
				row.UpdatedAt = job.UpdatedAt.Format(time.RFC3339Nano)
			}
		}
	}
	if page != 0 {
		c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
		return
	}
	c.JSON(http.StatusOK, rows)
}

// AuditList 对应原版 GET /admin/audit。
func (h *AdminHandler) AuditList(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	c.JSON(http.StatusOK, h.auditList())
}
