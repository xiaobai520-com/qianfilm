package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/html"

	"qianfilm/internal/apperr"
	"qianfilm/internal/middleware"
)

// 章节正文抓取（只解析 HTML，不碰源站任何 JSON/接口）。
//
// 为什么走 HTML 而不是接口：
//   - 源站没有对外的正文接口，只有 /read/<id>/p<N>.html 这套静态页；
//   - 页面上正文就在 `article.page-content > section > p`，结构稳、广告和脚本都在
//     容器外面，用 DOM 遍历取「section 里的 p」比正则抠 <p> 稳得多
//     （正则会被广告模块里的 <p>、未闭合标签、实体转义连环坑到）。
//
// 目录：源站的书目页 /read/<id>/ 只列「最新 20 + 正序 80」共 100 章，
// 而书可能有 457 章 —— 没有完整目录页（all.html / catalog.html 全 404）。
// 所以章节导航用另一条路：每章页尾自带
//   .chapter-act > a.chapter-next（下一章标题 + 链接）
// 加上 pN 是连续编号，前端按「当前 ± N」生成页码即可，
// 顶部再用「首章 / 末章」两个直连兜住两端。

const (
	// 源站单页 15KB 左右，50KB 上限足够，也防被投喂超大响应。
	readPageMaxBytes = 512 << 10
	// 源站正常 1~3 秒，慢时 8 秒也有。超过就放弃，让前端提示重试。
	readFetchTimeout = 12 * time.Second
	// 抓取并发上限：同一用户连点翻页时避免把源站打爆。
	readMaxConcurrency = 6
)

// readHostAllowed 只允许源站自己的域名，避免被当成开放的任意 URL 抓取器。
func readHostAllowed(host string) bool {
	h := strings.ToLower(host)
	return h == "ixdzs8.com" || strings.HasSuffix(h, ".ixdzs8.com") ||
		h == "ixdzs8.net" || strings.HasSuffix(h, ".ixdzs8.net")
}

// readSem 限制同时回源的请求数。满了就排队，不会拒绝 ——
// 用户翻开一章最多等一两秒，比直接报错好。
var readSem = make(chan struct{}, readMaxConcurrency)

// readClient 复用连接：同一本书连着翻页时不必每次重新握手 TLS。
//
// 关键：禁止自动跟随重定向。
// 源站「超过末章」的 pN.html 不是 404，而是 301 跳到目录页 /read/<id>/，
// 跟随之后拿到的是目录页（没有 article.page-content），会误报「页面结构已变化」。
// 关掉跟随才能把这种情况准确判成「已经是最后一章」。
var readClient = &http.Client{
	Timeout: readFetchTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		Proxy:                 nil, // 走内网/直连，不吃系统 HTTP_PROXY
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: readFetchTimeout,
	},
}

// readPageRe 从「/read/<id>/p<N>.html」里抠出章节序号。
var readPageRe = regexp.MustCompile(`/p(\d+)\.html$`)

// readEndOfBookRe 源站的「书尾页」，出现在最后一章的下一章链接上。
var readEndOfBookRe = regexp.MustCompile(`/end\.html$`)

// chapterHeadingRe 匹配正文里那一行「第N章 标题」。
//
// 为什么需要它：源站 <h2> 的章名**整体落后一章**（实测 p455 的 h2 是
// 「第450章 齐聚北幽殿」，而这一页的正文首行才是「第451章齐聚北幽殿」）。
// 章名和内容对不上，读者会以为翻页翻错了，所以标题一律以正文首行为准，
// 顺手把这一行从正文里摘掉，否则读起来是「标题 + 重复标题 + 正文」。
var chapterHeadingRe = regexp.MustCompile(`^第\s*[0-9一二三四五六七八九十百千零〇两]+\s*章`)

// chapterHeadingMaxLen 正文里的章标题行不会太长（标题 + 少量标注）。
// 超过这个长度就当成正常正文，不误判。
const chapterHeadingMaxLen = 60

