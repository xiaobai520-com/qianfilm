package provider

import (
	"context"
	"math"
	"net/http"
	"strings"

	"qianfilm/internal/apperr"
)

// 本文件实现「只重新识别某一段内的镜头」。
//
// 背景：原来的 shot-layout 整个任务都以「整集」为单位 —— 提示词里的 currentShots
// 是整集全部镜头，结果也整集替换。用户想改第二段的分法时，只能把整集重排一遍，
// 前面已经调好的分段、后面已经生成的视频全都被打乱，代价完全不成比例。
//
// 这里走的就是同一套生成链路（GenerateStoryboard），只在两头加范围：
//   - 进入前：把 episode 的 script + shots + videoSegments 收窄到这一段的镜头，
//     提示词里只出现这一段的内容；
//   - 回来后：把这一段的结果替换进去，其余镜头的 id 与内容一个字节都不动，
//     分段结构按「原位置换」重排。
//
// 关键取舍：段内镜头的 id 会变（模型重排就是重新分镜），所以不尝试保留旧 id ——
// 保留旧 id 会和「拆镜/合镜」直接冲突。旧镜头的视频/图会随镜头一起消失，
// 这正是用户点「重新识别这一段」时期望的语义，并且可从项目修订历史找回。

// SegmentScope 描述这次要重排的分段范围（世界坐标无关，纯镜头下标）。
type SegmentScope struct {
	// SegmentIndex 是分段在本集 videoSegments 里的下标（0 基）。
	SegmentIndex int
	// ShotIDs 是这一段现有的镜头 id，按顺序。
	ShotIDs []string
}

// shotLayoutScopeOf 从 job input 里读「只重排某一段」的范围。
//
// 前端传 segmentShotIds（段内镜头 id 列表）。不用 segmentId 的原因：
// 段 id 就是段首镜 id，一旦段内镜头被重排，这个 id 就失效了；
// 传完整 id 列表可以让服务端严格校验「这些镜头确实连续且属于同一段」。
func ShotLayoutScopeOf(episode map[string]any, input map[string]any) *SegmentScope {
	raw := stringSliceOf(input["segmentShotIds"])
	if len(raw) == 0 {
		return nil
	}
	// 校验：必须全部存在于本集，且在原 shots 里连续。
	order := map[string]int{}
	all := shotMapsOf(episode["shots"])
	for i, s := range all {
		order[strOf(s["id"])] = i
	}
	first, ok := order[raw[0]]
	if !ok {
		return nil
	}
	for i, id := range raw {
		pos, ok := order[id]
		if !ok || pos != first+i {
			// The caller rejects a stale scope rather than falling back to the episode.
			return nil
		}
	}
	return &SegmentScope{SegmentIndex: -1, ShotIDs: raw}
}

// segmentRangeOf 在 episode.shots 里定位这段镜头的 [start,end) 下标。
func segmentRangeOf(episode map[string]any, ids []string) (int, int, bool) {
	if len(ids) == 0 {
		return 0, 0, false
	}
	all := shotMapsOf(episode["shots"])
	start := -1
	for i, s := range all {
		if strOf(s["id"]) == ids[0] {
			start = i
			break
		}
	}
	if start < 0 || start+len(ids) > len(all) {
		return 0, 0, false
	}
	for i, id := range ids {
		if strOf(all[start+i]["id"]) != id {
			return 0, 0, false
		}
	}
	return start, start + len(ids), true
}

// scriptForSegment 从整集剧本里裁出「这一段」对应的原文。
//
// 为什么不直接把整集剧本发过去：提示词里给了整集 script，模型就会按整集重新分镜，
// 段落范围就白限了。这里按镜头描述/对白在剧本里的位置往回找，找到就切片，
// 找不到就退回「本段镜头的描述 + 对白拼接」——模型仍能据此重排，
// 只是少了上下文，不会把别的段带进来。
func scriptForSegment(episode map[string]any, shotIDs []string) string {
	all := shotMapsOf(episode["shots"])
	want := map[string]bool{}
	for _, id := range shotIDs {
		want[id] = true
	}
	// 本段镜头的原文片段（描述 + 对白），用于在整集剧本里定位。
	var anchors []string
	for _, s := range all {
		if !want[strOf(s["id"])] {
			continue
		}
		if d := strings.TrimSpace(strOf(s["description"])); d != "" {
			anchors = append(anchors, d)
		}
	}
	script := strOf(episode["script"])
	if script != "" && len(anchors) > 0 {
		// 用首尾锚点在剧本里夹出一段：首锚点往前退到最近的空行，尾锚点往后推到空行。
		head := strings.Index(script, truncate(anchors[0], 20))
		tail := -1
		if len(anchors) > 1 {
			tail = strings.Index(script, truncate(anchors[len(anchors)-1], 20))
		}
		if head >= 0 {
			if tail < head {
				tail = len(script)
			} else {
				tail += len(truncate(anchors[len(anchors)-1], 20))
			}
			// 向前退到段落开头，避免从半句话切开。
			for head > 0 && script[head-1] != '\n' {
				head--
			}
			// 向后扩到段落结尾。
			for tail < len(script) && script[tail] != '\n' {
				tail++
			}
			chunk := strings.TrimSpace(script[head:tail])
			if chunk != "" {
				return chunk
			}
		}
	}
	// 定位失败：退回本段镜头自己的文字。
	var parts []string
	for _, s := range all {
		if !want[strOf(s["id"])] {
			continue
		}
		parts = append(parts, strOf(s["description"]))
		if d := strings.TrimSpace(strOf(s["dialogue"])); d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, "\n")
}

