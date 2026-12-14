package worker

import (
	"context"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"qianfilm/internal/provider"
	"qianfilm/internal/render"
	"qianfilm/internal/storage"
)

// autoDubVolume 自动配音的默认音量倍数。
//
// TTS 输出峰值实测只有 -11dB，比视频模型生成的原声对白（约 -7dB）低 4~5dB，
// 直接按 1:1 混进去会像「远处有人在念台词」。1.8 倍（+5dB）刚好与对白齐平，
// 上面还有 alimiter 兜底，不会削波。
const autoDubVolume = 1.8

// autoDubClip 一句已经合成好的配音。
type autoDubClip struct {
	ShotID string         // 所属子镜头
	Line   map[string]any // 写回 dubbing.lines 的那一行
	File   string         // 本地音频文件
	Start  float64        // 段内绝对起点（混音用）
	Dur    float64        // 拉伸后实际占用的时长（秒），不是文件本身的时长
	Rate   float64        // 为了贴合口型做的 atempo 倍率（1 表示不伸缩）
	// Win 原片里这句话真正被念出来的时间段（ASR 实测，绝对秒）。
	// 只用于预览混音的 duck：模型那句实际落在哪，就在哪里让位。
	// 全零表示没测到，退回「配音起点 + 时长」。
	Win [2]float64
}

