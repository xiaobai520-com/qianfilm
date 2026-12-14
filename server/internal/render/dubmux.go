package render

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
	"qianfilm/internal/provider"
)

// DubTrack 一条待混入的配音。
type DubTrack struct {
	Path   string  // 本地音频文件路径
	Start  float64 // 在视频里的起点（秒）
	Volume float64 // 0–2
	Rate   float64 // 播放倍速（0.5–2，1 为原速）
}

// DuckRange 一段「原声要让位给配音」的时间窗（秒）。
type DuckRange struct {
	Start float64
	End   float64
}

// MuxDubbing 把配音混进一条视频，产出「预览就带配音」的副本。
//
// 为什么要有副本：导出成片（buildShotArgs）会拿原始视频 + dubbing 数据重新混音；
// 如果这里直接改写原始视频，导出时就会把同一段配音叠两遍。所以预览副本单独落一个
// 文件，只给播放器用，两条链路互不影响。
//
// duck：混合镜专用。视频模型为了口型必须真的把所有人的台词都念出来，
// 但绑定角色的句子不能用它的嗓子。做法是在配音自己的时间窗里把原声压到 0，
// 窗外原声原样保留 —— 没绑音色的角色照旧由模型发声。
func MuxDubbing(ctx context.Context, ffmpeg, ffprobe, src, dst string, tracks []DubTrack, originalVolume, duration float64, duck []DuckRange) error {
	if ffmpeg == "" {
		return apperr.New("未配置 ffmpeg，无法混入配音")
	}
	info, err := probeMedia(ctx, ffprobe, src)
	if err != nil {
		return err
	}
	if duration <= 0 {
		duration = info.Duration
	}

	args := []string{"-y", "-nostdin", "-i", src}
	baseAudio := 0
	if !info.HasAudio {
		// 原片没有音轨：垫一条静音当底，否则 amix 没有 base。
		args = append(args, "-f", "lavfi", "-t", trimZero(math.Max(0.1, duration)),
			"-i", "anullsrc=r=48000:cl=stereo")
		baseAudio = 1
	}

	var filters []string
	labels := []string{"[base]"}
	base := fmt.Sprintf("[%d:a]volume=%s", baseAudio, trimZero(clampVol(originalVolume)))
	// 配音时间窗内把原声压到 0：模型念的同一句台词会在这里被配音取代。
	// 用 volume 的 eval=frame + if(between(...)) 逐帧判断，不用 enable ——
	// enable 只能整体开关，切点会有爆音。
	if expr := duckExpr(duck); expr != "" {
		base += ",volume=volume='" + expr + "':eval=frame"
	}
	filters = append(filters, base+",apad[base]")
	added := 0
	for _, t := range tracks {
		if t.Path == "" {
			continue
		}
		if _, err := os.Stat(t.Path); err != nil {
			continue
		}
		args = append(args, "-i", t.Path)
		idx := baseAudio + 1 + added
		label := "dub" + strconv.Itoa(added)
		added++
		rate := t.Rate
		if rate < 0.5 || rate > 2 {
			rate = 1
		}
		delay := int(math.Round(math.Max(0, t.Start) * 1000))
		filters = append(filters, fmt.Sprintf(
			"[%d:a]atempo=%s,aresample=48000,volume=%s,adelay=%d:all=1[%s]",
			idx, trimZero(rate), trimZero(clampVol(t.Volume)), delay, label))
		labels = append(labels, "["+label+"]")
	}
	filters = append(filters, fmt.Sprintf(
		"%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0,alimiter=limit=0.95:level=false[out]",
		strings.Join(labels, ""), len(labels)))

	args = append(args,
		"-map", "0:v:0", "-map", "[out]",
		"-t", trimZero(duration),
		"-c:v", "copy", "-c:a", "aac", "-ar", "48000", "-ac", "2",
		"-filter_complex", strings.Join(filters, ";"),
		"-movflags", "+faststart",
		dst,
	)
	if _, err := provider.RunProcess(ctx, ffmpeg, args); err != nil {
		return err
	}
	return nil
}

func clampVol(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 2 {
		return 2
	}
	return v
}

// duckExpr 把若干时间窗拼成 volume 的逐帧音量表达式。
//
// 窗内返回 0（原声完全让位），窗外返回 1。返回空串表示不需要 duck。
// 表达式写在单引号里，ffmpeg 的 filtergraph 解析器会把引号内的逗号当普通字符。
func duckExpr(ranges []DuckRange) string {
	var parts []string
	for _, r := range ranges {
		if r.End <= r.Start {
			continue
		}
		parts = append(parts, fmt.Sprintf("between(t,%s,%s)", trimZero(r.Start), trimZero(r.End)))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("if(%s,0,1)", strings.Join(parts, "+"))
}
