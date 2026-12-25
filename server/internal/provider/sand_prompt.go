package provider

import (
	"regexp"
	"slices"
	"strings"
)

// Saved provider tasks reuse the prompt style originally sent with the task.
type sandAudioPromptStyle int

const (
	sandAudioNamedReferences sandAudioPromptStyle = iota
	sandAudioGenericSummary
	sandAudioDescriptiveNotes
)

// The sample list is shared by the request and its prompt preview. Asset sounds
// are followed by narration and unbound audio, in the same order as parts[].
func sandReferenceAudios(shot map[string]any, assets []arkRefAudio) []arkRefAudio {
	refs := slices.Clone(assets)
	if url, _, ok := shotNarration(shot); ok {
		refs = append(refs, arkRefAudio{Kind: "narration", Name: "旁白", URL: url})
	}
	for _, url := range referenceAudioURLs(shot) {
		refs = append(refs, arkRefAudio{Kind: "unbound", URL: url})
	}
	return refs
}

func appendSandVideoReferences(prompt string, count int) string {
	if count == 0 {
		return prompt
	}
	labels := make([]string, count)
	for i := range labels {
		labels[i] = "视频" + itoaStr(i+1)
	}
	return appendPromptLine(prompt, strings.Join(labels, "、")+"用于参考人物动作、节奏与镜头运动。")
}

// Older requests must reproduce their original prompt for checkpoint matching.
func appendSandLegacyAudioReferences(prompt string, start, count int) string {
	if count == 0 {
		return prompt
	}
	labels := make([]string, count)
	for i := range labels {
		labels[i] = "音频" + itoaStr(start+i)
	}
	return appendPromptLine(prompt, strings.Join(labels, "、")+"用于参考音色与声音内容。")
}

func sandCanvasAudioPrompt(prompt string, shot map[string]any, audios []arkRefAudio, style sandAudioPromptStyle) string {
	if len(audios) == 0 {
		return prompt
	}
	prefix := "@音频"
	if style == sandAudioDescriptiveNotes {
		prefix = "音频"
	}
	prompt = replaceCanvasAudioNames(prompt, shot, audios, prefix)
	notes := []string{"参考音频：按下方分镜中指定的用途使用每段音频。"}
	for i, item := range audios {
		if item.Kind == "canvas-character" && item.Name != "" {
			if style == sandAudioDescriptiveNotes {
				notes = append(notes, "音频"+itoaStr(i+1)+"是角色「"+item.Name+"」的音色样本。")
			} else {
				notes = append(notes, sandVoiceReferenceLine(item.Name, i+1))
			}
		}
	}
	notes = append(notes, "角色用各自指定的音色说出分镜中的台词。按分镜安排台词、停顿和口型，不互换音色，不复用样本台词，也不要播放或混入样本原声。")
	return strings.Join(notes, "\n") + "\n\n" + prompt
}

const sandStoryboardAudioHeader = "参考音频使用说明："

var sandLegacyAudioLine = regexp.MustCompile(`^音频[0-9]+(?:、音频[0-9]+)*用于参考音色与声音内容。$`)

func sandVoiceReferenceLine(name string, index int) string {
	return name + "声音参考：@音频" + itoaStr(index)
}

// Saved prompt edits can include a previously generated preview. Refresh only
// the generated audio notes; retain the creator's dialogue and direction.
func sandStoryboardAudioPrompt(prompt string, images []map[string]any, audios []arkRefAudio, style sandAudioPromptStyle) string {
	if block, body, ok := strings.Cut(prompt, "\n\n"); ok && strings.HasPrefix(block, sandStoryboardAudioHeader+"\n") {
		prompt = body
	}
	lines := strings.Split(prompt, "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool {
		line = strings.TrimSpace(line)
		return sandLegacyAudioLine.MatchString(line) || (strings.HasPrefix(line, "资产声音对应：") &&
			strings.HasSuffix(line, "。按对应资产使用声音，不要互换角色音色，也不要把环境声或道具音效当作台词。"))
	})
	prompt = strings.TrimSpace(strings.Join(lines, "\n"))
	if len(audios) == 0 {
		return prompt
	}

	var oldImageIndexes map[string]int
	if style == sandAudioDescriptiveNotes {
		oldImageIndexes = stagingRefIndexes(images)
	}
	notes := []string{sandStoryboardAudioHeader}
	voiceReference := false
	for i, ref := range audios {
		label := "音频" + itoaStr(i+1) + "："
		switch ref.Kind {
		case "character":
			if style == sandAudioDescriptiveNotes {
				role := "角色「" + ref.Name + "」"
				if index, ok := oldImageIndexes[ref.AssetID]; ok && ref.AssetID != "" {
					role += "（参考图" + itoaStr(index+1) + "）"
				}
				notes = append(notes, label+"只参考"+role+"说话的音色。")
			} else {
				notes = append(notes, sandVoiceReferenceLine(ref.Name, i+1))
			}
			voiceReference = true
		case "narration":
			notes = append(notes, label+"只参考旁白的音色，按分镜中的画外解说演绎。")
			voiceReference = true
		case "scene":
			notes = append(notes, label+"作为场景「"+ref.Name+"」的环境声参考。")
		case "prop":
			notes = append(notes, label+"作为道具「"+ref.Name+"」的音效参考。")
		default:
			notes = append(notes, label+"按下方分镜指定的用途参考。")
		}
	}
	if voiceReference {
		notes = append(notes, "按分镜中的说话人、台词及时间生成对白，不互换音色，不复用样本台词或原声。保留分镜所列环境声；未明确指定配乐时，无背景音乐。")
	}
	return strings.Join(notes, "\n") + "\n\n" + prompt
}