// autoDubbing 为刚生成的视频补齐「说话人绑了音色」的配音，并产出可播放的预览副本。
//
// 背景（2026-11-19 投诉）：视频模型没有「指定音色」参数，绑了音色的角色台词
// 会从提示词里剔除，交给配音链路。但只剔除不补声，那个角色在画面里就全程不开口 ——
// 用户看到的是「林晚都绑了声音，分段里她为什么一句话都不说」。这里把缺口补上：
//
//  1. 逐句调 TTS（用资产卡上绑定的音色/语速）；
//  2. 写回 dubbing.lines —— 导出成片照旧按 dubbing 混音，行为不变；
//  3. 另出一份 previewVideo（原声 + 配音），供分段预览直接播放。
//
// 返回 nil 表示这条视频没有人声需要补（没台词 / 说话人都没绑音色），
// 调用方原样处理即可。任何一步失败都只记日志并返回 nil：视频已经生成成功，
// 配音属于增强，不能因为 TTS 报错把整条任务判失败。
func (e *Executor) autoDubbing(ctx context.Context, project, episode, target map[string]any, videoURL string) map[string]any {
	if project == nil || target == nil || videoURL == "" {
		return nil
	}
	bound := provider.BoundVoiceLines(project, target)
	if len(bound) == 0 {
		return nil
	}
	log.Printf("worker: 自动配音开始 %d 句（target=%s）", len(bound), str(target["id"]))

	// 子镜头在段内的起始偏移：混音要用绝对时间，写回 dubbing 用镜内相对时间。
	offsets := map[string]float64{}
	offset := 0.0
	if subs := shotSubShots(target); len(subs) > 0 {
		for _, sub := range subs {
			id := strings.TrimSpace(str(sub["id"]))
			offsets[id] = offset
			offset += floatOf(sub["duration"])
		}
	} else {
		offsets[strings.TrimSpace(str(target["id"]))] = 0
	}

	local := map[string]float64{} // 子镜头内已用时长
	linesByShot := map[string][]any{}
	clips := make([]autoDubClip, 0, len(bound))

	// 配音起点要贴着画面里人物真正开口的时刻。视频模型现在是照台词演的
	// （见 videovoice.go），所以原声里的人声段就是「口型时间」：把它们检出来，
	// 按顺序分配给每一句配音，声画才对得上。
	// 检不出来（没有音轨 / 一直在响 / 段数不够）时退回「顺序铺」的老办法。
	srcPath := ""
	if p, err := provider.MediaFile(videoURL, e.MediaDir); err == nil {
		srcPath = p
	}
	var speechWin [][2]float64
	if srcPath != "" {
		speechWin = detectSpeechWindows(ctx, e.FFmpeg, srcPath, provider.ProbeDuration(ctx, e.FFprobe, srcPath))
	}
	useWindows := windowsUsable(speechWin, len(bound))
	winIdx := 0
	// 最可靠的对齐源：直接识别原片里「这句话是什么时候说的」。
	// 剧本时间轴跟模型实际演的节奏会差半拍（实测差 2.5 秒），
	// silencedetect 在有背景音的片子里又完全失效，只有 ASR 靠得住。
	asrStarts := e.asrSpeakStarts(ctx, target, videoURL, bound)
	gotASR := 0
	for range asrStarts {
		gotASR++
	}
	if gotASR > 0 {
		log.Printf("worker: 配音时间轴：ASR 对齐 %d/%d 句", gotASR, len(bound))
	}

	for idx, bl := range bound {
		speed := bl.Speed
		if speed < 0.5 || speed > 2 {
			speed = 1
		}
		shotID := bl.ShotID
		if shotID == "" {
			shotID = str(target["id"])
		}
		// 起点优先级：ASR 识别到的实际开口时刻 > 剧本时间轴 > 人声段 > 顺序铺。
		rel := local[shotID] // 兜底：镜内顺序铺
		aligned := false
		var win [2]float64
		if v, ok := asrStarts[idx]; ok {
			rel = v[0] - offsets[shotID]
			win = v
			aligned = true
		} else if bl.Start >= 0 {
			rel = bl.Start
			aligned = true
		} else if useWindows {
			rel = speechWin[winIdx][0] - offsets[shotID]
			winIdx++
			aligned = true
		}
		if rel < 0 {
			rel = 0
		}
		// 同一子镜头里不许倒序：对齐值偶尔会把后一句排到前一句里头。
		if aligned && rel < local[shotID] {
			rel = local[shotID]
		}
		start := rel

		// 【窗口该取谁】2026-11-19 第三次投诉后定稿：「又变慢了，还是和口型对不上」。
		//
		// 之前两轮的错误方向：第二版取 max(ASR, 剧本)，想解决「嘴还在动声音没了」。
		// 原片实测反证了这条路：林晚「戒指还你」的嘴只动了 12.40–12.90（0.5 秒），
		// 剧本写的 1–3 秒（2 秒）是**导演稿的名义值**。拿 2 秒当目标后，
		// TTS（0.83 秒）被判成「只填了窗口的 41%」，于是：
		//   1. 先用 speed 0.62 重合成一遍（慢一档）；
		//   2. 再被 fitRate 用 atempo 0.66 拉一遍（又慢一档）；
		// 两次减速叠加 = 0.41×，四个字念了 1.91 秒，比嘴长 3 倍。
		// 用户听到的就是「又变慢了，还是对不上」。
		//
		// 正确方向：**窗口只认 ASR 实测**（那就是嘴真正在动的区间），
		// 剧本时间轴只在没有 ASR 时兜底。实测长于剧本是常态（模型念得比稿子慢），
		// 实测短于剧本则说明模型演得快 —— 两者都该跟着**画面**走，不是跟着稿子走。
		//
		// 另一个约束：TTS 时长只在「明显偏离」时才允许调语速，且**不允许和
		// playbackRate 双重减速**。下面 speakForWindow 只处理「太短」，返回的
		// 语速会一起决定 rate，避免速度平方（见 speakForWindow 内的说明）。
		asrLen := 0.0
		if win[1] > win[0] {
			asrLen = win[1] - win[0]
		}
		scriptLen := 0.0
		if bl.Start >= 0 && bl.End > bl.Start {
			scriptLen = bl.End - bl.Start
		}
		target := asrLen
		if target <= 0.4 {
			// 没有 ASR 实测（识别失败 / 该句没识别出来）才退回剧本名义时长。
			// 0.4 秒以下视为「测到的是噪声碎片」，同样不可信。
			target = scriptLen
		}
		// 现在有了窗口，再合成：先按角色设定语速，短太多就**用更慢的语速重合成一遍**。
		// 只靠 atempo 拉伸在 0.66 倍就到顶了（再慢会明显听出「拖音」），
		// 实测常见情况是 TTS 只要窗口的一半 —— 那时候再怎么拉伸都填不满，
		// 用户听到的还是「声音两秒就没了，嘴还在动」。
		res, path, dur, usedSpeed := e.speakForWindow(ctx, bl, speed, target)
		if path == "" {
			continue
		}
		url, _ := res["url"].(string)
		if url == "" {
			continue
		}
		// 【绝不双重减速】2026-11-19 第三次投诉的真正根因就在这里。
		//
		// speakForWindow 为了填满窗口，可能已经把语速从 0.90 降到 0.62
		// （GenerateSpeech 的 voice_setting.speed 是真的作用在合成上）。
		// 之后如果再由 fitRate 按「dur 相对 target」算出一个 0.66 的 atempo，
		// 同一个「慢」就会被执行两遍，最终语速 = 0.62 × 0.66 ≈ 0.41。
		// 「戒指还你」四个字因此被念成 1.91 秒，正常只需 0.8 秒 —— 用户听到的
		// 就是「又变慢了」。
		//
		// 规则：**语速只由一处决定**。
		//   - 语速被调慢过（usedSpeed < speed - 0.02）→ rate 固定 1，
		//     剩余误差交给「时长本来就够用」这件事，不再拉伸；
		//   - 语速没动 → 才允许 fitRate 做小幅 atempo 对齐。
		// 宁可差几十毫秒，也不把配音做成慢放。
		// 【铁律：永不主动拉慢】2026-11-19 三次投诉后定稿。
		//
		// 前面几版一直在「拉长去填满窗口」和「不要拉太长」之间来回调阈值，
		// 结果每次都被用户听出来「又变慢了」。这条路本身就是错的：
		//   · 拉慢是**不可逆**的听感损伤，0.85 以下立刻像卡带；
		//   · 而「声音比嘴短一点」只是轻微不同步，观众几乎注意不到；
		//   · 窗口本身还不可靠（ASR 会把 BGM 并进人声，剧本又是名义值）。
		// 拿一个不可靠的窗口去换一个不可逆的音质损伤，永远不划算。
		//
		// 所以规则简化成两条，不再有例外：
		//   1. 语速被调慢过 → rate 固定 1（绝不双重减速）；
		//   2. 否则 rate 只允许 **>= 1**（提速去追上窗口），永不 < 1。
		// 宁可声音比画面早结束几十毫秒，也不再做任何慢放。
		//
		// 【2026-11-19 第四次补：提速也只能小步】上一版允许 rate 到 1.6，
		// 于是「周明轩，三年感情…」被 atempo 拉了 1.6 倍，听感像快进。
		// 现在把「快」交给 TTS 的 speed（见 speakForWindow），atempo 只剩
		// 收尾的零头：语速动过 → 最多 1.12；语速没动（窗口内已经够长）→ 最多 1.3。
		rate := 1.0
		capRate := 1.3
		if usedSpeed > speed+0.02 {
			capRate = 1.12
		}
		if !(usedSpeed < speed-0.02) {
			if r := fitRate(dur, target, capRate); r > 1 {
				rate = r
			}
		}
		// 拉伸后的实际占用时长（下一步排下一句、算 duck 窗口都要用它）
		effDur := dur
		if rate > 0 {
			effDur = dur / rate
		}

		// 同一子镜头里的下一句至少排在这一句之后，避免两句配音叠在一起。
		if next := rel + effDur + 0.12; next > local[shotID] {
			local[shotID] = next
		}

		lineID := provider.NewID()
		line := map[string]any{
			"id": lineID, "speakerId": provider.CharacterIDByName(project, bl.Speaker),
			"text": bl.Text, "start": round3Worker(start), "autoStart": true,
			// TTS 出来的电平普遍偏低（实测峰值只有 -11dB，比原声对白低 4~5dB），
			// 盖在环境声上像「远处有人在念」。这里统一给 1.8 倍增益，
			// 混音端还有 alimiter 兜底，不会削波。
			"volume": autoDubVolume, "playbackRate": rate, "enabled": true,
			"versions": []any{map[string]any{
				"id": provider.NewID(), "url": url, "duration": round3Worker(dur),
				"model": res["model"], "text": bl.Text, "voiceId": bl.VoiceID,
				"speed": usedSpeed, "pitch": bl.Pitch,
				"speakerId": provider.CharacterIDByName(project, bl.Speaker),
				"createdAt": timeNow(),
			}},
		}
		// activeVersion 指向刚写进去的那条（前端与导出链路都按这个字段取音频）。
		if vs, ok := line["versions"].([]any); ok && len(vs) > 0 {
			if vm, ok := vs[0].(map[string]any); ok {
				line["activeVersion"] = vm["id"]
			}
		}
		linesByShot[shotID] = append(linesByShot[shotID], line)
		// 混音用的绝对起点：有 ASR 实测就按画面的真实开口时刻放，
		// 不能拿「名义镜头时长」累加出来的 offsets —— 模型并不按我们切的时间演
		// （实测差 1.6 秒：名义 11.0 秒，画面 9.4 秒就开口了）。
		clipStart := offsets[shotID] + start
		if win[1] > win[0] {
			clipStart = win[0]
		}
		clips = append(clips, autoDubClip{
			ShotID: shotID, Line: line, File: path,
			Start: clipStart, Dur: effDur, Rate: rate, Win: win,
		})
	}
	if len(clips) == 0 {
		return nil
	}

	// 原声响度：混合镜保留模型给未绑定角色念的人声，全绑定才压掉。
	originalVolume := 0.0
	if provider.RouteShotVoice(project, episode, target).Model {
		originalVolume = 1
	}
	dubbing := map[string]any{}
	for shotID, lines := range linesByShot {
		dubbing[shotID] = map[string]any{
			// auto：这批配音是流水线自动排的时间轴。视频重拍后旧时间轴必然失效，
			// finish 看到这个标记就直接覆盖；用户手工动过 dubbing 的话标记会被
			// handler 清掉，自动流程不再抢。（见 handler/dubbing.go）
			"auto": true, "enabled": true, "originalVolume": originalVolume, "lines": lines,
		}
	}

	out := map[string]any{"dubbing": dubbing}

	// 预览副本：原声 + 配音。失败不影响返回的 dubbing（导出照旧能混对）。
	if srcPath == "" {
		log.Printf("worker: 预览混音取不到源视频（%s）", videoURL)
		return out
	}
	tracks := make([]render.DubTrack, 0, len(clips))
	// 混合镜：配音自己的时间窗里把原声压掉，避免模型念的和配音叠成双声。
	// 全绑定镜 originalVolume 已是 0，不需要再 duck。
	var duck []render.DuckRange
	for _, c := range clips {
		tracks = append(tracks, render.DubTrack{Path: c.File, Start: c.Start, Volume: autoDubVolume, Rate: c.Rate})
		if originalVolume > 0 {
			// 让位窗口必须用「模型那句话实际落在哪」（ASR 实测），
			// 不能用配音自己的时长：两者能差一秒多，盖不住就是双声。
			s, e := c.Start, c.Start+c.Dur+0.15
			if c.Win[1] > c.Win[0] {
				s, e = c.Win[0], c.Win[1]+0.15
			}
			duck = append(duck, render.DuckRange{Start: s, End: e})
		}
	}
	name := provider.NewID() + "_dub.mp4"
	dst := filepath.Join(e.MediaDir, name)
	dur := floatOf(target["duration"])
	if err := render.MuxDubbing(ctx, e.FFmpeg, e.FFprobe, srcPath, dst, tracks, originalVolume, dur, duck); err != nil {
		log.Printf("worker: 预览混音失败（%s）：%v", videoURL, err)
		return out
	}
	storage.Upload(ctx, dst, "/media/"+name, "video/mp4")
	out["previewVideo"] = "/media/" + name
	return out
}