// GenerateStoryboardSegment 只重排某一段的镜头，其余镜头原样保留。
//
// 返回的 shots / videoSegments 仍是**整集**的完整结果，
// finish.go 那条「整集替换」的写回逻辑不用改。
func GenerateStoryboardSegment(ctx context.Context, client *http.Client, cfg *Config, project, episode map[string]any, input map[string]any, scope *SegmentScope) (map[string]any, error) {
	start, end, ok := segmentRangeOf(episode, scope.ShotIDs)
	if !ok {
		return nil, apperr.WithStatus(409, "这一段镜头已经被修改过，请刷新后重试")
	}
	all := shotMapsOf(episode["shots"])
	before := all[:start]
	// 深拷贝目标段：直接用同一批 map 会被下游就地改掉（duration/timing 等）。
	target := make([]map[string]any, 0, end-start)
	for _, s := range all[start:end] {
		target = append(target, cloneMap(s))
	}
	after := all[end:]

	// 收窄 episode：script / shots 都只留这一段。
	batchEpisode := cloneMap(episode)
	batchEpisode["script"] = scriptForSegment(episode, scope.ShotIDs)
	targetAny := make([]any, 0, len(target))
	for _, s := range target {
		targetAny = append(targetAny, s)
	}
	batchEpisode["shots"] = targetAny
	delete(batchEpisode, "videoSegments")

	// 段内预算：这一段的时长就是它现有镜头的时长之和（不是整集片长）。
	// 否则模型会按整集目标把这一段撑成好几分钟。
	sum := 0.0
	for _, s := range target {
		d := floatOf(s["duration"])
		if d <= 0 {
			d = 5
		}
		sum += d
	}
	batchProject := cloneMap(project)
	batchProject["duration"] = max(1, int(math.Round(sum)))
	batchProject["storyboardWorkspace"] = project["creationMode"]
	batchProject["creationMode"] = "canvas"

	segmentConfig := *cfg
	previousGeneration, _ := target[0]["generation"].(map[string]any)
	model, resolution := ResolveVideoSelection(previousGeneration, &segmentConfig)
	segmentConfig.VideoModel = model
	out, err := generateStoryboard(ctx, client, &segmentConfig, "shot-layout", batchProject, batchEpisode, input, true)
	if err != nil {
		return nil, err
	}
	newShots := shotMapsOf(out["shots"])
	if len(newShots) == 0 {
		return nil, apperr.WithStatus(502, "模型没有返回这一段的分镜，本次未修改项目")
	}
	newGroups, _ := out["videoSegments"].([][]string)
	if len(newGroups) == 0 || len(newGroups[0]) == 0 {
		return nil, apperr.WithStatus(502, "模型未返回有效的视频分段，本次未修改项目")
	}
	for _, shot := range newShots {
		// Replaced shots have new IDs; carry the selected video model forward.
		if model != "" {
			generation, _ := shot["generation"].(map[string]any)
			generation = cloneMap(generation)
			generation["model"] = model
			if resolution != "" {
				generation["resolution"] = resolution
			}
			shot["generation"] = generation
		}
		duration := floatOf(shot["duration"])
		ResizeStaging(shot, duration, duration)
	}

	// 合并：前段原样 + 新段 + 后段原样。
	merged := make([]map[string]any, 0, len(before)+len(newShots)+len(after))
	merged = append(merged, before...)
	merged = append(merged, newShots...)
	merged = append(merged, after...)
	mergedAny := make([]any, 0, len(merged))
	for _, s := range merged {
		mergedAny = append(mergedAny, s)
	}

	segments := rebuildSegments(episode, scope.ShotIDs, newGroups, merged)

	return map[string]any{
		"shots":         mergedAny,
		"videoSegments": segments,
		"model":         cfg.TextModel,
		"usage":         out["usage"],
		"scope": map[string]any{
			"segmentShotIds": scope.ShotIDs,
			"replaced":       len(target),
			"produced":       len(newShots),
		},
	}, nil
}

// rebuildSegments 把「这一段」替换后的分段结构算出来。
func rebuildSegments(episode map[string]any, oldIDs []string, newGroups [][]string, merged []map[string]any) []any {
	oldSet := map[string]bool{}
	for _, id := range oldIDs {
		oldSet[id] = true
	}
	newSet := map[string]bool{}
	for _, group := range newGroups {
		for _, id := range group {
			newSet[id] = true
		}
	}
	replacement := segmentGroupsOf(newGroups)

	existing, _ := episode["videoSegments"].([]any)
	byShot := map[string][]any{}
	for _, g := range existing {
		group, _ := g.([]any)
		hit := false
		for _, id := range group {
			if oldSet[strOf(id)] {
				hit = true
				break
			}
		}
		if hit {
			continue
		}
		for _, id := range group {
			byShot[strOf(id)] = group
		}
	}
	var ordered []any
	inserted := false
	for _, s := range merged {
		id := strOf(s["id"])
		if newSet[id] {
			if !inserted {
				ordered = append(ordered, replacement...)
				inserted = true
			}
			continue
		}
		if oldSet[id] {
			continue
		}
		if group := byShot[id]; len(group) == 0 {
			ordered = append(ordered, []any{id})
		} else if strOf(group[0]) == id {
			ordered = append(ordered, group)
		}
	}
	if !inserted {
		ordered = append(ordered, replacement...)
	}
	return ordered
}
