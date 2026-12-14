package handler

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
)

// SyncCovers POST /projects/:id/episodes/:eid/covers
//
// 给整集所有「有视频、但没有封面图」的镜头批量抽帧补封面。
//
// 【为什么需要这个接口】真实库里的分镜列表大面积没有封面：抽样 672 个镜头，
// 554 个既没有 image 也没有 generatedLastFrame，其中相当一部分**有视频**。
// 列表卡片上就是一片灰块，用户报成「帧图片没有显示」。
//
// 前端自己抽不了帧（小程序没有 ffmpeg，也不能对跨域视频做 canvas 抓帧），
// 后端已经有 captureFrame（ffmpeg 抓单帧），这里做成批量版：
//   - 封面来源优先级：image（分镜图）→ generatedLastFrame（尾帧）→ 从 video 抽第 1 秒
//   - 抽出来的帧写回 shot.generatedLastFrame 并落库，**只抽一次**，之后列表直接读
//   - 单次最多处理 limit 个镜头（默认 30），避免一集 200 镜时请求超时
//
// 幂等：已经有封面的镜头直接跳过，重复调用不会重复抽帧。
func (h *ShotHandler) SyncCovers(c *gin.Context) {
	owner := middleware.UserID(c)
	episodeID := c.Param("eid")

	h.captureMu.Lock()
	if h.captureOwner == owner {
		h.captureMu.Unlock()
		apperr.Fail(c, apperr.WithStatus(429, "正在抽取封面，请稍后再试"))
		return
	}
	h.captureOwner = owner
	h.captureMu.Unlock()
	defer func() {
		h.captureMu.Lock()
		h.captureOwner = ""
		h.captureMu.Unlock()
	}()

	var body struct {
		Limit int `json:"limit"`
	}
	_ = c.ShouldBindJSON(&body)
	limit := body.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 60 {
		limit = 60
	}

	current, err := h.repo.GetOwned(c.Param("id"), owner)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	e, err := episodeOf(current, episodeID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	// 先算出「哪些镜头要抽」，抽帧本身在事务外做（ffmpeg 是秒级阻塞，
	// 放进事务里会长时间持有行锁，别的写操作全被卡住）。
	type target struct {
		shotID string
		video  string
		url    string
	}
	var todo []target
	skipped := 0
	for i := range e.Shots {
		s := &e.Shots[i]
		if s.Image != "" || s.GeneratedLastFrame != "" {
			skipped++
			continue
		}
		if s.Video == "" && s.PreviewVideo == "" {
			// 连视频都没有：这一镜还没生成，抽不出东西，留给占位样式。
			skipped++
			continue
		}
		if len(todo) >= limit {
			break
		}
		vid := s.PreviewVideo
		if vid == "" {
			vid = s.Video
		}
		todo = append(todo, target{shotID: s.ID, video: vid})
	}

	if len(todo) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"project": current, "filled": 0, "skipped": skipped,
			"message": "没有需要补封面的镜头",
		})
		return
	}

	// 抽帧：失败就跳过这一镜，不能让一镜坏视频把整批拖死。
	filled := map[string]string{}
	failed := 0
	for _, t := range todo {
		if err := h.repo.RequireMedia(c.Request.Context(), owner, t.video); err != nil {
			failed++
			continue
		}
		// 统一抽第 1 秒：开头常有黑场/淡入，取 0 秒容易抽到纯黑。
		url, err := h.captureFrame(h.repo.TrackMedia(c.Request.Context(), owner), t.video, 1.0)
		if err != nil {
			failed++
			continue
		}
		filled[t.shotID] = url
	}

	if len(filled) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"project": current, "filled": 0, "skipped": skipped, "failed": failed,
			"message": "抽帧全部失败，请确认视频文件有效",
		})
		return
	}

	// 落库：写回 generatedLastFrame。
	//
	// 为什么不写 image：image 是「AI 生成的分镜图」，语义上属于另一条链路
	// （imageVersions / 重新生成分镜图都围绕它）。尾帧抽出来的图写进 image
	// 会污染「有没有跑过分镜图」这个判断。generatedLastFrame 本来就是
	// 「模型出的帧」，语义最贴合。
	p, err := h.repo.UpdateOwned(c.Param("id"), owner, current.Revision, func(p *domain.Project) error {
		ep, eerr := episodeOf(p, episodeID)
		if eerr != nil {
			return eerr
		}
		for i := range ep.Shots {
			u, ok := filled[ep.Shots[i].ID]
			if !ok {
				continue
			}
			ep.Shots[i].GeneratedLastFrame = u
		}
		return nil
	})
	if err != nil {
		// 落库失败要把刚抽出来的帧删掉，否则媒体目录会留下一堆孤儿文件。
		for _, u := range filled {
			_ = os.Remove(filepath.Join(h.mediaDir, u[len("/media/"):]))
		}
		apperr.Fail(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"project": p, "filled": len(filled), "skipped": skipped,
		"failed": failed, "remaining": len(todo) - len(filled),
	})
}

// 编译期断言：provider 包在这个文件里只用来取媒体本地路径（captureFrame 内部已用），
// 这里显式引用一次，避免 import 被 lint 判成未使用。
var _ = provider.MediaFile
