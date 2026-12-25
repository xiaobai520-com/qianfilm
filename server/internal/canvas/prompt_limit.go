package canvas

import (
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
)

const PromptLimitExceeded = "CANVAS_PROMPT_LIMIT_EXCEEDED"

// CheckPromptLimit counts the text shown in the node's prompt editor, not upstream
// content or the instructions appended for the selected character template.
func CheckPromptLimit(project *domain.Project, nodeID string, limit int) error {
	if limit <= 0 || project == nil || project.Canvas == nil {
		return nil
	}
	node := FindNode(*project.Canvas, nodeID)
	if node == nil || node.Kind == "shot-breakdown" {
		return nil // No editable prompt on a shot-breakdown node.
	}
	prompt, _ := node.Data["prompt"].(string)
	if TaskKindOf(node.Kind) == "image" {
		spec := specOf(*node, "image")
		if spec.ImageUpscale || spec.ImageReferenceRequired {
			return nil // These image tools build their own prompt instead of using the node editor.
		}
		template, _ := node.Data["characterTemplate"].(map[string]any)
		suffix, _ := template["prompt"].(string)
		if suffix != "" {
			if text, ok := strings.CutSuffix(strings.TrimRightFunc(prompt, unicode.IsSpace), suffix); ok {
				prompt = strings.TrimSuffix(text, "\n")
			}
		}
	}
	if count := utf8.RuneCountInString(prompt); count > limit {
		return apperr.WithCode(http.StatusConflict, PromptLimitExceeded,
			fmt.Sprintf("节点「%s」输入了 %d 字，超过 %d 字上限，请缩短后再生成", orStr(node.Title, node.ID), count, limit))
	}
	return nil
}
