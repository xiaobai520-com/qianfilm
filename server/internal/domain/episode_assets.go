package domain

import (
	"slices"
	"strings"
)

// PopulateUsedAssetIDs adds the list for the episode asset panel without changing stored project associations.
func (p *Project) PopulateUsedAssetIDs() {
	if p.CreationMode == "canvas" {
		return
	}
	for i := range p.Episodes {
		e := &p.Episodes[i]
		ids := e.AssetIDsInUse(p.Assets)
		e.UsedAssetIDs = &ids
	}
}

// AssetIDsInUse includes current recognition, manually assigned assets and assets used by existing shots.
// Old associations could have been copied from other episodes, so they require evidence in this episode.
func (e *Episode) AssetIDsInUse(assets []Asset) []string {
	used := make(map[string]bool)
	for _, id := range e.ManualAssetIDs {
		if slices.Contains(e.AssetIDs, id) {
			used[id] = true
		}
	}
	if e.RecognizedAssetIDs != nil {
		for _, id := range *e.RecognizedAssetIDs {
			if slices.Contains(e.AssetIDs, id) {
				used[id] = true
			}
		}
	}
	var text strings.Builder
	if e.RecognizedAssetIDs == nil {
		text.WriteString(e.Script)
	}
	for _, shot := range e.Shots {
		for _, id := range shot.ResolvedAssetIDs() {
			used[id] = true
		}
		if shot.SceneCell != nil {
			used[shot.SceneCell.AssetID] = true
		}
		if shot.StagingFusion != nil {
			used[shot.StagingFusion.AssetID] = true
		}
		if shot.Staging != nil {
			for _, entry := range shot.Staging.Entries {
				used[entry.AssetID] = true
			}
			for _, cue := range shot.Staging.Speech {
				used[cue.SpeakerID] = true
			}
		}
		if e.RecognizedAssetIDs == nil {
			text.WriteString("\n" + shot.Description + "\n" + shot.Dialogue)
		}
	}

	episodeText := strings.ToLower(text.String())
	ids := make([]string, 0)
	for _, asset := range assets {
		if asset.ID == "" || asset.Archived || asset.Kind == "voice" || slices.Contains(e.RemovedAssetIDs, asset.ID) {
			continue
		}
		if used[asset.ID] {
			ids = append(ids, asset.ID)
		} else if e.RecognizedAssetIDs == nil && slices.Contains(e.AssetIDs, asset.ID) {
			name := strings.ToLower(strings.TrimSpace(asset.Name))
			if name != "" && strings.Contains(episodeText, name) {
				ids = append(ids, asset.ID)
			}
		}
	}
	return ids
}

// ResolvedAssetIDs follows the same precedence as the video workbench.
func (shot Shot) ResolvedAssetIDs() []string {
	if shot.ReferenceAssetIDs != nil {
		return shot.ReferenceAssetIDs
	}
	if assoc, ok := shot.AssetAssociations.(map[string]any); ok {
		if ids, ok := assoc["ids"].([]string); ok {
			return ids
		}
		if raw, ok := assoc["ids"].([]any); ok {
			ids := make([]string, 0, len(raw))
			for _, value := range raw {
				if id, ok := value.(string); ok {
					ids = append(ids, id)
				}
			}
			return ids
		}
	}
	return shot.AssetIDs
}
