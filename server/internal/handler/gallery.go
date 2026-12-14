package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
)

// GalleryHandler 广场：公开的成片 + 评论 + 点赞。
//
// 设计取舍：
//   - 发布是 **upsert**（同一 project+episode 只有一条），不是每次点「公开」都新增；
//   - 撤下只把 visibility 改成 private，不删数据，评论保留；
//   - 评论只有一层，不做盖楼（会连带引出通知、分页、连坐删除）；
//   - 点赞用复合主键去重表，LikeCount 只是展示用的冗余计数。
type GalleryHandler struct {
	db           *gorm.DB
	mediaDir     string
	coverDir     string
	ffmpeg       string
	coverWorkers chan struct{}
}

func NewGalleryHandler(db *gorm.DB, dataDir, mediaDir, ffmpeg string) *GalleryHandler {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	return &GalleryHandler{
		db: db, mediaDir: mediaDir, coverDir: filepath.Join(dataDir, "gallery-covers"),
		ffmpeg: ffmpeg, coverWorkers: make(chan struct{}, 2),
	}
}

type galleryWorkView struct {
	ID              string  `json:"id"`
	OwnerID         string  `json:"ownerId"`
	OwnerName       string  `json:"ownerName"`
	OwnerAvatar     string  `json:"ownerAvatar"`
	ProjectID       string  `json:"projectId"`
	EpisodeID       string  `json:"episodeId"`
	Title           string  `json:"title"`
	Description     string  `json:"description"`
	Script          string  `json:"script,omitempty"`
	ScriptPublished bool    `json:"scriptPublished,omitempty"`
	Cover           string  `json:"cover"`
	Video           string  `json:"video"`
	Duration        float64 `json:"duration"`
	Ratio           string  `json:"ratio"`
	Visibility      string  `json:"visibility"`
	LikeCount       int     `json:"likeCount"`
	CommentCount    int     `json:"commentCount"`
	Liked           bool    `json:"liked"`
	Mine            bool    `json:"mine"`
	// AuthorFollowed 当前用户是否关注了作者；作者本人恒为 false（不能关注自己）
	AuthorFollowed bool `json:"authorFollowed"`
	// 作者粉丝数 / 作品所属项目的分集与资产：详情页要展示这些。
	AuthorFollowers int                  `json:"authorFollowers"`
	Episodes        []galleryEpisodeView `json:"episodes,omitempty"`
	Assets          []galleryAssetView   `json:"assets,omitempty"`
	CreatedAt       time.Time            `json:"createdAt"`
	UpdatedAt       time.Time            `json:"updatedAt"`
}

// galleryEpisodeView 作品详情里的分集条目；workId 是该集已公开到广场的成片 id（没有则为空）。
type galleryEpisodeView struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Index    int     `json:"index"`
	Duration float64 `json:"duration"`
	WorkID   string  `json:"workId"`
}

// galleryAssetView 作品详情里的角色 / 场景卡片。
type galleryAssetView struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Image string `json:"image"`
}

type galleryCommentView struct {
	ID        string    `json:"id"`
	WorkID    string    `json:"workId"`
	OwnerID   string    `json:"ownerId"`
	OwnerName string    `json:"ownerName"`
	Content   string    `json:"content"`
	Mine      bool      `json:"mine"`
	CreatedAt time.Time `json:"createdAt"`
}

