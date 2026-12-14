package handler

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

// ExportHandler 对齐原 index.mjs：导出 7 种格式、项目复制、导入。
type ExportHandler struct {
	repo         *repo.ProjectRepo
	ffmpeg       string
	ffprobe      string
	segmentSlots chan struct{}
}

func NewExportHandler(r *repo.ProjectRepo, ffmpeg, ffprobe string) *ExportHandler {
	return &ExportHandler{repo: r, ffmpeg: ffmpeg, ffprobe: ffprobe, segmentSlots: make(chan struct{}, 2)}
}

var exportMime = map[string]string{
	".json": "application/json; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
	".csv":  "text/csv; charset=utf-8",
}

// Export GET /projects/:id/export?format=&episode=
func (h *ExportHandler) Export(c *gin.Context) {
	p, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	format := orDefault(c.Query("format"), "json")
	episodeID := c.Query("episode")

	if format == "media-zip" {
		h.exportMediaZip(c, p, episodeID)
		return
	}
	if format == "segment-videos" {
		h.exportSegmentSources(c, p, episodeID)
		return
	}

	// 成片视频下载：走同源端点 + Content-Disposition，绕开「跨域 COS 地址
	// 带 download 不生效、mp4 403 时回退下载成 index.html(.htm)」的问题。
	if format == "video" {
		h.exportVideo(c, p, episodeID)
		return
	}

	var content, contentType, name string
	// 导出文件名统一用「当前剧本的名字」：单集导出取集名，整剧导出取作品名。
	// 以前全是 project.json / script.txt 这种固定名，连着导出几集就互相覆盖成
	// 「script (1).txt」「script (2).txt」，回头根本分不清哪份是哪集。
	base := exportBaseName(p, episodeID)
	switch format {
	case "json":
		// 整个项目导出，文件名按作品名（不受 episode 参数影响）
		b, _ := json.MarshalIndent(p, "", "  ")
		content, contentType, name = string(b), exportMime[".json"], exportBaseName(p, "")+".json"
	case "script", "original-script", "text-backup", "markdown", "storyboard":
		content, contentType, name, err = exportWriting(p, format, episodeID, base)
	case "srt":
		e, eerr := episodeOf(p, episodeID)
		if eerr != nil {
			apperr.Fail(c, eerr)
			return
		}
		content, contentType, name = subtitleSrt(e.Shots), "text/plain; charset=utf-8", base+"-字幕.srt"
	default:
		apperr.Fail(c, apperr.New("不支持的导出格式"))
		return
	}
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.Header("Content-Type", contentType)
	// 中文文件名必须走 filename*（RFC 5987），只写 filename="中文" 会被部分浏览器
	// 编码成乱码或直接丢弃。旧浏览器/纯中文名回落到 ASCII 通用名。
	c.Header("Content-Disposition", contentDispositionNamed("attachment", name, asciiExportFallback(name)))
	c.String(http.StatusOK, "%s", content)
}

