package handler

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/model"
)

// adminUserPage returns the page and page size for user sub-resource listings.
func adminUserPage(c *gin.Context, defaultSize, maxSize int) (int, int, int) {
	page := clampQueryInt(c.Query("page"), 1, 1, 1<<20)
	size := clampQueryInt(c.Query("pageSize"), defaultSize, 1, maxSize)
	return page, size, (page - 1) * size
}

func (h *AdminHandler) adminUser(c *gin.Context) (*model.User, bool) {
	var user model.User
	if err := h.db.Where("id = ?", c.Param("id")).First(&user).Error; err != nil {
		apperr.Fail(c, apperr.NotFound("用户不存在"))
		return nil, false
	}
	return &user, true
}

// UserDetail GET /admin/users/:id —— 用户资料、只读余额与各项数量。
func (h *AdminHandler) UserDetail(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	user, ok := h.adminUser(c)
	if !ok {
		return
	}
	var projects, jobs, works, followers, following, mediaBytes int64
	h.db.Model(&model.Project{}).Where("owner_id = ?", user.ID).Count(&projects)
	h.db.Model(&model.Job{}).Where("owner_id = ?", user.ID).Count(&jobs)
	h.db.Model(&model.GalleryWork{}).Where("owner_id = ?", user.ID).Count(&works)
	h.db.Model(&model.Follow{}).Where("followee_id = ?", user.ID).Count(&followers)
	h.db.Model(&model.Follow{}).Where("follower_id = ?", user.ID).Count(&following)
	h.db.Model(&model.MediaOwnership{}).Where("user_id = ?", user.ID).Select("COALESCE(SUM(bytes),0)").Scan(&mediaBytes)
	// 积分只读展示：本地批次余额仍然查出来，但共享钱包账号展示 Bonnie 实时余额。
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	var balance struct {
		Available int64 `json:"available"`
		Held      int64 `json:"held"`
	}
	h.db.Raw(`SELECT COALESCE(SUM(CASE WHEN expires_at>? THEN credits-spent-reserved-revoked ELSE 0 END),0) AS available,
		COALESCE(SUM(reserved),0) AS held FROM billing_lots WHERE user_id=?`, now, user.ID).Scan(&balance)
	credits := gin.H{
		"available": 0, "held": 0, "source": "bonnie",
		"localAvailable": balance.Available, "localHeld": balance.Held,
	}
	if !user.UsesBonnieWallet() {
		credits["error"] = "未关联 Bonnie 账号"
	} else if !h.points.Enabled() {
		credits["error"] = "Bonnie 共享积分未配置"
	} else if bonnieBalance, err := h.points.Balance(c.Request.Context(), *user.BonnieSub); err != nil {
		credits["error"] = "Bonnie 共享积分暂时不可用"
	} else {
		credits["available"] = bonnieBalance.Available
		credits["held"] = bonnieBalance.Frozen
	}
	c.JSON(http.StatusOK, gin.H{
		"user": gin.H{
			"id": user.ID, "username": user.Username, "displayName": user.DisplayName,
			"avatar": user.Avatar, "bio": user.Bio, "phone": user.Phone, "disabled": user.Disabled,
			"bonnieBound": user.BonnieSub != nil, "bonnieWallet": user.UsesBonnieWallet(),
			"isAdmin": h.auth.IsAdmin(user.ID), "isGuest": h.auth.IsGuestUser(user.ID),
			"createdAt": user.CreatedAt,
		},
		"stats": gin.H{
			"projects": projects, "jobs": jobs, "works": works,
			"followers": followers, "following": following, "mediaBytes": mediaBytes,
		},
		"credits":     credits,
		"modelAccess": h.modelAccess(user),
	})
}

func (h *AdminHandler) modelAccess(user *model.User) gin.H {
	if h.billing == nil || h.cfg() == nil {
		return nil
	}
	b := h.billing
	base := h.cfg()
	ent := b.EntitlementsOf(user)
	var membership map[string]any
	if err := b.Transaction(func(tx *sql.Tx) error {
		membership = b.store.MembershipState(tx, user.ID)
		return nil
	}); err != nil {
		return nil
	}
	var pricing map[string]any
	if ent.Source != "admin" && b.enabled && base.Mode == "live" {
		pricing = b.generationPricing(b.pricing.Load(), base)
	}
	story := generationConfig(base, ent, pricing, "story")
	canvas := generationConfig(base, ent, pricing, "canvas")
	storyOptions := billing.VideoOptions(pricing, ent, base, "story")
	canvasOptions := billing.VideoOptions(pricing, ent, base, "canvas")
	rows := []gin.H{}
	for _, model := range configuredModelIDs(base, "video") {
		resolutions := base.VideoModelResolutions(model)
		covered := slices.ContainsFunc(resolutions, ent.AllowsResolution)
		reason := ""
		switch {
		case len(resolutions) == 0:
			reason = "千影尚未适配"
		case !ent.AllowsVideoModel(model):
			reason = "当前套餐未授权"
		case !covered:
			reason = "超过套餐画质上限"
		case pricing != nil && len(storyOptions[model])+len(canvasOptions[model]) == 0:
			reason = "允许的清晰度尚未配置有效计价"
		}
		rows = append(rows, gin.H{
			"model": model, "story": append([]string{}, storyOptions[model]...),
			"canvas": append([]string{}, canvasOptions[model]...), "reason": reason,
		})
	}
	return gin.H{
		"source": ent.Source, "membership": membership, "maxResolution": ent.Features.MaxResolution,
		"storyText": story.TextModel, "storyImage": story.ImageModel, "speech": story.SpeechModel,
		"canvasText": canvas.TextModel, "canvasImage": canvas.ImageModel, "video": rows,
	}
}

