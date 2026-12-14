package provider

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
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

// LoadSettings 读后台配置；表不存在或没记录时返回空 map（= 全用 .env）。
func LoadSettings(db *sql.DB) (SettingsData, int) {
	if db == nil {
		return SettingsData{}, 0
	}
	var raw string
	var rev int
	err := db.QueryRow("SELECT data,revision FROM provider_settings WHERE slot=?", settingsSlot).Scan(&raw, &rev)
	if err != nil {
		return SettingsData{}, 0
	}
	out := SettingsData{}
	if json.Unmarshal([]byte(raw), &out) != nil {
		return SettingsData{}, rev
	}
	return out, rev
}

// SaveSettings 写入后台配置（整份覆盖），revision+1 供前端判断是否被别人改过。
func SaveSettings(db *sql.DB, actor string, data SettingsData) (int, error) {
	if db == nil {
		return 0, apperr.New("数据库不可用")
	}
	normalized, err := NormalizeSettings(data)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return 0, apperr.New("模型配置序列化失败")
	}
	var rev int
	_ = db.QueryRow("SELECT revision FROM provider_settings WHERE slot=?", settingsSlot).Scan(&rev)
	next := rev + 1
	if _, err := db.Exec(`INSERT INTO provider_settings(slot,data,revision,updated_by,updated_at)
		VALUES(?,?,?,?,?)
		ON DUPLICATE KEY UPDATE data=VALUES(data),revision=VALUES(revision),
			updated_by=VALUES(updated_by),updated_at=VALUES(updated_at)`,
		settingsSlot, string(raw), next, actor, stampUTC()); err != nil {
		return 0, apperr.New("保存模型配置失败：" + err.Error())
	}
	return next, nil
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
	data := SettingsFromConfig(c)
	if _, err := SaveSettings(db, "bootstrap", data); err != nil {
		return err
	}
	log.Printf("[provider] 已把 .env 的模型/密钥写入数据库（provider_settings），后续以后台配置为准")
	return nil
}

// WarnSettingsMismatch 启动时对比「.env 兜底」与「数据库覆盖」的网关/模型是否打架。
func WarnSettingsMismatch(db *sql.DB, envCfg *Config) {
	if db == nil || envCfg == nil {
		return
	}
	data, rev := LoadSettings(db)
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
	return SettingsData{
		"text": map[string]any{
			"provider": c.TextProvider, "base": c.TextBase, "key": c.TextKey,
			"model": c.TextModel, "models": c.TextModels, "maxTokens": c.TextMaxTokens,
			"reasoningEffort": c.TextReasoningEffort, "timeoutSeconds": c.TextTimeout,
		},
		"image": map[string]any{
			"provider": c.ImageProvider, "base": c.ImageBase, "key": c.ImageKey,
			"model": c.ImageModel, "models": c.ImageModels, "size": c.ImageSize, "quality": c.ImageQuality,
		},
		"video": map[string]any{
			"provider": c.VideoProvider, "apiStyle": c.VideoAPIStyle, "base": c.VideoBase,
			"key": c.VideoKey, "model": c.VideoModel, "models": c.VideoModels,
			"resolution":     c.VideoResolution,
			"timeoutSeconds": c.VideoTimeout / 1000, "pollSeconds": c.VideoPollMs / 1000,
			"referenceEnabled": c.VideoReferenceEnabled,
		},
		"speech": map[string]any{
			"base": c.SpeechBase, "key": c.SpeechKey, "model": c.SpeechModel,
			"models": c.SpeechModels, "gatewayModel": c.SpeechGatewayModel, "voices": c.SpeechVoices,
		},
	}
}

// NormalizeSettings 校验并裁剪后台提交的结构：只保留已知字段，去掉首尾空白。
func NormalizeSettings(in SettingsData) (SettingsData, error) {
	out := SettingsData{}
	for _, kind := range []string{"text", "image", "video", "speech"} {
		raw, ok := in[kind]
		if !ok || raw == nil {
			continue
		}
		src, ok := raw.(map[string]any)
		if !ok {
			return nil, apperr.New("模型配置格式不正确（" + kind + "）")
		}
		sec := map[string]any{}
		for k, v := range src {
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
		if p, _ := sec["provider"].(string); p != "" {
			switch kind {
			case "text":
				if p != "compatible" && p != "deepseek" {
					return nil, apperr.New("文本接口类型只支持 compatible 或 deepseek")
				}
			case "image":
				if p != "compatible" && p != "seedream" {
					return nil, apperr.New("图片接口类型只支持 compatible 或 seedream")
				}
			}
		}
		out[kind] = sec
	}
	return out, nil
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

	if sec, ok := data["text"].(map[string]any); ok {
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
		c.ImageProvider = str(sec, "provider", c.ImageProvider)
		c.ImageBase = strings.TrimRight(str(sec, "base", c.ImageBase), "/")
		c.ImageKey = str(sec, "key", c.ImageKey)
		c.ImageModel = str(sec, "model", c.ImageModel)
		if models := list(sec, "models", nil); len(models) > 0 {
			c.ImageModels = models
		}
		c.ImageSize = str(sec, "size", c.ImageSize)
		c.ImageQuality, _ = sec["quality"].(string)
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
func SettingsView(c *Config, revision int) map[string]any {
	if c == nil {
		return map[string]any{}
	}
	data := SettingsFromConfig(c)
	// 密钥只回显打码值；前端提交时若仍是打码值（未改动）就保留原值。
	for _, kind := range []string{"text", "image", "video", "speech"} {
		if sec, ok := data[kind].(map[string]any); ok {
			key, _ := sec["key"].(string)
			sec["key"] = MaskKey(key)
			sec["keySet"] = key != ""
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
		"video": current.VideoKey, "speech": current.SpeechKey,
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
	return out
}

// TestText 用当前（或候选）文本配置发一次最小请求，验证地址/密钥/模型是否真的能用。
// 换模型的场景最怕「保存成功但一生成就 401/404」，这里让后台能当场验证。
func TestText(ctx context.Context, client *http.Client, cfg *Config) (map[string]any, error) {
	if cfg == nil {
		return nil, apperr.New("配置为空")
	}
	if cfg.TextBase == "" || cfg.TextKey == "" || cfg.TextModel == "" {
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