// exportVideo 下载/预览合成后的成片 MP4。
//
// 前端「下载视频」「预览成片」都走这个同源端点，而不是直接 <a href="媒体地址">：
//   - 跨域时 <a download> 的 download 属性会被浏览器忽略，mp4 直接在标签页打开；
//   - /media 前缀没被 Web 服务器代理（Vite dev 只代理 /qianapi，nginx 若只
//     try_files 到前端）时，请求会落回 SPA 的 index.html：预览白屏、
//     下载得到的就是那个 .htm/.html 文件；
//   - COS 匿名读没配好时返回 403，同样退化成错误页。
//
// 走同源端点由后端从本地缓存或云端回源拿到真实文件，并显式吐
// Content-Type: video/mp4 + Content-Disposition，上述情况都不再发生。
//
// inline=1 表示「预览」：浏览器内直接播放；不带该参数即 attachment 下载。
func (h *ExportHandler) exportVideo(c *gin.Context, p *domain.Project, episodeID string) {
	e, err := episodeOf(p, episodeID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	videoURL := ""
	if e.Export != nil {
		if e.Export.URL != "" {
			videoURL = e.Export.URL
		} else if e.Export.Video != "" {
			videoURL = e.Export.Video
		}
	}
	if videoURL == "" {
		apperr.Fail(c, apperr.New("还没有合成成片，先合成再下载"))
		return
	}
	if err := h.repo.RequireMedia(c.Request.Context(), middleware.UserID(c), videoURL); err != nil {
		apperr.Fail(c, err)
		return
	}
	// 成片地址可能是规范键 /media/<uuid>.mp4，也可能是历史 CDN 绝对地址；
	// provider.MediaFile 内部会对规范键回源、对绝对地址做 Canonical 还原。
	path, err := provider.MediaFile(videoURL, mediaDir)
	if err != nil || path == "" {
		apperr.Fail(c, apperr.WithStatus(404, "成片文件不存在，请重新合成"))
		return
	}
	// 与其它导出保持一致：单集下载用集名，整剧下载用作品名。
	fname := exportBaseName(p, episodeID)
	if fname == "" {
		fname = "成片"
	}
	disposition := "attachment"
	if c.Query("inline") == "1" {
		disposition = "inline"
	}
	c.Header("Content-Type", "video/mp4")
	c.Header("Accept-Ranges", "bytes")
	// 标题通常是中文：直接写进 filename= 会让响应头带上非 ASCII 字节，
	// 轻则文件名乱码，重则浏览器直接放弃并使用 URL 末段（→ .htm）。
	// 按 RFC 5987 同时给 ASCII 兜底名 + filename*=UTF-8''编码名。
	c.Header("Content-Disposition", contentDisposition(disposition, fname+".mp4"))
	c.File(path)
}

// contentDisposition 组一个同时兼容老浏览器（filename=）与
// RFC 5987（filename*=UTF-8”）的响应头值。
func contentDisposition(kind, filename string) string {
	return contentDispositionNamed(kind, filename, "video.mp4")
}

// contentDispositionNamed 同 contentDisposition，但由调用方指定 ASCII 兜底文件名。
//
// 中文标题 ASCII 化后只剩一串下划线，老浏览器会存成「_____.mp4」这种名字，
// 这种情况用 fallback（调用方给一个有意义的名字，例如 qianfilm-export.json）。
func contentDispositionNamed(kind, filename, fallback string) string {
	ascii := make([]rune, 0, len(filename))
	replaced := false
	for _, r := range filename {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			ascii = append(ascii, '_')
			replaced = true
			continue
		}
		ascii = append(ascii, r)
	}
	safe := strings.TrimSpace(string(ascii))
	// 只要有字符被替换过（绝大多数是中文标题），ASCII 名就是一串带下划线的残骸，
	// 例如「第2集 复仇-剧本.txt」→「_2_ __-__.txt」。这种情况直接给兜底名，
	// 现代浏览器走 filename* 拿中文名，老浏览器至少拿到一个像样的英文名。
	if replaced {
		safe = fallback
	}
	// url.QueryEscape 会把空格编码成 '+'，文件名里必须还原成 %20。
	encoded := strings.ReplaceAll(url.QueryEscape(filename), "+", "%20")
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, kind, safe, encoded)
}