// speakForWindow 合成一句配音，并尽量让它「填满」画面里人物说话的窗口。
//
// 为什么不是合成完直接拿 atempo 拉：
// atempo 在 ffmpeg 里允许到 0.5，但听感上低于 0.66 就是明显的「拖音」；
// 而 TTS 按字数念，碰上视频模型慢慢演的长台词，时长常常只有窗口的一半。
// 那种情况再怎么拉也填不满 —— 用户听到的仍然是「声音先停了，嘴还在动」。
//
// 所以分两步：
//  1. 按角色设定语速合成一次；
//  2. 如果「时长/窗口」小于 0.72（意味着至少要放慢 1.4 倍），
//     就按 speed×比值 再合成一次（夹在 0.5~原速），让「慢」发生在 TTS 的
//     韵律层，而不是靠混音端硬拉。第二步失败就沿用第一步的结果，不影响出片。
func (e *Executor) speakForWindow(ctx context.Context, bl provider.BoundVoiceLine, speed, target float64) (map[string]any, string, float64, float64) {
	synth := func(sp float64) (map[string]any, string, float64, bool) {
		res, err := provider.GenerateSpeech(ctx, e.Client, e.cfg(), e.FFmpeg, e.MediaDir, bl.Text, bl.VoiceID, sp, bl.Pitch)
		if err != nil {
			log.Printf("worker: 自动配音失败（%s / %s）：%v", bl.Speaker, bl.Text, err)
			return nil, "", 0, false
		}
		url, _ := res["url"].(string)
		if url == "" {
			return nil, "", 0, false
		}
		path, err := provider.MediaFile(url, e.MediaDir)
		if err != nil {
			log.Printf("worker: 自动配音文件取不到（%s）：%v", url, err)
			return nil, "", 0, false
		}
		// 裁掉首尾静音再测时长。
		//
		// 【为什么必须裁】TTS 输出的音频自带 0.3~0.5 秒前导静音（实测「戒指还你」
		// 1.944 秒里有 0.48 秒是开头没声）。这段静音会被一起算进「TTS 时长」，
		// 于是两个后果同时出现：
		//   1. fitRate 按含静音的时长算倍率，把整段拉得更慢；
		//   2. 混音从 ASR 测到的开口时刻开始铺，前 0.48 秒还是静音 ——
		//      画面里嘴已经在动，声音却还没出来（用户说的「嘴巴动没声音」）。
		// 裁掉之后 dur 只代表「真正出声的那一段」，倍率与起点都对得上。
		if trimmed, ok := trimSilence(ctx, e.FFmpeg, path); ok {
			path = trimmed
		}
		dur := provider.ProbeDuration(ctx, e.FFprobe, path)
		if dur <= 0 {
			dur = 1.5
		}
		return res, path, dur, true
	}

	res, path, dur, ok := synth(speed)
	if !ok {
		return nil, "", 0, speed
	}
	// 【不再「用更慢的语速重合成」】2026-11-19 三次投诉后彻底删除这条路径。
	//
	// 它曾经是「声音太短填不满画面」的补救，代价是**真实减速**（写进音频
	// 文件本身，不可逆）。实测后果：「戒指还你」被压到 speed 0.62，
	// 再叠加 atempo 0.66 = 0.41 倍速，四个字念 1.91 秒，像卡带。
	//
	// 现在一律保持角色设定语速。窗口对不上就让它对不上 ——
	// 「声音比画面短一点」是轻微不同步，观众几乎不察觉；
	// 「慢放」是立刻听得出的失真，两者不在一个量级。
	//
	// 【但「太快」要反过来补】2026-11-19 第四次调整：删掉慢速重合成之后，
	// 出现反向问题 ——「周明轩，三年感情，你就用一顿饭打发？」TTS 4.32 秒，
	// 而原片里模型 2.6 秒就念完了（ASR 实测 1.40–4.00，18 字 ≈ 6.9 字/秒），
	// 只能靠 atempo 拉 1.66 倍，听感像快进。
	//
	// 同样是「变快」，两条路的听感差一个量级：
	//   · atempo 提速 = 把波形压扁，停顿一起被压，字与字黏在一起，>1.3 就很假；
	//   · TTS speed 提速 = 它在韵律层就少留停顿，每个字仍然完整发音。
	// 所以：TTS 明显长于窗口时，**用更快的语速重合成一次**，把「快」交给
	// TTS，只给小误差留给 atempo 微调。
	//
	// 只在超出 15% 时才重合成，避免为几十毫秒白花一次 TTS 调用；
	// 重合成失败、或反而离窗口更远，一律沿用第一次的结果。
	usedSpeed := speed
	if target > 0.4 && dur > target*1.15 {
		want := speed * (dur / target) * 0.94 // 留 6% 给 atempo 收尾
		if want > ttsMaxSpeed {
			want = ttsMaxSpeed
		}
		if want > speed*1.03 {
			want = math.Round(want*100) / 100
			if r2, p2, d2, ok2 := synth(want); ok2 && d2 > 0.15 {
				// 只有确实更贴窗口才采纳，避免「重合成完更偏」这种倒退
				if math.Abs(d2-target) < math.Abs(dur-target) {
					log.Printf("worker: 配音提速重合成 %.2f→%.2f（%.2fs→%.2fs / 窗口 %.2fs）%s",
						speed, want, dur, d2, target, bl.Text)
					res, path, dur, usedSpeed = r2, p2, d2, want
				}
			}
		}
	}
	return res, path, dur, usedSpeed
}