// views 批量补齐 liked / mine / authorFollowed —— 逐条查会在 feed 里打出 N+1 次 SQL。
func (h *GalleryHandler) views(viewer string, rows []model.GalleryWork) []galleryWorkView {
	out := make([]galleryWorkView, 0, len(rows))
	if len(rows) == 0 {
		return out
	}
	ids := make([]string, 0, len(rows))
	authors := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		ids = append(ids, r.ID)
		if r.OwnerID != viewer && !seen[r.OwnerID] {
			seen[r.OwnerID] = true
			authors = append(authors, r.OwnerID)
		}
	}
	liked := map[string]bool{}
	var likes []model.GalleryLike
	if viewer != "" {
		h.db.Where("user_id = ? AND work_id IN ?", viewer, ids).Find(&likes)
		for _, l := range likes {
			liked[l.WorkID] = true
		}
	}
	followed := map[string]bool{}
	if viewer != "" && len(authors) > 0 {
		var follows []model.Follow
		h.db.Where("follower_id = ? AND followee_id IN ?", viewer, authors).Find(&follows)
		for _, f := range follows {
			followed[f.FolloweeID] = true
		}
	}
	// 作者头像单独取一次：广场卡片要显示头像，从 GalleryWork 里拿不到
	avatars := map[string]string{}
	if len(authors) > 0 {
		var users []model.User
		h.db.Select("id", "avatar").Where("id IN ?", authors).Find(&users)
		for _, u := range users {
			avatars[u.ID] = u.Avatar
		}
	}
	for _, r := range rows {
		out = append(out, galleryWorkView{
			ID: r.ID, OwnerID: r.OwnerID, OwnerName: r.OwnerName, OwnerAvatar: avatars[r.OwnerID],
			ProjectID: r.ProjectID, EpisodeID: r.EpisodeID,
			Title: r.Title, Description: r.Description, Cover: r.Cover, Video: r.Video,
			ScriptPublished: r.ScriptPublished || strings.TrimSpace(r.Script) != "",
			Duration:        r.Duration, Ratio: r.Ratio, Visibility: r.Visibility,
			LikeCount: r.LikeCount, CommentCount: r.CommentCount,
			Liked: liked[r.ID], Mine: viewer != "" && r.OwnerID == viewer,
			AuthorFollowed: followed[r.OwnerID],
			CreatedAt:      r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
	}
	return out
}

func (h *GalleryHandler) one(viewer string, w model.GalleryWork) galleryWorkView {
	list := h.views(viewer, []model.GalleryWork{w})
	out := list[0]
	if w.Visibility == "public" || (viewer != "" && viewer == w.OwnerID) {
		out.Script = w.Script
		out.ScriptPublished = w.Script != ""
	}
	if out.Script == "" && viewer != "" && viewer == w.OwnerID && w.ProjectID != "" {
		out.Script, _ = h.episodeScript(w)
	}
	var followers int64
	h.db.Model(&model.Follow{}).Where("followee_id = ?", w.OwnerID).Count(&followers)
	out.AuthorFollowers = int(followers)
	if w.ProjectID != "" {
		h.fillProjectDetail(&out, w)
	}
	return out
}

// fillProjectDetail 把作品所属项目的分集和角色/场景填进详情。
// 只读取项目 JSON 里的展示字段，不返回剧本正文；公开作品也需要这些才能显示选集与资产。
func (h *GalleryHandler) fillProjectDetail(out *galleryWorkView, w model.GalleryWork) {
	var row model.Project
	if err := h.db.Select("data").Where("id = ? AND owner_id = ?", w.ProjectID, w.OwnerID).First(&row).Error; err != nil {
		return
	}
	var p domain.Project
	if err := json.Unmarshal([]byte(row.Data), &p); err != nil {
		return
	}

	// 每集可能已经公开成片；有 workId 的集在客户端可以直接切过去播放。
	workIDs := map[string]string{}
	var rows []model.GalleryWork
	h.db.Select("id", "episode_id").
		Where("project_id = ? AND owner_id = ? AND visibility = ?", w.ProjectID, w.OwnerID, "public").
		Find(&rows)
	for _, r := range rows {
		workIDs[r.EpisodeID] = r.ID
	}

	eps := make([]galleryEpisodeView, 0, len(p.Episodes))
	for i, e := range p.Episodes {
		var dur float64
		if e.Export != nil {
			dur = e.Export.Duration
		}
		eps = append(eps, galleryEpisodeView{
			ID: e.ID, Title: e.Title, Index: i + 1, Duration: dur, WorkID: workIDs[e.ID],
		})
	}
	out.Episodes = eps

	assets := make([]galleryAssetView, 0, len(p.Assets))
	for _, a := range p.Assets {
		if a.Kind != "character" && a.Kind != "scene" && a.Kind != "prop" {
			continue
		}
		assets = append(assets, galleryAssetView{ID: a.ID, Kind: a.Kind, Name: a.Name, Image: a.Image})
		if len(assets) >= 12 {
			break
		}
	}
	out.Assets = assets
}

func (h *GalleryHandler) episodeScript(w model.GalleryWork) (string, error) {
	var row model.Project
	if err := h.db.Select("data").Where("id = ? AND owner_id = ?", w.ProjectID, w.OwnerID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", apperr.NotFound("找不到作品对应的项目")
		}
		return "", err
	}
	var project domain.Project
	if err := json.Unmarshal([]byte(row.Data), &project); err != nil {
		return "", err
	}
	for _, episode := range project.Episodes {
		if episode.ID == w.EpisodeID {
			return strings.TrimSpace(episode.Script), nil
		}
	}
	return "", apperr.NotFound("找不到作品对应的分集")
}

