package handler

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
	"qianfilm/internal/repo"
)

// AssetHandler 对齐原 index.mjs 的项目内资产路由（POST/PATCH/link/remove/restore）。
//
// db 只用于一件事：`copyId` 指向**全局素材库**里的资产时，项目 Assets 里查不到，
// 得回库表取一次（见 Create）。这是资产中心 → 剧本的唯一入口 —— 之前只认项目内
// 资产，库里的角色/场景/道具在任何剧本里都加不进来（2026-11-19 用户反馈）。
type AssetHandler struct {
	repo *repo.ProjectRepo
	db   *gorm.DB
}

func NewAssetHandler(r *repo.ProjectRepo, db *gorm.DB) *AssetHandler {
	return &AssetHandler{repo: r, db: db}
}

func applyAssetVoiceSample(a *domain.Asset, raw json.RawMessage) error {
	switch a.Kind {
	case "character", "scene", "prop":
	default:
		return apperr.New("仅角色、场景与道具可绑定参考声音")
	}
	var sample *struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		return apperr.New("声音样本无效")
	}
	if sample == nil {
		a.VoiceSample = nil
		if a.Kind == "character" {
			clearRoleAudioResults(a)
			a.SeedAudioVoice = ""
		}
		return nil
	}
	u := normalizeMediaRef(sample.URL)
	if !mediaAudioRefRe.MatchString(u) {
		return apperr.New("请上传 MP3 或 WAV 格式的声音样本")
	}
	name, err := apperr.Text(sample.Name, "声音样本名称", 120, false)
	if err != nil {
		return err
	}
	if a.Kind == "character" && !isRoleAudioResult(a.SeedAudioPreview, u) && !isRoleAudioResult(a.SpeechPreview, u) {
		// A different file replaces the audio. Binding an existing result keeps
		// that result's metadata so the model switch still works.
		clearRoleAudioResults(a)
	}
	a.VoiceSample = map[string]any{"url": u, "name": name}
	return nil
}

func clearRoleAudioResults(a *domain.Asset) {
	a.Audio = ""
	a.AudioName = ""
	a.SpeechPreview = nil
	a.SeedAudioPreview = nil
}

func isRoleAudioResult(value any, url string) bool {
	result, _ := value.(map[string]any)
	return normalizeMediaRef(strOf(result["url"])) == url
}

// newAsset 对齐 store.mjs 的 newAsset。
func newAsset(b map[string]any) (domain.Asset, error) {
	kind, err := apperr.Choice(strOf(b["kind"]), []string{"character", "scene", "prop", "voice"}, "资产类型")
	if err != nil {
		return domain.Asset{}, err
	}
	name, err := apperr.Text(strOf(b["name"]), "资产名称", 120, true)
	if err != nil {
		return domain.Asset{}, err
	}
	desc, err := apperr.Text(strOf(b["description"]), "资产描述", 8000, true)
	if err != nil {
		return domain.Asset{}, err
	}
	visual, err := apperr.Text(strOf(b["visualDescription"]), "外形描述", 4000, false)
	if err != nil {
		return domain.Asset{}, err
	}
	usage, err := apperr.Text(strOf(b["usageContext"]), "出场安排", 4000, false)
	if err != nil {
		return domain.Asset{}, err
	}
	// 对齐原版 store.mjs newAsset：角色默认三视图，其余默认单人图。
	layout := strOf(b["imageLayout"])
	if layout == "" {
		if kind == "character" {
			layout = "turnaround"
		} else {
			layout = "portrait"
		}
	}
	if layout != "portrait" && layout != "turnaround" {
		return domain.Asset{}, apperr.New("参考图版式无效")
	}
	if layout == "turnaround" && kind != "character" {
		return domain.Asset{}, apperr.New("参考图版式无效")
	}
	return domain.Asset{
		ID: newID(), Kind: kind, Name: name, Description: desc,
		VisualDescription: visual, UsageContext: usage,
		ImageLayout: layout,
		Image:       "", Versions: []domain.MediaRef{},
		CreatedAt: time.Now(), Source: "manual", Archived: false,
	}, nil
}

