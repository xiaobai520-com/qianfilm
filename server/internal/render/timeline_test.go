package render

import (
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTimelineExportCutsVideoAndMixesAudio(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	media := t.TempDir()
	video, voice := "11111111111111111111111111111111.mp4", "22222222222222222222222222222222.wav"
	makeMedia := func(args ...string) {
		t.Helper()
		if data, err := exec.Command(ffmpeg, append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("create sample: %v: %s", err, data)
		}
	}
	makeMedia("-f", "lavfi", "-i", "color=blue:s=80x120:r=24:d=2", "-c:v", "libx264", "-threads", "1", filepath.Join(media, video))
	makeMedia("-f", "lavfi", "-i", "sine=frequency=600:duration=1", filepath.Join(media, voice))
	result, err := MergeVideos(context.Background(), map[string]any{"ratio": "9:16"}, media, ffmpeg, ffprobe,
		[]string{"/media/" + video, "/media/" + video}, MergeOptions{
			Aspect:    "1:1",
			Subtitles: []map[string]any{{"start": 0.0, "end": 0.7, "text": "Timeline subtitle", "style": map[string]any{"font": "Arial", "size": 96.0, "position": 50.0}}},
			Clips:     []MergeClip{{End: 0.75, Speed: 1, Volume: 1}, {Start: 1, End: 1.75, Speed: 1, Volume: 1}},
			Audio:     []TimelineAudio{{URL: "/media/" + voice, At: 0.5, MergeClip: MergeClip{Speed: 1, Volume: 1}}},
		})
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(media, filepath.Base(result["video"].(string)))
	info, err := probeMedia(context.Background(), ffprobe, output)
	if err != nil || !info.HasVideo || !info.HasAudio || info.Width != 720 || info.Height != 720 || math.Abs(info.Duration-1.5) > 0.12 {
		t.Fatalf("unexpected export: %+v, %v", info, err)
	}
	frame, err := exec.Command(ffmpeg, "-v", "error", "-ss", "0.25", "-i", output, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	white := 0
	for index := 0; index+2 < len(frame); index += 3 {
		if frame[index] > 180 && frame[index+1] > 180 && frame[index+2] > 180 {
			white++
		}
	}
	if white < 50 {
		t.Fatal("exported subtitles are missing from the video frame")
	}
	for _, interval := range []struct{ start, duration, want string }{
		{"0.10", "0.20", "max_volume: -91.0 dB"},
		{"0.65", "0.20", "max_volume: -"},
	} {
		data, err := exec.Command(ffmpeg, "-hide_banner", "-ss", interval.start, "-i", output, "-t", interval.duration, "-vn", "-af", "volumedetect", "-f", "null", "-").CombinedOutput()
		volume := string(data)
		if err != nil || !strings.Contains(volume, interval.want) || interval.start == "0.65" && strings.Contains(volume, "max_volume: -91.0 dB") {
			t.Fatalf("unexpected audio at %s: %v: %s", interval.start, err, volume)
		}
	}
}

func TestTimelineExportIncludesStillFramesBeyondSource(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	dir := t.TempDir()
	const video = "33333333333333333333333333333333.mp4"
	cmd := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "color=blue:s=80x120:r=24:d=1",
		"-f", "lavfi", "-i", "sine=frequency=600:duration=1", "-c:v", "libx264", "-c:a", "aac", "-threads", "1", filepath.Join(dir, video))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create sample: %v: %s", err, output)
	}
	ctx := context.Background()
	result, err := MergeVideos(ctx, nil, dir, ffmpeg, ffprobe, []string{"/media/" + video}, MergeOptions{
		Clips: []MergeClip{{End: 1, Speed: 1, Volume: 1, HoldStart: 0.5, HoldEnd: 0.75}},
	})
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, filepath.Base(result["video"].(string)))
	// Probe the video stream itself so audio padding cannot mask a truncated video.
	duration, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=duration", "-of", "csv=p=0", output).Output()
	if err != nil || !strings.HasPrefix(string(duration), "2.25") {
		t.Fatalf("expected a 2.25-second video stream, got %q (%v)", duration, err)
	}
}