// UserJobs GET /admin/users/:id/jobs —— 该用户的任务，按创建时间倒序分页。
func (h *AdminHandler) UserJobs(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if _, ok := h.adminUser(c); !ok {
		return
	}
	page, size, offset := adminUserPage(c, 20, 100)
	type row struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		Status       string `json:"status"`
		Progress     int    `json:"progress"`
		Error        string `json:"error"`
		ProjectTitle string `json:"projectTitle"`
		CreatedAt    string `json:"createdAt"`
		UpdatedAt    string `json:"updatedAt"`
	}
	rows := []row{}
	base := `FROM jobs j LEFT JOIN projects p ON p.id=j.project_id
		WHERE j.owner_id=?`
	var total int64
	if err := h.db.Raw("SELECT COUNT(*) "+base, c.Param("id")).Scan(&total).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取用户任务失败"))
		return
	}
	if err := h.db.Raw(`SELECT j.id, j.kind, j.status, j.progress, COALESCE(j.error,'') AS error,
		COALESCE(NULLIF(p.title,''), SUBSTRING(JSON_UNQUOTE(JSON_EXTRACT(p.data,'$.title')),1,80), '') AS project_title,
		DATE_FORMAT(j.created_at,'%Y-%m-%dT%H:%i:%s') AS created_at,
		DATE_FORMAT(j.updated_at,'%Y-%m-%dT%H:%i:%s') AS updated_at `+base+`
		ORDER BY j.created_at DESC LIMIT ? OFFSET ?`, c.Param("id"), size, offset).Scan(&rows).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取用户任务失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "page": page, "pageSize": size})
}

// UserProjects GET /admin/users/:id/projects —— 该用户的项目。
func (h *AdminHandler) UserProjects(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if _, ok := h.adminUser(c); !ok {
		return
	}
	page, size, offset := adminUserPage(c, 20, 100)
	type row struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		CreationMode string `json:"creationMode"`
		Archived     bool   `json:"archived"`
		CreatedAt    string `json:"createdAt"`
		UpdatedAt    string `json:"updatedAt"`
	}
	rows := []row{}
	base := `FROM projects p WHERE p.owner_id=?`
	var total int64
	if err := h.db.Raw("SELECT COUNT(*) "+base, c.Param("id")).Scan(&total).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取用户项目失败"))
		return
	}
	if err := h.db.Raw(`SELECT p.id,
		COALESCE(NULLIF(p.title,''), SUBSTRING(JSON_UNQUOTE(JSON_EXTRACT(p.data,'$.title')),1,120), '未命名项目') AS title,
		COALESCE(JSON_UNQUOTE(JSON_EXTRACT(p.data,'$.creationMode')),'') AS creation_mode,
		p.archived,
		DATE_FORMAT(p.created_at,'%Y-%m-%dT%H:%i:%s') AS created_at,
		DATE_FORMAT(p.updated_at,'%Y-%m-%dT%H:%i:%s') AS updated_at `+base+`
		ORDER BY p.updated_at DESC LIMIT ? OFFSET ?`, c.Param("id"), size, offset).Scan(&rows).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取用户项目失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "page": page, "pageSize": size})
}

// UserWorks GET /admin/users/:id/works —— 该用户在广场发布的作品。
func (h *AdminHandler) UserWorks(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if _, ok := h.adminUser(c); !ok {
		return
	}
	page, size, offset := adminUserPage(c, 20, 100)
	rows := []model.GalleryWork{}
	var total int64
	if err := h.db.Model(&model.GalleryWork{}).Where("owner_id = ?", c.Param("id")).Count(&total).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取用户作品失败"))
		return
	}
	if err := h.db.Where("owner_id = ?", c.Param("id")).
		Select(galleryDetailFields).
		Order("created_at DESC").Limit(size).Offset(offset).Find(&rows).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取用户作品失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "page": page, "pageSize": size})
}

func (h *AdminHandler) userFollowPage(c *gin.Context, column string) {
	page, size, offset := adminUserPage(c, 20, 100)
	type row struct {
		ID          string `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		CreatedAt   string `json:"createdAt"`
	}
	rows := []row{}
	var total int64
	if err := h.db.Model(&model.Follow{}).Where(column+" = ?", c.Param("id")).Count(&total).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取关注关系失败"))
		return
	}
	other := "followee_id"
	if column == "followee_id" {
		other = "follower_id"
	}
	if err := h.db.Raw(`SELECT u.id, u.username, u.display_name AS display_name,
		DATE_FORMAT(f.created_at,'%Y-%m-%dT%H:%i:%s') AS created_at
		FROM follows f JOIN users u ON u.id=f.`+other+`
		WHERE f.`+column+`=?
		ORDER BY f.created_at DESC LIMIT ? OFFSET ?`, c.Param("id"), size, offset).Scan(&rows).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(500, "读取关注关系失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "page": page, "pageSize": size})
}

// UserFollowing GET /admin/users/:id/following —— 该用户关注的人。
func (h *AdminHandler) UserFollowing(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if _, ok := h.adminUser(c); !ok {
		return
	}
	h.userFollowPage(c, "follower_id")
}

// UserFollowers GET /admin/users/:id/followers —— 关注该用户的人。
func (h *AdminHandler) UserFollowers(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if _, ok := h.adminUser(c); !ok {
		return
	}
	h.userFollowPage(c, "followee_id")
}
