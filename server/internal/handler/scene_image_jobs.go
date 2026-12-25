package handler

import (
	"gorm.io/gorm"

	"qianfilm/internal/domain"
	"qianfilm/internal/repo"
)

func requiresProjectSceneRule(project *domain.Project, kind string, input map[string]any) bool {
	if project == nil || !domain.IsOneClickCreationMode(project.CreationMode) {
		return false
	}
	if kind == "batch" {
		targets, _ := input["targets"].([]any)
		for _, raw := range targets {
			target, _ := raw.(map[string]any)
			if strOf(target["kind"]) == "image" && requiresProjectSceneRule(project, "image", target) {
				return true
			}
		}
		return false
	}
	if kind != "image" {
		return false
	}
	asset, err := assetOf(project, strOf(input["assetId"]))
	return err == nil && asset.Kind == "scene"
}

func guardProjectSceneImages(db *gorm.DB, project *domain.Project, kind string, input map[string]any) error {
	if !requiresProjectSceneRule(project, kind, input) {
		return nil
	}
	_, err := repo.RequireSceneImageRule(db, project.SceneImageTemplateID)
	return err
}
