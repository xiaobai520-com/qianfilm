package handler

import (
	"net/http"
	"strings"

	"qianfilm/internal/domain"
	"qianfilm/internal/model"
)

type mcpDramaProjectAppearance struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ImageURL string `json:"imageUrl,omitempty"`
}

type mcpDramaProjectAsset struct {
	ID             string                      `json:"id"`
	Kind           string                      `json:"kind"`
	Name           string                      `json:"name"`
	Description    string                      `json:"description,omitempty"`
	ImageURL       string                      `json:"imageUrl,omitempty"`
	AudioURL       string                      `json:"audioUrl,omitempty"`
	VoiceID        string                      `json:"voiceId,omitempty"`
	VoiceSpeed     float64                     `json:"voiceSpeed,omitempty"`
	SeedAudioVoice string                      `json:"seedAudioVoice,omitempty"`
	VoiceSampleURL string                      `json:"voiceSampleUrl,omitempty"`
	Archived       bool                        `json:"archived,omitempty"`
	Appearances    []mcpDramaProjectAppearance `json:"appearances,omitempty"`
}

type mcpDramaProjectShot struct {
	ID                string   `json:"id"`
	Index             int      `json:"index"`
	Description       string   `json:"description,omitempty"`
	Dialogue          string   `json:"dialogue,omitempty"`
	DurationSeconds   float64  `json:"durationSeconds,omitempty"`
	ImageURL          string   `json:"imageUrl,omitempty"`
	VideoURL          string   `json:"videoUrl,omitempty"`
	PreviewVideoURL   string   `json:"previewVideoUrl,omitempty"`
	Status            string   `json:"status,omitempty"`
	Camera            string   `json:"camera,omitempty"`
	ReferenceAssetIDs []string `json:"referenceAssetIds,omitempty"`
	AssetIDs          []string `json:"assetIds,omitempty"`
}

type mcpDramaProjectSegment struct {
	ID              string   `json:"id"`
	Index           int      `json:"index"`
	ShotIDs         []string `json:"shotIds"`
	DurationSeconds float64  `json:"durationSeconds,omitempty"`
	VideoURL        string   `json:"videoUrl,omitempty"`
}

type mcpDramaProjectEpisode struct {
	Index           int                      `json:"index"`
	ID              string                   `json:"id"`
	Title           string                   `json:"title"`
	Summary         string                   `json:"summary,omitempty"`
	Script          string                   `json:"script,omitempty"`
	OriginalScript  any                      `json:"originalScript,omitempty"`
	DurationSeconds float64                  `json:"durationSeconds,omitempty"`
	VideoURL        string                   `json:"videoUrl,omitempty"`
	SubtitleURL     string                   `json:"subtitleUrl,omitempty"`
	Shots           []mcpDramaProjectShot    `json:"shots"`
	Segments        []mcpDramaProjectSegment `json:"segments,omitempty"`
}

type mcpDramaProjectOutput struct {
	ProjectID     string                   `json:"projectId"`
	Revision      int64                    `json:"revision"`
	Title         string                   `json:"title"`
	ProjectURL    string                   `json:"projectUrl,omitempty"`
	InputMode     string                   `json:"inputMode,omitempty"`
	Mode          string                   `json:"mode,omitempty"`
	Outline       string                   `json:"outline,omitempty"`
	Ratio         string                   `json:"ratio,omitempty"`
	Style         string                   `json:"style,omitempty"`
	Language      string                   `json:"language,omitempty"`
	CoverImageURL string                   `json:"coverImageUrl,omitempty"`
	EpisodeCount  int                      `json:"episodeCount"`
	Assets        []mcpDramaProjectAsset   `json:"assets"`
	Episodes      []mcpDramaProjectEpisode `json:"episodes"`
}

