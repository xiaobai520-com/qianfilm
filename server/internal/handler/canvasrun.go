package handler

import (
	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/features"
	"qianfilm/internal/provider"
)

// 2 代画布「节点运行」的入队展开。
//
// 为什么必须抽成公共函数：入队（Enqueue）与报价（Quote）都要拿到**同一份**
// 节点清单。两处各算一次的话，只要拓扑顺序或「哪些节点能跑」的判断有一点差异，
// 就会出现「报价 3 个节点、实际跑 5 个」——用户确认的价和实际扣的积分对不上。
//
// 展开结果落进 input.targets（[]map[string]any），billing.QuoteJob 与
// worker 都按 targets 遍历，天然共用同一份清单。

// canvasNodeIDs 从 input 里取本次要跑的节点 id。
// 支持单个（canvasNodeId）与多个（canvasNodeIds）两种前端写法；
// 都不给表示「整张画布」——由 canvas.Order 按画布声明顺序起头。
func canvasNodeIDs(input map[string]any) []string {
	var ids []string
	if list, ok := input["canvasNodeIds"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok && s != "" {
				ids = append(ids, s)
			}
		}
	}
	if len(ids) == 0 {
		if id := strOf(input["canvasNodeId"]); id != "" {
			ids = []string{id}
		}
	}
	return ids
}

func selectCanvasImageModels(input map[string]any, cfg *provider.Config) {
	targets, _ := input["targets"].([]any)
	for _, raw := range targets {
		target, _ := raw.(map[string]any)
		if target[canvas.TargetImageReferenceRequired] != true {
			continue
		}
		var model string
		switch strOf(target[canvas.TargetOperation]) {
		case "image-edit":
			model = cfg.CanvasElementEditModel
		case "image-angle":
			model = cfg.CanvasAngleImageModel
		default:
			continue
		}
		target[canvas.TargetModel] = orDefault(model, cfg.ImageModel)
	}
}

// expandCanvasTargets 把 canvas-node 任务展开成拓扑有序的 targets。
//
// 两层校验是刻意分开的：
//   - 这里（入队）用 canvas.CheckRunnableFromMap，只看节点自身有没有运行条件；
//   - worker 执行每一项时用 ResolveRun，严格解析上游素材。
//
// 整图执行时下游节点的上游图还没生成，入队就用严格版会把整批拦死。
func expandCanvasTargets(p *domain.Project, input map[string]any) error {
	// 幂等：已经展开过就直接用原清单。
	//
	// 为什么必须守这一条：入队时（Enqueue）展开一次，紧接着 OnJobQueued → Quote
	// 又会在同一份 input 上调一次。第二次展开时 canvasNodeIds 已被删掉，
	// 会被当成「整图执行」重新算出**全部节点** —— 用户只选了 2 个节点，
	// 报价却按 12 个算，而且执行清单也被悄悄换掉。
	if existing, ok := input["targets"].([]any); ok && len(existing) > 0 {
		return nil
	}
	pm := projectToMap(p)
	ids := canvasNodeIDs(input)
	// 只跑选中节点时不要把上游一起拖进来。
	//
	// 缺省规则：给了节点 id 就只跑这些（画布上点某一格的「运行」＝只重出这一格，
	// 上游直接用它当前已有的产出）；没给 id 表示整图执行，自然要把所有节点跑一遍。
	// 前端显式传 includeUpstream 时以它为准。
	includeUpstream := len(ids) == 0
	if v, ok := input["includeUpstream"].(bool); ok {
		includeUpstream = v
	}
	for _, id := range ids {
		if err := canvas.CheckRunnableFromMap(pm, id); err != nil {
			return err
		}
	}
	targets, err := canvas.RunTargetsOpts(pm, ids, includeUpstream)
	if err != nil {
		return err
	}
	if input["recognizeTimelineSubtitles"] == true &&
		(len(ids) != 1 || includeUpstream || len(targets) != 1 || targets[0][canvas.TargetNodeKind] != "timeline") {
		return apperr.New("字幕识别只能运行一个时间线节点")
	}
	out := make([]any, 0, len(targets))
	limits := features.Current().CanvasPromptLimits
	for _, t := range targets {
		if limit := limits.ForTask(strOf(t[canvas.TargetTaskKind])); limit > 0 {
			if err := canvas.CheckPromptLimit(p, strOf(t[canvas.TargetNodeID]), limit); err != nil {
				return err
			}
			t[canvas.TargetPromptLimit] = limit
		}
		out = append(out, t)
	}
	input["targets"] = out
	input["index"] = 0
	input["results"] = []any{}
	delete(input, "canvasNodeId")
	delete(input, "canvasNodeIds")
	// includeUpstream 只用于这一次展开，留在 input 里会被重试/重算误读。
	delete(input, "includeUpstream")
	return nil
}
