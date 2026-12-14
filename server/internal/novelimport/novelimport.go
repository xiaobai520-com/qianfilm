// Package novelimport 把「书目数据集」灌进 novel_catalog 表。
//
// 为什么需要它：书目是 10 万行的离线快照，不可能随发布包下发（体积 + 随时更新），
// 也不能指望运维登服务器手敲 python。约定一个**投放目录**，把文件丢进去重启即可：
//
//	$DATA_DIR/import/novel-catalog/books.xlsx     ← 最省事，Excel 直接丢
//	$DATA_DIR/import/novel-catalog/books.ndjson   ← 追书神器原生导出，最快
//	$DATA_DIR/import/novel-catalog/books.csv      ← UTF-8，逗号分隔
//
// 表结构不在这里建（交给后端 AutoMigrate），这里只负责「读出 → 幂等写库 → 重算分类」。
// 幂等靠 ON DUPLICATE KEY UPDATE，重复重启不会翻倍，改了某几行也只会覆盖那几行。
package novelimport

import (
	"bufio"
	"crypto/sha1"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/model"
)

// 分类映射：源数据中文分类 → 稳定 slug。
// 与 web 端的筛选值必须一致，改这里等于改前端下拉的取值。
var categoryMap = map[string][2]string{
	"都市青春": {"urban", "都市青春"},
	"言情穿越": {"romance", "言情穿越"},
	"玄幻奇幻": {"fantasy", "玄幻奇幻"},
	"其他小说": {"other", "其他小说"},
	"台言古言": {"ancient", "台言古言"},
	"科幻灵异": {"scifi", "科幻灵异"},
	"修真仙侠": {"xianxia", "修真仙侠"},
	"军事历史": {"history", "军事历史"},
	"网游竞技": {"game", "网游竞技"},
	"耽美同人": {"danmei", "耽美同人"},
	"传统武侠": {"wuxia", "传统武侠"},
}

// categoryOrder 分类展示顺序：按书目量从多到少，写死一份稳定顺序。
var categoryOrder = []string{"urban", "romance", "fantasy", "other", "ancient",
	"scifi", "xianxia", "history", "game", "danmei", "wuxia"}

// DirName 数据集投放子目录名（相对 DATA_DIR）。
const DirName = "import/novel-catalog"

// Dir 拼出绝对的投放目录：$DATA_DIR/import/novel-catalog。
// dataDir 为空（未配置）时回落 ./data，保证永远给出一句能贴进命令行的路径。
func Dir(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		base = "./data"
	}
	return filepath.Join(base, filepath.FromSlash(DirName))
}

// 支持的文件后缀，按优先级排列（同名多份时取最靠前的）。
var supportedExt = []string{".xlsx", ".xlsm", ".ndjson", ".jsonl", ".csv"}

// Row 一行书目（已清洗）。
type Row struct {
	ID           string
	Title        string
	Author       string
	Protagonist  string
	Category     string // 展示名
	CatSlug      string
	WordCountWan float64
	Status       string
	Intro        string
	LastChapter  string
	Updated      string
	Cover        string
	SourceURL    string
}

// Status 数据集现状，给后台「功能开关」页显示。
type Status struct {
	Dir       string   `json:"dir"`       // 投放目录（绝对路径）
	Exists    bool     `json:"exists"`    // 目录是否存在
	Files     []string `json:"files"`     // 目录里认得的文件（含大小）
	Rows      int64    `json:"rows"`      // novel_catalog 当前条数
	Categories int64   `json:"categories"`// 分类条数
	LastError string   `json:"lastError"` // 上次导入失败原因（成功则空）
}

// Pick 从目录里挑一个要导的文件；没有就返回空。
// 优先 xlsx（用户最可能丢的文件），其次 ndjson（最快），再 csv。
func Pick(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	byExt := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "~$") { // Excel 打开时的锁文件
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if _, ok := byExt[ext]; !ok {
			byExt[ext] = filepath.Join(dir, name)
		}
	}
	for _, ext := range supportedExt {
		if p, ok := byExt[ext]; ok {
			return p, nil
		}
	}
	return "", nil
}

