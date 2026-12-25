package handler

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

// CanvasHandler 对应原 canvas-workspace.mjs / canvas-plan 路由。
type CanvasHandler struct {
	repo             *repo.ProjectRepo
	mediaDir         string
	ffmpeg           string
	ffprobe          string
	speechSeparation chan struct{}
}

func NewCanvasHandler(r *repo.ProjectRepo) *CanvasHandler {
	return &CanvasHandler{repo: r, speechSeparation: make(chan struct{}, 1)}
}

// SetMedia 注入媒体目录与 ffprobe，用于把画布节点的视频时长取成**真实时长**。
//
// 画布节点的 data.duration 是用户随手填的（默认 5 秒），和生成出来的视频实际
// 长度未必一致：填长了，第 4 阶段合成直接报「视频素材长度不足」；填短了，
// 视频被截掉一截 —— 两种都是用户完全看不懂的失败。加入镜头时探测一次最稳。
func (h *CanvasHandler) SetMedia(mediaDir, ffmpeg, ffprobe string) {
	h.mediaDir = mediaDir
	h.ffmpeg = ffmpeg
	h.ffprobe = ffprobe
}

// addCanvasItem 对应 canvas-workspace.mjs 的 addCanvasItem：
// 添加 note 引用的资产/镜头卡片，素材与卡片同事务提交。
func addCanvasItem(p *domain.Project, body map[string]any) (string, error) {
	var boardRaw json.RawMessage
	if b, ok := body["canvas"]; ok {
		boardRaw, _ = json.Marshal(b)
	} else {
		boardRaw, _ = json.Marshal(p.Canvas)
	}
	board, err := canvas.Normalize(boardRaw, p, false)
	if err != nil {
		return "", err
	}
	if len(board.Nodes) >= 120 {
		return "", apperr.New("最多 120 张卡片")
	}
	x := int(numOr(body["x"], 60))
	y := int(numOr(body["y"], 60))
	if x < 0 || x > 6000 {
		return "", apperr.New("横向位置无效")
	}
	if y < 0 || y > 6000 {
		return "", apperr.New("纵向位置无效")
	}
	sourceNoteID := strOf(body["sourceNoteId"])
	if body["sourceNoteId"] != nil {
		found := false
		for _, n := range board.Nodes {
			if n.ID == sourceNoteID && n.Type == "note" {
				found = true
				break
			}
		}
		if !found {
			return "", apperr.New("来源笔记不存在")
		}
		if len(board.Edges) >= 240 {
			return "", apperr.New("最多 240 条连线")
		}
	}
	var node domain.CanvasNode
	switch strOf(body["type"]) {
	case "asset":
		if len(p.Assets) >= 200 {
			return "", apperr.New("本剧最多 200 项资产")
		}
		asset, err := newAsset(body)
		if err != nil {
			return "", err
		}
		p.Assets = append(p.Assets, asset)
		if p.CreationMode == "canvas" {
			for i := range p.Episodes {
				p.Episodes[i].AssetIDs = append(p.Episodes[i].AssetIDs, asset.ID)
			}
		}
		node = domain.CanvasNode{ID: newID(), Type: "asset", Ref: asset.ID, X: x, Y: y}
	case "shot":
		episodeID := strOf(body["episodeId"])
		epIdx := -1
		for i := range p.Episodes {
			if p.Episodes[i].ID == episodeID {
				epIdx = i
				break
			}
		}
		if epIdx < 0 {
			return "", apperr.NotFound("请选择本项目的分集")
		}
		ep := &p.Episodes[epIdx]
		if p.CreationMode != "canvas" && !ep.AssetsConfirmed {
			return "", apperr.WithStatus(409, "请先确认本集资产")
		}
		if len(ep.Shots) >= 120 {
			return "", apperr.New("本集最多 120 个镜头")
		}
		desc, err := apperr.Text(strOf(body["description"]), "镜头描述", 4000, true)
		if err != nil {
			return "", err
		}
		dialogue, err := apperr.Text(strOf(body["dialogue"]), "对白", 1000, false)
		if err != nil {
			return "", err
		}
		camera, err := apperr.Text(orDefault(strOf(body["camera"]), "固定镜头"), "运镜", 100, true)
		if err != nil {
			return "", err
		}
		duration := int(numOr(body["duration"], 5))
		// 镜头时长是分镜计划值，不等于一次视频请求的时长；HappyWan 单次
		// 可生成 45 秒，旧版写死 30 会把合法的 31–45 秒镜头拦在新建阶段。
		// 真正能否生成由生成时的模型能力校验决定，这里只做 1–600 的兜底。
		if duration < 1 || duration > 600 {
			return "", apperr.New("镜头时长无效")
		}
		shot := domain.Shot{
			ID: newID(), Description: desc, Dialogue: dialogue, Camera: camera,
			Duration: float64(duration), Image: "", Video: "",
		}
		if ep.Generation != nil {
			gen := map[string]any{"mode": "auto", "audio": true}
			for k, v := range ep.Generation {
				gen[k] = v
			}
			shot.Generation = gen
		}
		ep.Shots = append(ep.Shots, shot)
		ep.Export = nil
		name, err := apperr.Text(strOf(body["name"]), "卡片名称", 100, false)
		if err != nil {
			return "", err
		}
		node = domain.CanvasNode{ID: newID(), Type: "shot", Ref: shot.ID, Title: name, X: x, Y: y}
	default:
		return "", apperr.New("画布素材类型无效")
	}
	board.Nodes = append(board.Nodes, node)
	if sourceNoteID != "" {
		board.Edges = append(board.Edges, domain.CanvasEdge{From: sourceNoteID, To: node.ID, Label: "创作来源"})
	}
	boardJSON, _ := json.Marshal(board)
	final, err := canvas.Normalize(boardJSON, p, false)
	if err != nil {
		return "", err
	}
	p.Canvas = &final
	return node.ID, nil
}

