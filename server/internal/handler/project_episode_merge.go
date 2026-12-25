package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
)

func (h *ProjectHandler) EpisodeMerge(c *gin.Context) {
	var input struct {
		EpisodeIDs []string `json:"episodeIds"`
	}
	if c.ShouldBindJSON(&input) != nil || len(input.EpisodeIDs) < 2 || len(input.EpisodeIDs) > 40 {
		apperr.Fail(c, apperr.New("请选择 2–40 集可导入的分集"))
		return
	}
	owner := middleware.UserID(c)
	draft, err := h.repo.UpdateEpisodeMerge(c.Param("id"), owner, func(p *domain.Project) (*domain.EpisodeMerge, error) {
		return mergeFromEpisodes(p, input.EpisodeIDs)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, draft)
}

func mergeFromEpisodes(p *domain.Project, ids []string) (*domain.EpisodeMerge, error) {
	if p.Archived || p.CreationMode == "canvas" {
		return nil, apperr.Conflict("当前项目不可合并分集")
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	if len(want) != len(ids) {
		return nil, apperr.New("请勿重复选择分集")
	}
	board := domain.Canvas{Nodes: []domain.CanvasNode{}, Edges: []domain.CanvasEdge{}}
	clips := []any{}
	keys := []string{p.ID, p.Ratio}
	addClip := func(title, video string, start, end float64) {
		id := fmt.Sprintf("episode-clip-%d", len(clips)+1)
		board.Nodes = append(board.Nodes, domain.CanvasNode{ID: id, Kind: "video", Title: title, Data: map[string]any{"tn": "remote-videoNode", "readonly": true, "videoUrl": video}})
		board.Edges = append(board.Edges, domain.CanvasEdge{ID: "merge-" + id, From: id, FromPort: "video", To: domain.EpisodeMergeTimelineID, ToPort: "in"})
		clips = append(clips, map[string]any{"id": id, "source": id, "start": start, "end": end, "speed": 1, "volume": 1})
		keys = append(keys, video, fmt.Sprint(start), fmt.Sprint(end))
	}
	for index, episode := range p.Episodes {
		if !want[episode.ID] {
			continue
		}
		delete(want, episode.ID)
		keys = append(keys, episode.ID)
		label := fmt.Sprintf("第 %d 集", index+1)
		if episode.Export != nil && firstNonEmpty(episode.Export.Video, episode.Export.URL) != "" {
			addClip(label, firstNonEmpty(episode.Export.Video, episode.Export.URL), 0, 0)
		} else {
			if len(episode.Shots) == 0 {
				return nil, apperr.Conflict(label + "暂无可导入的视频")
			}
			for i, shot := range episode.Shots {
				if shot.Video == "" || shot.Duration <= 0 {
					return nil, apperr.Conflict(label + "的镜头视频尚未准备完毕")
				}
				addClip(fmt.Sprintf("%s · 镜头 %d", label, i+1), shot.Video, shot.SourceStart, shot.SourceStart+shot.Duration)
			}
		}
		if len(clips) > 40 {
			return nil, apperr.New("时间线最多放入 40 段视频，请减少分集或先导出单集成片")
		}
	}
	if len(want) != 0 {
		return nil, apperr.NotFound("部分分集已不存在，请刷新后重新选择")
	}
	key := sha256.Sum256(mustMarshal(keys))
	id := domain.EpisodeMergePrefix + hex.EncodeToString(key[:12])
	if existing := p.EpisodeMerges[id]; existing != nil {
		return existing, nil
	}
	board.Nodes = append(board.Nodes, domain.CanvasNode{ID: domain.EpisodeMergeTimelineID, Kind: "timeline", Title: "分集合并", Data: map[string]any{
		"tn": "remote-videoTimelineNode", "timelineAspect": p.Ratio, "timeline": map[string]any{"video": clips, "audio": []any{}},
	}})
	return &domain.EpisodeMerge{ID: id, Revision: 1, Board: board}, nil
}

func (h *ProjectHandler) GetEpisodeMerge(c *gin.Context) {
	p, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	draft := p.EpisodeMerges[c.Param("mergeId")]
	if draft == nil {
		apperr.Fail(c, apperr.NotFound("找不到合并草稿"))
		return
	}
	c.JSON(http.StatusOK, draft)
}

func (h *ProjectHandler) SaveEpisodeMerge(c *gin.Context) {
	var input struct {
		Revision int64         `json:"revision"`
		Board    domain.Canvas `json:"board"`
	}
	if c.ShouldBindJSON(&input) != nil {
		apperr.Fail(c, apperr.New("合并草稿格式无效"))
		return
	}
	output, err := h.repo.UpdateEpisodeMerge(c.Param("id"), middleware.UserID(c), func(p *domain.Project) (*domain.EpisodeMerge, error) {
		current := p.EpisodeMerges[c.Param("mergeId")]
		if p.Archived || p.CreationMode == "canvas" || current == nil {
			return nil, apperr.NotFound("找不到可编辑的合并草稿")
		}
		if current.Revision != input.Revision {
			return nil, apperr.Conflict("合并草稿已更新，请重新打开后再编辑")
		}
		board, err := canvas.Normalize(mustMarshal(input.Board), p, false)
		if err != nil {
			return nil, err
		}
		timeline := canvas.FindNode(board, domain.EpisodeMergeTimelineID)
		if timeline == nil || timeline.Kind != "timeline" || timeline.Data["timeline"] == nil {
			return nil, apperr.New("合并草稿缺少时间线")
		}
		for _, node := range board.Nodes {
			if node.ID != timeline.ID && node.Kind != "video" && node.Kind != "audio" {
				return nil, apperr.New("合并草稿只能包含视频、音频和时间线")
			}
		}
		for _, edge := range board.Edges {
			if edge.To != timeline.ID {
				return nil, apperr.New("素材只能连接到合并时间线")
			}
		}
		next := *current
		next.Board, next.Revision = board, current.Revision+1
		return &next, nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, output)
}
