package provider

import (
	"encoding/json"
	"strings"
)

// parseStructuredJSON 对齐原项目 structured-json.mjs 的 parseStructuredJSON：
// 接受 compatible JSON 端点的纯格式缺陷，但绝不凭空补值、也不在 EOF 处
// 强行闭合未完成的结果。唯一的结构性恢复是：在下一个数组对象开始前补一个
// 对象终止符 }，以及删除对象/数组末尾多余的逗号。
//
// 这是真实模型输出（尤其 deepseek 等常带 ```json 围栏、或 JSON 对象/数组
// 尾逗号）能否被正确识别为成功的关键。原版若缺失此逻辑，几乎所有真实
// 模型的输出都会被误判为「模型没有返回有效的结构化结果」。
func parseStructuredJSON(input string) (map[string]any, error) {
	source := strings.TrimSpace(strings.TrimPrefix(input, "\uFEFF"))
	// 剥离 markdown 代码块围栏 ```json ... ``` 或 ``` ... ```
	if fenced, ok := stripFence(source); ok {
		source = fenced
	}
	if m, err := parseJSONMap(source); err == nil {
		return m, nil
	}
	// JSON.parse 失败后做 token 级格式化缺陷恢复（对齐原版 tokenizer）。
	repaired := repairStructuredJSON(source)
	if repaired == "" {
		return nil, errNotStructuredJSON
	}
	return parseJSONMap(repaired)
}

var errNotStructuredJSON = errApp("模型没有返回有效的结构化结果，本次未修改项目。")

func errApp(msg string) error {
	return &structuredJSONError{msg: msg}
}

type structuredJSONError struct{ msg string }

func (e *structuredJSONError) Error() string { return e.msg }

func stripFence(source string) (string, bool) {
	if !strings.HasPrefix(source, "```") {
		return "", false
	}
	// 去掉开头的 ``` 或 ```json
	rest := source[3:]
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		first := strings.TrimSpace(rest[:i])
		if first == "" || strings.EqualFold(first, "json") {
			rest = rest[i+1:]
		} else {
			return "", false
		}
	}
	// 去掉结尾的 ```
	if strings.HasSuffix(rest, "```") {
		rest = strings.TrimSuffix(rest, "```")
	}
	return strings.TrimSpace(rest), true
}

func parseJSONMap(source string) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(source), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// token 类型与位置，对齐原版 tokens 结构。
type sjToken struct {
	typ   byte // '{' '}' '[' ']' ':' ',' '"'(string) 'L'(literal)
	start int
	end   int
}

// repairStructuredJSON 复刻原版 tokenizer + 恢复逻辑。返回修复后的字符串，
// 无法修复时返回 ""（调用方据此报统一错误）。
func repairStructuredJSON(source string) string {
	tokens, ok := tokenizeStructuredJSON(source)
	if !ok {
		return ""
	}
	type edit struct {
		at     int
		remove int
		add    string
	}
	var edits []edit
	index := 0
	var value func(inArray bool, depth int) bool

	is := func(t byte) bool { return index < len(tokens) && tokens[index].typ == t }
	need := func(t byte) bool {
		if !is(t) {
			return false
		}
		index++
		return true
	}

	value = func(inArray bool, depth int) bool {
		if depth > 64 {
			return false
		}
		if index >= len(tokens) {
			return false
		}
		switch tokens[index].typ {
		case '"', 'L':
			index++
			return true
		case '[':
			index++
			if is(']') {
				index++
				return true
			}
			for {
				if !value(true, depth+1) {
					return false
				}
				if is(']') {
					index++
					return true
				}
				if !need(',') {
					return false
				}
				if is(']') { // 尾逗号
					comma := tokens[index-1]
					edits = append(edits, edit{at: comma.start, remove: 1, add: ""})
					index++
					return true
				}
			}
		case '{':
			index++
			if is('}') {
				index++
				return true
			}
			for {
				if !need('"') {
					return false
				}
				if !need(':') {
					return false
				}
				if !value(false, depth+1) {
					return false
				}
				if is('}') {
					index++
					return true
				}
				if is(',') && index+1 < len(tokens) && tokens[index+1].typ == '{' && inArray {
					edits = append(edits, edit{at: tokens[index].start, remove: 0, add: "}"})
					return true
				}
				if !need(',') {
					return false
				}
				if is('}') { // 尾逗号
					comma := tokens[index-1]
					edits = append(edits, edit{at: comma.start, remove: 1, add: ""})
					index++
					return true
				}
			}
		}
		return false
	}

	if !value(false, 0) {
		return ""
	}
	if index != len(tokens) || len(edits) == 0 || len(edits) > 32 {
		return ""
	}
	// 从后往前应用编辑（避免偏移）。
	out := source
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		out = out[:e.at] + e.add + out[e.at+e.remove:]
	}
	return out
}

// tokenizeStructuredJSON 对齐原版 tokenizer：逐个 token 用 JSON 校验，
// 任何非法的 token 都导致整体失败（返回 ok=false）。
func tokenizeStructuredJSON(source string) ([]sjToken, bool) {
	var tokens []sjToken
	at := 0
	n := len(source)
	for at < n {
		start := at
		c := source[at]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			at++
			continue
		}
		switch c {
		case '{', '}', '[', ']', ':', ',':
			tokens = append(tokens, sjToken{typ: c, start: start, end: at + 1})
			at++
			continue
		case '"':
			at++
			closed := false
			for at < n {
				if source[at] == '\\' {
					at += 2
					continue
				}
				if source[at] == '"' {
					at++
					closed = true
					break
				}
				at++
			}
			if !closed {
				return nil, false
			}
			// 校验该字符串片段是合法 JSON 字符串
			var s string
			if err := json.Unmarshal([]byte(source[start:at]), &s); err != nil {
				return nil, false
			}
			tokens = append(tokens, sjToken{typ: '"', start: start, end: at})
			continue
		}
		// literal：读到下一个分隔符
		for at < n && !strings.ContainsRune(" \t\n\r[]{},:", rune(source[at])) {
			at++
		}
		if at == start {
			return nil, false
		}
		var lit any
		if err := json.Unmarshal([]byte(source[start:at]), &lit); err != nil {
			return nil, false
		}
		tokens = append(tokens, sjToken{typ: 'L', start: start, end: at})
	}
	return tokens, true
}