// ttsMaxSpeed 允许 TTS 提速的上限。
//
// MiniMax 的 speed 参数本身能到 2.0，但实测 1.6 以上开始吞字（「打发」的
// 「发」会被吃掉），1.5 是「明显快但仍咬字清楚」的上限。
// 超过这个上限的部分只能交给 atempo，那时候画面本身也快得不正常了。
const ttsMaxSpeed = 1.5

// trimSilence 裁掉音频首尾的静音，返回新文件路径。
//
// 只在「确实有明显静音」时才落新文件；检测不出静音、ffmpeg 失败、
// 或裁完几乎没有内容时一律返回 ok=false，调用方沿用原文件。
// 裁剪系数 leave=0.05 保留一点余量，避免把辅音起头（如「戒」的塞音）切掉，
// 那会让配音听起来像「突然从中间开始说」。
func trimSilence(ctx context.Context, ffmpeg, src string) (string, bool) {
	if ffmpeg == "" || src == "" {
		return "", false
	}
	dir := filepath.Dir(src)
	ext := filepath.Ext(src)
	if ext == "" {
		ext = ".mp3"
	}
	dst := filepath.Join(dir, strings.TrimSuffix(filepath.Base(src), ext)+"_trim"+ext)
	// silenceremove 两段串联：先从头裁到第一个有声点，再反向做一次尾部。
	// 用 -1:-50dB 这种「几乎全静音也要保留一点」的阈值，只为去掉数字静音，
	// 不碰正常的换气停顿。
	af := "silenceremove=start_periods=1:start_duration=0.02:start_threshold=-45dB:start_silence=0.05," +
		"areverse,silenceremove=start_periods=1:start_duration=0.02:start_threshold=-45dB:start_silence=0.05,areverse"
	if _, err := provider.RunProcess(ctx, ffmpeg, []string{
		"-y", "-nostdin", "-v", "error", "-i", src, "-af", af, dst,
	}); err != nil {
		return "", false
	}
	info, err := os.Stat(dst)
	if err != nil || info.Size() < 1024 {
		return "", false
	}
	return dst, true
}

