package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
	"qianfilm/internal/storage"
)

// assetNameKey 对齐原版 asset-recognition.mjs 的 key()：
// NFKC + 去空白 + 小写。多集识别时模型经常把同一个名字写成
// 「Umuwewele Kwembe」「Umuwewele  Kwembe」「Ｕｍｕｗｅｗｅｌｅ」，
// 不做归一化就会被当成新资产重复建一遍（第 2 集起资产库成倍膨胀）。
func assetNameKey(v string) string {
	var sb strings.Builder
	for _, r := range v {
		// 全角 ASCII（！-～）折成半角，全角空格 U+3000 当空白处理。
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		switch r {
		case ' ', '\t', '\r', '\n', '\u00A0', '\u3000':
			continue
		}
		sb.WriteRune(unicode.ToLower(r))
	}
	return sb.String()
}

// finish 对应原 worker.mjs 的 finish()：按 kind 把结果写回项目。
// batch 类任务 index+1 < total 时回 queued 并写进度。
func (w *Worker) finish(job *model.Job, kind string, input, result map[string]any) error {
	if job.Kind == model.JobSegmentEnhance {
		delete(input, "enhanceSegment")
		input["segmentVideo"] = result["video"]
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		return w.store.SetJobTerminal(job.ID, "completed", 100, "", raw)
	}
	if provider.IsCanvasResultJob(job.Kind) || job.Kind == model.JobBonnieAudio {
		return w.advanceJob(job, kind, input, result)
	}
	// library 类任务不经过项目。
	if _, ok := input["library"]; ok {
		return w.finishLibrary(job, kind, input, result)
	}
	if err := w.applyProjectResult(job, kind, input, result); err != nil {
		return err
	}
	// 画布节点：逐项推进而不是一次收尾。
	//
	// 判据是 job.Kind 而不是 kind —— 展开后 kind 已经变成 image/video/speech/text，
	// 用 kind 判会把画布节点当成普通单次任务直接标 completed，
	// 后面的节点永远不会被跑到（用户看到的是「只生成了一个节点就结束了」）。
	if job.Kind == "canvas-node" {
		return w.advanceCanvasJob(job, input, result)
	}
	return w.advanceJob(job, kind, input, result)
}

// expectRevision 任务执行期间的项目版本基准（乐观锁）。
// 客户端未带 revision 的旧任务按 0 处理，退化为不校验。
func expectRevision(input map[string]any) int64 {
	if v, ok := input["revision"].(float64); ok {
		return int64(v)
	}
	return 0
}