// AddItem POST /projects/:id/canvas-items —— 创建素材/镜头并加入画布。
func (h *CanvasHandler) AddItem(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	revision := int64(numOr(raw["revision"], 0))
	var nodeID string
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), revision, func(p *domain.Project) error {
		var err error
		nodeID, err = addCanvasItem(p, raw)
		return err
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"project": p, "nodeId": nodeID})
}

// ToShots POST /projects/:id/canvas-to-shots —— 把画布节点上的成品收进本集镜头。
//
// 为什么需要它：画布节点的产出**只写节点自己的 data**（videoUrl / imageUrl），
// 从不进 `episodes[].shots[]`；而合成成片（render）的输入恰好就是 shots。
// 于是「画布里做得再好，也导不出成片」——两套数据模型之间缺一条搬运通道。
//
// 这里只搬素材与提示词，不重跑模型、不计费：
//   - 前端在节点上点「加入镜头」，等于把这一格的结果固定成镜头；
//   - 一次可以传多个节点，按画布声明顺序追加，段与段的先后由用户自己排。
//
// 已经带 videoUrl 的节点才能加（画面为空时加进去，第 4 阶段合成会直接报
// 「请为每个镜头上传 MP4 视频」，用户只会更困惑）。
func (h *CanvasHandler) ToShots(c *gin.Context) {
	var body struct {
		Revision  int64    `json:"revision"`
		NodeIDs   []string `json:"nodeIds"`
		EpisodeID string   `json:"episodeId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if len(body.NodeIDs) == 0 {
		apperr.Fail(c, apperr.New("请选择要加入镜头的画布节点"))
		return
	}
	if len(body.NodeIDs) > 120 {
		apperr.Fail(c, apperr.New("一次最多加入 120 个节点"))
		return
	}
	var added, skipped int
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		if p.CreationMode != "canvas" {
			return apperr.WithStatus(409, "只有画布项目可以把画布节点加入镜头")
		}
		if p.Archived {
			return apperr.WithStatus(409, "项目已归档，请先恢复")
		}
		board := domain.Canvas{}
		if p.Canvas != nil {
			board = *p.Canvas
		}
		ep, err := pickEpisode(p, body.EpisodeID)
		if err != nil {
			return err
		}
		// 本集已有的素材：同一个画布节点点两次「加入镜头」，不该让同一段视频
		// 在成片里播两遍。按视频地址（其次图片地址）去重 —— 节点 id 会变
		// （用户复制节点、改提示词重跑），但同一个成品文件的地址不变。
		existing := map[string]bool{}
		for _, s := range ep.Shots {
			if s.Video != "" {
				existing["v:"+s.Video] = true
			}
			if s.Image != "" {
				existing["i:"+s.Image] = true
			}
		}
		for _, id := range body.NodeIDs {
			n := canvas.FindNode(board, id)
			if n == nil {
				return apperr.NotFound("画布节点不存在（可能已被删除）")
			}
			data := n.Data
			if data == nil {
				return apperr.New("节点「" + nodeLabel(n) + "」还没有产物，先运行它再加入镜头")
			}
			video := strOf(data["videoUrl"])
			image := strOf(data["imageUrl"])
			if video == "" && image == "" {
				return apperr.New("节点「" + nodeLabel(n) + "」还没有产物，先运行它再加入镜头")
			}
			if len(ep.Shots) >= 120 {
				return apperr.New("本集最多 120 个镜头")
			}
			// 已经在本集里了：跳过，但不算错误 —— 用户点「加入镜头」时
			// 往往选了一批节点，其中几个之前加过，整单报错会让他以为全失败了。
			if video != "" && existing["v:"+video] {
				skipped++
				continue
			}
			if video == "" && image != "" && existing["i:"+image] {
				skipped++
				continue
			}
			desc := strOf(data["prompt"])
			if desc == "" {
				desc = n.Title
			}
			desc, err = apperr.Text(desc, "镜头描述", 4000, true)
			if err != nil {
				return err
			}
			dur := math.Min(600, math.Max(1, numOr(data["duration"], 5)))
			// 有视频就以视频真实时长为准（见 SetMedia 的注释）。
			// 保留到毫秒：取整会把 5.088 秒截成 5.0，成片里每段都少几帧。
			// 超过 600 秒的部分不取（单集目标时长上限 600；HappyWan 45 秒要能原样保留）。
			if video != "" {
				if d := h.probeVideoSeconds(video); d > 0.2 {
					dur = math.Round(math.Min(d, 600)*1000) / 1000
				}
			}
			shot := domain.Shot{
				ID: newID(), Description: desc, Camera: "固定镜头",
				Duration: dur, VideoSource: "",
			}
			if video != "" {
				shot.Video = video
				shot.VideoSource = "live"
				existing["v:"+video] = true
			}
			if image != "" {
				shot.Image = image
				if video == "" {
					existing["i:"+image] = true
				}
			}
			// 配音节点单独加进来会把「没有画面」的镜头塞进 shots，
			// 合成时会直接失败；这里只接受有画面的节点（上面已经拦过）。
			ep.Shots = append(ep.Shots, shot)
			invalidateEpisode(ep)
			added++
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"project": p, "added": added, "skipped": skipped})
}

// probeVideoSeconds 读取视频真实时长；拿不到返回 -1（调用方保留节点自填的时长）。
func (h *CanvasHandler) probeVideoSeconds(videoURL string) float64 {
	if h.ffprobe == "" || h.mediaDir == "" {
		return -1
	}
	path, err := provider.MediaFile(videoURL, h.mediaDir)
	if err != nil || path == "" {
		return -1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return provider.ProbeDuration(ctx, h.ffprobe, path)
}

// pickEpisode 按 id 取分集；没给 id 时取第一集（画布项目创建时固定一集）。
func pickEpisode(p *domain.Project, id string) (*domain.Episode, error) {
	if len(p.Episodes) == 0 {
		return nil, apperr.NotFound("本项目还没有分集")
	}
	if id == "" {
		return &p.Episodes[0], nil
	}
	for i := range p.Episodes {
		if p.Episodes[i].ID == id {
			return &p.Episodes[i], nil
		}
	}
	return nil, apperr.NotFound("请选择本项目的分集")
}

func nodeLabel(n *domain.CanvasNode) string {
	if n.Title != "" {
		return n.Title
	}
	return n.Kind
}

// Plan POST /projects/:id/canvas-plan —— 规划画布批量执行。
func (h *CanvasHandler) Plan(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	p, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if int64(numOr(raw["revision"], 0)) != p.Revision {
		apperr.Fail(c, apperr.WithStatus(409, "项目已更新，请刷新后重试"))
		return
	}
	options, _ := raw["options"].(map[string]any)
	plan, err := canvas.PlanCanvas(p, options, p.Revision)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"revision":     p.Revision,
		"targets":      plan.Targets,
		"skipped":      plan.Skipped,
		"units":        plan.Units,
		"videoSeconds": plan.VideoSeconds,
		"options":      plan.Options,
		"quote":        gin.H{"required": false, "total": 0, "items": []any{}, "hash": "free"},
	})
}
