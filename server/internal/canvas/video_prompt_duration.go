package canvas

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	durationToken       = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?|[零〇一二两三四五六七八九十百千半]+)[\s-]*(分钟|秒钟?|minutes?\b|mins?\b|seconds?\b|secs?\b|[ms]\b)`)
	durationTotalBefore = regexp.MustCompile(`(?i)(?:总时长|时长|全片|整段|总共|共计|(?:视频|短片|成片|片长)(?:总长|长度|长)?|(?:video\s+)?duration|total(?:\s+length)?)\s*[:：=]?\s*(?:为|是|设为|约(?:为)?|大约|about|approximately)?\s*$`)
	durationVideoAfter  = regexp.MustCompile(`(?i)^\s*(?:左右\s*)?(?:的\s*)?(?:视频|短片|成片|(?:long\s+)?(?:video|clip)\b)`)
	durationLocalBefore = regexp.MustCompile(`(?i)(?:第|前|后|最后|开头|开场|结尾|停留|持续|保持|等待|倒计时|延迟|静止|定格|每隔|at|after|before|hold for)\s*$`)
	durationLocalAfter  = regexp.MustCompile(`(?i)^\s*(?:后|之后|前|以内(?:出现|开始)|处|时[，,]|开始|结束|切换|切到|出现|after\b|later\b)`)
	durationRangeBefore = regexp.MustCompile(`(?i)[0-9零〇一二两三四五六七八九十百千]\s*(?:秒钟?|分钟|s|sec(?:onds?)?)?\s*[-–—~～到至]\s*$`)
	durationRangeAfter  = regexp.MustCompile(`^\s*[-–—~～到至]\s*[0-9零〇一二两三四五六七八九十百千]`)
	durationTokenBefore = regexp.MustCompile(`[\d.\p{Latin}_]$`)
)

// VideoPromptDuration resolves the total length, not timestamps or action durations.
func VideoPromptDuration(prompt string) float64 {
	text := strings.Map(func(r rune) rune {
		if (r >= '０' && r <= '９') || r == '．' {
			return r - 0xfee0
		}
		return r
	}, prompt)
	var explicit, plain float64
	count := 0
	for _, match := range durationToken.FindAllStringSubmatchIndex(text, -1) {
		before, after := text[max(0, match[0]-240):match[0]], text[match[1]:min(len(text), match[1]+240)]
		if durationTokenBefore.MatchString(before) || durationRangeBefore.MatchString(before) || durationRangeAfter.MatchString(after) {
			continue
		}
		seconds := durationAmount(text[match[2]:match[3]])
		unit := strings.ToLower(text[match[4]:match[5]])
		if strings.HasPrefix(unit, "m") || unit == "分钟" {
			seconds *= 60
		}
		if seconds <= 0 || seconds > 86400 {
			continue
		}
		if durationTotalBefore.MatchString(before) || durationVideoAfter.MatchString(after) {
			explicit = seconds
		} else if !durationLocalBefore.MatchString(before) && !durationLocalAfter.MatchString(after) {
			plain = seconds
			count++
		}
	}
	if explicit > 0 {
		return explicit
	}
	if count == 1 {
		return plain
	}
	return 0
}

func durationAmount(text string) float64 {
	if value, err := strconv.ParseFloat(text, 64); err == nil {
		return value
	}
	if text == "半" {
		return .5
	}
	digit, total := 0.0, 0.0
	const numerals = "零一二三四五六七八九"
	for _, r := range strings.NewReplacer("两", "二", "〇", "零").Replace(text) {
		if value := strings.IndexRune(numerals, r); value >= 0 {
			digit = digit*10 + float64(utf8.RuneCountInString(numerals[:value]))
			continue
		}
		unit := map[rune]float64{'十': 10, '百': 100, '千': 1000}[r]
		if unit == 0 {
			return 0
		}
		if digit == 0 {
			digit = 1
		}
		total += digit * unit
		digit = 0
	}
	return total + digit
}
