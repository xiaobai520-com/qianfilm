package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"qianfilm/internal/canvas"
	"qianfilm/internal/jobtrace"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

func TestReferenceAudioDurationFailure(t *testing.T) {
	const raw = `{"error":{"code":"InvalidParameter","message":"The parameter audio duration (seconds) specified in the request must be greater than or equal to 1.8 for model doubao-seedance-2-5-flash in r2v. Request id: fixture-request","param":"content[6]","type":"BadRequest"}}`
	const friendly = "参考音频太短，每段至少需要 1.8 秒。请更换或延长参考音频后重试。"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, raw)
	}))
	t.Cleanup(upstream.Close)
	var recorded jobtrace.Response
	ctx := jobtrace.WithRecorder(context.Background(), jobtrace.Recorder{
		Call: func(jobtrace.Request) func(jobtrace.Response) {
			return func(response jobtrace.Response) { recorded = response }
		},
	})

	_, err := provider.RequestJSON(ctx, upstream.Client(), upstream.URL+"/videos", "", map[string]any{}, time.Second, 4096)
	if err == nil || canvasNodeKindError("video", err).Error() != friendly {
		t.Fatalf("got %v, want %q", err, friendly)
	}
	if recorded.Status != http.StatusBadRequest || !strings.Contains(recorded.Body, "fixture-request") {
		t.Fatal("the model trace should retain the upstream response for diagnosis")
	}

	const summary = "已完成 0/1 个节点，1 个失败："
	const oldMessage = "HTTP 400：" + raw
	input, err := json.Marshal(map[string]any{"targets": []map[string]any{{
		canvas.TargetNodeID: "video-node", canvas.TargetNodeKind: "video",
		canvas.TargetStatus: "failed", canvas.TargetError: oldMessage,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	job := model.Job{Kind: "canvas-node", Status: "completed", Error: summary + oldMessage, Input: string(input)}
	public := Public(&job)
	if public.Error != summary+friendly || len(public.CanvasSteps) != 1 || public.CanvasSteps[0].Error != friendly {
		t.Fatalf("legacy job returned %q with steps %+v", public.Error, public.CanvasSteps)
	}
}
