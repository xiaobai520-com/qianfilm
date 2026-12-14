// Package drama 封装「小影 API」红果短剧（hongguoduanju.com）的数据源。
//
// 为什么要走服务端代理，而不是前端直接 fetch：
//  1. 该接口虽然 CORS 允许 *，但 play 返回的直链带**限时令牌**（默认 2 小时），
//     前端缓存下来很容易过期；由后端统一取、统一控制新鲜度更稳。
//  2. 上游是第三方站点，随时可能换域名/加签名/限流。走一层代理，
//     换地址只改 env（DRAMA_API_BASE_URL），不用重新发前端包。
//  3. 后面的「拿短剧当素材导入项目」也需要服务端能取，前端拿不到那个能力。
//
// 该服务当前标注为 No Signature（免签名），所以这里不带任何鉴权头；
// 一旦上游开始要 project signature，在 do() 里加 header 即可，其它代码无需改动。
package drama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Envelope 是上游统一信封：{code,msg,data}。
// 注意成功判定是 code==10000，不是 HTTP 状态码 —— 上游参数错误也回 200。
type Envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// 上游业务码
const (
	codeOK            = 10000
	codeParamMissing  = 20001
	codeParamInvalid  = 20003
	codeExternalFail  = 50001
	defaultAPIVersion = "v1"
)

// ErrDisabled 表示未配置数据源地址，接口应回 503 而不是 500。
var ErrDisabled = errors.New("短剧数据源未配置")

// Client 短剧数据源客户端。零值不可用，用 New 构造。
type Client struct {
	base  string       // 形如 https://www.xiaoyingapi.com/api/dramas/hongguo
	http  *http.Client // 目录类请求（分类/列表/详情），响应快
	play  *http.Client // 播放地址请求：上游要先解密/转码，实测能到 30s+
	cache *Cache       // 进程内 TTL 缓存（nil 安全）
	index *Index       // 本地剧集索引，给上游搜索失效时兜底（nil 安全）
	// warming 防止多个请求同时触发预热（预热要打十几次上游，不能并发做）
	warmMu   sync.Mutex
	warming  bool
	warmDone bool
}

// New 构造客户端。baseURL 允许写成整站根地址或只写到 /api/dramas，
// 这里统一补齐到 /api/dramas/hongguo，省得运维记路径。
func New(baseURL string) *Client {
	return &Client{
		base:  normalizeBase(baseURL),
		http:  &http.Client{Timeout: 20 * time.Second},
		play:  &http.Client{Timeout: 75 * time.Second},
		cache: newCache(),
		index: newIndex(),
	}
}

// normalizeBase 把各种写法的地址收敛到 .../api/dramas/hongguo。
func normalizeBase(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "/api/dramas/hongguo"):
		return s
	case strings.HasSuffix(lower, "/api/dramas"):
		return s + "/hongguo"
	case strings.HasSuffix(lower, "/api"):
		return s + "/dramas/hongguo"
	default:
		return s + "/api/dramas/hongguo"
	}
}

// Enabled 是否已配置数据源。
func (c *Client) Enabled() bool { return c != nil && c.base != "" }

// do 发一次 GET 并解信封。path 形如 "/list"，query 由调用方拼好。
// 返回值是 data 段的原始字节，交给各接口自己解（字段形状差别大，不必统一）。
func (c *Client) do(ctx context.Context, path string, query url.Values) (json.RawMessage, error) {
	return c.doWith(ctx, c.http, path, query)
}

// doWith 允许指定客户端 —— 播放接口要用更长超时的那一个。
func (c *Client) doWith(ctx context.Context, hc *http.Client, path string, query url.Values) (json.RawMessage, error) {
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	if hc == nil {
		hc = c.http
	}
	if query == nil {
		query = url.Values{}
	}
	endpoint := c.base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("构造短剧请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	// 上游按 UA 做基础过滤，空 UA 会被部分 CDN 直接 403
	req.Header.Set("User-Agent", "QianFilm/2.0 (+drama-proxy)")

	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("短剧数据源响应超时，请稍后重试")
		}
		return nil, fmt.Errorf("短剧数据源不可达: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("读取短剧数据失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("短剧数据源返回 %d: %s", resp.StatusCode, firstRunes(body, 160))
	}

	var env Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("短剧数据源返回非 JSON 内容: %s", firstRunes(body, 160))
	}
	if env.Code != codeOK {
		// 上游的 msg 是给人看的中文，直接透传，比自造错误文案准确
		msg := strings.TrimSpace(env.Msg)
		if msg == "" {
			msg = "短剧数据源返回错误"
		}
		return nil, fmt.Errorf("%s（%d）", msg, env.Code)
	}
	if len(env.Data) == 0 {
		return json.RawMessage("null"), nil
	}
	return env.Data, nil
}

