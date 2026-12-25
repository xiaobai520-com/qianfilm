package render

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"qianfilm/internal/provider"
)

func timelineASS(cues []map[string]any, width, height int, duration float64) string {
	var events strings.Builder
	scale := float64(width) / 1080
	for _, cue := range cues {
		start := max(0, numOr(cue["start"], 0))
		end := min(duration, numOr(cue["end"], 0))
		text := strings.TrimSpace(strOf(cue["text"]))
		if cue["hidden"] == true || end-start < 0.01 || text == "" {
			continue
		}
		style, _ := cue["style"].(map[string]any)
		font := SubtitleFontName()
		switch strOf(style["font"]) {
		case "宋体":
			if runtime.GOOS == "windows" {
				font = "SimSun"
			}
		case "Arial":
			font = "Arial"
		}
		size := min(200, max(8, numOr(style["size"], 48)))
		stroke := min(size/2, min(12, max(0, numOr(style["strokeWidth"], 0))))
		opacity := min(100, max(0, numOr(style["strokeOpacity"], 100)))
		outline := strOf(style["stroke"])
		if !subtitleColorRe.MatchString(outline) {
			outline = "#000000"
		}
		spacing := min(50, max(-10, numOr(style["spacing"], 0)))
		lineHeight := min(3, max(0.1, numOr(style["lineHeight"], 1.2)))
		y := float64(height) * min(100, max(0, numOr(style["position"], 90))) / 100
		boxWidth := min(100, max(5, numOr(style["width"], 90)))
		margin := int(math.Round(float64(width) * (100 - boxWidth) / 200))
		alignment := 5
		if style["align"] == "left" {
			alignment = 4
		} else if style["align"] == "right" {
			alignment = 6
		}
		bold, italic := 0, 0
		if style["bold"] == true {
			bold = 1
		}
		if style["italic"] == true {
			italic = 1
		}
		text = strings.NewReplacer("\\", "＼", "{", "｛", "}", "｝", "\r", "", "\n", "\\N").Replace(text)
		// Middle alignment centers each cue on the configured vertical position.
		tags := fmt.Sprintf(`{\fn%s\fs%.2f\1c%s\3c%s\3a&H%02X&\bord%.2f\b%d\i%d\fsp%.2f\fscy%.1f\an%d}`,
			font, size*scale/lineHeight*1.2, "&H"+assColor(strOf(style["color"]), 0)[4:]+"&",
			"&H"+assColor(outline, 0)[4:]+"&", int(math.Round(255*(1-opacity/100))), stroke*scale,
			bold, italic, spacing*scale, lineHeight*100/1.2, alignment)
		fmt.Fprintf(&events, "Dialogue: 0,%s,%s,Default,,%d,%d,0,,{\\pos(%d,%.2f)}%s%s\n",
			assStamp(start), assStamp(end), margin, margin, [...]int{margin, width / 2, width - margin}[alignment-4], y, tags, text)
	}
	if events.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("[Script Info]\nScriptType: v4.00+\nPlayResX: %d\nPlayResY: %d\nWrapStyle: 0\nScaledBorderAndShadow: yes\n", width, height) +
		"[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n" +
		"Style: Default,Arial,32,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,5,0,0,0,1\n" +
		"[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" + events.String()
}

func burnTimelineSubtitles(ctx context.Context, ffmpeg, dir, input, output, captions string) error {
	path := filepath.Join(dir, "timeline.ass")
	if err := os.WriteFile(path, []byte(captions), 0o644); err != nil {
		return err
	}
	escape := strings.NewReplacer("\\", "/", ":", "\\:", "'", "\\'")
	filter := "ass=filename='" + escape.Replace(path) + "'"
	if fonts := SubtitleFontsDir(); fonts != "" {
		filter += ":fontsdir='" + escape.Replace(fonts) + "'"
	}
	_, err := provider.RunProcess(ctx, ffmpeg, []string{"-y", "-nostdin", "-filter_threads", "2", "-i", input,
		"-vf", filter, "-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-threads", "2", "-c:a", "copy", "-movflags", "+faststart", output})
	return err
}
