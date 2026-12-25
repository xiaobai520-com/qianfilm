package handler

import (
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
)

const directorImageShapePrompt = `

单图塑形规则（以此为准）：先看主体轮廓、各实体部件的连接、粗细、倾斜与材质分界，再输出。只根据图中可见结构推断形体，背面和厚度取符合常识的估算。
- 道具、建筑、动物要分部件造型。props 及 animal 各自增加 parts（主体物件通常 4–12 个），不要把同一物件的零件拆成几个世界物件。桌子要有桌面和桌腿，椅子要有靠背、座与支撑件，动物要有躯干、头、耳和腿。形状简单也要用与轮廓匹配的部件。
- parts 的每项形如 {"name":"靠背","shape":"box","position":[0,0.78,-0.36],"size":[0.82,0.42,0.13],"rotation":[0,0,0],"color":"#5c3e2e"}。position 是物件自身坐标下的部件中心，每轴以该物件包围盒尺寸为 1，X 左负右正，Y 从底部 0 到顶部 1，Z 朝物件正面为正。size 是部件宽、高、深占整个物件尺寸的比例。rotation 是 XYZ 角度（度）。形状选 box、sphere、cylinder、cone、torus、capsule、lathe。torus 的孔朝 +Z，需要横放时旋转 X 90 度。
- animal 多填 width、depth，分别是动物自身的宽度和前后长度（米），height 包含耳朵和头顶。布局可用圆柱或胶囊组成四肢，用小部件刻画耳、鼻、尾和可辨识的斑块。
- 圆瓶、花瓶和杯体用 lathe 保留实际收口和鼓腹。lathe 另填 profile，例如 [[0,0],[0.31,0],[0.49,0.22],[0.34,0.74],[0.21,0.90],[0.21,1]]。每点为 [半径, 高度]，半径 0–0.5，高度 0–1，从底到顶放 3–16 个截面。
- parts 可选材质字段：roughness 0–1（默认 0.72）、metalness 0–1（默认 0.05）、emissive "#rrggbb" 配 emissiveIntensity 0–4、opacity 0.05–1。
  金属/黄铜/不锈钢 metalness 0.8–1、roughness 0.2–0.4；玻璃 opacity 0.3–0.5、roughness 0.05–0.15、metalness 0；
  陶瓷和漆面 roughness 0.15–0.35；布料/皮革/地毯 roughness 0.75–0.95；灯罩、屏幕、霓虹写 emissive。
- human 保留 skin、top、bottom、height、build。增加 look：{"bodyType":"female","hair":"long","hairColor":"#271b18","head":1.08,"shoulders":0.95,"waist":0.88,"legs":1.05}。bodyType 选 mannequin、female、slim、broad、muscular、teen、child、chibi。hair 选 bald、short、long、bun。head、shoulders、waist、legs 按可见比例填写 0.65–1.45，1 是对应素体默认值。
- 尺寸和颜色按参考图推断，保留高辨识度特征与比例。每个模型最多 16 个部件，场景总共最多 112 个。优先完整塑造前景主体，背景部件可以简化。JSON 要完整闭合。`

const directorImageEnhancedPrompt = `

增强模式（高保真还原，优先于上面的数量限制）：
- 以参考图为准，尽量完整还原可见的空间结构、前后景层次、遮挡关系、物体比例、配色和光照方向；不要只搭几件大件就结束。
- 复杂物件必须拆成与轮廓匹配的多个部件，优先使用 lathe 表现瓶、罐、杯、柱等旋转体；桌腿、椅背、把手、窗框、栏杆、灯具、货架层板等结构不要省略。
- 这一模式最多 40 件 props、8 个 characters、每个模型 32 个部件、全场景 320 个部件；在这些上限内优先还原画面，而不是做抽象概括。
- 参考图里看得见的中等道具（杯子、灯具、摆件、招牌、植物等）也要写入 props；不要因为“不是大件”而丢弃。
- 颜色取参考图的真实观感色，保持主体和背景的冷暖、明暗和材质差异。
- 每个部件尽量补材质：金属写 metalness 0.8–1、玻璃/水面写 opacity、灯罩和屏幕写 emissive。
- 按参考图补 lights：窗光、吊灯、台灯、射灯至少 2 盏，让明暗方向与照片一致；夜景降低 lighting.sun。
- 仍然严格遵守 JSON 字段和 shape 枚举，不要输出解释或 markdown。`

type sceneCharacterLook struct {
	BodyType  string  `json:"bodyType"`
	Hair      string  `json:"hair"`
	HairColor string  `json:"hairColor"`
	Head      float64 `json:"head"`
	Shoulders float64 `json:"shoulders"`
	Waist     float64 `json:"waist"`
	Legs      float64 `json:"legs"`
}

