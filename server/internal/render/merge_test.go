package render

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"qianfilm/internal/provider"
)

func TestCanvasClipAndMergeWithTransition(t *testing.T) {
	ffmpeg := canvasTestTool(t, "FFMPEG_PATH", "ffmpeg")
	ffprobe := canvasTestTool(t, "FFPROBE_PATH", "ffprobe")
	dir := t.TempDir()
	const red = "11111111111111111111111111111111.mp4"
	const blue = "22222222222222222222222222222222.mp4"
	for _, fixture := range []struct{ name, filter string }{{red, "color=c=red:s=90x160:d=2"}, {blue, "color=c=blue:s=160x90:d=2"}} {
		cmd := exec.Command(ffmpeg, "-y", "-loglevel", "error", "-f", "lavfi", "-i", fixture.filter, "-c:v", "libx264", "-threads", "2", filepath.Join(dir, fixture.name))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create source: %s (%v)", output, err)
		}
	}
	ctx := context.Background()
	trimmed, err := MergeVideos(ctx, nil, dir, ffmpeg, ffprobe, []string{"/media/" + red}, MergeOptions{Clip: true, Start: 0.5, End: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	if duration := provider.ProbeDuration(ctx, ffprobe, filepath.Join(dir, filepath.Base(trimmed["video"].(string)))); math.Abs(duration-1) > 0.15 || trimmed["width"] != 90 || trimmed["height"] != 160 {
		t.Fatalf("clip duration or dimensions: %v (%v seconds)", trimmed, duration)
	}
	if _, err := MergeVideos(ctx, nil, dir, ffmpeg, ffprobe, []string{"/media/" + red}, MergeOptions{Clip: true, End: 4}); err == nil {
		t.Fatal("clip accepted an end point beyond the source")
	}
	joined, err := MergeVideos(ctx, nil, dir, ffmpeg, ffprobe, []string{trimmed["video"].(string), "/media/" + blue}, MergeOptions{Transition: "fade", Overlap: 0.4})
	if err != nil {
		t.Fatal(err)
	}
	if duration := provider.ProbeDuration(ctx, ffprobe, filepath.Join(dir, filepath.Base(joined["video"].(string)))); math.Abs(duration-2.6) > 0.15 {
		t.Fatalf("expected transition overlap in output file, got %v seconds", duration)
	}

	composed, err := MergeVideos(ctx, nil, dir, ffmpeg, ffprobe, []string{"/media/" + red, "/media/" + blue}, MergeOptions{
		Clips: []MergeClip{
			{Start: 0.5, End: 1.5, Speed: 2, Volume: 0.5},
			{Start: 0, End: 2, Speed: 1, Volume: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if duration := provider.ProbeDuration(ctx, ffprobe, filepath.Join(dir, filepath.Base(composed["video"].(string)))); math.Abs(duration-2.5) > 0.2 {
		t.Fatalf("expected trimmed and speed-adjusted clips to total 2.5 seconds, got %v", duration)
	}
	if _, err := MergeVideos(ctx, nil, dir, ffmpeg, ffprobe, []string{"/media/" + red}, MergeOptions{
		Clips: []MergeClip{{Speed: 3}},
	}); err == nil {
		t.Fatal("merge accepted an unsupported clip speed")
	}
}

func canvasTestTool(t *testing.T, env, name string) string {
	t.Helper()
	if path := os.Getenv(env); path != "" {
		return path
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is needed to verify video output", name)
	}
	return path
}