type assetCreateReq struct {
	Revision  int64  `json:"revision"`
	CopyID    string `json:"copyId"`
	EpisodeID string `json:"episodeId"`
	// 其余字段走 map 交给 newAsset
}

// Create POST /projects/:id/assets
func (h *AssetHandler) Create(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	revision := int64(numOr(raw["revision"], 0))
	episodeID := strOf(raw["episodeId"])
	copyID := strOf(raw["copyId"])

	var asset domain.Asset
	if copyID != "" {
		// 从全局库或任意项目复制（对齐原 store.library + list 合并查找）
		current, err := h.repo.GetOwned(c.Param("id"), middleware.UserID(c))
		if err != nil {
			apperr.Fail(c, err)
			return
		}
		found := false
		for i := range current.Assets {
			if current.Assets[i].ID == copyID {
				raw2 := mustMarshal(current.Assets[i])
				json.Unmarshal(raw2, &asset)
				found = true
				break
			}
		}
		if !found {
			// 资产中心把各项目资产也合并到全局列表；复制时先在当前用户的其它项目里找，
			// 否则列表里看得到、点「加入本集」却会误报来源不存在。
			var rows []model.Project
			if h.db != nil {
				_ = h.db.Where("owner_id = ? AND data LIKE ?", middleware.UserID(c), "%"+copyID+"%").
					Select("id").Find(&rows).Error
			}
			for _, row := range rows {
				other, getErr := h.repo.GetOwned(row.ID, middleware.UserID(c))
				if getErr != nil || other == nil {
					continue
				}
				for i := range other.Assets {
					if other.Assets[i].ID != copyID {
						continue
					}
					raw2 := mustMarshal(other.Assets[i])
					_ = json.Unmarshal(raw2, &asset)
					found = true
					break
				}
				if found {
					break
				}
			}
		}
		if !found {
			// 回退查全局素材库：资产中心新建的角色/场景/道具只存在 library 表里，
			// 任何项目都引用不到它们，等于「加不进剧本」。这里按 owner 校验后复制一份。
			var row model.Library
			if h.db == nil || h.db.Where("id = ? AND owner_id = ?", copyID, middleware.UserID(c)).First(&row).Error != nil {
				apperr.Fail(c, apperr.NotFound("来源资产不存在"))
				return
			}
			if err := json.Unmarshal([]byte(row.Data), &asset); err != nil {
				apperr.Fail(c, apperr.NotFound("来源资产已损坏"))
				return
			}
		}
		asset.ID = newID()
		asset.CreatedAt = time.Now()
		asset.Source = "copy"
	} else {
		var err error
		asset, err = newAsset(raw)
		if err != nil {
			apperr.Fail(c, err)
			return
		}
	}

	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), revision, func(p *domain.Project) error {
		if len(p.Assets) >= 200 {
			return apperr.New("每个项目最多 200 项资产")
		}
		p.Assets = append(p.Assets, asset)
		if episodeID != "" {
			e, err := episodeOf(p, episodeID)
			if err != nil {
				return err
			}
			e.AssetIDs = append(e.AssetIDs, asset.ID)
			e.ManualAssetIDs = append(e.ManualAssetIDs, asset.ID)
			e.AssetsConfirmed = false
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, p)
}

