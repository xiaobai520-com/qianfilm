package handler

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"qianfilm/internal/apperr"
	"qianfilm/internal/domain"
	"qianfilm/internal/provider"
	"qianfilm/internal/storage"
)

// A new cell must come from the scene's saved grid at the requested size.
// Only the server chooses the path for the cropped image.
func resolveShotSceneCell(p *domain.Project, saved, input *domain.ShotSceneCell) (*domain.ShotSceneCell, error) {
	if input == nil {
		return nil, nil
	}
	cell := *input
	cell.GridURL = normalizeMediaRef(cell.GridURL)
	if saved != nil && saved.AssetID == cell.AssetID && saved.Count == cell.Count && saved.Index == cell.Index &&
		normalizeMediaRef(saved.GridURL) == cell.GridURL && saved.URL != "" {
		return saved, nil
	}
	_, _, label := provider.SceneGridCell(cell.Count, cell.Index)
	asset, err := assetOf(p, cell.AssetID)
	if err != nil || asset.Kind != "scene" || asset.Archived || label == "" {
		return nil, apperr.New("场景机位选择无效")
	}
	view := asset.SceneViews[strconv.Itoa(cell.Count)]
	gridURL := strOf(view)
	if entry, ok := view.(map[string]any); ok {
		gridURL = strOf(entry["url"])
	}
	gridURL = normalizeMediaRef(gridURL)
	if gridURL == "" {
		return nil, apperr.Conflict(fmt.Sprintf("暂无 %d 宫格图片", cell.Count))
	}
	if cell.GridURL != gridURL {
		return nil, apperr.Conflict("场景机位图已更新，请重新选择一格")
	}
	if ext := filepath.Ext(cell.GridURL); ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" {
		return nil, apperr.New("场景机位图需要 PNG、JPEG 或 WebP 图片")
	}
	if _, err := provider.MediaPath(cell.GridURL, ""); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("scene-cell:%s:%s:%d:%d", p.ID, cell.GridURL, cell.Count, cell.Index)))
	cell.URL = fmt.Sprintf("/media/%x.jpg", sum[:16])
	return &cell, nil
}

// Camera cells may come from a legacy main image that is itself a grid
// (sceneViews missing). The user explicitly picked a cell, so trust that
// grid URL and crop it into a clean single-camera image.
func resolveCameraCell(p *domain.Project, input *domain.ShotSceneCell) (*domain.ShotSceneCell, error) {
	if input == nil {
		return nil, nil
	}
	cell := *input
	cell.GridURL = normalizeMediaRef(cell.GridURL)
	_, _, label := provider.SceneGridCell(cell.Count, cell.Index)
	asset, err := assetOf(p, cell.AssetID)
	if err != nil || asset.Kind != "scene" || asset.Archived || label == "" {
		return nil, apperr.New("场景机位选择无效")
	}
	view := asset.SceneViews[strconv.Itoa(cell.Count)]
	gridURL := strOf(view)
	if entry, ok := view.(map[string]any); ok {
		gridURL = strOf(entry["url"])
	}
	gridURL = normalizeMediaRef(gridURL)
	if gridURL == "" && normalizeMediaRef(asset.Image) == cell.GridURL {
		gridURL = cell.GridURL
	}
	if gridURL == "" {
		return nil, apperr.Conflict(fmt.Sprintf("暂无 %d 宫格图片", cell.Count))
	}
	if cell.GridURL != gridURL {
		return nil, apperr.Conflict("场景机位图已更新，请重新选择一格")
	}
	if ext := filepath.Ext(cell.GridURL); ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" {
		return nil, apperr.New("场景机位图需要 PNG、JPEG 或 WebP 图片")
	}
	if _, err := provider.MediaPath(cell.GridURL, ""); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("staging-camera:%s:%s:%d:%d", p.ID, cell.GridURL, cell.Count, cell.Index)))
	cell.URL = fmt.Sprintf("/media/%x.jpg", sum[:16])
	return &cell, nil
}

func (h *ShotHandler) cropSceneCell(ctx context.Context, cell *domain.ShotSceneCell) error {
	uploadCtx := ctx
	dst, err := provider.MediaPath(cell.URL, h.mediaDir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dst); err == nil && info.Size() > 0 {
		return nil
	}
	src, err := provider.MediaFile(cell.GridURL, h.mediaDir)
	if err != nil {
		return err
	}
	cols, rows, _ := provider.SceneGridCell(cell.Count, cell.Index)
	col, row := cell.Index%cols, cell.Index/cols
	// Use the true pixel boundaries even when the source dimensions don't divide evenly.
	x := fmt.Sprintf("floor(iw*%d/%d)", col, cols)
	y := fmt.Sprintf("floor(ih*%d/%d)", row, rows)
	w := fmt.Sprintf("floor(iw*%d/%d)-%s", col+1, cols, x)
	height := fmt.Sprintf("floor(ih*%d/%d)-%s", row+1, rows, y)
	filter := fmt.Sprintf("crop=%s:%s:%s:%s:exact=1", w, height, x, y)
	ffmpeg := h.ffmpeg
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	tmp, err := os.CreateTemp(h.mediaDir, "scene-cell-*.jpg")
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-y", "-i", src,
		"-vf", filter, "-frames:v", "1", "-q:v", "2", "-threads", "1", "-update", "1", tmp.Name()).Run(); err != nil {
		return apperr.WithStatus(http.StatusUnprocessableEntity, "无法裁切场景机位图，请检查原图后重试")
	}
	info, err := os.Stat(tmp.Name())
	if err != nil || info.Size() == 0 {
		return apperr.WithStatus(http.StatusUnprocessableEntity, "裁切场景机位图未生成图片")
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		// A concurrent request may already have published the same crop.
		if info, statErr := os.Stat(dst); statErr == nil && info.Size() > 0 {
			return nil
		}
		return err
	}
	storage.Upload(uploadCtx, dst, cell.URL, "image/jpeg")
	return nil
}

func canonicalSceneViews(views []string) []string {
	var out []string
	for _, url := range views {
		if url = normalizeMediaRef(url); url != "" {
			out = append(out, url)
		}
	}
	return out
}
