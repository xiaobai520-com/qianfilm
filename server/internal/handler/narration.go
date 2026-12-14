package handler

import (
	"strconv"
	"strings"

	"qianfilm/internal/apperr"
)

// 旁白配置（shot.narration）。
//
// 【语义：这是「音色参考」，不是「旁白稿子」】
// 用户口径（2026-11-24，原话）：「我是让你生成音色给模型，让模型参考这个音色，
// 不是自己配置旁白说什么」。所以这里的音频只负责**音色**：视频模型听完这段样音，
// 用同一个嗓子去演绎分镜里已有的对白 / 画外解说。台词内容由分镜本身决定，
// 不改由这个面板写。
//
// 一条记录长这样：
//
//	{"enabled":true,"voiceId":"female-yujie","speed":1,
//	 "text":"<合成样音时用的固定台词>","url":"/media/xxxx.mp3",
//	 "name":"旁白音色 · minimax-speech","model":"minimax-speech","updatedAt":"..."}
//
// text 现在只是「合成这段样音时念了什么」的记录（见 narrationSampleText），
// 不再由用户填写，也不再要求必填；保留字段是为了老数据与排障。
//
// 生命周期的两半：
//  1. 前端「音色参考」写音色（PATCH 本文件），生成样音是另一件事；
//  2. speech 任务（input.narration=true）合成完把 url 写回来（worker/finish.go）；
//  3. 生成视频时 provider/videogen.go 读 url，作为 reference_audio 发给视频模型。
//
// 所以这里**不能要求 url 必填**：用户先选音色、再点生成，中间必须能保存。
// 缺 url 只表示「还没合成」，视频请求侧会跳过它。
func normalizeNarration(in map[string]any) (map[string]any, error) {
	out := map[string]any{
		"enabled": boolOf(in["enabled"]),
		"voiceId": strings.TrimSpace(strOf(in["voiceId"])),
		"speed":   clampNarrationSpeed(floatOf(in["speed"])),
		"text":    strings.TrimSpace(strOf(in["text"])),
		"url":     strings.TrimSpace(strOf(in["url"])),
		"name":    strings.TrimSpace(strOf(in["name"])),
		"model":   strings.TrimSpace(strOf(in["model"])),
	}
	if out["speed"] == 1.0 {
		// 1 是最常见的值，不写出来让 JSON 干净一点。
		delete(out, "speed")
	}
	if out["name"] == "" {
		delete(out, "name")
	}
	if out["model"] == "" {
		delete(out, "model")
	}
	if len([]rune(strOf(out["text"]))) > 1000 {
		return nil, apperr.New("旁白文字不能超过 1000 个字符")
	}
	if len([]rune(strOf(out["voiceId"]))) > 80 {
		return nil, apperr.New("音色标识过长")
	}

	// url 只接受本项目自己的媒体地址：前端拿到的可能是被 mediaurl.go 改写过的
	// 远端绝对地址，先还原成 /media/xxx 再校验，别把 CDN 域名落库。
	//
	// 这里**不校验文件是否存在**：旁白音频通常是刚由 speech 任务写出来的，
	// 而媒体系可能只落在对象存储（本地没有同名文件）。存一个不存在的路径最多
	// 让这次视频请求被上游打回，比「用户明明生成了却保存不了」好排查得多。
	if u := strOf(out["url"]); u != "" {
		u = normalizeMediaRef(u)
		out["url"] = u
		if strings.HasPrefix(u, "/media/") && !mediaAudioRefRe.MatchString(u) {
			return nil, apperr.New("旁白音频只支持 MP3 / WAV")
		}
	}
	return out, nil
}

// boolOf / floatOf 是 handler 包里的宽松取值助手（json 解出来的 any 可能是
// bool / string / json.Number，一律按「有值且不为假」解释）。
func boolOf(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	case float64:
		return t != 0
	case nil:
		return false
	}
	return false
}

func floatOf(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return f
		}
	}
	return 0
}

// mediaAudioRefRe 旁白音频的地址形状。
//
// 比 mediaImageRe / mediaVideoRe 宽一档：语音产物用的是 provider.NewID()，
// 落盘名是 **32 位无连字符** 的十六进制（/media/710a867d....mp3），
// 而图片/视频走的是带连字符的 uuid。只写死 36 位会把所有合成出来的旁白
// 判成非法地址 —— 用户「生成完再点保存」必炸，且报错说的是「只支持 MP3/WAV」。
var mediaAudioRefRe = mustCompile(`^/media/[a-f0-9-]{32,36}\.(mp3|wav)$`)

func clampNarrationSpeed(v float64) float64 {
	if v <= 0 {
		return 1
	}
	if v < 0.5 {
		return 0.5
	}
	if v > 2 {
		return 2
	}
	return v
}

// NarrationSampleText 是合成「音色参考样音」时念的固定台词。
//
// 用户不该自己写旁白词，所以这段文字由我们定：只用它把音色、语速、语气录出来，
// 视频模型听到的是这个嗓子的质感，台词内容照分镜走。选句标准：音节覆盖广、
// 语速自然、情绪中性，不要出现「请用这个声音」之类的元指令 —— 那会被模型当成台词念出来。
const NarrationSampleText = "春天的风掠过窗台，我把那封信轻轻放回桌上，抬头看向门外。"

// narrationNeedsAudio 「旁白已启用但还没有音色样音」的提示判据。
// 返回 true 表示生成视频前该提醒用户先合成/上传样音（不拦，只提示）。
func narrationNeedsAudio(nar any) bool {
	m, _ := nar.(map[string]any)
	if m == nil {
		return false
	}
	if !boolOf(m["enabled"]) {
		return false
	}
	// 语义从「有词没音频」改成「启用了却没有音色样音」：现在没有词这回事了。
	return strings.TrimSpace(strOf(m["url"])) == ""
}
