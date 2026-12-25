package router

import (
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/cache"
	"qianfilm/internal/drama"
	"qianfilm/internal/handler"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/sms"
	"qianfilm/internal/storage"
)

// verifyNotifyRoutes 支付回调路径自检。
//
// notify_url 是下单时写给微信/支付宝的**绝对地址**（billing.NotifyPath），
// 一旦它和真正注册的路由对不上，回调就 100% 打空，而且后端一条日志/一条
// billing_webhook_logs 都不会有 —— 现场表现就是「钱付了、订单永远待支付、积分不到账」。
// 历史坑：API 前缀从 /api 改成 /qianapi 时，providers.go 里那两处字符串是照抄原版
// Node 的 "/api/billing/notify/..."，没有跟着改，于是所有回调都发到了不存在的路径。
func verifyNotifyRoutes(r *gin.Engine) {
	// 注意：真正注册的是 `/billing/notify/:channel`，而 NotifyPath 返回的是
	// `/billing/notify/wechat` 这种字面量。早期这里直接拿字面量去和 rt.Path 做
	// 全等比较，`:channel` 永远不可能等于 `wechat` → 每次启动都误报两条
	// 「未注册，支付回调会被打到空路径」。明明是好的，却把排查方向带偏
	// （历史事故里真出过一次前缀写错，误报让真故障变得难以分辨）。
	// 所以改成按「段」匹配：注册路径里的 `:xxx` / `*xxx` 可匹配任意一段。
	want := []string{
		billing.NotifyPath("wechat"),
		billing.NotifyPath("alipay"),
	}
	routes := r.Routes()
	for _, path := range want {
		found := false
		for _, rt := range routes {
			if rt.Method != http.MethodPost {
				continue
			}
			if routePathMatches(rt.Path, path) {
				found = true
				break
			}
		}
		if !found {
			log.Printf("[billing] 警告：POST %s 未注册，支付回调会被打到空路径（检查 billing.NotifyPrefix 与路由前缀）", path)
		}
	}
}

// routePathMatches 判断 gin 注册的路径模式是否覆盖某个具体路径。
// 支持 `:name`（匹配一段）与 `*name`（匹配剩余部分）两种通配。
func routePathMatches(pattern, target string) bool {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	ts := strings.Split(strings.Trim(target, "/"), "/")
	for i := 0; i < len(ps); i++ {
		if i >= len(ts) {
			// 模式比目标长：只有当前这一段是 *name 时才可能匹配（* 可匹配空）
			return strings.HasPrefix(ps[i], "*")
		}
		if strings.HasPrefix(ps[i], "*") {
			return true
		}
		if strings.HasPrefix(ps[i], ":") {
			continue
		}
		if ps[i] != ts[i] {
			return false
		}
	}
	return len(ps) == len(ts)
}

// storageName 供健康检查确认当前媒体存储驱动。
func storageName() string {
	d := storage.Default()
	if !d.Remote() {
		return "local"
	}
	return d.Name()
}

type Deps struct {
	Auth        *auth.Service
	Projects    *repo.ProjectRepo
	Secure      bool
	Jobs        *handler.JobHandler
	Media       *handler.MediaHandler
	Canvas      *handler.CanvasHandler
	Billing     *handler.BillingHandler
	BonnieDrama *handler.BonnieDramaHandler
	// 全量迁移新增
	RT       *provider.Runtime
	DB       *gorm.DB
	DataDir  string
	MediaDir string
	FFmpeg   string
	FFprobe  string
	// Drama 短剧数据源客户端（nil = 未启用，接口回 503）
	Drama *drama.Client
	// SMS 腾讯云短信客户端（nil 或未配置 = 发码接口回 503，并说明未配置）
	SMS                      *sms.Client
	Bonnie                   *bonnie.Client
	MiniAppID, MiniAppSecret string
	MiniContentSafety        *handler.MiniContentSafety
	// AllowedOrigins 额外放行的跨域来源。
	// 现在默认由 AllowOriginFunc 全放行，这里保留给需要白名单的特殊部署。
	AllowedOrigins []string
	// AllowOriginFunc 按来源动态判定。默认返回 true，直接放开所有 Origin；
	// 设置后优先于 AllowedOrigins，见 gin-contrib/cors 的 validOrigin。
	AllowOriginFunc func(origin string) bool
}

// isScannerProbe 判断是否为外部扫描器的路径探测。
// 这些请求不是业务流量，返回 204 即可，不必落日志也不必给 404 交互。
func isScannerProbe(p string) bool {
	lower := strings.ToLower(p)
	prefixes := []string{"/demo/", "/wp-", "/.env", "/.git", "/phpmyadmin", "/vendor/", "/config/"}
	for _, s := range prefixes {
		if strings.HasPrefix(lower, s) {
			return true
		}
	}
	suffixes := []string{".jsp", ".php", ".asp", ".aspx", ".cgi", ".sql"}
	for _, s := range suffixes {
		if strings.HasSuffix(lower, s) {
			return true
		}
	}
	return false
}