func (h *GalleryHandler) publishingEpisode(tx *gorm.DB, owner, projectID, episodeID string) (*domain.Project, *domain.Episode, error) {
	if projectID == "" || episodeID == "" {
		return nil, nil, apperr.New("请选择要发布的项目和分集")
	}
	project, err := repo.NewProjectRepo(h.db).GetForUpdateOwned(tx, projectID, owner)
	if err != nil {
		return nil, nil, err
	}
	episode, err := episodeOf(project, episodeID)
	return project, episode, err
}

func validateGalleryMedia(tx *gorm.DB, owner, video, cover string, episode *domain.Episode) error {
	if episode.Export == nil || !strings.HasSuffix(video, ".mp4") ||
		(video != repo.MediaKey(episode.Export.URL) && video != repo.MediaKey(episode.Export.Video)) {
		return apperr.New("只能发布此分集已经合成的成片")
	}
	for _, key := range []string{video, cover} {
		if key == "" {
			continue
		}
		owns, err := repo.OwnsMedia(tx, owner, key)
		if err != nil {
			return err
		}
		if !owns {
			return apperr.NotFound("成片或封面素材不存在")
		}
	}
	return nil
}

func atoiOr(v string, def int) int {
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return def
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// load 取一条作品，并做「看得见」校验：
// 非作者只能读 public，作者自己什么状态都能读（用于「我的发布」回填）。
func (h *GalleryHandler) load(c *gin.Context, id string) (model.GalleryWork, bool) {
	var w model.GalleryWork
	if err := h.db.First(&w, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			apperr.Fail(c, apperr.NotFound("作品不存在或已下架"))
		} else {
			apperr.Fail(c, err)
		}
		return w, false
	}
	if w.Visibility != "public" && w.OwnerID != middleware.UserID(c) {
		apperr.Fail(c, apperr.NotFound("作品不存在或已下架"))
		return w, false
	}
	return w, true
}

