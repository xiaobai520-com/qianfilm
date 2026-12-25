package handler

import (
	"encoding/json"
	"math"
	"net/http"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/repo"
)

// EditorHandler 对齐 editor-core.js editEpisode 的全部操作。
// POST /projects/:id/episodes/:eid/editor
type EditorHandler struct {
	repo *repo.ProjectRepo
}

func NewEditorHandler(r *repo.ProjectRepo) *EditorHandler {
	return &EditorHandler{repo: r}
}

type editorReq struct {
	Revision    int64                      `json:"revision"`
	Operation   string                     `json:"operation"`
	ShotID      string                     `json:"shotId"`
	Text        string                     `json:"text"`
	Offset      float64                    `json:"offset"`
	From        float64                    `json:"from"`
	To          float64                    `json:"to"`
	At          *float64                   `json:"at"`
	Transition  json.RawMessage            `json:"transition"`
	Cues        json.RawMessage            `json:"cues"`
	Start       float64                    `json:"start"`
	End         float64                    `json:"end"`
	Hidden      bool                       `json:"hidden"`
	SegmentID   string                     `json:"segmentId"`
	Captions    []shotCaptions             `json:"captions"`
	ShotOrder   []string                   `json:"shotOrder"`
	AudioTracks map[string]json.RawMessage `json:"audioTracks"`
}

type shotCaptions struct {
	ShotID string          `json:"shotId"`
	Cues   json.RawMessage `json:"cues"`
}

