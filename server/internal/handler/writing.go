package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/cache"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/repo"
	"qianfilm/internal/story"
)

// WritingHandler 对齐原 writing-store.mjs：小说库 + 创作模板 + 修订历史。
type WritingHandler struct {
	db       *gorm.DB
	projects *repo.ProjectRepo
}

func NewWritingHandler(db *gorm.DB, projects *repo.ProjectRepo) *WritingHandler {
	return &WritingHandler{db: db, projects: projects}
}

// ---------- 数据访问 ----------

func (h *WritingHandler) rows(userID, kind string) ([]story.Obj, error) {
	var list []model.WritingResource
	if err := h.db.Where("user_id = ? AND kind = ?", userID, kind).Find(&list).Error; err != nil {
		return nil, err
	}
	out := make([]story.Obj, 0, len(list))
	for _, r := range list {
		var o story.Obj
		if err := json.Unmarshal([]byte(r.Data), &o); err == nil {
			out = append(out, o)
		}
	}
	return out, nil
}

func (h *WritingHandler) get(userID, kind, id string) (story.Obj, error) {
	var r model.WritingResource
	if err := h.db.Where("user_id = ? AND kind = ? AND id = ?", userID, kind, id).First(&r).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.NotFound("创作资料不存在")
		}
		return nil, err
	}
	var o story.Obj
	if err := json.Unmarshal([]byte(r.Data), &o); err != nil {
		return nil, err
	}
	return o, nil
}

func (h *WritingHandler) quota(userID string, bytes, oldBytes int64) error {
	var mine, total int64
	h.db.Model(&model.WritingResource{}).Where("user_id = ?", userID).
		Select("COALESCE(SUM(LENGTH(data)),0)").Scan(&mine)
	h.db.Model(&model.WritingResource{}).Select("COALESCE(SUM(LENGTH(data)),0)").Scan(&total)
	if mine-oldBytes+bytes > 32*1024*1024 || total-oldBytes+bytes > 256*1024*1024 {
		return apperr.WithStatus(413, "小说与模板存储额度不足，请缩小本次导入")
	}
	return nil
}

func (h *WritingHandler) add(userID, kind string, item story.Obj) (story.Obj, error) {
	max := 100
	if kind == "books" {
		max = 20
	}
	existing, err := h.rows(userID, kind)
	if err != nil {
		return nil, err
	}
	if len(existing) >= max {
		if kind == "books" {
			return nil, apperr.WithStatus(409, "小说库最多保存 20 本")
		}
		return nil, apperr.WithStatus(409, "个人模板最多保存 100 个")
	}
	data, _ := json.Marshal(item)
	if err := h.quota(userID, int64(len(data)), 0); err != nil {
		return nil, err
	}
	row := model.WritingResource{ID: strOf(item["id"]), UserID: userID, Kind: kind, Data: string(data)}
	if err := h.db.Create(&row).Error; err != nil {
		return nil, err
	}
	return item, nil
}

func (h *WritingHandler) update(userID, kind, id string, revision int, change func(story.Obj) error) (story.Obj, error) {
	item, err := h.get(userID, kind, id)
	if err != nil {
		return nil, err
	}
	if int(numOr(item["revision"], 0)) != revision {
		return nil, apperr.WithStatus(409, "资料已更新，请刷新后再保存；当前操作未覆盖他人修改")
	}
	oldData, _ := json.Marshal(item)
	if err := change(item); err != nil {
		return nil, err
	}
	item["revision"] = revision + 1
	item["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
	newData, _ := json.Marshal(item)
	if err := h.quota(userID, int64(len(newData)), int64(len(oldData))); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	err = h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&model.WritingHistory{ResourceID: id, Version: revision, Data: string(oldData), CreatedAt: now}).Error; err != nil {
			return err
		}
		// 保留最近 5 次
		if err := tx.Exec("DELETE FROM writing_history WHERE resource_id = ? AND id NOT IN (SELECT id FROM (SELECT id FROM writing_history WHERE resource_id = ? ORDER BY id DESC LIMIT 5) t)", id, id).Error; err != nil {
			return err
		}
		return tx.Model(&model.WritingResource{}).Where("id = ?", id).Update("data", string(newData)).Error
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

func readBody(c *gin.Context) (story.Obj, error) {
	var body story.Obj
	if err := c.ShouldBindJSON(&body); err != nil {
		return nil, apperr.New("请求格式不正确")
	}
	return body, nil
}

// ---------- 小说库 ----------

func (h *WritingHandler) ListBooks(c *gin.Context) {
	rows, err := h.rows(middleware.UserID(c), "books")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]story.Obj, 0, len(rows))
	for _, b := range rows {
		out = append(out, story.BookSummary(b))
	}
	c.JSON(http.StatusOK, out)
}

