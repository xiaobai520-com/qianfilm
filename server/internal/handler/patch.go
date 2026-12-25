package handler

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
)

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// applyPatch 把局部字段合并进项目。
// 原项目是前端把整个项目对象 PATCH 回来，这里支持部分字段，
// 避免大项目每次保存都要传输几百 KB 的 JSON。
func applyPatch(p *domain.Project, raw json.RawMessage) error {
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(raw, &patch); err != nil {
		return err
	}
	for key, val := range patch {
		switch key {
		case "id", "revision", "createdAt":
			// 不可被客户端覆盖
			continue
		}
		body, _ := json.Marshal(val)
		switch key {
		case "title":
			json.Unmarshal(body, &p.Title)
		case "coverImage":
			var cover string
			if json.Unmarshal(body, &cover) != nil {
				return apperr.New("项目封面地址无效")
			}
			cover = strings.TrimSpace(cover)
			if len(cover) > 1024 {
				return apperr.New("项目封面地址过长")
			}
			p.CoverImage = cover
		case "prompt":
			json.Unmarshal(body, &p.Prompt)
		case "style":
			json.Unmarshal(body, &p.Style)
		case "textModel":
			if p.CreationMode == "canvas" {
				continue
			}
			var model string
			if err := json.Unmarshal(body, &model); err != nil {
				return apperr.New("文本模型无效")
			}
			model, err := apperr.Text(model, "文本模型", 100, false)
			if err != nil {
				return err
			}
			p.TextModel = model
		case "imageModel":
			if p.CreationMode == "canvas" {
				continue
			}
			var model string
			if err := json.Unmarshal(body, &model); err != nil {
				return apperr.New("图片模型无效")
			}
			model, err := apperr.Text(model, "图片模型", 100, false)
			if err != nil {
				return err
			}
			p.ImageModel = model
		case "sceneGridCount":
			if p.Archived {
				return apperr.Conflict("项目已归档，请先恢复后编辑。")
			}
			var count int
			if json.Unmarshal(body, &count) != nil || !domain.ValidSceneGridCount(count) {
				return apperr.New("场景生图规则只能选择默认图、6 宫格、9 宫格或 12 宫格")
			}
			p.SceneGridCount = count
		case "characterTemplateId":
			if p.Archived || p.CreationMode == "canvas" {
				return apperr.Conflict("当前项目不可更改形象模板")
			}
			var id string
			if json.Unmarshal(body, &id) != nil || len(id) > 36 {
				return apperr.New("形象模板无效")
			}
			p.CharacterTemplateID = strings.TrimSpace(id)
			p.CharacterTemplateName, p.CharacterTemplatePrompt = "", ""
		case "sceneImageTemplateId":
			if p.Archived || p.CreationMode == "canvas" {
				return apperr.Conflict("当前项目不可更改场景生图规则")
			}
			var id string
			if json.Unmarshal(body, &id) != nil || len(id) > 36 {
				return apperr.New("场景生图规则无效")
			}
			p.SceneImageTemplateID = strings.TrimSpace(id)
			p.SceneImageTemplateName = ""
		case "language":
			json.Unmarshal(body, &p.Language)
		case "ratio":
			json.Unmarshal(body, &p.Ratio)
		case "duration":
			json.Unmarshal(body, &p.Duration)
		case "episodeCount":
			json.Unmarshal(body, &p.EpisodeCount)
		case "outline":
			json.Unmarshal(body, &p.Outline)
		case "outlineConfirmed":
			json.Unmarshal(body, &p.OutlineConfirmed)
		case "archived":
			json.Unmarshal(body, &p.Archived)
		case "episodes":
			var episodes []domain.Episode
			if err := json.Unmarshal(val, &episodes); err != nil {
				return apperr.New("分集内容格式不正确")
			}
			previous := make(map[string]domain.Episode, len(p.Episodes))
			for _, episode := range p.Episodes {
				previous[episode.ID] = episode
			}
			for i := range episodes {
				episode := &episodes[i]
				old, exists := previous[episode.ID]
				episode.UsedAssetIDs = nil
				episode.RecognizedAssetIDs = old.RecognizedAssetIDs
				episode.ManualAssetIDs = old.ManualAssetIDs
				episode.LastAssetReplacement = old.LastAssetReplacement
				if exists && episode.Script != old.Script {
					script := episode.Script
					episode.Script = old.Script
					episode.SetScript(script)
				}
			}
			p.Episodes = episodes
		case "assets":
			json.Unmarshal(body, &p.Assets)
		case "canvas":
			// 画布必须经过 normalize 校验（原 PATCH 里 workflow(()=>normalizeCanvas(...))）
			normalized, err := canvas.Normalize(val, p, false)
			if err != nil {
				return err
			}
			p.Canvas = &normalized
		default:
			// 未知字段忽略，保持向前兼容
		}
	}
	return nil
}