func firstRunes(b []byte, n int) string {
	s := string(b)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

/* ---------------------------------------------------------------------------
 * 数据结构：字段名与上游 JSON 一一对应（underscore 命名），
 * 前端换成了 camelCase 的另一套 DTO，所以这里只做「搬运 + 补默认值」。
 * ------------------------------------------------------------------------- */

// Category 分类节点。children 只有顶级节点才有。
type Category struct {
	Slug     string     `json:"slug"`
	Name     string     `json:"name"`
	URL      string     `json:"url"`
	Children []Category `json:"children"`
}

// Series 列表项 / 排行项。排行榜独有字段（rank/heat/score…）在列表接口里恒为 null。
type Series struct {
	SeriesID string   `json:"series_id"`
	Name     string   `json:"name"`
	Cover    string   `json:"cover"`
	URL      string   `json:"url"`
	Tags     []string `json:"tags"`
	Intro    string   `json:"intro"`
	Rank     *int     `json:"rank"`
	Heat     *string  `json:"heat"`
	Score    *string  `json:"score"`
	Favorite *string  `json:"favorite"`
	Like     *string  `json:"like"`
}

// Pagination 列表分页。注意字段名是 current/total，与 rank 的 page/total_page 不同。
type Pagination struct {
	Current int `json:"current"`
	Total   int `json:"total"`
}

// ListPage 列表 / 搜索的 data 段。
type ListPage struct {
	Category   string     `json:"category"`
	Keyword    string     `json:"keyword"`
	Page       int        `json:"page"`
	Results    []Series   `json:"results"`
	Pagination Pagination `json:"pagination"`
}

// RankPage 排行榜的 data 段。
type RankPage struct {
	Type      string   `json:"type"`
	Page      int      `json:"page"`
	TotalPage int      `json:"total_page"`
	Results   []Series `json:"results"`
}

// Episode 剧集详情里的一集。
// Source: origin = 上游直链（多为 360p mp4）；stream = 本站网页直出（可 1080p）。
type Episode struct {
	Ep        int    `json:"ep"`
	EpisodeID string `json:"episode_id"`
	Playable  bool   `json:"playable"`
	Source    string `json:"source"`
}

// Detail 剧集详情。
type Detail struct {
	SeriesID    string    `json:"series_id"`
	Name        string    `json:"name"`
	Cover       string    `json:"cover"`
	Intro       string    `json:"intro"`
	Tags        []string  `json:"tags"`
	EpisodeCnt  int       `json:"episode_cnt"`
	PlayableCnt int       `json:"playable_cnt"`
	ListedCnt   int       `json:"listed_cnt"`
	Episodes    []Episode `json:"episodes"`
}

// PlayInfo 播放地址。字段按 source 分化，所以大部分是可选的。
type PlayInfo struct {
	SeriesID   string `json:"series_id"`
	Ep         int    `json:"ep"`
	Playable   bool   `json:"playable"`
	Source     string `json:"source"`
	URL        string `json:"url"`
	URLType    string `json:"url_type"`
	Quality    int    `json:"quality"`
	Codec      string `json:"codec"`
	Ready      bool   `json:"ready"`
	StreamMode string `json:"stream_mode"`
	EpisodeID  string `json:"episode_id"`
	Duration   int    `json:"duration"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Poster     string `json:"poster"`
}

/* ---------------------------------------------------------------------------
 * 各接口。缓存策略：分类树几乎不变（长缓存），列表/排行短缓存，
 * 详情中等，播放地址**不缓存**（直链 2 小时有效，缓存反而害人）。
 * ------------------------------------------------------------------------- */

// cateKey 缓存键前缀，便于运维按 key 清理。
const ckCategories = "drama:categories"
const ckRank = "drama:rank:"
const ckList = "drama:list:"
const ckDetail = "drama:detail:"

// Categories GET /categories —— 分类树（顶级 + children）。
func (c *Client) Categories(ctx context.Context) ([]Category, error) {
	if v, ok := c.cache.get(ckCategories); ok {
		var out []Category
		if json.Unmarshal(v, &out) == nil {
			return out, nil
		}
	}
	raw, err := c.do(ctx, "/categories", nil)
	if err != nil {
		return nil, err
	}
	var data struct {
		Categories []Category `json:"categories"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("解析短剧分类失败: %w", err)
	}
	if b, err := json.Marshal(data.Categories); err == nil {
		c.cache.set(ckCategories, b, 12*time.Hour)
	}
	return data.Categories, nil
}

