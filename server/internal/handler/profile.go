package handler

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
)

// ProfileHandler 个人中心 + 关注关系。
//
// 和 AuthHandler 分开是因为职责不同：AuthHandler 管会话（登录/注册/改密），
// 这里管「人」的展示数据（统计、主页、关注）。两边共用 users 表，但读的东西不一样。
type ProfileHandler struct {
	db *gorm.DB
}

func NewProfileHandler(db *gorm.DB) *ProfileHandler { return &ProfileHandler{db: db} }

type profileUserView struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Avatar      string    `json:"avatar"`
	Bio         string    `json:"bio"`
	CreatedAt   time.Time `json:"createdAt"`
	// 手机号只在「自己的资料」里下发（打码形式）。别人的主页不需要、
	// 也不该看到手机号，所以 userView 不填这几个字段（omitempty 直接省略）。
	Phone       string `json:"phone,omitempty"`
	PhoneBound  bool   `json:"phoneBound,omitempty"`
	WechatBound bool   `json:"wechatBound,omitempty"`
}

type profileStats struct {
	Works     int64 `json:"works"`
	Likes     int64 `json:"likes"`
	Followers int64 `json:"followers"`
	Following int64 `json:"following"`
}

func (h *ProfileHandler) userView(u model.User) profileUserView {
	return profileUserView{
		ID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
		Avatar: u.Avatar, Bio: u.Bio, CreatedAt: u.CreatedAt,
	}
}

// selfView 自己的资料：额外带手机号绑定状态，供个人中心展示与绑定/换绑。
// 别人的主页仍走 userView，手机号不会外泄。
func (h *ProfileHandler) selfView(u model.User) profileUserView {
	v := h.userView(u)
	if u.Phone != "" {
		v.Phone = auth.MaskPhone(u.Phone)
		v.PhoneBound = true
	}
	v.WechatBound = u.WechatOpenID != ""
	return v
}

// stats 一次算完四个数。self=true 时「作品」把自己撤下的也算进来，
// 别人看你只算公开的 —— 否则「我的作品 6、广场里只有 3」会让人以为丢数据。
func (h *ProfileHandler) stats(userID string, self bool) profileStats {
	var s profileStats
	q := h.db.Model(&model.GalleryWork{}).Where("owner_id = ?", userID)
	if !self {
		q = q.Where("visibility = ?", "public")
	}
	q.Count(&s.Works)
	h.db.Model(&model.GalleryWork{}).Where("owner_id = ?", userID).
		Select("COALESCE(SUM(like_count),0)").Scan(&s.Likes)
	h.db.Model(&model.Follow{}).Where("followee_id = ?", userID).Count(&s.Followers)
	h.db.Model(&model.Follow{}).Where("follower_id = ?", userID).Count(&s.Following)
	return s
}

func (h *ProfileHandler) isFollowing(viewer, target string) bool {
	if viewer == "" || viewer == target {
		return false
	}
	var n int64
	h.db.Model(&model.Follow{}).
		Where("follower_id = ? AND followee_id = ?", viewer, target).Count(&n)
	return n > 0
}

// Me GET /profile —— 个人中心的编辑资料页
func (h *ProfileHandler) Me(c *gin.Context) {
	u := middleware.CurrentUser(c)
	if u == nil {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user":  h.selfView(*u),
		"stats": h.stats(u.ID, true),
	})
}

// User GET /users/:id —— 别人的公开主页（也为将来的「点头像进主页」留好接口）
func (h *ProfileHandler) User(c *gin.Context) {
	viewer := middleware.UserID(c)
	var u model.User
	if err := h.db.First(&u, "id = ?", c.Param("id")).Error; err != nil {
		apperr.Fail(c, apperr.NotFound("用户不存在"))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user":      h.userView(u),
		"stats":     h.stats(u.ID, u.ID == viewer),
		"mine":      u.ID == viewer,
		"following": h.isFollowing(viewer, u.ID),
	})
}

// Follow POST /users/:id/follow —— 幂等切换
func (h *ProfileHandler) Follow(c *gin.Context) {
	viewer := middleware.UserID(c)
	target := c.Param("id")
	if viewer == "" {
		apperr.Fail(c, apperr.Unauthorized("请先登录"))
		return
	}
	if target == viewer {
		apperr.Fail(c, apperr.New("不能关注自己"))
		return
	}
	var u model.User
	if err := h.db.First(&u, "id = ?", target).Error; err != nil {
		apperr.Fail(c, apperr.NotFound("用户不存在"))
		return
	}

	following := false
	err := h.db.Transaction(func(tx *gorm.DB) error {
		var row model.Follow
		err := tx.First(&row, "follower_id = ? AND followee_id = ?", viewer, target).Error
		switch {
		case err == nil:
			if e := tx.Delete(&model.Follow{}, "follower_id = ? AND followee_id = ?", viewer, target).Error; e != nil {
				return e
			}
			following = false
			return nil
		case err == gorm.ErrRecordNotFound:
			if e := tx.Create(&model.Follow{
				FollowerID: viewer, FolloweeID: target, CreatedAt: time.Now(),
			}).Error; e != nil {
				return e
			}
			following = true
			return nil
		default:
			return err
		}
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var followers int64
	h.db.Model(&model.Follow{}).Where("followee_id = ?", target).Count(&followers)
	c.JSON(http.StatusOK, gin.H{"following": following, "followers": followers})
}

// FollowingIDs GET /following/ids —— 前端批量判断「这些人我关注了没」
func (h *ProfileHandler) FollowingIDs(c *gin.Context) {
	viewer := middleware.UserID(c)
	ids := []string{}
	if viewer != "" {
		h.db.Model(&model.Follow{}).Where("follower_id = ?", viewer).Pluck("followee_id", &ids)
	}
	c.JSON(http.StatusOK, gin.H{"items": ids})
}
