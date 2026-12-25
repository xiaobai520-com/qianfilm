package render

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

const mergeMaxSeconds = 600 // 10 分钟上限，与整集合成的限制一致

type MergeClip struct {
	Start     float64
	End       float64 // 0 uses the source's end
	Speed     float64
	Volume    float64
	HoldStart float64 // Timeline seconds of the first frame, before the source plays.
	HoldEnd   float64 // Timeline seconds of the last frame, after the source plays.
}

type MergeOptions struct {
	Clip       bool
	Start      float64
	End        float64 // 0 uses the source's end
	Transition string
	Overlap    float64
	Clips      []MergeClip
	Audio      []TimelineAudio
	Aspect     string
	Subtitles  []map[string]any
	Inspect    func(string, float64) error
}

type TimelineAudio struct {
	URL string
	At  float64
	MergeClip
}

func MergeVideos(ctx context.Context, project map[string]any, mediaDir, ffmpeg, ffprobe string, videos []string, options ...MergeOptions) (map[string]any, error) {
	var edit MergeOptions
	if len(options) > 0 {
		edit = options[0]
	}
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	if len(videos) == 0 {
		return nil, apperr.New("多轨时间线还没有可剪辑的视频")
	}
	if len(videos) > 40 {
		return nil, apperr.New("一次最多剪辑 40 段视频，请拆分时间线")
	}
	if edit.Clip && len(videos) != 1 {
		return nil, apperr.New("剪辑节点一次处理一段视频")
	}
	transition := map[string]any{"type": edit.Transition, "duration": edit.Overlap}
	if _, _, err := transitionSettings(transition); err != nil {
		return nil, err
	}

	dir, err := os.MkdirTemp(mediaDir, "merge-")
	if err != nil {
		return nil, apperr.New("合成临时目录创建失败")
	}
	defer os.RemoveAll(dir)

	ratio, _ := project["ratio"].(string)
	if edit.Aspect == "16:9" || edit.Aspect == "9:16" || edit.Aspect == "1:1" {
		ratio = edit.Aspect
	}
	iw, ih := 1280, 720
	if ratio == "9:16" {
		iw, ih = 720, 1280
	} else if ratio == "1:1" {
		iw, ih = 720, 720
	}

	outputID := provider.NewID()
	outputVideo := filepath.Join(mediaDir, outputID+".mp4")
	coverPath := filepath.Join(mediaDir, outputID+".jpg")
	completed := false
	defer func() {
		if !completed {
			os.Remove(outputVideo)
			os.Remove(coverPath)
		}
	}()

	var frames []map[string]any
	total := 0.0
	for i, url := range videos {
		key := storage.Canonical(url)
		if _, err := provider.MediaPath(key, mediaDir); err != nil {
			return nil, apperr.New("请连接已上传或生成的视频素材")
		}
		source, err := storage.LocalizeFile(ctx, mediaDir, key)
		if err != nil {
			return nil, apperr.NotFound(fmt.Sprintf("第 %d 段视频无法读取，请检查源素材", i+1))
		}
		info, err := probeMedia(ctx, ffprobe, source)
		if err != nil {
			return nil, err
		}
		if !info.HasVideo {
			return nil, apperr.New(fmt.Sprintf("第 %d 段素材没有视频轨道", i+1))
		}
		duration := info.Duration
		if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
			return nil, apperr.New(fmt.Sprintf("第 %d 段素材时长读不出来，可能文件损坏", i+1))
		}
		clip := MergeClip{End: duration, Speed: 1, Volume: 1}
		if edit.Clip {
			clip.Start = edit.Start
			if edit.End > 0 {
				clip.End = edit.End
			}
		} else if i < len(edit.Clips) {
			clip = edit.Clips[i]
			if clip.End <= 0 {
				clip.End = duration
			}
			if clip.Speed == 0 {
				clip.Speed = 1
			}
			if clip.Speed < 0.5 || clip.Speed > 2 {
				return nil, apperr.New("片段倍速需在 0.5–2 倍之间")
			}
			if clip.Volume < 0 || clip.Volume > 1 {
				return nil, apperr.New("片段音量需在 0–100% 之间")
			}
		}
		if math.IsNaN(clip.Start) || math.IsNaN(clip.End) || clip.Start < 0 || clip.End > duration+0.05 || clip.End-clip.Start < 0.09999 {
			return nil, apperr.New("剪辑范围超出源视频时长，或保留部分不足 0.1 秒")
		}
		if math.IsNaN(clip.HoldStart+clip.HoldEnd) || clip.HoldStart < 0 || clip.HoldEnd < 0 {
			return nil, apperr.New("片段的定格时长无效")
		}
		clip.End = min(clip.End, duration)
		duration = (clip.End - clip.Start) / clip.Speed
		if duration < 0.09999 {
			return nil, apperr.New("剪辑后至少保留 0.1 秒")
		}
		duration += clip.HoldStart + clip.HoldEnd
		if edit.Clip && info.Width >= 2 && info.Height >= 2 {
			scale := min(1.0, 1280.0/float64(max(info.Width, info.Height)))
			iw = max(2, int(math.Round(float64(info.Width)*scale/2))*2)
			ih = max(2, int(math.Round(float64(info.Height)*scale/2))*2)
		}
		total += duration
		if total > mergeMaxSeconds+0.00001 {
			return nil, apperr.New("剪辑后总时长超过 10 分钟，请拆分时间线")
		}
		out := filepath.Join(dir, fmt.Sprintf("%d.mp4", i))
		if _, err := provider.RunProcess(ctx, ffmpeg, mergeClipArgs(source, info.HasAudio, clip, iw, ih, out)); err != nil {
			return nil, err
		}
		frames = append(frames, map[string]any{"duration": duration, "transition": transition})
	}
	joined := filepath.Join(dir, "0.mp4")
	if len(frames) > 1 {
		timeline := CompositionTimeline(frames)
		if err := joinShots(ctx, ffmpeg, timeline, dir, 4, "veryfast"); err != nil {
			return nil, err
		}
		total = timeline[len(timeline)-1].End
		joined = filepath.Join(dir, "joined.mp4")
	}
	if len(edit.Audio) > 0 {
		mixed := filepath.Join(dir, "mixed.mp4")
		if err := mixTimelineAudio(ctx, ffmpeg, ffprobe, mediaDir, joined, mixed, total, edit.Audio); err != nil {
			return nil, err
		}
		joined = mixed
	}
	if captions := timelineASS(edit.Subtitles, iw, ih, total); captions != "" {
		if err := burnTimelineSubtitles(ctx, ffmpeg, dir, joined, outputVideo, captions); err != nil {
			return nil, err
		}
	} else if err := os.Rename(joined, outputVideo); err != nil {
		return nil, apperr.New("无法保存视频结果")
	}
	if edit.Inspect != nil {
		if err := edit.Inspect(outputID+".mp4", total); err != nil {
			return nil, err
		}
	}

	// 首帧当封面：画布列表和节点卡片都要一张图，否则合成完节点是黑的。
	// 抽不出来不算失败（与视频生成链路的取舍一致：正片已经好了，别为封面扔掉它）。
	coverOK := false
	if _, err := provider.RunProcess(ctx, ffmpeg, []string{
		"-y", "-nostdin", "-i", outputVideo, "-frames:v", "1", "-q:v", "2", "-threads", "2", coverPath,
	}); err == nil {
		if st, e := os.Stat(coverPath); e == nil && st.Size() > 0 {
			coverOK = true
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, apperr.New("任务已取消")
	}
	storage.Upload(ctx, outputVideo, "/media/"+outputID+".mp4", "video/mp4")
	result := map[string]any{
		"video":     "/media/" + outputID + ".mp4",
		"duration":  math.Round(total*1000) / 1000,
		"createdAt": time.Now().UTC().Format(time.RFC3339),
		"width":     iw,
		"height":    ih,
	}
	if coverOK {
		storage.Upload(ctx, coverPath, "/media/"+outputID+".jpg", "image/jpeg")
		result["url"] = "/media/" + outputID + ".jpg"
	}
	completed = true
	return result, nil
}

