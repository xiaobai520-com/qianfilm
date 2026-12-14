package handler

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/recycle"
	"qianfilm/internal/repo"
)

// RecycleHandler 回收站：被「重新识别」替换掉的镜头 / 分段 / 视频 / 分镜图。
//
// 条目由 worker 在写回生成结果时**自动**产生（见 worker/recycle.go），
// 用户在这里查看、恢复、彻底删除；超过 60 天由后台定时任务清除。
type RecycleHandler struct {
	DB       *gorm.DB
	Projects *repo.ProjectRepo
}

func NewRecycleHandler(db *gorm.DB, projects *repo.ProjectRepo) *RecycleHandler {
	return &RecycleHandler{DB: db, Projects: projects}
}

// recycleView 列表条目。payload 不下发：一段 20 个镜头、每个带十几条版本记录，
// 列表一次几十条会把响应撑到几 MB，而列表页只需要标题、时间、还剩几天。
func recycleView(it model.RecycleItem, now time.Time) gin.H {
	return gin.H{
		"id":           it.ID,
		"projectId":    it.ProjectID,
		"projectTitle": it.ProjectTitle,
		"episodeId":    it.EpisodeID,
		"episodeTitle": it.EpisodeTitle,
		"kind":         it.Kind,
		"label":        it.Label,
		"size":         it.Size,
		"shotId":       it.ShotID,
		"mediaUrl":     it.MediaURL,
		"createdAt":    it.CreatedAt.UTC(),
		"expiresAt":    it.ExpiresAt.UTC(),
		"daysLeft":     recycle.DaysLeft(it.ExpiresAt, now),
	}
}

// List GET /recycle —— 当前账号的回收站条目（新的在前）。
func (h *RecycleHandler) List(c *gin.Context) {
	owner := middleware.UserID(c)
	limit := clampQueryInt(c.Query("limit"), 100, 1, 300)
	offset := clampQueryInt(c.Query("offset"), 0, 0, 1<<20)
	// 顺手清掉已过期条目：定时任务是兜底，用户打开页面时清一次更及时
	// （到期那天的条目不该还挂在这里）。
	_, _ = recycle.PurgeExpired(h.DB, time.Now())

	now := time.Now()
	var rows []model.RecycleItem
	q := h.DB.Model(&model.RecycleItem{}).Where("owner_id = ? AND expires_at > ?", owner, now)
	canvasKinds := []string{recycle.CanvasImage, recycle.CanvasVideo}
	if c.Query("scope") == "canvas" {
		q = q.Where("kind IN ?", canvasKinds)
	} else {
		q = q.Where("kind NOT IN ?", canvasKinds)
	}
	if project := c.Query("projectId"); project != "" {
		q = q.Where("project_id = ?", project)
	}
	if kind := c.Query("kind"); kind != "" {
		q = q.Where("kind = ?", kind)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := q.Omit("payload").Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, it := range rows {
		out = append(out, recycleView(it, now))
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"items": out, "total": total, "retentionDays": int(recycle.Retention.Hours() / 24)})
}

// ownItem 取一条属于当前账号的条目（别人的条目一律当不存在）。
func (h *RecycleHandler) ownItem(c *gin.Context) (*model.RecycleItem, bool) {
	var it model.RecycleItem
	err := h.DB.First(&it, "id = ? AND owner_id = ? AND expires_at > ?", c.Param("id"), middleware.UserID(c), time.Now()).Error
	if err != nil {
		apperr.Fail(c, apperr.NotFound("回收站条目不存在或已过期清除"))
		return nil, false
	}
	return &it, true
}

// Get GET /recycle/:id —— 条目详情（含完整快照，用于恢复前的预览）。
func (h *RecycleHandler) Get(c *gin.Context) {
	it, ok := h.ownItem(c)
	if !ok {
		return
	}
	view := recycleView(*it, time.Now())
	var payload any
	if it.Payload != "" {
		_ = json.Unmarshal([]byte(it.Payload), &payload)
	}
	view["payload"] = payload
	c.JSON(200, view)
}

