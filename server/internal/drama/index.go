// 本地短剧索引：给「上游搜索失灵」兜底。
//
// 背景（2026-11-11 实测）：上游 /search 对**任何关键词**都回
// {"results":[],"pagination":{"total":1}}，连它自己文档里的示例词「短剧」、
// 以及排行榜第一名的完整片名都搜不到 —— 说明是源站搜索索引挂了，
// 不是我们参数写错（keyword 是文档规定且回显正确的）。
//
// 但搜索框在页面上是主入口，不能就这么摆着。做法：
//  1. Rank / List 每次返回的剧集都顺手灌进这里的 map —— 用户逛过的页面
//     越多，本地库越全，零额外请求；
//  2. 首次搜索落空时后台预热一遍（顶级分类各抓几页 + 各榜前几页），
//     把常用库填到几百部，够日常搜剧名；
//  3. 上游哪天恢复了，Search 里「有结果就直接用上游」，这里自动退成兜底。
//
// 纯内存、无持久化：数据本身是公开只读的目录信息，重启重建成本很低，
// 落库反而要处理过期与重复。
package drama

import (
	"sort"
	"strings"
	"sync"
)

// indexMax 单次搜索最多返回多少条。前端是卡片网格，超过这个数也没人翻。
const indexMax = 60

// Index 内存剧集索引。零值不可用，用 newIndex 构造。
type Index struct {
	mu    sync.RWMutex
	byID  map[string]Series
	order []string // 插入顺序，用于让「同分」的结果保持稳定
}

func newIndex() *Index {
	return &Index{byID: make(map[string]Series, 512)}
}

// Add 批量写入（已存在则覆盖，索引里存的是最新一份元数据）。
func (ix *Index) Add(list []Series) {
	if ix == nil || len(list) == 0 {
		return
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, s := range list {
		id := strings.TrimSpace(s.SeriesID)
		if id == "" || strings.TrimSpace(s.Name) == "" {
			continue
		}
		if _, ok := ix.byID[id]; !ok {
			ix.order = append(ix.order, id)
		}
		ix.byID[id] = s
	}
}

// Size 当前索引到的剧集数（诊断用）。
func (ix *Index) Size() int {
	if ix == nil {
		return 0
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.byID)
}

// Search 在本地库里按剧名 / 标签匹配。
//
// 命中优先级：剧名开头命中 > 剧名包含 > 标签包含。同一档内保持插入顺序，
// 这样同一个词多次搜出来的排列是稳定的（不会因为 map 遍历顺序而抖）。
func (ix *Index) Search(keyword string) []Series {
	if ix == nil {
		return nil
	}
	kw := strings.ToLower(strings.TrimSpace(keyword))
	if kw == "" {
		return nil
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()

	type hit struct {
		s Series
		p int
	}
	hits := make([]hit, 0, 16)
	for _, id := range ix.order {
		s, ok := ix.byID[id]
		if !ok {
			continue
		}
		name := strings.ToLower(s.Name)
		switch {
		case strings.HasPrefix(name, kw):
			hits = append(hits, hit{s, 0})
		case strings.Contains(name, kw):
			hits = append(hits, hit{s, 1})
		default:
			for _, tag := range s.Tags {
				if strings.Contains(strings.ToLower(tag), kw) {
					hits = append(hits, hit{s, 2})
					break
				}
			}
		}
	}
	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].p < hits[j].p })
	if len(hits) > indexMax {
		hits = hits[:indexMax]
	}
	out := make([]Series, len(hits))
	for i, h := range hits {
		out[i] = h.s
	}
	return out
}