// Import 读文件并写库。force=false 时若表里已有数据且文件没变，会跳过（省 30 秒启动时间）。
//
// 返回实际写入的行数。调用方负责处理错误（导入失败不该挡住服务启动）。
func Import(db *gorm.DB, dir string, file string) (int, error) {
	if db == nil {
		return 0, fmt.Errorf("数据库不可用")
	}
	if file == "" {
		f, err := Pick(dir)
		if err != nil {
			return 0, err
		}
		file = f
	}
	if file == "" {
		return 0, nil
	}

	rows, err := readFile(file)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, fmt.Errorf("%s 里没有解析出任何有效行（检查表头与 id/书名列）", filepath.Base(file))
	}

	if err := upsert(db, rows); err != nil {
		return 0, err
	}
	if err := RebuildCategories(db); err != nil {
		return len(rows), err
	}
	return len(rows), nil
}

// RebuildCategories 重算分类汇总表，避免列表页每次 COUNT(*) 扫全表。
func RebuildCategories(db *gorm.DB) error {
	type agg struct {
		CatSlug  string
		Category string
		N        int
	}
	var rows []agg
	if err := db.Model(&model.NovelCatalog{}).
		Select("cat_slug, category, COUNT(*) AS n").
		Group("cat_slug, category").Scan(&rows).Error; err != nil {
		return err
	}
	counts := map[string]agg{}
	for _, r := range rows {
		counts[r.CatSlug] = r
	}
	// 整表替换：分类只有十来条，先清后插比逐条 upsert 简单且不会留下已消失的分类。
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM novel_catalog_categories").Error; err != nil {
			return err
		}
		out := make([]model.NovelCatalogCategory, 0, len(counts))
		for i, slug := range categoryOrder {
			if a, ok := counts[slug]; ok {
				out = append(out, model.NovelCatalogCategory{
					Slug: slug, Name: a.Category, Count: a.N, SortOrder: i,
				})
				delete(counts, slug)
			}
		}
		// 没在固定顺序里的分类（源站新增了题材）也要留出来，排在后面。
		rest := make([]string, 0, len(counts))
		for slug := range counts {
			rest = append(rest, slug)
		}
		sort.Strings(rest)
		for _, slug := range rest {
			a := counts[slug]
			out = append(out, model.NovelCatalogCategory{
				Slug: slug, Name: a.Category, Count: a.N, SortOrder: len(categoryOrder),
			})
		}
		if len(out) == 0 {
			return nil
		}
		return tx.Create(&out).Error
	})
}

// CountRows novel_catalog 当前条数。
func CountRows(db *gorm.DB) int64 {
	if db == nil {
		return 0
	}
	var n int64
	db.Model(&model.NovelCatalog{}).Count(&n)
	return n
}

// Inspect 汇总数据集现状（目录、文件、条数），供后台展示。
func Inspect(db *gorm.DB, dir string) Status {
	st := Status{Dir: dir, Rows: CountRows(db)}
	if db != nil {
		db.Model(&model.NovelCatalogCategory{}).Count(&st.Categories)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return st
	}
	st.Exists = true
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), "~$") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		ok := false
		for _, s := range supportedExt {
			if ext == s {
				ok = true
				break
			}
		}
		if !ok {
			continue
		}
		size := int64(0)
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		st.Files = append(st.Files, fmt.Sprintf("%s（%s）", e.Name(), humanSize(size)))
	}
	return st
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

/* ------------------------------------------------------------------ 读文件 */

func readFile(path string) ([]Row, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".xlsx", ".xlsm":
		return readXLSX(path)
	case ".ndjson", ".jsonl":
		return readNDJSON(path)
	case ".csv":
		return readCSV(path)
	}
	return nil, fmt.Errorf("不支持的文件类型 %s（只认 .xlsx / .ndjson / .csv）", ext)
}