func (h *BonnieDramaHandler) projectForUser(user *model.User, in mcpDramaProjectInput) (*mcpDramaProjectOutput, error) {
	if h == nil || !h.ready() {
		return nil, dramaError(http.StatusServiceUnavailable, "DRAMA_UNAVAILABLE", "", "短剧服务尚未启用")
	}
	if user == nil {
		return nil, dramaError(http.StatusUnauthorized, "DRAMA_UNAUTHORIZED", "", "请先登录")
	}
	projectID := strings.TrimSpace(in.ProjectID)
	runID := strings.TrimSpace(in.RunID)
	if projectID == "" && runID == "" {
		return nil, dramaBadRequest("DRAMA_PROJECT_REQUIRED", "projectId", "请提供 projectId 或 runId")
	}
	if projectID != "" && runID != "" {
		return nil, dramaBadRequest("DRAMA_INPUT_INVALID", "projectId", "projectId 和 runId 只能传一个")
	}
	if in.EpisodeIndex < 0 {
		return nil, dramaBadRequest("DRAMA_INPUT_INVALID", "episodeIndex", "episodeIndex 必须从 1 开始")
	}
	var project *domain.Project
	var err error
	if runID != "" {
		run, loadErr := loadDramaRunOwned(h.db, runID, user.ID)
		if loadErr != nil {
			return nil, loadErr
		}
		if run.ProjectID == "" {
			return nil, dramaBadRequest("DRAMA_PROJECT_NOT_READY", "runId", "任务还没有创建项目，请稍后再试")
		}
		project, err = h.refreshProject(run)
	} else {
		project, err = h.projects.GetOwned(projectID, user.ID)
	}
	if err != nil {
		return nil, err
	}

	out := &mcpDramaProjectOutput{
		ProjectID:     project.ID,
		Revision:      project.Revision,
		Title:         project.Title,
		InputMode:     project.InputMode,
		Mode:          project.CreationMode,
		Outline:       project.Outline,
		Ratio:         project.Ratio,
		Style:         project.Style,
		Language:      project.Language,
		CoverImageURL: h.publicMediaURL(project.CoverImage),
		EpisodeCount:  len(project.Episodes),
		Assets:        make([]mcpDramaProjectAsset, 0, len(project.Assets)),
		Episodes:      make([]mcpDramaProjectEpisode, 0, len(project.Episodes)),
	}
	if h.publicBase != "" {
		out.ProjectURL = h.publicBase + "/#/project/" + project.ID
	}

	for _, asset := range project.Assets {
		out.Assets = append(out.Assets, h.mcpProjectAsset(asset))
	}

	start, end := 0, len(project.Episodes)
	if in.EpisodeIndex > 0 {
		if in.EpisodeIndex > len(project.Episodes) {
			return nil, dramaBadRequest("DRAMA_EPISODE_NOT_FOUND", "episodeIndex", "指定集数不存在")
		}
		start, end = in.EpisodeIndex-1, in.EpisodeIndex
	}
	for index := start; index < end; index++ {
		episode := project.Episodes[index]
		item := mcpDramaProjectEpisode{
			Index: index + 1, ID: episode.ID, Title: episode.Title,
			Summary: episode.Summary, Script: episode.Script,
			OriginalScript: episode.OriginalScript,
			Shots:          make([]mcpDramaProjectShot, 0, len(episode.Shots)),
		}
		if episode.Export != nil {
			item.VideoURL = h.publicMediaURL(firstNonEmpty(episode.Export.Video, episode.Export.URL))
			item.SubtitleURL = h.publicMediaURL(episode.Export.Subtitle)
			item.DurationSeconds = episode.Export.Duration
		}
		for shotIndex, shot := range episode.Shots {
			item.Shots = append(item.Shots, mcpDramaProjectShot{
				ID: shot.ID, Index: shotIndex + 1,
				Description: shot.Description, Dialogue: shot.Dialogue, Camera: shot.Camera,
				ReferenceAssetIDs: shot.ReferenceAssetIDs, AssetIDs: shot.AssetIDs,
				DurationSeconds: shot.Duration,
				ImageURL:        h.publicMediaURL(shotImage(shot)),
				VideoURL:        h.publicMediaURL(shotVideo(shot)),
				PreviewVideoURL: h.publicMediaURL(shot.PreviewVideo),
				Status:          shot.Status,
			})
		}
		item.Segments = h.projectSegments(&episode)
		out.Episodes = append(out.Episodes, item)
	}
	return out, nil
}

func (h *BonnieDramaHandler) mcpProjectAsset(asset domain.Asset) mcpDramaProjectAsset {
	item := mcpDramaProjectAsset{
		ID: asset.ID, Kind: asset.Kind, Name: asset.Name, Description: asset.Description,
		ImageURL: h.publicMediaURL(asset.Image), AudioURL: h.publicMediaURL(asset.Audio), Archived: asset.Archived,
		VoiceID: dramaAssetVoiceID(asset), SeedAudioVoice: asset.SeedAudioVoice,
	}
	if voice, ok := asset.SpeechVoice.(map[string]any); ok {
		item.VoiceSpeed = numOr(voice["speed"], 0)
	}
	if sample, ok := asset.VoiceSample.(map[string]any); ok {
		item.VoiceSampleURL = h.publicMediaURL(strOfMap(sample["url"]))
	} else if sample, ok := asset.VoiceSample.(string); ok {
		item.VoiceSampleURL = h.publicMediaURL(sample)
	}
	for _, appearance := range asset.Appearances {
		item.Appearances = append(item.Appearances, mcpDramaProjectAppearance{
			ID: appearance.ID, Name: appearance.Name, ImageURL: h.publicMediaURL(appearance.Image),
		})
	}
	return item
}

func (h *BonnieDramaHandler) projectSegments(episode *domain.Episode) []mcpDramaProjectSegment {
	if episode == nil || len(episode.Shots) == 0 {
		return nil
	}
	shots := make(map[string]domain.Shot, len(episode.Shots))
	for _, shot := range episode.Shots {
		shots[shot.ID] = shot
	}
	groups := groupShotIDs(episode.Shots, episode.VideoSegments)
	out := make([]mcpDramaProjectSegment, 0, len(groups))
	for index, ids := range groups {
		segment := mcpDramaProjectSegment{ID: ids[0], Index: index + 1, ShotIDs: ids}
		for _, id := range ids {
			shot, ok := shots[id]
			if !ok {
				continue
			}
			segment.DurationSeconds += shot.Duration
			if segment.VideoURL == "" {
				segment.VideoURL = h.publicMediaURL(shotVideo(shot))
			}
		}
		out = append(out, segment)
	}
	return out
}

func shotImage(shot domain.Shot) string {
	if shot.Image != "" {
		return shot.Image
	}
	if len(shot.ImageVersions) > 0 {
		return shot.ImageVersions[len(shot.ImageVersions)-1].URL
	}
	return ""
}

func shotVideo(shot domain.Shot) string {
	if shot.Video != "" {
		return shot.Video
	}
	if len(shot.VideoVersions) > 0 {
		return shot.VideoVersions[len(shot.VideoVersions)-1].URL
	}
	return ""
}
