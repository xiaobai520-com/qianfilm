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
	Start  float64
	End    float64 // 0 uses the source's end
	Speed  float64
	Volume float64
}

type MergeOptions struct {
	Clip       bool
	Start      float64
	End        float64 // 0 uses the source's end
	Transition string
	Overlap    float64
	Clips      []MergeClip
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
		return nil, apperr.New("合成节点还没有可拼接的视频")
	}
	if len(videos) > 40 {
		return nil, apperr.New("一次最多拼接 40 段视频，请拆成两个合成节点")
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
		start, speed, volume := 0.0, 1.0, 1.0
		end := duration
		if edit.Clip {
			start = edit.Start
			if edit.End > 0 {
				end = edit.End
			}
		} else if i < len(edit.Clips) {
			clip := edit.Clips[i]
			start = clip.Start
			if clip.End > 0 {
				end = clip.End
			}
			if clip.Speed != 0 {
				speed = clip.Speed
			}
			volume = clip.Volume
			if speed < 0.5 || speed > 2 {
				return nil, apperr.New("片段倍速需在 0.5–2 倍之间")
			}
			if volume < 0 || volume > 1 {
				return nil, apperr.New("片段音量需在 0–100% 之间")
			}
		}
		if math.IsNaN(start) || math.IsNaN(end) || start < 0 || end > duration+0.05 || end-start < 0.09999 {
			return nil, apperr.New("剪辑范围超出源视频时长，或保留部分不足 0.1 秒")
		}
		segment := min(end, duration) - start
		duration = segment / speed
		if duration < 0.09999 {
			return nil, apperr.New("剪辑后至少保留 0.1 秒")
		}
		if edit.Clip && info.Width >= 2 && info.Height >= 2 {
			scale := min(1.0, 1280.0/float64(max(info.Width, info.Height)))
			iw = max(2, int(math.Round(float64(info.Width)*scale/2))*2)
			ih = max(2, int(math.Round(float64(info.Height)*scale/2))*2)
		}
		total += duration
		if total > mergeMaxSeconds {
			return nil, apperr.New("拼接后总时长超过 10 分钟，请拆成两个合成节点")
		}
		out := filepath.Join(dir, fmt.Sprintf("%d.mp4", i))
		if _, err := provider.RunProcess(ctx, ffmpeg, mergeClipArgs(source, info.HasAudio, start, segment, speed, volume, iw, ih, out)); err != nil {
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
	if err := os.Rename(joined, outputVideo); err != nil {
		return nil, apperr.New("无法保存视频结果")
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

// mergeClipArgs 单段视频重编码参数。
//
// 与 buildShotArgs 的差别：没有镜头就没有 dubbing / 转场 / 时长裁剪，
// 整段原样保留（用户接进合成节点的就是他要的那一段）。
// tpad 也不需要：每段时长就是素材自己的长度。
func mergeClipArgs(source string, hasAudio bool, start, segment, speed, volume float64, width, height int, output string) []string {
	args := []string{"-y", "-nostdin", "-filter_threads", "2", "-ss", trimZero(start), "-t", trimZero(segment), "-i", source}
	audioOut := "0:a:0"
	if !hasAudio {
		// 缺音轨的片段补一段静音，保证 concat 后每段的音轨结构一致。
		args = append(args, "-f", "lavfi", "-t", trimZero(segment/speed), "-i", "anullsrc=r=48000:cl=stereo")
		audioOut = "1:a:0"
	}
	scale := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=24",
		width, height, width, height)
	if speed != 1 {
		scale += ",setpts=PTS/" + trimZero(speed)
	}
	audioFilter := "apad"
	if hasAudio {
		var filters []string
		if speed != 1 {
			filters = append(filters, "atempo="+trimZero(speed))
		}
		if volume != 1 {
			filters = append(filters, "volume="+trimZero(volume))
		}
		if len(filters) > 0 {
			audioFilter = strings.Join(filters, ",") + ",apad"
		}
	}
	args = append(args,
		"-map", "0:v:0", "-map", audioOut, "-t", trimZero(segment/speed), "-vf", scale,
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "22",
		"-pix_fmt", "yuv420p", "-threads", "2", "-movflags", "+faststart", "-af", audioFilter,
		"-c:a", "aac", "-ar", "48000", "-ac", "2", "-shortest",
		output,
	)
	return args
}
