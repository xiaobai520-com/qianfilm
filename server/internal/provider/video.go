package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/jobtrace"
)

func apperrImage(msg string) error { return apperr.WithStatus(502, msg) }

// RequestJSONWithHeader 带额外请求头的 JSON 请求（DashScope 需要 X-DashScope-Async）。
func RequestJSONWithHeader(ctx context.Context, httpc *http.Client, rawURL, key string, body any, timeout time.Duration, maxBytes int64, extra map[string]string) (map[string]any, error) {
	// 复用 RequestJSON：把 extra 头暂存到包级变量会污染并发，
	// 这里独立实现一遍请求体（错误映射一致）。
	target := rawURL
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ctx2, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
		encoded, _ := json.Marshal(body)
		reader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequestWithContext(ctx2, method, target, reader)
	if err != nil {
		return nil, apperr.New("模型服务地址配置无效")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := jobtrace.Do(httpc, req, body, key)
	if err != nil {
		if errors.Is(ctx2.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return nil, WithGenerationFailure(apperr.WithStatus(502, "模型请求超时，未自动重试。请核查服务商调用记录后再重试。"), "generation_timeout")
		}
		return nil, apperr.WithStatus(502, "无法连接模型服务，未自动重试。请检查本机网络；生成请求可能已被接收，重试前请核查调用记录。")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 复用统一映射：包含内容审核识别、5xx 服务商错误码，避免两处文案漂移。
		return nil, providerStatusError(resp)
	}
	data, err := readAll(resp, maxBytes)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if json.Unmarshal(data, &out) != nil {
		return nil, apperr.WithStatus(502, "模型服务返回的内容不是 JSON")
	}
	return out, nil
}