// exportMediaZip 对齐 media-archive.mjs prepareMediaArchive + sendMediaArchive：
func (h *ExportHandler) exportMediaZip(c *gin.Context, p *domain.Project, episodeID string) {
	episodes := p.Episodes
	if episodeID != "" {
		var found bool
		for _, e := range p.Episodes {
			if e.ID == episodeID {
				episodes = []domain.Episode{e}
				found = true
				break
			}
		}
		if !found {
			apperr.Fail(c, apperr.NotFound("分集不存在"))
			return
		}
	}
	if len(episodes) == 0 {
		apperr.Fail(c, apperr.NotFound("没有可导出的分集"))
		return
	}

	// 收集引用素材（去重）。
	type mediaRef struct {
		name string // zip 内文件名
		url  string // /media/xxx
	}
	var refs []mediaRef
	addMedia := func(name, url string) {
		if url == "" {
			return
		}
		if !strings.HasPrefix(url, "/media/") {
			return
		}
		for _, r := range refs {
			if r.url == url {
				return
			}
		}
		ext := ""
		if i := strings.LastIndex(url, "."); i >= 0 {
			ext = url[i:]
		}
		refs = append(refs, mediaRef{name: name + ext, url: url})
	}

	// manifest 结构（对齐原版）。
	manifest := map[string]any{
		"format": "qianfilm-media-package", "version": 1,
		"title": p.Title, "revision": p.Revision, "ratio": p.Ratio,
		"episodes": []any{}, "assets": []any{}, "files": []any{},
	}
	manifestEpisodes := manifest["episodes"].([]any)
	manifestFiles := manifest["files"].([]any)

	// 每个镜头引用的资产 id 集合（用于 assets 过滤）。
	refAssetIDs := map[string]bool{}

	// 文本条目（先收集，后写入）。
	type textEntry struct {
		name    string
		content string
	}
	var texts []textEntry

	for ei, e := range episodes {
		dir := fmt.Sprintf("episodes/%03d", ei+1)
		item := map[string]any{
			"title": e.Title, "folder": dir, "shots": []any{},
			"duration": 0.0, "delivery": e.Delivery,
		}
		itemShots := item["shots"].([]any)

		texts = append(texts, textEntry{name: dir + "/script.txt", content: e.Script})
		texts = append(texts, textEntry{name: dir + "/subtitles.srt", content: subtitleSrt(e.Shots)})

		totalDuration := 0.0
		for si, s := range e.Shots {
			prefix := fmt.Sprintf("%s/shots/%03d", dir, si+1)
			shotItem := map[string]any{
				"number": si + 1, "description": s.Description, "camera": s.Camera,
				"dialogue": s.Dialogue, "duration": s.Duration,
				"sourceStart": s.SourceStart, "timelineStart": totalDuration,
				"transition": s.Transition,
				"video":      addMediaName(addMedia, prefix+"-video", s.Video),
				"image":      addMediaName(addMedia, prefix+"-image", s.Image),
				"lastFrame":  addMediaName(addMedia, prefix+"-end-frame", orDefault(s.GeneratedLastFrame, s.LastFrame)),
			}
			// 参考资产
			for _, id := range s.ReferenceAssetIDs {
				refAssetIDs[id] = true
			}
			if len(s.ReferenceAssetIDs) == 0 {
				for _, id := range s.AssetIDs {
					refAssetIDs[id] = true
				}
			}
			// 配音
			if dub, ok := s.Dubbing.(map[string]any); ok {
				lines, _ := dub["lines"].([]any)
				var dubLines []any
				for li, l := range lines {
					lm, _ := l.(map[string]any)
					if lm == nil {
						continue
					}
					if speakerID, _ := lm["speakerId"].(string); speakerID != "" {
						refAssetIDs[speakerID] = true
					}
					audioURL := ""
					if ver, ok := lm["version"].(map[string]any); ok {
						audioURL, _ = ver["url"].(string)
					}
					dubLines = append(dubLines, map[string]any{
						"speakerId": lm["speakerId"], "text": lm["text"], "start": lm["start"],
						"volume": lm["volume"], "playbackRate": lm["playbackRate"], "enabled": lm["enabled"],
						"audio": addMediaName(addMedia, fmt.Sprintf("%s-dialogue-%02d", prefix, li+1), audioURL),
					})
				}
				shotItem["dubbing"] = map[string]any{"enabled": dub["enabled"], "lines": dubLines}
			}
			itemShots = append(itemShots, shotItem)
			totalDuration += s.Duration
		}
		item["duration"] = totalDuration

		// 本集资产
		for _, id := range e.AssetIDs {
			refAssetIDs[id] = true
		}
		// 配音/音乐轨
		if e.Delivery != nil {
			if dm, ok := e.Delivery.(map[string]any); ok {
				for _, kind := range []string{"voice", "music"} {
					if track, ok := dm[kind].(map[string]any); ok {
						if url, _ := track["url"].(string); url != "" {
							item[kind] = addMediaName(addMedia, dir+"/"+kind, url)
						}
					}
				}
			}
		}
		if e.Export != nil {
			item["export"] = addMediaName(addMedia, dir+"/finished-film", e.Export.URL)
		}
		manifestEpisodes = append(manifestEpisodes, item)
	}

	// 资产清单
	for ai, a := range p.Assets {
		if episodeID != "" && !refAssetIDs[a.ID] {
			continue
		}
		dir := fmt.Sprintf("assets/%03d", ai+1)
		item := map[string]any{
			"name": a.Name, "kind": a.Kind, "description": a.Description,
			"image":       addMediaName(addMedia, dir+"-image", a.Image),
			"audio":       addMediaName(addMedia, dir+"-voice", a.Audio),
			"appearances": []any{},
		}
		manifest["assets"] = append(manifest["assets"].([]any), item)
	}

	// 文本文件
	base := exportBaseName(p, episodeID)
	storyboardCSV, _, _, _ := exportWriting(p, "storyboard", episodeID, base)
	texts = append(texts, textEntry{name: "storyboard.csv", content: storyboardCSV})
	texts = append(texts, textEntry{name: "README.txt", content: mediaReadme})
	for _, ref := range refs {
		if err := h.repo.RequireMedia(c.Request.Context(), middleware.UserID(c), ref.url); err != nil {
			apperr.Fail(c, err)
			return
		}
	}

	// 组装 ZIP（流式）。
	c.Header("Content-Type", "application/zip")
	// 素材包同样用当前剧本名，避免多集导出全是 qianfilm-media.zip。
	c.Header("Content-Disposition", contentDispositionNamed("attachment", base+"-素材包.zip", "qianfilm-media.zip"))
	c.Header("Cache-Control", "private, no-store")
	c.Status(http.StatusOK)

	zw := zip.NewWriter(c.Writer)
	defer zw.Close()

	// 写文本条目
	for _, t := range texts {
		w, err := zw.Create(t.name)
		if err != nil {
			return
		}
		_, _ = w.Write([]byte(t.content))
	}

	// 写素材文件
	for _, r := range refs {
		path := mediaFilePath(r.url)
		if path == "" {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		w, err := zw.Create(r.name)
		if err != nil {
			file.Close()
			return
		}
		_, err = io.Copy(w, file)
		file.Close()
		if err != nil {
			return
		}
		manifestFiles = append(manifestFiles, map[string]any{"file": r.name, "source": r.url})
	}

	// manifest.json 最后写（需要 files 清单完整）
	manifestJSON, _ := json.MarshalIndent(manifest, "", "  ")
	w, err := zw.Create("manifest.json")
	if err != nil {
		return
	}
	_, _ = w.Write(manifestJSON)
}

func addMediaName(add func(string, string), name, url string) string {
	if url == "" || !strings.HasPrefix(url, "/media/") {
		return ""
	}
	add(name, url)
	ext := ""
	if i := strings.LastIndex(url, "."); i >= 0 {
		ext = url[i:]
	}
	return name + ext
}

func assetAudioURL(a domain.Asset) string {
	return a.Audio
}

func mediaFilePath(url string) string {
	if url == "" || !strings.HasPrefix(url, "/media/") {
		return ""
	}
	// 打包导出必须拿到真实文件：本地没有就回源。
	path, err := provider.MediaFile(url, mediaDir)
	if err != nil {
		return ""
	}
	return path
}

const mediaReadme = `QianFilm 千影素材包 / Media package

按 episodes/集号/shots/镜号 导入视频。视频为原始素材，裁剪起点、计划长度和转场见 manifest.json；字幕按最终时间轴导出。
Import original clips in episode/shot order. Use sourceStart, duration and transition from manifest.json when editing. Subtitles follow the composition timeline.

包含当前引用的图片、视频和声音；未生成素材不会虚构补全。project-text.json 仅恢复文字，不恢复媒体。
Includes currently referenced media. Missing media is not generated. The text backup restores text only.
`

func exportWriting(p *domain.Project, format, episodeID, base string) (string, string, string, error) {
	episodes := p.Episodes
	if episodeID != "" {
		episodes = nil
		for _, e := range p.Episodes {
			if e.ID == episodeID {
				episodes = []domain.Episode{e}
				break
			}
		}
		if episodes == nil {
			return "", "", "", apperr.NotFound("分集不存在")
		}
	}
	switch format {
	case "text-backup":
		backup, _ := json.MarshalIndent(map[string]any{"version": 1, "exportedAt": time.Now(), "project": p}, "", "  ")
		// 文字备份是整包（含全部分集），文件名按作品名，不跟着单集走。
		return string(backup), exportMime[".json"], exportBaseName(p, "") + "-文字备份.json", nil
	case "original-script":
		var content string
		if episodeID != "" {
			s, _ := episodes[0].OriginalScript.(string)
			content = s
		} else {
			s, _ := p.OriginalScript.(string)
			content = s
		}
		if content == "" {
			return "", "", "", apperr.NotFound("此项目没有原文快照")
		}
		return content, "text/plain; charset=utf-8", base + "-原文.txt", nil
	case "script":
		var parts []string
		if p.InputMode == "script" {
			for _, e := range episodes {
				parts = append(parts, e.Script)
			}
		} else {
			for _, e := range episodes {
				parts = append(parts, fmt.Sprintf("第 %d 集：%s\n\n%s", episodeIndex(p, e.ID)+1, e.Title, e.Script))
			}
		}
		return strings.Join(parts, "\n\n————\n\n"), "text/plain; charset=utf-8", base + "-剧本.txt", nil
	case "markdown":
		var sb strings.Builder
		sb.WriteString("# " + p.Title + "\n\n## 故事概要\n\n" + p.Outline + "\n\n")
		for _, e := range episodes {
			sb.WriteString(fmt.Sprintf("## 第 %d 集：%s\n\n%s\n\n", episodeIndex(p, e.ID)+1, e.Title, e.Script))
		}
		return sb.String(), "text/markdown; charset=utf-8", base + "-剧本.md", nil
	case "storyboard":
		rows := [][]string{{"集数", "集名", "镜头", "画面描述", "景别与运镜", "时长（秒）", "对白", "字幕", "字幕开始（秒）", "字幕结束（秒）"}}
		for _, e := range episodes {
			for i, s := range e.Shots {
				sub, start, end := "", "0", fmt.Sprintf("%v", s.Duration)
				if m, ok := s.Subtitle.(map[string]any); ok {
					sub = strOf(m["text"])
					start = fmt.Sprintf("%v", m["start"])
					end = fmt.Sprintf("%v", m["end"])
				}
				rows = append(rows, []string{
					fmt.Sprintf("%d", episodeIndex(p, e.ID)+1), e.Title, fmt.Sprintf("%d", i+1),
					s.Description, s.Camera, fmt.Sprintf("%v", s.Duration), s.Dialogue, sub, start, end,
				})
			}
		}
		var sb strings.Builder
		sb.WriteString("\uFEFF") // BOM，Excel 中文兼容
		for _, row := range rows {
			cells := make([]string, len(row))
			for i, cell := range row {
				cells[i] = csvCell(cell)
			}
			sb.WriteString(strings.Join(cells, ",") + "\r\n")
		}
		return sb.String(), "text/csv; charset=utf-8", base + "-分镜.csv", nil
	}
	return "", "", "", apperr.New("不支持的导出格式")
}

// exportBaseName 导出文件名用的「当前剧本名字」。
//
// 单集导出（带 episode 参数）取该集标题；整剧导出取作品名。
// 标题里可能有路径分隔符、引号、换行、Windows 非法字符，统一清洗；
// 超长截断到 60 字符，避免全路径超 255 被系统拒绝。
func exportBaseName(p *domain.Project, episodeID string) string {
	name := ""
	if episodeID != "" {
		for _, e := range p.Episodes {
			if e.ID == episodeID {
				name = strings.TrimSpace(e.Title)
				break
			}
		}
	}
	if name == "" {
		name = strings.TrimSpace(p.Title)
	}
	name = strings.NewReplacer(
		`\`, "", `/`, "", `"`, "", `'`, "", "\r", "", "\n", "",
		":", "：", "*", "", "?", "？", "<", "", ">", "", "|", "",
	).Replace(name)
	name = strings.TrimSpace(name)
	if name == "" {
		name = "未命名剧本"
	}
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	return name
}

// asciiExportFallback 纯中文名在旧浏览器里的兜底文件名，保留扩展名。
func asciiExportFallback(name string) string {
	ext := ""
	if i := strings.LastIndex(name, "."); i >= 0 {
		ext = name[i:]
	}
	return "qianfilm-export" + ext
}

func episodeIndex(p *domain.Project, id string) int {
	for i := range p.Episodes {
		if p.Episodes[i].ID == id {
			return i
		}
	}
	return 0
}

func csvCell(s string) string {
	if strings.HasPrefix(s, "=") || strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "@") {
		s = "'" + s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// subtitleSrt 对齐 editor-core.js subtitleSrt + compositionCues（按镜头时长累计时间轴）。
//
// 对白兜底必须走 captionDialogueForShot（剥掉「人名：」标签）：
// render/subtitle-core.js 的 cuesFor 兜底用的就是 captionDialogue(shot)，
// 这里若直接用 s.Dialogue，导出的 srt 和烧进画面的字幕会对不上，
// 而且同样会把「旁白：」「沈小满：」写进字幕文件。
func subtitleSrt(shots []domain.Shot) string {
	type cue struct {
		text       string
		start, end float64
	}
	var cues []cue
	offset := 0.0
	for i := range shots {
		s := shots[i]
		if len(s.Subtitles) > 0 {
			for _, raw := range s.Subtitles {
				m, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if b, ok := m["hidden"].(bool); ok && b {
					continue
				}
				cues = append(cues, cue{
					text:  strOf(m["text"]),
					start: offset + numOr(m["start"], 0),
					end:   offset + numOr(m["end"], s.Duration),
				})
			}
		} else if s.Dialogue != "" {
			cues = append(cues, cue{text: captionDialogueForShot(&s), start: offset, end: offset + s.Duration})
		}
		offset += s.Duration
	}
	var sb strings.Builder
	for i, cue := range cues {
		sb.WriteString(fmt.Sprintf("%d\n%s --> %s\n%s\n\n",
			i+1, srtTime(cue.start), srtTime(cue.end), strings.TrimSpace(strings.ReplaceAll(cue.text, "\r", ""))))
	}
	return sb.String()
}

func srtTime(seconds float64) string {
	ms := int(math.Max(0, math.Round(seconds*1000)))
	h, m, s := ms/3600000, (ms/60000)%60, (ms/1000)%60
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms%1000)
}

// Copy POST /projects/:id/copy
func (h *ExportHandler) Copy(c *gin.Context) {
	var body struct {
		Revision int64  `json:"revision"`
		Title    string `json:"title"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	src, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if body.Revision != src.Revision {
		apperr.Fail(c, apperr.WithStatus(409, "项目已更新，请刷新后再复制"))
		return
	}
	raw, _ := json.Marshal(src)
	var copy domain.Project
	if err := json.Unmarshal(raw, &copy); err != nil {
		apperr.Fail(c, err)
		return
	}
	copy.ID = newID()
	title := body.Title
	if title == "" {
		r := []rune(src.Title)
		if len(r) > 74 {
			r = r[:74]
		}
		title = string(r) + " · 副本"
	}
	copy.Title = title
	copy.Revision = 1
	now := time.Now()
	copy.CreatedAt = now
	copy.UpdatedAt = now
	copy.Archived = false
	for i := range copy.Episodes {
		copy.Episodes[i].LastAssetReplacement = nil
	}
	if err := h.repo.Create(&copy, middleware.UserID(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, &copy)
}

// Import POST /projects/import
func (h *ExportHandler) Import(c *gin.Context) {
	var body struct {
		Backup json.RawMessage `json:"backup"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if len(body.Backup) > 8000000 {
		apperr.Fail(c, apperr.WithStatus(413, "文字备份过大，请控制在 8 百万字符内"))
		return
	}
	var backup struct {
		Project json.RawMessage `json:"project"`
	}
	if err := json.Unmarshal(body.Backup, &backup); err != nil || len(backup.Project) == 0 {
		apperr.Fail(c, apperr.New("备份文件格式无效"))
		return
	}
	var p domain.Project
	if err := json.Unmarshal(backup.Project, &p); err != nil {
		apperr.Fail(c, apperr.New("备份文件格式无效"))
		return
	}
	if p.Title == "" {
		apperr.Fail(c, apperr.New("备份文件缺少项目名称"))
		return
	}
	p.ID = newID()
	p.Revision = 1
	now := time.Now()
	p.CreatedAt = now
	p.UpdatedAt = now
	p.Archived = false
	for i := range p.Episodes {
		p.Episodes[i].LastAssetReplacement = nil
	}
	if err := h.repo.Create(&p, middleware.UserID(c)); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, &p)
}