type sceneModelPart struct {
	Name     string       `json:"name"`
	Shape    string       `json:"shape"`
	Position [3]float64   `json:"position"`
	Size     [3]float64   `json:"size"`
	Rotation [3]float64   `json:"rotation"`
	Color    string       `json:"color"`
	Profile  [][2]float64 `json:"profile,omitempty"`

	// 材质字段可选：不填时前端按 roughness 0.72 / metalness 0.05 渲染。
	Roughness         *float64 `json:"roughness,omitempty"`
	Metalness         *float64 `json:"metalness,omitempty"`
	Emissive          string   `json:"emissive,omitempty"`
	EmissiveIntensity *float64 `json:"emissiveIntensity,omitempty"`
	Opacity           *float64 `json:"opacity,omitempty"`
}

func normalizeCharacterLook(raw *sceneCharacterLook) *sceneCharacterLook {
	if raw == nil {
		return nil
	}
	return &sceneCharacterLook{
		BodyType:  oneOf(raw.BodyType, []string{"mannequin", "female", "slim", "broad", "muscular", "teen", "child", "chibi"}, ""),
		Hair:      oneOf(raw.Hair, []string{"bald", "short", "long", "bun"}, "short"),
		HairColor: colorOr(raw.HairColor, "#332721"),
		Head:      clampFloat(raw.Head, 0.65, 1.45, 1),
		Shoulders: clampFloat(raw.Shoulders, 0.65, 1.45, 1),
		Waist:     clampFloat(raw.Waist, 0.65, 1.45, 1),
		Legs:      clampFloat(raw.Legs, 0.65, 1.45, 1),
	}
}

func normalizeDirectorParts(parts []sceneModelPart, color string, remaining *int, maxParts int) []sceneModelPart {
	if maxParts <= 0 {
		maxParts = 16
	}
	var result []sceneModelPart
	for _, part := range parts {
		if len(result) >= maxParts || *remaining <= 0 {
			break
		}
		part.Shape = strings.ToLower(strings.TrimSpace(part.Shape))
		switch part.Shape {
		case "box", "sphere", "cylinder", "cone", "torus", "capsule":
			part.Profile = nil
		case "lathe":
			part.Profile = normalizeLatheProfile(part.Profile)
			if len(part.Profile) == 0 {
				continue
			}
		default:
			continue
		}
		part.Name = clampText(part.Name, 32, "部件")
		part.Color = colorOr(part.Color, color)
		for axis := range part.Position {
			part.Position[axis] = clampFloat(part.Position[axis], -2, 2, 0)
			part.Size[axis] = clampFloat(part.Size[axis], 0.01, 2, 0.2)
			part.Rotation[axis] = clampFloat(part.Rotation[axis], -360, 360, 0)
		}
		part.Roughness = clampOptionalFloat(part.Roughness, 0, 1, 0.72)
		part.Metalness = clampOptionalFloat(part.Metalness, 0, 1, 0.05)
		part.Opacity = clampOptionalFloat(part.Opacity, 0.05, 1, 1)
		part.EmissiveIntensity = clampOptionalFloat(part.EmissiveIntensity, 0, 4, 1)
		if part.Emissive != "" {
			part.Emissive = colorOr(part.Emissive, "")
		}
		if part.Emissive == "" {
			part.EmissiveIntensity = nil
		}
		result = append(result, part)
		*remaining -= 1
	}
	return result
}

func normalizeLatheProfile(points [][2]float64) [][2]float64 {
	if len(points) < 3 || len(points) > 16 {
		return nil
	}
	profile := make([][2]float64, 0, len(points))
	maxRadius := 0.0
	for _, point := range points {
		point = [2]float64{clampFloat(point[0], 0, 0.5, 0), clampFloat(point[1], 0, 1, 0)}
		if len(profile) > 0 {
			last := profile[len(profile)-1]
			if point[1] < last[1] {
				return nil
			}
			if point == last {
				continue
			}
		}
		maxRadius = max(maxRadius, point[0])
		profile = append(profile, point)
	}
	if len(profile) < 3 || maxRadius < 0.01 || profile[len(profile)-1][1]-profile[0][1] < 0.01 {
		return nil
	}
	return profile
}

func selectDirectorSubject(spec *sceneSpec, kind string) error {
	if kind == "" {
		return nil
	}
	if kind == "model" {
		for _, prop := range spec.Props {
			if len(prop.Parts) > 0 {
				spec.Props, spec.Characters = []sceneProp{prop}, nil
				return nil
			}
		}
	}
	for _, character := range spec.Characters {
		if (kind == "character" && character.Species == "human" && character.Look != nil) ||
			(kind == "model" && character.Species == "animal" && len(character.Parts) > 0) {
			spec.Characters, spec.Props = []sceneCharacter{character}, nil
			return nil
		}
	}
	return apperr.WithStatus(http.StatusBadGateway, "这张图未返回可用的塑形结果，请换一张主体清晰的参考图")
}

func validateDirectorImageTarget(input map[string]any) error {
	kind := strings.TrimSpace(strOfMap(input["targetKind"]))
	if kind == "" {
		delete(input, "targetName")
		delete(input, "targetKind")
		return nil
	}
	if kind != "character" && kind != "model" {
		return apperr.New("请选择要塑形的角色或模型")
	}
	name, err := apperr.Text(strOfMap(input["targetName"]), "塑形目标名称", 80, true)
	if err != nil {
		return err
	}
	input["targetKind"], input["targetName"] = kind, name
	return nil
}
