package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/features"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/worker"
)

// BillingHandler 对应原 billing/service.mjs createBilling 的路由编排层。
type BillingHandler struct {
	db        *sql.DB
	store     *billing.Store
	providers map[string]billing.PaymentProvider
	// xpay 小程序虚拟支付（米大师）。普通 JSAPI 商户号不能卖虚拟商品，
	// 小程序内购买积分/会员必须走它。
	xpay    *billing.XpayConfig
	enabled bool
	// requirePurchase 对应原版 BILLING_REQUIRE_PURCHASE：live 模式下未开通收款时
	// 普通用户不能发起付费生成（管理员/渲染除外）。
	requirePurchase bool

	pricing atomic.Pointer[pricingSettings]

	projects *repo.ProjectRepo
	skillDB  *gorm.DB
	rt       *provider.Runtime
	env      billing.Env
	basePath string
	points   *bonnie.PointsClient

	locks sync.Map
}

type pricingSettings struct {
	data     map[string]any
	revision int
}

// NewBillingHandler 初始化账务系统（建表 + 计价 + 支付渠道）。
func NewBillingHandler(gdb *gorm.DB, projects *repo.ProjectRepo, rt *provider.Runtime, env billing.Env, basePath string) (*BillingHandler, error) {
	if err := billing.InitSchema(gdb); err != nil {
		return nil, err
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	store := &billing.Store{DB: sqlDB, Events: &billing.Events{}}
	h := &BillingHandler{
		db: sqlDB, store: store, projects: projects, skillDB: gdb, rt: rt, env: env, basePath: basePath,
	}
	h.enabled = env("BILLING_ENABLED") == "true"
	h.requirePurchase = env("BILLING_REQUIRE_PURCHASE") == "true"
	h.providers = billing.CreatePaymentProviders(env, basePath, provider.HTTPClient)
	h.xpay = billing.XpayConfigFromEnv(env, provider.HTTPClient)
	if origin, e := billing.PaymentOrigin(env, basePath); e == nil {
		log.Printf("[billing] 虚拟支付发货推送地址：%s%s%s", origin, billing.NotifyPrefix, billing.XpayNotifyRoute)
	}
	if h.xpay.Ready() {
		log.Printf("[billing] 微信小程序虚拟支付已启用（OfferID=%s，env=%d，消息推送 Token=%v）",
			env("WECHAT_XPAY_OFFER_ID"), h.xpay.Env(), h.xpay.PushReady())
	} else {
		log.Printf("[billing] 微信小程序虚拟支付未配置：需要 WECHAT_XPAY_OFFER_ID / WECHAT_XPAY_APP_KEY / 小程序 AppSecret")
	}

	// 计价规则：DB 优先，其次 BILLING_PRICE_FILE。未配置时仅生成使用参考价目。
	if err := h.loadPricing(); err != nil {
		return nil, err
	}
	// 事件钩子（promotion/teams 的返佣与受益方）
	store.Events.Paid = func(order map[string]any) {
		h.Transaction(func(tx *sql.Tx) error {
			h.store.PromoPaid(tx, order)
			return nil
		})
	}
	store.Events.Consumed = func(user string, lot map[string]any, amount, spentBefore int, reference string) {
		h.Transaction(func(tx *sql.Tx) error {
			h.store.PromoConsumed(tx, user, lot, amount, spentBefore, reference)
			return nil
		})
	}
	store.Events.Refunded = func(order map[string]any) {
		h.Transaction(func(tx *sql.Tx) error {
			h.store.PromoRefunded(tx, order)
			h.store.TeamRefund(tx, order)
			return nil
		})
	}
	store.Events.Beneficiary = func(order map[string]any) string {
		teamID := ""
		h.Transaction(func(tx *sql.Tx) error {
			teamID = h.store.TeamBeneficiary(tx, order)
			return nil
		})
		return teamID
	}
	store.Events.Offer = func(user string, product map[string]any, input map[string]any) map[string]any {
		out := product
		h.Transaction(func(tx *sql.Tx) error {
			out = h.store.TeamOffer(tx, user, product, input)
			return nil
		})
		return out
	}
	return h, nil
}

// cfg 取当前配置快照（模型/密钥后台改完即时生效，用到时才取，不缓存）。
func (h *BillingHandler) cfg() *provider.Config { return h.rt.Get() }

func (h *BillingHandler) loadPricing() error {
	var data string
	var rev int
	err := h.db.QueryRow("SELECT data,revision FROM billing_pricing_settings WHERE slot=1").Scan(&data, &rev)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	pf := h.env("BILLING_PRICE_FILE")
	if err == sql.ErrNoRows && pf != "" {
		raw, e := os.ReadFile(pf)
		if e != nil {
			return apperr.New("积分计价配置无法读取")
		}
		data = string(raw)
	}
	state := &pricingSettings{revision: rev}
	if err == nil || pf != "" {
		var m map[string]any
		if json.Unmarshal([]byte(data), &m) != nil || m == nil {
			return apperr.New("积分计价配置无法读取")
		}
		normalized, e := billing.NormalizePricing(m)
		if e != nil {
			return e
		}
		state.data = normalized
	}
	h.pricing.Store(state)
	return nil
}

func (h *BillingHandler) generationPricing(state *pricingSettings, cfg *provider.Config) map[string]any {
	if state != nil && state.data != nil {
		return state.data
	}
	if h.enabled && cfg.Mode == "live" {
		if rules, err := billing.NormalizePricing(billing.ReferencePricing(cfg.TextModel, cfg.ImageModel, cfg.SpeechModel)); err == nil {
			return rules
		}
	}
	return map[string]any{"version": "unconfigured", "rules": []any{}}
}

// modelSelection 按「套餐 > 站点配置 > 单一默认模型」取候选。
// 空列表的语义是「不限」，此时沿用站点配置，但绝不在这里联网拉网关清单。
func modelSelection(granted, configured []string, fallback string) []string {
	if len(granted) > 0 {
		return append([]string{}, granted...)
	}
	if len(configured) > 0 {
		return append([]string{}, configured...)
	}
	if model := strings.TrimSpace(fallback); model != "" {
		return []string{model}
	}
	return nil
}

// generationConfig 对同一份价目应用套餐默认值。普通用户未选模型时优先用工作区内已计价的模型。
func generationConfig(base *provider.Config, ent billing.Entitlements, pricing map[string]any, workspace string) *provider.Config {
	cfg := billing.EffectiveConfig(ent, base)
	// The package decides which models are selectable. Price rows are a
	// separate concern: a newly granted model must remain visible and usable
	// even before its exact price row is added.
	//
	// Do NOT enumerate the gateway here: this runs for every quote/enqueue.
	// The full catalog belongs in /config; the job path only needs the package
	// list, the site-configured list, or the single default model.
	cfg.TextModels = modelSelection(ent.Models.Text, base.TextModels, base.TextModel)
	if workspace == "canvas" && len(cfg.TextModels) > 0 && !slices.Contains(cfg.TextModels, cfg.TextModel) {
		cfg.TextModel = cfg.TextModels[0]
	}
	cfg.ImageModels = modelSelection(ent.Models.Image, base.ImageModels, base.ImageModel)
	if len(cfg.ImageModels) > 0 && !slices.Contains(cfg.ImageModels, cfg.ImageModel) {
		cfg.ImageModel = cfg.ImageModels[0]
	}
	cfg.SpeechModels = modelSelection(ent.Models.Speech, base.SpeechModels, base.SpeechModel)
	if len(cfg.SpeechModels) > 0 && !slices.Contains(cfg.SpeechModels, cfg.SpeechModel) {
		cfg.SelectSpeechModel(cfg.SpeechModels[0])
		if cfg.SpeechModel == base.SpeechModel {
			cfg.SpeechGatewayModel = base.SpeechGatewayModel
		}
	}
	if len(ent.Models.Video) > 0 {
		video := append([]string{}, ent.Models.Video...)
		if len(base.VideoModels) > 0 {
			video = slices.DeleteFunc(video, func(model string) bool { return !slices.Contains(base.VideoModels, model) })
		}
		if len(video) > 0 {
			cfg.VideoModels = video
		}
	}
	applyWorkspaceModels(cfg, base, ent, workspace)
	applyAvailablePlatformDefaults(cfg)
	billing.UsePricedVideoDefaults(pricing, ent, cfg, workspace)
	// If none of the package's video models has a price row yet, still keep a
	// package model as the default so the UI reflects the configured package.
	if !cfg.VideoModelEnabled(cfg.VideoModel) {
		idx := slices.IndexFunc(cfg.VideoModels, cfg.VideoModelEnabled)
		if idx < 0 {
			cfg.VideoModel = ""
		} else {
			cfg.VideoModel = cfg.VideoModels[idx]
			_, cfg.VideoResolution = provider.ResolveVideoSelection(nil, cfg)
		}
	}
	return cfg
}

// applyChosenImageModel honors an explicit image model for asset generation.
// The model must be in the package list (or, for unrestricted packages, in the
// configured image-model catalog). This prevents arbitrary model injection.
func applyChosenImageModel(base *provider.Config, ent billing.Entitlements, kind string, input map[string]any, cfg *provider.Config) error {
	if kind != "image" && kind != "shot-image" && kind != "batch" {
		return nil
	}
	chosen := strings.TrimSpace(strOf(input["model"]))
	if chosen == "" {
		return nil
	}
	if len(ent.Models.Image) > 0 {
		if !slices.Contains(ent.Models.Image, chosen) {
			return apperr.WithStatus(http.StatusForbidden, "当前套餐未开放图片模型「"+chosen+"」，请重新选择")
		}
	} else {
		allowed := configuredModelIDs(base, "image")
		if chosen != base.ImageModel && !slices.Contains(allowed, chosen) {
			return apperr.WithStatus(http.StatusForbidden, "图片模型「"+chosen+"」尚未开通，请重新选择")
		}
	}
	cfg.ImageModel = chosen
	if !slices.Contains(cfg.ImageModels, chosen) {
		cfg.ImageModels = append([]string{chosen}, cfg.ImageModels...)
	}
	return nil
}

// projectImageModelForJob returns the project's saved image model for jobs
// that generate images but do not carry an explicit per-job model.
//
// The storyboard UI stores the user's image-model choice on the project and
// only sends it on some entry points (single asset generation, batch targets).
// Shot-image regeneration and the web clients omit it, which used to fall back
// to the global default (Doubao) even though the user had selected GPT Image.
func projectImageModelForJob(kind string, input map[string]any, projectImageModel string) string {
	switch kind {
	case "image", "shot-image", "batch":
	default:
		return ""
	}
	if strings.TrimSpace(strOf(input["model"])) != "" {
		return ""
	}
	return strings.TrimSpace(projectImageModel)
}

// videoDisplayOptions lists models/resolutions the package may use, without
// requiring a price row. Priced options are merged on top by the caller.
func videoDisplayOptions(base *provider.Config, ent billing.Entitlements) map[string][]string {
	models := base.VideoModels
	if len(ent.Models.Video) > 0 {
		models = append([]string{}, ent.Models.Video...)
	}
	if len(models) == 0 {
		models = []string{base.VideoModel}
	}
	out := map[string][]string{}
	for _, model := range models {
		if model == "" || !base.VideoModelEnabled(model) {
			continue
		}
		resolutions := []string{}
		for _, resolution := range base.VideoModelResolutions(model) {
			if ent.AllowsResolution(resolution) {
				resolutions = append(resolutions, resolution)
			}
		}
		if len(resolutions) > 0 {
			out[model] = resolutions
		}
	}
	return out
}

func videoOptionsForWorkspace(pricing map[string]any, base *provider.Config, ent billing.Entitlements, workspace string) map[string][]string {
	options := mergeVideoOptions(billing.VideoOptions(pricing, ent, base, workspace), videoDisplayOptions(base, ent))
	if allowed := base.WorkspaceModelPolicy(workspace, "video").Models; len(allowed) > 0 {
		for model := range options {
			if !slices.Contains(allowed, model) {
				delete(options, model)
			}
		}
	}
	return options
}

func firstVideoResolution(cfg *provider.Config, model string) string {
	if resolutions := cfg.VideoModelResolutions(model); len(resolutions) > 0 {
		return resolutions[0]
	}
	return ""
}

// videoCapabilitiesFor 把模型能力表压缩成 /config 需要的形状。
func videoCapabilitiesFor(cfg *provider.Config, models []string) map[string]provider.VideoCapability {
	out := map[string]provider.VideoCapability{}
	for _, model := range models {
		if strings.TrimSpace(model) != "" {
			out[model] = cfg.VideoModelCapability(model)
		}
	}
	return out
}

func mergeVideoOptions(priced, display map[string][]string) map[string][]string {
	out := map[string][]string{}
	for model, resolutions := range priced {
		out[model] = append([]string{}, resolutions...)
	}
	for model, resolutions := range display {
		if len(out[model]) == 0 {
			out[model] = append([]string{}, resolutions...)
		}
	}
	return out
}

func pricingConfiguredFor(pricing map[string]any) bool {
	return len(billing.RulesOf(pricing)) > 0
}

// Transaction 统一事务入口（原版 transaction 用 SAVEPOINT 支持嵌套，这里用独立事务）。
func (h *BillingHandler) Transaction(fn func(tx *sql.Tx) error) error {
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// OnRegistered 绑定注册时提交的邀请码，绑定失败不影响注册。
func (h *BillingHandler) OnRegistered(userID, inviteCode string) {
	if h == nil || h.db == nil || userID == "" || inviteCode == "" {
		return
	}
	if err := h.Transaction(func(tx *sql.Tx) error {
		_, e := h.store.PromoBind(tx, userID, inviteCode)
		return e
	}); err != nil {
		log.Printf("[billing] 注册绑定邀请码失败 user=%s code=%s: %v", userID, inviteCode, err)
	}
}

func (h *BillingHandler) isAdmin(user *model.User) bool {
	if user == nil {
		return false
	}
	return h.isAdminUser(user.ID)
}

func (h *BillingHandler) admin(user *model.User) error {
	if !h.isAdmin(user) {
		return apperr.Forbidden("此操作仅限账务管理员")
	}
	return nil
}

func (h *BillingHandler) active() error {
	if !h.enabled || len(billing.RulesOf(h.pricing.Load().data)) == 0 {
		return apperr.WithStatus(409, "正式收款尚未开放")
	}
	return nil
}

func (h *BillingHandler) quoteProject(user *model.User, p *domain.Project, input map[string]any) (map[string]any, error) {
	kind := strOfMap(input["kind"])
	canvasResult := provider.IsCanvasResultJob(kind)
	if !canvasResult && kind != "canvas-node" && intValMap(input["revision"]) != p.Revision {
		return nil, apperr.WithStatus(409, "项目已更新，请刷新后重试")
	}
	if p.Archived {
		return nil, apperr.WithStatus(409, "项目已归档，请先恢复")
	}
	if !allowedKinds[kind] {
		return nil, apperr.New("任务类型无效")
	}
	if err := guardProjectSceneImages(h.skillDB, p, kind, input); err != nil {
		return nil, err
	}
	if kind == model.JobSegmentEnhance {
		return h.quoteSegmentEnhance(user, p, input)
	}
	if kind == provider.DirectorImageJob {
		if h.isGuest(user.ID) {
			return nil, apperr.Forbidden("请登录后使用 AI 识图")
		}
		image, err := directorImageSource(context.Background(), h.db, p, user.ID, strOfMap(input["image"]))
		if err != nil {
			return nil, err
		}
		input["image"] = image
	}
	if kind == provider.VoiceDesignJob && h.isGuest(user.ID) {
		return nil, apperr.Forbidden("请登录后使用 AI 生成音色")
	}
	pm := projectToMap(p)
	// 画布节点任务要先展开成 targets 才能校验与计价。
	// 用的和 Enqueue 同一个函数 —— 两处各自展开一次就会「报价 3 个、跑 5 个」。
	if kind == "canvas-node" {
		if err := expandCanvasTargets(p, input); err != nil {
			return nil, err
		}
	}
	base := h.cfg()
	isAdmin := h.isAdmin(user)
	workspace := billing.PricingWorkspace(p.CreationMode, kind)
	quoteConfig := *base
	qcfg := &quoteConfig
	ent := billing.DefaultEntitlements()
	var pricing map[string]any
	if !isAdmin {
		ent = h.EntitlementsOf(user)
		if h.enabled && base.Mode == "live" {
			pricing = h.generationPricing(h.pricing.Load(), base)
		}
		qcfg = generationConfig(base, ent, pricing, workspace)
	} else if kind == "canvas-node" || kind == provider.CanvasStructureJob || hasWorkspaceModelPolicy(base, workspace) || base.HasModelPlatformRouting() {
		qcfg = generationConfig(base, ent, nil, workspace)
	}
	if (kind == "canvas-node" || kind == provider.CanvasStructureJob) && !ent.Features.Canvas {
		return nil, apperr.Forbidden("当前套餐未开放画布生成")
	}
	if err := applyChosenImageModel(base, ent, kind, input, qcfg); err != nil {
		return nil, err
	}
	models, _ := input["models"].(map[string]any)
	if len(models) > 0 && (!isAdmin || canvasResult || kind == provider.VoiceDesignJob || kind == "shots" || kind == "shot-layout") {
		selected := *qcfg
		selected.ApplyJobModels(models)
		qcfg = &selected
	} else if kind == provider.CanvasStructureJob {
		if err := applyCanvasAgentModel(qcfg, input); err != nil {
			return nil, err
		}
	} else if kind == provider.DirectorImageJob {
		selected := *qcfg
		selected.TextModel = directorImageModel
		qcfg = &selected
	} else if provider.UsesPromptOptimizationModel(kind) {
		selected := *qcfg
		if err := usePromptOptimizationModel(base, &selected); err != nil {
			return nil, err
		}
		qcfg = &selected
	}
	if projectModel := projectImageModelForJob(kind, input, p.ImageModel); projectModel != "" {
		if err := applyChosenImageModel(base, ent, kind, map[string]any{"model": projectModel}, qcfg); err != nil {
			return nil, err
		}
	}
	if model := projectModelForTextJob(p.CreationMode, p.TextModel, kind); model != "" {
		if err := checkProjectTextModel(base, ent, pricing, model); err != nil {
			return nil, err
		}
		selected := *qcfg
		selected.TextModel = model
		qcfg = &selected
	}
	// MCP / drama runs can request specific models. The quote must use the same
	// models as execution, otherwise the shown estimate and the final charge
	// can disagree when a more expensive model is selected.
	if requested, ok := input["requestedModels"].(map[string]any); ok {
		if m := strings.TrimSpace(strOfMap(requested["image"])); m != "" {
			if err := applyChosenImageModel(base, ent, kind, map[string]any{"model": m}, qcfg); err != nil {
				return nil, err
			}
		}
		if m := strings.TrimSpace(strOfMap(requested["text"])); m != "" {
			allowed := qcfg.TextModels
			if len(allowed) == 0 {
				allowed = base.TextModels
			}
			if len(allowed) > 0 && !slices.Contains(allowed, m) {
				return nil, apperr.WithStatus(http.StatusForbidden, "文本模型「"+m+"」尚未开通，请重新选择")
			}
			qcfg.TextModel = m
		}
		if m := strings.TrimSpace(strOfMap(requested["video"])); m != "" {
			allowed := ent.Models.Video
			if len(allowed) == 0 {
				allowed = qcfg.VideoModels
			}
			if len(allowed) == 0 {
				allowed = base.VideoModels
			}
			if len(allowed) == 0 {
				allowed = []string{base.VideoModel}
			}
			if !slices.Contains(allowed, m) {
				return nil, apperr.WithStatus(http.StatusForbidden, "视频模型「"+m+"」尚未开通，请重新选择")
			}
			qcfg.VideoModel = m
		}
		if m := strings.TrimSpace(strOfMap(requested["speech"])); m != "" {
			allowed := ent.Models.Speech
			if len(allowed) == 0 {
				allowed = base.SpeechModels
			}
			if len(allowed) > 0 && !slices.Contains(allowed, m) {
				return nil, apperr.WithStatus(http.StatusForbidden, "配音模型「"+m+"」尚未开通，请重新选择")
			}
			qcfg.SelectSpeechModel(m)
		}
	}
	if kind == "canvas-node" && len(models) == 0 {
		selectCanvasImageModels(input, qcfg)
	}
	if err := checkWorkspaceJobModels(qcfg, workspace, pm, kind, input); err != nil {
		return nil, err
	}
	if err := validateJob(p, qcfg, kind, input); err != nil {
		return nil, err
	}
	if !isAdmin || hasWorkspaceModelPolicy(base, workspace) {
		if err := billing.CheckJobModels(ent, qcfg, pm, kind, input); err != nil {
			return nil, err
		}
	}
	free := func() map[string]any {
		return map[string]any{"required": false, "total": 0, "items": []any{}, "hash": "free", "currency": "CNY"}
	}
	if kind == "subtitle-align" || kind == domain.EpisodeMergeJob || h.isGuest(user.ID) {
		return free(), nil
	}
	// 对齐原版：live 模式下只有「要求已购」但收款尚未配置时，普通用户被拦下。
	if h.requirePurchase && !h.enabled && base.Mode == "live" && !isAdmin && kind != "render" {
		return nil, apperr.WithStatus(409, "付费生成服务尚待管理员配置")
	}
	if pricing == nil || kind == "render" {
		if kind == provider.DirectorImageJob && !isAdmin {
			return nil, apperr.WithStatus(http.StatusServiceUnavailable, "AI 识图的积分计费暂不可用")
		}
		if kind == provider.VoiceDesignJob && !isAdmin {
			return nil, apperr.WithStatus(http.StatusServiceUnavailable, "音色生成的积分计费暂不可用")
		}
		if user.UsesBonnieWallet() && !isAdmin && base.Mode == "live" && kind != "render" {
			return nil, apperr.WithStatus(503, "共享积分任务的生成定价尚未配置")
		}
		return free(), nil
	}
	quote, err := billing.QuoteJob(pricing, qcfg, pm, kind, input)
	if err != nil {
		return nil, err
	}
	quote["required"] = intValMap(quote["total"]) > 0
	if quote["required"] == true {
		if !user.UsesBonnieWallet() {
			return nil, apperr.WithCode(http.StatusConflict, "BONNIE_LINK_REQUIRED", "请先关联 Bonnie 账号，生成任务统一使用 Bonnie 共享积分")
		}
		if !h.points.Enabled() {
			return nil, apperr.WithStatus(http.StatusServiceUnavailable, "Bonnie 共享积分未配置，暂时无法提交付费任务")
		}
		quote["walletSource"] = "bonnie"
	}
	return quote, nil
}

// 编译期断言：计费钩子必须由 BillingHandler 实现（漏实现会在编译期就炸，
// 而不是像以前那样悄悄退化成「任务照跑、积分不扣」）。
var _ JobBilling = (*BillingHandler)(nil)

// ProjectCreatePolicy is shared by creation, copy, import and catalog conversion.
func (h *BillingHandler) ProjectCreatePolicy(ownerID, mode string) (int, error) {
	if h.isAdminUser(ownerID) {
		return 0, nil
	}
	ent := h.EntitlementsOf(&model.User{ID: ownerID})
	if mode == "canvas" && !ent.Features.Canvas {
		return 0, apperr.Forbidden("当前套餐不支持画布模式，升级套餐后可用")
	}
	quotas, err := features.ReadQuotas(context.Background(), h.db)
	if err != nil {
		return 0, err
	}
	return billing.ResolveQuota(ent.Limits.Projects, quotas.UserProjectLimit), nil
}

func lockJobTarget(tx *sql.Tx, job *model.Job, library bool, canvasLimits ...int) error {
	if job.Kind == model.JobBonnieAudio && job.ProjectID == "" {
		// Standalone audio has no project or library row to reserve. Wallet,
		// daily quota and idempotency checks still run in the normal transaction.
		return nil
	}
	query := "SELECT data FROM projects WHERE id=? AND owner_id=? FOR UPDATE"
	var target string
	var expectedRevision, currentRevision int64
	destination := []any{&target}
	if library {
		query = "SELECT data FROM library WHERE id=? AND owner_id=? FOR UPDATE"
	} else if job.Kind == "video" {
		var input struct {
			MCPQuote string `json:"mcpWorkspaceQuote"`
			Revision int64  `json:"revision"`
		}
		if json.Unmarshal([]byte(job.Input), &input) == nil && input.MCPQuote != "" {
			expectedRevision = input.Revision
			query = "SELECT data, version FROM projects WHERE id=? AND owner_id=? FOR UPDATE"
			destination = append(destination, &currentRevision)
		}
	}
	if err := tx.QueryRow(query, job.ProjectID, job.OwnerID).Scan(destination...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.NotFound("项目或素材已不存在")
		}
		return err
	}
	if expectedRevision > 0 && currentRevision != expectedRevision {
		return apperr.Conflict("项目已更新，请重新读取项目并报价")
	}
	rows, err := tx.Query("SELECT kind,input FROM jobs WHERE project_id=? AND owner_id=? AND status IN ('queued','running',?)",
		job.ProjectID, job.OwnerID, model.JobAwaitingBonnie)
	if err != nil {
		return err
	}
	defer rows.Close()
	activeNodes := map[string]bool{}
	reserved := 0
	for rows.Next() {
		var kind, input string
		if err := rows.Scan(&kind, &input); err != nil {
			return err
		}
		if kind != "canvas-node" || job.Kind != "canvas-node" {
			return apperr.Conflict("该项目已有进行中的任务，请等待完成或先取消")
		}
		nodes := canvasJobNodes(input)
		if len(nodes) == 0 {
			return apperr.Conflict("旧版画布任务仍在执行，请等待完成")
		}
		for id := range nodes {
			activeNodes[id] = true
		}
		reserved += canvasJobCapacity(input)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(activeNodes) == 0 {
		return nil
	}
	nextNodes := canvasJobNodes(job.Input)
	if len(nextNodes) == 0 {
		return apperr.Conflict("画布任务缺少节点编号")
	}
	var project map[string]any
	if err := json.Unmarshal([]byte(target), &project); err != nil {
		return err
	}
	board := canvas.FromMap(project)
	for id := range nextNodes {
		if activeNodes[id] {
			return apperr.Conflict("该画布节点已有任务在生成")
		}
		if canvas.BlockedBy(board, id, activeNodes) {
			return apperr.Conflict("所选节点的上游还在生成，请等待上游完成，或将上下游一起运行")
		}
	}
	for id := range activeNodes {
		if canvas.BlockedBy(board, id, nextNodes) {
			return apperr.Conflict("该节点的下游正在生成，请稍后重新运行这个节点")
		}
	}
	if len(canvasLimits) > 0 && canvasLimits[0] > 0 && reserved+canvasJobCapacity(job.Input) > canvasLimits[0] {
		return apperr.Conflict(fmt.Sprintf("当前套餐允许 %d 个画布节点同时生成，请等待部分节点完成后再提交", canvasLimits[0]))
	}
	return nil
}

func canvasJobCapacity(input string) int {
	var body struct {
		Parallelism int `json:"parallelism"`
		Targets     []struct {
			Status string `json:"status"`
		} `json:"targets"`
	}
	if json.Unmarshal([]byte(input), &body) != nil {
		return 1
	}
	count := 0
	for _, target := range body.Targets {
		switch target.Status {
		case "completed", "failed", "skipped", "cancelled":
		default:
			count++
		}
	}
	if body.Parallelism > 0 {
		count = min(count, body.Parallelism)
	}
	return count
}

func canvasJobNodes(input string) map[string]bool {
	var body struct {
		Targets []struct {
			ID string `json:"canvasNodeId"`
		} `json:"targets"`
	}
	if json.Unmarshal([]byte(input), &body) != nil {
		return nil
	}
	nodes := make(map[string]bool, len(body.Targets))
	for _, target := range body.Targets {
		if target.ID != "" {
			nodes[target.ID] = true
		}
	}
	return nodes
}

// SettleJob 对齐原 store.onJobState → reconcileJob：
// 任务每次状态变化（进度心跳、终态、取消、重新排队）都结算/释放一次冻结。
//
// 由 worker 的 setJob / setJobProgress / setJobTerminal / requeue / cancel 统一触发。
// ReconcileJob 自身幂等：条目已是 settled/released 时直接跳过。
//
// 结算失败（行锁超时、DB 抖动）不能只 log：这笔冻结会永久挂在 hold 里，
// 所以失败时补一条本地消息，由 StartCompensation 的定时循环重放。
func (h *BillingHandler) SettleJob(jobID string) {
	if h == nil || h.db == nil || jobID == "" {
		return
	}
	var status, kind, input string
	if err := h.db.QueryRow("SELECT status,kind,input FROM jobs WHERE id=?", jobID).Scan(&status, &kind, &input); err != nil {
		return
	}
	job := map[string]any{"id": jobID, "status": status, "kind": kind, "input": input}
	if err := h.Transaction(func(tx *sql.Tx) error { return h.store.ReconcileJob(tx, job) }); err != nil {
		log.Printf("[billing] 任务结算失败，转本地消息补偿 job=%s status=%s err=%v", jobID, status, err)
		h.enqueueSettle(jobID, err.Error())
		return
	}
	// 终态且结算成功：消息当场收尾，不用等 60 秒一轮的补偿循环再空跑一次。
	if jobTerminalStatus(status) {
		h.store.OutboxDoneByRef(billing.OutboxJobSettle, jobID)
	}
}

// CloseExpiredPendingOrders closes expired local orders. Orders issued to a
// channel remain eligible for reconciliation until the channel confirms the outcome.
func (h *BillingHandler) CloseExpiredPendingOrders(ctx context.Context) (int, error) {
	if h == nil || h.store == nil {
		return 0, nil
	}
	now := time.Now().UTC()
	var closed int
	err := h.Transaction(func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx,
			`UPDATE billing_orders SET status='closed'
			 WHERE status='pending' AND (provider_tx IS NULL OR provider_tx='') AND (expires_at <= ? OR
			 CAST(JSON_UNQUOTE(JSON_EXTRACT(IF(JSON_VALID(data),data,'{}'), '$.bonniePaymentExpiresAt')) AS SIGNED)
			 BETWEEN 1 AND ? OR
			 JSON_UNQUOTE(JSON_EXTRACT(IF(JSON_VALID(data),data,'{}'), '$.checkout.expiresAt')) <= ?)`,
			now.Format("2006-01-02T15:04:05.000Z"), now.UnixMilli(), now.Format("2006-01-02T15:04:05.000Z"))
		if err != nil {
			return err
		}
		affected, _ := result.RowsAffected()
		closed = int(affected)
		return nil
	})
	return closed, err
}