// Patch PATCH /projects/:id/assets/:aid —— 文本与媒体更新 + 确认态联动。
func (h *AssetHandler) Patch(c *gin.Context) {
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	var media struct {
		Image *string `json:"image"`
		Audio *string `json:"audio"`
	}
	json.Unmarshal(mustMarshal(raw), &media)
	// 接受远端绝对地址（前端拿到的就是 COS 地址），统一还原成 /media/xxx 再校验。
	if media.Image != nil && *media.Image != "" {
		*media.Image = normalizeMediaRef(*media.Image)
		if !mediaImageRe.MatchString(*media.Image) {
			apperr.Fail(c, apperr.New("素材格式无效"))
			return
		}
		if !mediaRefExists(*media.Image) {
			apperr.Fail(c, apperr.NotFound("素材不存在"))
			return
		}
	}
	if media.Audio != nil && *media.Audio != "" {
		*media.Audio = normalizeMediaRef(*media.Audio)
		if !mediaAudioRe.MatchString(*media.Audio) {
			apperr.Fail(c, apperr.New("素材格式无效"))
			return
		}
		if !mediaRefExists(*media.Audio) {
			apperr.Fail(c, apperr.NotFound("素材不存在"))
			return
		}
	}
	// 把还原后的规范键写回 raw：下面 UpdateOwned 是按 raw 原样落库的，
	// 不回写就会把 COS 绝对地址存进 DB（换域名即全量失效）。
	if media.Image != nil {
		raw["image"] = mustMarshal(*media.Image)
	}
	if media.Audio != nil {
		raw["audio"] = mustMarshal(*media.Audio)
	}

	revision := int64(0)
	if v, ok := raw["revision"]; ok {
		json.Unmarshal(v, &revision)
	}
	assetID := c.Param("aid")
	onlyAppearance := len(raw) == 3 && raw["appearanceAction"] != nil && raw["appearanceId"] != nil

	// 媒体字段的落点：前端在「形象选择」里选中哪套造型，上传的形象图就写到哪套。
	// 为空 / 等于主形象时按「改主图」处理（老前端只传 image 的语义）。
	var targetLookID string
	if v, ok := raw["imageAppearanceId"]; ok {
		var s string
		json.Unmarshal(v, &s)
		targetLookID = strings.TrimSpace(s)
	}
	var imagePatched, layoutPatched, promptPatched bool

	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), revision, func(p *domain.Project) error {
		a, err := assetOf(p, assetID)
		if err != nil {
			return err
		}
		before := assetConfirmationKey(a)
		if err := applyAssetAnnotations(a, raw["imageAnnotations"]); err != nil {
			return err
		}
		if v, ok := raw["sceneViews"]; ok {
			if string(v) == "null" || string(v) == "{}" {
				a.SceneViews = nil
			} else {
				var views map[string]any
				if err := json.Unmarshal(v, &views); err != nil {
					return apperr.New("场景多视角数据格式不正确")
				}
				a.SceneViews = views
			}
		}
		if v, ok := raw["name"]; ok {
			var s string
			json.Unmarshal(v, &s)
			t, err := apperr.Text(s, "资产名称", 120, true)
			if err != nil {
				return err
			}
			a.Name = t
		}
		if v, ok := raw["description"]; ok {
			var s string
			json.Unmarshal(v, &s)
			t, err := apperr.Text(s, "资产描述", 8000, true)
			if err != nil {
				return err
			}
			a.Description = t
		}
		if v, ok := raw["visualDescription"]; ok {
			var s string
			json.Unmarshal(v, &s)
			t, err := apperr.Text(s, "外形描述", 4000, false)
			if err != nil {
				return err
			}
			a.VisualDescription = t
		}
		if v, ok := raw["usageContext"]; ok {
			var s string
			json.Unmarshal(v, &s)
			t, err := apperr.Text(s, "出场安排", 4000, false)
			if err != nil {
				return err
			}
			a.UsageContext = t
		}
		if err := applyAssetProfile(a, raw); err != nil {
			return err
		}
		if v, ok := raw["imageLayout"]; ok {
			layoutPatched = true
			var s string
			json.Unmarshal(v, &s)
			if s == "" {
				s = "portrait"
			}
			if s != "portrait" && s != "turnaround" {
				return apperr.New("参考图版式无效")
			}
			a.ImageLayout = s
		}
		if v, ok := raw["image"]; ok {
			patched, err := applyAssetImagePatch(a, v, targetLookID)
			if err != nil {
				return err
			}
			imagePatched = patched
		}
		if v, ok := raw["archived"]; ok {
			var b bool
			json.Unmarshal(v, &b)
			a.Archived = b
		}
		if v, ok := raw["speechVoice"]; ok {
			if string(v) == "null" {
				a.SpeechVoice = nil
			} else {
				var sv map[string]any
				if err := json.Unmarshal(v, &sv); err != nil {
					return apperr.New("请选择配音音色")
				}
				voice, err := voiceSettings(sv)
				if err != nil {
					return err
				}
				// nil = 空 voiceId = 主动解绑，写 nil 表示「由视频模型自动配音」。
				a.SpeechVoice = voice
			}
		}
		if err := applySeedAudioVoicePatch(a, raw["seedAudioVoice"]); err != nil {
			return err
		}
		if v, ok := raw["audio"]; ok {
			if string(v) == "null" {
				a.Audio = ""
				a.AudioName = ""
			} else {
				var s string
				if err := json.Unmarshal(v, &s); err != nil {
					return apperr.New("素材格式无效")
				}
				a.Audio = s
			}
		}
		// —— 以下字段对齐 applyAssetPatch（全局库与项目资产共用语义），
		// 造型 / 版本 / 生图设置 / 声音样本，之前这里只写了 onlyAppearance 的
		// 判断却漏了实际处理，导致项目工作台的形象管理不生效。
		if v, ok := raw["voiceSample"]; ok {
			if err := applyAssetVoiceSample(a, v); err != nil {
				return err
			}
		}
		if v, ok := raw["imageStyle"]; ok {
			var s string
			json.Unmarshal(v, &s)
			a.ImageStyle, _ = apperr.Text(s, "画面风格", 100, false)
		}
		if v, ok := raw["imagePrompt"]; ok {
			promptPatched = true
			var s string
			json.Unmarshal(v, &s)
			a.ImagePrompt, _ = apperr.Text(s, "图片补充要求", 1600, false)
		}
		// 口音：角色专有。写在 description 里模型会当人物背景忽略，
		// 单独存成 accent 才能被提升成「必须照此念台词」的发音指令。
		if v, ok := raw["accent"]; ok {
			if a.Kind != "character" {
				return apperr.New("仅角色可以设置口音")
			}
			var s string
			json.Unmarshal(v, &s)
			a.Accent, _ = apperr.Text(s, "口音", 200, false)
		}
		if v, ok := raw["appearanceAction"]; ok {
			var action string
			json.Unmarshal(v, &action)
			if err := editAppearance(a, action, raw); err != nil {
				return err
			}
			// 删掉造型后，镜头里指向它的「换装选择」必须一起清掉。
			// 留着的话分镜图/视频提示词按 appearanceSelections 找造型找不到，
			// 会静默退回主形象，而界面上仍显示那套造型 —— 用户改完说不清哪步失效。
			if action == "delete" {
				var lookID string
				if iv, ok := raw["appearanceId"]; ok {
					json.Unmarshal(iv, &lookID)
				}
				clearAppearanceRefs(p, a.ID, strings.TrimSpace(lookID))
			}
		}
		if v, ok := raw["selectImage"]; ok {
			var idx float64
			if err := json.Unmarshal(v, &idx); err != nil || idx < 0 {
				return apperr.New("图片版本无效")
			}
			i := int(idx)
			if i >= len(a.Versions) {
				return apperr.New("图片版本不存在")
			}
			a.Image = a.Versions[i].URL
			// 形象图历史是主图的版本流：选版本只作用于主形象那套造型。
			if targetLookID == "" {
				targetLookID = mainLookIDOf(a)
			}
			imagePatched = true
		}
		if v, ok := raw["imageIndex"]; ok {
			var idx float64
			if err := json.Unmarshal(v, &idx); err != nil || idx < 0 {
				return apperr.New("图片版本无效")
			}
			i := int(idx)
			if i >= len(a.Versions) {
				return apperr.New("图片版本不存在")
			}
			if lv, ok := raw["imageLabel"]; ok {
				var s string
				json.Unmarshal(lv, &s)
				label, err := apperr.Text(s, "形象名称", 60, true)
				if err != nil {
					return err
				}
				a.Versions[i].Label = label
			}
		}
		// 只把**这次真的改过**的媒体字段固化进目标造型，然后让顶层恒等于主形象。
		// 旧实现无条件 syncAppearance(a) 会把顶层主图灌进「当前选中的造型」，
		// 用户在子形象上保存任意字段都会把子形象的图顶掉（2026-11-17 投诉）。
		if imagePatched || layoutPatched || promptPatched {
			syncAppearanceFields(a, targetLookID, imagePatched, layoutPatched, promptPatched)
		}
		mirrorMainAppearance(a)
		if onlyAppearance {
			return nil
		}
		if before == assetConfirmationKey(a) {
			return nil
		}
		for i := range p.Episodes {
			e := &p.Episodes[i]
			if contains(e.AssetIDs, a.ID) {
				if a.Archived {
					kept := make([]string, 0, len(e.AssetIDs))
					for _, id := range e.AssetIDs {
						if id != a.ID {
							kept = append(kept, id)
						}
					}
					e.AssetIDs = kept
				}
				e.AssetsConfirmed = false
				e.Export = nil
			}
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// clearAppearanceRefs 把镜头里指向已删造型的换装选择清掉（退回默认造型）。
//
// 只在项目内资产 PATCH 走 delete 时调用：资产库里没有镜头，天然不用清。
func clearAppearanceRefs(p *domain.Project, assetID, lookID string) {
	if p == nil || assetID == "" || lookID == "" {
		return
	}
	for ei := range p.Episodes {
		shots := p.Episodes[ei].Shots
		for si := range shots {
			sel := shots[si].AppearanceSelections
			if sel == nil || sel[assetID] != lookID {
				continue
			}
			delete(sel, assetID)
		}
	}
}

// assetConfirmationKey 对齐原 assetConfirmationKey：影响确认态的字段摘要。
func assetConfirmationKey(a *domain.Asset) string {
	b, _ := json.Marshal(map[string]any{
		"name": a.Name, "description": a.Description,
		"visualDescription": a.VisualDescription, "usageContext": a.UsageContext,
		// 资料/性格/标志都会进提示词，改了就等于换了个人设，必须打回未确认。
		"profile": a.Profile, "personality": a.Personality, "traits": a.Traits,
		"image": a.Image, "archived": a.Archived,
	})
	return string(b)
}

// voiceSettings 对齐 dubbing-core.js voiceSettings。
//
// 2026-11-19 起音色不再只是一对 {voiceId,speed}：AI 设计出来的嗓子 =
// 系统音色基底 + pitch（半音移调）+ 语速 + 两句说明。这个函数是**唯一**的
// 归一化入口（配音、渲染两边都调它），漏掉哪个键，那个键就会在落库时被
// 静默丢掉 —— 和 previewVideo 当初的毛病一模一样。
func applySeedAudioVoicePatch(a *domain.Asset, raw json.RawMessage) error {
	if raw == nil {
		return nil
	}
	var id string
	if a.Kind != "character" || json.Unmarshal(raw, &id) != nil {
		return apperr.New("请选择角色的 Seed-Audio 参考音色")
	}
	id = strings.TrimSpace(id)
	if id != "" && (len(id) > 160 || !provider.IsSeedAudioVoice(id)) {
		return apperr.New("Seed-Audio 参考音色须使用 speaker:// 或 file://")
	}
	a.SeedAudioVoice = id
	return nil
}

func voiceSettings(value map[string]any) (map[string]any, error) {
	if value == nil {
		return nil, apperr.New("请选择配音音色")
	}
	voiceID, _ := value["voiceId"].(string)
	voiceID = strings.TrimSpace(voiceID)
	// 空 voiceId = 用户主动「不绑定音色」。
	//
	// 这里**不能**报「请选择配音音色」：清空是合法操作。用户把音色从下拉里
	// 选回「不绑定」时，前端提交 {voiceId:"", speed:1}，旧实现会 400，
	// 结果「去掉音色」这个动作根本做不成 —— 于是角色永远绑着上一把嗓子，
	// 生成视频时永远走 TTS 替换，永远拿不到「视频模型自动配音」的效果。
	//
	// 返回 nil 表示解绑：调用方（library.go / asset.go）会把 SpeechVoice 写成 nil、
	// 配音行把 voiceOverride 写成 null，provider/videovoice.go::voiceBound 判为未绑定。
	if voiceID == "" {
		return nil, nil
	}
	if err := validVoiceID(voiceID); err != nil {
		return nil, err
	}
	speed := numOr(value["speed"], 1)
	if speed < 0.5 || speed > 2 {
		return nil, apperr.New("语速须在 0.5–2 之间")
	}
	out := map[string]any{"voiceId": voiceID, "speed": round3(speed)}
	if pitch := numOr(value["pitch"], 0); pitch != 0 {
		out["pitch"] = math.Round(clampNum(pitch, -12, 12))
	}
	if style := strings.TrimSpace(strOf(value["style"])); style != "" {
		out["style"] = clipText(style, 60)
	}
	if reason := strings.TrimSpace(strOf(value["reason"])); reason != "" {
		out["reason"] = clipText(reason, 120)
	}
	// voice 是 AI 按人物简介写出的「声音设定」原文。
	//
	// 必须存下来：它是这个角色嗓子的完整描述（沙哑/气声/语速/口音…），
	// 而 voiceId 只是当前 TTS 通道能合成出的最接近的基底。
	// 丢掉它，界面上就只剩一个音色 id，用户看不出 AI 到底怎么判断这个人，
	// 将来换成真正的声音设计模型也没有输入可用。
	if voice := strings.TrimSpace(strOf(value["voice"])); voice != "" {
		out["voice"] = clipText(voice, 120)
	}
	return out, nil
}

// validVoiceID 音色 id 的合法性。
//
// 不能再用 `^[-\w]{1,100}$`：内置音色库里的 id 长这样
// 「Chinese (Mandarin)_Warm_Girl」—— 带空格和括号。原来的正则会把它判成
// 非法，AI 挑得再准也存不进去。这里改成白名单字符集：字母数字、空格、
// 横线、下划线、括号、点。服务商那侧的 id 就是这么写的。
func validVoiceID(voiceID string) error {
	if voiceID == "" || len([]rune(voiceID)) > 100 {
		return apperr.New("请选择配音音色")
	}
	for _, ch := range voiceID {
		ok := ch == '-' || ch == '_' || ch == ' ' || ch == '.' ||
			ch == '(' || ch == ')' || ch == '（' || ch == '）' ||
			(ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		if !ok {
			return apperr.New("请选择配音音色")
		}
	}
	return nil
}

func clampNum(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clipText(s string, limit int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= limit {
		return string(r)
	}
	return string(r[:limit])
}

// Link POST /projects/:id/assets/:aid/link —— 加入本集。
func (h *AssetHandler) Link(c *gin.Context) {
	h.episodeAssetAction(c, "link")
}

// Remove POST /projects/:id/assets/:aid/remove —— 从本集移出。
func (h *AssetHandler) Remove(c *gin.Context) {
	h.episodeAssetAction(c, "remove")
}

// Restore POST /projects/:id/assets/:aid/restore —— 恢复到本集。
func (h *AssetHandler) Restore(c *gin.Context) {
	h.episodeAssetAction(c, "restore")
}

type episodeAssetReq struct {
	Revision  int64  `json:"revision"`
	EpisodeID string `json:"episodeId"`
}

func (h *AssetHandler) episodeAssetAction(c *gin.Context, action string) {
	var body episodeAssetReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	assetID := c.Param("aid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		e, err := episodeOf(p, body.EpisodeID)
		if err != nil {
			return err
		}
		if _, err := assetOf(p, assetID); err != nil {
			return err
		}
		switch action {
		case "link":
			if contains(e.AssetIDs, assetID) && contains(e.ManualAssetIDs, assetID) && !contains(e.RemovedAssetIDs, assetID) {
				return nil
			}
			if !contains(e.AssetIDs, assetID) {
				e.AssetIDs = append(e.AssetIDs, assetID)
			}
			if !contains(e.ManualAssetIDs, assetID) {
				e.ManualAssetIDs = append(e.ManualAssetIDs, assetID)
			}
			e.RemovedAssetIDs = filterOut(e.RemovedAssetIDs, assetID)
			e.AssetsConfirmed = false
		case "remove", "restore":
			kept := make([]string, 0, len(e.AssetIDs))
			for _, id := range e.AssetIDs {
				if id != assetID {
					kept = append(kept, id)
				}
			}
			e.AssetIDs = kept
			e.ManualAssetIDs = filterOut(e.ManualAssetIDs, assetID)
			if action == "remove" && !contains(e.RemovedAssetIDs, assetID) {
				e.RemovedAssetIDs = append(e.RemovedAssetIDs, assetID)
			}
			if action == "restore" {
				e.RemovedAssetIDs = filterOut(e.RemovedAssetIDs, assetID)
			}
			e.AssetsConfirmed = false
			e.Export = nil
		default:
			return apperr.NotFound("接口不存在")
		}
		return nil
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// Delete DELETE /projects/:id/assets/:aid —— 彻底删除项目内资产。
//
// 与 POST .../remove 的区别：remove 只是「从当前这一集移出」（资产还在、可恢复），
// delete 是把资产从整个项目里拿掉。两者在界面上是两颗不同的按钮，别复用同一个处理函数。
//
// 删除后项目整份 JSON 会被 revisions 表留档，所以用户能从「项目修订历史」恢复；
// 媒体文件本身不删（多个项目/全局库可能指向同一个 /media/xxx）。
func (h *AssetHandler) Delete(c *gin.Context) {
	var body struct {
		Revision int64 `json:"revision"`
	}
	// 请求体可空：DELETE 带 body 不是所有客户端都支持，revision 缺省为 0（不做乐观锁校验）。
	_ = c.ShouldBindJSON(&body)
	assetID := c.Param("aid")
	p, err := h.repo.UpdateOwned(c.Param("id"), middleware.UserID(c), body.Revision, func(p *domain.Project) error {
		return removeAssetFromProject(p, assetID)
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// removeAssetFromProject 从项目里移除一个资产，并把所有指向它的引用一并清理。
//
// 为什么必须清理干净：这些引用会原样进提示词或导出。留下悬空 id 的后果是
// 「资产已经删了，生成视频时提示词里还写着这个角色」「导出包里 references 指向不存在的资产」。
// 逐个落点：
//   - assets 本体、每集 assetIds / removedAssetIds
//   - 镜头 referenceAssetIds / assetIds / references / appearanceSelections
//   - 镜头配音里 speakerId（不清掉的话 dubLineVoice 会报「配音角色不存在」）
//   - 出场安排 staging 的 entries / speech、AI 识别快照 assetAssociations
//   - 画布上引用它的卡片与相关连线
//
// 受影响的分集一律打回「未确认」并清掉成片，避免拿旧确认态直接生成。
func removeAssetFromProject(p *domain.Project, assetID string) error {
	assetID = strings.TrimSpace(assetID)
	if assetID == "" {
		return apperr.New("请选择要删除的资产")
	}
	idx := -1
	for i := range p.Assets {
		if p.Assets[i].ID == assetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return apperr.NotFound("资产不存在")
	}
	p.Assets = append(p.Assets[:idx], p.Assets[idx+1:]...)

	pruneAssetFromCanvas(p, assetID)

	for ei := range p.Episodes {
		e := &p.Episodes[ei]
		e.ManualAssetIDs = filterOut(e.ManualAssetIDs, assetID)
		touched := false
		if contains(e.AssetIDs, assetID) {
			e.AssetIDs = filterOut(e.AssetIDs, assetID)
			touched = true
		}
		if contains(e.RemovedAssetIDs, assetID) {
			e.RemovedAssetIDs = filterOut(e.RemovedAssetIDs, assetID)
		}
		for si := range e.Shots {
			if pruneAssetFromShot(&e.Shots[si], assetID) {
				touched = true
			}
		}
		if touched {
			e.AssetsConfirmed = false
			e.Export = nil
		}
	}
	return nil
}

// pruneAssetFromCanvas 删掉画布上引用该资产的卡片，以及所有连到这些卡片的连线。
// 只删卡片不删连线会留下「连线指向不存在的卡片」，画布校验会直接报错。
func pruneAssetFromCanvas(p *domain.Project, assetID string) {
	if p.Canvas == nil {
		return
	}
	removed := map[string]bool{}
	kept := make([]domain.CanvasNode, 0, len(p.Canvas.Nodes))
	for _, n := range p.Canvas.Nodes {
		if n.Type == "asset" && n.Ref == assetID {
			removed[n.ID] = true
			continue
		}
		kept = append(kept, n)
	}
	if len(removed) == 0 {
		return
	}
	p.Canvas.Nodes = kept
	edges := make([]domain.CanvasEdge, 0, len(p.Canvas.Edges))
	for _, eg := range p.Canvas.Edges {
		if removed[eg.From] || removed[eg.To] {
			continue
		}
		edges = append(edges, eg)
	}
	p.Canvas.Edges = edges
}

// pruneAssetFromShot 清掉镜头里对某个资产的引用，返回是否真的改动过。
func pruneAssetFromShot(s *domain.Shot, assetID string) bool {
	touched := false
	if contains(s.AssetIDs, assetID) {
		s.AssetIDs = filterOut(s.AssetIDs, assetID)
		touched = true
	}
	if contains(s.ReferenceAssetIDs, assetID) {
		s.ReferenceAssetIDs = filterOut(s.ReferenceAssetIDs, assetID)
		touched = true
	}
	if contains(s.References, assetID) {
		s.References = filterOut(s.References, assetID)
	}
	if sel := s.AppearanceSelections; sel != nil {
		if _, ok := sel[assetID]; ok {
			delete(sel, assetID)
			touched = true
		}
	}
	// 出场安排：entries 是按资产分段的出场表，speech 是对白（speakerId 指向角色）。
	if st := s.Staging; st != nil {
		keptEntries := make([]domain.StagingEntry, 0, len(st.Entries))
		for _, en := range st.Entries {
			if en.AssetID == assetID {
				touched = true
				continue
			}
			keptEntries = append(keptEntries, en)
		}
		st.Entries = keptEntries
		keptSpeech := make([]domain.StagingCue, 0, len(st.Speech))
		for _, cue := range st.Speech {
			if cue.SpeakerID == assetID {
				touched = true
				cue.SpeakerID = ""
				cue.Speaker = ""
			}
			keptSpeech = append(keptSpeech, cue)
		}
		st.Speech = keptSpeech
	}
	// 镜头配音：删掉的角色如果还是某句台词的说话人，那这句既合成不了也校验不过，
	// 只能清空说话人（文本保留，退回旁白音色处理），并把整镜打回「需复核」。
	if dub, ok := s.Dubbing.(map[string]any); ok && dub != nil {
		if lines, ok := dub["lines"].([]any); ok {
			for _, l := range lines {
				lm, ok := l.(map[string]any)
				if !ok || lm == nil {
					continue
				}
				if sid, _ := lm["speakerId"].(string); sid == assetID {
					lm["speakerId"] = ""
					dub["needsReview"] = true
					touched = true
				}
			}
		}
	}
	// AI 识别快照：ids 里留着已删的资产，重新生成时会去找一个不存在的资产。
	if assoc, ok := s.AssetAssociations.(map[string]any); ok && assoc != nil {
		if ids, ok := assoc["ids"].([]any); ok {
			kept := make([]any, 0, len(ids))
			for _, id := range ids {
				if s, ok := id.(string); ok && s == assetID {
					touched = true
					continue
				}
				kept = append(kept, id)
			}
			assoc["ids"] = kept
		}
	}
	return touched
}

func filterOut(list []string, v string) []string {
	out := make([]string, 0, len(list))
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// assetMediaExists 检查媒体文件真实存在（共享 mediaDir）。
func assetMediaExists(url string) bool { return mediaFileExists(url) }