// rankTypes 上游只认这四种，写错会回「参数值非法」。
// 前端把中文名映射到这里，别让用户手打。
// 左边是短名（前端传）/ 右边是上游枚举；四种完整枚举名也自己映射到自己，
// 这样前端如果直接透传上游值也不会被降级成热榜。
var rankTypes = map[string]string{
	"hot":             "hot-drama",
	"real":            "hot-real-drama",
	"ai":              "hot-ai-drama",
	"comic":           "hot-comic-drama",
	"hot-drama":       "hot-drama",
	"hot-real-drama":  "hot-real-drama",
	"hot-ai-drama":    "hot-ai-drama",
	"hot-comic-drama": "hot-comic-drama",
}

// RankType 把前端短名规整成上游枚举，非法值退回全集热度榜。
func RankType(v string) string {
	if t, ok := rankTypes[strings.ToLower(strings.TrimSpace(v))]; ok {
		return t
	}
	return "hot-drama"
}

// Rank GET /rank?type&page —— 排行榜。
func (c *Client) Rank(ctx context.Context, rankType string, page int) (*RankPage, error) {
	t := RankType(rankType)
	if page < 1 {
		page = 1
	}
	key := ckRank + t + ":" + strconv.Itoa(page)
	if v, ok := c.cache.get(key); ok {
		var out RankPage
		if json.Unmarshal(v, &out) == nil {
			return &out, nil
		}
	}
	raw, err := c.do(ctx, "/rank", url.Values{
		"type": {t},
		"page": {strconv.Itoa(page)},
	})
	if err != nil {
		return nil, err
	}
	var out RankPage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析短剧排行榜失败: %w", err)
	}
	if out.Results == nil {
		out.Results = []Series{}
	}
	// 排行数据顺手灌进本地索引：搜索失灵时靠它兜底，零额外请求
	c.index.Add(out.Results)
	if b, err := json.Marshal(&out); err == nil {
		c.cache.set(key, b, 3*time.Minute)
	}
	return &out, nil
}

// List GET /list?category&page —— 分类列表。category 必填（顶级或 "顶级/子级"）。
func (c *Client) List(ctx context.Context, category string, page int) (*ListPage, error) {
	category = strings.TrimSpace(category)
	if category == "" {
		return nil, fmt.Errorf("请先选择一个分类")
	}
	if page < 1 {
		page = 1
	}
	key := ckList + category + ":" + strconv.Itoa(page)
	if v, ok := c.cache.get(key); ok {
		var out ListPage
		if json.Unmarshal(v, &out) == nil {
			return &out, nil
		}
	}
	raw, err := c.do(ctx, "/list", url.Values{
		"category": {category},
		"page":     {strconv.Itoa(page)},
	})
	if err != nil {
		return nil, err
	}
	var out ListPage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析短剧列表失败: %w", err)
	}
	if out.Results == nil {
		out.Results = []Series{}
	}
	if out.Pagination.Current == 0 {
		out.Pagination.Current = page
	}
	c.index.Add(out.Results)
	if b, err := json.Marshal(&out); err == nil {
		c.cache.set(key, b, 3*time.Minute)
	}
	return &out, nil
}