// StartOrderExpiry closes expired orders and reconciles missing channel callbacks.
func (h *BillingHandler) StartOrderExpiry(ctx context.Context) {
	if h == nil || h.store == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			if _, err := h.CloseExpiredPendingOrders(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[billing] 清理未支付订单失败: %v", err)
			}
			h.reconcileRecentPayments(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Check recent, unconfirmed cashier orders even when the client is gone. The
// next-check timestamp provides backoff and prevents replicas repeating a query.
func (h *BillingHandler) reconcileRecentPayments(ctx context.Context) {
	now := time.Now().UTC()
	format := func(t time.Time) string { return t.Format("2006-01-02T15:04:05.000Z") }
	rows, err := h.db.QueryContext(ctx, `SELECT id,status FROM billing_orders
		WHERE status IN ('pending','closed') AND COALESCE(provider_tx,'')='' AND created_at >= ?
		AND next_payment_check_at <= ? AND JSON_VALID(data)
		AND (JSON_EXTRACT(data,'$.checkoutAttempted')=true OR JSON_EXTRACT(data,'$.checkout.type') IS NOT NULL)
		AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data,'$.channelCloseConfirmed')),'false')<>'true'
		ORDER BY next_payment_check_at,created_at LIMIT 20`, format(now.Add(-7*24*time.Hour)), format(now))
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[billing] 查询待核对订单失败: %v", err)
		}
		return
	}
	type candidate struct{ id, status string }
	var candidates []candidate
	for rows.Next() {
		var order candidate
		if err := rows.Scan(&order.id, &order.status); err != nil {
			break
		}
		candidates = append(candidates, order)
	}
	rows.Close()
	for _, order := range candidates {
		if ctx.Err() != nil {
			return
		}
		key := "order:" + order.id
		if _, loaded := h.locks.LoadOrStore(key, true); loaded {
			continue
		}
		func() {
			defer h.locks.Delete(key)
			now := time.Now().UTC()
			delay := 2 * time.Minute
			if order.status == "closed" {
				delay = 20 * time.Minute
			}
			claim, err := h.db.ExecContext(ctx, `UPDATE billing_orders SET next_payment_check_at=?
				WHERE id=? AND next_payment_check_at<=? AND COALESCE(provider_tx,'')=''`, format(now.Add(delay)), order.id, format(now))
			if err != nil {
				return
			}
			if n, _ := claim.RowsAffected(); n != 1 {
				return
			}
			if err := h.Transaction(func(tx *sql.Tx) error {
				current, err := h.store.OrderLocked(tx, order.id)
				if err != nil {
					return err
				}
				fresh, err := h.queryOrderTx(tx, current)
				if err != nil || strOfMap(fresh["provider_tx"]) != "" ||
					time.Now().Before(billing.OrderPaymentDeadline(fresh)) || isXpayOrder(fresh) {
					return err
				}
				data, _ := fresh["data"].(map[string]any)
				if data["channelCloseConfirmed"] == true || !orderReachedCashier(fresh) {
					return nil
				}
				if err := h.providers[strOfMap(fresh["channel"])].Close(fresh); err != nil {
					return err
				}
				_, err = h.confirmChannelClose(tx, fresh)
				return err
			}); err != nil && ctx.Err() == nil {
				log.Printf("[billing] 订单后台核对失败 order=%s: %v", order.id, err)
			}
		}()
	}
}

// enqueueSettle 补一条结算消息（独立事务：主事务已经回滚了）。
func (h *BillingHandler) enqueueSettle(jobID, why string) {
	_ = h.Transaction(func(tx *sql.Tx) error {
		return h.store.EnqueueOutbox(tx, billing.OutboxJobSettle, jobID, why)
	})
}

// StartCompensation 本地消息表的定时补偿循环（60 秒一轮）。
//
// 覆盖两类「消息丢了」的场景：
//  1. 冻结积分时落了消息，但任务跑到一半进程被 kill —— 重启后消息还在，继续投递；
//  2. SettleJob 当场失败 —— 补消息后由这里重放。
//
// 任务还在跑的消息按 60 秒 keepalive 推到下一轮，只有在「任务终态 + 结算成功」
// 之后才标记 done，因此不会漏也不会重复扣（ReconcileJob 幂等 + 行锁）。
func (h *BillingHandler) StartCompensation(ctx context.Context) {
	if h == nil || h.store == nil {
		return
	}
	log.Println("[billing] 结算补偿已启动（本地消息表 billing_outbox，60 秒一轮）")
	go func() {
		// 启动后先等 8 秒再跑第一轮：让 worker.Recover 先把上次残留的 running
		// 任务判成 failed，否则第一轮会把它们当成「还在跑」白等一轮。
		select {
		case <-ctx.Done():
			return
		case <-time.After(8 * time.Second):
		}
		h.drainOutbox()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.drainOutbox()
			}
		}
	}()
}

const (
	outboxKeepalive = 60 * time.Second // 任务还在跑：下一轮再看
	outboxMaxTries  = 20               // 结算持续报错：重试上限
	outboxMaxDelay  = 10 * time.Minute // 退避上限
)

func (h *BillingHandler) drainOutbox() {
	for _, m := range h.store.DueOutbox(50) {
		id := strOfMap(m["id"])
		ref := strOfMap(m["ref_id"])
		attempts := int(intValMap(m["attempts"])) + 1
		if strOfMap(m["topic"]) != billing.OutboxJobSettle {
			h.store.OutboxDead(id, "未知消息类型："+strOfMap(m["topic"]))
			continue
		}
		h.replaySettle(id, ref, attempts)
	}
}

