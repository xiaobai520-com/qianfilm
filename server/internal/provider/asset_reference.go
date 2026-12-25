package provider

import "strings"

const (
	AssetReferenceOnly       = "reference-only"
	AssetReferenceWithPrompt = "reference-with-prompt"
)

// AssetVisualDescription reads the field shown in the asset editor's 形象描述 section.
func AssetVisualDescription(asset map[string]any, lookID string) string {
	if strOf(asset["kind"]) == "character" {
		description := strings.TrimSpace(strOf(findLookByID(asset, lookID)["description"]))
		if description != "" || lookID != "initial" {
			return description
		}
	}
	return strings.TrimSpace(strOf(asset["visualDescription"]))
}

func AssetReferencePrompt(asset map[string]any, lookID string, sceneGridCount int, mode, characterLayout, characterTemplate string) string {
	kind := strOf(asset["kind"])
	var framing string
	switch kind {
	case "character":
		if strings.TrimSpace(characterTemplate) != "" {
			// 模板自带构图要求（例如脸身分离、三视图不带头），不能再用内置版式覆盖。
			framing = "角色形象模板要求：" + strings.TrimSpace(characterTemplate)
		} else if characterLayout == "portrait" {
			framing = "横向 16:9 单幅角色全身图，只出现同一个角色一次；从头到脚完整呈现，不分格，不拼贴多个视角。"
		} else {
			framing = "横向 16:9 角色设定表，只有一行四格，依次是面部特写、正面全身、侧面全身、背面全身。三个全身视图从头到脚完整呈现，保持同一人、同一套造型和一致的比例。"
		}
	case "scene":
		framing = SceneViewPrompt(sceneGridCount)
	default:
		framing = "横向 16:9 道具三视图，只有一行三格，依次是同一道具的正面、侧面、背面。各格展示完整道具，结构、材质、颜色和比例一致，背景简洁，没有人物、手或无关道具。"
	}
	lines := []string{
		"根据唯一提供的参考图重新绘制。以图中主体的身份、主要特征、外观和画风为准，参考图中的多个格子只用于理解主体。",
		framing,
		"各视图属于同一主体。不要拼入参考图原件，不要添加文字、编号或水印。",
	}
	if mode == AssetReferenceWithPrompt {
		if description := AssetVisualDescription(asset, lookID); description != "" {
			lines = append(lines,
				"以参考图为主，并按下方形象描述补充或调整细节。人物身份和五官、场景空间结构、道具基本形状及整体画风均以参考图为准。描述未提到的部分沿用参考图。",
				"形象描述："+description,
			)
		}
	}
	return strings.Join(lines, "\n")
}