// normalizeHeading 统一成「第451章 齐聚北幽殿【万字】」这种带空格的写法。
func normalizeHeading(s string) string {
	s = cleanText(s)
	if loc := chapterHeadingRe.FindStringIndex(s); loc != nil {
		head := strings.TrimSpace(s[:loc[1]])
		tail := strings.TrimSpace(s[loc[1]:])
		if tail != "" {
			return head + " " + tail
		}
		return head
	}
	return s
}

// ReadChapter GET /novels/catalog/:id/chapter?n=<章序>
//
// 返回解析后的结构化正文，前端直接渲染，不做任何 HTML 透传
// （源站页面里有广告脚本、外链统计，透传等于把广告搬进我们站）。
func (h *NovelCatalogHandler) ReadChapter(c *gin.Context) {
	if !catalogEnabled() {
		c.JSON(http.StatusOK, gin.H{"disabled": true, "paragraphs": []any{}})
		return
	}
	if middleware.UserID(c) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusUnauthorized, "请先登录"))
		return
	}

	id := strings.TrimSpace(c.Param("id"))
	// 目录 id 是数字字符串；这里只做形态校验，实际存在性由源站 404 决定。
	if !regexp.MustCompile(`^\d{1,16}$`).MatchString(id) {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "书籍编号无效"))
		return
	}

	n, convErr := strconv.Atoi(strings.TrimSpace(c.DefaultQuery("n", "1")))
	if convErr != nil || n < 1 {
		n = 1
	}
	// 上限来自书目表里的章节数，但抓取阶段不知道真实总数，
	// 用 20000 兜住（源站最长连载也就几千章）。
	if n > 20000 {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "章节序号超出范围"))
		return
	}

	src := "https://ixdzs8.com/read/" + id + "/p" + strconv.Itoa(n) + ".html"
	raw, ferr := fetchReadHTML(c.Request.Context(), src)
	if ferr != nil {
		apperr.Fail(c, ferr)
		return
	}

	ch, perr := parseChapterHTML(raw)
	if perr != nil {
		apperr.Fail(c, perr)
		return
	}
	ch.BookID = id
	ch.Index = n
	ch.SourceURL = src

	// 章节导航：源站章节页尾部只有「下一章」（可能是下一章，也可能是 end.html 书尾页），
	// 「上一章」其实是回目录页。所以上一章按 pN-1 自己推，下一章用页面给的链接，
	// 并把 href 统一成绝对地址 + 抠出序号，前端只需按 index 翻页。
	ch.PrevURL, ch.PrevIndex, ch.HasPrev = "", 0, false
	if n > 1 {
		ch.PrevIndex = n - 1
		ch.PrevURL = "https://ixdzs8.com/read/" + id + "/p" + strconv.Itoa(n-1) + ".html"
		ch.HasPrev = true
	}

	next := strings.TrimSpace(ch.NextURL)
	ch.NextURL, ch.NextIndex, ch.HasNext = "", 0, false
	// 源站 a.chapter-next 上的 title 和 h2 一样，整体落后一章
	// （p455 的 next title 写「第451章」，而翻过去其实是第452章），
	// 与其显示一个错的章名，不如不显示 —— 前端只写「下一章」，
	// 新章节自己的标题在加载完就出现了，用户不会察觉少了什么。
	ch.NextTitle = ""
	if next != "" {
		if readEndOfBookRe.MatchString(next) || strings.Contains(next, "end.html") {
			// 书尾页不是正文，不提供「下一章」，前端显示「已读完」。
		} else if m := readPageRe.FindStringSubmatch(next); m != nil {
			if idx, cerr := strconv.Atoi(m[1]); cerr == nil && idx > 0 {
				ch.NextIndex = idx
				ch.NextURL = "https://ixdzs8.com/read/" + id + "/p" + strconv.Itoa(idx) + ".html"
				ch.HasNext = true
			}
		}
	}

	c.JSON(http.StatusOK, ch)
}

