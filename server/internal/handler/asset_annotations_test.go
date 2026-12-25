package handler

import (
	"encoding/json"
	"testing"

	"qianfilm/internal/domain"
)

func TestApplyAssetAnnotations(t *testing.T) {
	const image = "/media/11111111111111111111111111111111.png"
	asset := &domain.Asset{Kind: "scene", Image: image}
	patch := json.RawMessage(`{"source":"` + image + `","points":[{"id":"door","name":"门口","x":54,"y":32,"tail":{"x":12,"y":70}}]}`)
	if err := applyAssetAnnotations(asset, patch); err != nil || asset.ImageAnnotations == nil || asset.ImageAnnotations.Points[0].Tail.X != 12 {
		t.Fatalf("arrow annotation did not persist: %+v, %v", asset.ImageAnnotations, err)
	}
	asset.Image = "/media/22222222222222222222222222222222.png"
	if err := applyAssetAnnotations(asset, patch); err == nil {
		t.Fatal("accepted annotations for a replaced scene image")
	}
	if err := applyAssetAnnotations(asset, json.RawMessage(`null`)); err != nil || asset.ImageAnnotations != nil {
		t.Fatalf("could not clear annotations: %v", err)
	}
}
