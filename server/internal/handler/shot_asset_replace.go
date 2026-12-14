package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
	"qianfilm/internal/worker"
)

type shotAssetReplaceRequest struct {
	Revision    int64    `json:"revision"`
	FromAssetID string   `json:"fromAssetId"`
	ToAssetID   string   `json:"toAssetId"`
	SegmentIDs  []string `json:"segmentIds"`
}

type shotAssetSegmentUse struct {
	ID        string `json:"id"`
	Index     int    `json:"index"`
	ShotCount int    `json:"shotCount"`
}

type shotAssetSegment struct {
	id    string
	shots []*domain.Shot
}

func shotAssetSegments(episode *domain.Episode) []shotAssetSegment {
	groups := groupShotIDs(episode.Shots, episode.VideoSegments)
	result := make([]shotAssetSegment, 0, len(groups))
	start := 0
	for _, ids := range groups {
		group := shotAssetSegment{id: ids[0]}
		for i := start; i < start+len(ids); i++ {
			group.shots = append(group.shots, &episode.Shots[i])
		}
		result = append(result, group)
		start += len(ids)
	}
	return result
}

func replaceableAsset(asset *domain.Asset) bool {
	return !asset.Archived && (asset.Kind == "character" || asset.Kind == "scene" || asset.Kind == "prop")
}

func (h *ShotHandler) ShotAssetUsage(c *gin.Context) {
	p, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	episode, err := episodeOf(p, c.Param("eid"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"revision": p.Revision, "usage": shotAssetUsage(p, episode)})
}

func shotAssetUsage(p *domain.Project, episode *domain.Episode) map[string][]shotAssetSegmentUse {
	usage := make(map[string][]shotAssetSegmentUse)
	projectMap := shotAssetProjectMap(p)
	for index, group := range shotAssetSegments(episode) {
		counts := make(map[string]int)
		for _, shot := range group.shots {
			for _, id := range shotAssetUsageIDs(projectMap, shot) {
				counts[id]++
			}
		}
		for _, asset := range p.Assets {
			if count := counts[asset.ID]; count > 0 && replaceableAsset(&asset) {
				usage[asset.ID] = append(usage[asset.ID], shotAssetSegmentUse{ID: group.id, Index: index + 1, ShotCount: count})
			}
		}
	}
	return usage
}

func shotAssetProjectMap(p *domain.Project) map[string]any {
	var project map[string]any
	_ = json.Unmarshal(mustMarshal(map[string]any{"assets": p.Assets}), &project)
	return project
}

func shotAssetUsageIDs(project map[string]any, shot *domain.Shot) []string {
	// Include the same character and scene fallbacks as the video reference builder.
	shotMap := map[string]any{"description": shot.Description}
	if shot.Staging != nil {
		shotMap["staging"] = map[string]any{"lighting": shot.Staging.Lighting, "timeOfDay": shot.Staging.TimeOfDay}
	}
	refs := shot.ResolvedAssetIDs()
	if refs != nil {
		values := make([]any, len(refs))
		for i, id := range refs {
			values[i] = id
		}
		shotMap["assetIds"] = values
	}
	ids := provider.ShotAssetIDsForReplacement(project, shotMap)
	ids = append(ids, shot.References...)
	if shot.SceneCell != nil {
		ids = append(ids, shot.SceneCell.AssetID)
	}
	if shot.StagingFusion != nil {
		ids = append(ids, shot.StagingFusion.AssetID)
		if cell := shot.StagingFusion.CameraCell; cell != nil {
			ids = append(ids, cell.AssetID)
		}
	}
	if shot.Staging != nil {
		for _, entry := range shot.Staging.Entries {
			ids = append(ids, entry.AssetID)
		}
		for _, cue := range shot.Staging.Speech {
			ids = append(ids, cue.SpeakerID)
		}
	}
	if dub, ok := shot.Dubbing.(map[string]any); ok {
		for _, raw := range dubLines(dub) {
			if line, ok := raw.(map[string]any); ok {
				ids = append(ids, strOf(line["speakerId"]))
			}
		}
	}
	return unique(ids)
}