// Search GET /search?keyword&page —— 关键词搜索。
//
// 这条路有个已知的上游故障（2026-11-11 实测）：/search 对任何关键词都回
// 空数组，连文档示例词和排行榜第一名的完整片名都搜不到，而 keyword 参数
// 本身是回显正确、文档也写明了。判定为源站搜索索引失效。
//
// 于是这里做两级：先按正常路径查上游，**有结果就直接用**（哪天上游修好，
// 这段代码不用改，本地索引自动退成备胎）；上游空手而归时回落到本地索引
// （Rank/List 灌进来的几百部），并按需在后台预热一次。
func (c *Client) Search(ctx context.Context, keyword string, page int) (*ListPage, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("请输入搜索关键词")
	}
	if page < 1 {
		page = 1
	}
	// 搜索结果变化快，但也别每次按键都打上游：缓存 60s 足够
	key := ckList + "search:" + keyword + ":" + strconv.Itoa(page)
	if v, ok := c.cache.get(key); ok {
		var out ListPage
		if json.Unmarshal(v, &out) == nil {
			return &out, nil
		}
	}
	raw, err := c.do(ctx, "/search", url.Values{
		"keyword": {keyword},
		"page":    {strconv.Itoa(page)},
	})
	if err != nil {
		return nil, err
	}
	var out ListPage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析短剧搜索失败: %w", err)
	}
	if out.Results == nil {
		out.Results = []Series{}
	}

	// 上游有结果 → 顺便收进索引（索引越用越全），直接返回
	if len(out.Results) > 0 {
		c.index.Add(out.Results)
		if b, err := json.Marshal(&out); err == nil {
			c.cache.set(key, b, time.Minute)
		}
		return &out, nil
	}

	// 上游空手 → 本地兜底
	fallback := c.searchLocal(ctx, keyword)
	out.Results = fallback
	out.Keyword = keyword
	out.Page = page
	// 本地库是全集而不是分页的，total 恒为 1 与上游语义保持一致
	out.Pagination = Pagination{Current: page, Total: 1}
	if b, err := json.Marshal(&out); err == nil {
		c.cache.set(key, b, time.Minute)
	}
	return &out, nil
}

// searchLocal 本地索引搜索；库里太少时先同步预热一遍再搜。
//
// 预热是「尽力而为」：失败就用现有库，不把错误抛给用户 ——
// 搜索框返回空结果总好过弹一个「上游 502」。
func (c *Client) searchLocal(ctx context.Context, keyword string) []Series {
	if c.index == nil {
		return []Series{}
	}
	if hit := c.index.Search(keyword); len(hit) > 0 {
		return hit
	}
	// 库太小（用户刚打开就搜）→ 建一次库再试
	if c.index.Size() < 200 {
		c.Warm(ctx)
	}
	if hit := c.index.Search(keyword); len(hit) > 0 {
		return hit
	}
	return []Series{}
}

// Warm 预热本地索引：各排行榜前几页 + 各顶级分类前几页。
//
// 一个进程只做一次（warmDone 后不再重复）。20 个请求并发跑（4 路），
// 实测冷启动约 2～4 秒建到 300+ 部 —— 启动时在后台调一次，
// 用户第一次搜索前基本就绪。
//
// 任何一页失败都跳过：预热的目的是「多攒点剧名」，不是保证全量。
func (c *Client) Warm(ctx context.Context) {
	if c == nil || !c.Enabled() || c.index == nil {
		return
	}
	c.warmMu.Lock()
	if c.warmDone || c.warming {
		c.warmMu.Unlock()
		return
	}
	c.warming = true
	c.warmMu.Unlock()

	defer func() {
		c.warmMu.Lock()
		c.warming = false
		c.warmDone = true
		c.warmMu.Unlock()
	}()

	// 与调用方请求解绑：用户中断搜索不该让预热半途而废
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()

	// 先拿分类，失败也还能靠排行榜建一部分库
	cats, _ := c.Categories(wctx)

	type job struct {
		kind string // "rank" or "list"
		key  string
		page int
	}
	jobs := make([]job, 0, 24)
	for _, t := range []string{"hot-drama", "hot-real-drama", "hot-ai-drama", "hot-comic-drama"} {
		for p := 1; p <= 2; p++ {
			jobs = append(jobs, job{"rank", t, p})
		}
	}
	for _, top := range cats {
		slug := strings.TrimSpace(top.Slug)
		if slug == "" {
			continue
		}
		for p := 1; p <= 3; p++ {
			jobs = append(jobs, job{"list", slug, p})
		}
	}

	// 4 路并发。Rank/List 内部自己 Add + 缓存，这里不用收返回值。
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(j job) {
			defer wg.Done()
			defer func() { <-sem }()
			if j.kind == "rank" {
				_, _ = c.Rank(wctx, j.key, j.page)
				return
			}
			_, _ = c.List(wctx, j.key, j.page)
		}(j)
	}
	wg.Wait()
}

