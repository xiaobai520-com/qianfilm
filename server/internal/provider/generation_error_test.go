package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestGenerationCopyrightRestriction(t *testing.T) {
	const requestID = "02179757392640200000000000000000000ffffac175a4582f33f"
	const original = "The request failed because the output video may be related to copyright restrictions. Request id: " + requestID
	for _, message := range []string{original, "HTTP 400：" + original, providerStatusError(&http.Response{
		StatusCode: http.StatusForbidden,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"` + original + `"}}`)),
	}).Error()} {
		translated := GenerationErrorMessage(message)
		if !strings.Contains(translated, "未通过版权审核") || !strings.Contains(translated, requestID) || strings.Contains(translated, "copyright restrictions") {
			t.Errorf("unexpected message: %s", translated)
		}
	}
}

func TestSensitiveContentErrorsHideProviderDetails(t *testing.T) {
	const private = "private user content request id: hidden-id"
	const input = `{"error":{"code":"InputTextSensitiveContentDetected","message":"` + private + `"}}`
	const wrapped = `{"error":{"message":"HTTP 400: {\"error\":{\"code\":\"InputTextSensitiveContentDetected\",\"message\":\"` + private + `\"}}"}}`
	for _, body := range []string{input, wrapped} {
		err := providerStatusError(&http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(body))})
		if GenerationFailureCode(err) != "prompt_policy_violation" || err.Error() != moderationMessage("prompt_policy_violation") {
			t.Fatalf("input moderation details escaped sanitization: %v", err)
		}
	}
	err := videoTaskFailure("FAILED", "task_private", map[string]any{
		"error": map[string]any{"code": "OutputVideoSensitiveContentDetected", "message": private},
	}, "test-key")
	if GenerationFailureCode(err) != "content_policy_violation" || err.Error() != moderationMessage("content_policy_violation") {
		t.Fatalf("output moderation details escaped sanitization: %v", err)
	}
	const batch = "已完成 2/3 张，1 张失败："
	if got := GenerationErrorMessage(batch + "HTTP 400：" + input); got != batch+moderationMessage("prompt_policy_violation") {
		t.Fatalf("historical error did not preserve batch progress safely: %s", got)
	}
}

func TestStoryWorkspacePromptsIncludeSafetyGuidance(t *testing.T) {
	for _, mode := range []string{"whole", "episodic", "canvas"} {
		for _, kind := range []string{"outline", "next-episode", "rewrite", "assets"} {
			messages := TextMessages(kind, TextProject{CreationMode: mode}, TextEpisode{}, nil)
			if got := strings.Contains(strOf(messages[0]["content"]), storyContentGuidance); got != (mode != "canvas") {
				t.Errorf("unexpected safety guidance for %s/%s: %v", mode, kind, got)
			}
		}
		messages := compactStoryboardMessages(map[string]any{"creationMode": mode}, nil, ShotPlan{}, "shots")
		if got := strings.Contains(strOf(messages[0]["content"]), storyContentGuidance); got != (mode != "canvas") {
			t.Errorf("unexpected storyboard safety guidance for %s: %v", mode, got)
		}
	}
	local := map[string]any{"creationMode": "canvas", "storyboardWorkspace": "whole"}
	if messages := compactStoryboardMessages(local, nil, ShotPlan{}, "shot-layout"); !strings.Contains(strOf(messages[0]["content"]), storyContentGuidance) {
		t.Error("scoped storyboard lost the source workspace safety guidance")
	}
}

func TestGenerationImageFailureAndSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"copyright", `{"error":{"code":"OutputVideoCopyrightDetection","message":"private https://upstream.invalid/token"}}`, "copyright_restricted", 400},
		{"prompt", `{"error":{"code":"InputTextContentSensitive","message":"private prompt"}}`, "prompt_policy_violation", 200},
		{"safety", `{"data":[{"error":{"code":"content_policy_violation"}}]}`, "content_policy_violation", 200},
		{"input", `{"data":{"error":{"code":"InputImageContentSensitive"}}}`, "input_policy_violation", 200},
		{"busy", `{}`, "service_busy", 503},
		{"limit", `{}`, "rate_limited", 429},
		{"parameter", `{"error":{"code":"UnsupportedParameter"}}`, "unsupported_parameter", 400},
		{"timeout", `{}`, "generation_timeout", 504},
		{"unknown", `{"error":{"code":"unknown_product_error","message":"private raw detail"}}`, "", 400},
		{"success", `{"data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg=="}]}`, "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var submissions atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Error("expected a generation POST")
				}
				submissions.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			cfg := &Config{Mode: "live", ImageProvider: "compatible", ImageModel: "gpt-image-1", ImageBase: upstream.URL, ImageKey: "private-key"}
			result, err := GenerateImageSized(context.Background(), upstream.Client(), cfg, "scene", "test", "a meadow", nil, t.TempDir(), "1:1")
			if (err == nil) != (tc.name == "success") || GenerationFailureCode(err) != tc.code {
				t.Fatalf("unexpected generation outcome: result=%v code=%q err=%v", result, GenerationFailureCode(err), err)
			}
			if submissions.Load() != 1 {
				t.Fatalf("expected one submission, got %d", submissions.Load())
			}
		})
	}
}

func TestVideoPollErrorsAreNotGenerationFailures(t *testing.T) {
	var submissions, polls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			submissions.Add(1)
			_, _ = io.WriteString(w, `{"id":"test-task"}`)
			return
		}
		switch polls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"server_error"}}`)
		case 2:
			_, _ = io.WriteString(w, `{"status":"failed","code":"fail_to_fetch_task","message":"query unavailable"}`)
		case 3:
			_, _ = io.WriteString(w, `{"status":"UNKNOWN"}`)
		default:
			_, _ = io.WriteString(w, `{"result":{"status":"FAILED","error":{"code":"OutputVideoCopyrightDetection","message":"private detail"}}}`)
		}
	}))
	defer upstream.Close()
	cfg := &Config{VideoBase: upstream.URL, VideoKey: "test", VideoTimeout: 1000, VideoPollMs: 1}
	_, err := generateSeedance(context.Background(), upstream.Client(), cfg, "", t.TempDir(), map[string]any{"model": "test"}, "test", "test", VideoOptions{})
	if GenerationFailureCode(err) != "copyright_restricted" || submissions.Load() != 1 || polls.Load() != 4 {
		t.Fatalf("only an explicit terminal status should fail the task: submissions=%d polls=%d err=%v", submissions.Load(), polls.Load(), err)
	}
}