// applyCanvasNodeResult 把生成结果写回画布节点自身的 data。
//
// 写入的字段与前端节点渲染一一对应：
//
//	text  → data.text          纯文本
//	image → data.imageUrl      图片地址
//	video → data.videoUrl      视频地址（+ data.lastFrame 供下游当首帧）
//	audio → data.audioUrl      音频地址
//
// 另外统一写 status / model / taskId，前端据此决定「这个节点是不是在跑、跑完了没」。
// status 必须是节点自己持有而不是从任务中心推 —— 用户刷新页面后任务中心还在，
// 但画布上的节点要从自己的 data 里直接知道「我这张图是哪次生成出来的」。
//
// 节点可能位于子画布（subflow）里，所以查找要走 canvas.FindNode 那套逻辑
// （含一层 subflow）。这里直接操作 map，因为 project 是 map 形态。
func applyCanvasNodeResult(project map[string]any, input, result map[string]any) error {
	nodeID := canvasNodeID(input)
	if nodeID == "" {
		return apperr.New("画布节点编号缺失")
	}
	node, parent := findCanvasNodeMap(project, nodeID)
	if node == nil {
		return apperr.Conflict("画布节点已删除，本次结果未保存")
	}
	if kind := str(input[canvas.TargetNodeKind]); kind != "" && kind != strOfNode(node, "kind") {
		return apperr.Conflict("画布节点类型已变化，本次结果未保存")
	}
	delete(node, "error")
	data, _ := node["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
		node["data"] = data
	}
	// 结果里的地址字段名不统一（图片 url / 视频 video / 配音 url），
	// 逐个认，认到哪个写哪个。
	if url, _ := result["url"].(string); url != "" {
		// 图片与配音都用 url；靠节点自身 kind 决定写到哪个字段。
		switch strOfNode(node, "kind") {
		case "audio":
			data["audioUrl"] = url
		default:
			data["imageUrl"] = url
		}
	}
	// 配音结果也可能直接放在 audioUrl 字段（GenerateSpeech 返回的结构）。
	if v, _ := result["audioUrl"].(string); v != "" {
		data["audioUrl"] = v
	}
	if v, _ := result["video"].(string); v != "" {
		data["videoUrl"] = v
	}
	if v, _ := result["lastFrame"].(string); v != "" {
		data["lastFrame"] = v
	}
	if v, _ := result["text"].(string); v != "" {
		data["text"] = v
	}
	if strOfNode(node, "kind") == "shot-breakdown" {
		data["shots"] = result["shots"]
	}
	if subtitles, ok := result["timelineSubtitles"]; ok && strOfNode(node, "kind") == "timeline" {
		data["timelineSubtitles"] = subtitles
	}
	if _, video := result["video"].(string); video {
		if width := result["width"]; width != nil {
			data["videoWidth"] = width
		}
		if height := result["height"]; height != nil {
			data["videoHeight"] = height
		}
	}
	if v, _ := result["model"].(string); v != "" {
		data["model"] = v
	}
	if v, _ := result["duration"]; v != nil {
		// 配音结果带回实际时长，节点里存着，下游拼接时能直接用。
		data["duration"] = v
	}
	// 版本历史：每个节点保留最近 20 次产出。
	//
	// 画布上「再跑一次」是常态（改一句提示词重出）。不给历史的话，
	// 用户手滑点了运行，上一张满意的图就永久没了 —— 画布没有「撤销」。
	versions, _ := data["versions"].([]any)
	entry := map[string]any{
		"kind": strOfNode(node, "kind"), "model": result["model"],
		"createdAt": time.Now().UTC().Format(time.RFC3339),
	}
	for _, key := range []string{"imageUrl", "videoUrl", "audioUrl", "text"} {
		if v, ok := data[key]; ok {
			entry[key] = v
		}
	}
	versions = append(versions, entry)
	if len(versions) > 20 {
		versions = versions[len(versions)-20:]
	}
	data["versions"] = versions
	data["status"] = "completed"
	if parent != nil {
		// 子画布节点：父节点也要标记「有过更新」，前端据此刷新子流程缩略图。
		parent["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
	}
	return nil
}

// findCanvasNodeMap 在 project.canvas（含一层 subflow）里按 id 找节点，
// 同时返回所属的子画布节点（顶层节点返回 nil）。
func findCanvasNodeMap(project map[string]any, nodeID string) (node, parent map[string]any) {
	board, _ := project["canvas"].(map[string]any)
	if board == nil {
		return nil, nil
	}
	nodes, _ := board["nodes"].([]any)
	for _, raw := range nodes {
		n, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strOfNode(n, "id") == nodeID {
			return n, nil
		}
		sub, _ := n["subflow"].(map[string]any)
		if sub == nil {
			continue
		}
		subNodes, _ := sub["nodes"].([]any)
		for _, rawSub := range subNodes {
			sn, ok := rawSub.(map[string]any)
			if !ok {
				continue
			}
			if strOfNode(sn, "id") == nodeID {
				return sn, n
			}
		}
	}
	return nil, nil
}

func strOfNode(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// withSceneAssociation 在分镜识别结果里补一个场景 id 再落库。
//
// 【为什么不在 ValidateResult 里补】那里只有 TextProject/TextShot 的精简结构，
// TextAsset 没有 image 字段，判断不出「这个场景到底有没有图」，也拿不到整集镜头
// 做邻居推断。落库这一步手里是完整 project，所以场景回填放在这里，
// 与 provider.selectedReferences() 调用同一套 function。
//
// 【为什么要落库而不是每次生成时现算】selectedReferences() 的回填只影响
// 「组装视频请求体」那一刻；库里 shot.assetAssociations.ids 没变，于是
// 镜头卡片的「场景」行永远显示「未挂场景资产」，用户以为场景没被识别到。
// 落库后界面、提示词、参考图三处读的是同一份数据。
//
// 只补场景、只在「本镜一个场景都没有」时补、只补唯一能认出来的那个。
func withSceneAssociation(project map[string]any, assoc any, shot map[string]any) any {
	out, _ := assoc.(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	ids := []any{}
	switch raw := out["ids"].(type) {
	case []any:
		ids = append(ids, raw...)
	case []string:
		for _, id := range raw {
			ids = append(ids, id)
		}
	}
	known := map[string]bool{}
	for _, id := range ids {
		if s, ok := id.(string); ok {
			known[s] = true
		}
	}
	// 已经有场景就不动：那是模型或用户自己选的，回填不能覆盖。
	for _, a := range assetsOfWorker(project) {
		if known[strOfNode(a, "id")] && strOfNode(a, "kind") == "scene" {
			out["ids"] = ids
			return out
		}
	}
	probe := map[string]any{}
	for k, v := range shot {
		probe[k] = v
	}
	probe["assetAssociations"] = map[string]any{"ids": ids}
	if sc := provider.EnsureSceneAssociation(project, probe); sc != "" && !known[sc] {
		ids = append(ids, sc)
	}
	out["ids"] = ids
	return out
}

// assetsOfWorker 取全部资产（场景回填只需要 kind / id / name / image）。
func assetsOfWorker(project map[string]any) []map[string]any {
	raw, _ := project["assets"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, a := range raw {
		if am, ok := a.(map[string]any); ok {
			out = append(out, am)
		}
	}
	return out
}

// applyProjectResult 按 kind 把结果写进项目；画布节点单独走一条分支。
func (w *Worker) applyProjectResult(job *model.Job, kind string, input, result map[string]any) error {
	if job.Kind == domain.EpisodeMergeJob {
		return w.projects.UpdateCanvasJob(job, func(project, _ map[string]any) error {
			merges, _ := project["episodeMerges"].(map[string]any)
			draft, _ := merges[str(input["mergeId"])].(map[string]any)
			if project["archived"] == true || draft == nil || input["mergeRevision"] != draft["revision"] {
				return apperr.Conflict("合并草稿已更新，请重新导出")
			}
			if input["recognizeTimelineSubtitles"] == true {
				board, _ := draft["board"].(map[string]any)
				node, _ := findCanvasNodeMap(map[string]any{"canvas": board}, domain.EpisodeMergeTimelineID)
				if node == nil {
					return apperr.Conflict("合并草稿已更新，请重新打开")
				}
				data, _ := node["data"].(map[string]any)
				data["timelineSubtitles"] = result["timelineSubtitles"]
				draft["revision"] = draft["revision"].(float64) + 1
				return nil
			}
			draft["export"] = map[string]any{"video": result["video"], "url": result["video"], "format": "mp4",
				"duration": result["duration"], "width": result["width"], "height": result["height"], "createdAt": time.Now().UTC()}
			draft["exportRevision"] = draft["revision"]
			draft["exportRatio"] = result["ratio"]
			return nil
		})
	}
	// 画布节点结果写回节点自身，不进资产表也不进镜头。
	//
	// 这是 2 代画布最根本的一条：节点是独立产物。
	// 把画布生成的图写进 project.assets 会造成两种污染：
	//   1. 资产面板被一次性的草稿图塞满；
	//   2. 同一张图既在画布里、又在资产里，用户在资产里删掉它，画布节点跟着空掉。
	// 所以这里单独一条分支，不落到下面的 switch。
	if canvasNodeID(input) != "" {
		// Merge into the latest project under the row lock: another node's
		// result may have advanced the revision while this one was generating.
		return w.projects.UpdateForWorker(job.ProjectID, 0, func(project map[string]any) error {
			return applyCanvasNodeResult(project, input, result)
		})
	}

	episodeID, _ := input["episodeId"].(string)

	// 回收站待写条目：在项目事务里只做纯计算（收集旧镜头/旧素材），
	// 事务提交成功后再落库。放在事务里插别的表，一旦项目更新回滚，
	// 回收站记录却写进去了 —— 用户会看到「回收站里有、项目里也还在」的幽灵条目。
	var pending []model.RecycleItem

	// 对齐原版 store.update(id, job.input.revision, fn)：任务执行期间
	// 用户改过项目（revision 变了）就放弃写回，避免覆盖用户编辑。
	// 客户端未带 revision 的旧任务按 0 处理，退化为不校验。
	err := w.projects.UpdateForWorker(job.ProjectID, expectRevision(input), func(project map[string]any) error {
		episode := findEpisode(project, episodeID)
		switch kind {
		case "subtitle-align":
			if analyses, ok := result["shots"].(map[string]any); ok {
				for id, analysis := range analyses {
					if shot := findShot(episode, id); shot != nil {
						shot["subtitleAnalysis"] = analysis
					}
				}
				break
			}
			shotID, _ := input["shotId"].(string)
			if shot := findShot(episode, shotID); shot != nil {
				shot["subtitleAnalysis"] = result
			}
		case "summary":
			project["outline"] = result["outline"]
			project["outlineAnalysis"] = map[string]any{
				"source":    joinScripts(project),
				"model":     result["model"],
				"createdAt": time.Now().UTC().Format(time.RFC3339),
			}
			project["outlineConfirmed"] = false
		case "shot-links":
			shotID, _ := input["shotId"].(string)
			if shot := findShot(episode, shotID); shot != nil {
				shot["assetAssociations"] = withSceneAssociation(project, result["assetAssociations"], shot)
				delete(shot, "referenceAssetIds")
			}
		case "rewrite":
			drafts, _ := project["textDrafts"].([]any)
			mode, _ := input["mode"].(string)
			original, _ := input["original"].(string)
			text, _ := result["text"].(string)
			drafts = append(drafts, map[string]any{
				"id": job.ID, "episodeId": episodeID, "mode": mode,
				"original": original, "text": text,
				"source": w.cfg().Mode, "createdAt": time.Now().UTC().Format(time.RFC3339),
			})
			if len(drafts) > 5 {
				drafts = drafts[len(drafts)-5:]
			}
			project["textDrafts"] = drafts
		case "outline":
			project["textDrafts"] = []any{}
			if originalScript, ok := result["originalScript"]; ok {
				project["originalScript"] = originalScript
			}
			project["outline"] = result["outline"]
			project["outlineConfirmed"] = false
			if eps, ok := result["episodes"].([]any); ok {
				newEps := make([]map[string]any, 0, len(eps))
				for _, e := range eps {
					em, _ := e.(map[string]any)
					newEps = append(newEps, map[string]any{
						"id":              providerNewID(),
						"title":           em["title"],
						"script":          em["script"],
						"scriptConfirmed": false,
						"assetsConfirmed": false,
						"assetIds":        []any{},
						"shots":           []any{},
						"export":          nil,
					})
				}
				project["episodes"] = newEps
				project["episodeCount"] = len(newEps)
			}
		case "next-episode":
			return appendNextEpisode(project, result)
		case "assets":
			if episode == nil {
				return apperr.New("分集不存在")
			}
			ids, err := mergeAssets(project, episode, result["assets"])
			if err != nil {
				return err
			}
			used, recognized, err := recognizedEpisodeAssetIDs(episode, project["assets"], ids)
			if err != nil {
				return err
			}
			if len(used) == 0 {
				if strings.TrimSpace(str(episode["script"])) == "" {
					return apperr.WithStatus(422, "本集还没有剧本内容，请先完善剧本再识别资产")
				}
				return apperr.WithStatus(502, "本集未识别到任何资产：请检查剧本是否写清了出场角色、场景和道具")
			}
			episode["assetIds"] = used
			episode["recognizedAssetIds"] = recognized
			episode["assetsConfirmed"] = false
			return nil
		case "shots", "shot-layout":
			if episode == nil {
				return apperr.New("分集不存在")
			}
			shots, _ := result["shots"].([]any)
			if input["segmentShotIds"] == nil {
				for _, raw := range shots {
					if shot, ok := raw.(map[string]any); ok {
						duration := floatOf(shot["duration"])
						provider.ResizeStaging(shot, duration, duration)
					}
				}
			}
			// 分段重新划分后，旧视频仍可从本集播放；不按段序号绑到新镜头。
			preserveSegmentVideos(episode, shots)
			pending = append(pending, captureReplacedShots(job, project, episode, shots)...)
			episode["shots"] = shots
			if segs, ok := result["videoSegments"]; ok {
				episode["videoSegments"] = segs
			} else {
				episode["videoSegments"] = []any{}
			}
			if input["segmentShotIds"] == nil {
				if st, ok := result["shotTiming"]; ok {
					episode["shotTiming"] = st
				} else {
					delete(episode, "shotTiming")
				}
			}
			episode["export"] = nil
		case "shot-image":
			if episode == nil {
				return apperr.New("分集不存在")
			}
			shotID, _ := input["shotId"].(string)
			shot := findShot(episode, shotID)
			if shot == nil {
				return apperr.New("分镜不存在")
			}
			url, _ := result["url"].(string)
			// 旧分镜图被新图覆盖：先记进回收站（imageVersions 只留 20 条，
			// 且用户未必知道去版本列表里翻）。
			if old := str(shot["image"]); old != "" && old != url {
				pending = append(pending, captureMedia(job, project, episode, "image", "分镜图",
					[]mediaRef{{ShotID: shotID, URL: old}})...)
			}
			shot["image"] = url
			versions, _ := shot["imageVersions"].([]any)
			versions = append(versions, map[string]any{
				"url": url, "model": result["model"],
				"createdAt": time.Now().UTC().Format(time.RFC3339),
			})
			if len(versions) > 20 {
				versions = versions[len(versions)-20:]
			}
			shot["imageVersions"] = versions
			episode["export"] = nil
		case "image":
			if boolFlag(input["sceneOverhead"]) {
				asset := findAsset(project, str(input["assetId"]))
				url := str(result["url"])
				if str(asset["kind"]) != "scene" || boolFlag(asset["archived"]) || url == "" {
					return apperr.New("无法保存场景俯视图")
				}
				source := str(result["overheadSource"])
				if storage.Canonical(str(asset["image"])) != storage.Canonical(source) {
					return apperr.Conflict("场景参考图已更新，请重新生成俯视图")
				}
				asset["sceneOverhead"] = map[string]any{"url": url, "source": source}
			} else if n := intOf(input["sceneViewCount"]); n > 0 {
				if err := applySceneViewResult(project, input, result, n); err != nil {
					return err
				}
			} else if err := applyAssetImage(project, input, result); err != nil {
				return err
			}
		case provider.VoiceDesignJob:
			return applyVoiceDesign(findAsset(project, str(input["assetId"])), result, job.ID)
		case "speech":
			url, _ := result["url"].(string)
			if shotID, ok := input["shotId"].(string); ok && shotID != "" {
				if episode == nil {
					return apperr.New("分集不存在")
				}
				shot := findShot(episode, shotID)
				if shot == nil {
					return apperr.New("分镜不存在")
				}
				if narr, _ := input["narration"].(bool); narr {
					// 旁白：产物不进 dubbing（那条链是「按台词逐句配音」），
					// 而是写进 shot.narration.url，紧接着被下一次视频请求
					// 当作 reference_audio 发给模型。
					applyNarrationResult(shot, input, result)
				} else if preview, ok := input["preview"].(bool); ok && preview {
					shot["speechPreview"] = speechPreviewRecord(input, result)
				} else if lineID, ok := input["lineId"].(string); ok && lineID != "" {
					// 对齐 dubbing.mjs saveDubResult：版本追加到台词，自动顺延下一句起点。
					if err := saveDubResult(episode, shot, input, result); err != nil {
						return err
					}
				} else {
					shot["dubbing"] = map[string]any{"url": url, "model": result["model"]}
				}
			} else {
				assetID, _ := input["assetId"].(string)
				asset := findAsset(project, assetID)
				if asset == nil {
					return apperr.New("资产不存在")
				}
				name, _ := asset["name"].(string)
				model_, _ := result["model"].(string)
				if preview, ok := input["preview"].(bool); ok && preview {
					applyCharacterSpeechPreview(asset, input, result)
				} else {
					asset["audio"] = url
					asset["audioName"] = name + " · " + model_
				}
			}
		case "video":
			if episode == nil {
				return apperr.New("分集不存在")
			}
			// 分段视频：对齐 segment-core.js applySegmentVideo，结果分发到段内每个镜头。
			if segID, ok := input["segmentId"].(string); ok && segID != "" {
				pending = append(pending, captureSegmentVideos(job, project, episode, segID)...)
				if err := applySegmentVideo(episode, segID, result); err != nil {
					return err
				}
				applyAutoDubbing(episode, result)
				break
			}
			shotID, _ := input["shotId"].(string)
			shot := findShot(episode, shotID)
			if shot == nil {
				return apperr.New("分镜不存在")
			}
			videoURL, _ := result["video"].(string)
			if old := str(shot["video"]); old != "" && old != videoURL {
				pending = append(pending, captureMedia(job, project, episode, "video", "镜头视频",
					[]mediaRef{{ShotID: shotID, URL: old}})...)
			}
			shot["video"] = videoURL
			shot["videoSource"] = "live"
			shot["sourceStart"] = 0
			delete(shot, "previewVideo")
			shot["generatedLastFrame"] = result["lastFrame"]
			versions, _ := shot["videoVersions"].([]any)
			versions = append(versions, map[string]any{
				"url": videoURL, "lastFrame": result["lastFrame"],
				"model": result["model"], "generatedAudio": result["generatedAudio"],
				"createdAt": time.Now().UTC().Format(time.RFC3339),
			})
			if len(versions) > 20 {
				versions = versions[len(versions)-20:]
			}
			shot["videoVersions"] = versions
			episode["export"] = nil
			applyAutoDubbing(episode, result)
		case "render":
			if episode == nil {
				return apperr.New("分集不存在")
			}
			episode["export"] = result
		default:
			return apperr.New("未知生成类型")
		}
		return nil
	})
	if err != nil {
		return err
	}
	w.saveRecycle(pending)
	return nil
}

// advanceJob 推进任务状态：batch 逐项回 queued，非批次直接 completed。
func (w *Worker) advanceJob(job *model.Job, kind string, input, result map[string]any) error {
	record := map[string]any{"kind": kind, "model": result["model"], "usage": result["usage"]}
	if job.Kind == "batch" {
		targets, _ := input["targets"].([]any)
		index := 0
		if v, ok := input["index"].(float64); ok {
			index = int(v)
		}
		setTargetDone(input, index, true)
		index++
		total := len(targets)
		next := cloneMap(input)
		next["index"] = index
		// 顶层的 remoteTask 属于「这一项」的服务商任务快照，绝不能跟着批次传给下一项：
		// 下一项的请求体不同 → 指纹对不上 → GenerationCheckpoint 直接 409
		// 「镜头或生成配置已发生变化，不能复用上次的服务商任务」。
		// 快照已经按项写进 targets[i].remoteTask，这里把顶层那份清掉。
		delete(next, "remoteTask")
		results, _ := input["results"].([]any)
		next["results"] = append(results, record)
		// revision 更新为当前项目版本，下一批执行时校验用。
		if _, rev, err := w.projects.GetForWorker(job.ProjectID); err == nil {
			next["revision"] = rev
		}
		raw, _ := json.Marshal(next)
		if index >= total {
			if err := w.store.SetJobInput(job.ID, raw); err != nil {
				return err
			}
			return w.store.SetJobTerminal(job.ID, "completed", 100, "")
		}
		if err := w.store.SetJobInput(job.ID, raw); err != nil {
			return err
		}
		// 取消后不再排队：RequeueBatch 命中 0 行（status=cancelled）时返回
		// errJobInactive，直接把这次推进视为结束，而不是把任务改回 queued。
		if err := w.store.RequeueBatch(job.ID, index*100/total); err != nil {
			if errors.Is(err, errJobInactive) {
				return nil
			}
			return err
		}
		return nil
	}

	// 非批次：记录 results 并完成。
	stored, err := w.store.GetJob(job.ID)
	if err != nil {
		return err
	}
	storedInput := map[string]any{}
	_ = json.Unmarshal([]byte(stored.Input), &storedInput)
	results, _ := storedInput["results"].([]any)
	if textRecords, ok := result["textUsageRecords"].([]any); ok && len(textRecords) > 0 {
		results = textRecords
	} else {
		results = append(results, record)
	}
	storedInput["results"] = results
	if job.Kind == model.JobBonnieAudio {
		key := repo.MediaKey(str(result["url"]))
		if ext := path.Ext(key); ext != ".mp3" && ext != ".wav" {
			return apperr.New("音频模型没有返回可用的音频文件")
		}
		storedInput["audioResult"] = model.BonnieAudioResult{URL: key, Model: str(result["model"])}
		raw, err := json.Marshal(storedInput)
		if err != nil {
			return err
		}
		return w.store.SetJobTerminal(job.ID, "completed", 100, "", raw)
	}
	if provider.IsCanvasResultJob(job.Kind) {
		storedInput["resultText"] = result["text"]
		raw, err := json.Marshal(storedInput)
		if err != nil {
			return err
		}
		return w.store.SetJobTerminal(job.ID, "completed", 100, "", raw)
	}
	raw, _ := json.Marshal(storedInput)
	if err := w.store.SetJobInput(job.ID, raw); err != nil {
		return err
	}
	return w.store.SetJobTerminal(job.ID, "completed", 100, "")
}

// speechPreviewRecord 记下「这段样音是用什么嗓子合成的」。
//
// 只记 url / voiceId 不够：AI 按人物资料设计音色时，很多时候是**同一个基底音色 +
// 不同 pitch**（或者只改语速）。前端拿 voiceId 比值判断「样音过期没」，就会认定
// 还是当前音色，于是用户点了试听，听到的却是设计之前那版 ——
// 2026-11-19 原话：「我在角色配音里面听不到我 AI 生成的音色」。
// 把 pitch/style 一起记下来，前端才能准确判断这段样音是不是当前嗓子的。
func speechPreviewRecord(input, result map[string]any) map[string]any {
	rec := map[string]any{
		"url": result["url"], "model": result["model"],
		"voiceId": input["voiceId"], "speed": input["speed"],
	}
	if v, ok := input["pitch"]; ok && v != nil {
		rec["pitch"] = v
	}
	if v := str(input["style"]); v != "" {
		rec["style"] = v
	}
	if v := str(input["speechText"]); v != "" {
		rec["text"] = v
	}
	return rec
}

func applyCharacterSpeechPreview(asset, input, result map[string]any) {
	key := "speechPreview"
	if provider.IsSeedAudioModel(str(result["model"])) {
		key = "seedAudioPreview"
	}
	asset[key] = speechPreviewRecord(input, result)
}

// applyNarrationResult 把旁白合成结果写回 shot.narration。
//
// 保留用户先前在「旁白配置」里填的东西（voiceId/speed/text/enabled），只覆盖
// url —— 否则用户生成一次音频，弹窗里刚改的语速就被悄悄改回默认值了。
func applyNarrationResult(shot, input, result map[string]any) {
	url := str(result["url"])
	if url == "" {
		return
	}
	next := map[string]any{}
	if prev, ok := shot["narration"].(map[string]any); ok {
		for k, v := range prev {
			next[k] = v
		}
	}
	next["enabled"] = true
	next["url"] = url
	for _, k := range []string{"voiceId", "speed", "pitch"} {
		if v, ok := input[k]; ok && v != nil {
			next[k] = v
		}
	}
	if v := str(input["speechText"]); v != "" {
		next["text"] = v
	}
	if v := str(result["model"]); v != "" {
		next["model"] = v
		// 叫「旁白音色」而不是「旁白」：这条音频是音色参考，不是成片旁白本身。
		next["name"] = "旁白音色 · " + v
	}
	next["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
	shot["narration"] = next
}

// finishLibrary 处理 library 类任务（全局素材库的图/音）。
func (w *Worker) finishLibrary(job *model.Job, kind string, input, result map[string]any) error {
	return w.updateLibrary(job, input, func(asset map[string]any) error {
		if kind == provider.VoiceDesignJob {
			return applyVoiceDesign(asset, result, job.ID)
		}
		if kind == "speech" {
			url, _ := result["url"].(string)
			if preview, ok := input["preview"].(bool); ok && preview {
				applyCharacterSpeechPreview(asset, input, result)
			} else {
				name, _ := asset["name"].(string)
				model_, _ := result["model"].(string)
				asset["audio"] = url
				asset["audioName"] = name + " · " + model_
			}
			return nil
		}
		// image：与项目路径共用同一套写回规则（applyAssetImageResult）。
		//
		// 旧实现这里无条件 `asset["image"] = url` + syncAssetAppearance()，
		// 完全忽略 input.appearanceId —— 在资产中心点「AI 识别子图」时，
		// 主图被换成识别结果、用户自己加的子形象一张图都没有。
		// 两条路径必须同一套规则，否则同一个按钮在项目里和在资产中心里结果不一样。
		return applyAssetImageResult(asset, input, result)
	}, result)
}

// applyAssetImageResult 把一张生图结果写回**单份资产**（项目内资产或素材库条目）。
//
// 规则（两条路径共用，勿各自复制一份）：
//   - 带 appearanceId 的角色任务 → 只写那一套造型；
//   - 只有主形象可同步到顶层，生成子形象时保留主图；
//   - 不带 appearanceId 的普通生图 → 写顶层并固化进当前造型（老行为不变）。
func applyAssetImageResult(asset map[string]any, input, result map[string]any) error {
	url, _ := result["url"].(string)
	created := map[string]any{
		"url": url, "model": result["model"],
		"createdAt": time.Now().UTC().Format(time.RFC3339),
	}
	lookID, _ := input["appearanceId"].(string)
	referenceMode := str(input["imageReferenceMode"])
	imageLayout := str(result["imageLayout"])
	if imageLayout != "portrait" && imageLayout != "turnaround" {
		imageLayout = ""
	}
	if lookID != "" && str(asset["kind"]) == "character" {
		if have, _ := asset["appearances"].([]any); len(have) == 0 {
			// 素材库老数据没有造型数组：先把顶层固化成「初始造型」，否则找不到目标。
			syncAssetAppearance(asset)
		}
		look := findAppearance(asset, lookID)
		if look == nil {
			return apperr.New("生成的角色造型已不存在")
		}
		if referenceMode == provider.AssetReferenceWithPrompt && isMainLookID(asset, lookID) {
			looks, _ := asset["appearances"].([]any)
			if len(looks) >= 20 {
				return apperr.Conflict("已达 20 套形象上限，请选择一个子形象继续生成")
			}
			name := newAssetLookName(looks)
			description := provider.AssetVisualDescription(asset, lookID)
			lookID = provider.NewID()
			look = map[string]any{"id": lookID, "name": name, "description": description}
			asset["appearances"] = append(looks, look)
			asset["activeAppearanceId"] = lookID
		}
		look["image"] = url
		versions, _ := look["versions"].([]any)
		versions = append(versions, created)
		if len(versions) > 20 {
			versions = versions[len(versions)-20:]
		}
		look["versions"] = versions
		if s, ok := result["source"]; ok {
			look["source"] = s
		}
		// 子形象沿用主图版式；参考图生成固定写入横向设定表版式。
		if imageLayout != "" {
			look["imageLayout"] = imageLayout
		} else if referenceMode != "" {
			look["imageLayout"] = "turnaround"
		} else if !isMainLookID(asset, lookID) {
			if layout := mainLookLayout(asset); layout != "" {
				look["imageLayout"] = layout
			}
		}
		if !isMainLookID(asset, lookID) {
			return nil
		}
		asset["image"] = url
		asset["versions"] = versions
		if imageLayout != "" {
			asset["imageLayout"] = imageLayout
		} else if referenceMode != "" {
			asset["imageLayout"] = "turnaround"
		}
		if s, ok := result["source"]; ok {
			asset["source"] = s
		}
		return nil
	}
	asset["image"] = url
	if imageLayout != "" && str(asset["kind"]) == "character" {
		asset["imageLayout"] = imageLayout
	}
	versions, _ := asset["versions"].([]any)
	versions = append(versions, created)
	if len(versions) > 20 {
		versions = versions[len(versions)-20:]
	}
	asset["versions"] = versions
	// 固化进当前造型（对齐原版 canvas-run 的 a.image=...;syncAppearance(a)），
	// 否则镜头工作台按造型取图时看不到新生成的形象。
	syncAssetAppearance(asset)
	return nil
}

func newAssetLookName(looks []any) string {
	names := make(map[string]bool, len(looks))
	for _, value := range looks {
		look, _ := value.(map[string]any)
		names[str(look["name"])] = true
	}
	for index := 1; ; index++ {
		name := fmt.Sprintf("子形象%02d", index)
		if !names[name] {
			return name
		}
	}
}

// isMainLookID 判断目标是不是用户眼里的「主形象 / 主图」。
//
//   - 空 appearanceId：会投影到 activeAppearance，通常是主形象；
//   - initial：前端兜底的第一套造型，就是「主形象图」；
//   - 没有造型数组时，任何 id 都等价于初始造型；
//   - 造型数组存在但没有 initial 时，第一套就是主形象。
func isMainLookID(asset map[string]any, lookID string) bool {
	if strings.TrimSpace(lookID) == "" || lookID == "initial" {
		return true
	}
	looks, _ := asset["appearances"].([]any)
	if len(looks) == 0 {
		return true
	}
	for _, l := range looks {
		lm, ok := l.(map[string]any)
		if !ok {
			continue
		}
		if str(lm["id"]) == "initial" {
			return str(lm["id"]) == lookID
		}
	}
	// 没有 initial：第一套就是主形象。
	if first, ok := looks[0].(map[string]any); ok {
		return str(first["id"]) == lookID
	}
	return false
}

// mainLookLayout 主形象的三视图/单人图版式。
//
// 「子图就是形象图也是三面图」（用户口径），所以子形象生成完要把版式写回
// 三视图，否则数据里留着 portrait、图和后续提示词各说各话。
func mainLookLayout(asset map[string]any) string {
	looks, _ := asset["appearances"].([]any)
	var main map[string]any
	for _, l := range looks {
		lm, ok := l.(map[string]any)
		if !ok {
			continue
		}
		if str(lm["id"]) == "initial" {
			main = lm
			break
		}
	}
	if main == nil && len(looks) > 0 {
		if lm, ok := looks[0].(map[string]any); ok {
			main = lm
		}
	}
	if main != nil {
		if v := str(main["imageLayout"]); v == "turnaround" || v == "portrait" {
			return v
		}
	}
	if v := str(asset["imageLayout"]); v == "turnaround" || v == "portrait" {
		return v
	}
	return "turnaround"
}

func (w *Worker) updateLibrary(job *model.Job, input map[string]any, fn func(asset map[string]any) error, result map[string]any) error {
	libraryID, _ := input["libraryId"].(string)
	if libraryID == "" {
		return apperr.New("素材库条目不存在")
	}
	var row model.Library
	if err := w.store.db.Where("id = ? AND owner_id = ?", libraryID, job.OwnerID).First(&row).Error; err != nil {
		return apperr.NotFound("素材库条目不存在")
	}
	asset := map[string]any{}
	if err := json.Unmarshal([]byte(row.Data), &asset); err != nil {
		return err
	}
	if err := fn(asset); err != nil {
		return err
	}
	data, _ := json.Marshal(asset)
	row.Data = string(data)
	if err := w.store.db.Save(&row).Error; err != nil {
		return err
	}
	// 推进任务状态（与项目批次同构）。
	if job.Kind == "batch" {
		targets, _ := input["targets"].([]any)
		index := 0
		if v, ok := input["index"].(float64); ok {
			index = int(v)
		}
		setTargetDone(input, index, true)
		index++
		total := len(targets)
		next := cloneMap(input)
		next["index"] = index
		next["revision"] = intOf(asset["revision"]) + 1
		results, _ := input["results"].([]any)
		next["results"] = append(results, map[string]any{"kind": "image", "model": result["model"], "usage": result["usage"]})
		raw, _ := json.Marshal(next)
		if index >= total {
			_ = w.store.SetJobInput(job.ID, raw)
			return w.store.SetJobTerminal(job.ID, "completed", 100, "")
		}
		_ = w.store.SetJobInput(job.ID, raw)
		if err := w.store.RequeueBatch(job.ID, index*100/total); err != nil {
			if errors.Is(err, errJobInactive) {
				return nil
			}
			return err
		}
		return nil
	}
	if job.Kind == provider.VoiceDesignJob {
		return w.advanceJob(job, job.Kind, input, result)
	}
	_ = w.store.SetJobTerminal(job.ID, "completed", 100, "")
	return nil
}

// ---------- 小工具 ----------

// saveDubResult 对齐 dubbing.mjs saveDubResult：把语音结果追加为台词版本。
func saveDubResult(episode, shot map[string]any, input, result map[string]any) error {
	dub, _ := shot["dubbing"].(map[string]any)
	var lines []any
	if dub != nil {
		lines, _ = dub["lines"].([]any)
	}
	lineID, _ := input["lineId"].(string)
	var line map[string]any
	for _, raw := range lines {
		if lm, ok := raw.(map[string]any); ok && lm["id"] == lineID {
			line = lm
			break
		}
	}
	if line == nil {
		return apperr.NotFound("配音台词不存在")
	}
	text, _ := input["speechText"].(string)
	voiceID, _ := input["voiceId"].(string)
	speed, _ := input["speed"].(float64)
	// pitch 跟 voiceId/speed 一样要落进版本：不存的话，下一次核对指纹
	// （dubFingerprint 已把 pitch 算进去）会永远对不上，台词被标成「已过期」。
	pitch, _ := input["pitch"].(float64)
	speakerID, _ := line["speakerId"].(string)
	fp, _ := input["speechFingerprint"].(string)
	model, _ := result["model"].(string)
	version := map[string]any{
		"id": providerNewID(), "url": result["url"], "duration": result["duration"],
		"model": model, "text": text, "voiceId": voiceID, "speed": speed, "pitch": pitch,
		"speakerId": speakerID, "fingerprint": fp, "createdAt": timeNow(),
	}
	// autoStart：新版本启用后按前面的启用台词顺延起点（对齐 saveDubResult 的排布逻辑）。
	if line["autoStart"] == true {
		versions, _ := line["versions"].([]any)
		if len(versions) == 0 {
			// 找到 line 在 lines 里的下标，累计前面启用台词的结束时间。
			idx := -1
			for i, raw := range lines {
				if lm, ok := raw.(map[string]any); ok && lm["id"] == lineID {
					idx = i
					break
				}
			}
			latest := 0.0
			for i := 0; i < idx; i++ {
				lm, ok := lines[i].(map[string]any)
				if !ok || lm["enabled"] == false {
					continue
				}
				var prior map[string]any
				pv, _ := lm["versions"].([]any)
				activeID, _ := lm["activeVersion"].(string)
				for _, v := range pv {
					if vm, ok := v.(map[string]any); ok && vm["id"] == activeID {
						prior = vm
						break
					}
				}
				if prior == nil {
					continue
				}
				start := numOr(lm["start"], 0)
				rate := numOr(lm["playbackRate"], 0)
				if rate == 0 {
					rate = 1
				}
				if end := start + numOr(prior["duration"], 0)/rate + 0.12; end > latest {
					latest = end
				}
			}
			if latest > 0 {
				line["start"] = round3Worker(latest)
			}
		}
	}
	versions, _ := line["versions"].([]any)
	line["versions"] = append(versions, version)
	line["activeVersion"] = version["id"]
	episode["export"] = nil
	return nil
}

// applyAutoDubbing 把自动补的配音写回镜头。
//
// 产出两样东西：
//   - dubbing：导出成片时照旧按它混音（与手工配音完全同构）；
//   - previewVideo：原声 + 配音的预览副本，分段预览直接播这个，用户不用等导出。
//
// 已有配音（用户手工生成过任何一句）的镜头不覆盖，只挂预览副本 —— 自动流程
// 绝不能把人工调过的结果冲掉。
func applyAutoDubbing(episode map[string]any, result map[string]any) {
	auto, _ := result["autoDubbing"].(map[string]any)
	if auto == nil {
		return
	}
	preview, _ := auto["previewVideo"].(string)
	dubs, _ := auto["dubbing"].(map[string]any)
	// 这批配音落在哪条视频上：配音只挂在「有台词的子镜」上，但分段视频是
	// 整段一条，所以预览副本必须挂到共用这条视频的**每一个**镜头。
	//
	// 不这么做就会出现（2026-11-19 用户投诉「绑了音色还是没用上」）：
	// 生成完分段后界面自动选中段首镜，段首镜没有 previewVideo，播放器回落到
	// 原始片 —— 用户听到的是模型自己的嗓子，而带配音的副本其实挂在段中间那一镜上。
	dubbedVideos := map[string]bool{}
	for shotID, raw := range dubs {
		shot := findShot(episode, shotID)
		if shot == nil {
			continue
		}
		if u := mediaRefURL(shot["video"]); u != "" {
			dubbedVideos[u] = true
		}
		existing, _ := shot["dubbing"].(map[string]any)
		// 自动排的配音跟着视频走：重拍后画面里人物开口的时刻变了，旧时间轴留着
		// 只会「声音和口型错位」。用户手工动过的 dubbing 没有 auto 标记（handler
		// 会清掉），照旧不覆盖。
		if !hasGeneratedDub(existing) || existing["auto"] == true {
			shot["dubbing"] = raw
			episode["export"] = nil
		}
	}
	if preview == "" || len(dubbedVideos) == 0 {
		return
	}
	shots, _ := episode["shots"].([]any)
	for _, raw := range shots {
		sm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if dubbedVideos[mediaRefURL(sm["video"])] {
			sm["previewVideo"] = preview
		}
	}
}

// mediaRefURL 取镜头视频地址，兼容字符串（新数据）与 {url} 对象（旧数据）。
func mediaRefURL(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		s, _ := t["url"].(string)
		return s
	}
	return ""
}

// hasGeneratedDub 这个镜头是否已经有合成好的配音（用户手工生成的优先）。
func hasGeneratedDub(dub map[string]any) bool {
	if dub == nil {
		return false
	}
	lines, _ := dub["lines"].([]any)
	for _, raw := range lines {
		lm, ok := raw.(map[string]any)
		if !ok || lm["enabled"] == false {
			continue
		}
		if vs, ok := lm["versions"].([]any); ok && len(vs) > 0 {
			return true
		}
	}
	return false
}

// applySegmentVideo 对齐 segment-core.js applySegmentVideo：
// 分段视频写回段内每个镜头（sourceStart 依次平移，最后一镜保存尾帧）。
func applySegmentVideo(episode map[string]any, segmentID string, result map[string]any) error {
	// 优先按执行时带回的段内镜头 id 写回：这条视频就是按那批镜头生成的。
	// 任务执行期间用户可能改过分段（加镜头 / 重新分段 / 并段），
	// 用当前布局重算会把视频套到另一批镜头上，时间轴全错。
	var group []map[string]any
	for _, id := range segmentShotIDsFromResult(result) {
		if sm := findShot(episode, id); sm != nil {
			group = append(group, sm)
		}
	}

	// 老任务没有带回 id 时，和 executeVideo 用同一套切段算法。
	// workerSegmentLayout 会把「没被 videoSegments 显式分组的镜头」自动切成单独一段；
	// 早先这里只读保存的 videoSegments，新加/未分组的镜头在生成时能跑，
	// 写回时却查不到分段，直接报「视频分段已变化」——模型钱花了，成片丢了。
	if len(group) == 0 {
		byID, segments := workerSegmentLayout(episode)
		for _, ids := range segments {
			if len(ids) == 0 || ids[0] != segmentID {
				continue
			}
			for _, id := range ids {
				if sm := byID[id]; sm != nil {
					group = append(group, sm)
				}
			}
			break
		}
	}
	// 连段首 id 都变了（例如段被并到别的段）时，至少落到原段首镜上，
	// 不让用户看到「模型成功、任务失败、视频消失」。
	if len(group) == 0 {
		if sm := findShot(episode, segmentID); sm != nil {
			group = append(group, sm)
		}
	}
	if len(group) == 0 {
		// 镜头全被删了：没有可写回的目标。模型结果仍在任务记录里，
		// 这里不再把任务判失败（钱已经花了，失败只会制造一条误导记录）。
		log.Printf("worker: 分段 %s 已不存在，视频结果无法写回项目", segmentID)
		return nil
	}
	videoURL, _ := result["video"].(string)
	lastFrame, _ := result["lastFrame"].(string)
	model, _ := result["model"].(string)
	audio, _ := result["generatedAudio"].(bool)
	offset := 0.0
	for i, shot := range group {
		last := i == len(group)-1
		shot["video"] = videoURL
		shot["videoSource"] = "live"
		shot["sourceStart"] = round3Worker(offset)
		// 旧视频的配音预览副本必须一起作废，否则播放器还在播上一版。
		delete(shot, "previewVideo")
		if last {
			shot["generatedLastFrame"] = lastFrame
		} else {
			shot["generatedLastFrame"] = ""
		}
		versions, _ := shot["videoVersions"].([]any)
		versions = append(versions, map[string]any{
			"url": videoURL, "model": model, "sourceStart": shot["sourceStart"],
			"segmentId": segmentID, "lastFrame": shot["generatedLastFrame"],
			"generatedAudio": audio, "createdAt": timeNow(),
		})
		if len(versions) > 20 {
			versions = versions[len(versions)-20:]
		}
		shot["videoVersions"] = versions
		if dur, ok := shot["duration"].(float64); ok {
			offset += dur
		}
	}
	episode["export"] = nil
	return nil
}

// segmentShotIDsFromResult 取执行时带回的段内镜头 id。
// 经过 JSON 往返后 []string 可能变成 []any，两种都认。
func segmentShotIDsFromResult(result map[string]any) []string {
	out := []string{}
	switch raw := result["segmentShotIds"].(type) {
	case []string:
		for _, id := range raw {
			if id != "" {
				out = append(out, id)
			}
		}
	case []any:
		for _, item := range raw {
			if id, ok := item.(string); ok && id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

func round3Worker(n float64) float64 {
	return math.Round(n*1000) / 1000
}

// numOr 对齐 handler 包同名工具：any 数值兜底。
func numOr(v any, def float64) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return def
}

func findEpisode(project map[string]any, id string) map[string]any {
	if id == "" {
		return nil
	}
	eps, _ := project["episodes"].([]any)
	for _, e := range eps {
		if em, ok := e.(map[string]any); ok && em["id"] == id {
			return em
		}
	}
	return nil
}

func findShot(episode map[string]any, id string) map[string]any {
	if episode == nil || id == "" {
		return nil
	}
	shots, _ := episode["shots"].([]any)
	for _, s := range shots {
		if sm, ok := s.(map[string]any); ok && sm["id"] == id {
			return sm
		}
	}
	return nil
}

func findAsset(project map[string]any, id string) map[string]any {
	assets, _ := project["assets"].([]any)
	for _, a := range assets {
		if am, ok := a.(map[string]any); ok && am["id"] == id {
			return am
		}
	}
	return nil
}

func joinScripts(project map[string]any) string {
	eps, _ := project["episodes"].([]any)
	out := ""
	for i, e := range eps {
		if em, ok := e.(map[string]any); ok {
			if i > 0 {
				out += "\n\n"
			}
			script, _ := em["script"].(string)
			out += script
		}
	}
	return out
}

// cleanLook 对齐原版 asset-recognition.mjs 的 cleanLook：模型只给 name/description，
// 其余字段必须由服务端补齐。漏了这一步，造型没有 id（镜头选不了造型）、
// 也没有 imageLayout（AssetPrompt 投影出来是空值 → 退化成默认单人图）。
func cleanLook(value map[string]any, index int) map[string]any {
	name, _ := value["name"].(string)
	if name == "" {
		name = fmt.Sprintf("造型 %d", index+1)
	}
	desc, _ := value["description"].(string)
	id := "initial"
	if index > 0 {
		id = providerNewID()
	}
	layout := "turnaround"
	if v, ok := value["imageLayout"].(string); ok && v == "portrait" {
		layout = "portrait"
	}
	return map[string]any{
		"id": id, "name": name, "description": desc,
		"image": "", "versions": []any{},
		"imageLayout": layout, "imagePrompt": "", "source": "ai",
	}
}

// syncAssetAppearance 把资产顶层的 image/versions 等固化进「当前造型」
// （对齐原版 appearance-core.js syncAppearance 的方向 top → look）。
// 生图完成（canvas-run 的 a.image=...;syncAppearance(a)）和资产识别合并
// （asset-recognition 的 if(!appearances?.length)syncAppearance）都依赖这一步，
// 否则顶层图永远进不了造型体系，镜头工作台按造型取图全空。
//
// applyAssetImage 把生图结果写回**项目内的资产**：
// 定位资产后交给 applyAssetImageResult（与素材库路径共用同一套规则）。
//
// 带 appearanceId 的任务（子形象 / 批量补造型）必须写进「那套造型」，
// 对齐原版 image-target-core.js::saveTargetImage(asset,id,result)；
// 「AI 识别子图」只补子形象、绝不改主图（见 applyAssetImageResult）。
func applyAssetImage(project map[string]any, input, result map[string]any) error {
	assetID, _ := input["assetId"].(string)
	asset := findAsset(project, assetID)
	if asset == nil {
		return apperr.New("资产不存在")
	}
	return applyAssetImageResult(asset, input, result)
}

// applySceneViewResult 把「场景多视角」生图结果写进 asset.sceneViews[count]。
//
// 不能走 applyAssetImageResult：那是资产生图，会覆盖 asset.image / 版本列表。
// 多视角图只是草图里的方位参考，主场景图必须保持原样。
func applySceneViewResult(project map[string]any, input, result map[string]any, count int) error {
	assetID, _ := input["assetId"].(string)
	asset := findAsset(project, assetID)
	if asset == nil {
		return apperr.New("场景不存在")
	}
	url, _ := result["url"].(string)
	if url == "" {
		return apperr.New("多视角参考图生成失败：没有返回图片地址")
	}
	views, _ := asset["sceneViews"].(map[string]any)
	if views == nil {
		views = map[string]any{}
		asset["sceneViews"] = views
	}
	views[strconv.Itoa(count)] = map[string]any{
		"url":       url,
		"model":     result["model"],
		"createdAt": time.Now().UTC().Format(time.RFC3339),
	}
	return nil
}

// lookIDInUse 造型数组里是否已经有这个 id。
//
// 同一资产的造型 id 必须唯一：所有按 id 取造型的地方（appearanceAsset /
// findAppearance / 前端卡片 key）都只认第一条，重复 id 的那一条等于隐身，
// 连删都删不掉（发出的 initial 会被当成主形象拒删）。
func lookIDInUse(looks []any, id string) bool {
	if id == "" {
		return false
	}
	for _, l := range looks {
		if lm, ok := l.(map[string]any); ok && str(lm["id"]) == id {
			return true
		}
	}
	return false
}

// findAppearance 在资产的造型数组里按 id 定位，兼容初始造型兜底。
func findAppearance(asset map[string]any, lookID string) map[string]any {
	looks, _ := asset["appearances"].([]any)
	for _, l := range looks {
		if lm, ok := l.(map[string]any); ok && str(lm["id"]) == lookID {
			return lm
		}
	}
	return nil
}

func syncAssetAppearance(asset map[string]any) {
	if kind, _ := asset["kind"].(string); kind != "character" {
		return
	}
	looks, _ := asset["appearances"].([]any)
	if len(looks) == 0 {
		// 没有造型数组：seed 一个「初始造型」，把顶层当前值带进去（对齐 appearanceList 兜底）。
		asset["appearances"] = []any{map[string]any{
			"id": "initial", "name": "初始造型", "description": "",
			"image": asset["image"], "versions": asset["versions"],
			"imageLayout": asset["imageLayout"], "imagePrompt": asset["imagePrompt"],
			"source": asset["source"],
		}}
		if v, _ := asset["activeAppearanceId"].(string); v == "" {
			asset["activeAppearanceId"] = "initial"
		}
		return
	}
	activeID, _ := asset["activeAppearanceId"].(string)
	if activeID == "" {
		activeID = "initial"
	}
	var current map[string]any
	for _, l := range looks {
		if m, ok := l.(map[string]any); ok {
			if id, _ := m["id"].(string); id == activeID {
				current = m
				break
			}
		}
	}
	if current == nil {
		if m, ok := looks[0].(map[string]any); ok {
			current = m
		}
	}
	if current == nil {
		return
	}
	current["image"] = asset["image"]
	current["versions"] = asset["versions"]
	current["imageLayout"] = asset["imageLayout"]
	current["imagePrompt"] = asset["imagePrompt"]
	current["source"] = asset["source"]
}

// mergeAssets 对应 asset-recognition.mjs 的 mergeRecognizedAssets()：
// 同名同 kind 复用已有资产（补 appearances），其余新建，返回识别出的资产 id 列表。
//
// 与 `episode` 相关的两条原版规则必须保留：
//   - 本集显式移除过的资产（removedAssetIds）不再被自动识别带回来，除非用户在
//     UI 里手动恢复；否则「我移掉这个角色，一识别又全回来了」。
//   - 已归档资产只有在同名匹配也被移除时才会重建成新的。
func mergeAssets(project map[string]any, episode map[string]any, raw any) ([]string, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, apperr.WithStatus(502, "模型未返回有效资产列表")
	}
	assets, _ := project["assets"].([]any)
	removed := map[string]bool{}
	if episode != nil {
		if rawRemoved, ok := episode["removedAssetIds"].([]any); ok {
			for _, id := range rawRemoved {
				if s, ok := id.(string); ok {
					removed[s] = true
				}
			}
		}
	}
	ids := make([]string, 0, len(list))
	// 同一个资产可能被模型返回两次（同名重复行），assetIds 里只保留一次，
	// 否则前端按 id 渲染资产卡片会出现重复项。
	seen := map[string]bool{}
	addID := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for _, item := range list {
		am, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := am["name"].(string)
		kind, _ := am["kind"].(string)
		// 原版 mergeRecognizedAssets：同名资产里只要有一条被本集显式移除，整项跳过
		// （「本集移掉的角色，重新识别不该又冒出来」）。
		// 名称比对必须先归一化：多集识别时模型会把同一个名字写出不同空格/全角。
		lookup := assetNameKey(name)
		var matches []map[string]any
		for _, a := range assets {
			if em, ok := a.(map[string]any); ok && str(em["kind"]) == kind && assetNameKey(str(em["name"])) == lookup {
				matches = append(matches, em)
			}
		}
		if len(matches) > 0 {
			skip := false
			for _, em := range matches {
				if removed[str(em["id"])] {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}
		// 优先认领未归档的那一条；只剩归档态时同样跳过，不重建重复资产。
		var existing map[string]any
		for _, em := range matches {
			if arc, _ := em["archived"].(bool); !arc {
				existing = em
				break
			}
		}
		if existing == nil && len(matches) > 0 {
			continue
		}
		if existing != nil {
			if desc, ok := am["description"].(string); ok && desc != "" {
				existing["description"] = desc
			}
			// 先把顶层的图固化进造型体系（对齐原版 asset-recognition.mjs:48
			// if(!existing.appearances?.length)syncAppearance(existing)），
			// 再并入新造型，避免已有形象游离在造型体系之外。
			if apps, ok := am["appearances"].([]any); ok && len(apps) > 0 {
				if have, _ := existing["appearances"].([]any); len(have) == 0 {
					syncAssetAppearance(existing)
				}
				have, _ := existing["appearances"].([]any)
				for i, l := range apps {
					lm, ok := l.(map[string]any)
					if !ok {
						continue
					}
					look := cleanLook(lm, i)
					// 对齐原版 appearances 去重：造型名相同、或造型描述相同，都算同一套。
					// 只比名字会让「名字飘了但描述一字不差」的造型重复长出来。
					lookName, lookDesc := assetNameKey(str(look["name"])), assetNameKey(str(look["description"]))
					var match map[string]any
					for _, h := range have {
						hm, ok := h.(map[string]any)
						if !ok {
							continue
						}
						if assetNameKey(str(hm["name"])) == lookName ||
							(lookDesc != "" && assetNameKey(str(hm["description"])) == lookDesc) {
							match = hm
							break
						}
					}
					// 对齐原版：首套识别造型认领兜底的「初始造型」，避免凭空多一档空造型。
					if match == nil && i == 0 {
						for _, h := range have {
							hm, ok := h.(map[string]any)
							if !ok {
								continue
							}
							if str(hm["id"]) == "initial" && str(hm["name"]) == "初始造型" && str(hm["description"]) == "" {
								hm["name"] = look["name"]
								hm["description"] = look["description"]
								match = hm
								break
							}
						}
					}
					// id 必须唯一：cleanLook 把模型返回的**第一套**造型固定标成 initial，
					// 而这里的 have 往往已经有一档 initial（用户上传的主形象）。
					// 线上事故（2026-11-17）：苏晴已有「日常家居服(initial)」，再次识别资产
					// 后多出第二条 id=initial 的「相亲便装」—— 之后按 id 取造型永远拿到第一条，
					// 删除也删不掉（发出去的 initial 被当成主形象拒删），用户只能在库里手工删。
					if lookIDInUse(have, str(look["id"])) {
						look["id"] = providerNewID()
					}
					if match == nil {
						if len(have) >= 20 {
							break
						}
						have = append(have, look)
					}
				}
				existing["appearances"] = have
				if str(existing["activeAppearanceId"]) == "" && len(have) > 0 {
					if hm, ok := have[0].(map[string]any); ok {
						existing["activeAppearanceId"] = str(hm["id"])
					}
				}
			}
			if id, ok := existing["id"].(string); ok {
				addID(id)
			}
			continue
		}
		// 一次性道具不建资产。
		//
		// 提示词已经要求「道具从严」，但模型仍会顺手把「一句台词里带过的酒杯」列进来，
		// 所以这里再按文本做一次确定性过滤：全项目可用剧本里只出现 1 次的道具直接跳过。
		// 已存在的道具走上面的复用分支，不会被这里删掉（用户手动建的一律保留）。
		if kind == "prop" && isOneOffProp(project, episode, name) {
			continue
		}
		id := providerNewID()
		// 对齐原版 store.mjs newAsset：角色默认三视图，场景/道具默认单人图。
		layout := "portrait"
		if kind == "character" {
			layout = "turnaround"
		}
		entry := map[string]any{
			"id": id, "kind": kind, "name": name,
			"description": am["description"], "versions": []any{},
			"image": "", "imageLayout": layout, "source": "ai",
			"archived":  false,
			"createdAt": timeNow(),
		}
		if v, ok := am["visualDescription"]; ok {
			entry["visualDescription"] = v
		}
		if v, ok := am["usageContext"]; ok {
			entry["usageContext"] = v
		}
		if kind == "character" {
			if v, ok := am["profile"]; ok {
				entry["profile"] = v
			}
			if v, ok := am["personality"]; ok {
				entry["personality"] = v
			}
			if v, ok := am["traits"]; ok {
				entry["traits"] = v
			}
		}
		if kind == "character" {
			// 对齐原版 recognizedAssets：造型必须经 cleanLook 补齐 id/imageLayout，
			// 否则镜头选造型选不到、AssetPrompt 投影出来是空版式。
			rawLooks, _ := am["appearances"].([]any)
			looks := make([]any, 0, len(rawLooks))
			for i, l := range rawLooks {
				if lm, ok := l.(map[string]any); ok {
					looks = append(looks, cleanLook(lm, i))
				}
			}
			if len(looks) == 0 {
				looks = append(looks, cleanLook(map[string]any{
					"name":        "初始造型",
					"description": str(am["description"]),
				}, 0))
			}
			entry["appearances"] = looks
			if hm, ok := looks[0].(map[string]any); ok {
				entry["activeAppearanceId"] = str(hm["id"])
			}
		}
		assets = append(assets, entry)
		addID(id)
	}
	project["assets"] = assets
	return ids, nil
}

// propAssetMinMentions 道具在全部可用剧本里至少出现这么多次，才值得单独建资产。
//
// 道具资产不参与画面参考图（原版有意设计：道具重绘会把原图背景和手带进来），
// 所以「只出现一次的杯子」建出来只是把资产面板塞满，用户到第 3 集就找不到
// 真正要复用的那几件。2 次是「不同场次/不同分集里又被用到」的最低标准。
const propAssetMinMentions = 2

// isOneOffProp 判断模型新识别出的道具是不是「只出现一次」的一次性道具。
//
// 只对**新建**道具生效：已存在的资产走 mergeAssets 的复用分支，不会被删；
// 用户手动建的资产也不受影响。
// 名字在文本里查不到（模型改写/同义替换，如「智能手机」→「手机」）时按「无法判断」
// 处理并保留，宁可多留一条，也不要凭猜测丢掉真正要用的道具。
func isOneOffProp(project, episode map[string]any, name string) bool {
	name = strings.TrimSpace(name)
	// 单字名（「刀」「伞」）做子串计数几乎必然假阳性，只按「有没有出现」判断，
	// 这种情况不拦，交给提示词里的「道具从严」约束。
	if len([]rune(name)) < 2 {
		return false
	}
	count := propMentionCount(project, episode, name)
	if count == 0 {
		// 查不到：模型可能换了说法（「智能手机」→「手机」），无法判断，保留。
		return false
	}
	return count < propAssetMinMentions
}

// propMentionCount 统计道具名在「本项目全部可用文本」里出现的次数。
//
// 文本来源：当前分集剧本 + 其它分集剧本 + 故事大纲 + 原文快照。
// 当前分集对象通常也挂在 project.episodes 里，必须按 id 去掉重复，
// 否则同一集剧本会被算两遍，「出现 1 次」直接变成「出现 2 次」，过滤就失效了。
func propMentionCount(project, episode map[string]any, name string) int {
	key := stripSpaces(name)
	if key == "" {
		return 0
	}
	episodeID := ""
	if episode != nil {
		episodeID = str(episode["id"])
	}
	var texts []string
	if episode != nil {
		texts = append(texts, str(episode["script"]))
	}
	if list, ok := project["episodes"].([]any); ok {
		for _, item := range list {
			em, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if episodeID != "" && str(em["id"]) == episodeID {
				continue
			}
			texts = append(texts, str(em["script"]))
		}
	}
	texts = append(texts, str(project["outline"]), str(project["originalScript"]))
	count := 0
	for _, t := range texts {
		if t == "" {
			continue
		}
		count += strings.Count(stripSpaces(t), key)
	}
	return count
}

// stripSpaces 去掉全部空白（含全角空格），避免「手 机」这类排版差异影响计数。
func stripSpaces(s string) string {
	if s == "" {
		return ""
	}
	return strings.NewReplacer(" ", "", "\t", "", "\n", "", "\r", "", "\u3000", "").Replace(s)
}

func recognizedEpisodeAssetIDs(episode map[string]any, assets any, recognized []string) ([]string, []string, error) {
	raw, err := json.Marshal(map[string]any{"episode": episode, "assets": assets})
	if err != nil {
		return nil, nil, err
	}
	var input struct {
		Episode domain.Episode `json:"episode"`
		Assets  []domain.Asset `json:"assets"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, nil, err
	}
	e := &input.Episode
	if len(recognized) == 0 {
		// A provider can return no new ids when an episode reuses existing assets.
		// Match its script against known names before treating recognition as empty.
		byName := domain.Episode{Script: e.Script, RemovedAssetIDs: e.RemovedAssetIDs}
		for _, asset := range input.Assets {
			byName.AssetIDs = append(byName.AssetIDs, asset.ID)
		}
		recognized = byName.AssetIDsInUse(input.Assets)
	}
	e.RecognizedAssetIDs = &recognized
	e.AssetIDs = append(e.AssetIDs, recognized...)
	return e.AssetIDsInUse(input.Assets), recognized, nil
}

func lenAny(v any) int {
	if l, ok := v.([]any); ok {
		return len(l)
	}
	return 0
}

func cloneMap(src map[string]any) map[string]any {
	raw, _ := json.Marshal(src)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func intOf(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

func timeNow() string { return time.Now().UTC().Format(time.RFC3339) }

// nextEpisodeSlot 找出「这次续写该落进哪个位置」，返回下标，-1 表示要追加新集。
//
// 规则：只看**末尾连续的空占位**，填这段里最靠前的那个。
//
// 为什么必须限定「末尾连续」：
//   - 用户先加了 3 个占位（第 2、3、4 集），续写按顺序从第 2 集开始填 ——
//     所以取这段连续空位里**最靠前**的一个；
//   - 但如果第 2 集空着、第 3 集已经写好，那第 2 集是用户漏写的中间集，
//     续写不该插进去（会把用户排好的顺序打乱、集号全错），直接追加到末尾。
//
// 早先的实现从末尾一路往前扫、见到任意空集就停，第二种情况会把续写塞进
// 中间那个空集里，用户看到的是「新一集跑到了列表中间」。
func nextEpisodeSlot(project map[string]any) int {
	eps, _ := project["episodes"].([]any)
	slot := -1
	for i := len(eps) - 1; i >= 0; i-- {
		em, ok := eps[i].(map[string]any)
		if !ok {
			return slot
		}
		shots, _ := em["shots"].([]any)
		if strings.TrimSpace(str(em["script"])) != "" || len(shots) > 0 {
			// 末尾连续的空占位到此为止：更前面的空集属于「中间漏写」，不填。
			return slot
		}
		// 一路往前覆盖，循环结束时 slot 就是这段连续空位里最靠前的那个。
		slot = i
	}
	return slot
}

// nextEpisodeNumber 算出「这次续写会落在第几集」，与 nextEpisodeSlot 同一套规则。
//
// 算错就会出现「标题写着第 4 集，实际插在第 2 个位置」——
// 前端曾经按 episodes.length+1 猜过，就是这个毛病。
func nextEpisodeNumber(project map[string]any) int {
	if slot := nextEpisodeSlot(project); slot >= 0 {
		return slot + 1
	}
	eps, _ := project["episodes"].([]any)
	return len(eps) + 1
}

// appendNextEpisode 把「AI 续写」的结果落成项目里的一集。
//
// 为什么优先填空占位而不是无脑 append：
// 分集管理允许用户先加一串只有标题的占位集（第 3 集、第 4 集…），
// 这时续写应该把它们依次填上。直接 append 会变成「空占位 + AI 新集」两条并存，
// 左侧栏出现两个第 3 集，用户完全不知道该用哪个。
// 占位集复用原 id：它可能已经被挂了 assetIds / videoSegments，换 id 就丢关联。
//
// 计划集数只增不减（与 AddEpisode 同一规则）：首页设 10 集、AI 写到第 11 集时，
// 不能把首页那个数字改小。
//
// 刻意**不**动 outlineConfirmed：整剧大纲描述的仍是整体走向，多加一集不会让它失效；
// 置 false 反而会卡住「确认剧本」这一步（PatchEpisode 的 ScriptConfirmed 要求大纲已确认）。
func appendNextEpisode(project map[string]any, result map[string]any) error {
	title, _ := result["title"].(string)
	script, _ := result["script"].(string)
	if strings.TrimSpace(script) == "" {
		return apperr.WithStatus(502, "模型没有写出下一集剧本，本次未修改项目")
	}

	eps, _ := project["episodes"].([]any)
	placeholder := nextEpisodeSlot(project)

	if placeholder >= 0 {
		em := eps[placeholder].(map[string]any)
		em["title"] = title
		em["script"] = script
		em["scriptConfirmed"] = false
		em["assetsConfirmed"] = false
		delete(em, "recognizedAssetIds")
		em["export"] = nil
		delete(em, "originalScript")
	} else {
		if len(eps) >= 120 {
			return apperr.New("每个项目最多 120 集")
		}
		project["episodes"] = append(eps, map[string]any{
			"id":              providerNewID(),
			"title":           title,
			"script":          script,
			"scriptConfirmed": false,
			"assetsConfirmed": false,
			"assetIds":        []any{},
			"shots":           []any{},
			"export":          nil,
		})
	}

	finalEps, _ := project["episodes"].([]any)
	if n := len(finalEps); n > int(numOr(project["episodeCount"], 0)) {
		project["episodeCount"] = n
	}
	return nil
}