// New 组装全部路由。路径与原项目保持一致，
// 前端把 hash 路由换成 axios 调用即可，接口层无需改动。
func New(d Deps) *gin.Engine {
	r := gin.New()

	// 静默丢弃外部扫描器的探测请求（/demo/*.jsp、/.env、/wp-admin 之类）。
	// 必须放在 gin.Logger 之前：Logger 在命中时就会写日志，
	// 摆在后面虽然能拦住响应，但日志照样刷屏，掩盖真正的业务请求。
	r.Use(func(c *gin.Context) {
		if isScannerProbe(c.Request.URL.Path) {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	})

	// An in-flight authorization can still send a code to the retired callback URL.
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		SkipPaths: []string{apipath.Join("/auth/bonnie/callback")},
		Skip: func(c *gin.Context) bool {
			return strings.HasPrefix(c.Request.URL.Path, apipath.Join(provider.SeedAudioReferencePath))
		},
	}), gin.Recovery())
	r.Use(apperr.Recovery()) // 必须在 gin.Recovery 之后，保证错误体格式统一

	// 跨域必须在这里注册，不能放到 main.go 里 engine.Use()。
	// gin 在注册路由那一刻就把当前中间件链固化进 handlers 里，
	// 之后再 Use 只影响此后新注册的路由 —— 而 main.go 拿到 engine 时
	// 所有路由早就注册完了，那段 engine.Use(cors...) 实际上一条都没生效。
	// 现场表现：H5 独立域名 / 小程序开发者工具发真实 Origin 时，
	// 预检 OPTIONS 拿不到 Access-Control-Allow-Origin，浏览器直接拦请求。
	if len(d.AllowedOrigins) > 0 || d.AllowOriginFunc != nil {
		r.Use(cors.New(cors.Config{
			AllowOrigins: d.AllowedOrigins,
			// 默认全放行：App / H5 / 小程序 / file:// / 自定义域名的 Origin
			// 不可穷举，白名单漏一个就会 403，前端通常显示成「网络异常」。
			AllowOriginFunc: d.AllowOriginFunc,
			// 小程序 wx.request 不支持 PATCH，见下方 MethodOverride；
			// 这里仍放行 PATCH，给 H5/直连 HTTP 客户端留正常通道。
			AllowMethods: []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
			// Authorization 是 Bearer 通道必需；X-Qianfilm-Token-Auth 让客户端
			// 声明「我要响应体里的 token」，预检不放过它登录就永远拿不到令牌。
			// X-Toonflow-Workspace 是白模预演节点插件自带的请求头（它按参考项目的
			// 约定带上，值固定为 1），不在白名单里时 /api/singleAgent/* 的预检
			// 会被 cors 直接 AbortWithStatus(403) 且响应体为空。
			AllowHeaders: []string{
				"Content-Type", "Authorization", "X-CSRF-Token", "X-Qianfilm-Workspace",
				"X-Qianfilm-Token-Auth", "X-Qianfilm-Client", "X-Toonflow-Workspace",
				// Bonnie direct MCP (Streamable HTTP).
				"Mcp-Session-Id", "MCP-Protocol-Version", "Last-Event-ID", "Idempotency-Key",
			},
			ExposeHeaders:    []string{"Mcp-Session-Id"},
			AllowCredentials: true,
			MaxAge:           12 * time.Hour,
		}))
	}

	r.GET("/health", func(c *gin.Context) {
		var depth int64
		if d.Jobs != nil {
			depth, _ = d.Jobs.QueueDepth(c.Request.Context())
		}
		c.JSON(http.StatusOK, gin.H{
			"ok": true, "queueDepth": depth,
			"storage": storageName(), "cache": cache.Default().Stats(),
		})
	})

	// 运营后台是静态产物，放在站点目录 web/admin-pro/，由 nginx 直接托管，
	// 后端不参与（不需要额外 location，也不用重启服务）。

	authH := handler.NewAuthHandler(d.Auth, d.Secure)
	authH.SetSMS(d.SMS)
	authH.SetBonnie(d.Bonnie)
	authH.SetMiniPhone(d.MiniAppID, d.MiniAppSecret)
	authH.SetMiniContentSafety(d.MiniContentSafety)
	adminH := handler.NewAdminHandler(d.DB, d.Auth, d.RT)
	canvasSkills := handler.CanvasSkillHandler{DB: d.DB}
	adminH.SetJobs(d.Jobs)
	// 客户端安装包落盘目录（DATA_DIR/apps），为空时上传接口会明确报错
	adminH.SetDataDir(d.DataDir)
	adminH.SetMediaDir(d.MediaDir)
	if d.Billing != nil {
		adminH.SetBonniePoints(d.Billing.BonniePoints())
		adminH.SetBilling(d.Billing)
	}
	projH := handler.NewProjectHandler(d.Projects)
	recycleH := handler.NewRecycleHandler(d.DB, d.Projects)
	wfH := handler.NewWorkflowHandler(d.Projects)
	shotH := handler.NewShotHandler(d.Projects, d.MediaDir, d.FFmpeg)
	// 保存生成设置要按「当前视频模型」校验清晰度（480p/720p/768p/1080p/2k 各不相同）
	if d.RT != nil {
		wfH.SetRuntime(d.RT)
		shotH.SetRuntime(d.RT)
	}
	dubH := handler.NewDubbingHandler(d.Projects)
	assetH := handler.NewAssetHandler(d.Projects, d.DB)
	editorH := handler.NewEditorHandler(d.Projects)
	exportH := handler.NewExportHandler(d.Projects, d.FFmpeg, d.FFprobe)
	workspaceH := handler.NewWorkspaceHandler(d.RT, d.DB, d.FFprobe)
	workspaceH.SetMiniContentSafety(d.MiniContentSafety)
	// 白模预演（TrumanMap）节点需要一套真实文件系统读写的宿主接口
	wsFSH := handler.NewWorkspaceFSHandler(d.DataDir)
	// 以及一组 /ai/* 模型与生成兼容接口
	aiH := handler.NewAIGatewayHandler(d.RT, d.DB)
	aiH.SetJobs(d.Jobs)
	// 视频/图片 → 三维场景规格需要服务端抽帧
	aiH.SetMedia(d.MediaDir, d.FFmpeg, d.FFprobe)
	// 白模预演的内置创作 Agent：内存态会话 + NDJSON 流，工具执行交给节点自己
	saH := handler.NewSingleAgentHandler(d.RT, d.DB, aiH)
	// /config 需要 videoCatalog（清晰度单价 + 分段预计积分）
	if d.Billing != nil {
		workspaceH.SetBilling(d.Billing)
		aiH.SetBilling(d.Billing)
		// 项目模型选择使用套餐配置。
		projH.SetBilling(d.Billing)
		// 对齐原版 auth.hooks.registered：注册成功即发赠送积分、绑邀请码。
		authH.SetOnRegistered(d.Billing.OnRegistered)
	}
	// /config 里的 dramaReady：路由确实注册了才置 true，
	// 避免「导航显示入口但接口 404」这种半开状态。
	workspaceH.SetDramaReady(d.Drama != nil && d.Drama.Enabled())
	diagH := handler.NewDiagnosticsHandler(d.RT, d.DB, d.DataDir, d.FFmpeg, d.FFprobe)
	libH := handler.NewLibraryHandler(d.DB, d.Projects, d.RT)
	writingH := handler.NewWritingHandler(d.DB, d.Projects)
	novelCatH := handler.NewNovelCatalogHandler(d.DB, novelCoverDir(d.MediaDir))
	// 功能开关（后台可关「选题书目」等入口）+ 书目数据集状态/手动导入
	featH := handler.NewFeaturesHandler(d.DB, d.DataDir, d.Billing, d.MiniContentSafety)
	galH := handler.NewGalleryHandler(d.DB, d.Projects, d.DataDir, d.MediaDir, d.FFmpeg, d.FFprobe)
	galH.SetMiniContentSafety(d.MiniContentSafety)
	profileH := handler.NewProfileHandler(d.DB)
	dramaH := handler.NewDramaHandler(d.Drama)
	if d.MediaDir != "" {
		handler.SetMediaDir(d.MediaDir)
	}

	// /media/* 静态素材：需登录并检查媒体归属，
	// 不走 CSRF（GET/HEAD 幂等）。挂在 /api 之外，URL 形态与原版一致。
	if d.Media != nil {
		m := r.Group("/media", middleware.Auth(d.Auth), middleware.RequireUser())
		m.GET("/:name", d.Media.Serve)
		m.HEAD("/:name", d.Media.Serve)
	}

	api := r.Group(apipath.Prefix)
	serveSeedAudioReference := func(c *gin.Context) { provider.ServeSeedAudioReference(c.Writer, c.Request, c.Param("token")) }
	api.GET(provider.SeedAudioReferencePath+":token", serveSeedAudioReference)
	api.HEAD(provider.SeedAudioReferencePath+":token", serveSeedAudioReference)
	api.Use(middleware.Auth(d.Auth))
	// 媒体地址出网关时统一改写为 OSS/CDN（本地模式为空操作）。
	api.Use(middleware.MediaPublicURL())
	// 写操作后失效列表缓存，保证「改完立刻能看到」。
	api.Use(middleware.InvalidateUserListCache())
	{
		a := api.Group("/auth")
		a.GET("/session", authH.Session)
		a.POST("/sms-challenge", authH.SMSChallenge)
		a.GET("/sms-challenge/:id/:kind", authH.SMSChallengeImage)
		a.POST("/bonnie/phone/code", authH.BonniePhoneCode)
		a.POST("/bonnie/login", authH.BonnieLogin)
		// 密码登录：只保留给运营后台管理员和小程序旧通道。
		// 网页普通用户统一走 Bonnie；非管理员且没有 X-Qianfilm-Token-Auth
		// 的登录会在 handler 里被拒绝。
		a.POST("/login", authH.Login)
		a.POST("/register", authH.Register)
		// 手机号体系：发码 / 手机号注册 / 手机号验证码登录。
		// 三条都在登录前，不能挂 RequireUser；发码内部有 60 秒冷却 + 单条有效期频控。
		a.POST("/phone/code", authH.PhoneCode)
		a.POST("/register-phone", authH.RegisterWithPhone)
		a.POST("/login-phone", authH.LoginWithPhone)
		a.POST("/wechat/mini", authH.WechatPhoneLogin)
		// 绑定/换绑手机号需要已登录 + CSRF。
		a.POST("/bind-phone", middleware.RequireUser(), middleware.CSRF(), authH.BindPhone)
		a.POST("/guest", authH.Guest)
		a.POST("/logout", middleware.CSRF(), authH.Logout)
		a.POST("/password", middleware.RequireUser(), middleware.CSRF(), authH.ChangePassword)
		// 已登录的千影账号通过手机号验证关联 Bonnie。
		a.POST("/bonnie/link/phone", middleware.RequireUser(), middleware.CSRF(), authH.BonnieLinkPhone)
		a.POST("/bonnie/unlink", middleware.RequireUser(), middleware.CSRF(), authH.BonnieUnlink)
		// 原版是 PATCH /auth/profile；设置页「保存资料」依赖它
		a.PATCH("/profile", middleware.RequireUser(), middleware.CSRF(), authH.Profile)

		// Bonnie direct MCP. The endpoint is the published product URL; every
		// request carries a five-minute JWT issued by Bonnie IAM and is resolved
		// to the linked Qianfilm account by `sub`. It must not require a
		// browser session or CSRF token.
		if d.BonnieDrama != nil {
			mcpGroup := api.Group("/integrations/bonnie/v1")
			mcpGroup.Use(d.BonnieDrama.MCPAuth())
			mcpGroup.Any("/mcp", gin.WrapH(d.BonnieDrama.MCPHandler()))
			mcpGroup.GET(handler.BonnieAudioArtifactPath+":id", d.BonnieDrama.DownloadAudio)
			mcpGroup.HEAD(handler.BonnieAudioArtifactPath+":id", d.BonnieDrama.DownloadAudio)
		}

		// 用户协议 / 隐私协议：登录页未登录也要能读，所以放在 RequireUser 之前。
		api.GET("/legal/:slug", adminH.LegalDoc)
		// 首页轮播图：PC 和小程序分开，匿名只读启用条目。
		api.GET("/miniapp/banners", adminH.BannersPublic(model.BannerMiniApp))
		if d.MiniContentSafety != nil {
			api.GET(handler.MiniMediaReviewPath+":file", d.MiniContentSafety.AuditMedia)
			api.HEAD(handler.MiniMediaReviewPath+":file", d.MiniContentSafety.AuditMedia)
		}
		api.GET("/pc/banners", adminH.BannersPublic(model.BannerPC))
		api.GET("/home/styles", adminH.HomeStyles)
		api.GET("/timeline-media", adminH.TimelineMedia)
		api.GET("/home/styles/image/:id", adminH.HomeStyleImage)
		// Public homepage previews. Private works and personalized feeds still require a session.
		api.GET("/gallery", galH.Feed)
		api.GET("/gallery/works/:id", galH.Get)
		api.GET("/gallery/works/:id/cover", galH.Cover)
		api.GET("/gallery/works/:id/video", galH.Video)

		// 需要登录 + CSRF 的业务接口
		s := api.Group("")
		s.Use(middleware.RequireUser(), middleware.CSRF())
		s.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(repo.TrackMedia(c.Request.Context(), d.DB, middleware.UserID(c)))
			c.Next()
		})
		{
			s.GET("/config", workspaceH.Config)
			s.GET("/canvas/templates", adminH.CanvasTemplates)
			s.GET("/canvas/skills", canvasSkills.List)
			s.POST("/canvas/skills", canvasSkills.CreatePersonal)
			s.DELETE("/canvas/skills/:id", canvasSkills.DeletePersonal)
			s.GET("/diagnostics", diagH.Inspect)
			s.GET("/preferences", workspaceH.GetPreferences)
			s.PATCH("/preferences/locale", workspaceH.PatchLocale)
			s.POST("/preferences/styles", workspaceH.PostStyles)
			s.GET("/folders", workspaceH.ListFolders)
			s.POST("/folders", workspaceH.AddFolder)
			s.PATCH("/folders/:id", workspaceH.RenameFolder)
			s.POST("/upload", workspaceH.Upload)

			// 白模预演：节点插件的工作区文件系统（list/read/write/rename/remove/mkdir）
			s.GET("/workspaces/directories", wsFSH.Directories)
			s.POST("/workspaces/directories", wsFSH.CreateDirectory)
			s.GET("/workspaces/files/list", wsFSH.List)
			s.GET("/workspaces/files/read", wsFSH.Read)
			s.PUT("/workspaces/files/write", wsFSH.Write)
			s.POST("/workspaces/files/rename", wsFSH.Rename)
			s.DELETE("/workspaces/files/remove", wsFSH.Remove)
			s.POST("/workspaces/files/mkdir", wsFSH.Mkdir)

			// 白模预演节点的 AI 兼容接口（前端把 /api/ai/* 改写到 /qianapi/ai/*）
			s.GET("/ai/models", aiH.Models)
			s.GET("/ai/media/models", aiH.MediaModels)
			s.POST("/ai/media/price", aiH.Price)
			s.POST("/ai/generate", aiH.Generate)
			// 视频抽帧与场景分析。AI 识图单独走计费任务。
			s.POST("/ai/scene/from-video", aiH.SceneFromVideo)
			s.POST("/ai/media/generate", aiH.MediaGenerate)
			s.POST("/ai/media/tasks/status", aiH.MediaTaskStatus)
			s.POST("/ai/media/tasks/cancel", aiH.MediaTaskCancel)
			s.GET("/nodes/get", aiH.Nodes)
			s.GET("/settings/get", aiH.Settings)
			s.GET("/settings/personalization/get", aiH.Settings)
			s.GET("/agent/skills", aiH.Skills)
			s.GET("/skills/read", aiH.Skills)
			s.GET("/tools/get", aiH.Tools)

			// 白模预演节点的内置创作 Agent（一句话自动布景）。
			// 节点侧路径写死 /api/singleAgent/*，前端代理改写到 /qianapi/singleAgent/*。
			s.POST("/singleAgent/create", saH.Create)
			s.POST("/singleAgent/run", saH.Run)
			s.POST("/singleAgent/answer", saH.Answer)
			s.POST("/singleAgent/toolResult", saH.ToolResult)
			s.POST("/singleAgent/control", saH.Control)

			// 全局资产库
			s.GET("/assets", libH.List)
			s.POST("/assets", libH.Create)
			s.POST("/assets/organize", libH.Organize)
			s.POST("/assets/from-project", libH.FromProject)
			s.GET("/assets/:id", libH.Get)
			s.PATCH("/assets/:id", libH.Patch)
			// 彻底删除（区别于 PATCH {archived:true} 的归档）。资产中心与项目工作台共用，
			// 后端会自己判断命中的是全局库资产还是某个项目里的资产。
			s.DELETE("/assets/:id", libH.Delete)
			// 从「人物简介」识别资料/性格/标志（只读，结果由前端确认后走 PATCH 落库）
			s.POST("/assets/:id/profile-suggest", libH.SuggestProfile)
			// 旧版音色生成入口提示刷新。当前客户端通过 jobs 报价和入队。
			s.POST("/assets/:id/voice-design", libH.DesignVoice)
			// 角色音色历史：列出/回滚该角色保存过的音色快照（对齐 Tago voice-history）。
			s.GET("/assets/:id/voice-history", libH.VoiceHistory)
			s.POST("/assets/:id/voice-history/:hid", libH.UseVoiceHistory)
			// 全局资产库的生成任务（图片/配音）：素材库条目没有项目，
			// 走独立入队口，任务以资产 id 作为 project_id + input.library。
			if d.Jobs != nil {
				s.POST("/assets/:id/jobs", d.Jobs.LibraryEnqueue)
				s.POST("/assets/:id/jobs/quote", d.Jobs.LibraryQuote)
				s.GET("/projects/:id/director-image", d.Jobs.DirectorImage(d.MediaDir))
			}

			s.GET("/projects", projH.List)
			s.POST("/projects", projH.Create)
			s.POST("/projects/import", exportH.Import)
			s.GET("/projects/:id", projH.Get)
			s.PATCH("/projects/:id", projH.Update)
			s.DELETE("/projects/:id", projH.Delete)
			s.GET("/projects/:id/history", projH.History)
			s.POST("/projects/:id/archive", projH.Archive)
			s.POST("/projects/:id/restore", projH.Restore)
			s.POST("/projects/:id/copy", exportH.Copy)
			s.GET("/projects/:id/export", exportH.Export)

			// 回收站：重新识别替换掉的镜头/分段/视频/分镜图，60 天自动清除。
			// 恢复是「写回项目」，所以和项目接口一样要求 CSRF。
			s.GET("/recycle", recycleH.List)
			s.GET("/recycle/:id", recycleH.Get)
			s.POST("/recycle/:id/restore", recycleH.Restore)
			s.DELETE("/recycle/:id", recycleH.Delete)
			s.DELETE("/recycle", recycleH.Clear)

			// 分集全套（对齐原 index.mjs）
			s.POST("/projects/:id/episodes", wfH.AddEpisode)
			s.PATCH("/projects/:id/episodes/:eid", wfH.PatchEpisode)
			s.PATCH("/projects/:id/episodes/:eid/segments", wfH.PatchSegments)
			s.PATCH("/projects/:id/episodes/:eid/generation", wfH.PatchGeneration)
			s.PATCH("/projects/:id/episodes/:eid/delivery", wfH.PatchDelivery)
			s.POST("/projects/:id/episodes/:eid/editor", editorH.Execute)
			s.POST("/projects/:id/episodes/:eid/segments/:segment/export", exportH.ExportSegment)
			s.POST("/projects/:id/episode-merge", projH.EpisodeMerge)
			s.GET("/projects/:id/episode-merge/:mergeId", projH.GetEpisodeMerge)
			s.PUT("/projects/:id/episode-merge/:mergeId", projH.SaveEpisodeMerge)
			s.PATCH("/projects/:id/episodes/:eid/dubbing", dubH.Patch)

			// 镜头（capture 需要 ffmpeg）
			s.POST("/projects/:id/episodes/:eid/shots", shotH.Add)
			s.POST("/projects/:id/episodes/:eid/shots/reorder", shotH.Reorder)
			s.GET("/projects/:id/episodes/:eid/shot-asset-usage", shotH.ShotAssetUsage)
			s.POST("/projects/:id/episodes/:eid/shot-asset-replacement", shotH.ReplaceShotAssets)
			s.POST("/projects/:id/episodes/:eid/shot-asset-replacement/undo", shotH.UndoShotAssetReplacement)
			s.PATCH("/projects/:id/episodes/:eid/shots/:sid", shotH.Patch)
			s.POST("/projects/:id/episodes/:eid/shots/:sid/capture", shotH.Capture)
			// 镜头卡片「完整提示词」：返回本集每个镜头/每个分段**真正发给视频模型**的提示词。
			// 必须是 GET（纯读取，不写库、不烧模型、不生成计费）。
			s.GET("/projects/:id/episodes/:eid/shot-prompts", shotH.Prompts)
			// 保存用户在「分段提示词」面板里手改的整段提示词（写 direction.promptOverride）。
			s.PATCH("/projects/:id/episodes/:eid/segment-prompts", shotH.PatchSegmentPrompts)
			s.POST("/projects/:id/segment-prompts/replace", shotH.ReplacePromptText)
			// 批量补封面：给「有视频但没有封面图」的镜头抽帧，写回 generatedLastFrame。
			// 真实库里大多数镜头只有视频、没跑过分镜图，列表卡片就是一片灰块。
			s.POST("/projects/:id/episodes/:eid/covers", shotH.SyncCovers)

			// 项目资产
			s.POST("/projects/:id/assets", assetH.Create)
			s.PATCH("/projects/:id/assets/:aid", assetH.Patch)
			s.POST("/projects/:id/assets/:aid/link", assetH.Link)
			s.POST("/projects/:id/assets/:aid/remove", assetH.Remove)
			s.POST("/projects/:id/assets/:aid/restore", assetH.Restore)
			// 彻底删除项目内资产（区别于上面的 remove：那只从「当前这一集」移出）。
			s.DELETE("/projects/:id/assets/:aid", assetH.Delete)

			// 短剧模块（红果短剧数据源代理）。
			// 全部 GET：上游是只读目录数据，本端不做任何写操作，所以不需要 CSRF。
			// 放在 RequireUser 组里，未登录看不到，也避免被外部当免费中转刷。
			if d.Drama != nil && d.Drama.Enabled() {
				s.GET("/dramas/categories", dramaH.Categories)
				s.GET("/dramas/rank", dramaH.Rank)
				s.GET("/dramas/list", dramaH.List)
				s.GET("/dramas/search", dramaH.Search)
				s.GET("/dramas/play", dramaH.Play)
				// 详情挂在 /dramas/detail/:seriesId 而不是 /dramas/:seriesId：
				// gin 的路由树不允许同一段既有静态名（categories/rank/list…）
				// 又有通配参数，混写会在启动时直接 panic。
				s.GET("/dramas/detail/:seriesId/episodes", dramaH.EpisodeList)
				s.GET("/dramas/detail/:seriesId", dramaH.Detail)
			}

			// 画布（对应原 canvas-items / canvas-plan）
			if d.Canvas != nil {
				s.POST("/projects/:id/canvas-items", d.Canvas.AddItem)
				s.POST("/projects/:id/canvas-plan", d.Canvas.Plan)
				// 视频节点拆轨与人声分离。
				s.POST("/projects/:id/audio-extract", d.Canvas.ExtractAudio)
				// 画布节点 → 本集镜头：画布产物只存节点，合成只认 shots，
				// 这条是两者之间唯一的搬运通道（不重跑模型、不计费）。
				s.POST("/projects/:id/canvas-to-shots", d.Canvas.ToShots)
			}

			// 文本编辑类
			s.POST("/projects/:id/episode-actions", wfH.EpisodeActions)
			s.POST("/projects/:id/text-drafts", wfH.TextDrafts)

			// 任务队列：创建/列表/详情/取消 + SSE 实时推送
			if d.Jobs != nil {
				s.POST("/projects/:id/jobs", d.Jobs.Enqueue)
				s.GET("/jobs", d.Jobs.List)
				s.GET("/jobs/events", d.Jobs.Events)
				s.GET("/jobs/:id", d.Jobs.Get)
				s.GET("/jobs/:id/segment-video", d.Jobs.SegmentVideo)
				s.POST("/jobs/:id/cancel", d.Jobs.Cancel)
			}

			// 小说库 + 创作模板（对应原 writing-store.mjs）
			s.GET("/writing/books", writingH.ListBooks)
			s.POST("/writing/books", writingH.CreateBook)
			s.GET("/writing/books/:id", writingH.GetBook)
			s.PATCH("/writing/books/:id", writingH.PatchBook)
			s.POST("/writing/books/:id/project", writingH.BookProject)
			s.GET("/writing/books/:id/history", func(c *gin.Context) { writingH.History(c, "books") })
			s.POST("/writing/books/:id/restore", func(c *gin.Context) { writingH.Restore(c, "books") })
			s.GET("/writing/templates", writingH.ListTemplates)
			s.POST("/writing/templates", writingH.CreateTemplate)
			s.GET("/writing/templates/:id", writingH.GetTemplate)
			s.PATCH("/writing/templates/:id", writingH.PatchTemplate)
			s.GET("/writing/templates/:id/history", func(c *gin.Context) { writingH.History(c, "templates") })
			s.POST("/writing/templates/:id/restore", func(c *gin.Context) { writingH.Restore(c, "templates") })

			// 外部书目（追书神器 10 万本，只有书目没有正文），供小说库找选题。
			// 只读 + Redis；元信息挂在 /meta/ 下，避免与 /:id 裸参数段冲突
			// （gin 同一层不允许静态段和参数段混用）。
			s.GET("/novels/catalog", novelCatH.List)
			s.GET("/novels/catalog/meta/categories", novelCatH.Categories)
			s.GET("/novels/catalog/meta/stats", novelCatH.Stats)
			// 封面代理：源站图床会偶发「200 + 0 字节」，由后端回源并落盘兜底。
			// 必须写在 /:id 之前（gin 静态段优先，但显式放前面更清楚）。
			s.GET("/novels/catalog/cover", novelCatH.Cover)
			// 章节正文：解析源站 /read/<id>/pN.html 的 HTML（不碰接口）。
			// 注意必须放在 /:id 之前，且它有两段路径，gin 不会与 /:id 冲突，
			// 但放在一起读起来更清楚。
			s.GET("/novels/catalog/:id/chapter", novelCatH.ReadChapter)
			s.GET("/novels/catalog/:id", novelCatH.Detail)

			// 广场：导出的成片公开后在这里展示，可评论 / 点赞。
			// 注意 gin 同一层不能混静态段（lookup / works）与裸参数段，
			// 所以详情一律挂在 /gallery/works/:id 下，不写 /gallery/:id。
			s.GET("/gallery/lookup", galH.Lookup)
			s.POST("/gallery/works", galH.Publish)
			s.POST("/projects/:id/publish-canvas", galH.PublishCanvas)
			s.POST("/gallery/works/:id/copy-canvas", galH.CopyCanvas)
			s.POST("/gallery/works/:id/visibility", galH.SetVisibility)
			s.POST("/gallery/works/:id/remove", galH.Remove)
			s.POST("/gallery/works/:id/like", galH.Like)
			s.GET("/gallery/works/:id/comments", galH.Comments)
			s.POST("/gallery/works/:id/comments", galH.AddComment)
			s.POST("/gallery/comments/:cid/remove", galH.RemoveComment)

			// 个人中心 + 关注。用户名下的关注按钮走 /users/:id/follow，
			// 与 /users/:id 同层同参数名，Gin 不会冲突。
			s.GET("/profile", profileH.Me)
			s.GET("/users/:id", profileH.User)
			s.POST("/users/:id/follow", profileH.Follow)
			s.GET("/following/ids", profileH.FollowingIDs)

			// 账务 / 推广 / 团队（对应原 billing/service.mjs + teams.mjs）
			if d.Billing != nil {
				b := s.Group("/billing")
				b.GET("", d.Billing.Overview)
				b.GET("/bonnie-wallet", d.Billing.BonnieWallet)
				b.POST("/quote", d.Billing.QuoteRoute)
				b.POST("/orders", d.Billing.CreateOrder)
				b.GET("/orders", d.Billing.ListOrders)
				b.GET("/orders/:oid", d.Billing.GetOrder)
				b.POST("/orders/:oid/checkout", d.Billing.Checkout)
				b.POST("/orders/:oid/xpay", d.Billing.XpayCheckout)
				b.POST("/orders/:oid/query", d.Billing.QueryOrder)
				b.POST("/orders/:oid/close", d.Billing.CloseOrder)
				b.POST("/orders/:oid/refund", d.Billing.RequestRefund)
				b.POST("/wechat-authorize", d.Billing.WechatAuthorize)
				b.GET("/promotion", d.Billing.PromotionSummary)
				b.POST("/promotion/bind", d.Billing.PromotionBind)
				b.POST("/promotion/:action", d.Billing.PromotionAction)
				b.GET("/admin", d.Billing.AdminOverview)
				b.POST("/admin/products", d.Billing.AdminSaveProduct)
				b.POST("/admin/products/delete", d.Billing.AdminDeleteProduct)
				b.GET("/admin/benefits", d.Billing.AdminBenefits)
				b.POST("/admin/benefits", d.Billing.AdminSaveBenefits)
				b.POST("/admin/benefits/delete", d.Billing.AdminDeletePlan)
				b.GET("/admin/entitlements", d.Billing.AdminEntitlements)
				b.POST("/admin/entitlements", d.Billing.AdminSaveEntitlements)
				b.POST("/admin/reference-catalog", d.Billing.AdminReferenceCatalog)
				b.POST("/admin/orders/:oid", d.Billing.AdminQueryOrder)
				b.POST("/admin/refunds/:id", d.Billing.AdminRefundsAction)
				b.POST("/admin/holds/:id", d.Billing.AdminHoldsAction)
				b.GET("/admin/bonnie-points", d.Billing.AdminBonniePoints)
				b.POST("/admin/bonnie-points/:id", d.Billing.AdminBonniePointAction)
				b.GET("/admin/invoices", d.Billing.AdminInvoicesList)
				b.POST("/admin/invoices/:id", d.Billing.AdminInvoiceAction)
				b.GET("/admin/promotion", d.Billing.AdminPromotion)
				b.POST("/admin/promotion/:action", d.Billing.AdminPromotionAction)
				b.POST("/admin/promotion/:action/:subid", d.Billing.AdminPromotionAction)
				b.GET("/admin/credit-policy", d.Billing.AdminCreditPolicy)
				b.POST("/admin/credit-policy", d.Billing.AdminCreditPolicy)
				b.GET("/admin/pricing", d.Billing.AdminPricing)
				b.POST("/admin/pricing", d.Billing.AdminPricingSave)
				b.POST("/admin/pricing/preview", d.Billing.AdminPricingPreview)
				b.GET("/admin/pricing/history", d.Billing.AdminPricingHistory)
				b.POST("/admin/reference-pricing", d.Billing.AdminReferencePricing)
				// 模型 / 密钥：后台可改、保存即生效（不用改 .env 也不用重启）
				b.GET("/admin/providers", d.Billing.AdminProviders)
				b.POST("/admin/providers", d.Billing.AdminProvidersSave)
				b.POST("/admin/providers/test", d.Billing.AdminProvidersTest)
				b.POST("/admin/providers/catalog", d.Billing.AdminProviderCatalog)
				// 功能开关：全站级（不是按套餐），关掉前端入口并让后端接口 404。
				// 附带书目数据集状态 + 手动导入（把文件丢进 DATA_DIR/import/novel-catalog）。
				b.GET("/admin/features", featH.Get)
				b.POST("/admin/features", featH.Save)
				b.POST("/admin/features/import", featH.Import)
				b.GET("/admin/features/storage", featH.GetSiteStorage)
				b.POST("/admin/features/storage", featH.SaveSiteStorage)
				b.GET("/admin/subtitles/enhance-prices", featH.GetSegmentEnhancePrices)
				b.POST("/admin/subtitles/enhance-prices", featH.SaveSegmentEnhancePrices)

				// 系统管理员控制台（对应原 admin.mjs）
				g := s.Group("/admin")
				g.GET("", adminH.Dashboard)
				g.GET("/users", adminH.Users)
				g.GET("/users/:id", adminH.UserDetail)
				g.GET("/users/:id/jobs", adminH.UserJobs)
				g.GET("/users/:id/projects", adminH.UserProjects)
				g.GET("/users/:id/works", adminH.UserWorks)
				g.GET("/users/:id/following", adminH.UserFollowing)
				g.GET("/users/:id/followers", adminH.UserFollowers)
				g.PATCH("/users/:id", adminH.UserPatch)
				g.POST("/users/:id/reset", adminH.UserReset)
				g.GET("/jobs", adminH.JobsList)
				g.GET("/jobs/:id", adminH.JobDetail)
				g.GET("/stats", adminH.Stats)
				g.GET("/audit", adminH.AuditList)
				// 站内法律文本由网页和小程序共用。
				g.GET("/legal", adminH.LegalDocs)
				g.POST("/legal", adminH.SaveLegalDoc)
				// 流水报表：收款/退款/积分消耗台账 + 趋势图数据
				g.GET("/cashflow", adminH.Cashflow)

				t := s.Group("/teams")
				t.GET("", d.Billing.TeamsList)
				t.POST("/join", d.Billing.TeamsJoin)
				t.POST("/invoices", d.Billing.TeamsInvoice)
				t.GET("/:id", d.Billing.TeamsDetails)
				t.POST("/:id/:action", d.Billing.TeamsAction)
			}

			// 客户端版本管理：故意不放在 `if d.Billing != nil` 里。
			// 发安装包跟账务没关系，BILLING_ENABLED=false 的部署也得能发版。
			// 路径全用静态段（/app-versions/upload、/app-versions/action），
			// 不写 /:id —— gin 同一层静态段与参数段混用会 panic。
			av := s.Group("/admin")
			av.GET("/app-versions", adminH.AppVersions)
			av.POST("/app-versions", adminH.AppVersionSave)
			av.POST("/app-versions/upload", adminH.AppVersionUpload)
			av.POST("/app-versions/action", adminH.AppVersionAction)
			for _, platform := range []string{model.BannerMiniApp, model.BannerPC} {
				path := "/" + platform + "-banners"
				av.GET(path, adminH.Banners(platform))
				av.POST(path, adminH.BannerSave(platform))
				av.POST(path+"/upload", adminH.BannerUpload)
				av.POST(path+"/action", adminH.BannerAction(platform))
			}
			av.GET("/canvas-templates", adminH.AdminCanvasTemplates)
			av.GET("/canvas-skills", canvasSkills.ListOfficial)
			av.POST("/canvas-skills", canvasSkills.SaveOfficial)
			av.DELETE("/canvas-skills/:id", canvasSkills.DeleteOfficial)
			av.POST("/canvas-templates", adminH.SaveCanvasTemplate)
			av.POST("/canvas-templates/upload", adminH.BannerUpload)
			av.DELETE("/canvas-templates/:id", adminH.DeleteCanvasTemplate)

			// 客户端下载入口（匿名）：安装包链接要能直接发给外部用户，
			// 所以不挂 RequireUser，只挂在带 Auth 的 api 组下（Auth 只解析、不强制）。
			api.GET("/app/latest", adminH.AppLatest)
			api.GET("/app/download/:id", adminH.AppDownload)
		}

		// 支付回调 + 微信授权回调（公开，无 CSRF）
		if d.Billing != nil {
			api.POST("/billing/notify/:channel", d.Billing.Notify)
			api.GET("/billing/alipay-return", d.Billing.AlipayReturn)
			api.GET("/billing/wechat-callback", d.Billing.WechatCallback)
			verifyNotifyRoutes(r)
		}
		// 同一个小程序只能配置一个消息推送 URL。继续用原有的回调地址，
		// 同时分发虚拟支付发货和多媒体审核结果。
		if d.MiniContentSafety != nil {
			api.GET(billing.XpayNotifyRoute, d.MiniContentSafety.VerifyPush)
			api.POST(billing.XpayNotifyRoute, func(c *gin.Context) { d.MiniContentSafety.Notify(c, d.Billing) })
		} else if d.Billing != nil {
			api.GET(billing.XpayNotifyRoute, d.Billing.XpayVerifyNotify)
			api.POST(billing.XpayNotifyRoute, d.Billing.XpayNotify)
		}
	}
	return r
}

