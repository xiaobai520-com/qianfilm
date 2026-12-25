package repo

import (
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
)

// RequireSceneImageRule reads the active admin template, never the project's saved label.
func RequireSceneImageRule(db *gorm.DB, id string) (model.CanvasTemplate, error) {
	var rule model.CanvasTemplate
	if db == nil {
		return rule, apperr.WithStatus(http.StatusServiceUnavailable, "场景生图规则暂不可读取")
	}
	query := db.Where("kind = ? AND enabled = ?", "scene-rule", true)
	if id != "" {
		query = query.Where("id = ?", id)
	}
	err := query.Take(&rule).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if id == "" {
			return rule, apperr.Conflict("后台没有配置可用的场景生图规则，暂不能生成场景图")
		}
		return rule, apperr.Conflict("当前场景生图规则已停用或删除，请到「图片设置」重新选择")
	}
	if err != nil {
		return rule, apperr.WithStatus(http.StatusServiceUnavailable, "场景生图规则暂不可读取")
	}
	if id == "" {
		return rule, apperr.Conflict("请先在「图片设置」选择场景生图规则，再生成场景图")
	}
	if !domain.ValidSceneGridCount(rule.SceneGridCount) || strings.TrimSpace(rule.Prompt) == "" {
		return rule, apperr.Conflict("当前场景生图规则的版式或提示词未配置完整，暂不能生成场景图")
	}
	return rule, nil
}
