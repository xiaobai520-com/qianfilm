package canvas

import (
	"strings"

	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
)

// 画布节点运行的「待执行清单」。
//
// 这里是 handler（入队校验）、billing（报价）、worker（执行）三方共用的唯一入口。
// 分开各算一份的后果在旧链路上已经发生过：报价按 5 个节点算钱、执行跑了 7 个，
// 用户看到的价和实际扣的对不上。
//
// 为什么清单用 []map[string]any 而不是 []RunSpec：
// 它要直接落进 job.input.targets（JSON），中途还要被 billing/worker 那一侧
// 用 map 形态读。RunSpec 是「解析结果」，落库的必须是可序列化的扁平结构。

// RunTarget 一个画布节点的待执行项。
//
// 只放**计价与分派必需**的字段，不放提示词：
// 提示词在入队那一刻还没算上游素材（下游节点依赖上游结果），
// 落一份过期提示词进 job.input 会让重试沿用旧素材。
const (
	TargetNodeID                 = "canvasNodeId"
	TargetNodeKind               = "canvasNodeKind"
	TargetTaskKind               = "kind"     // image | video | speech | text
	TargetDuration               = "duration" // 秒（视频）
	TargetModel                  = "model"
	TargetRes                    = "resolution"
	TargetVoiceID                = "voiceId"
	TargetPrompt                 = "prompt"            // 仅文本节点：入队时把指令带上，便于计价估算 token
	TargetPromptLimit            = "canvasPromptLimit" // 提交生成时生效的提示词上限
	TargetOperation              = "operation"
	TargetImageReferenceRequired = "imageReferenceRequired"
	// TargetLabel 任务中心里的展示名（节点标题，没有标题就用 kind）。
	// 没有它，任务中心只能显示「正在生成：image」，用户看不出是画布上哪一格。
	TargetLabel = "label"
	// TargetStatus 该项的执行状态，由 worker 逐项推进时写入：
	// queued / running / completed / failed / skipped。
	TargetStatus = "status"
	TargetError  = "error"
)

// RunTargets 按拓扑顺序列出这次要跑的节点。
//
// 刻意**不**在这里报「提示词为空」：整图执行时下游节点的提示词可能为空
// （靠上游文本节点喂），入队阶段拦下会让「一次跑整张图」永远起不来。
// 真正的严格校验在执行那一刻做（ResolveRun），那时上游结果已经写回。
func RunTargets(project map[string]any, nodeIDs []string) ([]map[string]any, error) {
	return RunTargetsOpts(project, nodeIDs, true)
}

// RunTargetsOpts 同 RunTargets，但可以指定「是否把上游一起跑」。
//
// 为什么要这个开关：画布上点某一格的「运行」，语义是「上游已经有结果了，
// 只重出这一格」。而 Order 为了执行顺序会把整条上游链都拉进来 ——
// 于是「重跑一个视频节点」实际会重新生成它的文本节点和图片节点，
// 用户白花三次钱，还看到上游的图被换掉了。
//
// includeUpstream=false 时只排序传入的节点之间（选中集合内部的先后仍然按连线），
// 上游素材直接取画布上已有的产出。缺素材会在执行那一刻由 ResolveRun 报错，
// 提示用户先把上游跑出来 —— 这比「默默重跑上游、悄悄扣费」诚实。
func RunTargetsOpts(project map[string]any, nodeIDs []string, includeUpstream bool) ([]map[string]any, error) {
	// 只解析一次项目：SpecOfFromMap / NodeLabelOf 每次都内部 marshal 一遍，
	// 200 个节点就是 200 次全量序列化，入队接口会明显变慢。
	p, err := ProjectFromMap(project)
	if err != nil {
		return nil, err
	}
	if p.Canvas == nil {
		return nil, fail("画布不存在", 404)
	}
	var ordered []string
	if includeUpstream {
		ordered, err = Order(*p.Canvas, nodeIDs)
	} else {
		ordered, err = OrderOnly(*p.Canvas, nodeIDs)
	}
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, id := range ordered {
		spec, err := SpecOf(p, id)
		// 分组节点 / 旧版卡片：SpecOf 会报错，直接跳过而不是让整批失败。
		// 用户的画布里常常混着分组和便签，点「运行全部」不该因为它们卡住。
		if err != nil || spec.TaskKind == "" {
			continue
		}
		node := FindNode(*p.Canvas, spec.NodeID)
		label := node.Title
		if label == "" {
			label = node.Kind
		}
		if spec.Operation == "canvas-prompt-reverse" && spec.Model == "" {
			spec.Model = provider.CanvasPromptReverseModel
		}
		if spec.NodeKind == "shot-breakdown" {
			texts, _, _, _ := Upstream(*p.Canvas, id)
			spec.Prompt = strings.Join(texts, "\n\n")
		}
		target := map[string]any{
			TargetTaskKind:  spec.TaskKind,
			TargetNodeID:    spec.NodeID,
			TargetNodeKind:  spec.NodeKind,
			TargetDuration:  float64(spec.Duration),
			TargetModel:     spec.Model,
			TargetRes:       spec.Resolution,
			TargetVoiceID:   spec.VoiceID,
			TargetPrompt:    spec.Prompt,
			TargetOperation: spec.Operation,
			TargetLabel:     label,
			TargetStatus:    "queued",
		}
		if spec.ImageReferenceRequired {
			target[TargetImageReferenceRequired] = true
		}
		out = append(out, target)
	}
	if len(out) == 0 {
		return nil, fail("画布里还没有可运行的节点（分组和旧版卡片不能直接运行）", 409)
	}
	return out, nil
}

func nodeOperation(node domain.CanvasNode, spec RunSpec) string {
	if spec.ImageUpscale {
		return "image-upscale"
	}
	switch node.Kind {
	case "shot-breakdown":
		return "canvas-shot-breakdown"
	case "text":
		if spec.PromptReverse {
			return "canvas-prompt-reverse"
		}
	case "imageEdit":
		return "image-edit"
	case "storyboard", "cover":
		return "canvas-storyboard-image"
	case "image":
		if dataStr(node.Data, "imageAngleSource") != "" {
			return "image-angle"
		}
		if dataStr(node.Data, "imageElementSource") != "" {
			return "image-edit"
		}
		switch dataStr(node.Data, "imageEditMode") {
		case "region":
			return "image-edit"
		case "upscale":
			return "image-upscale" // Old grid operations retain their billing category.
		}
	case "audio":
		if dataBool(node.Data, "timelineDubbing", false) {
			return "canvas-timeline-dubbing"
		}
	}
	return spec.TaskKind
}

// NodeLabelOf 取节点的展示名，供任务中心显示「正在生成：第 3 个节点」这类文案。
func NodeLabelOf(project map[string]any, nodeID string) string {
	board := FromMap(project)
	n := FindNode(board, nodeID)
	if n == nil {
		return ""
	}
	if n.Title != "" {
		return n.Title
	}
	return n.Kind
}

// BlockedByFromMap 见 BlockedBy。
func BlockedByFromMap(project map[string]any, nodeID string, failed map[string]bool) bool {
	return BlockedBy(FromMap(project), nodeID, failed)
}