// IndexSize 当前本地索引剧集数（诊断/后台展示用）。
func (c *Client) IndexSize() int {
	if c == nil {
		return 0
	}
	return c.index.Size()
}

// DetailOf GET /detail?series_id —— 剧集详情（含全集列表）。
func (c *Client) DetailOf(ctx context.Context, seriesID string) (*Detail, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("缺少剧集 ID")
	}
	key := ckDetail + seriesID
	if v, ok := c.cache.get(key); ok {
		var out Detail
		if json.Unmarshal(v, &out) == nil {
			return &out, nil
		}
	}
	raw, err := c.do(ctx, "/detail", url.Values{"series_id": {seriesID}})
	if err != nil {
		return nil, err
	}
	var out Detail
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析短剧详情失败: %w", err)
	}
	if out.Episodes == nil {
		out.Episodes = []Episode{}
	}
	if b, err := json.Marshal(&out); err == nil {
		c.cache.set(key, b, 10*time.Minute)
	}
	return &out, nil
}

// Play GET /play?series_id&ep[&q&codec&mode] —— 取某一集的播放直链。
//
// **不缓存**：返回的 url 里带限时令牌（默认 2 小时），缓存会让用户拿到过期链接，
// 表现是「点播放一直转圈/403」。每次播都重新取，多花的这一次请求值得。
//
// 参数默认全部不传（交给上游自己决定），实测这是唯一「秒开」的组合：
// 上游在收到 q/mode 时会走「先转码成文件再出流」的路径，返回 ready:false，
// 而且那个文件迟迟不就绪（轮询 30s 仍是 false）；完全不传则直接回
// ready:true + 1080p 直链。所以 q/codec/mode 只在调用方明确要求时才带。
func (c *Client) Play(ctx context.Context, seriesID string, ep int, q int, codec, mode string) (*PlayInfo, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, fmt.Errorf("缺少剧集 ID")
	}
	if ep < 1 {
		return nil, fmt.Errorf("集数必须从 1 开始")
	}
	query := url.Values{
		"series_id": {seriesID},
		"ep":        {strconv.Itoa(ep)},
	}
	// q = 输出宽度上限（竖屏 1080 → 1080×1920）。只在显式传入时带上。
	if q > 0 {
		query.Set("q", strconv.Itoa(q))
	}
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "h264", "hevc":
		query.Set("codec", strings.ToLower(strings.TrimSpace(codec)))
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "file", "pipe":
		query.Set("mode", strings.ToLower(strings.TrimSpace(mode)))
	}
	raw, err := c.doWith(ctx, c.play, "/play", query)
	if err != nil {
		return nil, err
	}
	var out PlayInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析短剧播放地址失败: %w", err)
	}
	if out.URL == "" {
		return nil, fmt.Errorf("该集暂无可播放地址")
	}
	// 上游的 source=stream 在 ready=false 时给的地址还不可播（转码未完成），
	// 直接交给前端会得到「一直转圈」。这种情况当成暂时无地址处理，
	// 让用户重试而不是怀疑播放器坏了。
	if out.Source == "stream" && !out.Ready && out.URLType == "mp4" && out.StreamMode == "file" {
		return nil, fmt.Errorf("该集正在转码，请稍后重试")
	}
	return &out, nil
}