// fetchReadHTML 抓一页原始 HTML（自动处理 gzip，限制体积）。
func fetchReadHTML(ctx context.Context, raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || !readHostAllowed(parsed.Host) {
		return "", apperr.New("章节地址无效")
	}

	readSem <- struct{}{}
	defer func() { <-readSem }()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", apperr.New("章节地址无效")
	}
	// 源站对没有 UA / Referer 的请求会返回空壳页，必须带上。
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://ixdzs8.com/")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")

	resp, err := readClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return "", apperr.New("原站响应超时，请稍后重试")
		}
		return "", apperr.New("无法连接原站，请稍后重试")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound {
		// 超过末章时源站 301 到目录页。往上翻到超界几乎只有一个原因：
		// 已经是最后一章，再往后就没有正文了。
		return "", apperr.NotFound("已经是最后一章了")
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", apperr.NotFound("该章节不存在")
	}
	if resp.StatusCode != http.StatusOK {
		return "", apperr.New("原站返回 " + strconv.Itoa(resp.StatusCode) + "，请稍后重试")
	}

	// Content-Encoding 由 net/http 透明解压（只在没手动设 Accept-Encoding 时），
	// 这里没设，所以拿到的已经是解压后的明文。
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, readPageMaxBytes))
	if rerr != nil {
		return "", apperr.New("读取原站内容失败")
	}
	return string(body), nil
}

/* ------------------------------------------------------------ HTML 解析 */

// ReadChapter 的响应体。
type readChapter struct {
	BookID    string   `json:"bookId"`
	Index     int      `json:"index"`
	Title     string   `json:"title"`     // 「第1章 方羽」
	BookTitle string   `json:"bookTitle"` // 「星河之主」
	Author    string   `json:"author"`
	Category  string   `json:"category"`
	Role      string   `json:"role"`      // 主角
	Paras     []string `json:"paras"`     // 正文段落（已去空行、保留对话引号）
	WordCount int      `json:"wordCount"` // 正文字数（不含标题）

	HasPrev   bool   `json:"hasPrev"`
	HasNext   bool   `json:"hasNext"`
	PrevIndex int    `json:"prevIndex"`
	NextIndex int    `json:"nextIndex"`
	PrevURL   string `json:"prevUrl"`
	NextURL   string `json:"nextUrl"`
	NextTitle string `json:"nextTitle"`
	SourceURL string `json:"sourceUrl"`
}

