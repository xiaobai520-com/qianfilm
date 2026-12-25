package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"qianfilm/internal/apperr"
	"qianfilm/internal/jobtrace"
	"qianfilm/internal/storage"
)

func prepareBeatAPIReferences(ctx context.Context, client *http.Client, key, mediaDir string, body map[string]any) error {
	uploaded := map[string]string{}
	for _, field := range []string{"images", "reference_images", "reference_videos", "reference_audios"} {
		refs, ok := body[field].([]string)
		if !ok {
			continue
		}
		links := make([]string, 0, len(refs))
		for index, ref := range refs {
			link := uploaded[ref]
			if link == "" {
				var err error
				link, err = beatAPIInputURL(ctx, client, key, mediaDir, ref)
				if err != nil {
					return fmt.Errorf("BeatAPI 参考素材 %s #%d：%w", field, index+1, err)
				}
				uploaded[ref] = link
			}
			links = append(links, link)
		}
		body[field] = links
	}
	return nil
}

func beatAPIInputURL(ctx context.Context, client *http.Client, key, mediaDir, ref string) (string, error) {
	mediaKey := storage.Canonical(ref)
	if _, err := MediaPath(mediaKey, mediaDir); err != nil {
		if publicHTTPSLink(ref) {
			return ref, nil
		}
		return "", apperr.New("请选择已上传的素材或公网 HTTPS 素材地址")
	}
	path, err := storage.LocalizeFile(ctx, mediaDir, mediaKey)
	if err != nil {
		return "", apperr.New("无法读取已上传的素材，请重新上传")
	}
	mime := storage.MimeByExt(filepath.Ext(path))
	limit := int64(50_000_000)
	switch mime {
	case "video/mp4", "video/quicktime":
		limit = 100_000_000
	case "image/png", "image/jpeg", "image/webp", "audio/mpeg", "audio/wav", "audio/aac", "audio/mp4":
	default:
		return "", apperr.New("BeatAPI 不支持此参考素材格式")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", apperr.New("无法读取参考素材")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return "", apperr.New("参考素材为空或超出 BeatAPI 上传限制")
	}
	uploadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(uploadCtx, http.MethodPost, BeatAPIMediaBase+"/files", file)
	if err != nil {
		return "", err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", mime)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := jobtrace.Do(client, req, nil, key)
	if err != nil {
		return "", apperr.WithStatus(502, "BeatAPI 参考素材上传失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", providerStatusError(resp)
	}
	raw, err := readAll(resp, 64<<10)
	if err != nil {
		return "", err
	}
	var payload struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || !publicHTTPSLink(payload.Data.URL) {
		return "", apperr.WithStatus(502, "BeatAPI 没有返回可用的参考素材链接")
	}
	return payload.Data.URL, nil
}

func publicHTTPSLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsGlobalUnicast() && !addr.IsPrivate()
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost")
}

func (c *Config) ImageModelQuality(model string) ImageQualityOptions {
	c = c.ForModelPlatform("image", model)
	if c.ImageProvider == BeatAPIProvider {
		spec := beatAPIImages[model]
		if len(spec.qualities) > 0 {
			return ImageQualityOptions{Parameter: "quality", Values: spec.qualities}
		}
		return ImageQualityOptions{Parameter: "size", Values: spec.tiers}
	}
	return ImageQualityFor(model)
}

func beatAPIImageBody(cfg *Config, prompt string, refs []string, ratio string, output imageOutput) (map[string]any, error) {
	spec := beatAPIImages[cfg.ImageModel]
	if len(refs) > spec.maxImages {
		return nil, apperr.New(fmt.Sprintf("该 BeatAPI 模型最多支持 %d 张参考图", spec.maxImages))
	}
	if output.requireReference && len(refs) == 0 {
		return nil, apperr.Conflict("请先添加参考图")
	}
	body := map[string]any{"model": cfg.ImageModel, "prompt": prompt}
	if len(refs) > 0 {
		body["images"] = refs
	}
	size := strings.TrimSpace(output.size)
	quality := output.quality
	if quality == "" {
		quality = strings.TrimSpace(cfg.ImageQuality)
	}
	if slices.Contains(spec.qualities, quality) {
		body["quality"] = quality
	}
	if size != "" && spec.exactSize && ImageOutputSize(size) != "" {
		if !validBeatAPIImageSize(size) {
			return nil, apperr.New("BeatAPI 的固定尺寸须按 16 像素对齐，并符合 GPT Image 的尺寸范围")
		}
		body["size"] = size
		return body, nil
	}
	if size != "" && ratio == "" && ImageOutputSize(size) != "" {
		for _, candidate := range []string{"1:1", "3:2", "2:3", "4:3", "3:4", "16:9", "9:16", "21:9"} {
			if ImageSizeMatchesRatio(size, candidate) {
				ratio = candidate
				break
			}
		}
		if ratio == "" {
			return nil, apperr.New("当前 BeatAPI 图片模型按画幅和分辨率档位生成，请选择支持的画幅")
		}
	}
	if size == "" {
		size = strings.TrimSpace(cfg.ImageSize)
	}
	tier := strings.ToUpper(size)
	if !slices.Contains(spec.tiers, tier) {
		tier = spec.tiers[0]
		// Other image adapters used pixel dimensions for the default/ratio. BeatAPI
		// uses tiers and aspect ratio for the Nano Banana and Seedream models.
		if width, height, ok := strings.Cut(size, "x"); ok {
			pixels := int64(atoiDefault(width, 0)) * int64(atoiDefault(height, 0))
			if pixels > 5_898_240 && slices.Contains(spec.tiers, "4K") {
				tier = "4K"
			} else if pixels > 2_097_152 && slices.Contains(spec.tiers, "2K") {
				tier = "2K"
			}
		}
	}
	if ratio != "" && ratio != "auto" {
		body["aspect_ratio"] = ratio
	}
	body["resolution"] = tier
	return body, nil
}

func validBeatAPIImageSize(value string) bool {
	w, h, _ := strings.Cut(value, "x")
	width, height := atoiDefault(w, 0), atoiDefault(h, 0)
	if width == 0 || height == 0 || width > 3840 || height > 3840 || width%16 != 0 || height%16 != 0 {
		return false
	}
	pixels := width * height
	return pixels >= 655_360 && pixels <= 8_294_400 && width <= 3*height && height <= 3*width
}

func beatAPIVideoBody(project, shot map[string]any, cfg *Config, mode, model, resolution string, duration int, audio bool, placement scenePlacementMode) (map[string]any, error) {
	spec, _ := cfg.beatAPISpec(model)
	if err := cfg.validateBeatAPIVideo(model, resolution); err != nil {
		return nil, err
	}
	if duration < spec.MinDuration || duration > spec.MaxDuration {
		return nil, apperr.Conflict(fmt.Sprintf("%s 视频时长须为 %d–%d 秒", model, spec.MinDuration, spec.MaxDuration))
	}
	body := map[string]any{"model": model, "resolution": resolution}
	if !spec.FixedDuration {
		body["duration"] = duration
	}
	switch spec.AudioField {
	case "generate_audio", "sound":
		body[spec.AudioField] = audio
	}
	switch model {
	case "veo-3.1":
		// The formerly default 'quality' tier is retired on BeatAPI.
		body["quality"] = "fast"
	case "kling-v3":
		if resolution == "720p" {
			body["resolution"] = "std"
		} else {
			body["resolution"] = "pro"
		}
	}
	if mode == "auto" && spec.Frames == 0 && videoUsesFirstFrame(mode, shot) {
		// An existing shot image can be a reference for models without a first-frame input.
		shot = cloneMap(shot)
		images := slices.Clone(stringsOfAny(shot["referenceImages"]))
		if first := strOf(shot["image"]); !slices.Contains(images, first) {
			images = append(images, first)
		}
		shot["referenceImages"] = images
		generation, _ := shot["generation"].(map[string]any)
		settings := cloneMap(generation)
		settings["mode"] = "reference"
		shot["generation"] = settings
		mode = "reference"
	}
	frames := videoUsesFirstFrame(mode, shot)
	wanImages := model == "wan-3.0" || model == "wan-3.0-prime"
	ratio := videoOutputRatio(project, shot, model)
	if len(spec.Ratios) > 0 && (!frames || wanImages) && ratio != "" && ratio != "auto" && ratio != "adaptive" {
		if !slices.Contains(spec.Ratios, ratio) {
			return nil, apperr.Conflict("当前 BeatAPI 模型不支持画幅 " + ratio + "，可用：" + strings.Join(spec.Ratios, "、"))
		}
		body["aspect_ratio"] = ratio
	}
	var refs []map[string]any
	if mode != "text" && !frames {
		if boolOf(shot["canvasNode"]) {
			// Canvas inputs already arrive in @ order. The storyboard limit of eight
			// images must not silently drop references from the canvas.
			for _, image := range stringsOfAny(shot["referenceImages"]) {
				refs = append(refs, map[string]any{"image": image})
			}
		} else {
			var err error
			refs, err = referenceAssets(project, shot, placement)
			if err != nil {
				return nil, err
			}
		}
	}
	prompt, overridden := videoShotPrompt(project, shot, refs, placement)
	prompt = applyReferenceVideoPrompt(prompt, shot, mode, overridden)
	narrationURL, narrationText, hasNarration := shotNarration(shot)
	assets := assetReferenceAudios(project, shot)
	canvas := referenceAudioURLs(shot)
	if frames {
		if spec.Frames == 0 || !cfg.VideoModelAllowsReference(model, "first_frame") {
			return nil, apperr.Conflict("当前 BeatAPI 模型不支持首帧模式，请改用参考素材模式")
		}
		if len(assets) > 0 || len(canvas) > 0 || hasNarration {
			return nil, apperr.Conflict("BeatAPI 首尾帧模式不能同时使用参考音频")
		}
		first := strOf(shot["image"])
		if first == "" {
			return nil, apperr.Conflict("请先生成或上传镜头首帧")
		}
		images := []string{first}
		if last := strOf(shot["lastFrame"]); last != "" {
			if !cfg.VideoModelAllowsReference(model, "last_frame") {
				return nil, apperr.Conflict("当前 BeatAPI 模型未开放尾帧")
			}
			images = append(images, last)
		}
		body["images"] = images
	} else if mode != "text" {
		var images, audios []string
		for _, ref := range refs {
			images = append(images, strOf(ref["image"]))
		}
		videos := referenceVideoURLs(shot)
		if mode == "video-reference" && (!cfg.VideoReferenceEnabled && !boolOf(shot["canvasNode"]) || len(videos) == 0) {
			return nil, apperr.Conflict("参考视频未配置或未开放")
		}
		for _, asset := range assets {
			audios = append(audios, asset.URL)
		}
		if hasNarration {
			audios = append(audios, narrationURL)
			if !overridden {
				prompt = appendPromptLine(prompt, narrationPromptLine("音频"+itoaStr(len(audios)), narrationText))
			}
		}
		if !overridden && len(canvas) > 0 {
			prompt = appendPromptLine(prompt, canvasAudioPromptLine(canvas, len(audios)))
		}
		audios = append(audios, canvas...)
		if err := cfg.ValidateVideoAudioInputs(model, len(audios), len(images) > 0, len(videos) > 0); err != nil {
			return nil, err
		}
		prompt = applyAudioReferencePrompt(prompt, shot, assets, beatAPIAudioLabel(model))
		if wanImages && len(images) > 0 && len(videos)+len(audios) > 0 {
			return nil, apperr.Conflict("BeatAPI 万相 3.0 的参考图不能和参考视频或参考音频混用")
		}
		imageField, imageLimit := "reference_images", spec.Images
		if wanImages {
			imageField = "images"
		}
		if model == "grok-imagine-video-1.5" && resolution == "1080p" {
			imageLimit = min(imageLimit, 1)
		}
		for _, input := range []struct {
			field, kind string
			urls        []string
			limit       int
		}{
			{imageField, "image", images, imageLimit},
			{"reference_videos", "video", videos, spec.Videos},
			{"reference_audios", "audio", audios, spec.Audios},
		} {
			if len(input.urls) == 0 {
				continue
			}
			if len(input.urls) > input.limit || !cfg.VideoModelAllowsReference(model, input.kind) {
				return nil, apperr.Conflict(fmt.Sprintf("%s 不支持本次参考素材数量：%s（上限 %d）", model, input.field, input.limit))
			}
			body[input.field] = input.urls
		}
		if mode == "reference" && len(images)+len(videos)+len(audios) == 0 {
			return nil, apperr.Conflict("请先选择参考素材")
		}
		if model == "muse-video-2" && len(images)+len(videos)+len(audios) > 20 {
			return nil, apperr.Conflict("Muse Video 2 的参考素材总数不能超过 20 个")
		}
		if model == "kling-v4" && len(images)+len(videos)+len(audios) > 15 {
			return nil, apperr.Conflict("Kling 4.0 的参考素材总数不能超过 15 个")
		}
	}
	if spec.NeedsVisual && len(stringsOfAny(body["images"]))+len(stringsOfAny(body["reference_images"]))+len(stringsOfAny(body["reference_videos"])) == 0 {
		return nil, apperr.Conflict("当前 BeatAPI 模型需要至少一张参考图或一段参考视频")
	}
	if model == "kling-v4" {
		prompt = klingBeatAPIReferences(prompt, body)
	}
	if strings.TrimSpace(prompt) == "" || utf8.RuneCountInString(prompt) > 5000 {
		return nil, apperr.New("BeatAPI 视频提示词须为 1–5000 字")
	}
	body["prompt"] = prompt
	return body, nil
}

func beatAPIAudioNeedsVisual(model string) bool {
	switch model {
	case "seedance-2", "seedance-2-fast", "seedance-2-mini", "seedance-2.5-flash", "seedance-2.6-flash",
		"minimax-h3", "minimax-h3-fast", "happywan", "happywan-prime", "happywan-beta":
		return true
	default:
		return strings.HasPrefix(model, "seedance-2") && strings.HasSuffix(model, "-beta")
	}
}

func beatAPIAudioLabel(model string) string {
	switch model {
	case "kling-v4":
		return "@voice_"
	case "muse-video-2":
		return "@Audio"
	case "magi-2", "magi-2-beta":
		return "@audio"
	default:
		if strings.HasPrefix(model, "seedance-2") {
			return "@audio"
		}
		return "音频"
	}
}

// Kling V4 addresses attachments by its own @ syntax. The canvas supplies
// numbered Chinese references in the same order as the request's media lists.
func klingBeatAPIReferences(prompt string, body map[string]any) string {
	var replacements, names []string
	for _, ref := range []struct{ field, label, prefix string }{
		{"reference_images", "图片", "@image_"},
		{"reference_videos", "视频", "@video_"},
		{"reference_audios", "音频", "@voice_"},
	} {
		for i := len(stringsOfAny(body[ref.field])); i > 0; i-- {
			label, alias := ref.label+itoaStr(i), ref.prefix+itoaStr(i)
			replacements = append(replacements, "@"+label, alias, label, alias)
			names = append(names, alias)
		}
	}
	if len(replacements) > 0 {
		prompt = strings.NewReplacer(replacements...).Replace(prompt)
		prompt = appendPromptLine(prompt, "参考素材："+strings.Join(names, "、"))
	}
	if frames := stringsOfAny(body["images"]); len(frames) > 0 {
		note := "以 @first_frame 为首帧"
		if len(frames) > 1 {
			note += "，以 @last_frame 为尾帧"
		}
		prompt = appendPromptLine(prompt, note+"。")
	}
	return prompt
}

func generateBeatAPIVideo(ctx context.Context, httpc *http.Client, cfg *Config, ffmpeg, mediaDir, id string, body map[string]any, opts VideoOptions) (map[string]any, error) {
	task, err := runBeatAPITask(ctx, httpc, cfg.BeatAPIKey, "video", mediaDir, body, time.Duration(cfg.VideoTimeout)*time.Millisecond, opts)
	if err != nil {
		return nil, err
	}
	data, err := task.download(ctx, httpc, "video", videoDownloadLimit(strOf(body["resolution"])))
	if err != nil {
		return nil, err
	}
	if _, err := DetectMedia(data, "video"); err != nil {
		return nil, err
	}
	key := "/media/" + id + ".mp4"
	path := filepath.Join(mediaDir, id+".mp4")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return nil, err
	}
	makeFastStart(ctx, ffmpeg, path)
	storage.Upload(ctx, path, key, "video/mp4")
	framePath := filepath.Join(mediaDir, id+".jpg")
	frame := extractTailFrame(ctx, ffmpeg, path, framePath)
	if frame != "" {
		storage.Upload(ctx, framePath, frame, "image/jpeg")
	}
	return map[string]any{"video": key, "lastFrame": frame, "source": "live", "model": body["model"], "remoteTaskId": task.ID,
		"generatedAudio": body["generate_audio"] != false && body["sound"] != false}, nil
}

func requestBeatAPISpeech(ctx context.Context, client *http.Client, cfg *Config, mediaDir, text, voice string, speed, pitch float64, instruction ...string) ([]byte, error) {
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > 10000 {
		return nil, apperr.New("BeatAPI 配音文本须为 1–10000 字")
	}
	voices := cfg.SpeechVoices
	if len(voices) == 0 {
		voices = beatAPIDefaultVoices
	}
	if voice == "" || voice == DefaultSpeechVoice() {
		voice = voices[0]
	}
	if !slices.Contains(voices, voice) {
		return nil, apperr.Conflict("请选择后台已启用的 BeatAPI 音色")
	}
	body := map[string]any{"model": beatAPISpeechModel, "prompt": text, "voice": voice, "speed": speed, "pitch": int(math.Round(pitch))}
	if len(instruction) > 0 && strings.TrimSpace(instruction[0]) != "" {
		body["voice_instruction"] = limitField(instruction[0], 1000)
	}
	task, err := runBeatAPITask(ctx, client, cfg.BeatAPIKey, "audio", mediaDir, body, 5*time.Minute, beatAPIJobOptions(ctx, "audio"))
	if err != nil {
		return nil, err
	}
	return task.download(ctx, client, "audio", 16<<20)
}
