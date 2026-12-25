package handler

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/repo"
)

// DubbingHandler 对齐原 index.mjs 的 PATCH /projects/:id/episodes/:eid/dubbing
// （dubbing.mjs editDubbing）：narration / initialize / settings / save-line /
// remove-line / select-version / arrange / fit-shot / captions。
type DubbingHandler struct {
	repo *repo.ProjectRepo
}

func NewDubbingHandler(r *repo.ProjectRepo) *DubbingHandler {
	return &DubbingHandler{repo: r}
}

type dubbingReq struct {
	Revision       int64    `json:"revision"`
	Operation      string   `json:"operation"`
	ShotID         string   `json:"shotId"`
	LineID         string   `json:"lineId"`
	VersionID      string   `json:"versionId"`
	Voice          any      `json:"voice"`
	VoiceOverride  any      `json:"voiceOverride"`
	Enabled        *bool    `json:"enabled"`
	OriginalVolume *float64 `json:"originalVolume"`
	Text           any      `json:"text"`
	SpeakerID      string   `json:"speakerId"`
	Start          *float64 `json:"start"`
	Volume         *float64 `json:"volume"`
	PlaybackRate   *float64 `json:"playbackRate"`
}

func (h *DubbingHandler) Patch(c *gin.Context) {
	var body dubbingReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	episodeID := c.Param("eid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, episodeID)
		if err != nil {
			return err
		}
		if err := editDubbing(p, e, &body); err != nil {
			return err
		}
		invalidateEpisode(e)
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// ---------- dubbing-core.js 对应工具（map 形态，Dubbing 是开放结构） ----------

// dubVoiceSettings 对齐 voiceSettings()：null 返回 nil（清空音色），否则校验 {voiceId,speed,pitch}。
//
// 具体校验与归一化都走 asset.go::voiceSettings —— 同一个 map 两套规则，
// 迟早会出现「资产里能存、配音时被判非法」这种前后打架的问题。
func dubVoiceSettings(value any) (map[string]any, error) {
	if value == nil {
		return nil, nil
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil, apperr.New("请选择配音音色")
	}
	return voiceSettings(m)
}

// dubCheckedVoice 对齐 checkedVoice()：原版还会向语音服务商发一次试听请求校验音色，
// v2 的音色校验在生成任务执行时进行（GenerateSpeech 会再次校验），这里只做结构校验。
func dubCheckedVoice(value any) (any, error) {
	voice, err := dubVoiceSettings(value)
	if err != nil || voice == nil {
		return nil, err
	}
	return voice, nil
}

func dubMapOf(shot *domain.Shot) map[string]any {
	if m, ok := shot.Dubbing.(map[string]any); ok && m != nil {
		return m
	}
	m := map[string]any{"enabled": true, "originalVolume": float64(0), "lines": []any{}}
	shot.Dubbing = m
	return m
}

func dubLines(dub map[string]any) []any {
	lines, _ := dub["lines"].([]any)
	return lines
}

// dubActive 对齐 activeDub()：当前启用版本。
func dubActive(line map[string]any) map[string]any {
	versions, _ := line["versions"].([]any)
	activeID, _ := line["activeVersion"].(string)
	for _, v := range versions {
		if vm, ok := v.(map[string]any); ok && vm["id"] == activeID {
			return vm
		}
	}
	return nil
}

// dubLineVoice 对齐 lineVoice()：解析一句台词实际使用的音色。
func dubLineVoice(p *domain.Project, e *domain.Episode, line map[string]any) (map[string]any, error) {
	speakerID, _ := line["speakerId"].(string)
	var actor *domain.Asset
	if speakerID != "" {
		for i := range p.Assets {
			a := &p.Assets[i]
			if a.ID == speakerID && a.Kind == "character" && !a.Archived {
				actor = a
				break
			}
		}
		if actor == nil {
			return nil, apperr.New("配音角色不存在或已归档")
		}
	}
	var voice any
	if vo, ok := line["voiceOverride"]; ok && vo != nil {
		voice = vo
	} else if actor != nil && actor.SpeechVoice != nil {
		voice = actor.SpeechVoice
	} else if speakerID == "" && e.NarrationVoice != nil {
		voice = e.NarrationVoice
	}
	if voice == nil {
		if speakerID != "" {
			return nil, apperr.New("请先保存角色的配音音色")
		}
		return nil, apperr.New("请先保存旁白音色")
	}
	return dubVoiceSettings(voice)
}

// dubSpeakerBound 这一句的说话人是否绑了音色（没 speakerId 时按旁白音色判断）。
//
// 只影响「建立配音台词」的默认勾选：绑了的排进配音轨，没绑的交给视频模型。
func dubSpeakerBound(p *domain.Project, e *domain.Episode, speakerID string) bool {
	if speakerID == "" {
		return e != nil && dubVoiceBound(e.NarrationVoice)
	}
	for i := range p.Assets {
		a := &p.Assets[i]
		if a.ID == speakerID && a.Kind == "character" && !a.Archived {
			return dubVoiceBound(a.SpeechVoice)
		}
	}
	return false
}

func dubVoiceBound(voice any) bool {
	v, ok := voice.(map[string]any)
	if !ok || v == nil {
		return false
	}
	return strings.TrimSpace(orS(v["voiceId"])) != ""
}

// dubCueStart 从出场安排里找这句台词原本的起点（按文本比对，找不到就不动）。
func dubCueStart(shot *domain.Shot, text string) (float64, bool) {
	if shot == nil || shot.Staging == nil || len(shot.Staging.Speech) == 0 {
		return 0, false
	}
	norm := func(s string) string { return strings.Join(strings.Fields(s), "") }
	want := norm(text)
	if want == "" {
		return 0, false
	}
	for _, cue := range shot.Staging.Speech {
		if cue.End <= cue.Start {
			continue
		}
		if got := norm(cue.Text); got == want || strings.Contains(got, want) {
			return cue.Start, true
		}
	}
	return 0, false
}

// dubFingerprint 对齐 speechFingerprint()：JSON.stringify([speakerId,voiceId,speed,text])。
//
// pitch 非零时插在 speed 与 text 之间。不带上它的话，用户把同一个音色的
// 音调从 0 改成 -3，已有配音会被判成「没变化」，永远不重新合成 ——
// 界面显示已绑定、听起来还是老嗓子。
func dubFingerprint(line map[string]any, voice map[string]any) string {
	speakerID, _ := line["speakerId"].(string)
	text, _ := line["text"].(string)
	parts := []any{speakerID, voice["voiceId"], voice["speed"]}
	if pitch := numOr(voice["pitch"], 0); pitch != 0 {
		parts = append(parts, pitch)
	}
	parts = append(parts, text)
	raw, _ := json.Marshal(parts)
	return string(raw)
}

type dubClip struct {
	line     map[string]any
	version  map[string]any
	start    float64
	duration float64
	end      float64
}

type dubIssue struct {
	lineID  string
	typ     string
	message string
}

// dubTiming 对齐 dubTiming()：台词排布与问题清单。
func dubTiming(p *domain.Project, e *domain.Episode, shot *domain.Shot) ([]dubClip, []dubIssue, float64) {
	dub, _ := shot.Dubbing.(map[string]any)
	var lines []any
	if dub != nil {
		lines, _ = dub["lines"].([]any)
	}
	if dub != nil && dub["enabled"] == false {
		return nil, nil, 0
	}
	var clips []dubClip
	var issues []dubIssue
	for _, raw := range lines {
		line, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		lineID, _ := line["id"].(string)
		if line["enabled"] == false {
			continue
		}
		voice, err := dubLineVoice(p, e, line)
		if err != nil {
			issues = append(issues, dubIssue{lineID: lineID, typ: "voice", message: err.Error()})
		}
		version := dubActive(line)
		if version == nil {
			issues = append(issues, dubIssue{lineID: lineID, typ: "missing", message: "台词尚未生成配音"})
			continue
		}
		if voice != nil {
			fp, _ := version["fingerprint"].(string)
			if fp != "" && fp != dubFingerprint(line, voice) {
				issues = append(issues, dubIssue{lineID: lineID, typ: "stale", message: "台词或音色已修改，请重新生成或选择匹配版本"})
			}
		}
		start := numOr(line["start"], 0)
		vdur := numOr(version["duration"], 0)
		rate := numOr(line["playbackRate"], 0)
		if rate == 0 {
			rate = 1
		}
		end := start + vdur/rate
		if end > shot.Duration+0.025 {
			issues = append(issues, dubIssue{lineID: lineID, typ: "overflow", message: "配音超出镜头时长"})
		}
		clips = append(clips, dubClip{line: line, version: version, start: start, duration: vdur / rate, end: end})
	}
	// 重叠检查：按 start 排序后逐段比较。
	ordered := append([]dubClip(nil), clips...)
	for i := 0; i < len(ordered); i++ {
		for j := i + 1; j < len(ordered); j++ {
			if ordered[j].start < ordered[i].start {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}
	previousEnd := 0.0
	for _, clip := range ordered {
		if clip.start < previousEnd-0.025 {
			id, _ := clip.line["id"].(string)
			issues = append(issues, dubIssue{lineID: id, typ: "overlap", message: "台词时间重叠，请调整起点或顺序排列"})
		}
		if clip.end > previousEnd {
			previousEnd = clip.end
		}
	}
	end := 0.0
	for _, clip := range clips {
		if clip.end > end {
			end = clip.end
		}
	}
	return clips, issues, end
}

var dubDialogueRe = regexp.MustCompile(`^([^：:\n]{1,80})[：:]\s*(.+)$`)

// dubParentheticalRe 匹配标签末尾的括注（全角/半角）。
var dubParentheticalRe = regexp.MustCompile(`（[^（）]*）|\([^()]*\)`)

// dubSpeakerName 把「林越（心声）」「王总（湿透，气急）」还原成角色名。
//
// 原版 dialogueLines 直接拿正则组 1 的整段去比对 asset.name，遇到带括注的
// 台词必然匹配失败 —— speakerId 留空后整句被当成旁白。
// 现场后果：角色台词全按旁白音色合成（旁白音色没保存时直接报「请先保存旁白音色」），
// 成片里就只有旁白/环境音，角色一句都没有。
// 括注是表演提示，不是名字的一部分，这里从右往左剥掉再比对。
func dubSpeakerName(raw string) string {
	name := trimDub(raw)
	for {
		stripped := trimDub(dubParentheticalRe.ReplaceAllString(name, ""))
		if stripped == "" || stripped == name {
			break
		}
		name = stripped
	}
	return name
}

// dubDialogueLines 对齐 dialogueLines()：按换行拆分镜头对白并识别说话角色。
func dubDialogueLines(p *domain.Project, dialogue string) []map[string]any {
	parts := splitBlankLines(dialogue)
	out := make([]map[string]any, 0, len(parts))
	for _, text := range parts {
		speakerID := ""
		m := dubDialogueRe.FindStringSubmatch(text)
		if m != nil {
			name := dubSpeakerName(m[1])
			for i := range p.Assets {
				a := &p.Assets[i]
				if a.Kind == "character" && !a.Archived && a.Name == name {
					speakerID = a.ID
					break
				}
			}
			if speakerID != "" || name == "旁白" || name == "Narrator" {
				text = m[2]
			}
		}
		out = append(out, map[string]any{"speakerId": speakerID, "text": text})
	}
	return out
}

// splitBlankLines 对齐 JS 的 split(/\n+/).map(trim).filter(Boolean)。
func splitBlankLines(s string) []string {
	out := []string{}
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			part := trimDub(s[start:i])
			if part != "" {
				out = append(out, part)
			}
			start = i + 1
		}
	}
	return out
}

func trimDub(s string) string {
	// strings.TrimSpace 覆盖全角空格（U+3000）等 Unicode 空白，
	// 等价于 JS 的 String.prototype.trim。
	return strings.TrimSpace(s)
}

// ---------- editDubbing 主体 ----------

func editDubbing(p *domain.Project, e *domain.Episode, body *dubbingReq) error {
	op := body.Operation

	if op == "narration" {
		voice, err := dubCheckedVoice(body.Voice)
		if err != nil {
			return err
		}
		if voice == nil {
			e.NarrationVoice = nil
		} else {
			e.NarrationVoice = voice
		}
		return nil
	}

	if op == "initialize" {
		var targets []*domain.Shot
		if body.ShotID != "" {
			s, err := shotOf(e, body.ShotID)
			if err != nil {
				return err
			}
			targets = []*domain.Shot{s}
		} else {
			for i := range e.Shots {
				targets = append(targets, &e.Shots[i])
			}
		}
		for _, shot := range targets {
			if dub, ok := shot.Dubbing.(map[string]any); ok && dub != nil {
				if lines := dubLines(dub); len(lines) > 0 {
					continue
				}
			}
			parsed := dubDialogueLines(p, shot.Dialogue)
			if len(parsed) > 12 {
				return apperr.New("每镜最多 12 句台词，请拆分镜头")
			}
			// 人声分工（2026-11-19 用户口径）：
			//   绑了音色的角色 → 排进配音轨（TTS 用他的音色念）；
			//   没绑音色的角色 → 由视频模型自己配音，这行**不排进配音轨**，
			//   否则批量生成时会报「请先保存角色的配音音色」，成片还会出现两套人声。
			// 没绑的那些行仍然建出来（enabled=false + modelVoiced=true）：
			// 用户随时可以在配音台给它手动指定一个音色再打开。
			lines := make([]any, 0, len(parsed))
			modelVoiced := 0
			for _, line := range parsed {
				speakerID, _ := line["speakerId"].(string)
				text, _ := line["text"].(string)
				entry := map[string]any{
					"id": newID(), "speakerId": speakerID, "text": line["text"],
					"start": float64(0), "autoStart": true, "volume": float64(1),
					"playbackRate": float64(1), "enabled": true, "versions": []any{},
				}
				// 有时间轴就按出场安排里的起点放：混合镜里模型念别人的台词时，
				// 配音不能一律从 0 秒开始，否则两个人抢着说话。
				if start, ok := dubCueStart(shot, text); ok {
					entry["start"] = start
					entry["autoStart"] = false
				}
				if !dubSpeakerBound(p, e, speakerID) {
					entry["enabled"] = false
					entry["modelVoiced"] = true
					modelVoiced++
				}
				lines = append(lines, entry)
			}
			// 原声：混合镜里原声必须留着（没绑的角色靠它出声），
			// 全部绑定时才照旧压到 0，只留配音轨。
			orig := 0.0
			if modelVoiced > 0 {
				orig = 1
			}
			shot.Dubbing = map[string]any{"enabled": true, "originalVolume": orig, "lines": lines}
		}
		return nil
	}

	shot, err := shotOf(e, body.ShotID)
	if err != nil {
		return err
	}
	dub := dubMapOf(shot)
	lines := dubLines(dub)
	// 用户手动改过配音，就不再算「自动排的时间轴」：下次重拍视频时自动流程
	// 不会再覆盖这份数据（见 worker/finish.go applyAutoDubbing）。
	delete(dub, "auto")

	switch op {
	case "settings":
		if body.Enabled == nil {
			return apperr.New("配音开关无效")
		}
		dub["enabled"] = *body.Enabled
		vol, err := boundedNumber(orF(body.OriginalVolume, 0), "原声音量", 0, 2)
		if err != nil {
			return err
		}
		dub["originalVolume"] = vol
		if *body.Enabled {
			delete(dub, "needsReview")
		}

	case "save-line":
		var line map[string]any
		if body.LineID != "" {
			for _, raw := range lines {
				if lm, ok := raw.(map[string]any); ok && lm["id"] == body.LineID {
					line = lm
					break
				}
			}
			if line == nil {
				return apperr.NotFound("台词不存在")
			}
		}
		if line == nil && len(lines) >= 12 {
			return apperr.New("每镜最多 12 句台词")
		}
		speakerID := body.SpeakerID
		if speakerID != "" {
			found := false
			for i := range p.Assets {
				a := &p.Assets[i]
				if a.ID == speakerID && a.Kind == "character" && !a.Archived {
					found = true
					break
				}
			}
			if !found {
				return apperr.NotFound("配音角色不存在")
			}
		}
		text, err := apperr.Text(orS(body.Text), "配音台词", 1000, true)
		if err != nil {
			return err
		}
		start, err := boundedNumber(orF(body.Start, 0), "配音起点", 0, 600)
		if err != nil {
			return err
		}
		volume, err := boundedNumber(orF(body.Volume, 1), "配音音量", 0, 2)
		if err != nil {
			return err
		}
		rate, err := boundedNumber(orF(body.PlaybackRate, 1), "播放速度", 0.5, 2)
		if err != nil {
			return err
		}
		enabled := body.Enabled == nil || *body.Enabled
		var override any
		if body.VoiceOverride != nil {
			override, err = dubCheckedVoice(body.VoiceOverride)
			if err != nil {
				return err
			}
		}
		fields := map[string]any{
			"text": text, "speakerId": speakerID, "start": start, "volume": volume,
			"playbackRate": rate, "enabled": enabled, "voiceOverride": override,
		}
		if line != nil {
			for k, v := range fields {
				line[k] = v
			}
			line["autoStart"] = false
		} else {
			entry := map[string]any{"id": newID(), "autoStart": false, "versions": []any{}}
			for k, v := range fields {
				entry[k] = v
			}
			dub["lines"] = append(lines, entry)
		}

	case "remove-line":
		index := -1
		for i, raw := range lines {
			if lm, ok := raw.(map[string]any); ok && lm["id"] == body.LineID {
				index = i
				break
			}
		}
		if index < 0 {
			return apperr.NotFound("台词不存在")
		}
		dub["lines"] = append(lines[:index], lines[index+1:]...)

	case "select-version":
		var line map[string]any
		for _, raw := range lines {
			if lm, ok := raw.(map[string]any); ok && lm["id"] == body.LineID {
				line = lm
				break
			}
		}
		var version map[string]any
		if line != nil {
			for _, v := range dubLines(line) {
				if vm, ok := v.(map[string]any); ok && vm["id"] == body.VersionID {
					version = vm
					break
				}
			}
		}
		if version == nil {
			return apperr.NotFound("配音版本不存在")
		}
		if _, err := dubVoiceSettings(version); err != nil {
			return err
		}
		if speakerID, _ := version["speakerId"].(string); speakerID != "" {
			found := false
			for i := range p.Assets {
				a := &p.Assets[i]
				if a.ID == speakerID && a.Kind == "character" && !a.Archived {
					found = true
					break
				}
			}
			if !found {
				return apperr.New("此版本角色已移除或归档")
			}
		}
		line["text"] = version["text"]
		line["speakerId"] = version["speakerId"]
		line["voiceOverride"] = map[string]any{"voiceId": version["voiceId"], "speed": version["speed"]}
		line["activeVersion"] = version["id"]

	case "arrange":
		cursor := 0.0
		for _, raw := range dubLines(dub) {
			line, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if line["enabled"] == false {
				continue
			}
			version := dubActive(line)
			if version == nil {
				return apperr.New("请先完成所有启用台词的配音")
			}
			line["start"] = round3(cursor)
			line["autoStart"] = false
			rate := numOr(line["playbackRate"], 0)
			if rate == 0 {
				rate = 1
			}
			cursor += numOr(version["duration"], 0)/rate + 0.12
		}

	case "fit-shot":
		clips, issues, end := dubTiming(p, e, shot)
		bad := len(clips) == 0
		for _, issue := range issues {
			if issue.typ != "overflow" {
				bad = true
				break
			}
		}
		if bad {
			return apperr.New("请先生成有效配音")
		}
		target := math.Ceil(end*1000) / 1000
		if target < shot.Duration {
			target = shot.Duration
		}
		// 镜头时长是计划值；HappyWan 等模型可生成 45 秒，不能再把配音延展卡在 30 秒。
		duration, err := boundedNumber(target, "镜头时长", 0.1, 600)
		if err != nil {
			return err
		}
		shot.Duration = duration
		dub["holdLastFrame"] = true

	case "captions":
		clips, issues, _ := dubTiming(p, e, shot)
		if len(issues) > 0 {
			return apperr.New("请先解决配音缺失、变更或超时问题")
		}
		subs := make([]any, 0, len(clips))
		for _, clip := range clips {
			text, _ := clip.line["text"].(string)
			end := clip.end
			if end > shot.Duration {
				end = shot.Duration
			}
			subs = append(subs, map[string]any{
				"text": text, "start": clip.start, "end": round3(end), "hidden": false,
			})
		}
		shot.Subtitles = subs
		shot.Subtitle = nil

	default:
		return apperr.New("配音操作无效")
	}
	return nil
}

// orF 取指针数值，nil 用默认值（对应 JS 的 body.x ?? def）。
func orF(v *float64, def float64) float64 {
	if v == nil {
		return def
	}
	return *v
}

// orS 把 any 文本安全转 string，非字符串按空串处理（后续 required 校验兜底）。
func orS(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// dubbingTargetOf 对齐原 dubbing.mjs dubbingTarget()：台词配音入队时
// 解析实际音色与指纹，返回需要合并进任务 input 的字段。
func dubbingTargetOf(p *domain.Project, input map[string]any) (map[string]any, string, error) {
	e, err := episodeOf(p, strOf(input["episodeId"]))
	if err != nil {
		return nil, "", err
	}
	shot, err := shotOf(e, strOf(input["shotId"]))
	if err != nil {
		return nil, "", err
	}
	dub, _ := shot.Dubbing.(map[string]any)
	var lines []any
	if dub != nil {
		lines, _ = dub["lines"].([]any)
	}
	lineID := strOf(input["lineId"])
	var line map[string]any
	for _, raw := range lines {
		if lm, ok := raw.(map[string]any); ok && lm["id"] == lineID {
			line = lm
			break
		}
	}
	if line == nil {
		return nil, "", apperr.NotFound("配音台词不存在")
	}
	if (dub != nil && dub["enabled"] == false) || line["enabled"] == false {
		return nil, "", apperr.New("请先启用镜头和台词配音")
	}
	var versions []any
	versions, _ = line["versions"].([]any)
	if len(versions) >= 20 {
		return nil, "", apperr.New("每句最多保留 20 个配音版本，请新增台词继续")
	}
	voice, err := dubLineVoice(p, e, line)
	if err != nil {
		return nil, "", err
	}
	fingerprint := dubFingerprint(line, voice)
	if fp, ok := input["speechFingerprint"]; ok && strOf(fp) != "" && strOf(fp) != fingerprint {
		return nil, "", apperr.WithStatus(409, "台词或音色已变化，请重新规划配音，已完成结果保留")
	}
	speechText, _ := line["text"].(string)
	// 音色整份带上（voiceId/speed/pitch/style）：只挑两个键的话，
	// AI 设计出来的音调会在入队这一步丢掉，合成出来还是原调。
	out := map[string]any{
		"speechText": speechText, "speechFingerprint": fingerprint,
	}
	for k, v := range voice {
		out[k] = v
	}
	return out, fingerprint, nil
}
