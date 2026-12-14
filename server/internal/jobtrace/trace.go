// Package jobtrace captures model calls made by a queued generation task.
package jobtrace

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const maxBody = 256 << 10

type Request struct {
	Method   string
	Endpoint string
	Body     string
}

type Response struct {
	Status int
	Body   string
	Error  string
}

type Recorder struct {
	Input func(any)
	Call  func(Request) func(Response)
}

type recorderKey struct{}

func WithRecorder(ctx context.Context, recorder Recorder) context.Context {
	return context.WithValue(ctx, recorderKey{}, recorder)
}

func RecordInput(ctx context.Context, input any) {
	if recorder, ok := ctx.Value(recorderKey{}).(Recorder); ok && recorder.Input != nil {
		recorder.Input(input)
	}
}

// Do records the final payload and the gateway's reply without reading ahead or
// altering the HTTP request. The caller still owns the response body.
func Do(client *http.Client, req *http.Request, payload any, key string) (*http.Response, error) {
	recorder, ok := req.Context().Value(recorderKey{}).(Recorder)
	if !ok || recorder.Call == nil {
		return client.Do(req)
	}
	finish := recorder.Call(Request{
		Method: req.Method, Endpoint: Text(req.URL.String(), key), Body: JSON(payload, key),
	})
	resp, err := client.Do(req)
	if finish == nil {
		return resp, err
	}
	if err != nil {
		finish(Response{Error: Text(err.Error(), key)})
		return resp, err
	}
	resp.Body = &recordedBody{
		ReadCloser: resp.Body, finish: finish, status: resp.StatusCode,
		contentType: resp.Header.Get("Content-Type"), key: key,
	}
	return resp, nil
}

type recordedBody struct {
	io.ReadCloser
	finish      func(Response)
	status      int
	contentType string
	key         string
	buf         bytes.Buffer
	truncated   bool
	readError   string
}

func (r *recordedBody) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	remaining := maxBody - r.buf.Len()
	if n > remaining {
		r.truncated = true
	}
	_, _ = r.buf.Write(p[:min(n, remaining)])
	if err != nil && err != io.EOF {
		r.readError = Text(err.Error(), r.key)
	}
	return n, err
}

func (r *recordedBody) Close() error {
	err := r.ReadCloser.Close()
	if r.finish != nil {
		r.finish(Response{Status: r.status, Body: r.snapshot(), Error: r.readError})
		r.finish = nil
	}
	return err
}

func (r *recordedBody) snapshot() string {
	if strings.Contains(r.contentType, "text/event-stream") {
		var events []any
		for _, line := range strings.Split(r.buf.String(), "\n") {
			if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
				if value, ok := decode([]byte(strings.TrimSpace(data))); ok {
					events = append(events, value)
				}
			}
		}
		return JSON(map[string]any{"events": events, "truncated": r.truncated}, r.key)
	}
	if strings.HasPrefix(r.contentType, "audio/") || strings.HasPrefix(r.contentType, "image/") ||
		strings.HasPrefix(r.contentType, "video/") || strings.HasPrefix(r.contentType, "application/octet-stream") {
		return JSON(map[string]string{"contentType": r.contentType, "body": "[二进制媒体]"}, r.key)
	}
	if r.truncated {
		return `{"truncated":true,"body":"[响应超过记录上限]"}`
	}
	if value, ok := decode(r.buf.Bytes()); ok {
		return JSON(value, r.key)
	}
	return JSON(strings.TrimSpace(r.buf.String()), r.key)
}

// JSON produces a bounded copy for inspection and leaves the original values intact.
func JSON(value any, secrets ...string) string {
	if value == nil {
		return ""
	}
	raw, err := json.Marshal(clean(value, secrets))
	if err != nil {
		return ""
	}
	if len(raw) <= maxBody {
		return string(raw)
	}
	preview, _ := json.Marshal(map[string]any{
		"truncated": true,
		"preview":   strings.ToValidUTF8(string(raw[:maxBody/4]), ""),
	})
	return string(preview)
}

func decode(raw []byte) (any, bool) {
	if !json.Valid(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	return value, true
}

func clean(value any, secrets []string) any {
	switch v := value.(type) {
	case nil, bool, json.Number, float64, int, int64:
		return v
	case string:
		if strings.HasPrefix(v, "data:") || (len(v) > 4096 && encodedMedia.MatchString(v)) {
			return "[内联媒体已省略]"
		}
		return Text(v, secrets...)
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, item := range v {
			switch keyName.Replace(strings.ToLower(name)) {
			case "authorization", "apikey", "key", "cookie", "setcookie", "password", "accesstoken", "token", "refreshtoken", "clientsecret", "secret", "signature":
				out[name] = "[已隐藏]"
			case "base64", "b64json":
				out[name] = "[内联媒体已省略]"
			default:
				out[name] = clean(item, secrets)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = clean(item, secrets)
		}
		return out
	case []map[string]any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = clean(item, secrets)
		}
		return out
	default:
		raw, err := json.Marshal(v)
		if decoded, ok := decode(raw); err == nil && ok {
			return clean(decoded, secrets)
		}
		return nil
	}
}

var (
	keyName      = strings.NewReplacer("_", "", "-", "")
	encodedMedia = regexp.MustCompile(`^[0-9A-Za-z_+/=\-]+$`)
	webAddress   = regexp.MustCompile(`https?://[^\s"'<>]+`)
	credential   = regexp.MustCompile(`(?i)\b(Bearer|Basic) [A-Za-z0-9+/._=\-]+`)
)

// Text strips provider credentials and signed URL parameters from diagnostics.
func Text(s string, secrets ...string) string {
	s = webAddress.ReplaceAllStringFunc(s, func(raw string) string {
		if u, err := url.Parse(raw); err == nil && (u.User != nil || u.RawQuery != "" || u.Fragment != "") {
			u.User = nil
			u.RawQuery, u.Fragment, u.RawFragment = "", "", ""
			u.ForceQuery = false
			return u.String()
		}
		return raw
	})
	s = credential.ReplaceAllString(s, "$1 [已隐藏]")
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[已隐藏]")
		}
	}
	if len(s) > 64<<10 {
		s = strings.ToValidUTF8(s[:64<<10], "") + " [已截断]"
	}
	return s
}
