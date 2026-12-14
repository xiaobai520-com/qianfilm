package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
)

// The old synchronous endpoint remains as an upgrade message for cached clients.
func (h *LibraryHandler) DesignVoice(c *gin.Context) {
	apperr.Fail(c, apperr.WithStatus(http.StatusGone, "请刷新页面，通过角色编辑中的 AI 生成音色提交积分任务"))
}

// VoiceHistory GET /api/assets/:id/voice-history
//
// 返回该角色最近 12 次保存过的音色快照，让用户能一键回滚到之前试过的嗓子。
// 对齐 Tago 的 /characters/{id}/voice-history 语义。
func (h *LibraryHandler) VoiceHistory(c *gin.Context) {
	userID := middleware.UserID(c)
	assetID := c.Param("id")

	asset, _, err := h.ownedAsset(userID, assetID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if asset.Kind != "character" {
		apperr.Fail(c, apperr.New("仅角色有音色历史"))
		return
	}
	hist := asset.VoiceHistory
	if hist == nil {
		hist = []domain.VoiceHistoryEntry{}
	}
	c.JSON(http.StatusOK, gin.H{"history": hist})
}

// UseVoiceHistory POST /api/assets/:id/voice-history/:hid
//
// 把历史中某条快照设为当前音色（写库），相当于一键回滚。
// 对齐 Tago 的 /characters/{id}/voice-history/{id}/use。
func (h *LibraryHandler) UseVoiceHistory(c *gin.Context) {
	userID := middleware.UserID(c)
	assetID := c.Param("id")
	hid := c.Param("hid")

	asset, projectID, err := h.ownedAsset(userID, assetID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if asset.Kind != "character" {
		apperr.Fail(c, apperr.New("仅角色可回滚音色"))
		return
	}

	// 找到目标历史条目。
	var entry *domain.VoiceHistoryEntry
	for i := range asset.VoiceHistory {
		if asset.VoiceHistory[i].ID == hid {
			entry = &asset.VoiceHistory[i]
			break
		}
	}
	if entry == nil {
		apperr.Fail(c, apperr.NotFound("历史记录不存在"))
		return
	}

	// 把快照里的 voice 转成 JSON 再走 voiceSettings 归一化，确保字段一致。
	voiceRaw, _ := json.Marshal(entry.Voice)
	var sv map[string]any
	if err := json.Unmarshal(voiceRaw, &sv); err != nil || sv == nil {
		apperr.Fail(c, apperr.New("历史音色数据损坏"))
		return
	}
	normalized, err := voiceSettings(sv)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	// 复用 applyAssetPatch：用回滚操作推入新的历史条目（source="rollback"）。
	patchRaw := map[string]json.RawMessage{}
	speechJSON, _ := json.Marshal(normalized)
	patchRaw["speechVoice"] = speechJSON
	patchRaw["voiceSource"] = []byte(`"rollback"`)

	if projectID == "" {
		// 全局库资产
		var row model.Library
		if err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&row).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
		var a domain.Asset
		if err := json.Unmarshal([]byte(row.Data), &a); err != nil {
			apperr.Fail(c, apperr.New("资产数据损坏"))
			return
		}
		if err := applyAssetPatch(&a, patchRaw); err != nil {
			apperr.Fail(c, err)
			return
		}
		data, _ := json.Marshal(a)
		row.Data = string(data)
		row.UpdatedAt = time.Now()
		if err := h.db.Save(&row).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"asset": a})
		return
	}

	// 项目内资产
	var patched domain.Asset
	_, err = h.projects.UpdateOwned(projectID, userID, 0, func(p *domain.Project) error {
		a, err := assetOf(p, assetID)
		if err != nil {
			return err
		}
		if err := applyAssetPatch(a, patchRaw); err != nil {
			return err
		}
		patched = *a
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"asset": patched, "projectId": projectID})
}

// ownedAsset 在用户名下找资产：先全局库，再项目资产。
// 第二个返回值是资产所在的项目 id（全局库资产为空串）。
func (h *LibraryHandler) ownedAsset(userID, assetID string) (*domain.Asset, string, error) {
	var row model.Library
	err := h.db.Where("id = ? AND owner_id = ?", assetID, userID).First(&row).Error
	switch {
	case err == nil:
		var a domain.Asset
		if err := json.Unmarshal([]byte(row.Data), &a); err != nil {
			return nil, "", apperr.New("资产数据损坏")
		}
		return &a, "", nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		var rows []model.Project
		if err := h.db.Where("owner_id = ? AND data LIKE ?", userID, "%"+assetID+"%").
			Select("id").Find(&rows).Error; err != nil {
			return nil, "", err
		}
		for _, r := range rows {
			p, err := h.projects.Get(r.ID)
			if err != nil {
				continue
			}
			for i := range p.Assets {
				if p.Assets[i].ID == assetID {
					a := p.Assets[i]
					return &a, p.ID, nil
				}
			}
		}
		return nil, "", apperr.NotFound("资产不存在")
	default:
		return nil, "", err
	}
}