// Feed GET /gallery?scope=mine|all&page=1&limit=24
func (h *GalleryHandler) Feed(c *gin.Context) {
	viewer := middleware.UserID(c)
	limit := clampInt(atoiOr(c.Query("limit"), 24), 1, 60)
	page := clampInt(atoiOr(c.Query("page"), 1), 1, 500)

	q := h.db.Model(&model.GalleryWork{})
	switch c.Query("scope") {
	case "mine":
		// 「我的发布」包含已撤下的，作者要能看到自己能重新公开什么
		q = q.Where("owner_id = ?", viewer)
	case "following":
		// 关注流：只看关注的人 + 只剩公开的
		q = q.Where("visibility = ?", "public").
			Where("owner_id IN (?)", h.db.Model(&model.Follow{}).
				Select("followee_id").Where("follower_id = ?", viewer))
	default:
		q = q.Where("visibility = ?", "public")
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	var rows []model.GalleryWork
	// Do not ship the full script body in feed cards; a boolean is enough for
	// the client to decide whether "remix from script" is available.
	if err := q.Select("id, owner_id, owner_name, project_id, episode_id, title, description, cover, video, duration, ratio, visibility, like_count, comment_count, created_at, updated_at, (script <> '') AS script_published").
		Order("created_at DESC").Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items": h.views(viewer, rows),
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

// Lookup GET /gallery/lookup?projectId=&episodeId=
// 导出面板用它判断「这一集公开过没有」，没有就返回 work=null（不是 404）。
func (h *GalleryHandler) Lookup(c *gin.Context) {
	viewer := middleware.UserID(c)
	pid := c.Query("projectId")
	eid := c.Query("episodeId")
	if pid == "" || eid == "" {
		c.JSON(http.StatusOK, gin.H{"work": nil})
		return
	}
	var w model.GalleryWork
	if err := h.db.Where("owner_id = ? AND project_id = ? AND episode_id = ?", viewer, pid, eid).
		First(&w).Error; err != nil {
		c.JSON(http.StatusOK, gin.H{"work": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"work": h.one(viewer, w)})
}

// Get GET /gallery/works/:id
func (h *GalleryHandler) Get(c *gin.Context) {
	w, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"work": h.one(middleware.UserID(c), w)})
}

type publishInput struct {
	ProjectID   string  `json:"projectId"`
	EpisodeID   string  `json:"episodeId"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	ShareScript *bool   `json:"shareScript"`
	Cover       string  `json:"cover"`
	Video       string  `json:"video"`
	Duration    float64 `json:"duration"`
	Ratio       string  `json:"ratio"`
	Visibility  string  `json:"visibility"`
}

// Publish POST /gallery/works
// 导出面板调用：visibility=public 即公开到广场；private 即撤下。
func (h *GalleryHandler) Publish(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	var in publishInput
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式无效"))
		return
	}

	title, err := apperr.Text(in.Title, "作品标题", 160, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	desc, err := apperr.Text(in.Description, "作品简介", 500, false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	video, err := apperr.Text(in.Video, "成片地址", 1024, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	cover, err := apperr.Text(in.Cover, "封面地址", 1024, false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	ratio, err := apperr.Text(in.Ratio, "画面比例", 16, false)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	visibility, err := apperr.Choice(in.Visibility, []string{"public", "private"}, "可见性")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	video = repo.MediaKey(video)
	if cover != "" {
		cover = repo.MediaKey(cover)
		if cover == "" {
			apperr.Fail(c, apperr.New("封面地址无效"))
			return
		}
	}
	if video == "" {
		apperr.Fail(c, apperr.New("成片地址无效"))
		return
	}

	var w model.GalleryWork
	err = h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		project, episode, err := h.publishingEpisode(tx, u.ID, in.ProjectID, in.EpisodeID)
		if err != nil {
			return err
		}
		if err := validateGalleryMedia(tx, u.ID, video, cover, episode); err != nil {
			return err
		}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_id = ? AND project_id = ? AND episode_id = ?", u.ID, in.ProjectID, in.EpisodeID).First(&w).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			w = model.GalleryWork{ID: newID(), OwnerID: u.ID, ProjectID: in.ProjectID, EpisodeID: in.EpisodeID, CreatedAt: time.Now()}
		} else if err != nil {
			return err
		}
		if in.ShareScript != nil {
			w.Script = ""
			if *in.ShareScript && visibility == "public" {
				w.Script = strings.TrimSpace(episode.Script)
				if w.Script == "" {
					return apperr.New("本集还没有剧本可公开")
				}
			}
		}
		w.OwnerName = u.DisplayName
		w.Title = title
		w.Description = desc
		w.Cover = cover
		w.Video = video
		w.Duration = episode.Export.Duration
		w.Ratio = orDefault(project.Ratio, ratio)
		w.Visibility = visibility
		return tx.Save(&w).Error
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"work": h.one(u.ID, w)})
}

type visibilityInput struct {
	Visibility string `json:"visibility"`
}

// SetVisibility POST /gallery/works/:id/visibility
func (h *GalleryHandler) SetVisibility(c *gin.Context) {
	viewer := middleware.UserID(c)
	w, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	if w.OwnerID != viewer {
		apperr.Fail(c, apperr.Forbidden("只能调整自己的作品"))
		return
	}
	var in visibilityInput
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式无效"))
		return
	}
	visibility, err := apperr.Choice(in.Visibility, []string{"public", "private"}, "可见性")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	err = h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var episode *domain.Episode
		if visibility == "public" {
			_, e, err := h.publishingEpisode(tx, viewer, w.ProjectID, w.EpisodeID)
			if err != nil {
				return err
			}
			episode = e
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&w, "id = ? AND owner_id = ?", w.ID, viewer).Error; err != nil {
			return err
		}
		if episode != nil {
			if err := validateGalleryMedia(tx, viewer, repo.MediaKey(w.Video), repo.MediaKey(w.Cover), episode); err != nil {
				return err
			}
		}
		w.Visibility = visibility
		return tx.Model(&w).Update("visibility", visibility).Error
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"work": h.one(viewer, w)})
}

// Remove POST /gallery/works/:id/remove —— 彻底删除（连带评论与点赞）
func (h *GalleryHandler) Remove(c *gin.Context) {
	viewer := middleware.UserID(c)
	w, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	if w.OwnerID != viewer {
		apperr.Fail(c, apperr.Forbidden("只能删除自己的作品"))
		return
	}
	err := h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("work_id = ?", w.ID).Delete(&model.GalleryComment{}).Error; err != nil {
			return err
		}
		if err := tx.Where("work_id = ?", w.ID).Delete(&model.GalleryLike{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.GalleryWork{}, "id = ?", w.ID).Error
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Comments GET /gallery/works/:id/comments
func (h *GalleryHandler) Comments(c *gin.Context) {
	viewer := middleware.UserID(c)
	w, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	var rows []model.GalleryComment
	if err := h.db.Where("work_id = ?", w.ID).Order("created_at ASC").Limit(300).Find(&rows).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]galleryCommentView, 0, len(rows))
	for _, r := range rows {
		out = append(out, galleryCommentView{
			ID: r.ID, WorkID: r.WorkID, OwnerID: r.OwnerID, OwnerName: r.OwnerName,
			Content: r.Content, Mine: r.OwnerID == viewer, CreatedAt: r.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

type commentInput struct {
	Content string `json:"content"`
}

// AddComment POST /gallery/works/:id/comments
func (h *GalleryHandler) AddComment(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	w, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	if w.Visibility != "public" {
		apperr.Fail(c, apperr.New("作品未公开，无法评论"))
		return
	}
	var in commentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式无效"))
		return
	}
	content, err := apperr.Text(in.Content, "评论内容", 500, true)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	row := model.GalleryComment{
		ID: newID(), WorkID: w.ID, OwnerID: u.ID, OwnerName: u.DisplayName,
		Content: content, CreatedAt: time.Now(),
	}
	err = h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return tx.Model(&model.GalleryWork{}).Where("id = ?", w.ID).
			UpdateColumn("comment_count", gorm.Expr("comment_count + 1")).Error
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"comment": galleryCommentView{
		ID: row.ID, WorkID: row.WorkID, OwnerID: row.OwnerID, OwnerName: row.OwnerName,
		Content: row.Content, Mine: true, CreatedAt: row.CreatedAt,
	}})
}

// RemoveComment POST /gallery/comments/:cid/remove
// 评论作者与作品作者都能删（后者用于清理自己作品下的骚扰评论）。
func (h *GalleryHandler) RemoveComment(c *gin.Context) {
	viewer := middleware.UserID(c)
	var row model.GalleryComment
	if err := h.db.First(&row, "id = ?", c.Param("cid")).Error; err != nil {
		apperr.Fail(c, apperr.NotFound("评论不存在"))
		return
	}
	allowed := row.OwnerID == viewer
	if !allowed {
		var w model.GalleryWork
		if err := h.db.First(&w, "id = ?", row.WorkID).Error; err == nil && w.OwnerID == viewer {
			allowed = true
		}
	}
	if !allowed {
		apperr.Fail(c, apperr.Forbidden("没有权限删除这条评论"))
		return
	}
	err := h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&model.GalleryComment{}, "id = ?", row.ID).Error; err != nil {
			return err
		}
		return tx.Model(&model.GalleryWork{}).Where("id = ?", row.WorkID).
			UpdateColumn("comment_count", gorm.Expr("CASE WHEN comment_count > 0 THEN comment_count - 1 ELSE 0 END")).Error
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Like POST /gallery/works/:id/like —— 幂等切换
func (h *GalleryHandler) Like(c *gin.Context) {
	viewer := middleware.UserID(c)
	w, ok := h.load(c, c.Param("id"))
	if !ok {
		return
	}
	if w.Visibility != "public" {
		apperr.Fail(c, apperr.New("作品未公开"))
		return
	}
	liked := false
	err := h.db.Transaction(func(tx *gorm.DB) error {
		var row model.GalleryLike
		err := tx.First(&row, "work_id = ? AND user_id = ?", w.ID, viewer).Error
		switch {
		case err == nil:
			if err := tx.Delete(&model.GalleryLike{}, "work_id = ? AND user_id = ?", w.ID, viewer).Error; err != nil {
				return err
			}
			liked = false
			return tx.Model(&model.GalleryWork{}).Where("id = ?", w.ID).
				UpdateColumn("like_count", gorm.Expr("CASE WHEN like_count > 0 THEN like_count - 1 ELSE 0 END")).Error
		case errors.Is(err, gorm.ErrRecordNotFound):
			if err := tx.Create(&model.GalleryLike{WorkID: w.ID, UserID: viewer, CreatedAt: time.Now()}).Error; err != nil {
				return err
			}
			liked = true
			return tx.Model(&model.GalleryWork{}).Where("id = ?", w.ID).
				UpdateColumn("like_count", gorm.Expr("like_count + 1")).Error
		default:
			return err
		}
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var fresh model.GalleryWork
	h.db.First(&fresh, "id = ?", w.ID)
	c.JSON(http.StatusOK, gin.H{
		"liked":     liked,
		"likeCount": fresh.LikeCount,
	})
}