func (h *BillingHandler) replaySettle(id, jobID string, attempts int) {
	var status, kind, input string
	err := h.db.QueryRow("SELECT status,kind,input FROM jobs WHERE id=?", jobID).Scan(&status, &kind, &input)
	if err != nil {
		// 任务记录没了（历史数据被清、入队时写库失败但冻结已提交）：
		// 按失败结算，把冻结退回去，别让积分挂着。
		job := map[string]any{"id": jobID, "status": "failed", "kind": "", "input": "{}"}
		if e := h.Transaction(func(tx *sql.Tx) error { return h.store.ReconcileJob(tx, job) }); e != nil {
			h.outboxRetry(id, attempts, e.Error())
			return
		}
		h.store.OutboxDone(id)
		return
	}
	if !jobTerminalStatus(status) {
		// 还在跑（queued/running）：留着，下一轮再看。
		h.store.OutboxLater(id, attempts, "", outboxKeepalive)
		return
	}
	job := map[string]any{"id": jobID, "status": status, "kind": kind, "input": input}
	if e := h.Transaction(func(tx *sql.Tx) error { return h.store.ReconcileJob(tx, job) }); e != nil {
		h.outboxRetry(id, attempts, e.Error())
		return
	}
	h.store.OutboxDone(id)
}

func (h *BillingHandler) outboxRetry(id string, attempts int, why string) {
	if attempts >= outboxMaxTries {
		log.Printf("[billing] 任务结算补偿放弃（冻结积分需人工核对）msg=%s err=%s", id, why)
		h.store.OutboxDead(id, why)
		return
	}
	delay := time.Duration(attempts*attempts) * 5 * time.Second
	if delay > outboxMaxDelay {
		delay = outboxMaxDelay
	}
	log.Printf("[billing] 任务结算补偿重试 msg=%s 第 %d 次 err=%s", id, attempts, why)
	h.store.OutboxLater(id, attempts, why, delay)
}

func jobTerminalStatus(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

// ---- Bonnie 积分同步补偿 ----

const (
	bonniePointMaxTries = 12
	bonniePointMaxDelay = 10 * time.Minute
)

// StartBonniePoints 定时投递 bonnie_point_outbox。扣分事务提交后也会主动
// 触发一次 drain，正常路径不用等 ticker。
func (h *BillingHandler) StartBonniePoints(ctx context.Context) {
	if h == nil || h.store == nil {
		return
	}
	if h.points == nil || !h.points.Enabled() {
		log.Println("[bonnie] 积分同步未配置，消息会保留在本地表等待配置")
		return
	}
	log.Println("[bonnie] 积分同步补偿已启动（bonnie_point_outbox，30 秒一轮）")
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		h.drainBonniePoints()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.drainBonniePoints()
			}
		}
	}()
}

func (h *BillingHandler) drainBonniePoints() {
	if h == nil || h.points == nil || !h.points.Enabled() {
		return
	}
	for _, m := range h.store.DueBonniePoints(50) {
		switch m.Kind {
		case "recharge", "recharge_refund":
			h.deliverBonnieOrderMessage(m)
		case "refund":
			h.syncBonnieRefund(m)
		default:
			h.syncBonnieDebit(m)
		}
	}
}

func (h *BillingHandler) syncBonnieDebit(m billing.BonniePointMessage) {
	if ok, err := h.bonnieSubStillMatches(m); err != nil {
		h.bonniePointRetry(m, err)
		return
	} else if !ok {
		h.store.BonniePointDead(m.ID, "Bonnie 关联已变更，停止同步")
		return
	}
	change := bonnie.PointChange{
		UserID: m.BonnieSub, Delta: m.Delta, Balance: m.BalanceAfter,
		Reference: m.Reference, Kind: m.Kind, Note: "千影本地积分变动",
		OccurredAt: time.Now().UTC(),
	}
	if err := h.points.Sync(context.Background(), change); err != nil {
		h.bonniePointRetry(m, err)
		return
	}
	h.store.BonniePointDone(m.ID)
}

func (h *BillingHandler) syncBonnieRefund(m billing.BonniePointMessage) {
	if m.DebitReference == "" || m.Delta <= 0 {
		h.store.BonniePointDead(m.ID, "退款消息缺少原扣款或金额无效")
		return
	}
	status, debitSub, found, err := h.store.BonniePointRow(m.DebitReference)
	if err != nil {
		h.bonniePointRetry(m, err)
		return
	}
	if !found {
		h.store.BonniePointSkipped(m.ID, "原扣款未同步到 Bonnie，无需退分")
		return
	}
	// 退分回原扣款账号，不跟随用户当前绑定：用户可能已解绑/换绑，但原账号
	// 确实被扣过分。只校验这条退分消息与原扣款的账号一致，防止串号退分。
	if debitSub != m.BonnieSub {
		h.store.BonniePointDead(m.ID, "原扣款与退分消息的 Bonnie 账号不一致，需人工核对")
		return
	}
	switch status {
	case billing.BonniePointDone:
		// 原扣款已确认，可以退分。
	case billing.BonniePointDead, billing.BonniePointSkipped:
		h.store.BonniePointSkipped(m.ID, "原扣款未成功写入 Bonnie，无需退分")
		return
	case billing.BonniePointReview:
		h.store.BonniePointReview(m.ID, "原扣款状态待核对，暂不退分")
		return
	default:
		// 扣分消息还在重试：等它完成后再退，避免 Bonnie 侧先退后扣。
		h.store.BonniePointLater(m.ID, m.Attempts, "等待原扣款同步", 30*time.Second)
		return
	}
	receipt, err := h.points.Refund(context.Background(), m.BonnieSub, m.DebitReference, m.Reference, m.Delta, "千影本地退款")
	if err != nil {
		if bonnieRefundPermanent(err) {
			h.store.BonniePointDead(m.ID, err.Error())
			return
		}
		h.bonniePointRetry(m, err)
		return
	}
	if receipt.AvailableRestoredPoints != receipt.Points {
		note := fmt.Sprintf("Bonnie 退分部分恢复：请求 %d，可用恢复 %d（过期 %d，抵扣 %d）",
			receipt.Points, receipt.AvailableRestoredPoints, receipt.ExpiredPoints, receipt.OffsetPoints)
		log.Printf("[bonnie] 退款需核对 ref=%s user=%s %s", m.Reference, m.UserID, note)
		h.store.BonniePointReview(m.ID, note)
		return
	}
	h.store.BonniePointDone(m.ID)
}

func (h *BillingHandler) bonnieSubStillMatches(m billing.BonniePointMessage) (bool, error) {
	var sub string
	err := h.db.QueryRow("SELECT COALESCE(bonnie_sub,'') FROM users WHERE id=? AND disabled=0", m.UserID).Scan(&sub)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return sub == m.BonnieSub, nil
}

func (h *BillingHandler) bonniePointRetry(m billing.BonniePointMessage, err error) {
	attempts := m.Attempts + 1
	if attempts >= bonniePointMaxTries {
		log.Printf("[bonnie] 积分同步放弃（转异常队列）ref=%s user=%s err=%v", m.Reference, m.UserID, err)
		h.store.BonniePointDead(m.ID, err.Error())
		return
	}
	delay := time.Duration(attempts*attempts) * 5 * time.Second
	if delay > bonniePointMaxDelay {
		delay = bonniePointMaxDelay
	}
	log.Printf("[bonnie] 积分同步失败 ref=%s 第 %d 次 err=%v", m.Reference, attempts, err)
	h.store.BonniePointLater(m.ID, attempts, err.Error(), delay)
}

// bonnieRefundPermanent 判断退分错误是否重试也不会成功。配置/权限/业务号冲突
// 直接进异常队列；429 和 5xx 继续退避重试。
func bonnieRefundPermanent(err error) bool {
	var problem *bonnie.APIError
	if !errors.As(err, &problem) {
		return false
	}
	if problem.Status == http.StatusTooManyRequests || problem.Status >= 500 {
		return false
	}
	switch problem.Code {
	case "INVALID_CLIENT", "WALLET_SCOPE_REQUIRED", "WALLET_PILOT_REQUIRED", "WALLET_COLLECTION_MODE",
		"INVALID_REFUND_REFERENCE", "DEBIT_NOT_FOUND", "DEBIT_REFUND_AMOUNT_EXCEEDED",
		"DEBIT_ALLOCATIONS_UNAVAILABLE", "WALLET_BATCH_INCONSISTENT", "IDEMPOTENCY_CONFLICT":
		return true
	}
	return problem.Status >= 400 && problem.Status < 500
}

// RequireBonnieAdmin 供后台异常消息接口复用。
func (h *BillingHandler) RequireBonnieAdmin(c *gin.Context) bool {
	u := middleware.CurrentUser(c)
	if u == nil || !h.isAdmin(u) {
		apperr.Fail(c, apperr.Forbidden("此操作仅限账务管理员"))
		return false
	}
	return true
}

// CreateBilledJob uses the same quote as the client and records the debit before execution.
func (h *BillingHandler) CreateBilledJob(store *worker.Store, user *model.User, job *model.Job, project *domain.Project, input map[string]any) error {
	if user == nil {
		return apperr.Unauthorized("请先登录")
	}
	library := input["library"] == true
	q, err := h.quoteProject(user, project, input)
	if err != nil {
		return err
	}
	// 对齐原版：`job.input.quoteHash !== q.hash` → 409「生成费用已变化，请重新确认」。
	// 报价以服务端重算结果为准，前端传上来的只是「用户确认过的那份」的指纹。
	confirmed := strOfMap(input["quoteHash"])
	if (q["required"] == true || job.Kind == model.JobSegmentEnhance || job.Kind == "canvas-node" && confirmed != "") && confirmed != strOfMap(q["hash"]) {
		return apperr.WithStatus(409, "生成费用已变化，请重新确认")
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return err
	}
	job.Input = string(encoded)
	return h.createBonnieJob(store, user, job, q, library)
}

// isGuest 访客账号（guest_account 登记过）不参与计费。
// 表在早期库可能不存在，查询失败按「不是访客」处理。
func (h *BillingHandler) isGuest(userID string) bool {
	var n int
	if err := h.db.QueryRow("SELECT COUNT(1) FROM guest_account WHERE user_id=?", userID).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// Enabled 收款/计费是否已启用（启动日志与自检用）。
func (h *BillingHandler) Enabled() bool { return h != nil && h.enabled }

// SetBonniePoints 注入 Bonnie 共享积分客户端；未配置时消息保留在本地表里。
func (h *BillingHandler) SetBonniePoints(client *bonnie.PointsClient) { h.points = client }

// BonniePoints 返回已注入的共享积分客户端，供运营后台只读查询余额。
func (h *BillingHandler) BonniePoints() *bonnie.PointsClient {
	if h == nil {
		return nil
	}
	return h.points
}

func (h *BillingHandler) isAdminUser(userID string) bool {
	if h == nil || h.db == nil || userID == "" {
		return false
	}
	var count int64
	_ = h.db.QueryRow("SELECT COUNT(1) FROM system_admins WHERE user_id=?", userID).Scan(&count)
	return count > 0
}

// ---- 路由方法 ----

// enrichOrderPaymentDeadline 把服务端算出的订单付款截止时间下发给客户端。
// 订单列表和支付弹窗必须用同一个 deadline，否则同一笔单会出现两个倒计时。
func enrichOrderPaymentDeadline(order map[string]any, now time.Time) {
	if order == nil {
		return
	}
	deadline := billing.OrderPaymentDeadline(order)
	if deadline.IsZero() {
		return
	}
	order["paymentExpiresAt"] = deadline.UTC().Format("2006-01-02T15:04:05.000Z")
	order["paymentRemainingSeconds"] = max(0, int((deadline.Sub(now)+time.Second-1)/time.Second))
}

func paymentOrderResponse(c *gin.Context, status int, order map[string]any) {
	now := time.Now().UTC()
	if order != nil {
		order["serverNow"] = now.Format(time.RFC3339Nano)
		enrichOrderPaymentDeadline(order, now)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, order)
}

func (h *BillingHandler) Overview(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	c.Header("Cache-Control", "no-store")
	var wallet map[string]any
	walletError := ""
	var orders, refunds, ledger, holds []map[string]any
	var nextOrderCursor string
	var orderCounts billing.OrderCounts
	if err := h.Transaction(func(tx *sql.Tx) error {
		var err error
		orders, nextOrderCursor, err = h.store.Orders(tx, user.ID, "", "", 30)
		if err != nil {
			return err
		}
		orderCounts, err = h.store.OrderCounts(tx, user.ID)
		if err != nil {
			return err
		}
		refunds = h.store.Refunds(tx, user.ID)
		ledger = h.store.Ledger(tx, user.ID)
		holds = h.store.Holds(tx, user.ID)
		if !user.UsesBonnieWallet() {
			// 本地钱包账号仍要能看到自己的余额；之前这里只处理 Bonnie，
			// 又把 walletSource 恒写成 bonnie，导致小程序把本地账号也当成
			// 共享积分账号，充值页直接不显示套餐。
			wallet = h.store.Wallet(tx, user.ID)
		}
		return nil
	}); err != nil {
		apperr.Fail(c, err)
		return
	}
	if user.UsesBonnieWallet() {
		balance, err := h.sharedBalance(c.Request.Context(), user)
		if err != nil {
			walletError = err.Error()
		} else {
			wallet = walletOverview(balance)
		}
	}
	walletSource := "local"
	if user.UsesBonnieWallet() {
		walletSource = "bonnie"
	}
	client := "web"
	// 小程序显式带 client=mini（充值页两个请求都会带）；
	// 同时保留 Bearer 判断，老客户端只带 Authorization 也能进小程序套餐分支。
	if c.GetBool("authViaBearer") || c.Query("client") == "mini" {
		client = "mini"
	}
	products := h.productsFor(client)
	// 对齐原版 overview：每个商品附带 purchaseTerms（首充/会员加赠、可购资格）。
	var policy map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		policy = h.store.Policy(tx)
		for _, p := range products {
			if d, ok := p["data"].(map[string]any); ok {
				p["purchase"] = h.store.PurchaseTerms(tx, user.ID, d)
			}
		}
		return nil
	})
	readiness := billing.PaymentReadiness(h.env)
	channels := []map[string]any{}
	for _, p := range h.providers {
		channels = append(channels, map[string]any{"id": p.Channel(), "modes": p.Modes(), "sandbox": p.Sandbox()})
	}
	var membership map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		membership = h.store.MembershipState(tx, user.ID)
		return nil
	})
	state := h.pricing.Load()
	configured := pricingConfiguredFor(h.generationPricing(state, h.cfg()))
	if client == "web" {
		// 网页店面只展示能同步进 Bonnie 共享钱包的个人套餐和积分包。
		eligible := []map[string]any{}
		for _, product := range products {
			pd, _ := product["data"].(map[string]any)
			if bonnieRechargeProduct(pd) {
				eligible = append(eligible, product)
			}
		}
		products = eligible
	}
	serverNow := time.Now().UTC()
	for _, o := range orders {
		enrichOrderPaymentDeadline(o, serverNow)
	}
	c.JSON(http.StatusOK, map[string]any{
		"billingEnabled": h.enabled, "administratorUnlimited": h.isAdmin(user),
		"serverNow":  serverNow.Format("2006-01-02T15:04:05.000Z"),
		"enabled":    h.active() == nil && client == "web" && user.UsesBonnieWallet() && walletError == "",
		"configured": configured,
		"isAdmin":    h.isAdmin(user), "isGuest": false, "readiness": readiness, "channels": channels,
		"xpayReady": h.xpay != nil && h.xpay.Ready(), "xpayPushReady": h.xpay != nil && h.xpay.PushReady(),
		"commercePolicy": policy,
		"products":       products, "membership": membership, "wallet": wallet,
		"workspace": nil,
		"orders":    orders, "refunds": refunds, "ledger": ledger, "holds": holds,
		"nextOrderCursor": nextOrderCursor, "orderCounts": orderCounts,
		"wechatBound":           h.wechatBound(user.ID),
		"walletSource":          walletSource,
		"walletError":           walletError,
		"bonnieWalletAvailable": user.UsesBonnieWallet() && h.points.Enabled(),
		"bonnieRecharge":        client == "web" && user.UsesBonnieWallet(),
	})
}

// wechatBound 对齐原版 overview 的 wechatBound 字段。
func (h *BillingHandler) wechatBound(userID string) bool {
	var openid string
	_ = h.db.QueryRow("SELECT openid FROM billing_wechat_users WHERE user_id=?", userID).Scan(&openid)
	return openid != ""
}

// videoCatalogFor 按套餐权限过滤后的视频价目表。
// 套餐里给了白名单就只留白名单内的模型 —— 前端清晰度下拉的候选来自这里，
// 用户看不到未授权的模型；后端 CheckJobModels 再兜一次。
func videoCatalogFor(pricing map[string]any, cfg *provider.Config, ent billing.Entitlements) []map[string]any {
	out := []map[string]any{}
	options := videoDisplayOptions(cfg, ent)
	models := make([]string, 0, len(options))
	for model := range options {
		models = append(models, model)
	}
	slices.Sort(models)
	for _, model := range models {
		for _, resolution := range options[model] {
			for _, workspace := range []string{"story", "whole", "episodic", "canvas"} {
				if checkWorkspaceModel(cfg, workspace, "video", model) != nil {
					continue
				}
				rule := billing.VideoPriceRule(pricing, model, resolution, workspace)
				if rule == nil {
					continue
				}
				row := map[string]any{
					"model": model, "resolution": resolution, "workspace": workspace,
					"creditsPerCall":   intValMap(rule["creditsPerCall"]),
					"creditsPerSecond": intValMap(rule["creditsPerSecond"]),
				}
				for _, key := range []string{"creditsPerInputSecond", "freeUntil", "flatRate"} {
					if value := rule[key]; value != nil {
						row[key] = value
					}
				}
				out = append(out, row)
			}
		}
	}
	return out
}

