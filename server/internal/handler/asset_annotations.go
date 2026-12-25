package handler

import (
	"encoding/json"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
)

func applyAssetAnnotations(asset *domain.Asset, raw json.RawMessage) error {
	if raw == nil {
		return nil
	}
	if asset.Kind != "scene" {
		return apperr.New("只有场景资产可以保存图片标注")
	}
	var annotations *domain.ImageAnnotations
	if err := json.Unmarshal(raw, &annotations); err != nil {
		return apperr.New("场景标注格式不正确")
	}
	if annotations == nil || len(annotations.Points) == 0 {
		asset.ImageAnnotations = nil
		return nil
	}
	annotations.Source = normalizeMediaRef(annotations.Source)
	if annotations.Source == "" || annotations.Source != normalizeMediaRef(asset.Image) {
		return apperr.Conflict("场景图已更换，请刷新后重新标注")
	}
	if len(annotations.Points) > 100 {
		return apperr.New("场景标注最多保存 100 条")
	}
	validPosition := func(p domain.ImageAnnotationPosition) bool {
		return p.X >= 0 && p.X <= 100 && p.Y >= 0 && p.Y <= 100
	}
	ids := make(map[string]bool, len(annotations.Points))
	for i := range annotations.Points {
		point := &annotations.Points[i]
		point.ID = strings.TrimSpace(point.ID)
		if point.ID == "" || len(point.ID) > 80 || ids[point.ID] || !validPosition(point.ImageAnnotationPosition) || point.Tail != nil && !validPosition(*point.Tail) {
			return apperr.New("场景标注位置或编号无效")
		}
		name, err := apperr.Text(point.Name, "标注名称", 120, true)
		if err != nil {
			return err
		}
		point.Name = name
		ids[point.ID] = true
	}
	asset.ImageAnnotations = annotations
	return nil
}