// Delete DELETE /recycle/:id —— 彻底删除（不可恢复，含原视频引用）。
func (h *RecycleHandler) Delete(c *gin.Context) {
	it, ok := h.ownItem(c)
	if !ok {
		return
	}
	if err := h.DB.Delete(&model.RecycleItem{}, "id = ?", it.ID).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

// Clear DELETE /recycle —— 清空当前账号回收站。
func (h *RecycleHandler) Clear(c *gin.Context) {
	res := h.DB.Where("owner_id = ? AND kind NOT IN ?", middleware.UserID(c),
		[]string{recycle.CanvasImage, recycle.CanvasVideo}).Delete(&model.RecycleItem{})
	if res.Error != nil {
		apperr.Fail(c, res.Error)
		return
	}
	c.JSON(200, gin.H{"ok": true, "deleted": res.RowsAffected})
}

// Restore POST /recycle/:id/restore —— 把条目内容写回原来的项目 / 分集。
//
// 分两种：
//
//	segment / shot → 镜头对象原样插回本集（连同视频、分镜图、各版本、参考资产），
//	                 位置优先用原下标，越界就追加到末尾；
//	                 一起恢复时按批插入，整段重新成组，不会散成「一镜一段」。
//	video / image  → 按 shotId 把地址写回对应镜头。
//
// 多个 id（body.ids）一次性恢复是为了「同一段被拆成几条 shot 条目」的旧数据也能
// 一次拼回去：分两批插会把中间的镜头插到错误位置。
func (h *RecycleHandler) Restore(c *gin.Context) {
	owner := middleware.UserID(c)
	var body struct {
		IDs       []string `json:"ids"`
		ProjectID string   `json:"projectId"`
		Revision  int64    `json:"revision"`
	}
	_ = c.ShouldBindJSON(&body)

	ids := body.IDs
	if len(ids) == 0 {
		ids = []string{c.Param("id")}
	}
	var rows []model.RecycleItem
	if err := h.DB.Where("owner_id = ? AND id IN ? AND expires_at > ?", owner, ids, time.Now()).Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	if len(rows) == 0 {
		apperr.Fail(c, apperr.NotFound("回收站条目不存在或已过期清除"))
		return
	}
	for _, item := range rows {
		if !recycle.IsCanvasMedia(item.Kind) {
			continue
		}
		if len(ids) != 1 || body.ProjectID != item.ProjectID || body.Revision <= 0 {
			apperr.Fail(c, apperr.Conflict("请打开原画布后恢复这条历史素材"))
			return
		}
		project, nodeID, err := h.restoreCanvasMedia(owner, item.ProjectID, item.ID, body.Revision)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		c.JSON(200, gin.H{"ok": true, "restored": 1, "project": project, "nodeId": nodeID})
		return
	}

	// 按项目 + 分集归组：一次事务只处理一个分集，避免跨项目加锁顺序不定。
	type key struct{ project, episode string }
	byEpisode := map[key][]model.RecycleItem{}
	for _, it := range rows {
		k := key{it.ProjectID, it.EpisodeID}
		byEpisode[k] = append(byEpisode[k], it)
	}

	restored := 0
	var usedIDs []string
	for k, group := range byEpisode {
		okIDs, n, err := h.restoreGroup(owner, k.project, k.episode, group)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		restored += n
		usedIDs = append(usedIDs, okIDs...)
	}
	// 只删除「确实写回去了」的条目。目标镜头已被删掉的视频/分镜图条目要留下 ——
	// 悄悄删掉，用户看到的是「点了恢复，条目没了，东西也没回来」。
	if len(usedIDs) > 0 {
		_ = h.DB.Delete(&model.RecycleItem{}, "owner_id = ? AND id IN ?", owner, usedIDs).Error
	}
	c.JSON(200, gin.H{"ok": true, "restored": restored, "kept": len(rows) - len(usedIDs)})
}

// restoreGroup 在一个分集里恢复一组条目。
//
// 返回「确实恢复成功的条目 id」「写回的镜头个数」。逐条判定而不是整批算成功，
// 是为了让「这条恢复不了」的条目继续留在回收站里（用户还能看到、还能彻底删），
// 而不是点了恢复就凭空消失。
func (h *RecycleHandler) restoreGroup(owner, projectID, episodeID string, items []model.RecycleItem) ([]string, int, error) {
	// 镜头类：按原下标排序后一起插入，位置才不会被彼此挤歪。
	var shotItems []model.RecycleItem
	media := map[string][]mediaRefPayload{}
	var mediaItems []model.RecycleItem

	for _, it := range items {
		switch it.Kind {
		case "segment", "shot":
			shotItems = append(shotItems, it)
		case "video", "image":
			var refs []mediaRefPayload
			if err := json.Unmarshal([]byte(it.Payload), &refs); err != nil {
				continue
			}
			media[it.Kind] = append(media[it.Kind], refs...)
			mediaItems = append(mediaItems, it)
		}
	}
	sort.SliceStable(shotItems, func(i, j int) bool { return shotItems[i].Position < shotItems[j].Position })

	// 先把快照解析成 domain.Shot，解析失败（老数据/脏数据）直接跳过该条。
	var toInsert []domain.Shot
	for _, it := range shotItems {
		var raws []domain.Shot
		if err := json.Unmarshal([]byte(it.Payload), &raws); err != nil {
			continue
		}
		toInsert = append(toInsert, raws...)
	}

	var updated *domain.Project
	_, err := h.Projects.UpdateOwned(projectID, owner, 0, func(p *domain.Project) error {
		ep, err := episodeOf(p, episodeID)
		if err != nil {
			return apperr.WithStatus(409, "原分集已被删除，无法恢复（可先在回收站里彻底删除）")
		}

		// 1) 视频 / 分镜图：按 shotId 写回。
		for _, ref := range media["video"] {
			if sh, err := shotOf(ep, ref.ShotID); err == nil {
				sh.Video = ref.URL
				sh.VideoSource = "live"
			}
		}
		for _, ref := range media["image"] {
			if sh, err := shotOf(ep, ref.ShotID); err == nil {
				sh.Image = ref.URL
			}
		}

		// 2) 镜头：过滤掉本集已存在的同 id，再按批插入并重算分段。
		if len(toInsert) > 0 {
			existing := make(map[string]bool, len(ep.Shots))
			for _, s := range ep.Shots {
				existing[s.ID] = true
			}
			insert := make([]domain.Shot, 0, len(toInsert))
			ids := make([]string, 0, len(toInsert))
			for _, s := range toInsert {
				if s.ID == "" || existing[s.ID] {
					continue
				}
				existing[s.ID] = true
				insert = append(insert, s)
				ids = append(ids, s.ID)
			}
			if len(insert) > 0 {
				if len(ep.Shots)+len(insert) > 120 {
					return apperr.WithStatus(422, "本集镜头已满 120 个，恢复后会超限；请先删除部分镜头")
				}
				position := shotItems[0].Position
				if position < 0 || position > len(ep.Shots) {
					position = len(ep.Shots)
				}
				ep.VideoSegments = insertShotsIntoSegments(ep.Shots, ep.VideoSegments, ids, position, true)
				if position >= len(ep.Shots) {
					ep.Shots = append(ep.Shots, insert...)
				} else {
					out := make([]domain.Shot, 0, len(ep.Shots)+len(insert))
					out = append(out, ep.Shots[:position]...)
					out = append(out, insert...)
					out = append(out, ep.Shots[position:]...)
					ep.Shots = out
				}
				for i := range ep.Shots {
					ep.Shots[i].Index = i
				}
				invalidateEpisode(ep)
			}
		}
		updated = p
		return nil
	})
	if err != nil {
		return nil, 0, err
	}

	// 事务提交后按项目实际内容回判每条是否真的恢复成功。
	var ep *domain.Episode
	if updated != nil {
		ep, _ = episodeOf(updated, episodeID)
	}
	if ep == nil {
		return nil, 0, nil
	}
	has := make(map[string]bool, len(ep.Shots))
	for _, s := range ep.Shots {
		has[s.ID] = true
	}
	var okIDs []string
	written := 0
	for _, it := range shotItems {
		var raws []domain.Shot
		if json.Unmarshal([]byte(it.Payload), &raws) != nil || len(raws) == 0 {
			continue
		}
		all := true
		for _, s := range raws {
			if !has[s.ID] {
				all = false
				break
			}
		}
		if all {
			okIDs = append(okIDs, it.ID)
			written += len(raws)
		}
	}
	for _, it := range mediaItems {
		var refs []mediaRefPayload
		if json.Unmarshal([]byte(it.Payload), &refs) != nil || len(refs) == 0 {
			continue
		}
		all := true
		for _, ref := range refs {
			if !has[ref.ShotID] {
				all = false
				break
			}
		}
		if all {
			okIDs = append(okIDs, it.ID)
			written++
		}
	}
	return okIDs, written, nil
}

// mediaRefPayload 与 worker/mediaRef 同构（视频/分镜图快照里的一项）。
type mediaRefPayload struct {
	ShotID string `json:"shotId"`
	URL    string `json:"url"`
}