// fitRate 算出「把这段 TTS 塞进 target 秒窗口」需要的 atempo 倍率。
//
// 为什么需要：TTS 按字数念，视频模型按台词演，两者的时长天然不一致。
// 少了这一步，用户听到的就是「声音两秒半念完，画面里嘴还在动」。
//
// 约束：
//   - target <= 0（没测到窗口）→ 1，不做无根据的伸缩；
//   - 已经在 ±4% 以内 → 1，避免为了几十毫秒去做一次音质有损的 atempo；
//   - 倍率夹在 0.66~1.5 之间：0.75 那档是 2026-11-19 用户二次投诉后放宽的
//     —— 故事片里的慢台词本来就该慢，0.75 拉不满窗口，观众看到的是「嘴还在动、
//     声音已经没了」。低于 0.66 会更贴窗口，但开始听得出「拖音」，
//     那部分交给 speakForWindow 用更慢的语速重合成，而不是靠 atempo 硬拽。
//     夹不住的时候宁可差一点，也不把配音做成变声。
//   - 同时保证返回值一定落在 ffmpeg atempo 的合法区间（0.5~2）。
//
// fitRate 算出「把这段 TTS 塞进 target 秒窗口」需要的 atempo 倍率。
//
// 【只提速，永不拉慢】这是 2026-11-19 三次投诉后的最终结论。
//
// 历史：0.66 → 0.80 → 0.82，每次都在调「慢多少算过分」，但用户每次都听出
// 「又变慢了」。原因是**拉慢本身就是错的**：
//
//	· atempo 拉慢会让共振峰下移，0.9 以下立刻像「慢放」，0.85 以下像卡带；
//	· 窗口本身不可靠 —— ASR 会把背景音并进人声段（实测把 0.5 秒的嘴
//	  识别成 1.55 秒），剧本时间轴又是导演稿的名义值（差 1~2.5 秒）。
//
// 拿一个不准的窗口，去换一个不可逆的音质损伤，这笔账永远不划算。
//
// 所以：只返回 >= 1 的值。
//   - TTS 比窗口长 → 提速压缩（听感容忍度高，1.3 倍几乎听不出来）；
//   - TTS 比窗口短 → 返回 1，让它自然结束。
//     「声音比嘴短一点」只是轻微不同步，比「慢放」好接受得多。
//
// capMax 是调用方给的上限：语速已经动过（TTS speed 提速）时只能收尾，
// 否则 atempo 会二次提速，把「快」执行两遍 —— 和双重减速同源的错误。
func fitRate(fileDur, target, capMax float64) float64 {
	if fileDur <= 0.1 || target <= 0.3 {
		return 1
	}
	if capMax < 1 {
		capMax = 1
	}
	r := fileDur / target
	if r <= 1.04 {
		// 不超过窗口 4% 就不动；短于窗口也一律不动（不拉慢）。
		return 1
	}
	if r > capMax {
		r = capMax
	}
	return math.Round(r*1000) / 1000
}

