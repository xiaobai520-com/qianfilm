package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"qianfilm/internal/auth"
	"qianfilm/internal/billing"
	"qianfilm/internal/cache"
	"qianfilm/internal/config"
	"qianfilm/internal/db"
	"qianfilm/internal/drama"
	"qianfilm/internal/features"
	"qianfilm/internal/handler"
	"qianfilm/internal/model"
	"qianfilm/internal/novelimport"
	"qianfilm/internal/provider"
	"qianfilm/internal/queue"
	"qianfilm/internal/recycle"
	"qianfilm/internal/repo"
	"qianfilm/internal/router"
	"qianfilm/internal/sms"
	"qianfilm/internal/sse"
	"qianfilm/internal/storage"
	"qianfilm/internal/worker"
)

// mediaDesc 启动日志里给出可读的存储描述，便于确认是否真的走了 OSS。
func mediaDesc(d storage.Driver) string {
	if !d.Remote() {
		return "本地磁盘"
	}
	return storage.MediaBase()
}

func main() {
	// 先加载 server/.env（不覆盖真实环境变量），再读配置。
	config.LoadDotEnv()
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置加载失败: %v", err)
	}
	if cfg.Env != "local" {
		gin.SetMode(gin.ReleaseMode)
	}
	bonnieClient, err := cfg.BonnieDirectLogin()
	if err != nil {
		log.Fatalf("Bonnie API 配置无效: %v", err)
	}
	// MySQL
	gdb, err := db.Open(cfg.MySQLDSN)
	if err != nil {
		log.Fatalf("MySQL 初始化失败: %v", err)
	}
	log.Println("MySQL 已连接")

	var redisClient *redis.Client
	if cfg.RedisAddr != "" {
		client, err := db.OpenRedis(cfg.RedisAddr, cfg.RedisPass, cfg.RedisDB)
		if err != nil {
			if cfg.Env == "local" {
				log.Printf("Redis 不可用（%v），本地开发使用 MySQL 调度", err)
			} else {
				log.Fatalf("Redis 初始化失败: %v", err)
			}
		} else {
			log.Println("Redis 已连接")
			redisClient = client
			defer client.Close()
		}
	} else {
		log.Println("未配置 REDIS_ADDR，使用 MySQL 调度")
	}
	// 热点读缓存：Redis 不可用时 Default() 为 nil，所有读写自动跳过。
	cache.SetTTL(time.Duration(cfg.CacheTTL) * time.Second)
	cache.SetDefault(cache.New(redisClient))

	// 自动建表
	if err := gdb.AutoMigrate(
		&model.Project{}, &model.Revision{}, &model.Job{}, &model.JobTrace{},
		&model.Library{}, &model.Folder{}, &model.AssetFolder{},
		&model.User{}, &model.Session{}, &model.WechatMiniIdentity{},
		&model.WechatMediaReview{}, &model.WechatMediaVerdict{},
		// 手机号验证码（手机号注册/登录/绑定）
		&model.PhoneCode{},
		&model.Ownership{}, &model.MediaOwnership{}, &model.WorkspacePreference{},
		&model.WritingResource{}, &model.WritingHistory{},
		&model.NovelCatalog{}, &model.NovelCatalogCategory{},
		&model.GalleryWork{}, &model.GalleryComment{}, &model.GalleryLike{}, &model.CanvasMediaGrant{},
		&model.Follow{},
		&model.SystemAdmin{}, &model.SystemAdminAudit{}, &model.AccountGrant{}, &model.GuestAccount{},
		// 客户端版本发布（后台「版本管理」+ 匿名下载）
		&model.AppVersion{},
		// 小程序首页轮播图（后台可编辑图片与角标/标题/副标题）
		&model.MiniAppBanner{},
		&model.CanvasTemplate{},
		&model.CanvasSkill{},
		// 站内法律文本：用户协议 / 隐私协议（后台可编辑，小程序公开读取）
		&model.SiteDocument{},
		// 回收站：重新识别替换掉的镜头/分段/视频/分镜图，60 天自动清除
		&model.RecycleItem{},
	); err != nil {
		log.Fatalf("建表失败: %v", err)
	}
	if err := repo.WithdrawIncompleteCanvasPublications(gdb); err != nil {
		log.Fatalf("更新旧画布公开状态失败: %v", err)
	}
	log.Println("数据表已就绪")

	// 回收站 60 天自动清除。
	//
	// 启动先清一次（进程停机几十天再上线也不会留下一堆过期条目），之后每小时清一次。
	// 用 SQL 按行删，不动项目 JSON —— 清理绝不能和用户正在编辑的项目抢行锁。
	go func() {
		if n, err := recycle.PurgeExpired(gdb, time.Now()); err == nil && n > 0 {
			log.Printf("[recycle] 已清除 %d 条过期回收站记录", n)
		}
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for range t.C {
			if n, err := recycle.PurgeExpired(gdb, time.Now()); err != nil {
				log.Printf("[recycle] 过期清理失败: %v", err)
			} else if n > 0 {
				log.Printf("[recycle] 已自动清除 %d 条超过 60 天的回收站记录", n)
			}
		}
	}()

	// 功能开关：读库里的开关到内存，读不到则沿用默认值。
	// 必须在注册路由之前完成，否则第一次 /config 会拿到默认值。
	if sqlDB, e := gdb.DB(); e == nil {
		if e := features.InitSchema(sqlDB); e != nil {
			log.Printf("[features] 功能开关表初始化失败（沿用默认值）: %v", e)
		} else if snap, rev := features.Load(sqlDB); true {
			log.Printf("[features] 功能开关已载入（rev=%d, 选题书目=%v）", rev, snap.NovelCatalog)
		}
	}

	// 书目数据集：把文件丢进 $DATA_DIR/import/novel-catalog 后重启即自动导入。
	// 这是「线上书目列表是空的」的正解 —— 发布包不带 10 万行数据，
	// 也不能指望运维登服务器敲 python。
	novelImportDir := novelimport.Dir(cfg.DataDir)
	if err := os.MkdirAll(novelImportDir, 0o755); err != nil {
		log.Printf("[novel] 书目投放目录创建失败: %v", err)
	} else if file, e := novelimport.Pick(novelImportDir); e != nil {
		log.Printf("[novel] 读取书目投放目录失败: %v", e)
	} else if file == "" {
		if n := novelimport.CountRows(gdb); n > 0 {
			log.Printf("[novel] 书目已就绪：%d 条（%s 里没有新文件，跳过导入）", n, novelImportDir)
		} else {
			log.Printf("[novel] ⚠ 书目表是空的：把 books.xlsx（或 books.ndjson）放到 %s 后重启即可导入", novelImportDir)
		}
	} else {
		started := time.Now()
		n, e := novelimport.Import(gdb, novelImportDir, file)
		if e != nil {
			log.Printf("[novel] ✗ 书目导入失败（%s）：%v", file, e)
		} else {
			log.Printf("[novel] ✓ 书目导入完成：%d 行，用时 %s（来源 %s）",
				n, time.Since(started).Round(time.Second), filepath.Base(file))
			// 导完必须清缓存。Redis 是跨进程重启存活的：
			// 上一次进程里统计接口缓存过 {total:0}（TTL 5 分钟），
			// 不清的话新数据已经进库了，页面上三个数字还是 0。
			features.PurgeCaches(context.Background())
		}
	}

	// 媒体目录必须存在：即使启用了 OSS，本地仍是写入热副本（ffmpeg/参考图内联依赖真实路径）。
	if err := os.MkdirAll(cfg.MediaDir, 0o755); err != nil {
		log.Fatalf("媒体目录创建失败: %v", err)
	}

	// 媒体存储：OSS 配置齐全则「本地落盘 + 同步远端」，否则纯本地。
	driver, err := storage.FromConfig(storage.Config{
		Kind:            cfg.StorageKind,
		Endpoint:        cfg.OSSEndpoint,
		Bucket:          cfg.OSSBucket,
		AccessKeyID:     cfg.OSSAccessKeyID,
		AccessKeySecret: cfg.OSSAccessKeySecret,
		PublicBase:      cfg.OSSPublicBase,
		Prefix:          cfg.OSSPrefix,
		LocalDir:        cfg.MediaDir,
	})
	if err != nil {
		log.Fatalf("媒体存储初始化失败: %v", err)
	}
	storage.SetDefault(driver)
	log.Printf("媒体存储: %s（%s）", driver.Name(), mediaDesc(driver))

	// 本地目录只是热缓存：启用云端存储后，超期且已同步的文件会被清掉，
	// 否则 data/media 会一直涨（线上就是这么攒到几个 G 的）。
	// 需要重新渲染老项目时由 storage.LocalizeFile 按需回源，不影响功能。
	storage.StartLocalSweeper(cfg.MediaDir, cfg.MediaLocalRetention, 10*time.Minute)

	// 早年纯本地跑出来的素材云端没有副本，清理会一直放过它们。
	// 先把存量补传上去，下一轮清理就能把本地副本收掉，磁盘才会真正降下来。
	if cfg.MediaBackfill {
		storage.StartLocalBackfill(cfg.MediaDir, 30*time.Minute)
	}

	authSvc := auth.New(gdb, cfg.JWTSecret, cfg.SessionTTL,
		cfg.MaxAccounts, cfg.RegEnabled, cfg.GuestEnabled)
	authSvc.SetRedis(redisClient)
	// 管理员身份只认已经授予的 system_admins.user_id。登录与账号创建均不授予角色。

	// 腾讯云短信：配置齐了才启用。未配置时启动日志显式提示一句，
	// 免得线上「手机号登录点了没反应」时还要去翻代码判断是没配还是发不出去。
	smsClient := sms.New(sms.Config{
		SecretID:   cfg.SMSSecretID,
		SecretKey:  cfg.SMSSecretKey,
		SdkAppID:   cfg.SMSSdkAppID,
		SignName:   cfg.SMSSignName,
		TemplateID: cfg.SMSTemplateID,
		Region:     cfg.SMSRegion,
	})
	if smsClient.Enabled() {
		log.Printf("[sms] 腾讯云短信已启用（应用 %s，签名 %s）", cfg.SMSSdkAppID, cfg.SMSSignName)
	} else {
		log.Printf("[sms] ⚠ 短信未配置（TENCENT_SMS_SECRET_ID/TENCENT_SMS_SECRET_KEY/TENCENT_SMS_SDK_APP_ID/TENCENT_SMS_SIGN_NAME/TENCENT_SMS_TEMPLATE_ID），手机号登录不可用")
	}

	// 任务队列 worker：对应原 createWorker(store, config, mediaDir)。
	provCfg, err := provider.LoadConfig()
	if err != nil {
		log.Fatalf("模型服务配置无效: %v", err)
	}
	// 模型 / 密钥优先取数据库（后台「模型与密钥」可改，改完即时生效）。
	// .env 只作为兜底默认值：DB 里留空的字段才回落 .env。
	providerDB, err := gdb.DB()
	if err != nil {
		log.Fatalf("[provider] 无法连接模型配置数据库: %v", err)
	}
	if err := provider.InitSettingsSchema(providerDB); err != nil {
		log.Fatalf("[provider] 模型配置表初始化失败: %v", err)
	}
	if err := features.SeedQuotas(providerDB, features.Quotas{
		UserStorageMB: provCfg.UserStorageMB, UserProjectLimit: provCfg.UserProjectLimit,
		UserDailyAILimit: provCfg.UserDailyAILimit, TotalDailyAILimit: provCfg.TotalDailyAILimit,
		AIUsageLimitsEnabled: provCfg.AIUsageLimitsEnabled,
	}); err != nil {
		log.Fatalf("[features] 全局额度初始化失败: %v", err)
	}
	if err := provider.SeedSettings(providerDB, provCfg); err != nil {
		log.Fatalf("[provider] 模型配置初始化失败: %v", err)
	}
	providerData, providerRev, err := provider.LoadSettings(context.Background(), providerDB)
	if err != nil {
		log.Fatalf("[provider] 无法读取已保存的模型配置，未使用 .env 默认值替代: %v", err)
	}
	provider.WarnSettingsMismatch(providerData, providerRev, provCfg)
	provider.ApplySettings(provCfg, providerData)
	provRT := provider.NewRuntime(provCfg)
	provRT.SetSaved(provCfg, providerRev)
	provCfg = provRT.Get()
	// 生成模式只由 GENERATION_MODE 是否等于 live 决定，缺配置时静默降级成 demo，
	// 现象是「生成出来的全是本地演示数据」。启动日志必须把它显式打出来。
	log.Printf("生成模式: %s（GENERATION_MODE=%q, APP_ENV=%s, TEXT_MODEL=%s）",
		provCfg.Mode, os.Getenv("GENERATION_MODE"), cfg.Env, provCfg.TextModel)
	if provCfg.Mode == "demo" {
		log.Println("注意: 当前是演示模式，所有生成都返回本地演示数据、不调用真实模型；请在 .env 里设置 GENERATION_MODE=live")
	}
	// 数据库（后台改的）优先于 .env，只改 .env 不生效。
	// 这里把最终生效的网关/模型状态打全，重启后一眼定位配置来源。
	log.Printf("[provider] 最终生效配置 → 文本 %s@%s ｜ 图片 %s@%s ｜ 视频 %s@%s(style=%s) ｜ 配音 %s@%s",
		provCfg.TextModel, provCfg.TextBase, provCfg.ImageModel, provCfg.ImageBase,
		provCfg.VideoModel, provCfg.VideoBase, provCfg.VideoAPIStyle,
		provCfg.SpeechModel, provCfg.SpeechBase)
	jobStore := worker.NewStore(gdb)
	workerCtx, workerStop := context.WithCancel(context.Background())
	defer workerStop()
	go provRT.FollowSettings(workerCtx, providerDB)
	if redisClient != nil {
		jobStore.SetQueue(queue.New(redisClient))
	}

	// SSE：任务状态变更实时推送（替代前端轮询）。
	broker := sse.NewBroker()
	broker.UseRedis(workerCtx, redisClient)
	jobStore.SetNotify(func(ownerID string, job *model.Job) {
		if payload, err := json.Marshal(worker.Public(job)); err == nil {
			broker.Publish(ownerID, payload)
		}
	})

	exec := &worker.Executor{
		RT: provRT, Client: provider.HTTPClient,
		MediaDir: cfg.MediaDir, FFmpeg: cfg.FFmpegPath, FFprobe: cfg.FFprobePath,
		AnalyzeDirectorImage: handler.AnalyzeDirectorImage,
		BeforeImageSubmit:    jobStore.BeginImageSubmission,
		SceneImageRule: func(ctx context.Context, id string) (model.CanvasTemplate, error) {
			return repo.RequireSceneImageRule(gdb.WithContext(ctx), id)
		},
	}
	// 服务商任务号落库：视频提交成功后立刻写进 job.input.remoteTask。
	// 没有这一步，「请重试查询原任务」会退化成重新提交、再扣一次积分（r54）。
	//
	// 批次任务（分段视频）必须按项落库：同一个 job 会依次/并发跑多项，
	// 顶层只存一份的话第 2 项会继承第 1 项的任务号，指纹校验对不上直接报
	// 「镜头或生成配置已发生变化，不能复用上次的服务商任务」。
	exec.OnRemoteTask = func(jobID string, targetIndex int, remote map[string]any) {
		var err error
		if targetIndex >= 0 {
			err = jobStore.SetJobTargetRemote(jobID, targetIndex, remote)
		} else {
			err = jobStore.SetJobRemote(jobID, remote)
		}
		if err != nil {
			log.Printf("[worker] 写入服务商任务号失败（重试将无法复用原任务）: %v", err)
		}
	}
	w := worker.New(jobStore, repo.NewWorkerProjects(gdb), provRT, exec,
		cfg.MediaDir, cfg.FFmpegPath, cfg.FFprobePath, cfg.WorkerConcurrency)
	if n := w.Concurrency(); n > 0 {
		log.Printf("[worker] 任务并发上限 %d（WORKER_CONCURRENCY）", n)
	} else {
		log.Print("[worker] 任务并发不设上限（WORKER_CONCURRENCY=0）")
	}

	projects := repo.NewProjectRepo(gdb)
	jobsH := handler.NewJobHandler(jobStore, projects, w, provRT, broker, gdb)
	jobsH.SetGenerationRateLimit(cfg.GenerationSubmitsPerMinute)
	canvasH := handler.NewCanvasHandler(projects)
	// 画布节点加入镜头时要探真实视频时长，否则用户随手填的 5 秒会让
	// 第 4 阶段合成报「素材长度不足」或把视频截短。
	canvasH.SetMedia(cfg.MediaDir, cfg.FFmpegPath, cfg.FFprobePath)
	billingH, err := handler.NewBillingHandler(gdb, projects, provRT, os.Getenv, cfg.BasePath)
	if err != nil {
		log.Fatalf("账务系统初始化失败: %v", err)
	}
	projects.SetCreatePolicy(billingH.ProjectCreatePolicy)
	bonnieDramaH, err := handler.NewBonnieDramaHandler(
		gdb, projects, jobStore, billingH, provRT,
		cfg.MediaDir, cfg.FFmpegPath, cfg.FFprobePath, cfg.PublicOrigin,
	)
	if err != nil {
		log.Printf("[bonnie-drama] 一键短剧集成初始化失败，接口关闭: %v", err)
		bonnieDramaH = nil
	} else if !bonnieDramaH.MCPEnabled() {
		log.Println("[bonnie-drama] 未配置 Bonnie MCP 验签公钥，一键短剧接口未启用")
	} else {
		log.Println("[bonnie-drama] Bonnie 一键短剧 MCP 已启用")
	}
	// 支付回调本地重试循环（验签通过但落库失败的回调自动重放）。
	billingH.StartWebhookRetry(workerCtx)
	// 积分结算的定时补偿（本地消息表 billing_outbox）：进程被 kill、结算撞锁失败
	// 等情况留下的「冻结了但没结算」的任务，由它反复重放直到任务终态结算成功。
	billingH.StartCompensation(workerCtx)
	// 到期关单，并补查漏回调的渠道订单。
	billingH.StartOrderExpiry(workerCtx)
	// Bonnie 共享积分同步（扣分后写入本地消息表，再由 worker 幂等投递）。
	if walletClient, walletErr := cfg.BonnieWallet(); walletErr != nil {
		log.Printf("[bonnie] 积分同步配置无效，消息将保留在本地表: %v", walletErr)
	} else if walletClient != nil {
		billingH.SetBonniePoints(walletClient)
	}
	billingH.StartBonniePoints(workerCtx)

	// 短剧数据源：DRAMA_ENABLED=false 或 URL 为空时整体不挂路由，
	// 前端从 /config 的 dramaReady 得知后隐藏入口。
	var dramaClient *drama.Client
	if cfg.DramaEnabled && cfg.DramaAPIBaseURL != "" {
		dramaClient = drama.New(cfg.DramaAPIBaseURL)
		log.Printf("[drama] 短剧数据源已接入：%s", cfg.DramaAPIBaseURL)
		// 后台预热本地剧集索引。上游 /search 目前对所有关键词都回空
		// （源站搜索索引失效），搜索只能靠本地库兜底；启动时就建好，
		// 用户第一次点搜索才有东西可搜。Warm 内部只跑一次且不阻塞启动。
		go func() {
			start := time.Now()
			dramaClient.Warm(context.Background())
			log.Printf("[drama] 本地索引预热完成：%d 部，耗时 %s", dramaClient.IndexSize(), time.Since(start).Round(time.Millisecond))
		}()
	} else {
		log.Printf("[drama] 短剧模块未启用（DRAMA_ENABLED=%v），相关路由不注册", cfg.DramaEnabled)
	}

	// 计费闭环（对齐原版 store.onJobQueued / onJobState）：
	//   入队 → 按服务端报价冻结积分（余额不足直接 402，任务不入队）；
	//   状态变化 → 结算实际消耗 / 释放冻结（终态、取消、重排队都会触发）。
	// 之前这两处都是空的，所以「确认费用」弹窗形同虚设：任务照跑、积分不扣。
	jobsH.SetBilling(billingH)
	jobStore.SetSettle(billingH.SettleJob)
	go w.Run(workerCtx)
	billingH.StartBonnieWallet(workerCtx, jobStore)
	if bonnieDramaH != nil {
		bonnieDramaH.SetJobs(jobsH)
		bonnieDramaH.Start(workerCtx)
	}
	if billingH.Enabled() {
		log.Println("[billing] 任务计费已接管：入队冻结 + 状态变化结算")
	} else {
		log.Println("[billing] 收款/计费未启用，任务不扣积分（管理员或 demo 模式属正常）")
	}

	// 跨域：直接放开所有 Origin。
	//
	// App 原生端、H5、小程序开发者工具、file:// 页面、浏览器扩展、用户自定义域名
	// 的 Origin 无法穷举；继续维护白名单只会让客户端随机收到 403，前端再把它显示成
	// 「跨域/网络异常」，非常难排查。这里用 AllowOriginFunc 全放行，gin-contrib/cors
	// 会把请求自带的 Origin 原样回显到 Access-Control-Allow-Origin。
	//
	// 注意：这里只负责把函数交给 router.New，**不要**再 engine.Use(cors...)。
	// gin 的路由在注册时就固化了当时的中间件链，main.go 拿到 engine 时路由已全部
	// 注册完，此时再 Use 等于什么都没加（历史 bug：CORS 一直是失效的）。
	//
	// 仍然保留 AllowCredentials=true：网页端/运营后台用 HttpOnly Cookie 会话；
	// 写请求还有 X-CSRF-Token 校验。Bearer 客户端（App/小程序）不受影响。
	allowOriginFn := func(origin string) bool { return true }

	miniAppID, miniAppSecret := billing.WechatMiniCredentials(os.Getenv)
	miniContentSafety := handler.NewMiniContentSafety(gdb, handler.MiniContentOptions{
		AppID: miniAppID, Secret: miniAppSecret, PushToken: os.Getenv("WECHAT_XPAY_PUSH_TOKEN"),
		PublicOrigin: cfg.PublicOrigin, SettingsSecret: cfg.JWTSecret,
		// Existing v288 deployments can still receive encrypted pushes while moving their key to admin.
		LegacyEncodingAESKey: os.Getenv("WECHAT_MINI_CONTENT_SECURITY_AES_KEY"),
		DataDir:              cfg.DataDir, MediaDir: cfg.MediaDir, FFmpeg: cfg.FFmpegPath,
	})
	go miniContentSafety.Cleanup(workerCtx)
	engine := router.New(router.Deps{
		MiniAppID: miniAppID, MiniAppSecret: miniAppSecret,
		MiniContentSafety: miniContentSafety,
		Auth:              authSvc,
		Bonnie:            bonnieClient,
		Projects:          projects,
		Secure:            strings.HasPrefix(cfg.PublicOrigin, "https://"),
		Jobs:              jobsH,
		// /media/* 静态素材（镜头图、片段、成片、SRT）。
		// 这里以前漏传，router 里 `if d.Media != nil` 直接跳过注册：
		// 未配 OSS_PUBLIC_BASE 时前端拿到的成片地址就是 /media/xxx.mp4，
		// 请求落到 Web 服务器的 SPA 兜底 → 预览空白、下载存成 .htm。
		Media:       &handler.MediaHandler{MediaDir: cfg.MediaDir, DB: gdb},
		Canvas:      canvasH,
		Billing:     billingH,
		BonnieDrama: bonnieDramaH,
		RT:          provRT,
		DB:          gdb,
		DataDir:     cfg.DataDir,
		MediaDir:    cfg.MediaDir,
		FFmpeg:      cfg.FFmpegPath,
		FFprobe:     cfg.FFprobePath,
		Drama:       dramaClient,
		SMS:         smsClient,
		// AllowOriginFunc 已全放行，AllowedOrigins 故意留空：
		// 避免 ALLOWED_ORIGINS 里出现 "*" 时与 AllowCredentials 冲突。
		AllowedOrigins:  nil,
		AllowOriginFunc: allowOriginFn,
	})

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           router.MethodOverride(engine),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      5 * time.Minute, // 导出/合成可能很久
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("服务启动于 http://localhost:%d", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("服务异常退出: %v", err)
		}
	}()

	// 优雅停机：等待在途任务结束，避免半写入
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("正在停机...")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("停机超时: %v", err)
	}
	log.Println("已退出")
}

// splitEnvList 把逗号分隔的环境变量拆成去空、去重后的列表；全空时返回 nil。
// 用于 ALLOWED_ORIGINS 这类多值配置。
func splitEnvList(raw string) []string {
	out := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(p), "/"))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
