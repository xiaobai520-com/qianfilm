package canvas

import (
	"encoding/json"
	"fmt"
	"math"
	"unicode/utf8"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
)

// 1:1 移植原项目 canvas-core.js + canvas-run-core.js 的纯逻辑。

type Obj = map[string]any

func fail(msg string, status ...int) error {
	s := 400
	if len(status) > 0 {
		s = status[0]
	}
	return apperr.WithStatus(s, msg)
}

func str(v any, max int, label string) (string, error) {
	s, _ := v.(string)
	if len([]rune(s)) > max {
		return "", fail(label + "格式无效")
	}
	return s, nil
}

// Item 对应 canvasItem：卡片指向的资源视图。
func Item(p *domain.Project, n domain.CanvasNode) Obj {
	switch n.Type {
	case "note":
		return Obj{"name": orStr(n.Title, "创作笔记"), "description": n.Text}
	case "asset":
		for i := range p.Assets {
			if p.Assets[i].ID == n.Ref {
				raw, _ := json.Marshal(p.Assets[i])
				var m Obj
				_ = json.Unmarshal(raw, &m)
				return m
			}
		}
	default:
		for _, e := range p.Episodes {
			for i, s := range e.Shots {
				if s.ID == n.Ref {
					raw, _ := json.Marshal(s)
					var m Obj
					_ = json.Unmarshal(raw, &m)
					m["name"] = fmt.Sprintf("%s · 镜头 %d", e.Title, i+1)
					m["episodeId"] = e.ID
					return m
				}
			}
		}
	}
	return nil
}

func orStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// Kinds 2 代画布的节点种类。与 Tago 一致：kind 决定这个节点能干什么。
//
// cover / timeline 是画布的封面与多轨时间线节点：
//   - cover：整集封面图（用户口径「画布里的分镜图改为封面图」），能力与 image 相同；
//   - timeline：把多段上游视频按时间线顺序剪辑成一条成片。
//
// 前端 @/canvas/kinds 的 KIND_META 必须与这里同步：前端多一种而后端不认，
// 用户保存画布时会直接 400「画布节点类型无效」，而且报错点离「加了哪个节点」很远。
//
// 【2026-11-20】audio（配音节点）在前端已整类下线（菜单、拖线菜单、卡片编辑都去掉了），
// 但这里**必须继续认 audio**：老项目 JSON 里还有 audio 节点，前端加载后
// 原样回存画布 —— 这里一旦删掉，老用户打开画布点保存就会 400，
// 表现成「项目突然改不动了」。所以 audio 保留为「只读兼容类型」：
//   - 前端不会再新建它（KIND_META 里没有，menuKinds/targetsFor 都不产出）；
//   - worker 执行 audio 节点时直接短路，不会调语音模型（见 worker/execute.go）。
var Kinds = map[string]bool{
	"text": true, "image": true, "imageEdit": true,
	"video": true, "audio": true, "storyboard": true,
	"cover": true, "timeline": true,
	"script": true, "shot-breakdown": true, "clip": true, "style": true, "video-switch": true,
	// 结构节点：不参与生成，只做组织。
	"group": true,
	// tool：不烧模型的工具节点（逐帧拉片 / 3D 导演台 / 白模预演）。
	//
	// 这几种节点在画布上是「工作台」而不是「一次生成」：拉片要本地 ffmpeg 切场景、
	// 导演台要 three.js 摆机位、白模预演是整屏项目。它们没有一次性可计价的生成动作，
	// 所以 TaskKindOf 返回空 → RunTargets 直接跳过，点运行也不会扣费。
	//
	// 单列一个 kind 而不是复用 text，是为了避免「点运行把工具节点当文本节点跑、
	// 白扣一次 token」。前端用 data.tn 区分具体是哪一种（remote-frameAnalysisNode 等）。
	"tool": true,
}