func mixTimelineAudio(ctx context.Context, ffmpeg, ffprobe, mediaDir, video, output string, length float64, clips []TimelineAudio) error {
	args := []string{"-y", "-nostdin", "-i", video}
	labels := "[0:a]"
	var filters []string
	for i, clip := range clips {
		if clip.At >= length || clip.Volume == 0 {
			continue
		}
		key := storage.Canonical(clip.URL)
		if _, err := provider.MediaPath(key, mediaDir); err != nil {
			return apperr.New("请连接已上传或生成的音频素材")
		}
		source, err := storage.LocalizeFile(ctx, mediaDir, key)
		if err != nil {
			return err
		}
		info, err := probeMedia(ctx, ffprobe, source)
		if err != nil {
			return err
		}
		end := clip.End
		if end == 0 {
			end = info.Duration
		}
		if !info.HasAudio || clip.Start < 0 || end > info.Duration+0.05 || end-clip.Start < 0.09999 || clip.Speed < 0.5 || clip.Speed > 2 || clip.Volume < 0 || clip.Volume > 1 {
			return apperr.New("音频片段范围、倍速或音量无效")
		}
		input := len(filters) + 1
		args = append(args, "-ss", trimZero(clip.Start), "-t", trimZero(min(end, info.Duration)-clip.Start), "-i", source)
		label := fmt.Sprintf("[audio%d]", i)
		filters = append(filters, fmt.Sprintf("[%d:a]asetpts=PTS-STARTPTS,atempo=%s,aresample=48000,volume=%s,adelay=%d:all=1%s",
			input, trimZero(clip.Speed), trimZero(clip.Volume), int(math.Round(clip.At*1000)), label))
		labels += label
	}
	if len(filters) == 0 {
		return os.Rename(video, output)
	}
	filters = append(filters, fmt.Sprintf("%samix=inputs=%d:duration=first:normalize=0,alimiter=limit=0.95:level=false[out]", labels, len(filters)+1))
	args = append(args, "-filter_complex", strings.Join(filters, ";"), "-map", "0:v:0", "-map", "[out]", "-c:v", "copy", "-c:a", "aac", "-movflags", "+faststart", output)
	_, err := provider.RunProcess(ctx, ffmpeg, args)
	return err
}

