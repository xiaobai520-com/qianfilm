package render

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

func trimZero(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

type probeInfo struct {
	HasVideo bool
	HasAudio bool
	Duration float64
	Width    int
	Height   int
}

// probeMedia 对齐 worker.mjs 的 ffprobe JSON 探测。
func probeMedia(ctx context.Context, ffprobe, path string) (probeInfo, error) {
	out, err := provider.RunProcess(ctx, ffprobe, []string{
		"-v", "error", "-show_streams", "-show_format", "-of", "json", path,
	})
	if err != nil {
		return probeInfo{}, err
	}
	var pr struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			SideData  []struct {
				Rotation int `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal([]byte(out), &pr); err != nil {
		return probeInfo{}, apperr.New("无法读取媒体信息")
	}
	info := probeInfo{}
	for _, s := range pr.Streams {
		if s.CodecType == "video" && !info.HasVideo {
			info.HasVideo = true
			info.Width, info.Height = s.Width, s.Height
			for _, side := range s.SideData {
				if side.Rotation%180 != 0 {
					info.Width, info.Height = info.Height, info.Width
					break
				}
			}
		}
		if s.CodecType == "audio" {
			info.HasAudio = true
		}
	}
	info.Duration, _ = strconv.ParseFloat(strings.TrimSpace(pr.Format.Duration), 64)
	return info, nil
}

// RenderEpisode 对齐原 worker.mjs renderEpisode：把本集所有镜头视频按
// 时长/转场/配音/音乐/字幕合成成片，返回 {video,subtitle,duration,createdAt,
// subtitleMode,resolution,width,height}。
func RenderEpisode(ctx context.Context, project, episode map[string]any, mediaDir, ffmpeg, ffprobe string) (map[string]any, error) {
	return renderEpisode(ctx, project, episode, mediaDir, ffmpeg, ffprobe, "", false)
}

// RenderSegment writes only a temporary MP4; segment exports do not replace the episode cut.
func RenderSegment(ctx context.Context, project, episode map[string]any, mediaDir, ffmpeg, ffprobe, output string, enhance bool) error {
	_, err := renderEpisode(ctx, project, episode, mediaDir, ffmpeg, ffprobe, output, enhance)
	return err
}

func renderEpisode(ctx context.Context, project, episode map[string]any, mediaDir, ffmpeg, ffprobe, output string, enhance bool) (map[string]any, error) {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	settings, err := DeliverySettings(episode["delivery"])
	if err != nil {
		return nil, err
	}
	resolution := numOr(settings["resolution"], 720)
	scale := resolution / 720
	subtitleMode := strOf(settings["subtitleMode"])
	if subtitleMode == "" {
		// DeliverySettings 已经填过默认值，这里只是兜底，保持一致。
		subtitleMode = "burn"
	}

	if err := AssertDubbingReady(project, episode); err != nil {
		return nil, err
	}

	bitrate := map[float64]float64{720: 3, 1080: 6, 1440: 12, 2160: 20}[resolution]
	encodingPreset := "veryfast"
	if resolution > 1080 {
		encodingPreset = "ultrafast"
	}

	shots, _ := episode["shots"].([]any)
	shotMaps := make([]map[string]any, 0, len(shots))
	for _, s := range shots {
		if sm, ok := s.(map[string]any); ok {
			shotMaps = append(shotMaps, sm)
		}
	}
	if len(shotMaps) == 0 {
		return nil, apperr.New("请先准备镜头视频")
	}

	timeout := 1200
	if v := os.Getenv("RENDER_TIMEOUT_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 30 || n > 3600 {
			return nil, apperr.New("RENDER_TIMEOUT_SECONDS 必须在 30–3600 之间")
		}
		timeout = n
	}
	rctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	dir := filepath.Join(mediaDir, "render-"+provider.NewID())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, apperr.New("合成临时目录创建失败")
	}
	defer os.RemoveAll(dir)

	ratio, _ := project["ratio"].(string)
	width, height := 1280*scale, 720*scale
	if ratio == "9:16" {
		width, height = 720*scale, 1280*scale
	} else if ratio == "1:1" {
		width, height = resolution, resolution
	}
	iw, ih := int(math.Round(width)), int(math.Round(height))

	outputID := provider.NewID()
	outputVideo := filepath.Join(mediaDir, outputID+".mp4")
	if output != "" {
		outputVideo = output
	}
	completed := false
	defer func() {
		if !completed {
			os.Remove(outputVideo)
			os.Remove(filepath.Join(mediaDir, outputID+".srt"))
		}
	}()

	// ---- 阶段一：逐镜头重编码到统一分辨率/帧率，并叠加台词配音 ----
	for i, shot := range shotMaps {
		videoURL, _ := shot["video"].(string)
		if videoURL == "" {
			desc, _ := shot["description"].(string)
			label := desc
			if len([]rune(label)) > 20 {
				label = string([]rune(label)[:20])
			}
			return nil, apperr.New(fmt.Sprintf("镜头「%s」还没有视频，请先生成或上传后再合成", label))
		}
		source, err := provider.MediaFile(videoURL, mediaDir)
		if err != nil {
			return nil, err
		}
		probe, err := probeMedia(rctx, ffprobe, source)
		if err != nil {
			return nil, err
		}
		if !probe.HasVideo {
			return nil, apperr.New("素材没有视频轨道")
		}
		hasAudio := probe.HasAudio
		sourceStart := numOr(shot["sourceStart"], 0)
		available := probe.Duration - sourceStart
		duration := numOr(shot["duration"], 0)
		if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) ||
			math.IsNaN(available) || math.IsInf(available, 0) {
			return nil, apperr.New("无法读取视频时长")
		}
		dubbing, _ := shot["dubbing"].(map[string]any)
		holdLastFrame := dubbing != nil && dubbing["holdLastFrame"] == true
		if available <= 0 || (available+1.0/24 < duration && !holdLastFrame) {
			return nil, apperr.New("视频素材长度不足，请缩短镜头时长或更换素材")
		}
		args := buildShotArgs(project, episode, shot, source, hasAudio, sourceStart, duration, available, iw, ih, bitrate, encodingPreset, mediaDir, filepath.Join(dir, fmt.Sprintf("%d.mp4", i)), enhance)
		if _, err := provider.RunProcess(rctx, ffmpeg, args); err != nil {
			return nil, err
		}
	}

	// ---- 阶段二：按时间轴拼接（有转场则两两 xfade） ----
	frames := CompositionTimeline(shotMaps)
	if err := joinShots(rctx, ffmpeg, frames, dir, bitrate, encodingPreset); err != nil {
		return nil, err
	}

	total := 0.0
	if len(frames) > 0 {
		total = frames[len(frames)-1].End
	}

	// ---- 阶段三：叠加 voice/music 轨 + 字幕 ----
	if err := finalize(ctx, rctx, ffmpeg, ffprobe, frames, settings, dir, mediaDir, outputVideo, total, iw, ih, bitrate, encodingPreset); err != nil {
		return nil, err
	}
	if output != "" {
		completed = true
		return nil, nil
	}

	srt := SubtitleSrt(shotMaps)
	srtPath := filepath.Join(mediaDir, outputID+".srt")
	if err := os.WriteFile(srtPath, []byte(srt), 0o644); err != nil {
		return nil, apperr.New("写入字幕文件失败")
	}
	// 成片与字幕发布到 OSS：交付件体积大，本地只作为回源副本。
	if outputVideo != "" {
		storage.Upload(ctx, outputVideo, "/media/"+outputID+".mp4", "video/mp4")
	}
	storage.Upload(ctx, srtPath, "/media/"+outputID+".srt", "text/plain; charset=utf-8")
	completed = true
	return map[string]any{
		"video":        "/media/" + outputID + ".mp4",
		"subtitle":     "/media/" + outputID + ".srt",
		"duration":     total,
		"createdAt":    time.Now().UTC().Format(time.RFC3339),
		"subtitleMode": subtitleMode,
		"resolution":   resolution,
		"width":        iw,
		"height":       ih,
	}, nil
}

// buildShotArgs 构建单镜头重编码 ffmpeg 参数（含台词配音混音）。
func buildShotArgs(project, episode, shot map[string]any, source string, hasAudio bool, sourceStart, duration, available float64, width, height int, bitrate float64, preset, mediaDir, output string, enhance bool) []string {
	args := []string{"-y", "-nostdin", "-filter_threads", "2", "-ss", trimZero(sourceStart), "-i", source}
	baseAudioIdx := 0
	if !hasAudio {
		args = append(args, "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo")
		baseAudioIdx = 1
	}

	clips, _, _ := DubTiming(project, episode, shot)
	audioOut := "0:a:0"
	if !hasAudio {
		audioOut = "1:a:0"
	}
	var mix []string
	if len(clips) > 0 {
		dub, _ := shot["dubbing"].(map[string]any)
		originalVolume := 0.0
		if dub != nil {
			originalVolume = numOr(dub["originalVolume"], 0)
		}
		baseFilter := fmt.Sprintf("[%d:a]volume=%s", baseAudioIdx, trimZero(originalVolume))
		labels := []string{"[base]"}
		// 输入下标必须按「真正 append 成功的 -i 个数」递增。
		// 早期写成 baseAudioIdx+1+j（j 是 cli​ps 下标），一旦某句配音回源失败被 continue，
		// 后面所有句子的下标都会整体偏移，ffmpeg 会指到不存在的输入或错拿上一条音频。
		added := 0
		var duck []DuckRange
		for _, c := range clips {
			versionURL, _ := c.Version["url"].(string)
			if versionURL == "" {
				continue
			}
			dubPath, err := provider.MediaFile(versionURL, mediaDir)
			if err != nil {
				continue
			}
			args = append(args, "-i", dubPath)
			inputIdx := baseAudioIdx + 1 + added
			label := fmt.Sprintf("dub%d", added)
			added++
			rate := numOr(c.Line["playbackRate"], 1)
			if rate == 0 {
				rate = 1
			}
			vol := numOr(c.Line["volume"], 1)
			delay := int(math.Round(c.Start * 1000))
			mix = append(mix, fmt.Sprintf("[%d:a]atempo=%s,aresample=48000,volume=%s,adelay=%d:all=1[%s]", inputIdx, trimZero(rate), trimZero(vol), delay, label))
			labels = append(labels, "["+label+"]")
			// 混合镜：配音时间窗内原声让位，否则模型念的同一句会和配音叠成双声。
			// 全绑定镜 originalVolume 已是 0，不需要 duck。
			if originalVolume > 0 {
				duck = append(duck, DuckRange{Start: c.Start, End: c.End + 0.15})
			}
		}
		if expr := duckExpr(duck); expr != "" {
			baseFilter += ",volume=volume='" + expr + "':eval=frame"
		}
		mix = append([]string{baseFilter + ",apad[base]"}, mix...)
		mix = append(mix, fmt.Sprintf("%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0,alimiter=limit=0.95:level=false[dubmix]", strings.Join(labels, ""), len(labels)))
		audioOut = "[dubmix]"
	}

	scaleFilter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,tpad=stop_mode=clone:stop_duration=%s",
		width, height, width, height, trimZero(math.Max(0.05, duration-available+0.05)))
	if enhance {
		scaleFilter = strings.Replace(scaleFilter, "force_original_aspect_ratio=decrease,", "force_original_aspect_ratio=decrease:flags=lanczos,unsharp=5:5:0.55:5:5:0.0,", 1)
	}
	args = append(args, "-map", "0:v:0", "-map", audioOut, "-t", trimZero(duration), "-vf", scaleFilter)
	if len(clips) == 0 {
		args = append(args, "-af", "apad")
	}
	args = append(args,
		"-r", "24", "-c:v", "libx264", "-preset", preset, "-crf", "22",
		"-maxrate", fmt.Sprintf("%gM", bitrate), "-bufsize", fmt.Sprintf("%gM", bitrate*2),
		"-pix_fmt", "yuv420p", "-c:a", "aac", "-ar", "48000", "-ac", "2", "-threads", "2",
	)
	if len(clips) > 0 {
		args = append(args, "-filter_complex_threads", "2", "-filter_complex", strings.Join(mix, ";"))
	}
	args = append(args, output)
	return args
}

// joinShots 阶段二：list.txt concat 或两两 xfade。
func joinShots(ctx context.Context, ffmpeg string, frames []Frame, dir string, bitrate float64, preset string) error {
	var sb strings.Builder
	for i := range frames {
		fmt.Fprintf(&sb, "file '%d.mp4'\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "list.txt"), []byte(sb.String()), 0o600); err != nil {
		return apperr.New("写入合成清单失败")
	}
	hasOverlap := false
	for _, f := range frames {
		if f.Overlap > 0 {
			hasOverlap = true
			break
		}
	}
	joined := filepath.Join(dir, "joined.mp4")
	if hasOverlap {
		previous := filepath.Join(dir, "0.mp4")
		for i := 1; i < len(frames); i++ {
			f := frames[i]
			output := filepath.Join(dir, fmt.Sprintf("joined-%d.mp4", i))
			if i == len(frames)-1 {
				output = joined
			}
			var filter string
			if f.Overlap > 0 {
				filter = fmt.Sprintf("[0:v]settb=AVTB,setpts=PTS-STARTPTS[a];[1:v]settb=AVTB,setpts=PTS-STARTPTS[b];[a][b]xfade=transition=%s:duration=%s:offset=%s[v];[0:a][1:a]acrossfade=d=%s:c1=tri:c2=tri[audio]",
					f.Transition, trimZero(f.Overlap), trimZero(f.Start), trimZero(f.Overlap))
			} else {
				filter = "[0:v][0:a][1:v][1:a]concat=n=2:v=1:a=1[v][audio]"
			}
			args := []string{"-y", "-nostdin", "-filter_complex_threads", "2",
				"-i", previous, "-i", filepath.Join(dir, fmt.Sprintf("%d.mp4", i)),
				"-filter_complex", filter, "-map", "[v]", "-map", "[audio]",
				"-t", trimZero(f.End), "-r", "24", "-c:v", "libx264", "-preset", preset, "-crf", "22",
				"-pix_fmt", "yuv420p", "-threads", "2",
				"-maxrate", fmt.Sprintf("%gM", bitrate), "-bufsize", fmt.Sprintf("%gM", bitrate*2),
				"-c:a", "aac", "-ar", "48000", "-ac", "2", output,
			}
			if _, err := provider.RunProcess(ctx, ffmpeg, args); err != nil {
				return err
			}
			if i > 1 {
				os.Remove(previous)
			}
			previous = output
		}
		return nil
	}
	// 无转场：concat demuxer 直接拼接。
	args := []string{"-y", "-nostdin", "-f", "concat", "-safe", "1", "-i", filepath.Join(dir, "list.txt"), "-c", "copy", "-movflags", "+faststart", joined}
	_, err := provider.RunProcess(ctx, ffmpeg, args)
	return err
}

// finalize 阶段三：原声 + voice/music 轨 amix，字幕 burn 或 copy。
func finalize(ctx context.Context, rctx context.Context, ffmpeg, ffprobe string, frames []Frame, settings map[string]any, dir, mediaDir, outputVideo string, total float64, width, height int, bitrate float64, preset string) error {
	args := []string{"-y", "-nostdin", "-filter_threads", "2", "-filter_complex_threads", "2", "-i", filepath.Join(dir, "joined.mp4")}
	originalVolume := numOr(settings["originalVolume"], 1)
	filters := []string{fmt.Sprintf("[0:a]volume=%s[original]", trimZero(originalVolume))}
	labels := []string{"[original]"}
	for _, kind := range []string{"voice", "music"} {
		t, _ := settings[kind].(map[string]any)
		if t == nil {
			continue
		}
		start := numOr(t["start"], 0)
		if start >= total {
			return apperr.New("音轨起点超出成片时长，请调整声音设置")
		}
		url, _ := t["url"].(string)
		original, err := provider.MediaFile(url, mediaDir)
		if err != nil {
			return err
		}
		probe, err := probeMedia(rctx, ffprobe, original)
		if err != nil {
			return err
		}
		available := probe.Duration - numOr(t["sourceStart"], 0)
		if math.IsNaN(available) || available < 0.01 {
			return apperr.New("音频素材起点超出文件长度")
		}
		length := numOr(t["duration"], 0)
		if length <= 0 || length > available {
			length = available
		}
		prepared := filepath.Join(dir, kind+".wav")
		if _, err := provider.RunProcess(rctx, ffmpeg, []string{
			"-y", "-nostdin", "-ss", trimZero(numOr(t["sourceStart"], 0)), "-i", original,
			"-t", trimZero(length), "-vn", "-ar", "48000", "-ac", "2", "-c:a", "pcm_s16le", prepared,
		}); err != nil {
			return err
		}
		if t["loop"] == true {
			args = append(args, "-stream_loop", "-1")
		}
		args = append(args, "-i", prepared)
		loop := t["loop"] == true
		played := math.Min(total-start, length)
		if loop {
			played = total - start
		}
		fadeIn := math.Min(numOr(t["fadeIn"], 0), played/2)
		fadeOut := math.Min(numOr(t["fadeOut"], 0), played/2)
		index := len(labels)
		f := fmt.Sprintf("[%d:a]atrim=duration=%s,asetpts=PTS-STARTPTS,aresample=48000,volume=%s", index, trimZero(played), trimZero(numOr(t["volume"], 1)))
		if fadeIn > 0 {
			f += fmt.Sprintf(",afade=t=in:d=%s", trimZero(fadeIn))
		}
		if fadeOut > 0 {
			f += fmt.Sprintf(",afade=t=out:st=%s:d=%s", trimZero(played-fadeOut), trimZero(fadeOut))
		}
		f += fmt.Sprintf(",adelay=%d:all=1[%s]", int(math.Round(start*1000)), kind)
		filters = append(filters, f)
		labels = append(labels, "["+kind+"]")
	}
	filters = append(filters, fmt.Sprintf("%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0,alimiter=limit=0.95:level=false[outa]", strings.Join(labels, ""), len(labels)))
	args = append(args, "-filter_complex", strings.Join(filters, ";"), "-map", "0:v:0", "-map", "[outa]", "-t", trimZero(total))
	if strOf(settings["subtitleMode"]) == "burn" {
		assPath := filepath.Join(dir, "captions.ass")
		if err := os.WriteFile(assPath, []byte(AssForShots(frameShots(frames), width, height, settings)), 0o644); err != nil {
			return apperr.New("写入字幕样式失败")
		}
		escaped := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(assPath, "\\", "/"), ":", "\\:"), "'", "\\'")
		assFilter := "ass=filename='" + escaped + "'"
		// 字体目录可选：把带中文字形的 TTF/OTF 丢进这个目录，libass 就能按族名找到它，
		// 包里自带 fonts/qianfilm-sans.ttf，SubtitleFontsDir 会自动发现它，
		// 不必依赖服务器装没装中文字体（极简系统上字幕会整片变「▯」）。
		if fontsDir := SubtitleFontsDir(); fontsDir != "" {
			fdir := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(fontsDir, "\\", "/"), ":", "\\:"), "'", "\\'")
			assFilter += ":fontsdir='" + fdir + "'"
		}
		args = append(args, "-vf", assFilter,
			"-c:v", "libx264", "-preset", preset, "-crf", "22",
			"-maxrate", fmt.Sprintf("%gM", bitrate), "-bufsize", fmt.Sprintf("%gM", bitrate*2), "-threads", "2")
	} else {
		args = append(args, "-c:v", "copy")
	}
	args = append(args, "-c:a", "aac", "-ar", "48000", "-ac", "2", "-movflags", "+faststart", outputVideo)
	_, err := provider.RunProcess(rctx, ffmpeg, args)
	return err
}

func frameShots(frames []Frame) []map[string]any {
	out := make([]map[string]any, 0, len(frames))
	for _, f := range frames {
		out = append(out, f.Shot)
	}
	return out
}