func (h *ShotHandler) ReplaceShotAssets(c *gin.Context) {
	var request shotAssetReplaceRequest
	if c.ShouldBindJSON(&request) != nil || request.Revision < 1 || len(request.SegmentIDs) == 0 {
		apperr.Fail(c, apperr.New("请选择要替换的资产和分段"))
		return
	}
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), request.Revision, func(p *domain.Project) error {
		if p.Archived {
			return apperr.Conflict("项目已归档，请先恢复后编辑")
		}
		episode, err := episodeOf(p, c.Param("eid"))
		if err != nil {
			return err
		}
		return replaceEpisodeShotAssets(p, episode, request, h.cfg())
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func replaceEpisodeShotAssets(p *domain.Project, episode *domain.Episode, request shotAssetReplaceRequest, cfg *provider.Config) error {
	from, fromErr := assetOf(p, request.FromAssetID)
	to, toErr := assetOf(p, request.ToAssetID)
	if fromErr != nil || toErr != nil || !replaceableAsset(from) || !replaceableAsset(to) || from.ID == to.ID || from.Kind != to.Kind {
		return apperr.New("请选择两个不同的同类资产")
	}
	groups := make(map[string]shotAssetSegment)
	for _, group := range shotAssetSegments(episode) {
		groups[group.id] = group
	}
	history := &domain.ShotAssetReplacement{Revision: p.Revision + 1, FromAssetID: from.ID, ToAssetID: to.ID}
	seenSegments, recorded := make(map[string]bool), make(map[string]bool)
	projectMap := shotAssetProjectMap(p)
	promptUpdates := make(map[string]string)
	oldRefsBySegment := make(map[string][]provider.VideoPromptReference)
	replaceName := assetNameReplacement(p.Assets, from, to)
	var selectedGroups []shotAssetSegment
	for _, id := range request.SegmentIDs {
		group, exists := groups[id]
		if !exists || seenSegments[id] {
			return apperr.Conflict("分段已变化，请重新选择")
		}
		seenSegments[id] = true
		selectedGroups = append(selectedGroups, group)
	}
	var promptProject, promptEpisode map[string]any
	for _, group := range selectedGroups {
		for _, shot := range group.shots {
			if prompt, ok := shot.Direction[provider.PromptOverrideKey].(string); ok && strings.TrimSpace(prompt) != "" {
				promptUpdates[shot.ID] = prompt
				if promptProject == nil {
					_ = json.Unmarshal(mustMarshal(p), &promptProject)
					_ = json.Unmarshal(mustMarshal(episode), &promptEpisode)
				}
				if _, loaded := oldRefsBySegment[group.id]; !loaded {
					oldRefsBySegment[group.id] = replacementPromptRefs(promptProject, promptEpisode, group.id, cfg)
				}
			}
		}
	}
	for _, group := range selectedGroups {
		matched := 0
		for _, shot := range group.shots {
			if slices.Contains(shotAssetUsageIDs(projectMap, shot), from.ID) {
				replaceAssetInShot(shot, from, to, replaceName)
				matched++
			}
		}
		if matched == 0 {
			return apperr.Conflict("选中的分段已没有该资产，请重新选择")
		}
		history.AffectedShots += matched
		for _, shot := range group.shots {
			if !recorded[shot.ID] {
				recorded[shot.ID] = true
				history.ShotIDs = append(history.ShotIDs, shot.ID)
			}
		}
		// Video mode belongs to the segment lead. A replacement in a later
		// shot must also bypass a lead frame that still shows the old assets.
		useReplacementReferences(group.shots[0])
	}
	if len(promptUpdates) > 0 {
		var nextProject, nextEpisode map[string]any
		_ = json.Unmarshal(mustMarshal(p), &nextProject)
		_ = json.Unmarshal(mustMarshal(episode), &nextEpisode)
		for segmentID, oldRefs := range oldRefsBySegment {
			newRefs := replacementPromptRefs(nextProject, nextEpisode, segmentID, cfg)
			for _, shot := range groups[segmentID].shots {
				if prompt := promptUpdates[shot.ID]; prompt != "" {
					shot.Direction[provider.PromptOverrideKey] = refreshReplacementPrompt(prompt, oldRefs, newRefs, from.ID, to.ID, replaceName)
				}
			}
		}
	}
	if !slices.Contains(episode.AssetIDs, to.ID) {
		episode.AssetIDs = append(episode.AssetIDs, to.ID)
	}
	if slices.Contains(episode.RemovedAssetIDs, to.ID) {
		episode.RemovedAssetIDs = filterOut(episode.RemovedAssetIDs, to.ID)
	}
	episode.LastAssetReplacement = history
	return nil
}

func useReplacementReferences(shot *domain.Shot) {
	switch strOf(shot.Generation["mode"]) {
	case "reference", "video-reference":
		return
	case "", "auto":
		if shot.Image == "" {
			return
		}
	}
	if shot.Generation == nil {
		shot.Generation = make(map[string]any)
	}
	shot.Generation["mode"] = "reference"
}

func replaceAssetInShot(shot *domain.Shot, from, to *domain.Asset, replaceName func(string) string) {
	shot.AssetIDs = replacedAssetIDs(shot.AssetIDs, from.ID, to.ID)
	shot.ReferenceAssetIDs = replacedAssetIDs(shot.ReferenceAssetIDs, from.ID, to.ID)
	shot.References = replacedAssetIDs(shot.References, from.ID, to.ID)
	if assoc, ok := shot.AssetAssociations.(map[string]any); ok {
		if ids := associationIDs(assoc); slices.Contains(ids, from.ID) {
			assoc["ids"] = replacedAssetIDs(ids, from.ID, to.ID)
		}
	}
	if ids := shot.ResolvedAssetIDs(); !slices.Contains(ids, to.ID) {
		ids = append(slices.Clone(ids), to.ID)
		switch assoc, _ := shot.AssetAssociations.(map[string]any); {
		case shot.ReferenceAssetIDs != nil:
			shot.ReferenceAssetIDs = ids
		case associationIDs(assoc) != nil:
			assoc["ids"] = ids
		default:
			shot.AssetIDs = ids
		}
	}
	delete(shot.AppearanceSelections, from.ID)
	shot.Description = replaceName(shot.Description)
	shot.Camera = replaceName(shot.Camera)
	shot.Dialogue = replaceName(shot.Dialogue)
	for key, value := range shot.Direction {
		if key != provider.PromptOverrideKey {
			if text, ok := value.(string); ok {
				shot.Direction[key] = replaceName(text)
			}
		}
	}
	for key, value := range shot.Continuity {
		if text, ok := value.(string); ok {
			shot.Continuity[key] = replaceName(text)
		}
	}
	if assoc, ok := shot.AssetAssociations.(map[string]any); ok {
		if _, hasText := assoc["text"]; hasText {
			assoc["text"] = string(mustMarshal([]string{shot.Description, shot.Dialogue, shot.Camera}))
		}
	}
	if stage := shot.Staging; stage != nil {
		stage.Lighting = replaceName(stage.Lighting)
		stage.TimeOfDay = replaceName(stage.TimeOfDay)
		for i := range stage.Entries {
			entry := &stage.Entries[i]
			if entry.AssetID == from.ID {
				entry.AssetID = to.ID
			}
			entry.Action = replaceName(entry.Action)
			entry.Position = replaceName(entry.Position)
			entry.PlacementNote = replaceName(entry.PlacementNote)
		}
		for i := range stage.Speech {
			cue := &stage.Speech[i]
			if cue.SpeakerID == from.ID {
				cue.SpeakerID, cue.Speaker = to.ID, to.Name
			} else if cue.SpeakerID == "" {
				cue.Speaker = replaceName(cue.Speaker)
			}
			cue.Text = replaceName(cue.Text)
		}
	}
	if dub, ok := shot.Dubbing.(map[string]any); ok {
		for _, raw := range dubLines(dub) {
			line, ok := raw.(map[string]any)
			if ok && line["speakerId"] == from.ID {
				line["speakerId"] = to.ID
				dub["needsReview"] = true
			}
		}
	}
	if from.Kind == "scene" {
		oldCell := shot.SceneCell != nil && shot.SceneCell.AssetID == from.ID
		oldFusion := shot.StagingFusion != nil && (shot.StagingFusion.AssetID == from.ID ||
			(shot.StagingFusion.CameraCell != nil && shot.StagingFusion.CameraCell.AssetID == from.ID))
		if oldCell {
			shot.SceneCell = nil
		}
		if oldFusion {
			shot.StagingFusion = nil
		}
		removeReplacedSceneViews(shot, from, oldCell || oldFusion)
		if shot.SceneCell == nil && shot.StagingFusion == nil {
			clearSceneCoordinates(shot.Staging)
		}
	}
	useReplacementReferences(shot)
}

func replacedAssetIDs(ids []string, from, to string) []string {
	if !slices.Contains(ids, from) {
		return ids
	}
	result := make([]string, 0, len(ids))
	seenReplacement := false
	for _, id := range ids {
		if id == from || id == to {
			if seenReplacement {
				continue
			}
			seenReplacement = true
			id = to
		}
		result = append(result, id)
	}
	return result
}

func associationIDs(assoc map[string]any) []string {
	if ids, ok := assoc["ids"].([]string); ok {
		return ids
	}
	var ids []string
	if raw, ok := assoc["ids"].([]any); ok && raw != nil {
		ids = make([]string, 0, len(raw))
		for _, value := range raw {
			if id, ok := value.(string); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func clearSceneCoordinates(stage *domain.Staging) {
	if stage == nil {
		return
	}
	for i := range stage.Entries {
		entry := &stage.Entries[i]
		entry.X, entry.Y, entry.CameraX, entry.CameraY = nil, nil, nil, nil
		entry.Path, entry.CameraPath = nil, nil
		entry.PlacementNote = ""
	}
}

func removeReplacedSceneViews(shot *domain.Shot, from *domain.Asset, clearUnknown bool) {
	if clearUnknown {
		shot.SceneViews = nil
		return
	}
	oldURLs := map[string]bool{storage.Canonical(from.Image): true}
	for _, raw := range from.SceneViews {
		if view, ok := raw.(map[string]any); ok {
			raw = view["url"]
		}
		if url, ok := raw.(string); ok {
			oldURLs[storage.Canonical(url)] = true
		}
	}
	shot.SceneViews = slices.DeleteFunc(shot.SceneViews, func(url string) bool { return oldURLs[storage.Canonical(url)] })
}

func assetNameReplacement(assets []domain.Asset, from, to *domain.Asset) func(string) string {
	var names []string
	for _, asset := range assets {
		if asset.Name != "" && asset.Name != from.Name && strings.Contains(asset.Name, from.Name) {
			names = append(names, asset.Name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	wordBoundary := strings.IndexFunc(from.Name, func(r rune) bool { return r > unicode.MaxASCII }) < 0
	wordRune := func(r rune) bool {
		return r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_')
	}
	return func(text string) string {
		if from.Name == "" || from.Name == to.Name || !strings.Contains(text, from.Name) {
			return text
		}
		var result strings.Builder
		for at := 0; at < len(text); {
			protected := ""
			for _, name := range names {
				if strings.HasPrefix(text[at:], name) {
					protected = name
					break
				}
			}
			if protected != "" {
				result.WriteString(protected)
				at += len(protected)
				continue
			}
			if strings.HasPrefix(text[at:], from.Name) {
				prev, _ := utf8.DecodeLastRuneInString(text[:at])
				next, _ := utf8.DecodeRuneInString(text[at+len(from.Name):])
				if !wordBoundary || !wordRune(prev) && !wordRune(next) {
					result.WriteString(to.Name)
					at += len(from.Name)
					continue
				}
			}
			_, size := utf8.DecodeRuneInString(text[at:])
			result.WriteString(text[at : at+size])
			at += size
		}
		return result.String()
	}
}

func replacementPromptRefs(project, episode map[string]any, segmentID string, cfg *provider.Config) []provider.VideoPromptReference {
	target, _ := worker.SegmentTargetForPrompt(project, episode, segmentID, segmentID, cfg)
	if target == nil {
		return nil
	}
	preview, _ := provider.VideoPromptForShot(project, target, cfg)
	return preview.References
}

var replacementImageNumber = regexp.MustCompile(`参考图\s*(\d+)`)
var replacementImageDeclaration = regexp.MustCompile(`^\s*参考图\s*\d+\s*是`)

func refreshReplacementPrompt(prompt string, before, after []provider.VideoPromptReference, from, to string, replaceName func(string) string) string {
	newNumbers := make(map[string]int)
	for _, ref := range after {
		if ref.MediaType == "image" {
			newNumbers[ref.AssetID] = ref.Index
		}
	}
	oldNumbers := make(map[string]int)
	for _, ref := range before {
		if ref.MediaType == "image" {
			id := ref.AssetID
			if id == from {
				id = to
			}
			oldNumbers[fmt.Sprint(ref.Index)] = newNumbers[id]
		}
	}
	var lines []string
	for _, line := range strings.Split(replaceName(prompt), "\n") {
		if replacementImageDeclaration.MatchString(line) {
			continue
		}
		line = replacementImageNumber.ReplaceAllStringFunc(line, func(match string) string {
			index := oldNumbers[replacementImageNumber.FindStringSubmatch(match)[1]]
			if index > 0 {
				return fmt.Sprintf("参考图%d", index)
			}
			return "场景与资产参考"
		})
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func (h *ShotHandler) UndoShotAssetReplacement(c *gin.Context) {
	var request struct {
		Revision            int64 `json:"revision"`
		ReplacementRevision int64 `json:"replacementRevision"`
	}
	if c.ShouldBindJSON(&request) != nil || request.Revision < 1 || request.ReplacementRevision < 2 {
		apperr.Fail(c, apperr.New("没有可撤回的替换"))
		return
	}
	p, err := h.repo.UpdateOwnedFromHistory(c.Param("id"), middleware.UserID(c), request.Revision, func(p *domain.Project, load func(int64) (*domain.Project, error)) error {
		if p.Archived {
			return apperr.Conflict("项目已归档，请先恢复后编辑")
		}
		episode, err := episodeOf(p, c.Param("eid"))
		if err != nil {
			return err
		}
		record := episode.LastAssetReplacement
		if record == nil || record.Revision != request.ReplacementRevision || record.Revision > p.Revision {
			return apperr.Conflict("可撤回的替换已变化，请刷新后重试")
		}
		if _, err := assetOf(p, record.FromAssetID); err != nil {
			return apperr.Conflict("原资产已删除，无法撤回这次替换")
		}
		before, err := load(record.Revision - 1)
		if err != nil {
			return err
		}
		after := p
		if p.Revision != record.Revision {
			after, err = load(record.Revision)
			if err != nil {
				return err
			}
		}
		return undoEpisodeShotAssets(episode, before, after, record)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func undoEpisodeShotAssets(episode *domain.Episode, beforeProject, afterProject *domain.Project, record *domain.ShotAssetReplacement) error {
	before, beforeErr := episodeOf(beforeProject, episode.ID)
	after, afterErr := episodeOf(afterProject, episode.ID)
	if beforeErr != nil || afterErr != nil || after.LastAssetReplacement == nil || after.LastAssetReplacement.Revision != record.Revision {
		return apperr.Conflict("替换记录对应的项目版本不存在")
	}
	for _, id := range record.ShotIDs {
		current, currentErr := shotOf(episode, id)
		old, oldErr := shotOf(before, id)
		applied, appliedErr := shotOf(after, id)
		if currentErr != nil || oldErr != nil || appliedErr != nil {
			return apperr.Conflict("替换涉及的镜头已变化，无法撤回")
		}
		if err := revertShotAssetFields(current, old, applied); err != nil {
			return apperr.Conflict(fmt.Sprintf("镜头 %d 的相关内容已修改，无法撤回这次替换", slices.IndexFunc(episode.Shots, func(s domain.Shot) bool { return s.ID == id })+1))
		}
	}
	id := record.ToAssetID
	inUse := slices.ContainsFunc(episode.Shots, func(shot domain.Shot) bool {
		return slices.Contains(shot.ResolvedAssetIDs(), id)
	})
	if !slices.Contains(before.AssetIDs, id) && slices.Contains(after.AssetIDs, id) && !inUse &&
		!slices.Contains(episode.ManualAssetIDs, id) &&
		(episode.RecognizedAssetIDs == nil || !slices.Contains(*episode.RecognizedAssetIDs, id)) {
		episode.AssetIDs = slices.DeleteFunc(episode.AssetIDs, func(value string) bool { return value == id })
	}
	if slices.Contains(before.RemovedAssetIDs, id) && !slices.Contains(after.RemovedAssetIDs, id) &&
		!slices.Contains(episode.RemovedAssetIDs, id) {
		episode.RemovedAssetIDs = append(episode.RemovedAssetIDs, id)
	}
	episode.LastAssetReplacement = before.LastAssetReplacement
	return nil
}

func revertShotAssetFields(current, before, after *domain.Shot) error {
	parts := make([]map[string]json.RawMessage, 3)
	for i, shot := range []*domain.Shot{current, before, after} {
		if err := json.Unmarshal(mustMarshal(shot), &parts[i]); err != nil {
			return err
		}
	}
	if err := restoreAssetChanges(parts[0], parts[1], parts[2]); err != nil {
		return err
	}
	var restored domain.Shot
	if err := json.Unmarshal(mustMarshal(parts[0]), &restored); err != nil {
		return err
	}
	*current = restored
	return nil
}

// Revert only keys changed by the replacement. Nested objects are merged per
// key, while ordered data such as reference lists must still match as a whole.
func restoreAssetChanges(live, before, after map[string]json.RawMessage) error {
	keys := make(map[string]bool)
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for key := range keys {
		old, applied, current := before[key], after[key], live[key]
		if bytes.Equal(old, applied) || bytes.Equal(current, old) {
			continue
		}
		if bytes.Equal(current, applied) {
			if old == nil {
				delete(live, key)
			} else {
				live[key] = old
			}
			continue
		}
		var oldObject, appliedObject, currentObject map[string]json.RawMessage
		if len(current) == 0 || current[0] != '{' || (len(old) != 0 && old[0] != '{') || (len(applied) != 0 && applied[0] != '{') {
			return apperr.Conflict("替换后的字段已修改")
		}
		_ = json.Unmarshal(old, &oldObject)
		_ = json.Unmarshal(applied, &appliedObject)
		_ = json.Unmarshal(current, &currentObject)
		if err := restoreAssetChanges(currentObject, oldObject, appliedObject); err != nil {
			return err
		}
		live[key] = mustMarshal(currentObject)
	}
	return nil
}