// generationCatalogFor 非视频类（文本 / 图片 / 配音）的价目表，随 /config 下发。
//
// 为什么视频有单独的 videoCatalog、这里还要再来一张：
// 视频按「模型 + 清晰度」分档，前端要拿它渲染清晰度下拉的「· N 积分/秒」；
// 而文本 / 图片 / 配音是「按 token」或「按次」计价，字段形状不同，混在一张表里
// 会让前端每处都要重新判断。分开之后两边都是「按 kind 取行」。
//
// 为什么要下发而不是让前端写死价：
// 计价规则存在 DB 里、管理员随时能改。画布节点卡片上「约 N 积分」必须和
// 后台价目表同源，否则用户看到的预估与实际扣费不是一回事，会以为画布乱扣。
func generationCatalogFor(pricing map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, r := range billing.RulesOf(pricing) {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		kind := strOfMap(rm["kind"])
		if kind == "video" {
			continue
		}
		model := strOfMap(rm["model"])
		if model == "" {
			continue
		}
		row := map[string]any{
			"kind":             kind,
			"model":            model,
			"creditsPerCall":   intValMap(rm["creditsPerCall"]),
			"creditsPerSecond": intValMap(rm["creditsPerSecond"]),
		}
		// token 单价要原样带上：文本节点按输入/输出千 token 计价，
		// 少这两个字段前端就只能显示「未配置」。
		if v, ok := rm["inputPerThousand"]; ok && v != nil {
			row["inputPerThousand"] = intValMap(v)
		}
		if v, ok := rm["outputPerThousand"]; ok && v != nil {
			row["outputPerThousand"] = intValMap(v)
		}
		if res := strOfMap(rm["resolution"]); res != "" {
			row["resolution"] = res
		}
		if ws := strOfMap(rm["workspace"]); ws != "" {
			row["workspace"] = ws
		}
		if until := strOfMap(rm["freeUntil"]); until != "" {
			row["freeUntil"] = until
		}
		if rm["exactModel"] == true {
			row["exactModel"] = true
		}
		if rm["flatRate"] == true {
			row["flatRate"] = true
		}
		if rm["basePrice"] == true {
			row["basePrice"] = true
		}
		out = append(out, row)
	}
	return out
}

func (h *BillingHandler) productsFor(client string) []map[string]any {
	var products []map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		for _, product := range h.store.Products(tx, false) {
			data, _ := product["data"].(map[string]any)
			if billing.ProductShownOn(data, client) {
				products = append(products, product)
			}
		}
		return nil
	})
	return products
}

func (h *BillingHandler) QuoteRoute(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	clearJobProgress(body)
	delete(body, "models")
	delete(body, "library")
	if strOfMap(body["kind"]) == "canvas-node" {
		delete(body, "targets")
	}
	project, err := h.projects.GetOwned(strOfMap(body["projectId"]), user.ID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := pinCanvasSkill(c.Request.Context(), h.skillDB, user.ID, strOfMap(body["kind"]), body); err != nil {
		apperr.Fail(c, err)
		return
	}
	q, err := h.QuoteForRequest(c.Request.Context(), user, project, body)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, q)
}

func (h *BillingHandler) QuoteForRequest(ctx context.Context, user *model.User, project *domain.Project, input map[string]any) (map[string]any, error) {
	if user == nil {
		return nil, apperr.Unauthorized("请先登录")
	}
	q, err := h.quoteProject(user, project, input)
	if err != nil {
		return nil, err
	}
	if q["required"] == true {
		balance, err := h.sharedBalance(ctx, user)
		if err != nil {
			return nil, err
		}
		q["wallet"] = walletOverview(balance)
	}
	return q, nil
}

// ---- 辅助 ----

func projectToMap(p *domain.Project) map[string]any {
	b, _ := json.Marshal(p)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func intValMap(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

func strOfMap(v any) string {
	s, _ := v.(string)
	return s
}

func numEqual(a, b any) bool {
	return intValMap(a) == intValMap(b)
}

// isXpayOrder 判断订单是否走小程序虚拟支付（退款/查单 API 与普通微信支付不通用）。
func isXpayOrder(order map[string]any) bool {
	data, _ := order["data"].(map[string]any)
	checkout, _ := data["checkout"].(map[string]any)
	return strOfMap(checkout["type"]) == "xpay"
}

// queryOrderTx 对齐原版 queryOrder()：已支付或未尝试支付的订单直接返回，
// 否则向渠道查询并按结果落库（用户查单与管理员查单共用）。
func (h *BillingHandler) queryOrderTx(tx *sql.Tx, order map[string]any) (map[string]any, error) {
	if strOfMap(order["provider_tx"]) != "" {
		return order, nil
	}
	data, _ := order["data"].(map[string]any)
	if !orderReachedCashier(order) || data["channelCloseConfirmed"] == true {
		return order, nil
	}
	// 虚拟支付没有 APIv3 的商户查单接口，走 xpay/query_order。
	if checkout, _ := data["checkout"].(map[string]any); strOfMap(checkout["type"]) == "xpay" {
		if h.xpay == nil || !h.xpay.Ready() {
			return nil, apperr.WithStatus(409, "微信小程序虚拟支付尚未配置")
		}
		openid := strOfMap(checkout["openid"])
		if openid == "" {
			// 旧订单的付款人写在微信授权表中，继续支持查询历史订单。
			if err := tx.QueryRow("SELECT openid FROM billing_wechat_users WHERE user_id=?", strOfMap(order["user_id"])).Scan(&openid); err != nil && err != sql.ErrNoRows {
				return nil, err
			}
		}
		if openid == "" {
			return order, nil
		}
		res, e := h.xpay.QueryOrder(openid, strOfMap(order["id"]))
		if e != nil {
			return nil, e
		}
		recharge, e := h.store.BonnieRecharge(tx, strOfMap(order["id"]))
		if e != nil {
			return nil, e
		}
		if recharge != nil {
			// xpay 的查单响应没有商户号；Bonnie 快照里的商户就是本单
			// 绑定的收款方，补上供 Store.Received 做一致性校验。
			res["merchantId"] = recharge.Terms.MerchantID
		}
		if strOfMap(res["state"]) == "paid" {
			return h.store.Received(tx, res)
		}
		if res["closed"] == true {
			return h.confirmChannelClose(tx, order)
		}
		return order, nil
	}
	p := h.providers[strOfMap(order["channel"])]
	if p == nil {
		return nil, apperr.WithStatus(http.StatusBadGateway, "订单的支付渠道暂不可用，请稍后查询原订单")
	}
	res, e := p.Query(order)
	if e != nil {
		return nil, e
	}
	if strOfMap(res["state"]) == "paid" {
		return h.store.Received(tx, res)
	}
	if res["closed"] == true {
		return h.confirmChannelClose(tx, order)
	}
	return order, nil
}

func orderReachedCashier(order map[string]any) bool {
	data, _ := order["data"].(map[string]any)
	return data["checkoutAttempted"] == true || data["checkout"] != nil
}

// confirmChannelClose records that the old cashier can no longer accept payment.
// The caller holds the order row lock.
func (h *BillingHandler) confirmChannelClose(tx *sql.Tx, order map[string]any) (map[string]any, error) {
	orderID := strOfMap(order["id"])
	data, _ := order["data"].(map[string]any)
	data["channelCloseConfirmed"] = true
	if err := h.store.SetOrderData(tx, orderID, data); err != nil {
		return nil, err
	}
	return h.store.CloseOrder(tx, orderID, "")
}

// applyRefundResult 对齐原版 applyRefund：校验渠道退款结果归属订单后落库。
func (h *BillingHandler) applyRefundResult(tx *sql.Tx, channel string, result map[string]any) (map[string]any, error) {
	request, e := h.store.Refund(tx, strOfMap(result["refundId"]))
	if e != nil {
		return nil, e
	}
	order, e := h.store.Order(tx, strOfMap(request["order_id"]))
	if e != nil {
		return nil, e
	}
	if strOfMap(order["channel"]) != channel ||
		strOfMap(result["orderId"]) != strOfMap(order["id"]) ||
		strOfMap(result["currency"]) != "CNY" ||
		!numEqual(result["amountFen"], request["amount_fen"]) {
		return nil, apperr.WithStatus(409, "退款结果与订单不一致")
	}
	return h.store.RefundState(tx, strOfMap(request["id"]), strOfMap(result["state"]), result)
}

// ---- 订单 ----

func (h *BillingHandler) ListOrders(c *gin.Context) {
	userID := middleware.UserID(c)
	status := c.Query("status")
	if status != "" && status != "pending" && status != "paid" && status != "other" {
		apperr.Fail(c, apperr.New("订单状态筛选无效"))
		return
	}
	var orders []map[string]any
	var next string
	var counts billing.OrderCounts
	if err := h.Transaction(func(tx *sql.Tx) error {
		var err error
		orders, next, err = h.store.Orders(tx, userID, c.Query("cursor"), status, 30)
		if err != nil {
			return err
		}
		counts, err = h.store.OrderCounts(tx, userID)
		return err
	}); err != nil {
		apperr.Fail(c, err)
		return
	}
	now := time.Now().UTC()
	for _, order := range orders {
		enrichOrderPaymentDeadline(order, now)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"orders": orders, "nextOrderCursor": next, "orderCounts": counts, "serverNow": now.Format(time.RFC3339Nano)})
}

func (h *BillingHandler) CreateOrder(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if c.GetBool("authViaBearer") {
		body["client"] = "mini"
	} else {
		body["client"] = "web"
	}
	if err := h.active(); err != nil {
		apperr.Fail(c, err)
		return
	}
	if _, ok := h.providers[strOfMap(body["channel"])]; !ok {
		apperr.Fail(c, apperr.WithStatus(409, "此支付渠道尚未开通"))
		return
	}
	var order map[string]any
	// 这里必须把事务内的错误抛出来：CreateOrder 会返回「下单请求标识缺失」
	// 「商品尚未上架」「请先开通会员后再购买积分包」等具体原因，
	// 原版 AppError 是一条条透给前端的。之前忽略返回值统一报「下单失败」，
	// 用户完全看不出问题在哪。
	if err := h.Transaction(func(tx *sql.Tx) error {
		o, err := h.store.CreateOrder(tx, user.ID, body)
		if err != nil {
			return err
		}
		if err := h.prepareBonnieRecharge(c.Request.Context(), tx, o, c.GetBool("authViaBearer")); err != nil {
			return err
		}
		order = o
		return nil
	}); err != nil {
		apperr.Fail(c, err)
		return
	}
	if order == nil {
		apperr.Fail(c, apperr.New("下单失败"))
		return
	}
	// Commit the local order and quote before binding so a lost response can be
	// retried using the original Bonnie order ID.
	if strOfMap(order["status"]) == "pending" && time.Now().Before(billing.OrderPaymentDeadline(order)) {
		if err := h.Transaction(func(tx *sql.Tx) error {
			id := strOfMap(order["id"])
			current, err := h.store.OrderLocked(tx, id, user.ID)
			if err != nil {
				return err
			}
			order = current
			recharge, err := h.store.BonnieRecharge(tx, id)
			if err != nil || recharge == nil || recharge.Terms.PaymentExpiresAt != 0 ||
				strOfMap(current["status"]) != "pending" || orderReachedCashier(current) {
				return err
			}
			_, err = h.bindBonnieRecharge(c.Request.Context(), tx, current, *recharge)
			return err
		}); err != nil {
			apperr.Fail(c, err)
			return
		}
	}
	paymentOrderResponse(c, http.StatusCreated, order)
}

func (h *BillingHandler) GetOrder(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var order map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.Order(tx, c.Param("oid"), user.ID)
		if e != nil {
			return e
		}
		order = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	paymentOrderResponse(c, http.StatusOK, order)
}

func (h *BillingHandler) Checkout(c *gin.Context) {
	user := middleware.CurrentUser(c)
	orderID := c.Param("oid")
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if err := h.active(); err != nil {
		apperr.Fail(c, err)
		return
	}
	mode := strOfMap(body["mode"])
	checkoutMode := mode
	openid := ""
	if mode == "jsapi" {
		code := strings.TrimSpace(strOfMap(body["code"]))
		if code != "" {
			var e error
			openid, e = h.wechatMiniOpenID(code)
			if e != nil {
				apperr.Fail(c, e)
				return
			}
			checkoutMode = billing.WechatMiniMode
		}
	}
	key := "order:" + orderID
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		apperr.Fail(c, apperr.WithStatus(409, "订单正在处理中，请稍后查询"))
		return
	}
	defer h.locks.Delete(key)

	var result map[string]any
	var paymentProvider billing.PaymentProvider
	err := h.Transaction(func(tx *sql.Tx) error {
		current, e := h.store.OrderLocked(tx, orderID, user.ID)
		if e != nil {
			return e
		}
		if strOfMap(current["status"]) != "pending" {
			if c.GetBool("authViaBearer") {
				return apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "订单已关闭、支付或过期，请重新下单")
			}
			result = current
			return nil
		}
		if !time.Now().Before(billing.OrderPaymentDeadline(current)) {
			return apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "订单支付窗口已过期，请核对该订单后重新购买")
		}
		if isXpayOrder(current) {
			return apperr.WithStatus(409, "请在微信小程序中完成此虚拟支付订单")
		}
		channel := strOfMap(current["channel"])
		paymentProvider = h.providers[channel]
		if paymentProvider == nil || (checkoutMode == billing.WechatMiniMode && channel != "wechat") {
			return apperr.WithStatus(409, "此支付渠道尚未开通")
		}
		if orderReachedCashier(current) {
			fresh, err := h.queryOrderTx(tx, current)
			if err != nil {
				return err
			}
			if strOfMap(fresh["status"]) != "pending" {
				result = fresh
				return nil
			}
		}
		if err := h.prepareBonnieRecharge(c.Request.Context(), tx, current, c.GetBool("authViaBearer")); err != nil {
			return err
		}
		recharge, err := h.store.BonnieRecharge(tx, orderID)
		if err != nil {
			return err
		}
		if recharge != nil {
			if checkoutMode == billing.WechatMiniMode || recharge.Application != h.points.RechargeApplication() ||
				recharge.Terms.MerchantID != h.rechargeMerchant(channel) {
				return apperr.Conflict("订单支付渠道配置已变更，请重新下单")
			}
			if recharge.Terms.QuoteID == "" {
				// No quote means a pre-v2 snapshot. The legacy package-check
				// protocol is gone, so the order must be replaced.
				return apperr.WithCode(http.StatusConflict, "BONNIE_RECHARGE_LEGACY_RETIRED", "旧版 Bonnie 充值订单已停用，请关闭后重新下单")
			}
			if _, err := h.bindBonnieRecharge(c.Request.Context(), tx, current, *recharge); err != nil {
				return err
			}
		}
		if channel == "wechat" && checkoutMode == "jsapi" {
			if err := tx.QueryRow("SELECT openid FROM billing_wechat_users WHERE user_id=?", user.ID).Scan(&openid); err != nil && err != sql.ErrNoRows {
				return err
			}
		}
		// Commit the attempt and wallet binding before calling the channel. A
		// lost response must still leave the original order available to query.
		return h.store.CheckoutAttempt(tx, orderID)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if result != nil {
		paymentOrderResponse(c, http.StatusOK, result)
		return
	}
	err = h.Transaction(func(tx *sql.Tx) error {
		current, err := h.store.OrderLocked(tx, orderID, user.ID)
		if err != nil {
			return err
		}
		if strOfMap(current["status"]) != "pending" {
			result = current
			return nil
		}
		if !time.Now().Before(billing.OrderPaymentDeadline(current)) {
			return apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "订单支付窗口已过期，请核对该订单后重新购买")
		}
		data, _ := current["data"].(map[string]any)
		if prior, _ := data["checkout"].(map[string]any); checkoutMode == "native" && prior["type"] == "qr" && strOfMap(prior["qr"]) != "" {
			result = current
			return nil
		}
		res, e := paymentProvider.Checkout(current, checkoutMode, c.ClientIP(), openid)
		if e != nil {
			return e
		}
		res["mode"] = mode
		o, e := h.store.Checkout(tx, orderID, res)
		if e != nil {
			return e
		}
		result = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	paymentOrderResponse(c, http.StatusOK, result)
}

// XpayCheckout 小程序虚拟支付下单。
//
// 与普通 Checkout 的区别：普通微信 JSAPI 的商户号只服务实物/服务类目，
// 虚拟商品必须由 MP 虚拟支付模块的二级商户号收款。这里不向微信支付 APIv3
// 下单，只生成 wx.requestVirtualPayment 需要的 signData + 双签名。
func (h *BillingHandler) XpayCheckout(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	if h.xpay == nil || !h.xpay.Ready() {
		apperr.Fail(c, apperr.WithStatus(409, "微信小程序虚拟支付尚未配置，请在服务端填写 OfferID / AppKey 和小程序 AppSecret"))
		return
	}
	if err := h.active(); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	code := strings.TrimSpace(body.Code)
	if code == "" {
		apperr.Fail(c, apperr.New("缺少微信登录 code，请重试"))
		return
	}
	openid, sessionKey, err := h.wechatMiniSession(code)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	orderID := c.Param("oid")
	key := "order:" + orderID
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		apperr.Fail(c, apperr.WithStatus(409, "订单正在处理中，请稍后查询"))
		return
	}
	defer h.locks.Delete(key)

	var result map[string]any
	err = h.Transaction(func(tx *sql.Tx) error {
		current, e := h.store.OrderLocked(tx, orderID, user.ID)
		if e != nil {
			return e
		}
		if strOfMap(current["status"]) != "pending" || !time.Now().Before(billing.OrderPaymentDeadline(current)) {
			return apperr.WithStatus(409, "订单已关闭、支付或过期，请重新下单")
		}
		data, _ := current["data"].(map[string]any)
		if strOfMap(current["channel"]) != "wechat" || (data["checkoutAttempted"] == true && !isXpayOrder(current)) {
			return apperr.WithStatus(409, "此订单无法使用小程序虚拟支付，请重新下单")
		}
		recharge, err := h.store.BonnieRecharge(tx, orderID)
		if err != nil {
			return err
		}
		product, _ := data["product"].(map[string]any)
		// 纯会员套餐不产生 Bonnie 积分，本来就不需要充值快照；
		// 纯积分套餐如果没有快照，说明是旧订单，不能把共享积分账号的
		// 付款记到本地钱包，必须让用户重新下单。
		membershipOnly := strOfMap(product["kind"]) == "membership" && intValMap(data["expectedCredits"]) == 0
		if recharge == nil && !membershipOnly {
			return apperr.WithStatus(409, "充值订单缺少 Bonnie 入账快照，请重新下单")
		}
		if recharge != nil {
			// 与网页 Checkout 一样，先把 v2 报价绑定到 Bonnie 订单，
			// 否则付款后的 credit 调用会被 Bonnie 拒绝。
			if _, err := h.bindBonnieRecharge(c.Request.Context(), tx, current, *recharge); err != nil {
				return err
			}
		}
		expiresAt := billing.OrderPaymentDeadline(current)
		if !time.Now().Before(expiresAt) {
			return apperr.WithCode(http.StatusConflict, "ORDER_NOT_PAYABLE", "订单支付窗口已过期，请重新下单")
		}
		prior, _ := data["checkout"].(map[string]any)
		if priorOpenID := strOfMap(prior["openid"]); priorOpenID != "" && priorOpenID != openid {
			return apperr.WithStatus(409, "请使用创建订单时的微信账号支付")
		}
		productID := strings.TrimSpace(strOfMap(product["xpayProductId"]))
		if productID == "" {
			return apperr.WithStatus(409, "这个套餐还没有配置微信虚拟支付道具 ID，请在运营后台「商品与支付」补上后再试")
		}
		amount := intValMap(current["total_fen"])
		signData := billing.BuildGoodsSignData(h.xpay.OfferID(), productID, orderID, amount, h.xpay.Env(), orderID)
		checkout := map[string]any{
			"type": "xpay", "mode": "short_series_goods",
			"signData":  signData,
			"paySig":    h.xpay.PaySign(signData),
			"signature": h.xpay.UserSign(signData, sessionKey),
			"productId": productID,
			"expiresAt": expiresAt.UTC().Format(time.RFC3339Nano),
			"openid":    openid,
		}
		if err := h.store.CheckoutAttempt(tx, orderID); err != nil {
			return err
		}
		o, e := h.store.Checkout(tx, orderID, checkout)
		if e != nil {
			return e
		}
		result = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	paymentOrderResponse(c, http.StatusOK, result)
}

// XpayVerifyNotify 完成微信公众平台保存消息推送 URL 时的校验。
func (h *BillingHandler) XpayVerifyNotify(c *gin.Context) {
	if !h.xpay.VerifyPush(c.Query("signature"), c.Query("timestamp"), c.Query("nonce")) {
		c.Status(http.StatusUnauthorized)
		return
	}
	c.String(http.StatusOK, "%s", c.Query("echostr"))
}

// XpayNotify 接收 MP「消息推送」里的虚拟支付发货通知。
//
// 微信只在收到 ErrCode=0 后停止重试，所以验签失败、金额不一致都必须回非 0。
func (h *BillingHandler) XpayNotify(c *gin.Context) {
	if h.xpay == nil || !h.xpay.PushReady() {
		contentType, body := billing.XpayAck(false, 1, "push token not configured")
		c.Data(http.StatusServiceUnavailable, contentType, []byte(body))
		return
	}
	if !h.xpay.VerifyPush(c.Query("signature"), c.Query("timestamp"), c.Query("nonce")) {
		contentType, body := billing.XpayAck(false, 1, "signature mismatch")
		c.Data(http.StatusUnauthorized, contentType, []byte(body))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxNotifyBytes)
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		contentType, body := billing.XpayAck(false, 1, "body too large")
		c.Data(http.StatusRequestEntityTooLarge, contentType, []byte(body))
		return
	}
	status, code, message := h.handleVerifiedXpayPush(c, raw)
	contentType, body := billing.XpayAck(bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")), code, message)
	c.Data(status, contentType, []byte(body))
}

// This entry point is also used after the shared mini-program callback has
// authenticated and decrypted a payment notification.
func (h *BillingHandler) handleVerifiedXpayPush(c *gin.Context, raw []byte) (int, int, string) {
	if h.xpay == nil || !h.xpay.PushReady() {
		return http.StatusServiceUnavailable, 1, "push token not configured"
	}
	push, err := h.xpay.ParsePush(raw)
	if err != nil {
		return http.StatusBadRequest, 1, err.Error()
	}
	if push.Event != "xpay_goods_deliver_notify" {
		// 代币支付、退款、投诉等事件暂不入账，但要回成功避免无限重推。
		return http.StatusOK, 0, "success"
	}
	if push.OutTradeNo == "" || !wechatOpenidRe.MatchString(push.OpenID) || push.Env != h.xpay.Env() {
		return http.StatusBadRequest, 1, "invalid order details"
	}
	key := "order:" + push.OutTradeNo
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		return http.StatusConflict, 1, "duplicate delivery in progress"
	}
	defer h.locks.Delete(key)
	if err := h.Transaction(func(tx *sql.Tx) error {
		order, e := h.store.Order(tx, push.OutTradeNo)
		if e != nil {
			return e
		}
		data, _ := order["data"].(map[string]any)
		checkout, _ := data["checkout"].(map[string]any)
		openid := strOfMap(checkout["openid"])
		if !isXpayOrder(order) || push.GoodsInfo.Quantity != 1 ||
			push.GoodsInfo.ProductID == "" || push.GoodsInfo.ProductID != strOfMap(checkout["productId"]) ||
			(openid != "" && openid != push.OpenID) {
			return apperr.WithStatus(409, "虚拟支付推送与订单不一致")
		}
		// 明文推送用于触发查单。按微信服务端确认的订单和金额入账，查单和推送共用幂等记录。
		checkout["openid"] = push.OpenID
		confirmed, e := h.queryOrderTx(tx, order)
		if e == nil && strOfMap(confirmed["provider_tx"]) == "" {
			return apperr.WithStatus(409, "微信尚未确认虚拟支付订单已付款")
		}
		return e
	}); err != nil {
		log.Printf("[billing] 虚拟支付发货通知入账失败 order=%s: %v", push.OutTradeNo, err)
		return http.StatusInternalServerError, 1, "failed"
	}
	return http.StatusOK, 0, "success"
}

// wechatMiniSession 把小程序 wx.login 的临时 code 换成 openid + session_key。
// 虚拟支付的用户态签名（signature）必须用 session_key，不能只留 openid；
// session_key 只在本次请求内使用，不落库。
func (h *BillingHandler) wechatMiniSession(code string) (openid, sessionKey string, err error) {
	appid, secret := billing.WechatMiniCredentials(h.env)
	if appid == "" || secret == "" {
		return "", "", apperr.WithStatus(409, "微信小程序支付未就绪，请联系管理员检查小程序 AppID 和 AppSecret 配置")
	}
	q := url.Values{}
	q.Set("appid", appid)
	q.Set("secret", secret)
	q.Set("js_code", code)
	q.Set("grant_type", "authorization_code")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get("https://api.weixin.qq.com/sns/jscode2session?" + q.Encode())
	if err != nil {
		return "", "", apperr.WithStatus(502, "微信登录授权失败，请稍后重试")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", apperr.WithStatus(502, "微信登录授权失败，请稍后重试")
	}
	var out struct {
		OpenID     string `json:"openid"`
		SessionKey string `json:"session_key"`
		ErrCode    int    `json:"errcode"`
		ErrMsg     string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != http.StatusOK || out.ErrCode != 0 || !wechatOpenidRe.MatchString(out.OpenID) {
		if out.ErrCode == 40013 || out.ErrCode == 40125 {
			return "", "", apperr.WithStatus(502, "微信小程序授权配置未通过，请联系管理员核对小程序 AppID 和 AppSecret")
		}
		if out.ErrMsg != "" {
			return "", "", apperr.WithStatus(502, "微信登录授权失败："+out.ErrMsg)
		}
		return "", "", apperr.WithStatus(502, "微信登录授权失败，请重试")
	}
	if out.SessionKey == "" {
		return "", "", apperr.WithStatus(502, "微信登录未返回 session_key，请重试")
	}
	return out.OpenID, out.SessionKey, nil
}

// wechatMiniOpenID 旧 JSAPI 通道使用，只关心 openid。
func (h *BillingHandler) wechatMiniOpenID(code string) (string, error) {
	openid, _, err := h.wechatMiniSession(code)
	return openid, err
}

func (h *BillingHandler) QueryOrder(c *gin.Context) {
	user := middleware.CurrentUser(c)
	orderID := c.Param("oid")
	key := "order:" + orderID
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		apperr.Fail(c, apperr.WithStatus(409, "订单正在处理中，请稍后查询"))
		return
	}
	defer h.locks.Delete(key)

	var result map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		order, e := h.store.OrderLocked(tx, orderID, user.ID)
		if e != nil {
			return e
		}
		result, e = h.queryOrderTx(tx, order)
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	paymentOrderResponse(c, http.StatusOK, result)
}

func (h *BillingHandler) RequestRefund(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var refund map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		r, e := h.store.RequestRefund(tx, user.ID, c.Param("oid"), body)
		if e != nil {
			return e
		}
		refund = r
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, refund)
}

