package provider

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

// 模型 / 密钥的后台可配置化。
//
// 之前所有模型名和 API Key 都只能写在 .env 里：换模型 = 改文件 + 重启进程。
// 运营（非开发）拿到服务器也改不动，一次换模型要等人。
//
// 现在的分层：
//   .env        —— 兜底默认值（老部署保持兼容，读不到 DB 记录也能跑）
//   provider_settings（本文件）—— 后台改的就是这里，**DB 优先于 .env**
//   内存快照    —— provider.Runtime 持有的 *Config，保存后立即生效，不用重启
//
// 留空 = 回落 .env：这样「改错了想恢复」只要清空字段保存即可。

const settingsSlot = 1

// SettingsData 是 provider_settings.data 的 JSON 结构（按能力分组）。
type SettingsData map[string]any

func InitSettingsSchema(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS provider_settings(
		slot TINYINT NOT NULL PRIMARY KEY,
		data TEXT NOT NULL,
		revision INT NOT NULL DEFAULT 0,
		updated_by VARCHAR(64) NOT NULL DEFAULT '',
		updated_at VARCHAR(40) NOT NULL)`)
	return err
}

func stampUTC() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// LoadSettings distinguishes a missing row from database and JSON failures.
func LoadSettings(ctx context.Context, db *sql.DB) (SettingsData, int, error) {
	if db == nil {
		return nil, 0, errors.New("provider settings database unavailable")
	}
	var raw string
	var rev int
	err := db.QueryRowContext(ctx, "SELECT data,revision FROM provider_settings WHERE slot=?", settingsSlot).Scan(&raw, &rev)
	if err != nil {
		return nil, 0, err
	}
	out := SettingsData{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 || rev < 1 {
		return nil, 0, errors.New("invalid saved provider settings")
	}
	return out, rev, nil
}

// SaveSettings uses the revision read from the database to reject stale edits.
func SaveSettings(ctx context.Context, db *sql.DB, actor string, data SettingsData, expected int) (int, error) {
	if db == nil {
		return 0, apperr.New("数据库不可用")
	}
	normalized, err := NormalizeSettings(data)
	if err != nil {
		return 0, err
	}
	if specs := storedBeatAPIVideoSpecs(data); len(specs) > 0 {
		if section, ok := normalized["beatapi"].(map[string]any); ok {
			section["videoSpecs"] = specs
		}
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return 0, apperr.New("模型配置序列化失败")
	}
	result, err := db.ExecContext(ctx, `UPDATE provider_settings SET data=?, revision=revision+1, updated_by=?, updated_at=? WHERE slot=? AND revision=?`,
		string(raw), actor, stampUTC(), settingsSlot, expected)
	if err != nil {
		return 0, fmt.Errorf("save provider settings: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if rows != 1 {
		return 0, apperr.Conflict("模型配置已更新，请刷新页面后重新编辑；这次修改没有覆盖已保存的配置。")
	}
	return expected + 1, nil
}

// SeedSettings 首次启动时把 .env 的当前值落库，让后台一打开就有东西可编辑。
//
// 只在「表里还没有记录」时做一次：之后 DB 是唯一事实来源，
// 改 .env 不再影响线上（想回退可以清空字段或用后台改回去）。
func SeedSettings(db *sql.DB, c *Config) error {
	if db == nil || c == nil {
		return nil
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(1) FROM provider_settings WHERE slot=?", settingsSlot).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	raw, err := json.Marshal(SettingsFromConfig(c))
	if err != nil {
		return err
	}
	result, err := db.Exec(`INSERT INTO provider_settings (slot,data,revision,updated_by,updated_at) VALUES (?,?,1,'bootstrap',?) ON DUPLICATE KEY UPDATE slot=slot`, settingsSlot, string(raw), stampUTC())
	if err != nil {
		return err
	}
	if rows, err := result.RowsAffected(); err == nil && rows == 1 {
		log.Printf("[provider] 已初始化后台模型配置（provider_settings）")
	}
	return nil
}

// WarnSettingsMismatch 启动时对比「.env 兜底」与「数据库覆盖」的网关/模型是否打架。
func WarnSettingsMismatch(data SettingsData, rev int, envCfg *Config) {
	if envCfg == nil {
		return
	}
	if len(data) == 0 {
		return
	}
	check := func(kind string, envVal, dbVal string) {
		if envVal != "" && dbVal != "" && envVal != dbVal {
			log.Printf("[provider] ⚠ %s 配置不一致：.env=%q，数据库(provider_settings,rev=%d)=%q —— 以数据库为准；若想改回 .env 的值，请在后台「模型与密钥」改，或清空该字段保存", kind, envVal, rev, dbVal)
		}
	}
	from := func(sec any, key string) string {
		m, _ := sec.(map[string]any)
		if m == nil {
			return ""
		}
		s, _ := m[key].(string)
		return strings.TrimRight(s, "/")
	}
	check("视频网关", strings.TrimRight(envCfg.VideoBase, "/"), from(data["video"], "base"))
	check("视频接口格式", normalizeVideoAPIStyle(envCfg.VideoAPIStyle), normalizeVideoAPIStyle(from(data["video"], "apiStyle")))
	check("配音网关", strings.TrimRight(envCfg.SpeechBase, "/"), from(data["speech"], "base"))
	check("文本模型", envCfg.TextModel, from(data["text"], "model"))
	check("视频模型", envCfg.VideoModel, from(data["video"], "model"))
	check("配音模型", envCfg.SpeechModel, from(data["speech"], "model"))

	// 视频模型白名单单独比：只比 VideoModel 会漏掉最典型的一种情况——
	// 主模型没动，但 .env 的 VIDEO_MODELS 加了新模型，库里还是旧清单，
	// 于是前端下拉里根本没有新模型。现象是「改了 .env 重启了却没变化」，
	// 从单个模型名上完全看不出问题。
	envList := envCfg.VideoModels
	dbList := []string{}
	if sec, ok := data["video"].(map[string]any); ok {
		if v, ok := sec["models"].([]string); ok {
			dbList = v
		} else if v, ok := sec["models"].([]any); ok {
			for _, it := range v {
				if s, ok := it.(string); ok && s != "" {
					dbList = append(dbList, s)
				}
			}
		}
	}
	if len(envList) > 0 && len(dbList) > 0 {
		missing := []string{}
		has := map[string]bool{}
		for _, m := range dbList {
			has[m] = true
		}
		for _, m := range envList {
			if !has[m] {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 {
			log.Printf("[provider] ⚠ 视频模型清单不一致：.env 里有 %s 但数据库(rev=%d)没有 —— 以数据库为准，前端下拉不会出现这些模型；请在后台「模型与密钥 → 视频模型」补上", strings.Join(missing, "、"), rev)
		}
	}
}

// SettingsFromConfig 把当前配置转成可编辑结构。
func SettingsFromConfig(c *Config) SettingsData {
	if c == nil {
		return SettingsData{}
	}
	data := SettingsData{
		"beatapi":      map[string]any{"key": c.BeatAPIKey},
		"storyModels":  workspaceModelsMap(c.WorkspaceModels["story"]),
		"canvasModels": workspaceModelsMap(c.WorkspaceModels["canvas"]),
		"text": map[string]any{
			"provider": c.TextProvider, "base": c.TextBase, "key": c.TextKey,
			"model": c.TextModel, "models": c.TextModels, "maxTokens": c.TextMaxTokens,
			"reasoningEffort": c.TextReasoningEffort, "timeoutSeconds": c.TextTimeout,
		},
		"image": map[string]any{
			"provider": c.ImageProvider, "base": c.ImageBase, "key": c.ImageKey,
			"model": c.ImageModel, "models": c.ImageModels, "size": c.ImageSize, "quality": c.ImageQuality,
			"canvasElementEditModel": c.CanvasElementEditModel, "canvasAngleImageModel": c.CanvasAngleImageModel,
			"timeoutSeconds": imageTimeoutOrDefault(c.ImageTimeoutSeconds), "modelTimeouts": normalizeImageModelTimeouts(c.ImageModelTimeouts),
		},
		"video": map[string]any{
			"provider": c.VideoProvider, "apiStyle": c.VideoAPIStyle, "base": c.VideoBase,
			"key": c.VideoKey, "model": c.VideoModel, "models": c.VideoModels,
			"capabilities":   c.VideoCapabilities,
			"endpoints":      VideoEndpointsSettings(c.VideoModelEndpoints),
			"platforms":      platformSettingsMap(c.VideoPlatforms, false),
			"resolution":     c.VideoResolution,
			"timeoutSeconds": c.VideoTimeout / 1000, "pollSeconds": c.VideoPollMs / 1000,
			"referenceEnabled": c.VideoReferenceEnabled,
		},
		"speech": map[string]any{
			"provider": c.SpeechProvider, "base": c.SpeechBase, "key": c.SpeechKey, "model": c.SpeechModel,
			"models": c.SpeechModels, "gatewayModel": c.SpeechGatewayModel, "voices": c.SpeechVoices,
			"voiceNames":    c.SpeechVoiceNames,
			"seedAudioBase": c.SeedAudioBase, "seedAudioKey": c.SeedAudioKey,
		},
	}
	for _, kind := range []string{"text", "image", "speech"} {
		section := data[kind].(map[string]any)
		routes := c.ModelRoutes[kind]
		section["platforms"] = platformSettingsMap(routes.Platforms, false)
		bindings := map[string]string{}
		maps.Copy(bindings, routes.Bindings)
		section["bindings"] = bindings
	}
	return data
}

// NormalizeSettings 校验并裁剪后台提交的结构：只保留已知字段，去掉首尾空白。
func NormalizeSettings(in SettingsData) (SettingsData, error) {
	out := SettingsData{}
	for _, kind := range []string{"text", "image", "video", "speech", "beatapi"} {
		raw, ok := in[kind]
		if !ok || raw == nil {
			continue
		}
		src, ok := raw.(map[string]any)
		if !ok {
			return nil, apperr.New("模型配置格式不正确（" + kind + "）")
		}
		if kind == "beatapi" {
			key := strings.TrimSpace(strOf(src["key"]))
			if len(key) > 255 || strings.ContainsAny(key, "\r\n\t ") {
				return nil, apperr.New("BeatAPI 密钥格式不正确")
			}
			out[kind] = map[string]any{"key": key}
			continue
		}
		sec := map[string]any{}
		if kind == "speech" {
			if base := strings.TrimSpace(strOf(src["seedAudioBase"])); base != "" && !validBase(base) {
				return nil, apperr.New("Seed-Audio 接口地址必须是有效的 HTTP 或 HTTPS 地址")
			}
		}
		for k, v := range src {
			if kind == "speech" && k == "voiceNames" {
				sec[k] = sectionAliases(map[string]any{"aliases": v})
				continue
			}
			if kind == "image" && k == "modelTimeouts" {
				sec[k] = normalizeImageModelTimeouts(v)
				continue
			}
			if kind == "video" && k == "platforms" {
				platforms, err := normalizedVideoPlatforms(v)
				if err != nil {
					return nil, err
				}
				sec[k] = platforms
				continue
			}
			if kind != "video" && k == "platforms" {
				catalog := platformCatalog(kind)
				platforms, err := normalizePlatformSettings(v, func(id string) string { return catalog[id].label })
				if err != nil {
					return nil, err
				}
				sec[k] = platforms
				continue
			}
			if kind != "video" && k == "bindings" {
				bindings, err := normalizeModelBindings(kind, v)
				if err != nil {
					return nil, err
				}
				sec[k] = bindings
				continue
			}
			if kind == "video" && k == "endpoints" {
				endpoints := VideoEndpointsSettings(NormalizeVideoEndpoints(v))
				raw, _ := v.(map[string]any)
				for _, item := range endpoints {
					fields := item.(map[string]any)
					if base := strOf(fields["base"]); base != "" && !validBase(base) {
						return nil, apperr.New("视频模型独立接口地址必须以 http:// 或 https:// 开头，且不能带账号或查询参数")
					}
				}
				// Preserve explicit key clears on retained rows. An entirely blank
				// row is removed, and an omitted key on a retained row is unchanged.
				for model, item := range raw {
					fields, _ := endpoints[strings.TrimSpace(model)].(map[string]any)
					submitted, _ := item.(map[string]any)
					if rawPlatform := submitted["platform"]; rawPlatform != nil {
						id, ok := rawPlatform.(string)
						id = strings.TrimSpace(id)
						if !ok || (id != "" && !KnownVideoPlatform(id)) {
							return nil, apperr.New("视频模型绑定的平台不存在")
						}
					}
					if key, present := submitted["key"]; fields != nil && present && strings.TrimSpace(strOf(key)) == "" {
						fields["key"] = ""
					}
				}
				sec[k] = endpoints
				continue
			}
			switch x := v.(type) {
			case string:
				sec[k] = strings.TrimSpace(x)
			case bool:
				sec[k] = x
			case float64:
				sec[k] = int(x)
			case int:
				sec[k] = x
			case []any:
				var list []string
				for _, item := range x {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						list = append(list, strings.TrimSpace(s))
					}
				}
				sec[k] = list
			case []string:
				var list []string
				for _, item := range x {
					if item = strings.TrimSpace(item); item != "" {
						list = append(list, item)
					}
				}
				sec[k] = list
			case map[string]string:
				// SaveSettings 会再 NormalizeSettings 一次；第一次清洗后的 aliases
				// 已经是 map[string]string，第二遍必须原样保留，否则保存时被丢掉。
				if k == "aliases" {
					sec[k] = x
				}
			case map[string]VideoCapability:
				if k == "capabilities" {
					sec[k] = x
				}
			case map[string]any:
				// 对象字段目前有两种：
				//   aliases      —— 模型 ID -> 前端显示名，只影响展示；
				//   capabilities —— 模型 ID -> 视频能力，参与后端校验和 /config。
				// 其它未知对象一律丢弃，避免脏数据落库。
				switch k {
				case "aliases":
					aliases := map[string]string{}
					for model, rawAlias := range x {
						model = strings.TrimSpace(model)
						alias, ok := rawAlias.(string)
						if !ok {
							continue
						}
						alias = strings.TrimSpace(alias)
						if model == "" || alias == "" || len([]rune(model)) > 120 {
							continue
						}
						if runes := []rune(alias); len(runes) > 40 {
							alias = string(runes[:40])
						}
						aliases[model] = alias
					}
					sec[k] = aliases
				case "capabilities":
					sec[k] = NormalizeVideoCapabilities(x)
				}
			case nil:
				sec[k] = ""
			default:
				// 其他类型一律忽略，避免脏数据落库
			}
		}
		// 地址合法性：留空表示回落 .env，非空必须是 http(s)。
		if base, _ := sec["base"].(string); base != "" && !validBase(base) {
			return nil, apperr.New("接口地址必须以 http:// 或 https:// 开头，且不能带账号或查询参数")
		}
		if kind == "video" {
			if style, ok := sec["apiStyle"].(string); ok && style != "" {
				sec["apiStyle"] = normalizeVideoAPIStyle(style)
			}
		}
		if p, _ := sec["provider"].(string); p != "" && p != BeatAPIProvider {
			switch kind {
			case "text":
				if p != "compatible" && p != "deepseek" {
					return nil, apperr.New("文本接口类型只支持 compatible 或 deepseek")
				}
			case "image":
				if p != "compatible" && p != "seedream" {
					return nil, apperr.New("图片接口类型只支持 compatible 或 seedream")
				}
			case "speech":
				return nil, apperr.New("配音接口类型无效")
			}
		}
		out[kind] = sec
	}
	for _, scope := range []string{"storyModels", "canvasModels"} {
		if raw, ok := in[scope]; ok {
			policies, err := parseWorkspaceModels(raw)
			if err != nil {
				return nil, err
			}
			out[scope] = workspaceModelsMap(policies)
		}
	}
	return out, nil
}

// sectionAliases 从某个能力段里取「模型 ID -> 显示名」。
// NormalizeSettings 存的是 map[string]string；从数据库读回来是 map[string]any，
// 两种都要兼容。
func sectionAliases(sec map[string]any) map[string]string {
	out := map[string]string{}
	if sec == nil {
		return out
	}
	switch raw := sec["aliases"].(type) {
	case map[string]string:
		for model, alias := range raw {
			if model = strings.TrimSpace(model); model != "" {
				if alias = strings.TrimSpace(alias); alias != "" {
					out[model] = alias
				}
			}
		}
	case map[string]any:
		for model, value := range raw {
			model = strings.TrimSpace(model)
			alias, ok := value.(string)
			if !ok || model == "" {
				continue
			}
			if alias = strings.TrimSpace(alias); alias != "" {
				out[model] = alias
			}
		}
	}
	return out
}

// AliasMap 把各类别的别名铺平成 "text:model" / "video:model" -> 显示名。
// 前端和小程序只需要一张扁平表，避免在端上再拆两层对象。
func AliasMap(data SettingsData) map[string]string {
	out := map[string]string{}
	for _, kind := range []string{"text", "image", "video", "speech"} {
		sec, _ := data[kind].(map[string]any)
		for model, alias := range sectionAliases(sec) {
			out[kind+":"+model] = alias
		}
	}
	return out
}

// ApplySettings 把后台配置覆盖到一份 .env 派生出来的 Config 上。
//
// 只覆盖非空值：留空 = 用 .env 的默认值。传进来的 c 必须是**新的**副本
// （LoadConfig 出来的），不要拿正在被读的运行时快照就地改。
func ApplySettings(c *Config, data SettingsData) {
	if c == nil || len(data) == 0 {
		return
	}
	str := func(sec map[string]any, key, old string) string {
		if v, ok := sec[key].(string); ok && v != "" {
			return v
		}
		return old
	}
	num := func(sec map[string]any, key string, old int) int {
		switch v := sec[key].(type) {
		case int:
			if v > 0 {
				return v
			}
		case float64:
			if v > 0 {
				return int(v)
			}
		}
		return old
	}
	list := func(sec map[string]any, key string, old []string) []string {
		if v, ok := sec[key].([]string); ok && len(v) > 0 {
			return v
		}
		if v, ok := sec[key].([]any); ok && len(v) > 0 {
			out := []string{}
			for _, it := range v {
				if s, ok := it.(string); ok && s != "" {
					out = append(out, s)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		return old
	}

	if sec, ok := data["beatapi"].(map[string]any); ok {
		c.BeatAPIKey = str(sec, "key", "")
		c.beatAPIVideoSpecs = storedBeatAPIVideoSpecs(data)
	}
	if sec, ok := data["text"].(map[string]any); ok {
		c.readModelRoutes("text", sec)
		c.TextProvider = str(sec, "provider", c.TextProvider)
		c.TextBase = strings.TrimRight(str(sec, "base", c.TextBase), "/")
		c.TextKey = str(sec, "key", c.TextKey)
		c.TextModel = str(sec, "model", c.TextModel)
		if models := list(sec, "models", nil); len(models) > 0 {
			c.TextModels = models
		}
		c.TextMaxTokens = num(sec, "maxTokens", c.TextMaxTokens)
		if v, ok := sec["reasoningEffort"].(string); ok {
			// "auto" 是合法值（=不传参数），空串也合法（=默认 none），所以直接覆盖。
			c.TextReasoningEffort = v
		}
		c.TextTimeout = num(sec, "timeoutSeconds", c.TextTimeout)
	}
	if sec, ok := data["image"].(map[string]any); ok {
		c.readModelRoutes("image", sec)
		c.ImageProvider = str(sec, "provider", c.ImageProvider)
		c.ImageBase = strings.TrimRight(str(sec, "base", c.ImageBase), "/")
		c.ImageKey = str(sec, "key", c.ImageKey)
		c.ImageModel = str(sec, "model", c.ImageModel)
		if models := list(sec, "models", nil); len(models) > 0 {
			c.ImageModels = models
		}
		c.ImageSize = str(sec, "size", c.ImageSize)
		c.ImageQuality, _ = sec["quality"].(string)
		c.ImageTimeoutSeconds = imageTimeoutOrDefault(num(sec, "timeoutSeconds", c.ImageTimeoutSeconds))
		if raw, ok := sec["modelTimeouts"]; ok {
			c.ImageModelTimeouts = normalizeImageModelTimeouts(raw)
		}
		if c.ImageProvider == BeatAPIProvider {
			models := make([]string, 0, len(c.ImageModels))
			for _, model := range c.ImageModels {
				if _, ok := beatAPIImages[model]; ok || c.ModelRoutes["image"].Bindings[model] != "" {
					models = append(models, model)
				}
			}
			c.ImageModels = models
		}
		c.CanvasElementEditModel = str(sec, "canvasElementEditModel", "")
		c.CanvasAngleImageModel = str(sec, "canvasAngleImageModel", "")
	}
	if sec, ok := data["video"].(map[string]any); ok {
		c.VideoProvider = str(sec, "provider", c.VideoProvider)
		c.VideoAPIStyle = normalizeVideoAPIStyle(str(sec, "apiStyle", c.VideoAPIStyle))
		c.VideoBase = strings.TrimRight(str(sec, "base", c.VideoBase), "/")
		c.VideoKey = str(sec, "key", c.VideoKey)
		c.VideoModel = str(sec, "model", c.VideoModel)
		c.VideoResolution = str(sec, "resolution", c.VideoResolution)
		if models := list(sec, "models", nil); len(models) > 0 {
			c.VideoModels = availableVideoModels(models)
		}
		if raw, ok := sec["capabilities"]; ok {
			c.VideoCapabilities = ParseVideoCapabilities(raw)
		}
		if raw, ok := sec["endpoints"]; ok {
			c.VideoModelEndpoints = NormalizeVideoEndpoints(raw)
		}
		c.VideoPlatforms = readVideoPlatforms(sec)
		if v := num(sec, "timeoutSeconds", 0); v > 0 {
			c.VideoTimeout = v * 1000
		}
		if v := num(sec, "pollSeconds", 0); v > 0 {
			c.VideoPollMs = v * 1000
		}
		if v, ok := sec["referenceEnabled"].(bool); ok {
			c.VideoReferenceEnabled = v
		}
	}
	if sec, ok := data["speech"].(map[string]any); ok {
		c.readModelRoutes("speech", sec)
		c.SpeechProvider = strOf(sec["provider"])
		c.SpeechBase = strings.TrimRight(str(sec, "base", c.SpeechBase), "/")
		c.SpeechKey = str(sec, "key", c.SpeechKey)
		c.SpeechModel = str(sec, "model", c.SpeechModel)
		if models := list(sec, "models", nil); len(models) > 0 {
			c.SpeechModels = models
		}
		if v, ok := sec["gatewayModel"].(string); ok {
			c.SpeechGatewayModel = v
		}
		// 后台保存后同样要把内置库补回去，否则运营一改音色，
		// AI 选出来的那批就又变成「未配置」。
		c.SpeechVoices = MergeCatalogVoices(list(sec, "voices", c.SpeechVoices))
		c.savedSpeechVoices = c.SpeechVoices
		if names, present := sec["voiceNames"]; present {
			c.SpeechVoiceNames = sectionAliases(map[string]any{"aliases": names})
		}
		c.SeedAudioBase = str(sec, "seedAudioBase", c.SeedAudioBase)
		c.SeedAudioKey = str(sec, "seedAudioKey", c.SeedAudioKey)
		if c.SpeechProvider == BeatAPIProvider {
			c.SpeechVoices = beatAPISpeechVoices(list(sec, "voices", nil))
			models := []string{beatAPISpeechModel}
			for _, model := range c.SpeechModels {
				if c.ModelRoutes["speech"].Bindings[model] != "" && !slices.Contains(models, model) {
					models = append(models, model)
				}
			}
			c.SpeechModels = models
		}
	}
	for _, scope := range []string{"story", "canvas"} {
		if raw, ok := data[scope+"Models"]; ok {
			if policies, err := parseWorkspaceModels(raw); err == nil {
				c.WorkspaceModels = maps.Clone(c.WorkspaceModels)
				if c.WorkspaceModels == nil {
					c.WorkspaceModels = map[string]map[string]WorkspaceModelPolicy{}
				}
				c.WorkspaceModels[scope] = policies
			}
		}
	}
}

// MaskKey 只露头尾，避免把整串密钥回传到浏览器。
func MaskKey(key string) string {
	if key == "" {
		return ""
	}
	r := []rune(key)
	if len(r) <= 10 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:6]) + "…" + string(r[len(r)-4:])
}

// SettingsView 给后台看的视图：当前**生效**的值 + 打码后的密钥 + 就绪状态。
func SettingsView(c *Config, revision int, overrides ...SettingsData) map[string]any {
	if c == nil {
		return map[string]any{}
	}
	data := SettingsFromConfig(c)
	data["beatapi"] = map[string]any{"keySet": c.BeatAPIKey != ""}
	// 密钥只回显打码值；前端提交时若仍是打码值（未改动）就保留原值。
	for _, kind := range []string{"text", "image", "video", "speech"} {
		if sec, ok := data[kind].(map[string]any); ok {
			key, _ := sec["key"].(string)
			sec["key"] = MaskKey(key)
			sec["keySet"] = key != ""
			if kind == "speech" {
				delete(sec, "seedAudioBase")
				delete(sec, "seedAudioKey")
				delete(sec, "voiceNames")
				sec["voiceLabels"] = c.SpeechVoiceLabels()
				sec["seedAudioVoices"] = c.SeedAudioVoiceIDs()
			}
			// aliases 不存在于 Config 里，只能从数据库覆盖项回显给后台编辑。
			aliases := map[string]string{}
			if len(overrides) > 0 {
				if src, ok := overrides[0][kind].(map[string]any); ok {
					aliases = sectionAliases(src)
				}
			}
			sec["aliases"] = aliases
			if kind != "video" {
				sec["platforms"] = c.modelPlatformView(kind)
				routes := map[string]string{}
				for _, id := range append([]string{strOf(sec["model"])}, stringsOfAny(sec["models"])...) {
					if id != "" {
						routes[id] = c.ModelPlatformFor(kind, id)
					}
				}
				sec["modelPlatforms"] = routes
			}
			if kind == "video" {
				// 按模型绑定的服务配置：密钥同样只回显打码值。
				sec["endpoints"] = MaskedVideoEndpoints(c.VideoModelEndpoints)
				sec["platforms"] = c.videoPlatformView()
				routes := map[string]string{}
				for _, id := range append([]string{c.VideoModel}, c.VideoModels...) {
					if id != "" {
						routes[id] = c.VideoPlatformFor(id)
					}
				}
				sec["modelPlatforms"] = routes
				// 后台要编辑的是「最终生效能力」，所以把默认值和覆盖值合并后回显，
				// 避免运营看到空表单、保存时又把默认能力清掉。
				effective := map[string]VideoCapability{}
				models := append([]string{c.VideoModel}, c.VideoModels...)
				for model := range c.VideoModelEndpoints {
					models = append(models, model)
				}
				for _, model := range models {
					if model != "" {
						effective[model] = c.VideoModelCapability(model)
					}
				}
				if len(overrides) > 0 {
					if src, ok := overrides[0]["video"].(map[string]any); ok {
						for model, capability := range ParseVideoCapabilities(src["capabilities"]) {
							if c.ForVideoModel(model).VideoProvider == BeatAPIProvider {
								continue
							}
							base, exists := effective[model]
							if !exists {
								base = c.VideoModelCapability(model)
							}
							effective[model] = base.Overlay(capability)
						}
					}
				}
				sec["capabilities"] = effective
			}
		}
	}
	return map[string]any{
		"revision": revision,
		"data":     data,
		"status": map[string]any{
			"mode":    c.Mode,
			"text":    map[string]any{"ready": c.TextReady(), "issues": c.TextIssues()},
			"image":   map[string]any{"ready": c.ImageReady(), "issues": c.ImageIssues()},
			"video":   map[string]any{"ready": c.VideoReady(), "issues": c.VideoIssues()},
			"speech":  map[string]any{"ready": c.SpeechReady(), "issues": c.SpeechIssues()},
			"asr":     map[string]any{"ready": c.AsrReady()},
			"current": map[string]any{"textModel": c.TextModel, "imageModel": c.ImageModel, "videoModel": c.VideoModel, "speechModel": c.SpeechModel},
		},
	}
}

// MergeMaskedKeys 处理「前端原样回传打码后的密钥」：值等于打码值或为空字符串时，
// 保留数据库里已存的真实密钥，避免用户只是改模型却把密钥清空。
func MergeMaskedKeys(incoming SettingsData, current *Config) SettingsData {
	out := SettingsData{}
	for k, v := range incoming {
		out[k] = v
	}
	if current == nil {
		return out
	}
	real := map[string]string{
		"text": current.TextKey, "image": current.ImageKey,
		"video": current.VideoKey, "speech": current.SpeechKey, "beatapi": current.BeatAPIKey,
	}
	for kind, key := range real {
		sec, ok := out[kind].(map[string]any)
		if !ok {
			continue
		}
		v, _ := sec["key"].(string)
		if v == "" || v == MaskKey(key) || strings.Contains(v, "…") {
			sec["key"] = key
		}
	}
	if speech, ok := out["speech"].(map[string]any); ok {
		key := strOf(speech["seedAudioKey"])
		if key == "" || key == MaskKey(current.SeedAudioKey) {
			speech["seedAudioKey"] = current.SeedAudioKey
		}
	}
	// 单模型密钥：省略或回传原打码值表示不改，显式留空表示沿用全局密钥。
	if sec, ok := out["video"].(map[string]any); ok {
		if endpoints, ok := sec["endpoints"].(map[string]any); ok {
			for model, item := range endpoints {
				fields, _ := item.(map[string]any)
				if fields == nil {
					continue
				}
				currentEndpoint, exists := current.VideoEndpointFor(model)
				if !exists || currentEndpoint.Key == "" {
					continue
				}
				v, submitted := fields["key"]
				if !submitted || strOf(v) == MaskKey(currentEndpoint.Key) {
					fields["key"] = currentEndpoint.Key
				}
			}
			sec["endpoints"] = endpoints
		}
	}
	return out
}

// TestText 用当前（或候选）文本配置发一次最小请求，验证地址/密钥/模型是否真的能用。
// 换模型的场景最怕「保存成功但一生成就 401/404」，这里让后台能当场验证。
func TestText(ctx context.Context, client *http.Client, cfg *Config) (map[string]any, error) {
	if cfg == nil {
		return nil, apperr.New("配置为空")
	}
	base, key := cfg.TextEndpoint()
	if base == "" || key == "" || cfg.TextModel == "" {
		return nil, apperr.WithStatus(400, "文本接口地址、密钥、模型都要填")
	}
	c := *cfg
	c.TextTimeout = 45
	if client == nil {
		client = HTTPClient
	}
	body := map[string]any{
		"model":      c.TextModel,
		"stream":     false,
		"max_tokens": 64,
		"messages": []map[string]any{
			{"role": "user", "content": "只回复两个字：可用"},
		},
	}
	// 和主力生成走同一套「关思考」参数：不关的话 glm/deepseek 的 reasoning
	// 会把这点 token 吃光，回一个空 content，看起来像"配置错了"。
	ApplyReasoningOff(body, &c, false)
	started := time.Now()
	resp, err := RequestChatCompletions(ctx, client, &c, body)
	if err != nil {
		return nil, apperr.New("调用失败：" + err.Error())
	}
	text := ""
	finish := ""
	if choices, ok := resp["choices"].([]any); ok && len(choices) > 0 {
		ch, _ := choices[0].(map[string]any)
		finish, _ = ch["finish_reason"].(string)
		if m, ok := ch["message"].(map[string]any); ok {
			text, _ = m["content"].(string)
		}
	}
	out := map[string]any{
		"ok": true, "model": c.TextModel, "reply": strings.TrimSpace(text),
		"finishReason": finish, "elapsedMs": time.Since(started).Milliseconds(),
	}
	if strings.TrimSpace(text) == "" {
		// 连接/鉴权/模型名都是通的，只是没吐正文 —— 通常是被截断或模型返回了空。
		// 明确说清楚，不要让运营以为"密钥没生效"。
		out["note"] = "接口连通、鉴权通过，但模型没有返回正文（finishReason=" + finish + "），可先保存后试生成"
	}
	return out, nil
}

// ParseIntOr 便于把表单里的字符串数字转成 int（前端有时直接传 string）。
func ParseIntOr(v any, def int) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n
		}
	}
	return def
}