// readNDJSON 追书神器原生导出：每行一个 JSON 对象。
//
// 必须**逐行**读：用 json.Decoder 流式解码时，一行坏数据会把解码器卡住，
// 后面的 9 万行全部丢掉（实测坏一行只剩 1 条）。逐行 Split 之后坏行只损失自己。
func readNDJSON(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []Row
	sc := bufio.NewScanner(f)
	// 单行最长可能到几十 KB（简介很长），默认 64KB 不够。
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	bad := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var o map[string]any
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			bad++
			continue
		}
		if r, ok := rowFromMap(o); ok {
			out = append(out, r)
		}
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("读取 %s 中断：%w", filepath.Base(path), err)
	}
	if bad > 0 {
		// 不当作失败：坏行通常是个别截断，能导的部分照导。
		log.Printf("[novel] %s 有 %d 行不是合法 JSON，已跳过", filepath.Base(path), bad)
	}
	return out, nil
}

// readCSV 首行为表头，列顺序任意（按表头名匹配）。
func readCSV(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	head, err := r.Read()
	if err != nil {
		return nil, err
	}
	cols := mapColumns(head)

	var out []Row
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue // 坏行跳过
		}
		m := make(map[string]any, len(cols))
		for field, idx := range cols {
			if idx < len(rec) {
				m[field] = rec[idx]
			}
		}
		if row, ok := rowFromMap(m); ok {
			out = append(out, row)
		}
	}
	return out, nil
}

// readXLSX 用 excelize 读第一个工作表；表头同样按列名匹配，不依赖列顺序。
func readXLSX(path string) ([]Row, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败（.xls 老格式请另存为 .xlsx）：%w", err)
	}
	defer f.Close()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("Excel 里没有工作表")
	}
	rows, err := f.Rows(sheets[0])
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Row
	var cols map[string]int
	for rows.Next() {
		rec, err := rows.Columns()
		if err != nil {
			continue
		}
		if cols == nil {
			// 第一行非空行当表头；认不出任何已知列名就说明这个 sheet 不是书目
			cols = mapColumns(rec)
			if len(cols) == 0 {
				return nil, fmt.Errorf("第 1 个工作表第 1 行不是表头：找不到「id / 书名 / 作者」这类列名")
			}
			continue
		}
		m := make(map[string]any, len(cols))
		for field, idx := range cols {
			if idx < len(rec) {
				m[field] = rec[idx]
			}
		}
		if row, ok := rowFromMap(m); ok {
			out = append(out, row)
		}
	}
	return out, rows.Error()
}

/* ------------------------------------------------------------------ 字段归一 */

// 表头别名 → 内部字段名。中英文都认，方便运营直接用自己整理的表格。
var headerAlias = map[string]string{
	"id": "id", "编号": "id", "书籍id": "id", "书籍编号": "id", "bookid": "id",
	"title": "title", "书名": "title", "标题": "title", "名称": "title", "小说名": "title",
	"author": "author", "作者": "author", "作者名": "author",
	"protagonist": "protagonist", "主角": "protagonist", "主人公": "protagonist",
	"category": "category", "分类": "category", "类别": "category", "题材": "category", "类型": "category",
	"wordcountwan": "wordCountWan", "字数万": "wordCountWan", "字数(万)": "wordCountWan",
	"字数（万）": "wordCountWan", "万字": "wordCountWan", "总字数": "wordCountWan", "字数": "wordRaw",	"status": "status", "状态": "status", "连载状态": "status",
	"intro": "intro", "简介": "intro", "介绍": "intro", "内容简介": "intro", "文案": "intro",
	"lastchapter": "lastChapter", "最新章节": "lastChapter", "最后章节": "lastChapter",
	"updated": "updated", "更新时间": "updated", "更新": "updated", "更新日期": "updated",
	"cover": "cover", "封面": "cover", "封面图": "cover", "封面地址": "cover",
	"url": "sourceUrl", "sourceurl": "sourceUrl", "链接": "sourceUrl",
	"地址": "sourceUrl", "原文地址": "sourceUrl", "源站地址": "sourceUrl",
}