// CloseOrder 对应 service.mjs POST /billing/orders/:id/close：
// 先向渠道查询一次避免关掉已支付订单，已尝试支付的先调渠道关单，再本地关单。
func (h *BillingHandler) CloseOrder(c *gin.Context) {
	user := middleware.CurrentUser(c)
	orderID := c.Param("oid")
	key := "order:" + orderID
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		apperr.Fail(c, apperr.WithStatus(409, "订单正在处理中，请稍后查询"))
		return
	}
	defer h.locks.Delete(key)

	var result map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		order, e := h.store.OrderLocked(tx, orderID, user.ID)
		if e != nil {
			return e
		}
		data, _ := order["data"].(map[string]any)
		if strOfMap(order["provider_tx"]) != "" || data["channelCloseConfirmed"] == true {
			result = order
			return nil
		}
		// 虚拟支付订单没有可调用的商户关单接口，用户放弃支付时直接本地关单。
		if isXpayOrder(order) || !orderReachedCashier(order) {
			result, e = h.store.CloseOrder(tx, orderID, "")
			return e
		}
		channel := strOfMap(order["channel"])
		p := h.providers[channel]
		if p == nil {
			return apperr.WithStatus(http.StatusBadGateway, "订单的支付渠道暂不可用，请稍后查询原订单")
		}
		payment, e := p.Query(order)
		if e != nil {
			return e
		}
		if payment["state"] == "paid" {
			result, e = h.store.Received(tx, payment)
			return e
		}
		if payment["closed"] == true || p.Close(order) == nil {
			result, e = h.confirmChannelClose(tx, order)
			return e
		}
		// A payment can finish between query and close, or the close response
		// can be lost. Reconcile the same order before allowing a replacement.
		fresh, e := p.Query(order)
		if e != nil {
			return e
		}
		if fresh["state"] == "paid" {
			result, e = h.store.Received(tx, fresh)
			return e
		}
		// An older cashier may have been open longer than the Bonnie window.
		deadline, _ := time.Parse(time.RFC3339Nano, strOfMap(order["expires_at"]))
		if checkout, _ := data["checkout"].(map[string]any); checkout != nil {
			if cashierDeadline, err := time.Parse(time.RFC3339Nano, strOfMap(checkout["expiresAt"])); err == nil && cashierDeadline.After(deadline) {
				deadline = cashierDeadline
			}
		}
		if fresh["closed"] == true || (payment["notFound"] == true && fresh["notFound"] == true &&
			!deadline.IsZero() && !time.Now().Before(deadline)) {
			result, e = h.confirmChannelClose(tx, order)
			return e
		}
		// 渠道没有明确返回“已关闭”时，也允许本地关单：
		// 用户从收银台直接返回、渠道关单接口不幂等/超时都会走到这里。
		// 订单未支付，本地关闭后即使渠道后续回调付款，Received 仍会按支付结果入账。
		data["channelCloseUnconfirmed"] = true
		if err := h.store.SetOrderData(tx, orderID, data); err != nil {
			return err
		}
		result, e = h.store.CloseOrder(tx, orderID, "")
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	paymentOrderResponse(c, http.StatusOK, result)
}

// AlipayReturn redirects to the billing page. The browser-supplied order number
// only selects which authenticated channel query the page will make.
func (h *BillingHandler) AlipayReturn(c *gin.Context) {
	target := h.basePath + "/#/billing"
	orderID := c.Query("orderId")
	if orderID == "" {
		orderID = c.Query("out_trade_no")
	}
	if paymentOrderIDPattern.MatchString(orderID) {
		target += "?paymentOrder=" + url.QueryEscape(orderID)
	}
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusSeeOther, target)
}

var paymentOrderIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

// ---- 微信 jsapi 授权（对应 service.mjs wechat-authorize + wechat-callback） ----

var stateHashRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (h *BillingHandler) wechatJSAPIReady() (appID, secret string, ok bool) {
	appID = h.env("WECHAT_APP_ID")
	secretFile := h.env("WECHAT_APP_SECRET_FILE")
	if secretFile != "" {
		if raw, err := os.ReadFile(secretFile); err == nil {
			secret = strings.TrimSpace(string(raw))
		}
	}
	w, present := h.providers["wechat"]
	if appID == "" || secret == "" || !present {
		return "", "", false
	}
	for _, m := range w.Modes() {
		if m == "jsapi" {
			return appID, secret, true
		}
	}
	return "", "", false
}

// WechatAuthorize 对应 POST /billing/wechat-authorize：签发一次性 state 并返回 OAuth 跳转地址。
func (h *BillingHandler) WechatAuthorize(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.active(); err != nil {
		apperr.Fail(c, err)
		return
	}
	appID, _, ready := h.wechatJSAPIReady()
	if !ready {
		apperr.Fail(c, apperr.WithStatus(409, "微信授权尚未开通"))
		return
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		apperr.Fail(c, apperr.New("微信授权签发失败"))
		return
	}
	state := hex.EncodeToString(buf)
	now := time.Now().UnixMilli()
	err := h.Transaction(func(tx *sql.Tx) error {
		if _, e := tx.Exec("DELETE FROM billing_oauth WHERE expires_at<=? OR user_id=?", now, user.ID); e != nil {
			return e
		}
		_, e := tx.Exec("INSERT INTO billing_oauth VALUES(?,?,?)", hashHex(state), user.ID, now+300000)
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	origin, e := billing.PaymentOrigin(h.env, h.basePath)
	if e != nil {
		apperr.Fail(c, e)
		return
	}
	q := url.Values{}
	q.Set("appid", appID)
	q.Set("redirect_uri", origin+billing.WechatCallbackPath())
	q.Set("response_type", "code")
	q.Set("scope", "snsapi_base")
	q.Set("state", state)
	c.JSON(http.StatusOK, map[string]any{"url": "https://open.weixin.qq.com/connect/oauth2/authorize?" + q.Encode() + "#wechat_redirect"})
}

var wechatOpenidRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{10,128}$`)

// WechatCallback 对应公开 GET /billing/wechat-callback：code 换 openid 并绑定，随后回跳账单页。
func (h *BillingHandler) WechatCallback(c *gin.Context) {
	_, _, ready := h.wechatJSAPIReady()
	if !ready {
		apperr.Fail(c, apperr.WithStatus(409, "微信授权尚未开通"))
		return
	}
	state := c.Query("state")
	code := c.Query("code")
	if !stateHashRe.MatchString(state) || code == "" || len(code) > 256 {
		apperr.Fail(c, apperr.WithStatus(400, "微信授权已失效"))
		return
	}
	key := hashHex(state)
	var userID string
	var expires int64
	err := h.Transaction(func(tx *sql.Tx) error {
		e := tx.QueryRow("SELECT user_id,expires_at FROM billing_oauth WHERE state_hash=? AND expires_at>?", key, time.Now().UnixMilli()).Scan(&userID, &expires)
		if e != nil {
			return apperr.WithStatus(400, "微信授权已失效")
		}
		if _, e := tx.Exec("DELETE FROM billing_oauth WHERE state_hash=?", key); e != nil {
			return e
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	appID, secret, _ := h.wechatJSAPIReady()
	ep := "https://api.weixin.qq.com/sns/oauth2/access_token?" + url.Values{
		"appid": {appID}, "secret": {secret}, "code": {code}, "grant_type": {"authorization_code"},
	}.Encode()
	client := &http.Client{Timeout: 10 * time.Second}
	resp, e := client.Get(ep)
	if e != nil {
		apperr.Fail(c, apperr.WithStatus(502, "微信授权未成功，请重试"))
		return
	}
	defer resp.Body.Close()
	var data struct {
		Openid string `json:"openid"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
	_ = json.Unmarshal(raw, &data)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !wechatOpenidRe.MatchString(data.Openid) {
		apperr.Fail(c, apperr.WithStatus(502, "微信授权未成功，请重试"))
		return
	}
	if e := h.Transaction(func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO billing_wechat_users VALUES(?,?) ON DUPLICATE KEY UPDATE openid=VALUES(openid)", userID, data.Openid); e != nil {
			return e
		}
		return h.store.Personal(tx, userID)
	}); e != nil {
		apperr.Fail(c, e)
		return
	}
	c.Redirect(http.StatusSeeOther, h.basePath+"/#/billing")
}

// ---- 推广 ----

func (h *BillingHandler) PromotionSummary(c *gin.Context) {
	user := middleware.CurrentUser(c)
	page := int(intValMap(c.Query("page")))
	var out map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		out = h.store.PromoSummary(tx, user.ID, page)
		return nil
	})
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) PromotionBind(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.PromoBind(tx, user.ID, strOfMap(body["code"]))
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) PromotionAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	action := c.Param("action")
	var body map[string]any
	_ = c.ShouldBindJSON(&body)
	if body == nil {
		body = map[string]any{}
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		var e error
		switch action {
		case "payout":
			out, e = h.store.PromoPayout(tx, user.ID, body)
		case "claim":
			out, e = h.store.PromoClaim(tx, user.ID, body)
		case "upgrade":
			out, e = h.store.PromoUpgrade(tx, user.ID)
		case "enquiries":
			out, e = h.store.PromoEnquire(tx, user.ID, body)
		default:
			e = apperr.New("推广操作不存在")
		}
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ---- 团队 ----

func (h *BillingHandler) TeamsList(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var teams []map[string]any
	var invoices []map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		teams = h.store.TeamList(tx, user.ID)
		invoices = h.store.TeamInvoiceList(tx, user.ID)
		return nil
	})
	c.JSON(http.StatusOK, map[string]any{"teams": teams, "invoices": invoices})
}

