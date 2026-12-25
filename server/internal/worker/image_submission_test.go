package worker

import (
	"testing"

	"qianfilm/internal/model"
)

func TestCanvasImageCancellationClosesAtSubmission(t *testing.T) {
	job := &model.Job{Kind: "canvas-node", Status: "running", Input: `{"targets":[{"kind":"image","canvasNodeId":"picture"}]}`}
	if !Public(job).Cancelable {
		t.Fatal("image preparation should remain cancellable")
	}
	job.Input = `{"imageSubmitted":true,"targets":[{"kind":"image","canvasNodeId":"picture"}]}`
	if Public(job).Cancelable || !RemoteSubmitted(job.Input) {
		t.Fatal("a submitted image request should reject cancellation")
	}
}
