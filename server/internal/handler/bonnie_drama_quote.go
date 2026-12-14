package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

// Quote estimation deliberately uses the same quote engine as the workbench.
// It builds a small representative project, asks the real pricing rules for
// one unit of each cost, then multiplies by the estimated counts. The result is
// an estimate (and an upper bound), not a charge: every job is still quoted and
// charged by the normal billing path when it is enqueued.

type dramaEstimateCounts struct {
	Episodes      int
	Assets        int
	Shots         int
	ShotImages    int
	SpeechLines   int
	VideoSegments int
	PerEpisode    int
}

func (h *BonnieDramaHandler) estimateCounts(req *DramaRequest, episodes int) dramaEstimateCounts {
	perEpisode := req.Episode.DurationSeconds / 5
	if perEpisode < 1 {
		perEpisode = 1
	}
	if perEpisode > 18 {
		perEpisode = 18
	}
	shots := episodes * perEpisode
	assets := episodes * 3
	if assets > 24 {
		assets = 24
	}
	if assets < 3 {
		assets = 3
	}
	speech := shots / 2
	if speech < 1 {
		speech = 1
	}
	segments := shots / 2
	if segments < 1 {
		segments = 1
	}
	return dramaEstimateCounts{
		Episodes: episodes, Assets: assets, Shots: shots,
		ShotImages: shots, SpeechLines: speech, VideoSegments: segments,
		PerEpisode: perEpisode,
	}
}

func dramaPlaceholderScript(duration int) string {
	n := duration * 4
	if n < 80 {
		n = 80
	}
	return strings.Repeat("剧情", n/2)
}

func dramaEstimateProject(req *DramaRequest, episodes int, withShots bool) *domain.Project {
	source := req.Source.Prompt
	inputMode := "idea"
	if req.Source.Type == "script" {
		source = req.Source.Script
		inputMode = "script"
	}
	project := &domain.Project{
		ID: "drama-estimate", Title: req.Title, Prompt: source,
		InputMode: inputMode, Style: req.Style.VisualStyle, Language: req.Style.Language,
		Ratio: req.Style.Ratio, Duration: req.Episode.DurationSeconds,
		CreationMode: req.Mode, EpisodeCount: episodes, Revision: 1,
		OutlineConfirmed: true, Episodes: []domain.Episode{}, Assets: []domain.Asset{},
	}
	perEpisode := req.Episode.DurationSeconds / 5
	if perEpisode < 1 {
		perEpisode = 1
	}
	if perEpisode > 18 {
		perEpisode = 18
	}
	for i := 0; i < episodes; i++ {
		e := domain.Episode{
			ID: fmt.Sprintf("drama-est-e%d", i), Title: fmt.Sprintf("第 %d 集", i+1),
			Script:          dramaPlaceholderScript(req.Episode.DurationSeconds),
			ScriptConfirmed: true, AssetsConfirmed: true,
			AssetIDs: []string{}, Shots: []domain.Shot{},
		}
		if withShots {
			for s := 0; s < perEpisode; s++ {
				e.Shots = append(e.Shots, domain.Shot{
					ID: fmt.Sprintf("drama-est-e%d-s%d", i, s), Index: s,
					Description: "estimated shot", Duration: 5,
				})
			}
		}
		project.Episodes = append(project.Episodes, e)
	}
	// The quote engine validates asset targets against project assets.
	for i := 0; i < 12; i++ {
		kind := "character"
		if i%3 == 1 {
			kind = "scene"
		} else if i%3 == 2 {
			kind = "prop"
		}
		project.Assets = append(project.Assets, domain.Asset{
			ID: fmt.Sprintf("drama-est-a%d", i), Kind: kind,
			Name: fmt.Sprintf("估算资产 %d", i+1), ImageLayout: "portrait",
			Source: "estimate", Versions: []domain.MediaRef{},
		})
	}
	return project
}

func dramaQuoteTotal(q map[string]any) int {
	if q == nil {
		return 0
	}
	return int(intValMap(q["total"]))
}