// mergeClipArgs renders the source interval, with optional still frames at either end.
func mergeClipArgs(source string, hasAudio bool, clip MergeClip, width, height int, output string) []string {
	segment := clip.End - clip.Start
	playTime := segment / clip.Speed
	duration := playTime + clip.HoldStart + clip.HoldEnd
	args := []string{"-y", "-nostdin", "-filter_threads", "2", "-ss", trimZero(clip.Start), "-t", trimZero(segment), "-i", source}
	audioOut := "0:a:0"
	if !hasAudio {
		// 缺音轨的片段补一段静音，保证 concat 后每段的音轨结构一致。
		args = append(args, "-f", "lavfi", "-t", trimZero(duration), "-i", "anullsrc=r=48000:cl=stereo")
		audioOut = "1:a:0"
	}
	scale := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=24",
		width, height, width, height)
	if clip.Speed != 1 {
		scale += ",setpts=PTS/" + trimZero(clip.Speed)
	}
	hasHolds := clip.HoldStart > 0 || clip.HoldEnd > 0
	if hasHolds {
		scale += ",fps=24,tpad=start_mode=clone:stop_mode=clone:start_duration=" + trimZero(clip.HoldStart) + ":stop_duration=" + trimZero(clip.HoldEnd)
	}
	var filters []string
	if hasAudio {
		if clip.Speed != 1 {
			filters = append(filters, "atempo="+trimZero(clip.Speed))
		}
		if clip.Volume != 1 {
			filters = append(filters, "volume="+trimZero(clip.Volume))
		}
		if hasHolds {
			filters = append(filters, "atrim=duration="+trimZero(playTime))
			if clip.HoldStart > 0 {
				filters = append(filters, fmt.Sprintf("adelay=%d:all=1", int(math.Round(clip.HoldStart*1000))))
			}
		}
	}
	audioFilter := strings.Join(append(filters, "apad"), ",")
	args = append(args,
		"-map", "0:v:0", "-map", audioOut, "-t", trimZero(duration), "-vf", scale,
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "22",
		"-pix_fmt", "yuv420p", "-threads", "2", "-movflags", "+faststart", "-af", audioFilter,
		"-c:a", "aac", "-ar", "48000", "-ac", "2", "-shortest",
		output,
	)
	return args
}