// detectSpeechWindows 找出视频里「有人在说话」的时间窗（秒）。
//
// 用了 silencedetect：静音段之外就是人声/环境声。视频模型既然按台词演，
// 人声段就等价于口型段，拿它当配音起点最贴近画面。
func detectSpeechWindows(ctx context.Context, ffmpeg, file string, total float64) [][2]float64 {
	if ffmpeg == "" || file == "" {
		return nil
	}
	_, stderr, _ := provider.RunProcessDetail(ctx, ffmpeg, []string{
		"-nostdin", "-i", file,
		"-af", "silencedetect=noise=-30dB:d=0.35",
		"-f", "null", "-",
	})
	if stderr == "" {
		return nil
	}
	type span struct{ start, end float64 }
	var silences []span
	var cur *span
	for _, line := range strings.Split(stderr, "\n") {
		if i := strings.Index(line, "silence_start:"); i >= 0 {
			if v, ok := parseFloatAfter(line[i+len("silence_start:"):]); ok {
				silences = append(silences, span{start: v})
				cur = &silences[len(silences)-1]
			}
			continue
		}
		if i := strings.Index(line, "silence_end:"); i >= 0 {
			if v, ok := parseFloatAfter(line[i+len("silence_end:"):]); ok && cur != nil {
				cur.end = v
				cur = nil
			}
		}
	}
	if total <= 0 {
		return nil
	}
	// 静音段的补集就是有声段。
	var out [][2]float64
	prev := 0.0
	for _, s := range silences {
		end := s.end
		if end <= 0 || end > total {
			end = total
		}
		if s.start > prev && s.start-prev >= 0.35 {
			out = append(out, [2]float64{prev, s.start})
		}
		prev = end
	}
	if total-prev >= 0.35 {
		out = append(out, [2]float64{prev, total})
	}
	return out
}