// NodePorts 各 kind 的输入/输出端口。
//
// 端口是"连线即建节点"的前提：拖出来的是哪种口，决定下游能建什么。
// 与 Tago 的 out-<type> / 输入侧按类型挑目标口的规则一致。
var NodePorts = map[string]struct{ Out, In []string }{
	"text":      {Out: []string{"text"}, In: []string{"text", "image", "video"}},
	"image":     {Out: []string{"image"}, In: []string{"text", "image"}},
	"imageEdit": {Out: []string{"image"}, In: []string{"image"}},
	"video":     {Out: []string{"video"}, In: []string{"text", "image", "video"}},
	// audio 只剩「老数据能读回来」这一件事：端口留着，是为了让存量连线
	// 在保存时不被判成无效边（否则老画布一存就丢线）。前端不会再画出这种线。
	"audio":          {Out: []string{"audio"}, In: []string{"text"}},
	"storyboard":     {Out: []string{"image"}, In: []string{"text", "image"}},
	"cover":          {Out: []string{"image"}, In: []string{"text", "image"}},
	"script":         {Out: []string{"text"}, In: []string{"text"}},
	"shot-breakdown": {Out: []string{"text"}, In: []string{"text"}},
	"style":          {Out: []string{"image", "text"}, In: []string{"image"}},
	"video-switch":   {Out: []string{"video"}, In: []string{"video"}},
	"clip":           {Out: []string{"video"}, In: []string{"video"}},
	"timeline":       {Out: []string{"video"}, In: []string{"video", "audio"}},
	"group":          {Out: nil, In: nil},
	// tool：拉片/导演台/白模预演都不产出可连线的媒体，端口只在前端按 dataType 校验。
	"tool": {Out: nil, In: nil},
}

// NodeDefaults 生成一个 2 代节点的初始 data。
func NodeDefaults(kind string) map[string]any {
	switch kind {
	case "text":
		return map[string]any{"text": "", "prompt": ""}
	case "image", "imageEdit":
		return map[string]any{"prompt": "", "imageUrl": "", "model": "", "aspect": "16:9"}
	case "video":
		return map[string]any{"prompt": "", "videoUrl": "", "model": "", "duration": 5, "aspect": "16:9"}
	case "audio":
		// 配音节点已下线（2026-11-20），这里只保留旧字段骨架，供老画布读回/回存。
		return map[string]any{"text": "", "audioUrl": "", "voiceId": "", "speed": 1, "pitch": 0, "style": ""}
	case "storyboard":
		return map[string]any{"prompt": "", "grid": 4, "cells": []any{}}
	case "cover":
		// 封面图：一张主视觉，所以格数固定 1（前端 node-data 同样是 1）。
		return map[string]any{"prompt": "", "imageUrl": "", "model": "", "aspect": "16:9", "grid": 1, "cells": []any{}}
	case "timeline":
		// 时间线没有生成参数：只有成片与首帧，外加一个状态位。
		return map[string]any{"videoUrl": "", "imageUrl": ""}
	}
	return map[string]any{}
}