func (h *EditorHandler) Execute(c *gin.Context) {
	var body editorReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	savingTimeline := body.Operation == "episode-subtitles" || body.ShotOrder != nil || len(body.AudioTracks) > 0
	if savingTimeline && body.Revision <= 0 {
		apperr.Fail(c, apperr.Conflict("请刷新项目后再保存时间线"))
		return
	}
	episodeID := c.Param("eid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		if savingTimeline && p.Archived {
			return apperr.Conflict("项目已归档，请先恢复")
		}
		if err := editEpisode(e, body); err != nil {
			return err
		}
		e.Export = nil
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func editEpisode(e *domain.Episode, body editorReq) error {
	// import-srt 是集级操作（按镜头时间轴分发到各镜头），不走单镜头查找。
	if body.Operation == "import-srt" {
		return importSrt(e, body.Text, body.Offset)
	}
	if body.Operation == "segment-subtitles" || body.Operation == "episode-subtitles" {
		wholeEpisode := body.Operation == "episode-subtitles"
		var ids []string
		if wholeEpisode {
			for _, shot := range e.Shots {
				ids = append(ids, shot.ID)
			}
			if len(ids) == 0 {
				return apperr.New("镜头不存在")
			}
		} else {
			ids = segmentEditorShots(e, body.SegmentID)
		}
		for kind := range body.AudioTracks {
			if kind != "voice" && kind != "music" {
				return apperr.New("音轨类型无效")
			}
		}
		var audio map[string]any
		if len(body.AudioTracks) > 0 {
			if len(ids) == 0 {
				return apperr.New("请重新选择视频分段")
			}
			var err error
			audio, err = deliverySettings(mustMarshal(body.AudioTracks))
			if err != nil {
				return err
			}
			for kind, raw := range body.AudioTracks {
				if audio[kind] == nil && string(raw) != "null" {
					return apperr.New("请选择有效的音频素材")
				}
			}
		}
		if body.ShotOrder != nil {
			if err := editTimelineOrder(e, body, ids, wholeEpisode); err != nil {
				return err
			}
		} else if len(body.Captions) > 0 || len(body.AudioTracks) == 0 {
			if err := editTimelineSubtitles(e, ids, body.Captions, wholeEpisode); err != nil {
				return err
			}
		}
		if len(body.AudioTracks) > 0 {
			delivery, _ := e.Delivery.(map[string]any)
			if delivery == nil {
				delivery = map[string]any{}
			}
			for kind := range body.AudioTracks {
				if audio[kind] == nil {
					delete(delivery, kind)
				} else {
					delivery[kind] = audio[kind]
				}
			}
			e.Delivery = delivery
		}
		return nil
	}
	idx := -1
	for i := range e.Shots {
		if e.Shots[i].ID == body.ShotID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return apperr.New("镜头不存在")
	}
	shot := &e.Shots[idx]
	switch body.Operation {
	case "transition":
		var t map[string]any
		if err := json.Unmarshal(body.Transition, &t); err != nil {
			return apperr.New("转场设置无效")
		}
		shot.Transition = t
	case "trim-shot":
		from, to := body.From, body.To
		if math.IsNaN(from) || math.IsNaN(to) || from < 0 || to > shot.Duration || to-from < 0.1 {
			return apperr.New("裁剪范围须在当前片段内，至少保留 0.1 秒")
		}
		shot.Subtitles = sliceCues(shot, from, to)
		shot.Subtitle = nil
		shot.SourceStart = round3(orDefaultF(shot.SourceStart, 0) + from)
		shot.Duration = round3(to - from)
		reviewDubAfterCut(shot)
		shot.LastFrame = ""
		shot.GeneratedLastFrame = ""
		if shot.Continuity != nil {
			if from > 0 {
				shot.Continuity["start"] = ""
			}
			if to < shot.Duration {
				shot.Continuity["end"] = ""
			}
		}
	case "split-shot":
		at := 0.0
		if body.At != nil {
			at = *body.At
		}
		if math.IsNaN(at) || at < 0.1 || shot.Duration-at < 0.1 {
			return apperr.New("拆分点须在片段内，前后至少各 0.1 秒")
		}
		if len(e.Shots) >= 120 {
			return apperr.New("本集最多 120 个镜头")
		}
		raw, _ := json.Marshal(shot)
		var second domain.Shot
		json.Unmarshal(raw, &second)
		second.ID = newID()
		second.Duration = round3(shot.Duration - at)
		second.SourceStart = round3(orDefaultF(shot.SourceStart, 0) + at)
		shot.Subtitles = sliceCues(shot, 0, at)
		second.Subtitles = sliceCues(shot, at, shot.Duration)
		shot.Subtitle = nil
		second.Subtitle = nil
		shot.Duration = round3(at)
		shot.Transition = map[string]any{"type": "cut", "duration": 0}
		reviewDubAfterCut(shot)
		reviewDubAfterCut(&second)
		shot.LastFrame = ""
		shot.GeneratedLastFrame = ""
		second.Image = ""
		if shot.Continuity != nil {
			shot.Continuity["end"] = ""
			second.Continuity["start"] = ""
		}
		e.Shots = append(e.Shots[:idx+1], append([]domain.Shot{second}, e.Shots[idx+1:]...)...)
	case "duplicate":
		if len(e.Shots) >= 120 {
			return apperr.New("本集最多 120 个镜头")
		}
		raw, _ := json.Marshal(shot)
		var copy domain.Shot
		json.Unmarshal(raw, &copy)
		copy.ID = newID()
		e.Shots = append(e.Shots[:idx+1], append([]domain.Shot{copy}, e.Shots[idx+1:]...)...)
	case "delete":
		e.Shots = append(e.Shots[:idx], e.Shots[idx+1:]...)
	case "remove-video":
		shot.Video = ""
	case "reset-subtitle":
		shot.Subtitle = nil
		shot.Subtitles = nil
	case "apply-transcript":
		// 采用人声识别结果（subtitleAnalysis.cues → 镜头字幕）。
		if err := applyTranscript(shot); err != nil {
			return err
		}
	case "split-dialogue":
		// 按句末标点把对白拆成多条字幕，时长按字符占比分配。
		cues, err := splitDialogue(shot)
		if err != nil {
			return err
		}
		shot.Subtitles = cues
		shot.Subtitle = nil
	case "clean-caption-speakers":
		// 去除字幕里的「人名：」标签（原版 editor-core.js:65 客户端计算，
		// v2 移到服务端做，语义一致）。
		if err := cleanCaptionSpeakers(shot); err != nil {
			return err
		}
	case "subtitles":
		cues, err := validateCues(body.Cues, shot.Duration)
		if err != nil {
			return err
		}
		shot.Subtitles = cues
		shot.Subtitle = nil
	case "subtitle":
		if len([]rune(body.Text)) > 1000 {
			return apperr.New("字幕不能超过 1000 个字符")
		}
		if body.Start < 0 || body.End <= body.Start || body.End > shot.Duration {
			return apperr.New("字幕开始和结束时间须在当前镜头时长内，结束晚于开始")
		}
		sub := map[string]any{
			"text": body.Text, "start": round3(body.Start),
			"end": round3(body.End), "hidden": body.Hidden,
		}
		if len(shot.Subtitles) > 0 {
			shot.Subtitles[0] = sub
		} else {
			shot.Subtitle = sub
		}
	default:
		return apperr.New("不支持的编辑操作")
	}
	return nil
}

func segmentEditorShots(e *domain.Episode, segment string) []string {
	for _, group := range groupShotIDs(e.Shots, e.VideoSegments) {
		if group[0] == segment {
			return group
		}
	}
	return nil
}

func editTimelineOrder(e *domain.Episode, body editorReq, ids []string, wholeEpisode bool) error {
	if len(ids) == 0 || len(body.ShotOrder) != len(ids) || len(unique(body.ShotOrder)) != len(ids) {
		if wholeEpisode {
			return apperr.New("镜头顺序无效")
		}
		return apperr.New("分段镜头顺序无效")
	}
	order := body.ShotOrder
	if wholeEpisode {
		// An episode timeline can reorder within each segment, retaining all segment boundaries.
		start := 0
		for _, group := range groupShotIDs(e.Shots, e.VideoSegments) {
			end := start + len(group)
			for _, id := range order[start:end] {
				if !contains(group, id) {
					return apperr.New("镜头只能在各自分段内调整顺序")
				}
			}
			start = end
		}
	} else {
		for _, id := range order {
			if !contains(ids, id) {
				return apperr.New("镜头不属于当前分段")
			}
		}
		order = make([]string, 0, len(e.Shots))
		index := 0
		for _, shot := range e.Shots {
			id := shot.ID
			if contains(ids, id) {
				id = body.ShotOrder[index]
				index++
			}
			order = append(order, id)
		}
	}
	if len(body.Captions) > 0 {
		if err := editTimelineSubtitles(e, ids, body.Captions, wholeEpisode); err != nil {
			return err
		}
	}
	return reorderEpisodeShots(e, order)
}

func editTimelineSubtitles(e *domain.Episode, ids []string, captions []shotCaptions, wholeEpisode bool) error {
	if len(captions) == 0 || len(captions) > len(ids) {
		if wholeEpisode {
			return apperr.New("字幕内容无效")
		}
		return apperr.New("请重新选择视频分段")
	}
	updates := make(map[string][]any, len(captions))
	for _, edit := range captions {
		if _, exists := updates[edit.ShotID]; exists || !contains(ids, edit.ShotID) || len(edit.Cues) == 0 {
			if wholeEpisode {
				return apperr.New("字幕内容无效")
			}
			return apperr.New("字幕镜头不属于当前分段")
		}
		shot, err := shotOf(e, edit.ShotID)
		if err != nil {
			return err
		}
		cues, err := validateCues(edit.Cues, shot.Duration)
		if err != nil {
			return err
		}
		updates[edit.ShotID] = cues
	}
	for i := range e.Shots {
		shot := &e.Shots[i]
		if cues, ok := updates[shot.ID]; ok {
			shot.Subtitles, shot.Subtitle = cues, nil
			if len(cues) == 0 {
				// An explicit deletion must not fall back to the shot dialogue after reload.
				shot.Subtitle = map[string]any{"text": "", "start": 0, "end": shot.Duration, "hidden": true}
			}
		}
	}
	return nil
}

// sliceCues 裁剪 [start,end) 内的字幕并平移到 0 起点（对齐 editor-core 的 slice）。
func sliceCues(shot *domain.Shot, start, end float64) []any {
	var cues []any
	for _, raw := range shot.Subtitles {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		cs, ce := numOr(m["start"], 0), numOr(m["end"], 0)
		if ce > start && cs < end {
			cues = append(cues, map[string]any{
				"text":   m["text"],
				"start":  round3(math.Max(cs, start) - start),
				"end":    round3(math.Min(ce, end) - start),
				"hidden": m["hidden"] == true,
			})
		}
	}
	return cues
}

// reviewDubAfterCut 对齐 dubbing-core.js：裁剪/拆分后配音需重新确认。
func reviewDubAfterCut(shot *domain.Shot) {
	if m, ok := shot.Dubbing.(map[string]any); ok {
		m["enabled"] = false
		m["needsReview"] = true
		shot.Dubbing = m
	}
}

// validateCues 校验字幕数组（对齐 subtitle-core.js validateCues 的核心规则）。
func validateCues(raw json.RawMessage, duration float64) ([]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, apperr.New("字幕格式无效")
	}
	out := make([]any, 0, len(list))
	prevEnd := 0.0
	for _, m := range list {
		text := strOf(m["text"])
		if text == "" || len([]rune(text)) > 1000 {
			return nil, apperr.New("字幕文本无效")
		}
		start, end := numOr(m["start"], -1), numOr(m["end"], -1)
		if start < 0 || end <= start || start < prevEnd-0.001 || end > duration+0.001 {
			return nil, apperr.New("字幕时间轴无效")
		}
		prevEnd = end
		out = append(out, map[string]any{
			"text": text, "start": round3(start), "end": round3(end), "hidden": m["hidden"] == true,
		})
	}
	return out, nil
}

func orDefaultF(v, def float64) float64 {
	if v == 0 {
		return def
	}
	return v
}
