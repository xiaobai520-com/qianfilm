package worker

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"qianfilm/internal/model"
	"qianfilm/internal/recycle"
)

// mediaRef 视频/分镜图快照：哪一镜、原来的地址是什么。
//
// 用 shotId 而不是下标：重新识别后镜头顺序可能已经变了，按下标写回会把 A 的视频
// 盖到 B 身上，用户看到的是「恢复出来的视频不是这一镜的」。
type mediaRef struct {
	ShotID string `json:"shotId"`
	URL    string `json:"url"`
}

func preserveSegmentVideos(episode map[string]any, replacement []any) {
	archive, _ := episode["previousSegmentVideos"].([]any)
	seen := make(map[string]bool, len(archive))
	for _, row := range archive {
		if entry, ok := row.(map[string]any); ok {
			seen[str(entry["url"])] = true
		}
	}
	for _, row := range replacement {
		if shot, ok := row.(map[string]any); ok {
			for _, url := range shotVideoURLs(shot) {
				seen[url] = true
			}
		}
	}
	byID, segments := workerSegmentLayout(episode)
	archivedAt := timeNow()
	for i, ids := range segments {
		for _, id := range ids {
			for _, url := range shotVideoURLs(byID[id]) {
				if !seen[url] {
					archive = append(archive, map[string]any{"url": url, "segment": i + 1, "archivedAt": archivedAt})
					seen[url] = true
				}
			}
		}
	}
	if len(archive) > 0 {
		episode["previousSegmentVideos"] = archive
	}
}

func shotVideoURLs(shot map[string]any) []string {
	var urls []string
	if url := str(shot["video"]); url != "" {
		urls = append(urls, url)
	}
	versions, _ := shot["videoVersions"].([]any)
	for _, row := range versions {
		if v, ok := row.(map[string]any); ok {
			if url := str(v["url"]); url != "" {
				urls = append(urls, url)
			}
		}
	}
	return urls
}

// captureReplacedShots 把「本次重识别替换掉的旧镜头」按原分段切块，转成回收站条目。
//
// newShots 是即将写入的整集镜头；旧镜头里 id 不在其中的就是这次被换掉的。
//
// 为什么按分段切块、而不是一个镜头一条：用户的心智单位是「这一段被重做了」。
// 一段 3 镜拆成 3 条记录，回收站里全是碎片，恢复时还得一条条点回来；
// 而整段一条，恢复就是原样插回去。
func captureReplacedShots(job *model.Job, project, episode map[string]any, newShots []any) []model.RecycleItem {
	old, _ := episode["shots"].([]any)
	if len(old) == 0 {
		return nil
	}
	keep := make(map[string]bool, len(newShots))
	for _, s := range newShots {
		if m, ok := s.(map[string]any); ok {
			keep[str(m["id"])] = true
		}
	}
	// 用与生成时完全一致的切段算法，保证回收站里显示的「分段 N」就是用户看到的那一段。
	_, segments := workerSegmentLayout(episode)
	segOf := make(map[string]int, len(segments))
	for gi, ids := range segments {
		for _, id := range ids {
			segOf[id] = gi
		}
	}

	now := time.Now()
	var items []model.RecycleItem
	var run []map[string]any
	runSeg, runStart := -2, 0

	flush := func() {
		if len(run) == 0 {
			return
		}
		payload, err := json.Marshal(run)
		if err == nil {
			// 整段被换掉才算「分段」，只换掉段里一两个镜头仍是「镜头」：
			// 恢复时整段能原样插回去，而段内零散几镜插回去只能各自成段，
			// 标成「分段」会让用户以为整段都能退回来。
			kind, label := "shot", "镜头"
			if runSeg >= 0 {
				if len(segments[runSeg]) == len(run) {
					kind, label = "segment", fmt.Sprintf("分段 %d", runSeg+1)
				} else {
					label = fmt.Sprintf("分段 %d 的镜头", runSeg+1)
				}
			}
			items = append(items, model.RecycleItem{
				ID:           providerNewID(),
				OwnerID:      job.OwnerID,
				ProjectID:    job.ProjectID,
				ProjectTitle: str(project["title"]),
				EpisodeID:    str(episode["id"]),
				EpisodeTitle: str(episode["title"]),
				Kind:         kind,
				Label:        label,
				Position:     runStart,
				Size:         len(run),
				Payload:      string(payload),
				CreatedAt:    now,
				ExpiresAt:    recycle.Expiry(now),
			})
		}
		run, runSeg = nil, -2
	}

	for i, s := range old {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		id := str(m["id"])
		if keep[id] {
			flush() // 保留下来的镜头把「连续被替换」的片段打断
			continue
		}
		gi := -1
		if v, ok := segOf[id]; ok {
			gi = v
		}
		if len(run) > 0 && gi != runSeg {
			flush()
		}
		if len(run) == 0 {
			runStart = i
		}
		run = append(run, m)
		runSeg = gi
	}
	flush()
	return items
}

// captureMedia 把被新结果覆盖掉的视频 / 分镜图做成一条回收站记录。
//
// 一条记录可以带多个镜头（分段视频一次覆盖整段），恢复时按 shotId 逐个写回。
// 只在「旧地址非空」时才记：重复生成出同一份结果还往回收站塞一条，纯属添噪音。
func captureMedia(job *model.Job, project, episode map[string]any, kind, label string, refs []mediaRef) []model.RecycleItem {
	now := time.Now()
	clean := make([]mediaRef, 0, len(refs))
	for _, r := range refs {
		if r.URL != "" && r.ShotID != "" {
			clean = append(clean, r)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	payload, err := json.Marshal(clean)
	if err != nil {
		return nil
	}
	item := model.RecycleItem{
		ID:           providerNewID(),
		OwnerID:      job.OwnerID,
		ProjectID:    job.ProjectID,
		ProjectTitle: str(project["title"]),
		EpisodeID:    str(episode["id"]),
		EpisodeTitle: str(episode["title"]),
		Kind:         kind,
		Label:        label,
		Size:         len(clean),
		Payload:      string(payload),
		CreatedAt:    now,
		ExpiresAt:    recycle.Expiry(now),
	}
	// 单镜时把地址/镜头 id 提到列上，回收站列表可以直接显示缩略图，
	// 不用为每一行反序列化一遍 payload。
	if len(clean) == 1 {
		item.ShotID = clean[0].ShotID
		item.MediaURL = clean[0].URL
	}
	return []model.RecycleItem{item}
}

// captureSegmentVideos 分段视频重生成前，记下段内每一镜原来的视频。
func captureSegmentVideos(job *model.Job, project, episode map[string]any, segmentID string) []model.RecycleItem {
	group := workerSegmentGroup(episode, segmentID)
	refs := make([]mediaRef, 0, len(group))
	for _, sm := range group {
		refs = append(refs, mediaRef{ShotID: str(sm["id"]), URL: str(sm["video"])})
	}
	return captureMedia(job, project, episode, "video", "分段视频", refs)
}

// saveRecycle 落库。失败只记日志：生成本身已经成功、钱也已经花了，
// 不该因为「回收站没记上」把任务判成失败让用户重跑一次。
func (w *Worker) saveRecycle(items []model.RecycleItem) {
	if len(items) == 0 || w.store == nil || w.store.db == nil {
		return
	}
	if err := recycle.Save(w.store.db, items); err != nil {
		log.Printf("worker: 回收站写入失败（生成结果不受影响）: %v", err)
	}
}