func (h *BonnieDramaHandler) quoteUnit(ctx context.Context, user *model.User, project *domain.Project, kind string, input map[string]any, requested map[string]any) (int, error) {
	input["kind"] = kind
	input["revision"] = float64(project.Revision)
	if len(requested) > 0 {
		input["requestedModels"] = requested
	}
	q, err := h.billing.quoteProject(user, project, input)
	if err != nil {
		return 0, err
	}
	return dramaQuoteTotal(q), nil
}

// EstimateQuote returns the initial quote and asset plan. It never creates a
// project, job or hold.
func (h *BonnieDramaHandler) EstimateQuote(ctx context.Context, user *model.User, req *DramaRequest) (*DramaQuoteResponse, error) {
	if h == nil || h.billing == nil || h.projects == nil {
		return nil, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil || !user.UsesBonnieWallet() {
		return nil, dramaForbidden("DRAMA_USER_NOT_LINKED", "", "请先关联 Bonnie 账号")
	}
	episodes := req.Episode.Count
	source := req.Source.Prompt
	countSource := "user"
	if req.Mode == dramaModeWhole {
		if req.Source.Type == "script" {
			source = req.Source.Script
		}
		episodes = estimateWholeEpisodes(source, req.Episode.DurationSeconds)
		countSource = "estimated"
	}
	if episodes < 1 {
		episodes = 1
	}
	baseProject := dramaEstimateProject(req, episodes, true)

	requested := map[string]any{}
	if m := strings.TrimSpace(req.Options.Models.Text); m != "" {
		requested["text"] = m
	}
	if m := strings.TrimSpace(req.Options.Models.Video); m != "" {
		requested["video"] = m
	}
	if m := strings.TrimSpace(req.Options.Models.Speech); m != "" {
		requested["speech"] = m
	}
	imageModel := strings.TrimSpace(req.Options.Models.Image)

	outlineInput := map[string]any{}
	outlineCredits, err := h.quoteUnit(ctx, user, baseProject, "outline", outlineInput, requested)
	if err != nil {
		return nil, err
	}
	// Planning: outline + one episode of asset recognition + shot planning,
	// multiplied by the planned episode count. These are text jobs and are much
	// cheaper than production; multiplying keeps the estimate conservative.
	oneEpisode := dramaEstimateProject(req, 1, true)
	assetsCredits, err := h.quoteUnit(ctx, user, oneEpisode, "assets",
		map[string]any{"episodeId": oneEpisode.Episodes[0].ID}, requested)
	if err != nil {
		return nil, err
	}
	shotsCredits, err := h.quoteUnit(ctx, user, oneEpisode, "shots",
		map[string]any{"episodeId": oneEpisode.Episodes[0].ID}, requested)
	if err != nil {
		return nil, err
	}
	planning := outlineCredits + (assetsCredits+shotsCredits)*episodes

	counts := h.estimateCounts(req, episodes)

	// Production units. Use one fake asset/shot per call and multiply.
	prodProject := dramaEstimateProject(req, 1, true)
	assetID := prodProject.Assets[0].ID
	imageInput := map[string]any{"assetId": assetID}
	if imageModel != "" {
		imageInput["model"] = imageModel
	}
	imageUnit, err := h.quoteUnit(ctx, user, prodProject, "image", imageInput, requested)
	if err != nil {
		return nil, err
	}
	shot := prodProject.Episodes[0].Shots[0]
	shotImageUnit := 0
	if req.ShotImages() {
		shotImageInput := map[string]any{"episodeId": prodProject.Episodes[0].ID, "shotId": shot.ID}
		if imageModel != "" {
			shotImageInput["model"] = imageModel
		}
		shotImageUnit, err = h.quoteUnit(ctx, user, prodProject, "shot-image", shotImageInput, requested)
		if err != nil {
			return nil, err
		}
	}
	speechUnit := 0
	if provider.CustomVoiceEnabled {
		speechUnit, err = h.quoteUnit(ctx, user, prodProject, "speech",
			map[string]any{"episodeId": prodProject.Episodes[0].ID, "shotId": shot.ID}, requested)
		if err != nil {
			return nil, err
		}
	}
	videoUnit, err := h.quoteUnit(ctx, user, prodProject, "video",
		map[string]any{"episodeId": prodProject.Episodes[0].ID, "shotId": shot.ID}, requested)
	if err != nil {
		return nil, err
	}

	// A segment normally spans roughly two 5-second shots. videoUnit is quoted
	// for one 5-second shot, so multiply by two to avoid under-quoting long shots.
	imageCredits := imageUnit*counts.Assets + shotImageUnit*counts.ShotImages
	speechCredits := speechUnit * counts.SpeechLines
	videoCredits := videoUnit * counts.VideoSegments * 2
	productionBase := imageCredits + speechCredits + videoCredits
	// Conservative estimate: text token counts and per-shot durations can vary.
	production := int(math.Ceil(float64(productionBase) * 1.10))
	buffer := production - productionBase
	estimated := planning + production

	assetPlan := dramaAssetPlan(req, episodes)
	quoteID := newID()
	expires := time.Now().Add(30 * time.Minute)
	hash := dramaQuoteHash(
		req.ContractVersion, req.ClientRunID, req.Mode, req.Title,
		req.Source.Type, req.Source.Prompt, req.Source.Script,
		req.Episode.DurationSeconds, episodes, req.Style.Ratio,
		req.Style.VisualStyle, req.Style.Language, req.References,
		req.Options, req.Output, planning, production,
	)
	row := &dramaQuoteRow{
		ID: quoteID, OwnerID: user.ID, ClientRunID: req.ClientRunID,
		RequestJSON: mustDramaJSON(req), PlanJSON: mustDramaJSON(assetPlan),
		QuoteHash: hash, EstimatedCredits: estimated,
		// The legacy upper_credits column is kept for schema/rollback
		// compatibility and mirrors the only quoted amount.
		UpperCredits: estimated,
		ExpiresAt:    expires,
	}
	if err := saveDramaQuote(h.db, row); err != nil {
		return nil, err
	}

	wallet := DramaWalletView{CanStart: true}
	if h.billing.enabled && h.billing.points != nil && h.billing.points.Enabled() {
		balance, err := h.billing.sharedBalance(ctx, user)
		if err != nil {
			// A wallet outage must not hide the quote. Keep the estimate visible
			// and let the create-run call perform the authoritative balance check.
			wallet.CanStart = false
		} else {
			wallet.AvailableCredits = balance.Available
			wallet.HeldCredits = balance.Frozen
			wallet.CanStart = balance.Available >= estimated
		}
	}
	return &DramaQuoteResponse{
		QuoteID: quoteID, QuoteHash: hash,
		ExpiresAt: expires.UTC().Format(time.RFC3339), Mode: req.Mode,
		PlannedEpisodeCount: episodes, EpisodeCountSource: countSource,
		AssetPlan: assetPlan, PlanningCredits: planning,
		ProductionCredits: production, EstimatedCredits: estimated,
		Breakdown: DramaQuoteBreakdown{
			Text: planning, Image: imageCredits, Video: videoCredits,
			Speech: speechCredits, Buffer: buffer,
		},
		Wallet: wallet, RequiresFinalApproval: true,
	}, nil
}

func dramaAssetPlan(req *DramaRequest, episodes int) DramaAssetPlan {
	plan := DramaAssetPlan{Mode: "generate"}
	for _, ref := range req.References {
		plan.Provided = append(plan.Provided, DramaPlannedAsset{
			RefID: ref.RefID, Kind: ref.Kind, Name: ref.Name, Action: "import_reference",
		})
	}
	if len(plan.Provided) > 0 {
		plan.Mode = "reference"
	}
	if req.AutoComplete() {
		if len(plan.Provided) > 0 {
			plan.Mode = "mixed"
		}
		// Specific assets are known after the script is generated.
		total := 3 * episodes
		if total > 12 {
			total = 12
		}
		for i := 0; i < total; i++ {
			kind := "character"
			if i%3 == 1 {
				kind = "scene"
			} else if i%3 == 2 {
				kind = "prop"
			}
			plan.ToGenerate = append(plan.ToGenerate, DramaPlannedAsset{
				Kind: kind, Name: fmt.Sprintf("%s %d", map[string]string{"character": "角色", "scene": "场景", "prop": "道具"}[kind], i+1),
				Action: "estimate",
			})
		}
	}
	if len(plan.Provided) == 0 && len(plan.ToGenerate) == 0 {
		plan.Mode = "reference"
	}
	return plan
}

func mustDramaJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// compile guard for context import used by quote helpers.
var _ = context.Background