func (h *WritingHandler) CreateBook(c *gin.Context) {
	body, err := readBody(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	book, err := story.NewBook(body, newID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	item, err := h.add(middleware.UserID(c), "books", book)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, item)
}

func (h *WritingHandler) GetBook(c *gin.Context) {
	book, err := h.get(middleware.UserID(c), "books", c.Param("id"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, book)
}

func (h *WritingHandler) PatchBook(c *gin.Context) {
	body, err := readBody(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	rev := int(numOr(body["revision"], 0))
	book, err := h.update(middleware.UserID(c), "books", c.Param("id"), rev, func(current story.Obj) error {
		return story.EditBook(current, body, newID)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, book)
}

// BookProject POST /writing/books/:id/project —— 所选章节创建项目。
func (h *WritingHandler) BookProject(c *gin.Context) {
	userID := middleware.UserID(c)
	id := c.Param("id")
	book, err := h.get(userID, "books", id)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	body, err := readBody(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if int(numOr(body["revision"], 0)) != int(numOr(book["revision"], 0)) {
		apperr.Fail(c, apperr.WithStatus(409, "章节已变化，请刷新后重新选择"))
		return
	}
	projObj, err := story.BookProject(book, body, newID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	raw, _ := json.Marshal(projObj)
	var p domain.Project
	if err := json.Unmarshal(raw, &p); err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := h.projects.Create(&p, userID); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, &p)
}

// ---------- 创作模板 ----------

func (h *WritingHandler) ListTemplates(c *gin.Context) {
	uid := middleware.UserID(c)
	// 内置模板是常量，用户自建模板很少变，属于典型热点只读资源。
	cachedJSON(c, "templates:"+uid+":list", cache.Long(), func() (any, error) {
		rows, err := h.rows(uid, "templates")
		if err != nil {
			return nil, err
		}
		out := story.BuiltinTemplates()
		for _, r := range rows {
			out = append(out, r)
		}
		return out, nil
	})
}

func (h *WritingHandler) CreateTemplate(c *gin.Context) {
	body, err := readBody(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	tpl, err := story.NewTemplate(body, newID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	item, err := h.add(middleware.UserID(c), "templates", tpl)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, item)
}

func (h *WritingHandler) GetTemplate(c *gin.Context) {
	id := c.Param("id")
	if len(id) > 8 && id[:8] == "builtin-" {
		for _, t := range story.BuiltinTemplates() {
			if tm, ok := t.(story.Obj); ok && strOf(tm["id"]) == id {
				c.JSON(http.StatusOK, tm)
				return
			}
		}
		apperr.Fail(c, apperr.NotFound("资料不存在"))
		return
	}
	tpl, err := h.get(middleware.UserID(c), "templates", id)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, tpl)
}

func (h *WritingHandler) PatchTemplate(c *gin.Context) {
	body, err := readBody(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	userID := middleware.UserID(c)
	id := c.Param("id")
	if len(id) > 8 && id[:8] == "builtin-" {
		apperr.Fail(c, apperr.WithStatus(409, "内置模板请先复制为个人模板"))
		return
	}
	rev := int(numOr(body["revision"], 0))
	tpl, err := h.update(userID, "templates", id, rev, func(current story.Obj) error {
		if strOf(body["action"]) == "archive" {
			archived, ok := body["archived"].(bool)
			if !ok {
				return apperr.New("归档状态无效")
			}
			current["archived"] = archived
			return nil
		}
		if b, _ := current["archived"].(bool); b {
			return apperr.New("请先恢复模板")
		}
		fresh, err := story.NewTemplate(mergeObj(current, body), newID)
		if err != nil {
			return err
		}
		for k := range fresh {
			current[k] = fresh[k]
		}
		current["id"] = id
		current["revision"] = rev
		current["createdAt"] = fresh["createdAt"]
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, tpl)
}

// ---------- 修订历史 ----------

func (h *WritingHandler) History(c *gin.Context, kind string) {
	if kind != "books" && kind != "templates" {
		apperr.Fail(c, apperr.NotFound("接口不存在"))
		return
	}
	id := c.Param("id")
	userID := middleware.UserID(c)
	// 属主校验：资源必须属于当前用户
	if _, err := h.get(userID, kind, id); err != nil {
		apperr.Fail(c, err)
		return
	}
	var hist []model.WritingHistory
	if err := h.db.Where("resource_id = ?", id).Order("id DESC").Find(&hist).Error; err != nil {
		apperr.Fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(hist))
	for _, row := range hist {
		out = append(out, gin.H{"version": row.Version, "created_at": row.CreatedAt})
	}
	c.JSON(http.StatusOK, out)
}

func (h *WritingHandler) Restore(c *gin.Context, kind string) {
	if kind != "books" && kind != "templates" {
		apperr.Fail(c, apperr.NotFound("接口不存在"))
		return
	}
	id := c.Param("id")
	body, err := readBody(c)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	version := int(numOr(body["version"], 0))
	var row model.WritingHistory
	if err := h.db.Where("resource_id = ? AND version = ?", id, version).Order("id DESC").First(&row).Error; err != nil {
		apperr.Fail(c, apperr.NotFound("历史版本不存在"))
		return
	}
	rev := int(numOr(body["revision"], 0))
	var old story.Obj
	if err := json.Unmarshal([]byte(row.Data), &old); err != nil {
		apperr.Fail(c, err)
		return
	}
	_, err = h.update(middleware.UserID(c), kind, id, rev, func(current story.Obj) error {
		for k, v := range old {
			current[k] = v
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// mergeObj 浅合并 current + body，用于模板编辑（body 覆盖 current）。
func mergeObj(current, body story.Obj) story.Obj {
	out := make(story.Obj, len(current)+len(body))
	for k, v := range current {
		out[k] = v
	}
	for k, v := range body {
		out[k] = v
	}
	return out
}
