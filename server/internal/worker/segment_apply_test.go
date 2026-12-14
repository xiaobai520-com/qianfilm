package worker

import "testing"

func segmentTestShots(ids ...string) []any {
	shots := make([]any, 0, len(ids))
	for _, id := range ids {
		shots = append(shots, map[string]any{"id": id, "duration": 2.0, "description": id})
	}
	return shots
}

func segmentTestShot(episode map[string]any, id string) map[string]any {
	shot := findShot(episode, id)
	if shot == nil {
		return nil
	}
	return shot
}

// 未写进 videoSegments 的镜头在生成时会被 workerSegmentLayout 自动切成一段。
// 写回必须用同一套切法，否则会报「视频分段已变化」，把已经出片的任务判失败。
func TestApplySegmentVideoHandlesUnsegmentedShot(t *testing.T) {
	episode := map[string]any{
		"shots":         segmentTestShots("a", "b"),
		"videoSegments": []any{},
	}
	result := map[string]any{
		"video": "/media/clip.mp4", "model": "seedance", "lastFrame": "/media/last.jpg", "generatedAudio": true,
	}
	if err := applySegmentVideo(episode, "b", result); err != nil {
		t.Fatalf("applySegmentVideo: %v", err)
	}
	shot := segmentTestShot(episode, "b")
	if shot == nil || str(shot["video"]) != "/media/clip.mp4" {
		t.Fatalf("video was not written: %+v", shot)
	}
	if shot["sourceStart"].(float64) != 0 {
		t.Fatalf("single-shot segment sourceStart = %v", shot["sourceStart"])
	}
	if got := len(shot["videoVersions"].([]any)); got != 1 {
		t.Fatalf("videoVersions = %d", got)
	}
}

// 任务执行期间分段头被改掉/并段时，执行侧带回的 segmentShotIds 仍应能落回原镜头。
func TestApplySegmentVideoFallsBackToCapturedShotIDs(t *testing.T) {
	episode := map[string]any{
		"shots":         segmentTestShots("a", "b", "c"),
		"videoSegments": []any{[]any{"c"}},
	}
	result := map[string]any{
		"video": "/media/clip.mp4", "model": "seedance",
		// JSON 往返后会是 []any，这里直接覆盖两种情况里更常见的一种。
		"segmentShotIds": []any{"a", "b"},
	}
	if err := applySegmentVideo(episode, "removed-head", result); err != nil {
		t.Fatalf("applySegmentVideo: %v", err)
	}
	for _, id := range []string{"a", "b"} {
		shot := segmentTestShot(episode, id)
		if shot == nil || str(shot["video"]) != "/media/clip.mp4" {
			t.Fatalf("shot %s did not receive the video: %+v", id, shot)
		}
	}
	if segmentTestShot(episode, "a")["sourceStart"].(float64) != 0 ||
		segmentTestShot(episode, "b")["sourceStart"].(float64) != 2 {
		t.Fatalf("source offsets are wrong: a=%v b=%v",
			segmentTestShot(episode, "a")["sourceStart"], segmentTestShot(episode, "b")["sourceStart"])
	}
	if segmentTestShot(episode, "c")["video"] != nil {
		t.Fatalf("unrelated shot c was modified")
	}
}

// 镜头全被删掉时不能把已出片的任务判失败。
func TestApplySegmentVideoMissingTargetDoesNotFail(t *testing.T) {
	episode := map[string]any{
		"shots":         segmentTestShots("a"),
		"videoSegments": []any{},
	}
	result := map[string]any{"video": "/media/clip.mp4", "model": "seedance"}
	if err := applySegmentVideo(episode, "gone", result); err != nil {
		t.Fatalf("missing target should not fail a paid job: %v", err)
	}
}
