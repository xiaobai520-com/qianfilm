package provider

import (
	"slices"
	"strings"

	"qianfilm/internal/apperr"
)

// WorkspaceModelPolicy controls model use; upstream connections stay site-wide.
// Empty fields inherit the site's model selection and defaults.
type WorkspaceModelPolicy struct {
	Model  string
	Models []string
}

var workspaceModelKinds = []string{"text", "image", "video", "speech"}

func (cfg *Config) WorkspaceModelPolicy(workspace, kind string) WorkspaceModelPolicy {
	if workspace != "canvas" {
		workspace = "story"
	}
	return cfg.WorkspaceModels[workspace][kind]
}

func (policy WorkspaceModelPolicy) Configured() bool {
	return policy.Model != "" || len(policy.Models) > 0
}

func workspaceModelsMap(policies map[string]WorkspaceModelPolicy) map[string]any {
	data := map[string]any{}
	for _, kind := range workspaceModelKinds {
		if policy, exists := policies[kind]; exists {
			data[kind] = map[string]any{"model": policy.Model, "models": append([]string{}, policy.Models...)}
		}
	}
	return data
}

func parseWorkspaceModels(raw any) (map[string]WorkspaceModelPolicy, error) {
	data, ok := raw.(map[string]any)
	if !ok {
		return nil, apperr.New("工作区模型配置格式不正确")
	}
	policies := map[string]WorkspaceModelPolicy{}
	for _, kind := range workspaceModelKinds {
		value, exists := data[kind]
		if !exists {
			continue
		}
		fields, ok := value.(map[string]any)
		if !ok {
			return nil, apperr.New("工作区模型配置格式不正确")
		}
		model, isString := fields["model"].(string)
		if fields["model"] != nil && !isString {
			return nil, apperr.New("工作区默认模型无效")
		}
		model = strings.TrimSpace(model)
		var models []string
		switch list := fields["models"].(type) {
		case []string:
			models = slices.Clone(list)
		case []any:
			for _, item := range list {
				id, ok := item.(string)
				if !ok {
					return nil, apperr.New("工作区模型列表无效")
				}
				models = append(models, id)
			}
		case nil:
		default:
			return nil, apperr.New("工作区模型列表无效")
		}
		var cleaned []string
		for _, value := range models {
			id := strings.TrimSpace(value)
			if id == "" || len([]rune(id)) > 120 {
				return nil, apperr.New("工作区模型名称无效")
			}
			if !slices.Contains(cleaned, id) {
				cleaned = append(cleaned, id)
			}
		}
		if len([]rune(model)) > 120 || len(cleaned) > 100 || (model != "" && len(cleaned) > 0 && !slices.Contains(cleaned, model)) {
			return nil, apperr.New("每类最多选择 100 个模型，默认模型须在本模式的可用列表内")
		}
		policies[kind] = WorkspaceModelPolicy{Model: model, Models: cleaned}
	}
	return policies, nil
}
