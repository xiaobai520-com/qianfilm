package handler

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/render"
	"qianfilm/internal/storage"
)

func (h *ExportHandler) ExportSegment(c *gin.Context) {
	var in struct {
		Revision   int64 `json:"revision"`
		Resolution int   `json:"resolution"`
		Enhance    bool  `json:"enhance"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("分段导出参数不正确"))
		return
	}
	if in.Enhance {
		apperr.Fail(c, apperr.Conflict("请刷新页面后通过高清化任务提交"))
		return
	}
	p, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if in.Revision != p.Revision {
		apperr.Fail(c, apperr.Conflict("项目已有修改，请刷新后重新导出"))
		return
	}
	e, err := episodeOf(p, c.Param("eid"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	segment, number, err := segmentForExport(e, c.Param("segment"), in.Resolution)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	for _, shot := range e.Shots {
		if shot.Video != "" {
			if err := h.repo.RequireMedia(c.Request.Context(), middleware.UserID(c), shot.Video); err != nil {
				apperr.Fail(c, err)
				return
			}
		}
	}
	select {
	case h.segmentSlots <- struct{}{}:
		defer func() { <-h.segmentSlots }()
	default:
		apperr.Fail(c, apperr.WithStatus(http.StatusTooManyRequests, "当前正在处理其他分段，请稍后重试"))
		return
	}
	dir, err := os.MkdirTemp(mediaDir, "segment-export-")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "segment.mp4")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
	defer cancel()
	projectData, err := json.Marshal(map[string]any{"ratio": p.Ratio, "assets": p.Assets})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var renderProject map[string]any
	if err := json.Unmarshal(projectData, &renderProject); err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := render.RenderSegment(ctx, renderProject, segment, mediaDir, h.ffmpeg, h.ffprobe, path, false); err != nil {
		apperr.Fail(c, err)
		return
	}
	name := fmt.Sprintf("%s-分段%02d.mp4", exportBaseName(p, e.ID), number)
	c.Header("Content-Type", "video/mp4")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Disposition", contentDisposition("attachment", name))
	c.File(path)
}

func segmentForExport(episode *domain.Episode, id string, resolution int) (map[string]any, int, error) {
	for i, ids := range groupShotIDs(episode.Shots, episode.VideoSegments) {
		if ids[0] != id {
			continue
		}
		clip := *episode
		clip.Shots = nil
		var duration float64
		for _, id := range ids {
			shot, err := shotOf(episode, id)
			if err != nil || !provider.IsLocalMediaVideo(storage.Canonical(shot.Video)) || !(shot.Duration > 0) || shot.SourceStart < 0 {
				return nil, 0, apperr.New("请先为当前分段生成完整视频")
			}
			clip.Shots = append(clip.Shots, *shot)
			duration += shot.Duration
		}
		if math.IsNaN(duration) || duration <= 0 || duration > 60 {
			return nil, 0, apperr.New("单次处理的分段不得超过 60 秒")
		}
		data, err := json.Marshal(clip)
		if err != nil {
			return nil, 0, err
		}
		var segment map[string]any
		if err := json.Unmarshal(data, &segment); err != nil {
			return nil, 0, err
		}
		settings, _ := segment["delivery"].(map[string]any)
		if settings == nil {
			settings = map[string]any{}
		}
		// Episode-level tracks have coordinates relative to the full edit.
		delete(settings, "voice")
		delete(settings, "music")
		if resolution != 0 {
			settings["resolution"] = float64(resolution)
		}
		if _, err := render.DeliverySettings(settings); err != nil {
			return nil, 0, err
		}
		segment["delivery"] = settings
		return segment, i + 1, nil
	}
	return nil, 0, apperr.NotFound("视频分段不存在")
}

func (h *ExportHandler) exportSegmentSources(c *gin.Context, project *domain.Project, episodeID string) {
	e, err := episodeOf(project, episodeID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	type entry struct{ name, path string }
	var files []entry
	seen := map[string]bool{}
	for i, ids := range groupShotIDs(e.Shots, e.VideoSegments) {
		for j, id := range ids {
			shot, err := shotOf(e, id)
			if err != nil || shot.Video == "" {
				continue
			}
			key := storage.Canonical(shot.Video)
			if seen[key] {
				continue
			}
			if !provider.IsLocalMediaVideo(key) {
				apperr.Fail(c, apperr.New("包含无法下载的源视频"))
				return
			}
			if err := h.repo.RequireMedia(c.Request.Context(), middleware.UserID(c), key); err != nil {
				apperr.Fail(c, err)
				return
			}
			path, err := storage.LocalizeFile(c.Request.Context(), mediaDir, key)
			if err != nil {
				apperr.Fail(c, apperr.NotFound("源视频暂不可下载，请稍后重试"))
				return
			}
			files = append(files, entry{fmt.Sprintf("segment-%02d-shot-%02d.mp4", i+1, j+1), path})
			seen[key] = true
		}
	}
	if len(files) == 0 {
		apperr.Fail(c, apperr.New("本集还没有可下载的视频"))
		return
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Disposition", contentDispositionNamed("attachment", exportBaseName(project, episodeID)+"-原始视频.zip", "source-videos.zip"))
	archive := zip.NewWriter(c.Writer)
	defer archive.Close()
	for _, item := range files {
		file, err := os.Open(item.path)
		if err != nil {
			return
		}
		writer, err := archive.CreateHeader(&zip.FileHeader{Name: item.name, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(writer, file)
		}
		file.Close()
		if err != nil {
			return
		}
	}
}
