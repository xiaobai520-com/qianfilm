package worker

import "testing"

func TestPreserveSegmentVideosKeepsOldVersionsOnce(t *testing.T) {
	first := map[string]any{"id": "a", "video": "/media/current.mp4", "videoVersions": []any{map[string]any{"url": "/media/older.mp4"}}}
	second := map[string]any{"id": "b", "video": "/media/current.mp4"}
	untouched := map[string]any{"id": "c", "video": "/media/untouched.mp4"}
	episode := map[string]any{
		"shots": []any{first, second, untouched}, "videoSegments": []any{[]any{"a", "b"}, []any{"c"}},
	}
	replacements := []any{map[string]any{"id": "new"}, untouched}
	preserveSegmentVideos(episode, replacements)
	preserveSegmentVideos(episode, replacements)
	archive, _ := episode["previousSegmentVideos"].([]any)
	if len(archive) != 2 {
		t.Fatalf("expected current and older video only: %#v", archive)
	}
	for i, url := range []string{"/media/current.mp4", "/media/older.mp4"} {
		entry := archive[i].(map[string]any)
		if entry["url"] != url || entry["segment"] != 1 {
			t.Fatalf("incorrect archive entry: %#v", entry)
		}
	}
}