func (h *BillingHandler) TeamsJoin(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.TeamJoin(tx, user.ID, strOfMap(body["token"]))
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) TeamsInvoice(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.TeamInvoice(tx, user.ID, body)
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, out)
}

func (h *BillingHandler) TeamsDetails(c *gin.Context) {
	user := middleware.CurrentUser(c)
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.TeamDetails(tx, user.ID, c.Param("id"))
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) TeamsAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	action := c.Param("action")
	var body map[string]any
	_ = c.ShouldBindJSON(&body)
	if body == nil {
		body = map[string]any{}
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		var e error
		switch action {
		case "invite":
			out, e = h.store.TeamInvite(tx, user.ID, c.Param("id"), body)
		case "member":
			out, e = h.store.TeamUpdate(tx, user.ID, c.Param("id"), body)
		case "rename":
			out, e = h.store.TeamRename(tx, user.ID, c.Param("id"), body)
		case "revoke-invite":
			out, e = h.store.TeamRevokeInvite(tx, user.ID, c.Param("id"), body)
		default:
			e = apperr.New("团队操作不存在")
		}
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ---- 支付回调（公开） ----

// maxNotifyBytes 支付回调报文上限。微信/支付宝的通知体都在几 KB 级别，
// 1MB 足够并且能挡住把回调端点当上传接口用的流量。
const maxNotifyBytes = 1 << 20

// Notify 支付渠道异步通知入口。
//
// 可靠性契约（对应 item 4 的四点要求）：
//  1. 可靠接收：报文先落 billing_webhook_logs（含原始内容与请求头），进程崩溃也不丢；
//  2. 校验：渠道验签失败返回 4xx 且记为 rejected，不入账；
//  3. 响应：微信要求 200 + {"code":"SUCCESS"}，支付宝要求 body 为 success；
//     只有真正入账（或幂等命中）才应答成功，否则回失败让渠道重发；
//  4. 失败重试 + 幂等：落库失败进本地重试队列（StartWebhookRetry），
//     重复投递由 billing_events(channel,event_id) + payload_hash 双重去重。
func (h *BillingHandler) Notify(c *gin.Context) {
	channel := c.Param("channel")
	p, ok := h.providers[channel]
	if !ok {
		// 渠道未开通不是支付渠道能理解的成功，返回 404 让它停止重试。
		c.JSON(http.StatusNotFound, map[string]string{"code": "FAIL", "message": "此支付渠道尚未开通"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxNotifyBytes)
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.ackNotify(c, channel, apperr.WithStatus(http.StatusRequestEntityTooLarge, "支付通知过大"))
		return
	}
	headers := map[string]string{}
	for k, v := range c.Request.Header {
		if len(v) > 0 {
			headers[k] = v[0]
		}
	}
	body := string(raw)
	logID, dup := h.store.RecordWebhook(&billing.WebhookLog{
		Channel:     channel,
		Status:      billing.WebhookReceived,
		Attempts:    0,
		PayloadHash: hashHex(body),
		Raw:         body,
		Headers:     encodeHeaderBrief(headers),
	})

	result, verr := p.Notify(headers, body)
	if verr != nil {
		// 验签/报文不合法：渠道重发同样会失败，记为 rejected，但依然回失败态
		// （微信对非 200 会继续重试，留给我们修配置后重放台账的机会）。
		h.store.FinishWebhook(logID, billing.WebhookRejected, "", verr.Error(), 0, "")
		h.ackNotify(c, channel, verr)
		return
	}
	status, perr := h.applyNotify(channel, result, dup)
	if perr != nil {
		// 验签通过但落库失败（DB 抖动/锁冲突）：入重试队列，先回失败让渠道也重发。
		attempts := 1
		next := stampIn(webhookRetryDelay(attempts))
		h.store.FinishWebhook(logID, billing.WebhookFailed, billing.EncodeWebhookResult(result), perr.Error(), attempts, next)
		h.ackNotify(c, channel, apperr.WithStatus(http.StatusInternalServerError, "支付通知处理失败，请稍后重试"))
		return
	}
	h.store.FinishWebhook(logID, status, billing.EncodeWebhookResult(result), "", 0, "")
	h.ackNotify(c, channel, nil)
}

// applyNotify 把渠道通知落账。返回处理状态（processed/duplicate/ignored）。
func (h *BillingHandler) applyNotify(channel string, result map[string]any, duplicateDelivery bool) (string, error) {
	payment, isPay := result["payment"].(map[string]any)
	refund, isRefund := result["refund"].(map[string]any)
	if !isPay && !isRefund {
		return billing.WebhookIgnored, nil
	}
	lockKey := "notify:" + strOfMap(result["orderId"])
	if isPay {
		lockKey = "notify:" + strOfMap(payment["orderId"])
	} else {
		lockKey = "notify:refund:" + strOfMap(refund["refundId"])
	}
	if _, loaded := h.locks.LoadOrStore(lockKey, true); loaded {
		// 同一订单的回调/查单并发处理，交给对方完成即可，这里报错进重试。
		return "", apperr.WithStatus(http.StatusConflict, "支付通知正在处理中")
	}
	defer h.locks.Delete(lockKey)

	seen := duplicateDelivery
	if isPay && !seen {
		var n int64
		_ = h.db.QueryRow("SELECT COUNT(*) FROM billing_events WHERE channel=? AND event_id=?",
			channel, strOfMap(payment["eventId"])).Scan(&n)
		seen = n > 0
	}
	err := h.Transaction(func(tx *sql.Tx) error {
		if isPay {
			_, e := h.store.Received(tx, payment)
			return e
		}
		return h.store.ApplyRefundResult(tx, strOfMap(refund["refundId"]), strOfMap(refund["state"]), refund)
	})
	if err != nil {
		return "", err
	}
	if seen {
		return billing.WebhookDuplicate, nil
	}
	return billing.WebhookProcessed, nil
}

// ackNotify 按渠道约定的成功/失败应答格式回复。
func (h *BillingHandler) ackNotify(c *gin.Context, channel string, failure error) {
	if failure != nil {
		status := http.StatusBadRequest
		msg := failure.Error()
		if ae, ok := failure.(*apperr.AppError); ok && ae.Status >= 400 && ae.Status < 600 {
			status = ae.Status
		}
		if channel == "alipay" {
			c.String(status, "failure")
			return
		}
		c.JSON(status, map[string]string{"code": "FAIL", "message": msg})
		return
	}
	if channel == "alipay" {
		c.String(http.StatusOK, "success")
		return
	}
	c.JSON(http.StatusOK, map[string]string{"code": "SUCCESS", "message": "成功"})
}

// encodeHeaderBrief 只保留渠道签名相关的请求头，避免把 Cookie 之类的噪声写进台账。
func encodeHeaderBrief(headers map[string]string) string {
	keep := map[string]bool{}
	for _, k := range []string{"Wechatpay-Timestamp", "Wechatpay-Nonce", "Wechatpay-Serial",
		"Wechatpay-Signature", "Content-Type", "User-Agent"} {
		keep[strings.ToLower(k)] = true
	}
	out := map[string]string{}
	for k, v := range headers {
		if keep[strings.ToLower(k)] {
			out[k] = v
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// webhookRetryDelay 与 billing.webhookBackoff 保持同一条退避曲线。
func webhookRetryDelay(attempts int) time.Duration {
	steps := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}
	if attempts <= 0 {
		return steps[0]
	}
	if attempts > len(steps) {
		return steps[len(steps)-1]
	}
	return steps[attempts-1]
}

// stampIn 返回「当前时间 + d」的 ISO8601 UTC 毫秒时间串（与 billing.stamp 同格式）。
func stampIn(d time.Duration) string {
	return time.Now().Add(d).UTC().Format("2006-01-02T15:04:05.000Z")
}

// StartWebhookRetry 启动本地回调重试循环（30 秒扫描一次到期记录）。
func (h *BillingHandler) StartWebhookRetry(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.retryWebhooks()
			}
		}
	}()
}

// retryWebhooks 重放落库失败的回调。重放用的是台账里已验签通过的结果，
// 不重新校验原始签名（签名带时间戳，过期后无法再次通过）。
func (h *BillingHandler) retryWebhooks() {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	for _, item := range h.store.DueWebhooks(now, 20) {
		result, err := billing.DecodeWebhookResult(item.Result)
		if err != nil {
			h.store.FinishWebhook(item.ID, billing.WebhookDead, item.Result, "回调结果无法解析："+err.Error(), billing.WebhookMaxAttempts, "")
			continue
		}
		status, perr := h.applyNotify(item.Channel, result, true)
		attempts := item.Attempts + 1
		if perr == nil {
			h.store.FinishWebhook(item.ID, status, item.Result, "", attempts, "")
			continue
		}
		if attempts >= billing.WebhookMaxAttempts {
			h.store.FinishWebhook(item.ID, billing.WebhookDead, item.Result, perr.Error(), attempts, "")
			continue
		}
		h.store.FinishWebhook(item.ID, billing.WebhookFailed, item.Result, perr.Error(), attempts, stampIn(webhookRetryDelay(attempts)))
	}
}

// ---- 管理后台 ----

// xpayStatus 是运营后台的诊断视图：只说明「哪些配置已就位」，不返回密钥值。
//
// 小程序虚拟支付有两个独立的就绪条件：
//   - 下单：OfferID + 当前环境对应的 AppKey + 小程序 AppID/AppSecret；
//   - 发货推送：消息推送 Token。下单可用但推送未配置时，微信付款成功后
//     不会回调入账，所以后台必须把两者分开显示。
func (h *BillingHandler) xpayStatus() map[string]any {
	out := map[string]any{
		"ready": false, "pushReady": false,
		"offerId": "", "env": 0, "appId": "",
		"appKeyConfigured": false, "sandboxKeyConfigured": false,
		"appSecretConfigured": false, "pushTokenConfigured": false,
		"pushUrl": "", "originError": "",
	}
	if h.xpay == nil {
		return out
	}
	out["ready"] = h.xpay.Ready()
	out["pushReady"] = h.xpay.PushReady()
	out["pushTokenConfigured"] = h.xpay.PushReady()
	out["offerId"] = h.xpay.OfferID()
	out["env"] = h.xpay.Env()
	out["appId"] = h.xpay.AppID()
	out["appKeyConfigured"] = h.xpay.AppKeyConfigured()
	out["sandboxKeyConfigured"] = h.xpay.SandboxKeyConfigured()
	out["appSecretConfigured"] = h.xpay.AppSecretConfigured()
	if origin, err := billing.PaymentOrigin(h.env, h.basePath); err == nil {
		out["pushUrl"] = origin + billing.NotifyPrefix + billing.XpayNotifyRoute
	} else {
		out["originError"] = err.Error()
	}
	return out
}

func (h *BillingHandler) AdminOverview(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var overview map[string]any
	var products []map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		overview = h.store.AdminOverview(tx)
		products = h.store.Products(tx, true)
		return nil
	})
	// 支付渠道就绪报告：原版 billing-ui.js 的 readinessCards() 直接吃 data.readiness，
	// 之前这里没吐这个字段，管理后台「商品与订单」就只剩一个空标题。
	readiness := billing.PaymentReadiness(h.env)
	channels := []map[string]any{}
	for _, p := range h.providers {
		channels = append(channels, map[string]any{
			"id": p.Channel(), "modes": p.Modes(), "sandbox": p.Sandbox(),
		})
	}
	state := h.pricing.Load()
	c.JSON(http.StatusOK, map[string]any{
		"orders": overview["orders"], "refunds": overview["refunds"], "holds": overview["holds"], "audit": overview["audit"],
		"products": products, "pricing": h.generationPricing(state, h.cfg()), "pricingRevision": state.revision, "enabled": h.enabled,
		"readiness": readiness, "channels": channels,
		"xpayReady": h.xpay != nil && h.xpay.Ready(), "xpayPushReady": h.xpay != nil && h.xpay.PushReady(),
		"xpay": h.xpayStatus(),
	})
}

// AdminQueryOrder 对应原版 POST /billing/admin/orders/:id：管理员向支付渠道查单并留审计。
func (h *BillingHandler) AdminQueryOrder(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	orderID := c.Param("oid")
	key := "order:" + orderID
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		apperr.Fail(c, apperr.WithStatus(409, "订单正在处理中，请稍后查询"))
		return
	}
	defer h.locks.Delete(key)

	var result map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		order, e := h.store.OrderLocked(tx, orderID)
		if e != nil {
			return e
		}
		result, e = h.queryOrderTx(tx, order)
		if e != nil {
			return e
		}
		h.store.Audit(tx, user.ID, "query_order", orderID, "")
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// AdminInvoicesList 对应原版 GET /billing/admin/invoices：全部团队发票申请。
func (h *BillingHandler) AdminInvoicesList(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var out []map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		out = h.store.TeamInvoiceList(tx, "")
		return nil
	})
	if out == nil {
		out = []map[string]any{}
	}
	c.JSON(http.StatusOK, out)
}

// AdminReferenceCatalog 对应原版 POST /billing/admin/reference-catalog：
// 导入原站套餐初始配置（不覆盖已有商品），并启用运营规则。
func (h *BillingHandler) AdminReferenceCatalog(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var created int
	var policy map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		for _, product := range billing.ReferenceCatalog() {
			id, _ := product["id"].(string)
			if h.store.FindProduct(tx, id) != nil {
				continue
			}
			if _, e := h.store.SaveProduct(tx, user.ID, product); e != nil {
				return e
			}
			created++
		}
		policy = h.store.Policy(tx)
		if policy["enabled"] != true {
			next := map[string]any{"enabled": true, "enabledAt": time.Now().UTC().Format("2006-01-02T15:04:05.000Z")}
			for k, v := range policy {
				if _, exists := next[k]; !exists {
					next[k] = v
				}
			}
			for k, v := range billing.ReferencePolicy() {
				if _, exists := next[k]; !exists {
					next[k] = v
				}
			}
			p, e := h.store.SetPolicy(tx, user.ID, next)
			if e != nil {
				return e
			}
			policy = p
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"created": created, "policy": policy})
}

// creditPolicyView 对齐原版 credit-policy 的 view()：缺省值回填。
func (h *BillingHandler) creditPolicyView(tx *sql.Tx) map[string]any {
	p := h.store.Policy(tx)
	rev := h.store.PolicyRevision(tx)
	defInt := func(key string, def int64) int64 {
		if v, exists := p[key]; exists {
			return intValMap(v)
		}
		return def
	}
	return map[string]any{
		"revision": rev,
		// creditUnitFen：按量购买时每积分的单价（分）。0 表示未启用按量购买。
		"creditUnitFen": defInt("creditUnitFen", 0),
		// customMinCredits / customMaxCredits：单次购买积分下限/上限。
		"customMinCredits": defInt("customMinCredits", 100),
		"customMaxCredits": defInt("customMaxCredits", 100000),
		// customCreditValidityDays：按量购买积分有效期（天）。
		"customCreditValidityDays": defInt("customCreditValidityDays", 365),
	}
}