// windowsUsable 判断人声段能不能当配音时间轴用。
//
// 要求段数不少于台词数（否则宁可顺序铺），并且每段都是「一句台词」的量级：
// 过短说明是噪声，过长（>9 秒）说明整片都没静过（比如有背景音乐），
// 这时候按段对齐反而会把配音拖到错误的位置。
func windowsUsable(windows [][2]float64, lines int) bool {
	if lines == 0 || len(windows) < lines {
		return false
	}
	for _, w := range windows {
		if w[1]-w[0] < 0.3 || w[1]-w[0] > 9 {
			return false
		}
	}
	return true
}

// parseFloatAfter 从 " 1.234 | ..." 这类片段里取第一个数字。
func parseFloatAfter(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " |"); i >= 0 {
		s = s[:i]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// asrSpeakStarts 用原片的人声识别结果，给每一句配音定位（段内绝对秒）。
//
// 为什么非它不可：
//   - 剧本时间轴（staging.speech）是编排时排的，模型实际演的节奏会偏
//     （实测台词本该 13.5 秒开口，剧本写的是子镜头 0 秒）；
//   - silencedetect 在有背景音/环境声的片子里检不出静音段，整条都是「有声」。
//
// 返回 下标 → 起点。识别不出来（没装 ASR / 音频没人声）时返回 nil，
// 调用方回退剧本时间轴。
func (e *Executor) asrSpeakStarts(ctx context.Context, target map[string]any, videoURL string, bound []provider.BoundVoiceLine) map[int][2]float64 {
	cfg := e.cfg()
	if cfg == nil || !cfg.AsrReady() || len(bound) == 0 || videoURL == "" {
		return nil
	}
	// AnalyzeSubtitles 读 shot["video"] / duration；这里传一条探针镜头。
	probe := make(map[string]any, len(target)+1)
	for k, v := range target {
		probe[k] = v
	}
	probe["video"] = videoURL
	probe["sourceStart"] = float64(0)
	if floatOf(probe["duration"]) <= 0 {
		return nil
	}
	res, err := provider.AnalyzeSubtitles(ctx, cfg, e.FFmpeg, e.MediaDir, probe, "")
	if err != nil {
		log.Printf("worker: 配音时间轴识别失败，回退剧本时间轴：%v", err)
		return nil
	}
	cues, _ := res["cues"].([]map[string]any)
	if len(cues) == 0 {
		return nil
	}
	// 贪心顺序匹配：台词本身是有序的，只要不回头找就不会张冠李戴。
	//
	// 起点和终点都要留着：起点决定配音落在哪，终点决定原声让位到哪。
	// 只留起点的话，模型念的那句比配音早 1 秒多，duck 窗口盖不住它，
	// 用户就会听到「同一个人把同一句话说两遍」（2026-11-19 实测）。
	//
	// 【终点必须夹紧】2026-11-19 第三次投诉后补。whisper 在带 BGM 的片子上
	// 常把「一句台词 + 后面一段环境声」识别成同一条 cue：实测「戒指还你」
	// 原始坐标 12.85–14.40（1.55 秒），而这段人声的**真实长度**只有 0.5 秒。
	// 直接拿 cue 的 end 当窗口，会把 target 撑到 1.55 秒，配音又被拉慢。
	// 所以按「字数 × 正常语速」给一个物理上限，超出的部分一律砍掉。
	//
	// 【必须支持多 cue 合并】2026-11-19 第四次补。whisper 对长句会按换气
	// 切段：「走出这扇门，我林晚不会再回头。」被切成
	//   0.14–1.42 走出这扇门
	//   1.94–3.50 我凌晚不会再回头
	// 逐条比相似度时每条都只有整句的三分之一，永远到不了 0.6，于是长句
	// 全部匹配失败、退回「从 0 秒顺序铺」，声音比嘴早 0.14 秒开口、还短半秒。
	// 所以匹配时允许把**后续相邻** cue 拼进来一起比，拼到够像为止。
	out := map[int][2]float64{}
	next := 0
	for i, bl := range bound {
		for next < len(cues) {
			c := cues[next]
			next++
			if textSimilarity(str(c["text"]), bl.Text) < 0.6 {
				// 单条不够像，尝试把后面几条拼起来（最多 3 条、跨度 8 秒）
				joined := str(c["text"])
				start := floatOf(c["start"])
				end := floatOf(c["end"])
				hit := false
				for k := 1; k <= 2 && next+k-1 < len(cues); k++ {
					c2 := cues[next+k-1]
					s2 := floatOf(c2["start"])
					if s2-start > 8 {
						break
					}
					joined += str(c2["text"])
					if e2 := floatOf(c2["end"]); e2 > end {
						end = e2
					}
					if textSimilarity(joined, bl.Text) >= 0.6 {
						next = next + k // 吞掉并入的 cue
						hit = true
						break
					}
				}
				if !hit {
					continue
				}
				c = map[string]any{"start": start, "end": end}
			}
			start := floatOf(c["start"])
			end := floatOf(c["end"])
			maxLen := maxSpeakSeconds(bl.Text)
			if end-start > maxLen {
				end = start + maxLen
			}
			out[i] = [2]float64{start, end}
			break
		}
	}
	return out
}

// maxSpeakSeconds 一句台词「正常语速下最多能说多久」的物理上限（秒）。
//
// 按中文播音语速 4.5 字/秒（约 270 字/分，偏慢的影视台词节奏）反推，
// 再留 1.6 倍余量给停顿与语气拖长：
//
//	「戒指还你」4 字 → 0.89 × 1.6 ≈ 1.42 秒
//	「晚晚，别怪我，是你配不上他。」13 字 → 2.89 × 1.6 ≈ 4.6 秒
//
// 用途只有一个：**防止 ASR 把环境声并进人声窗口**，导致配音被拉慢。
// 下限 0.8 秒保证单字台词也有足够空间。
func maxSpeakSeconds(text string) float64 {
	n := len(dialogueRunes(text))
	if n <= 0 {
		return 3
	}
	v := float64(n)/4.5*1.6 + 0.35
	if v < 0.8 {
		v = 0.8
	}
	if v > 12 {
		v = 12
	}
	return v
}

// textSimilarity 粗略比较两句台词的重合度（按汉字集合，忽略标点与空白）。
//
// 只用来「对上号」，不追求精确 —— ASR 输出常是繁体、缺字、同音错字
// （「戒指还你」识别成「戒指還你」），集合重合度足够判断是不是同一句。
func textSimilarity(a, b string) float64 {
	ra, rb := dialogueRunes(a), dialogueRunes(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	set := make(map[rune]bool, len(ra))
	for _, r := range ra {
		set[r] = true
	}
	hit := 0
	for _, r := range rb {
		if set[r] {
			hit++
		}
	}
	return float64(hit) / float64(len(rb))
}

func dialogueRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

// shotSubShots 取分段合成镜头的子镜头（单镜返回空）。
func shotSubShots(shot map[string]any) []map[string]any {
	raw, _ := shot["segmentShots"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// FillVoiceForSegment 给一条**已经生成好**的分段视频补配音。
//
// 不重新生成视频、不改 shot.video：只补 TTS、写 dubbing、另出预览副本。
// 用于「视频已经出好了，但绑了音色的角色没声音」这种存量修补，
// 免得为了听一句话再花一次视频生成的钱。
func (e *Executor) FillVoiceForSegment(ctx context.Context, project, episode map[string]any, segmentID string) map[string]any {
	group := workerSegmentGroup(episode, segmentID)
	if len(group) == 0 {
		return nil
	}
	video := ""
	for _, g := range group {
		if u := autoDubMediaURL(g["video"]); u != "" {
			video = u
			break
		}
	}
	if video == "" {
		return nil
	}
	target := workerSegmentTargetFor(project, episode, group[0], group, e.cfg())
	provider.ApplyVoiceSource(project, episode, target)
	return e.autoDubbing(ctx, project, episode, target, video)
}

// autoDubMediaURL 兼容 video 存字符串（新数据）与 {url} 对象（旧数据）两种形态。
func autoDubMediaURL(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		s, _ := t["url"].(string)
		return s
	}
	return ""
}