// normalize2 校验 2 代节点。返回补齐后的节点与错误。
func normalize2(n domain.CanvasNode, exists map[string]bool, pruneMissing bool) (domain.CanvasNode, bool, error) {
	if n.Kind == "merge" {
		n.Kind = "timeline"
	}
	if !Kinds[n.Kind] {
		return n, false, fail("画布节点类型无效")
	}
	if n.ID == "" || len(n.ID) > 100 || exists[n.ID] {
		return n, false, fail("画布节点编号无效")
	}
	// 坐标允许负数：画布是无限平面，用户把节点拖到画布左上角之外是正常操作
	// （「我刚加的节点在最左边，想再往左摆一点」）。以前这里要求 >= 0，
	// 前端配合 Math.max(0,…) 一起把节点钉在 (0,0)，用户体感就是「移不动了」。
	// 只保留一个足够大的对称范围，防止脏数据把项目 JSON 撑爆。
	if n.X < -60000 || n.X > 60000 || n.Y < -60000 || n.Y > 60000 {
		return n, false, fail("画布位置须在 ±60000 范围内")
	}
	title, err := str(n.Title, 200, "节点名称")
	if err != nil {
		return n, false, err
	}
	// 尺寸上限 8000：以前是 1200，分组框一大就被截断，子节点跑到框外，
	// 用户体感是「分组散了」，而且前端还得主动拒绝大选区（提示「范围太大，请拆成几个分组」）。
	// 8 个节点横排就 4000 宽，1200 根本不够。这里放宽到 8000，
	// 前端 canvas3/selection.ts 的 GROUP_MAX_W/H 必须与之一致。
	out := domain.CanvasNode{
		ID: n.ID, Kind: n.Kind, X: n.X, Y: n.Y, Title: title,
		Width: clampInt(n.Width, 0, 8000), Height: clampInt(n.Height, 0, 8000),
		GroupID: n.GroupID,
	}
	out.Data = map[string]any{}
	for k, v := range NodeDefaults(n.Kind) {
		out.Data[k] = v
	}
	for k, v := range n.Data {
		out.Data[k] = v
	}
	// 文本体量设上限，防止一个节点撑爆整份项目 JSON。
	if s, ok := out.Data["text"].(string); ok && utf8.RuneCountInString(s) > domain.CanvasTextMaxChars {
		return n, false, fail(fmt.Sprintf("节点文本过长（上限 %d 字）", domain.CanvasTextMaxChars))
	}
	if s, ok := out.Data["prompt"].(string); ok && utf8.RuneCountInString(s) > domain.CanvasPromptMaxChars {
		return n, false, fail(fmt.Sprintf("节点提示词过长（上限 %d 字）", domain.CanvasPromptMaxChars))
	}
	if n.Subflow != nil {
		if len(n.Subflow.Nodes) > 200 || len(n.Subflow.Edges) > 400 {
			return n, false, fail("子画布最多 200 个节点、400 条连线")
		}
		// 子画布不跟着父级 prune：父级保存时删卡片是用户主动行为，
		// 子画布内部连线断了要直接报错，静默丢连线只会让人以为图坏了。
		sub, err := normalizeNodes(n.Subflow.Nodes, n.Subflow.Edges, false)
		if err != nil {
			return n, false, err
		}
		out.Subflow = &domain.CanvasSubflow{Nodes: sub.Nodes, Edges: sub.Edges}
	}
	return out, true, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// normalizeNodes 只处理节点与连线的公共部分，供子画布复用。
// 子画布里的节点不校验项目引用（那是 1 代专属逻辑，子画布只用 2 代节点）。
func normalizeNodes(inNodes []domain.CanvasNode, inEdges []domain.CanvasEdge, pruneMissing bool) (domain.Canvas, error) {
	exists := map[string]bool{}
	nodes := make([]domain.CanvasNode, 0, len(inNodes))
	for _, n := range inNodes {
		if n.Kind == "" {
			return domain.Canvas{}, fail("子画布只支持节点图结构")
		}
		node, ok, err := normalize2(n, exists, false)
		if err != nil {
			return domain.Canvas{}, err
		}
		if !ok {
			continue
		}
		exists[node.ID] = true
		nodes = append(nodes, node)
	}
	live := map[string]bool{}
	for _, n := range nodes {
		live[n.ID] = true
	}
	pairs := map[string]bool{}
	edges := make([]domain.CanvasEdge, 0, len(inEdges))
	for _, e := range inEdges {
		if e.From == "" || e.To == "" {
			return domain.Canvas{}, fail("画布连线无效")
		}
		if !live[e.From] || !live[e.To] {
			if pruneMissing {
				continue
			}
			return domain.Canvas{}, fail("连线引用不存在的节点")
		}
		if e.From == e.To {
			return domain.Canvas{}, fail("连线不能指向自身")
		}
		key := e.From + ">" + e.To + ">" + e.FromPort + ">" + e.ToPort
		if pairs[key] {
			return domain.Canvas{}, fail("连线重复")
		}
		pairs[key] = true
		label, err := str(e.Label, 60, "连线说明")
		if err != nil {
			return domain.Canvas{}, err
		}
		id := e.ID
		if id == "" {
			id = "e_" + e.From + "_" + e.To
			if e.FromPort != "" {
				id += "_" + e.FromPort
			}
		}
		edges = append(edges, domain.CanvasEdge{
			From: e.From, To: e.To, Label: label,
			FromPort: e.FromPort, ToPort: e.ToPort, ID: id,
		})
	}
	return domain.Canvas{Nodes: nodes, Edges: edges}, nil
}

// Normalize 校验并规范化画布（对应 normalizeCanvas）。
//
// 两代结构都认：节点 Type 有值走 1 代校验（还会校验 asset/shot 引用在不在本项目），
// Kind 有值走 2 代校验（节点自持数据，不依赖项目里的资产/镜头）。
func Normalize(value json.RawMessage, p *domain.Project, pruneMissing bool) (domain.Canvas, error) {
	var in domain.Canvas
	if len(value) == 0 || string(value) == "null" {
		return domain.Canvas{Nodes: []domain.CanvasNode{}, Edges: []domain.CanvasEdge{}}, nil
	}
	if err := json.Unmarshal(value, &in); err != nil {
		return in, fail("画布数据无效")
	}
	if len(in.Nodes) > 600 || len(in.Edges) > 1200 {
		return in, fail("画布最多 600 个节点、1200 条连线")
	}
	ids := map[string]bool{}
	nodes := make([]domain.CanvasNode, 0, len(in.Nodes))
	for _, n := range in.Nodes {
		if n.Kind != "" || n.Type == "" {
			node, ok, err := normalize2(n, ids, pruneMissing)
			if err != nil {
				return in, err
			}
			if !ok {
				continue
			}
			ids[node.ID] = true
			nodes = append(nodes, node)
			continue
		}
		// 1 代：引用必须落在本项目
		if n.Type != "note" && n.Type != "asset" && n.Type != "shot" {
			return in, fail("画布卡片编号或类型无效")
		}
		if n.ID == "" || len(n.ID) > 100 || ids[n.ID] {
			return in, fail("画布卡片编号或类型无效")
		}
		ids[n.ID] = true
		// 旧卡片同样允许负坐标（理由见 normalize2 里的注释）。
		if n.X < -6000 || n.X > 6000 || n.Y < -6000 || n.Y > 6000 {
			return in, fail("画布位置须在 ±6000 范围内")
		}
		title, err := str(n.Title, 100, "卡片名称")
		if err != nil {
			return in, err
		}
		node := domain.CanvasNode{ID: n.ID, Type: n.Type, X: n.X, Y: n.Y, Title: title}
		if n.Type == "note" {
			text, err := str(n.Text, 4000, "笔记")
			if err != nil {
				return in, err
			}
			node.Text = text
		} else {
			ref, err := str(n.Ref, 100, "资产/镜头引用")
			if err != nil {
				return in, err
			}
			node.Ref = ref
		}
		if p != nil && Item(p, node) == nil {
			if pruneMissing {
				continue
			}
			return in, fail("画布只能引用本项目的资产和镜头")
		}
		nodes = append(nodes, node)
	}
	live := map[string]bool{}
	for _, n := range nodes {
		live[n.ID] = true
	}
	pairs := map[string]bool{}
	edges := make([]domain.CanvasEdge, 0, len(in.Edges))
	for _, e := range in.Edges {
		if e.From == "" || e.To == "" {
			return in, fail("画布连线无效")
		}
		if !live[e.From] || !live[e.To] {
			if pruneMissing {
				continue
			}
			return in, fail("连线引用不存在的卡片")
		}
		if e.From == e.To {
			return in, fail("连线不能指向自身")
		}
		pairKey := e.From + ">" + e.To
		portKey := pairKey + ">" + e.FromPort + ">" + e.ToPort
		// 2 代允许同一对节点有多条连线（不同端口），1 代仍按节点对去重
		if pairs[portKey] || (e.FromPort == "" && e.ToPort == "" && pairs[pairKey+"#legacy"]) {
			return in, fail("连线重复或指向自身")
		}
		if e.FromPort == "" && e.ToPort == "" {
			pairs[pairKey+"#legacy"] = true
		}
		pairs[portKey] = true
		label, err := str(e.Label, 60, "连线说明")
		if err != nil {
			return in, err
		}
		id := e.ID
		if id == "" {
			id = "e_" + e.From + "_" + e.To
			if e.FromPort != "" {
				id += "_" + e.FromPort
			}
		}
		edges = append(edges, domain.CanvasEdge{
			From: e.From, To: e.To, Label: label,
			FromPort: e.FromPort, ToPort: e.ToPort, ID: id,
		})
	}
	out := domain.Canvas{Nodes: nodes, Edges: edges}
	if in.Viewport != nil {
		vp := *in.Viewport
		if vp.Zoom <= 0 || vp.Zoom > 4 {
			vp.Zoom = 1
		}
		out.Viewport = &vp
	}
	return out, nil
}

// PlanTarget 对应 planCanvas 的 targets/skipped 元素。
type PlanTarget struct {
	Kind              string   `json:"kind"`
	NodeID            string   `json:"nodeId"`
	Label             string   `json:"label"`
	AssetID           string   `json:"assetId,omitempty"`
	EpisodeID         string   `json:"episodeId,omitempty"`
	ShotID            string   `json:"shotId,omitempty"`
	ReferenceAssetIDs []string `json:"referenceAssetIds,omitempty"`
}

type SkipReason struct {
	NodeID string `json:"nodeId"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

// Plan 对应 planCanvas 的返回。
type Plan struct {
	Targets      []PlanTarget  `json:"targets"`
	Skipped      []SkipReason  `json:"skipped"`
	Options      Obj           `json:"options"`
	Snapshot     domain.Canvas `json:"snapshot"`
	Units        int           `json:"units"`
	VideoSeconds float64       `json:"videoSeconds"`
	Revision     int64         `json:"revision"`
}

// PlanCanvas 依赖图排序并生成执行计划（对应 planCanvas）。
func PlanCanvas(p *domain.Project, options Obj, revision int64) (Plan, error) {
	mode, _ := options["mode"].(string)
	if mode == "" {
		mode = "images"
	}
	regenerate, _ := options["regenerate"].(bool)
	if mode != "images" && mode != "all" {
		return Plan{}, fail("画布执行选项无效")
	}
	if options["regenerate"] != nil {
		if _, ok := options["regenerate"].(bool); !ok {
			return Plan{}, fail("画布执行选项无效")
		}
	}
	boardRaw, _ := json.Marshal(p.Canvas)
	board, err := Normalize(boardRaw, p, false)
	if err != nil {
		return Plan{}, err
	}
	nodeMap := map[string]domain.CanvasNode{}
	for _, n := range board.Nodes {
		nodeMap[n.ID] = n
	}
	seen := map[string]bool{}
	visiting := map[string]bool{}
	var ordered []domain.CanvasNode
	var visit func(id string) error
	visit = func(id string) error {
		if visiting[id] {
			return fail("画布存在循环依赖，请移除循环连线")
		}
		if seen[id] {
			return nil
		}
		visiting[id] = true
		for _, e := range board.Edges {
			if e.To == id {
				if err := visit(e.From); err != nil {
					return err
				}
			}
		}
		delete(visiting, id)
		seen[id] = true
		ordered = append(ordered, nodeMap[id])
		return nil
	}

	selectedRaw, hasSelected := options["nodeIds"].([]any)
	var selected []string
	if hasSelected {
		if len(selectedRaw) == 0 || len(selectedRaw) > 120 {
			return Plan{}, fail("请选择本画布中的有效卡片")
		}
		selSet := map[string]bool{}
		for _, v := range selectedRaw {
			s, _ := v.(string)
			if _, ok := nodeMap[s]; !ok {
				return Plan{}, fail("请选择本画布中的有效卡片")
			}
			if selSet[s] {
				return Plan{}, fail("请选择本画布中的有效卡片")
			}
			selSet[s] = true
			selected = append(selected, s)
		}
	}
	ids := selected
	if ids == nil {
		for _, n := range board.Nodes {
			ids = append(ids, n.ID)
		}
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return Plan{}, err
		}
	}
	refs := map[string]bool{}
	for _, n := range ordered {
		// 只对 1 代卡片（note / asset / shot）做「同一素材重复卡片」去重。
		//
		// 2 代节点（kind 非空）的 Type / Ref 都是空串，key 会退化成 ":"，
		// 于是**所有** 2 代节点都撞成同一个 key —— 画布上有两个以上节点就报
		// 「同一素材有重复卡片，请保留一张后执行」，整个画布根本跑不起来。
		// 2 代节点的唯一性由 id 保证（normalize2 已经查过重复 id），这里跳过。
		if n.Kind != "" || n.Type == "note" {
			continue
		}
		key := n.Type + ":" + n.Ref
		if refs[key] {
			return Plan{}, fail("同一素材有重复卡片，请保留一张后执行")
		}
		refs[key] = true
	}

	var targets []PlanTarget
	var skipped []SkipReason
	for _, n := range ordered {
		if n.Type == "note" {
			continue
		}
		item := Item(p, n)
		if n.Type == "asset" {
			archived, _ := item["archived"].(bool)
			kind, _ := item["kind"].(string)
			name, _ := item["name"].(string)
			if archived || kind == "voice" {
				skipped = append(skipped, SkipReason{NodeID: n.ID, Label: name, Reason: "unsupported"})
				continue
			}
			image, _ := item["image"].(string)
			if regenerate || image == "" {
				targets = append(targets, PlanTarget{Kind: "image", NodeID: n.ID, Label: name, AssetID: item["id"].(string)})
			} else {
				skipped = append(skipped, SkipReason{NodeID: n.ID, Label: name, Reason: "ready"})
			}
		} else {
			var incoming []domain.CanvasNode
			for _, e := range board.Edges {
				if e.To == n.ID {
					if from, ok := nodeMap[e.From]; ok && from.Type == "asset" {
						incoming = append(incoming, from)
					}
				}
			}
			var referenceAssetIDs []string
			refSet := map[string]bool{}
			for _, a := range incoming {
				if !refSet[a.Ref] {
					refSet[a.Ref] = true
					referenceAssetIDs = append(referenceAssetIDs, a.Ref)
				}
			}
			if len(referenceAssetIDs) > 8 {
				return Plan{}, fail("最多选择 8 张参考形象")
			}
			for _, id := range referenceAssetIDs {
				for i := range p.Assets {
					if p.Assets[i].ID == id {
						if p.Assets[i].Archived || p.Assets[i].Kind == "voice" {
							return Plan{}, fail("连线参考不能包含声音或已归档资产")
						}
						break
					}
				}
			}
			name, _ := item["name"].(string)
			episodeID, _ := item["episodeId"].(string)
			common := PlanTarget{NodeID: n.ID, Label: name, EpisodeID: episodeID, ShotID: n.Ref, ReferenceAssetIDs: referenceAssetIDs}
			image, _ := item["image"].(string)
			if regenerate || image == "" {
				t := common
				t.Kind = "shot-image"
				targets = append(targets, t)
			}
			if mode == "all" {
				video, _ := item["video"].(string)
				if regenerate || video == "" {
					t := common
					t.Kind = "video"
					targets = append(targets, t)
				}
			}
			found := false
			for _, t := range targets {
				if t.NodeID == n.ID {
					found = true
					break
				}
			}
			if !found {
				skipped = append(skipped, SkipReason{NodeID: n.ID, Label: name, Reason: "ready"})
			}
		}
	}
	if len(targets) > 40 {
		return Plan{}, fail("每次画布执行最多 40 项，请减少卡片")
	}
	videoSeconds := 0.0
	for _, t := range targets {
		if t.Kind == "video" {
			for _, n := range board.Nodes {
				if n.ID == t.NodeID {
					if item := Item(p, n); item != nil {
						videoSeconds += numF(item["duration"])
					}
				}
			}
		}
	}
	opt := Obj{"mode": mode, "regenerate": regenerate}
	if selected != nil {
		opt["nodeIds"] = selected
	}
	return Plan{
		Targets: targets, Skipped: skipped, Options: opt,
		Snapshot: board, Units: len(targets), VideoSeconds: videoSeconds, Revision: revision,
	}, nil
}

// ApplyReferences 对应 applyCanvasReferences：把连线参考写进镜头。
func ApplyReferences(p *domain.Project, target Obj) error {
	shotID, _ := target["shotId"].(string)
	raw, _ := target["referenceAssetIds"].([]any)
	if shotID == "" || len(raw) == 0 {
		return nil
	}
	episodeID, _ := target["episodeId"].(string)
	var shot *domain.Shot
	for i := range p.Episodes {
		if p.Episodes[i].ID == episodeID {
			for j := range p.Episodes[i].Shots {
				if p.Episodes[i].Shots[j].ID == shotID {
					shot = &p.Episodes[i].Shots[j]
					break
				}
			}
			break
		}
	}
	if shot == nil {
		return fail("画布镜头已不存在", 409)
	}
	var ids []string
	selections := map[string]string{}
	for _, v := range raw {
		id, _ := v.(string)
		var found *domain.Asset
		for i := range p.Assets {
			if p.Assets[i].ID == id {
				found = &p.Assets[i]
				break
			}
		}
		if found == nil || found.Archived || found.Image == "" || found.Kind == "voice" {
			return fail("画布上游参考尚未完成", 409)
		}
		ids = append(ids, id)
		if found.Kind == "character" {
			selections[id] = orStr(found.ActiveAppearanceID, "initial")
		}
	}
	shot.ReferenceAssetIDs = ids
	shot.AppearanceSelections = selections
	return nil
}

// View 对应 canvasView：适配占用区域。
func View(nodes []domain.CanvasNode, width, height int, maxZoom float64) (zoom, left, top float64) {
	if maxZoom <= 0 {
		maxZoom = 1.2
	}
	if len(nodes) == 0 {
		return 0.8, 0, 0
	}
	padding := 32.0
	leftF, topF := math.Inf(1), math.Inf(1)
	rightF, bottomF := math.Inf(-1), math.Inf(-1)
	for _, n := range nodes {
		leftF = math.Min(leftF, float64(n.X))
		topF = math.Min(topF, float64(n.Y))
		rightF = math.Max(rightF, float64(n.X)+280)
		bottomF = math.Max(bottomF, float64(n.Y)+290)
	}
	zw := math.Max(1, float64(width)-padding*2) / (rightF - leftF)
	zh := math.Max(1, float64(height)-padding*2) / (bottomF - topF)
	zoom = math.Max(0.1, math.Min(maxZoom, math.Floor(math.Min(zw, zh)*100)/100))
	left = math.Max(0, (leftF+rightF)*zoom/2-float64(width)/2)
	top = math.Max(0, (topF+bottomF)*zoom/2-float64(height)/2)
	return zoom, left, top
}

func numF(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}