// AdminCreditPolicy 对应原版 GET/POST /billing/admin/credit-policy。
func (h *BillingHandler) AdminCreditPolicy(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	if c.Request.Method == http.MethodGet {
		var out map[string]any
		h.Transaction(func(tx *sql.Tx) error {
			out = h.creditPolicyView(tx)
			return nil
		})
		c.JSON(http.StatusOK, out)
		return
	}
	var input map[string]any
	if err := c.ShouldBindJSON(&input); err != nil {
		apperr.Fail(c, apperr.New("请求体无效"))
		return
	}
	allowed := map[string]bool{"revision": true,
		"creditUnitFen": true, "customMinCredits": true, "customMaxCredits": true,
		"customCreditValidityDays": true,
		// 兼容尚未刷新的后台页面：接收旧注册赠分字段，但不应用。
		"registrationEnabled": true, "registrationCredits": true, "registrationDays": true,
	}
	for k := range input {
		if !allowed[k] {
			apperr.Fail(c, apperr.New("积分赠送配置字段无效"))
			return
		}
	}
	if _, hasRev := input["revision"]; !hasRev {
		apperr.Fail(c, apperr.New("积分赠送配置字段无效"))
		return
	}
	// 未提交的按量购买配置沿用现值。
	currentView := map[string]any{}
	h.Transaction(func(tx *sql.Tx) error {
		currentView = h.creditPolicyView(tx)
		return nil
	})
	rangeCheck := func(key string, min, max int64) (int64, bool) {
		if _, present := input[key]; !present {
			return intValMap(currentView[key]), true
		}
		v := intValMap(input[key])
		if v < min || v > max {
			return 0, false
		}
		return v, true
	}
	creditUnitFen, unitOK := rangeCheck("creditUnitFen", 0, 100000)
	customMinCredits, minOK := rangeCheck("customMinCredits", 1, 1000000)
	customMaxCredits, maxOK := rangeCheck("customMaxCredits", 1, 10000000)
	customCreditValidityDays, validityOK := rangeCheck("customCreditValidityDays", 1, 3650)
	if !unitOK || !minOK || !maxOK || !validityOK {
		apperr.Fail(c, apperr.New("积分赠送配置字段无效"))
		return
	}
	if customMinCredits > customMaxCredits {
		apperr.Fail(c, apperr.New("单次最少购买积分不能大于单次最多购买积分"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		view := h.creditPolicyView(tx)
		if intValMap(input["revision"]) != intValMap(view["revision"]) {
			return apperr.WithStatus(409, "运营规则已更新，请刷新后重试")
		}
		existing := h.store.Policy(tx)
		next := map[string]any{}
		for k, v := range billing.ReferencePolicy() {
			next[k] = v
		}
		next["enabled"] = false
		next["enabledAt"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		for k, v := range existing {
			next[k] = v
		}
		// 会员每日积分已下线：清掉历史策略里的旧字段。
		delete(next, "dailyMemberCredits")
		next["creditUnitFen"] = creditUnitFen
		next["customMinCredits"] = customMinCredits
		next["customMaxCredits"] = customMaxCredits
		next["customCreditValidityDays"] = customCreditValidityDays
		if _, err := h.store.SetPolicy(tx, user.ID, next); err != nil {
			return err
		}
		out = h.creditPolicyView(tx)
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) AdminPricing(c *gin.Context) {
	if err := h.admin(middleware.CurrentUser(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	cfg := h.cfg()
	state := h.pricing.Load()
	models := map[string][]string{
		"text":   configuredModelIDs(cfg, "text"),
		"image":  configuredModelIDs(cfg, "image"),
		"speech": configuredModelIDs(cfg, "speech"),
		"video":  configuredModelIDs(cfg, "video"),
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"pricing": h.generationPricing(state, cfg), "pricingRevision": state.revision,
		"features": billing.PricingFeatures(), "models": models,
		"featureModels": pricingFeatureModels(cfg),
	})
}

func pricingFeatureModels(cfg *provider.Config) map[string][]string {
	return map[string][]string{
		"canvas-prompt-reverse":             {provider.CanvasPromptReverseModel},
		provider.DirectorImageJob:           {directorImageModel},
		provider.CanvasPromptOptimizeJob:    {deepseekOptimizationModel(cfg)},
		provider.CanvasSubtitleTranslateJob: {deepseekOptimizationModel(cfg)},
		"image-upscale":                     {provider.RealESRGANModel},
	}
}

// AdminPricingSave 对应原版 POST /billing/admin/pricing：带修订号冲突检查的计价规则保存。
func (h *BillingHandler) AdminPricingSave(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var input map[string]any
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	if err := c.ShouldBindJSON(&input); err != nil {
		apperr.Fail(c, apperr.New("请求体无效"))
		return
	}
	rev, isNum := input["revision"].(float64)
	state := h.pricing.Load()
	if !isNum || float64(int(rev)) != rev || int(rev) != state.revision {
		apperr.Fail(c, apperr.WithStatus(409, "计价规则已更新，请刷新后再保存"))
		return
	}
	rules, ok := input["rules"].([]any)
	if !ok {
		apperr.Fail(c, apperr.New("请选择有效的积分计价规则"))
		return
	}
	if requested, exists := input["workspace"]; exists {
		workspace, ok := requested.(string)
		if !ok || !slices.Contains([]string{"story", "whole", "episodic", "canvas"}, workspace) {
			apperr.Fail(c, apperr.New("计价工作区无效"))
			return
		}
		for _, raw := range rules {
			rule, _ := raw.(map[string]any)
			if strOfMap(rule["workspace"]) != workspace {
				apperr.Fail(c, apperr.New("只能修改当前创作模式的价目"))
				return
			}
		}
		current := billing.RulesOf(h.generationPricing(state, h.cfg()))
		otherRules := make([]any, 0, len(current))
		for _, raw := range current {
			rule, _ := raw.(map[string]any)
			if strOfMap(rule["workspace"]) != workspace {
				otherRules = append(otherRules, raw)
			}
		}
		rules = append(otherRules, rules...)
	}
	next, err := billing.NormalizeScopedPricing(map[string]any{"rules": rules})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := h.savePricing(c, user.ID, "update_pricing", state, next); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"pricing": next, "pricingRevision": state.revision + 1})
}

// AdminPricingHistory 对应原版 GET /billing/admin/pricing/history：最近 20 次计价修改。
func (h *BillingHandler) AdminPricingHistory(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	rows, err := h.db.Query("SELECT id,actor,data,created_at FROM billing_pricing_history ORDER BY id DESC LIMIT 20")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var actor, data, createdAt string
		if e := rows.Scan(&id, &actor, &data, &createdAt); e != nil {
			continue
		}
		var parsed map[string]any
		if json.Unmarshal([]byte(data), &parsed) != nil {
			continue
		}
		scoped, err := billing.NormalizePricing(parsed)
		if err == nil {
			out = append(out, map[string]any{"id": id, "actor": actor, "data": scoped, "created_at": createdAt})
		}
	}
	c.JSON(http.StatusOK, out)
}

// AdminReferencePricing 对应原版 POST /billing/admin/reference-pricing。
//
// 原版的行为是「已有规则就整体拒绝」。实践里这会把站点卡死：老库只有最初那几个
// 模型的规则，.env 换过视频模型之后，报价 409「模型尚未配置积分计价」、
// /config 的 videoCatalog 空着、前端连单价都显示不出来，而「导入参考价目」
// 又因为「已有规则」不给导 —— 只能一条条手填，等于没救。
//
// 现在改成合并语义：只补当前缺失的规则，已有规则（管理员可能手工调过价）一条不动。
func (h *BillingHandler) AdminReferencePricing(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	cfg := h.cfg()
	ref, err := billing.NormalizePricing(billing.ReferencePricing(cfg.TextModel, cfg.ImageModel, cfg.SpeechModel))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	workspace := c.Query("workspace")
	if workspace != "" {
		if workspace != "story" && workspace != "canvas" {
			apperr.Fail(c, apperr.New("请选择一键默认价或画布价目"))
			return
		}
		ref["rules"] = slices.DeleteFunc(slices.Clone(billing.RulesOf(ref)), func(raw any) bool {
			rule, _ := raw.(map[string]any)
			return strOfMap(rule["workspace"]) != workspace
		})
	}
	state := h.pricing.Load()
	current := state.data
	if current == nil && workspace != "" {
		// A first scoped import must retain the already-effective reference
		// rates for the other workbench before replacing the implicit snapshot.
		other := slices.DeleteFunc(slices.Clone(billing.RulesOf(h.generationPricing(state, cfg))), func(raw any) bool {
			rule, _ := raw.(map[string]any)
			return strOfMap(rule["workspace"]) == workspace
		})
		current = map[string]any{"rules": other}
	}
	merged, added := billing.MergeMissingRules(current, ref)
	if added == 0 {
		c.JSON(http.StatusOK, map[string]any{
			"pricing":         h.generationPricing(state, cfg),
			"pricingRevision": state.revision,
			"added":           0,
			"message":         "参考价目中没有可补充的规则",
		})
		return
	}
	// 合并后重新规范化：既能算出新 version，也能再兜一次字段合法性。
	next, err := billing.NormalizeScopedPricing(merged)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := h.savePricing(c, user.ID, "reference_pricing", state, next); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{
		"pricing": next, "pricingRevision": state.revision + 1, "added": added,
		"message": fmt.Sprintf("已补充 %d 条缺失的计价规则，原有价格未改动", added),
	})
}

func (h *BillingHandler) savePricing(c *gin.Context, actor, action string, state *pricingSettings, next map[string]any) error {
	const key = "pricing"
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		return apperr.WithStatus(409, "计价规则正在保存，请稍后重试")
	}
	defer h.locks.Delete(key)
	if state != h.pricing.Load() {
		return apperr.WithStatus(409, "计价规则已更新，请刷新后再保存")
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	revision := state.revision + 1
	err = h.Transaction(func(tx *sql.Tx) error {
		res, err := tx.Exec("UPDATE billing_pricing_settings SET data=?,revision=? WHERE slot=1 AND revision=?", string(data), revision, state.revision)
		if err != nil {
			return err
		}
		changed, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 0 {
			if state.revision != 0 {
				return sql.ErrNoRows
			}
			if _, err := tx.Exec("INSERT INTO billing_pricing_settings VALUES(1,?,?)", string(data), revision); err != nil {
				return err
			}
		}
		now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		if _, err := tx.Exec("INSERT INTO billing_pricing_history(actor,data,created_at) VALUES(?,?,?)", actor, string(data), now); err != nil {
			return err
		}
		h.store.Audit(tx, actor, action, strOfMap(next["version"]), "")
		return nil
	})
	var mysqlErr *mysql.MySQLError
	if errors.Is(err, sql.ErrNoRows) || (errors.As(err, &mysqlErr) && mysqlErr.Number == 1062) {
		if err := h.loadPricing(); err != nil {
			return err
		}
		invalidatePrefix(c, "config:")
		return apperr.WithStatus(409, "计价规则已更新，请刷新后再保存")
	}
	if err != nil {
		return err
	}
	h.pricing.Store(&pricingSettings{data: next, revision: revision})
	invalidatePrefix(c, "config:")
	return nil
}

func (h *BillingHandler) AdminSaveProduct(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.SaveProduct(tx, user.ID, body)
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	invalidatePrefix(c, "config:")
	c.JSON(http.StatusOK, out)
}

// AdminBenefits GET /billing/admin/benefits
//
// 管理后台「支付配置」的数据源：按套餐档位分组的权益条目 + 内置模板。
// 分组的意义：基础套餐的「月付」和「年付」是两个商品，但运营只该配一次权益，
// 所以这里按 <kind>:<档位> 聚合，保存时再写回组内所有商品。
func (h *BillingHandler) AdminBenefits(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var groups []map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		groups = billing.BenefitGroups(h.store.Products(tx, true))
		return nil
	})
	c.JSON(http.StatusOK, map[string]any{
		"groups":    groups,
		"templates": billing.BenefitDefaults(),
		"limits":    map[string]any{"maxItems": 20, "maxLength": 60},
	})
}