// MethodOverride 包装 Engine，把「POST + X-HTTP-Method-Override」还原成真实方法。
//
// 为什么只能包在 Engine 外面：
//
//	gin 在 engine.POST("/x", h) 注册时就按 method 建了树并定下 handler 链，
//	请求进来是先按 method 选树、再跑中间件。所以「在中间件里改 Request.Method」
//	改不动路由匹配结果 —— 必须赶在 engine 之前改。
//
// 为什么需要它：
//
//	微信小程序 wx.request 的 method 只有 GET/POST/PUT/DELETE/HEAD/OPTIONS，
//	**没有 PATCH**（传 PATCH 会被静默当成 GET，请求体丢失，表现为保存无效）。
//	后端有十几条 PATCH 路由（改资料/改镜头/改项目/改素材…），
//	小程序端统一发 POST + 这个头，H5 与直连客户端继续走真正的 PATCH。
//
// 只接受白名单覆盖值，避免被拿来伪造任意方法；同时删掉覆盖头，
// 否则下游 CSRF 等按方法判断的逻辑会看到 POST 而误判。
func MethodOverride(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			switch strings.ToUpper(strings.TrimSpace(req.Header.Get("X-HTTP-Method-Override"))) {
			case http.MethodPatch:
				req.Method = http.MethodPatch
			case http.MethodPut:
				req.Method = http.MethodPut
			case http.MethodDelete:
				req.Method = http.MethodDelete
			}
		}
		// 无论是否改写了方法都要清掉：残留的覆盖头会泄漏给下游，
		// 让 CSRF 之类「按方法判断」的逻辑看到与本意不符的信号。
		req.Header.Del("X-HTTP-Method-Override")
		next.ServeHTTP(w, req)
	})
}

// novelCoverDir 书目封面磁盘缓存目录。
//
// 挂在 media 目录下的独立子目录，理由：
//   - media 目录已保证存在且被 .env / 部署脚本纳入备份范围，不用再引入新配置项；
//   - 与业务素材（用户上传、AI 产物）分开，SweepLocalMedia 只清 media 根下的文件，
//     不会把书目封面一起扫掉（清理逻辑只遍历指定子前缀）。
//
// MediaDir 为空（未初始化数据目录）时返回空串，Cover 会退化成 302 直连源站。
func novelCoverDir(mediaDir string) string {
	if mediaDir == "" {
		return ""
	}
	return filepath.Join(mediaDir, "catalog-covers")
}