// parseChapterHTML 从章节页 HTML 里取标题、正文、上下章。
//
// 依赖的 DOM 结构（已实测）：
//
//	article.page-content
//	  h2                                       ← 章节标题
//	  div.chapter-meta > a                     ← 书名 / 作者 / 分类 / 主角
//	  section > p, p, p ...                    ← 正文
//	div.page-turn
//	  .chapter-act > a.chapter-next[title]     ← 下一章
func parseChapterHTML(raw string) (*readChapter, error) {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, apperr.New("原站页面解析失败")
	}

	article := findNode(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "article" && hasClass(n, "page-content")
	})
	if article == nil {
		return nil, apperr.New("原站页面结构已变化，暂时无法解析正文")
	}

	out := &readChapter{Paras: []string{}}

	// 标题：article 下的第一个 h2
	if h2 := findChildNode(article, "h2"); h2 != nil {
		out.Title = cleanText(textOf(h2))
	}

	// chapter-meta：三个 a（书名 / 作者 / 分类）+ em.c-role（主角）
	if meta := findNode(article, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "chapter-meta")
	}); meta != nil {
		for c := meta.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			switch {
			case c.Data == "a":
				v := cleanText(textOf(c))
				if v == "" {
					continue
				}
				// 《书名》带书名号，作者和分类是裸文本
				if strings.HasPrefix(v, "《") {
					out.BookTitle = strings.Trim(v, "《》")
				} else if out.Author == "" {
					out.Author = v
				} else if out.Category == "" {
					out.Category = v
				}
			case c.Data == "em" && hasClass(c, "c-role"):
				// 「主角：<i>方羽</i>」
				role := cleanText(textOf(c))
				role = strings.TrimPrefix(role, "主角：")
				role = strings.TrimPrefix(role, "主角:")
				out.Role = strings.TrimSpace(role)
			}
		}
	}

	// 正文：只取 section 里的 p。div.chapter-meta 也是 article 的子节点，
	// 但它不在 section 内，不会被这里捞到。
	section := findChildNode(article, "section")
	if section == nil {
		return nil, apperr.New("原站页面结构已变化，暂时无法解析正文")
	}
	out.Paras = collectParagraphs(section)
	// 正文首段常常就是章标题（源站把标题又写进了正文第一段），
	// 而且这个标题才是和内容对得上的那个 —— h2 落后一章。
	if len(out.Paras) > 0 {
		first := out.Paras[0]
		if countRunes(first) <= chapterHeadingMaxLen && chapterHeadingRe.MatchString(first) {
			out.Title = normalizeHeading(first)
			out.Paras = out.Paras[1:]
		}
	}
	out.WordCount = countRunes(strings.Join(out.Paras, ""))

	// 上下章：.chapter-act 里的 a（下一章 / 目录 / 返回详情），
	// 「上一章」在源站其实是返回详情页，所以 PrevURL 只按 pN-1 推。
	if act := findNode(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "chapter-act")
	}); act != nil {
		for c := act.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode || c.Data != "a" {
				continue
			}
			if hasClass(c, "chapter-next") {
				out.NextURL = attrOf(c, "href")
				// title 是干净的「第N章 标题」，链接文字带「下一章：」前缀
				out.NextTitle = cleanText(attrOf(c, "title"))
				if out.NextTitle == "" {
					out.NextTitle = strings.TrimPrefix(cleanText(textOf(c)), "下一章：")
				}
			}
		}
	}

	if len(out.Paras) == 0 {
		return nil, apperr.New("这一章没有可显示的正文（可能已被原站删除）")
	}
	return out, nil
}

// collectParagraphs 取容器里所有 p 的文字，跳过空段。
//
// 源站正文是「一行一段」的 <p>，偶尔有多余的 <br/> 和全角空格缩进。
// 这里只做三件事：把 <br> 当换行、去掉行首全角空格、丢弃空段。
func collectParagraphs(root *html.Node) []string {
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "p" {
			v := cleanParagraph(n)
			if v != "" {
				out = append(out, v)
			}
			return // 不再下钻：p 里不会有嵌套段
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		walk(c)
	}
	return out
}

// cleanParagraph 把 <p> 内部（可能含 <br>）还原成一段纯文本。
func cleanParagraph(p *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.Type == html.ElementNode && n.Data == "br":
			b.WriteString("\n")
		case n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style"):
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(p)

	lines := strings.Split(html.UnescapeString(b.String()), "\n")
	var kept []string
	for _, ln := range lines {
		// 源站用全角空格（U+3000）和半角空格做首行缩进，前端自己会加，
		// 不清掉会和 CSS 的 text-indent 叠成双倍缩进。
		ln = strings.Trim(ln, " \t\r\n\u00a0\u3000")
		if ln != "" {
			kept = append(kept, ln)
		}
	}
	return strings.Join(kept, "\n")
}

/* ------------------------------------------------------------ DOM 小工具 */

func findNode(root *html.Node, pred func(*html.Node) bool) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if pred(n) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func findChildNode(n *html.Node, tag string) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == tag {
			return c
		}
	}
	return nil
}

func hasClass(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Key != "class" {
			continue
		}
		for _, f := range strings.Fields(a.Val) {
			if f == name {
				return true
			}
		}
	}
	return false
}

func attrOf(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
			return
		}
		if x.Type == html.ElementNode && (x.Data == "script" || x.Data == "style") {
			return
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// cleanText 压掉连续空白（换行/缩进在标题、作者名里都是噪音）。
func cleanText(s string) string {
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "\u3000", " ")
	return strings.Join(strings.Fields(s), " ")
}

// countRunes 按「字」计（中文一字算一个），用于字数展示。
func countRunes(s string) int {
	n := 0
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\t' || r == '\u3000' {
			continue
		}
		n++
	}
	return n
}