// AdminSaveBenefits POST /billing/admin/benefits
//
// body: {"groups":[{"key":"membership:1","items":["...","..."],
//
//	"pricing":[{"id":"reference_monthly_1","amountFen":6900,"compareAmountFen":8900,"credits":7200}]}]}
//
// 允许一次提交多组（前端「全部保存」），任一组校验失败整批回滚。
//
// pricing 是逐商品的金额/积分调整（月付、年付金额本就不同，只能按商品改）。
// 这里同样只走 SaveProduct：价格校验、乐观锁与审计一条都不少，
// 但不能走 ProductInput 的整表校验 —— 分组接口只收到这几个字段。
// 编辑现有商品不会新增版本，只有新建商品才分配版本。
func (h *BillingHandler) AdminSaveBenefits(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body struct {
		Groups []struct {
			Key          string         `json:"key"`
			Items        []string       `json:"items"`
			Entitlements map[string]any `json:"entitlements"`
			Pricing      []struct {
				ID               string `json:"id"`
				AmountFen        int    `json:"amountFen"`
				CompareAmountFen int    `json:"compareAmountFen"`
				Credits          int    `json:"credits"`
				ShowOnWeb        *bool  `json:"showOnWeb"`
				ShowOnMini       *bool  `json:"showOnMini"`
			} `json:"pricing"`
		} `json:"groups"`
		Free map[string]any `json:"free"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || (len(body.Groups) == 0 && body.Free == nil) {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	updated := []string{}
	err := h.Transaction(func(tx *sql.Tx) error {
		products := h.store.Products(tx, true)
		for _, g := range body.Groups {
			key := strings.TrimSpace(g.Key)
			if key == "" {
				return apperr.New("套餐标识无效")
			}
			ids := billing.ProductIDsOfGroup(products, key)
			if len(ids) == 0 {
				return apperr.New("套餐不存在或已下架：" + key)
			}
			// items 缺失（null / 空数组）表示「这一组只改价格」，不该把权益文案清空
			if g.Items != nil {
				items, e := billing.NormalizeBenefitItems(g.Items)
				if e != nil {
					return e
				}
				text := billing.BenefitTextOf(items)
				for _, id := range ids {
					if _, e := h.store.SetProductBenefits(tx, user.ID, id, text); e != nil {
						return e
					}
				}
			}
			inGroup := map[string]bool{}
			for _, id := range ids {
				inGroup[id] = true
			}
			for _, p := range g.Pricing {
				id := strings.TrimSpace(p.ID)
				if !inGroup[id] {
					return apperr.New("商品不属于该套餐：" + id)
				}
				if p.AmountFen < 1 || p.AmountFen > 100000000 {
					return apperr.New("金额必须在 0.01 ~ 1000000 元之间：" + id)
				}
				if p.CompareAmountFen < 0 || (p.CompareAmountFen > 0 && p.CompareAmountFen < p.AmountFen) {
					return apperr.New("参考价格不能低于实际价格：" + id)
				}
				if p.Credits < 0 || p.Credits > 10000000 {
					return apperr.New("积分数量必须在 0 ~ 10000000 之间：" + id)
				}
				// 积分包没积分 = 花了钱什么也拿不到，直接拦
				if strings.HasPrefix(key, "credits") && p.Credits < 1 {
					return apperr.New("积分包必须包含积分：" + id)
				}
				if _, e := h.store.SetProductPricing(tx, user.ID, id, p.AmountFen, p.CompareAmountFen, p.Credits, p.ShowOnWeb, p.ShowOnMini); e != nil {
					return e
				}
			}
			if g.Entitlements != nil {
				if err := h.setPlanEntitlements(tx, user.ID, ids, g.Entitlements); err != nil {
					return err
				}
			}
			updated = append(updated, key)
		}
		if body.Free != nil {
			if err := h.setFreeEntitlements(tx, user.ID, body.Free); err != nil {
				return err
			}
			updated = append(updated, "free")
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	invalidatePrefix(c, "config:")
	c.JSON(http.StatusOK, map[string]any{"updated": updated})
}

// AdminDeleteProduct POST /billing/admin/products/delete
//
// body: {"id":"product-id"}
//
// 删除单个商品（含历史版本）。已有订单保留下单快照；有未支付订单时拒绝，
// 避免用户正在付款的商品突然消失。
func (h *BillingHandler) AdminDeleteProduct(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		apperr.Fail(c, apperr.New("商品编号无效"))
		return
	}
	err := h.Transaction(func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM billing_products WHERE id=?`, id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return apperr.NotFound("商品不存在或已删除")
		}
		var pending int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM billing_orders WHERE status='pending' AND JSON_UNQUOTE(JSON_EXTRACT(data,'$.productId'))=?`,
			id,
		).Scan(&pending); err != nil {
			return err
		}
		if pending > 0 {
			return apperr.WithStatus(409, fmt.Sprintf("该商品还有 %d 笔待支付订单，不能删除；请先关闭订单", pending))
		}
		return h.store.DeleteProducts(tx, user.ID, []string{id})
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	invalidatePrefix(c, "config:")
	c.JSON(http.StatusOK, map[string]any{"deleted": []string{id}})
}

// AdminDeletePlan POST /billing/admin/benefits/delete
//
// body: {"key":"membership:4"}
//
// 删除一个套餐分组下的全部商品（月付/年付一起删）。
// 已有订单保留价格快照；但生效中的会员会失去权益，所以有活跃会员或待支付订单时拒绝。
func (h *BillingHandler) AdminDeletePlan(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	key := strings.TrimSpace(body.Key)
	if key == "" {
		apperr.Fail(c, apperr.New("套餐标识无效"))
		return
	}
	parts := strings.SplitN(key, ":", 2)
	kind := parts[0]
	tier := 0
	if len(parts) == 2 {
		_, _ = fmt.Sscanf(parts[1], "%d", &tier)
	}
	var deleted []string
	err := h.Transaction(func(tx *sql.Tx) error {
		ids := billing.ProductIDsOfGroup(h.store.Products(tx, true), key)
		if len(ids) == 0 {
			return apperr.NotFound("套餐不存在或已删除")
		}
		// 会员/团队按 tier，合伙人按 partnerTier；积分包没有生效会员。
		tierField := "tier"
		if kind == "partner" {
			tierField = "partnerTier"
		}
		if kind == "membership" || kind == "team" || kind == "partner" {
			now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
			var active, pending int
			if err := tx.QueryRow(
				`SELECT COUNT(*) FROM billing_memberships m JOIN billing_orders o ON o.id=m.order_id
				 WHERE m.ends_at>? AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(o.data,'$.product.kind')),'membership')=?
				   AND COALESCE(JSON_EXTRACT(o.data,'$.product.`+tierField+`'),1)=?`,
				now, kind, tier,
			).Scan(&active); err != nil {
				return err
			}
			if err := tx.QueryRow(
				`SELECT COUNT(*) FROM billing_orders
				 WHERE status='pending' AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data,'$.product.kind')),'membership')=?
				   AND COALESCE(JSON_EXTRACT(data,'$.product.`+tierField+`'),1)=?`,
				kind, tier,
			).Scan(&pending); err != nil {
				return err
			}
			if active > 0 {
				return apperr.WithStatus(409, fmt.Sprintf("该套餐还有 %d 位生效中会员，不能删除；请先下架商品，等会员到期后再删", active))
			}
			if pending > 0 {
				return apperr.WithStatus(409, fmt.Sprintf("该套餐还有 %d 笔待支付订单，不能删除；请先让订单结束或关闭", pending))
			}
		}
		if err := h.store.DeleteProducts(tx, user.ID, ids); err != nil {
			return err
		}
		deleted = ids
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	invalidatePrefix(c, "config:")
	c.JSON(http.StatusOK, map[string]any{"deleted": deleted})
}

// ============================================================
// 套餐的「生效权限」（entitlements）
// ------------------------------------------------------------
// 和「权益说明」不同：benefits 只是前台文案，这里的东西会被运行时真正读取 ——
//   · models：文本/图片/配音按套餐切换模型，视频按套餐给白名单
//   · features：画布模式、视频清晰度上限
//   · limits：项目数 / 存储 / 每日 AI 次数
// 免费用户（没有生效会员）走 policy.freeEntitlements 这一档。
// ============================================================

// EntitlementsOf 解析用户当前生效的权限。管理员不受限（方便自测全部模型）。
func (h *BillingHandler) EntitlementsOf(user *model.User) billing.Entitlements {
	ent := billing.DefaultEntitlements()
	ent.Source = "free"
	if h == nil || h.store == nil || user == nil {
		return ent
	}
	if h.isAdmin(user) {
		ent.Source = "admin"
		return ent
	}
	h.Transaction(func(tx *sql.Tx) error {
		ent = billing.ResolveEntitlements(
			h.store.Products(tx, true), h.store.Policy(tx), h.store.MembershipState(tx, user.ID))
		return nil
	})
	if ent.Source == "" {
		ent.Source = "free"
	}
	return ent
}

// ApplyJobModels 入队前把默认模型写进 input，并校验视频模型授权。
//
// 写进 input 而不是只放在内存里，是因为 worker 可能在几秒后才执行，
// 期间运营改了套餐权限也不该影响这条已确认过报价的任务 ——
// 报价算的是哪个模型，执行就必须是哪个模型。
func (h *BillingHandler) ApplyJobModels(user *model.User, project map[string]any, kind string, input map[string]any) error {
	delete(input, "models")
	if h == nil || h.store == nil || user == nil {
		return nil
	}
	canvasResult := provider.IsCanvasResultJob(kind)
	isAdmin := h.isAdmin(user)
	projectTextModel := projectModelForTextJob(strOfMap(project["creationMode"]), strOfMap(project["textModel"]), kind)
	projectImageModel := projectImageModelForJob(kind, input, strOfMap(project["imageModel"]))
	chosenModel := strings.TrimSpace(strOf(input["model"]))
	requestedModels, _ := input["requestedModels"].(map[string]any)
	base := h.cfg()
	workspace := billing.PricingWorkspace(strOfMap(project["creationMode"]), kind)
	if isAdmin && !canvasResult && projectTextModel == "" && projectImageModel == "" && kind != "canvas-node" && chosenModel == "" && len(requestedModels) == 0 && !hasWorkspaceModelPolicy(base, workspace) && !base.HasModelPlatformRouting() {
		return nil
	}
	ent := billing.DefaultEntitlements()
	var pricing map[string]any
	if !isAdmin {
		ent = h.EntitlementsOf(user)
		if h.enabled && base.Mode == "live" {
			pricing = h.generationPricing(h.pricing.Load(), base)
		}
	}
	if (kind == "canvas-node" || kind == provider.CanvasStructureJob) && !ent.Features.Canvas {
		return apperr.Forbidden("当前套餐未开放画布生成")
	}
	cfg := generationConfig(base, ent, pricing, workspace)
	if err := applyChosenImageModel(base, ent, kind, input, cfg); err != nil {
		return err
	}
	// No explicit model on the job: use the project's saved image model, exactly
	// as the storyboard UI shows it. This covers shot-image regeneration and the
	// web client, which used to fall back to the global default (Doubao).
	if projectImageModel != "" {
		if err := applyChosenImageModel(base, ent, kind, map[string]any{"model": projectImageModel}, cfg); err != nil {
			return err
		}
	}
	// Batch targets can each carry the project's image model. Validate every
	// target here; the worker then applies that model per generated image.
	// Probe a copy so the job-level default (project image model) survives for
	// targets that do not carry their own model.
	if kind == "batch" {
		if targets, ok := input["targets"].([]any); ok {
			for _, raw := range targets {
				target, _ := raw.(map[string]any)
				tk := strOf(target["kind"])
				if tk == "image" || tk == "shot-image" {
					probe := *cfg
					if err := applyChosenImageModel(base, ent, tk, target, &probe); err != nil {
						return err
					}
				}
			}
		}
	}
	if projectTextModel != "" {
		if err := checkProjectTextModel(base, ent, pricing, projectTextModel); err != nil {
			return err
		}
		cfg.TextModel = projectTextModel
	}
	if canvasResult {
		if kind == provider.CanvasStructureJob {
			if err := applyCanvasAgentModel(cfg, input); err != nil {
				return err
			}
		}
		if kind == provider.DirectorImageJob {
			cfg.TextModel = directorImageModel
		}
		if provider.UsesPromptOptimizationModel(kind) {
			if err := usePromptOptimizationModel(base, cfg); err != nil {
				return err
			}
		}
		if err := checkWorkspaceJobModels(cfg, workspace, project, kind, input); err != nil {
			return err
		}
		input["models"] = map[string]any{"text": cfg.TextModel, "textMaxTokens": cfg.TextMaxTokens}
		return nil
	}
	models := map[string]any{"text": cfg.TextModel, "image": cfg.ImageModel, "speech": cfg.SpeechModel, "speechGatewayModel": cfg.SpeechGatewayModel}
	if len(cfg.TextModels) > 0 {
		models["textModels"] = cfg.TextModels
	}
	if len(cfg.ImageModels) > 0 {
		models["imageModels"] = cfg.ImageModels
	}
	if kind == "video" || kind == "batch" || kind == "canvas-node" {
		models["video"] = cfg.VideoModel
		models["videoResolution"] = cfg.VideoResolution
		if len(cfg.VideoDefaultResolutions) > 0 {
			resolutions := make(map[string]any, len(cfg.VideoDefaultResolutions))
			for model, res := range cfg.VideoDefaultResolutions {
				resolutions[model] = res
			}
			models["videoDefaultResolutions"] = resolutions
		}
	}
	// 调用方显式选择的模型（MCP / 短剧 runs）：校验后覆盖套餐默认模型。
	if requested := requestedModels; len(requested) > 0 {
		if m := strings.TrimSpace(strOfMap(requested["text"])); m != "" {
			allowed := cfg.TextModels
			if len(allowed) == 0 {
				allowed = base.TextModels
			}
			if len(allowed) > 0 && !slices.Contains(allowed, m) {
				return apperr.WithStatus(http.StatusForbidden, "文本模型「"+m+"」尚未开通，请重新选择")
			}
			cfg.TextModel = m
			models["text"] = m
		}
		if m := strings.TrimSpace(strOfMap(requested["video"])); m != "" {
			allowed := ent.Models.Video
			if len(allowed) == 0 {
				allowed = cfg.VideoModels
			}
			if len(allowed) == 0 {
				allowed = base.VideoModels
			}
			if len(allowed) == 0 {
				allowed = []string{base.VideoModel}
			}
			if !slices.Contains(allowed, m) {
				return apperr.WithStatus(http.StatusForbidden, "视频模型「"+m+"」尚未开通，请重新选择")
			}
			cfg.VideoModel = m
			models["video"] = m
		}
		if m := strings.TrimSpace(strOfMap(requested["speech"])); m != "" {
			allowed := ent.Models.Speech
			if len(allowed) == 0 {
				allowed = base.SpeechModels
			}
			if len(allowed) > 0 && !slices.Contains(allowed, m) {
				return apperr.WithStatus(http.StatusForbidden, "配音模型「"+m+"」尚未开通，请重新选择")
			}
			cfg.SelectSpeechModel(m)
			models["speech"] = cfg.SpeechModel
			models["speechGatewayModel"] = cfg.SpeechGatewayModel
		}
		delete(input, "requestedModels")
	}
	if kind == "canvas-node" {
		selectCanvasImageModels(input, cfg)
	}
	if err := checkWorkspaceJobModels(cfg, workspace, project, kind, input); err != nil {
		return err
	}
	if err := billing.CheckJobModels(ent, cfg, project, kind, input); err != nil {
		return err
	}
	if !isAdmin {
		applyJobParallelism(ent, kind, input)
	}
	input["models"] = models
	// 排查用：这条任务实际按哪个套餐跑的（不参与任何判断）
	input["entitlementSource"] = ent.Source
	return nil
}

// applyJobParallelism 把套餐里的并发额度落到任务 input。worker 的
// parallelismFor / canvasParallelism 优先读 input["parallelism"]，因此不需要改执行器。
//
// 0 = 沿用全局（环境变量 / 不限）；客户端显式传了更小的值就尊重它，
// 但绝不允许超过套餐额度，否则前端一改参数就绕过限制。
func applyJobParallelism(ent billing.Entitlements, kind string, input map[string]any) {
	if kind == "canvas-node" {
		capParallelism(input, ent.Limits.CanvasParallel)
		return
	}
	if kind != "batch" {
		return
	}
	if enabled, _ := input["parallel"].(bool); !enabled {
		return
	}
	targets, _ := input["targets"].([]any)
	if len(targets) < 2 {
		return
	}
	targetKind := ""
	for _, raw := range targets {
		target, ok := raw.(map[string]any)
		if !ok {
			return
		}
		k := strOf(target["kind"])
		if k == "shot-image" {
			k = "image"
		}
		if targetKind == "" {
			targetKind = k
		} else if k != targetKind {
			// 图片 + 视频混批在 worker 里仍是串行，避免两套限流口径互相踩。
			return
		}
	}
	switch targetKind {
	case "image":
		capParallelism(input, ent.Limits.ImageParallel)
	case "video":
		capParallelism(input, ent.Limits.VideoParallel)
	}
}

func capParallelism(input map[string]any, planLimit int) {
	if planLimit <= 0 {
		return
	}
	current := 0
	if v, ok := input["parallelism"].(float64); ok && int(v) > 0 {
		current = int(v)
	}
	if current == 0 || current > planLimit {
		input["parallelism"] = float64(planLimit)
	}
}

func usePromptOptimizationModel(base, selected *provider.Config) error {
	model := deepseekOptimizationModel(base)
	if model == "" {
		return apperr.Conflict("DeepSeek 提示词优化模型尚未配置")
	}
	selected.TextModel = model
	return nil
}

// AdminEntitlements GET /billing/admin/entitlements
// 返回 9 个档位的权限 + 免费档 + 可选的模型清单。
func (h *BillingHandler) AdminEntitlements(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	var groups []map[string]any
	free := map[string]any{}
	h.Transaction(func(tx *sql.Tx) error {
		groups = billing.BenefitGroups(h.store.Products(tx, true))
		free = billing.EntitlementsOfProduct(map[string]any{
			"entitlements": h.store.Policy(tx)["freeEntitlements"],
		})
		return nil
	})
	cfg := h.cfg()
	// 文本模型候选来自网关 /v1/models（直连中转的真实清单），
	// 再把当前配置的模型并进去，避免网关短暂拉取失败时下拉是空的。
	textModels, imageModels := ModelCandidates(cfg)
	speechModels := configuredModelIDs(cfg, "speech")
	resolutions := []string{}
	for _, model := range configuredModelIDs(cfg, "video") {
		for _, resolution := range cfg.VideoModelResolutions(model) {
			if !slices.Contains(resolutions, resolution) {
				resolutions = append(resolutions, resolution)
			}
		}
	}
	c.JSON(http.StatusOK, map[string]any{
		"groups": groups,
		"free":   free,
		"catalog": map[string]any{
			"text": textModels, "image": imageModels,
			"speech": speechModels, "video": configuredModelIDs(cfg, "video"),
		},
		"resolutions": resolutions,
	})
}

// AdminSaveEntitlements POST /billing/admin/entitlements
// body: {"groups":[{"key":"membership:1","entitlements":{...}}],"free":{...}}
// 与权益文案一致：整组覆盖，组内所有周期（月付/年付）一起写；任一组失败整批回滚。
func (h *BillingHandler) AdminSaveEntitlements(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body struct {
		Groups []struct {
			Key          string         `json:"key"`
			Entitlements map[string]any `json:"entitlements"`
		} `json:"groups"`
		Free map[string]any `json:"free"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || (len(body.Groups) == 0 && body.Free == nil) {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	updated := []string{}
	err := h.Transaction(func(tx *sql.Tx) error {
		products := h.store.Products(tx, true)
		for _, g := range body.Groups {
			key := strings.TrimSpace(g.Key)
			if key == "" {
				return apperr.New("套餐标识无效")
			}
			ids := billing.ProductIDsOfGroup(products, key)
			if len(ids) == 0 {
				return apperr.New("套餐不存在或已下架：" + key)
			}
			if err := h.setPlanEntitlements(tx, user.ID, ids, g.Entitlements); err != nil {
				return err
			}
			updated = append(updated, key)
		}
		if body.Free != nil {
			if err := h.setFreeEntitlements(tx, user.ID, body.Free); err != nil {
				return err
			}
			updated = append(updated, "free")
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	invalidatePrefix(c, "config:")
	c.JSON(http.StatusOK, map[string]any{"updated": updated})
}

func (h *BillingHandler) setPlanEntitlements(tx *sql.Tx, actor string, ids []string, value map[string]any) error {
	normalized, err := billing.NormalizeEntitlements(value)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := h.store.SetProductEntitlements(tx, actor, id, normalized); err != nil {
			return err
		}
	}
	return nil
}

func (h *BillingHandler) setFreeEntitlements(tx *sql.Tx, actor string, value map[string]any) error {
	normalized, err := billing.NormalizeEntitlements(value)
	if err != nil {
		return err
	}
	policy := h.store.Policy(tx)
	policy["freeEntitlements"] = normalized
	_, err = h.store.SetPolicy(tx, actor, policy)
	return err
}

func (h *BillingHandler) AdminRefundsAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	refundID := c.Param("id")
	action := strOfMap(body["action"])
	key := "refund:" + refundID
	if _, loaded := h.locks.LoadOrStore(key, true); loaded {
		apperr.Fail(c, apperr.WithStatus(409, "退款申请正在处理中"))
		return
	}
	defer h.locks.Delete(key)

	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		var e error
		switch action {
		case "reject":
			out, e = h.store.RejectRefund(tx, user.ID, refundID, strOfMap(body["note"]))
		case "query":
			h.store.Audit(tx, user.ID, "query_refund", refundID, "")
			request, err := h.store.Refund(tx, refundID)
			if err != nil {
				return err
			}
			order, err := h.store.Order(tx, strOfMap(request["order_id"]))
			if err != nil {
				return err
			}
			if isXpayOrder(order) {
				return apperr.WithStatus(409, "小程序虚拟支付订单请在微信虚拟支付后台查询或退款")
			}
			channel := strOfMap(order["channel"])
			p := h.providers[channel]
			if p == nil {
				return apperr.WithStatus(409, "此支付渠道尚未开通")
			}
			result, err := p.QueryRefund(request)
			if err != nil {
				return err
			}
			out, e = h.applyRefundResult(tx, channel, result)
		case "approve":
			if e = h.active(); e != nil {
				return e
			}
			request, err := h.store.Refund(tx, refundID)
			if err != nil {
				return err
			}
			order, err := h.store.Order(tx, strOfMap(request["order_id"]))
			if err != nil {
				return err
			}
			if isXpayOrder(order) {
				return apperr.WithStatus(409, "小程序虚拟支付订单请在微信虚拟支付后台发起退款")
			}
			channel := strOfMap(order["channel"])
			p := h.providers[channel]
			if p == nil {
				return apperr.WithStatus(409, "此支付渠道尚未开通")
			}
			if st := strOfMap(request["status"]); st != "requested" && st != "approved" {
				return apperr.WithStatus(409, "退款已提交，请先查询结果")
			}
			request, err = h.store.ApproveRefund(tx, user.ID, refundID, strOfMap(body["note"]))
			if err != nil {
				return err
			}
			if data, _ := order["data"].(map[string]any); strOfMap(data["bonnieCreditStatus"]) != "" {
				out = request // 充值退款先由补偿任务预留 Bonnie 原单积分，再提交渠道退款。
				return nil
			}
			if _, e := h.store.RefundState(tx, refundID, "processing", map[string]any{}); e != nil {
				return e
			}
			result, err := p.Refund(order, request)
			if err != nil {
				_, _ = h.store.RefundState(tx, refundID, "review", map[string]any{})
				return apperr.WithStatus(502, "退款结果待核对，请查询退款状态，不要重复提交")
			}
			out, e = h.applyRefundResult(tx, channel, result)
		default:
			e = apperr.New("退款操作无效")
		}
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) AdminHoldsAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.ResolveHold(tx, user.ID, c.Param("id"), strOfMap(body["action"]), strOfMap(body["note"]))
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// AdminBonniePoints 查看 Bonnie 积分同步异常/待投递消息。
func (h *BillingHandler) AdminBonniePoints(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	limit := int(intValMap(c.Query("limit")))
	c.JSON(http.StatusOK, gin.H{"items": h.store.BonniePointExceptions(limit)})
}

// AdminBonniePointAction 手动重放一条 Bonnie 积分同步消息。
func (h *BillingHandler) AdminBonniePointAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body map[string]any
	_ = c.ShouldBindJSON(&body)
	if strOfMap(body["action"]) != "replay" {
		apperr.Fail(c, apperr.New("仅支持 replay"))
		return
	}
	if err := h.store.RequeueBonniePoint(c.Param("id")); err != nil {
		apperr.Fail(c, err)
		return
	}
	if h.points != nil && h.points.Enabled() {
		go h.drainBonniePoints()
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminInvoiceAction 对应 teams.mjs invoiceReview：管理员登记开票/驳回/红冲结果。
func (h *BillingHandler) AdminInvoiceAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		o, e := h.store.TeamInvoiceReview(tx, user.ID, c.Param("id"), body)
		if e != nil {
			return e
		}
		out = o
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// AdminPromotion 返回提现审核与定制需求列表（对应 adminPage 数据）。
func (h *BillingHandler) AdminPromotion(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var out map[string]any
	h.Transaction(func(tx *sql.Tx) error {
		out = h.store.PromoAdmin(tx)
		return nil
	})
	c.JSON(http.StatusOK, out)
}

func (h *BillingHandler) AdminPromotionAction(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if err := h.admin(user); err != nil {
		apperr.Fail(c, err)
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	action, id := c.Param("action"), c.Param("subid")
	if (action == "claims" || action == "enquiries") && id == "" {
		apperr.Fail(c, apperr.New("请指定要处理的记录"))
		return
	}
	var out map[string]any
	err := h.Transaction(func(tx *sql.Tx) error {
		var e error
		switch action {
		case "policy":
			if id != "" {
				return apperr.NotFound("推广管理操作不存在")
			}
			out, e = h.store.PromoSetPolicy(tx, user.ID, body)
		case "claims":
			out, e = h.store.PromoReview(tx, user.ID, id, body)
		case "enquiries":
			out, e = h.store.PromoEnquiryReview(tx, user.ID, id, body)
		default:
			e = apperr.New("推广管理操作不存在")
		}
		return e
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