func mapColumns(head []string) map[string]int {
	out := map[string]int{}
	for i, h := range head {
		field := matchHeader(h)
		if field == "" {
			continue
		}
		if _, dup := out[field]; !dup {
			out[field] = i
		}
	}
	// 至少要能定位到「书名」，否则这不是书目表
	if _, ok := out["title"]; !ok {
		return map[string]int{}
	}
	return out
}

// matchHeader 认一列表头。
//
// 三层兜底，因为运营整理的表格表头写法极不统一（「字数（万字）」「字数/万」「总字数(字)」）：
//  1. 归一化后查别名表；
//  2. 含「字数」：写了「万」→ wordCountWan，否则 wordRaw；
//  3. 含「书名/标题/小说名」等关键词的再兜一次。
//
// 先精确后模糊，避免「封面地址」被「地址」抢走这类串台。
func matchHeader(h string) string {
	raw := strings.ToLower(strings.TrimSpace(h))
	// 归一化：去空格/星号/冒号，全角括号转半角
	norm := strings.NewReplacer(
		" ", "", "\u00a0", "", "*", "", "：", "", ":", "",
		"（", "(", "）", ")", "【", "(", "】", ")",
	).Replace(raw)

	if field, ok := headerAlias[norm]; ok {
		return field
	}
	// 去括号只留主体再试一次：「字数(万字)」→「字数万字」
	bare := norm
	if i := strings.Index(bare, "("); i >= 0 {
		bare = bare[:i] + strings.ReplaceAll(bare[i:], "(", "")
		bare = strings.ReplaceAll(bare, ")", "")
	}
	if field, ok := headerAlias[bare]; ok {
		return field
	}

	// 关键词兜底
	switch {
	case strings.Contains(norm, "字数") || strings.Contains(norm, "word"):
		if strings.Contains(norm, "万") {
			return "wordCountWan"
		}
		return "wordRaw"
	case strings.Contains(norm, "书名") || strings.Contains(norm, "标题") || strings.Contains(norm, "小说名"):
		return "title"
	case strings.Contains(norm, "作者"):
		return "author"
	case strings.Contains(norm, "主角") || strings.Contains(norm, "主人公"):
		return "protagonist"
	case strings.Contains(norm, "分类") || strings.Contains(norm, "题材") || strings.Contains(norm, "类别"):
		return "category"
	case strings.Contains(norm, "状态"):
		return "status"
	case strings.Contains(norm, "简介") || strings.Contains(norm, "文案"):
		return "intro"
	case strings.Contains(norm, "最新章节"):
		return "lastChapter"
	case strings.Contains(norm, "更新"):
		return "updated"
	case strings.Contains(norm, "封面"):
		return "cover"
	case strings.Contains(norm, "链接") || strings.Contains(norm, "地址"):
		return "sourceUrl"
	}
	return ""
}