func TestGenerationPublicMessagesAreSafe(t *testing.T) {
	for code, message := range generationMessages {
		if strings.ContainsAny(message, "\r\n") || utf8.RuneCountInString(message) > 500 {
			t.Fatalf("invalid user message for %s", code)
		}
	}
	const mixed = "copyright_restricted,content_policy_violation"
	if GenerationPublicCode(mixed) != "mixed_generation_failures" || GenerationUserMessage(mixed) != "批次中确认的失败原因：生成内容可能涉及版权限制。生成内容未通过安全审核。" {
		t.Fatal("both confirmed reasons should survive a mixed batch")
	}
	if GenerationUserMessage("copyright_restricted,https://example.invalid/debug") != "" {
		t.Fatal("only allowlisted codes may generate a user message")
	}
}

func TestImageRequestUsesSelectedModelTimeout(t *testing.T) {
	cfg := &Config{Mode: "live", ImageProvider: "compatible", ImageBase: "https://provider.example", ImageKey: "test",
		ImageTimeoutSeconds: 12, ImageModelTimeouts: map[string]int{"gpt-image-1": 4}}
	for model, seconds := range map[string]int{"gpt-image-1": 4, "gpt-image-2": 12} {
		cfg.ImageModel = model
		client := &http.Client{Transport: generationTestTransport(func(r *http.Request) (*http.Response, error) {
			deadline, ok := r.Context().Deadline()
			remaining, wanted := time.Until(deadline), time.Duration(seconds)*time.Second
			if !ok || remaining > wanted || remaining < wanted-time.Second {
				t.Errorf("model %s request deadline remaining %v, want close to %v", model, remaining, wanted)
			}
			return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"stop after checking deadline"}}`))}, nil
		})}
		_, err := GenerateImageSized(context.Background(), client, cfg, "scene", "test", "a meadow", nil, t.TempDir(), "1:1")
		if err == nil || !strings.Contains(err.Error(), "stop after checking deadline") {
			t.Fatalf("test did not reach the actual image generation request: %v", err)
		}
	}
}

type generationTestTransport func(*http.Request) (*http.Response, error)

func (f generationTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVideoSubmissionAndResult(t *testing.T) {
	for _, rejected := range []bool{true, false} {
		var posts, polls, downloads int
		client := &http.Client{Transport: generationTestTransport(func(r *http.Request) (*http.Response, error) {
			var body string
			switch r.URL.Path {
			case "/contents/generations/tasks":
				posts++
				body = `{"id":"test-task"}`
				if rejected {
					body = `{"id":"test-task","status":"failed","error":{"code":"content_policy_violation"}}`
				}
			case "/contents/generations/tasks/test-task":
				polls++
				body = `{"status":"succeeded","content":{"video_url":"https://provider.example/result.mp4"}}`
			case "/result.mp4":
				downloads++
				body = "\x00\x00\x00\x10ftypisom"
			default:
				t.Fatalf("unexpected request: %s", r.URL.Path)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		cfg := &Config{VideoBase: "https://provider.example", VideoKey: "test", VideoTimeout: 1000, VideoPollMs: 1}
		var created string
		result, err := generateSeedance(context.Background(), client, cfg, "", t.TempDir(), map[string]any{"model": "test"}, "test", "test", VideoOptions{
			OnCreated: func(checkpoint map[string]any) { created = strOf(checkpoint["id"]) },
		})
		if posts != 1 || created != "test-task" {
			t.Fatalf("submission changed: posts=%d checkpoint=%q", posts, created)
		}
		if rejected {
			if GenerationFailureCode(err) != "content_policy_violation" || polls != 0 || downloads != 0 {
				t.Fatalf("immediate video rejection was lost: polls=%d downloads=%d err=%v", polls, downloads, err)
			}
		} else if err != nil || result["video"] != "/media/test.mp4" || polls != 1 || downloads != 1 {
			t.Fatalf("normal video generation changed: result=%v polls=%d downloads=%d err=%v", result, polls, downloads, err)
		}
	}
}
