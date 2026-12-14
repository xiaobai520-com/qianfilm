package domain

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEpisodeAssetPanelUsesTheCurrentEpisode(t *testing.T) {
	var project Project
	err := json.Unmarshal([]byte(`{
	  "creationMode":"whole",
	  "assets":[
	    {"id":"actor","kind":"character","name":"林雨"},
	    {"id":"old","kind":"scene","name":"旧仓库"},
	    {"id":"manual","kind":"prop","name":"手动添加"},
	    {"id":"shot","kind":"scene","name":"镜头内使用"},
	    {"id":"removed","kind":"prop","name":"已移除"},
	    {"id":"hidden","kind":"prop","name":"已归档","archived":true},
	    {"id":"other","kind":"prop","name":"另一集的道具"}
	  ],
	  "episodes":[
	    {"id":"a","script":"林雨在旧仓库里寻找已移除和已归档的物件。","scriptConfirmed":true,
	     "assetIds":["actor","old","manual","removed","hidden","other"],"manualAssetIds":["manual"],"removedAssetIds":["removed"],
	     "shots":[{"id":"first","assetIds":["other"],"assetAssociations":{"ids":["shot"]}}]},
	    {"id":"b","assetIds":[]}
	  ]
	}`), &project)
	if err != nil {
		t.Fatal(err)
	}
	project.PopulateUsedAssetIDs()
	episode := &project.Episodes[0]
	if got := *episode.UsedAssetIDs; !slices.Equal(got, []string{"actor", "old", "manual", "shot"}) {
		t.Fatalf("legacy project shows the wrong episode assets: %v", got)
	}
	if ids := project.Episodes[1].UsedAssetIDs; ids == nil || *ids == nil || len(*ids) != 0 {
		t.Fatalf("empty episode should return an empty list: %v", ids)
	}

	recognized := []string{"actor", "old"}
	episode.RecognizedAssetIDs = &recognized
	episode.AssetsConfirmed = true
	episode.SetScript("林雨在河边等船。")
	if episode.RecognizedAssetIDs != nil || episode.AssetsConfirmed || episode.ScriptConfirmed {
		t.Fatal("editing the script must invalidate recognition and confirmations")
	}
	if got := episode.AssetIDsInUse(project.Assets); !slices.Equal(got, []string{"actor", "manual", "shot"}) {
		t.Fatalf("edited script shows obsolete assets: %v", got)
	}
	if len(project.Assets) != 7 || len(episode.AssetIDs) != 6 {
		t.Fatal("viewing or editing the script should preserve the project assets and stored associations")
	}
}