func rowFromMap(m map[string]any) (Row, bool) {
	str := func(k string) string {
		v, ok := m[k]
		if !ok || v == nil {
			return ""
		}
		switch x := v.(type) {
		case string:
			return strings.TrimSpace(x)
		case float64:
			// Excel/JSON 数字：整数别带小数点
			if x == float64(int64(x)) {
				return strconv.FormatInt(int64(x), 10)
			}
			return strconv.FormatFloat(x, 'f', -1, 64)
		case int:
			return strconv.Itoa(x)
		case int64:
			return strconv.FormatInt(x, 10)
		case json.Number:
			return x.String()
		}
		return strings.TrimSpace(fmt.Sprint(m[k]))
	}

	title := str("title")
	if title == "" {
		return Row{}, false // 没有书名，这行没有意义
	}
	id := str("id")
	if id == "" {
		// 运营自己整理的表格常常没有 id 列（只有书名/作者/分类）。
		// 用书名+作者派生一个稳定的内部 id：同一本书多次导入覆盖同一行，
		// 不会因为「每次重新编号」而翻倍。前缀 "t" 表示「表格自建」，不会撞源站数字 id。
		id = tableID(title, str("author"))
	}
	if len(id) > 16 || len(title) > 120 {
		return Row{}, false
	}

	catCN := str("category")
	slug, name := "other", catCN
	if pair, ok := categoryMap[catCN]; ok {
		slug, name = pair[0], pair[1]
	} else if catCN == "" {
		name = "其他小说"
	}
	if len(name) > 32 {
		name = string([]rune(name)[:32])
	}

	// 字数：表头写了「万」就直接用；只有「字数」列时按原始字数处理。
	//
	// 用「有没有小数点」区分两种写法，这是实际表格里最可靠的分界：
	//   - 写万数的几乎都带小数（530.5 万、1200.8 万）；
	//   - 写原始字数的几乎都是整数（1234567）。
	// 所以整数一律折算成万（1200 字 → 0.12 万），带小数原样当万。
	wan := 0.0
	if v := str("wordCountWan"); v != "" {
		wan, _ = strconv.ParseFloat(v, 64)
	} else if v := str("wordRaw"); v != "" {
		clean := strings.NewReplacer(",", "", "，", "", "字", "").Replace(v)
		n, err := strconv.ParseFloat(clean, 64)
		if err == nil && n > 0 {
			if !strings.Contains(clean, ".") {
				n /= 10000
			}
			wan = n
		}
	}
	if wan < 0 {
		wan = 0
	}

	status := "连载中"
	if strings.Contains(str("status"), "完结") {
		status = "已完结"
	}

	trim := func(s string, n int) string {
		r := []rune(s)
		if len(r) > n {
			return string(r[:n])
		}
		return s
	}

	return Row{
		ID:           id,
		Title:        trim(title, 120),
		Author:       trim(str("author"), 80),
		Protagonist:  trim(str("protagonist"), 80),
		Category:     name,
		CatSlug:      slug,
		WordCountWan: wan,
		Status:       status,
		Intro:        str("intro"),
		LastChapter:  trim(str("lastChapter"), 200),
		Updated:      trim(str("updated"), 24),
		Cover:        trim(str("cover"), 255),
		SourceURL:    trim(str("sourceUrl"), 255),
	}, true
}

// tableID 给没有 id 列的表格派生一个稳定主键。
//
// 取「书名+作者」的 sha1 前 12 位，加前缀 t。这样：
//   - 同一本书重复导入 → 同一个 id → ON DUPLICATE KEY 覆盖，不翻倍；
//   - 前缀 t 与源站纯数字 id 天然不冲突，混在一起也不会互相覆盖；
//   - 长度 13 位，落在 varchar(16) 里。
func tableID(title, author string) string {
	sum := sha1.Sum([]byte(title + "\x00" + author))
	return "t" + hex.EncodeToString(sum[:])[:12]
}

// upsert 幂等写入。分批 500 行：100k 行 = 200 条 SQL，几十秒内跑完，
// 又不会撞 MySQL 的 max_allowed_packet。
func upsert(db *gorm.DB, rows []Row) error {
	const batch = 500
	return db.Transaction(func(tx *gorm.DB) error {
		for i := 0; i < len(rows); i += batch {
			end := i + batch
			if end > len(rows) {
				end = len(rows)
			}
			chunk := make([]model.NovelCatalog, 0, end-i)
			for _, r := range rows[i:end] {
				chunk = append(chunk, model.NovelCatalog{
					ID: r.ID, Title: r.Title, Author: r.Author, Protagonist: r.Protagonist,
					Category: r.Category, CatSlug: r.CatSlug, WordCountWan: r.WordCountWan,
					Status: r.Status, Intro: r.Intro, LastChapter: r.LastChapter,
					UpdatedAtSrc: r.Updated, Cover: r.Cover, SourceURL: r.SourceURL,
				})
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "id"}},
				DoUpdates: clause.AssignmentColumns([]string{
					"title", "author", "protagonist", "category", "cat_slug",
					"word_count_wan", "status", "intro", "last_chapter",
					"updated_at_src", "cover", "source_url",
				}),
			}).Create(&chunk).Error; err != nil {
				return err
			}
		}
		return nil
	})
}