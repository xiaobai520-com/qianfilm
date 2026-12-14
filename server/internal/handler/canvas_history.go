package handler

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/canvas"
	"qianfilm/internal/domain"
	"qianfilm/internal/model"
	"qianfilm/internal/recycle"
)

type canvasMediaSnapshot struct {
	Node       domain.CanvasNode   `json:"node"`
	Edges      []domain.CanvasEdge `json:"edges,omitempty"`
	URL        string              `json:"url"`
	OutputOnly bool                `json:"outputOnly,omitempty"`
}

// canvasMediaURL reads the saved result, including outputs from older canvas saves.
func canvasMediaURL(project *domain.Project, node domain.CanvasNode, port string) string {
	if node.Type == "asset" || node.Type == "shot" {
		return normalizeMediaRef(strOf(canvas.Item(project, node)[port]))
	}
	data := node.Data
	if media := normalizeMediaRef(strOf(data[port+"Url"])); media != "" {
		return media
	}
	outputs, _ := data["outputs"].(map[string]any)
	output, _ := outputs[port].(map[string]any)
	value, _ := output["value"].(map[string]any)
	if media := normalizeMediaRef(strOf(value["url"])); media != "" {
		return media
	}
	if port == "image" {
		switch node.Kind {
		case "image", "imageEdit", "cover", "storyboard":
			if media := normalizeMediaRef(strOf(data["url"])); media != "" {
				return media
			}
			if cells, _ := data["cells"].([]any); len(cells) > 0 {
				cell, _ := cells[0].(map[string]any)
				return normalizeMediaRef(strOf(cell["url"]))
			}
		}
	}
	return ""
}

func saveCanvasMediaHistory(tx *gorm.DB, owner string, project, previous *domain.Project) error {
	var oldNodes, newNodes []domain.CanvasNode
	if previous.Canvas != nil {
		oldNodes = previous.Canvas.Nodes
	}
	if project.Canvas != nil {
		newNodes = project.Canvas.Nodes
	}
	oldByID := make(map[string]domain.CanvasNode, len(oldNodes))
	for _, node := range oldNodes {
		oldByID[node.ID] = node
	}
	newByID := make(map[string]domain.CanvasNode, len(newNodes))
	var addedMedia []string
	for _, node := range newNodes {
		newByID[node.ID] = node
		for _, port := range []string{"image", "video"} {
			media := canvasMediaURL(project, node, port)
			if media != "" && media != canvasMediaURL(previous, oldByID[node.ID], port) {
				addedMedia = append(addedMedia, node.ID)
				break
			}
		}
	}
	if len(addedMedia) > 0 {
		// Undo can put a node back through the regular canvas save endpoint.
		var entries []model.RecycleItem
		if err := tx.Select("id", "kind", "canvas_node_id", "media_url", "payload").Where(
			"owner_id = ? AND project_id = ? AND kind IN ? AND canvas_node_id IN ?",
			owner, project.ID, []string{recycle.CanvasImage, recycle.CanvasVideo}, addedMedia,
		).Find(&entries).Error; err != nil {
			return err
		}
		var restored []string
		for _, entry := range entries {
			media := entry.MediaURL
			if media == "" {
				var snapshot canvasMediaSnapshot
				if json.Unmarshal([]byte(entry.Payload), &snapshot) == nil {
					media = snapshot.URL
				}
			}
			port := strings.TrimPrefix(entry.Kind, "canvas_")
			if media != "" && media == canvasMediaURL(project, newByID[entry.CanvasNodeID], port) {
				restored = append(restored, entry.ID)
			}
		}
		if len(restored) > 0 {
			if err := tx.Delete(&model.RecycleItem{}, "id IN ?", restored).Error; err != nil {
				return err
			}
		}
	}

	now := time.Now().UTC()
	removedEdges := make(map[string][]domain.CanvasEdge)
	if previous.Canvas != nil {
		for _, edge := range previous.Canvas.Edges {
			if _, present := newByID[edge.From]; !present {
				removedEdges[edge.From] = append(removedEdges[edge.From], edge)
			}
			if _, present := newByID[edge.To]; !present {
				removedEdges[edge.To] = append(removedEdges[edge.To], edge)
			}
		}
	}
	var entries []model.RecycleItem
	for _, node := range oldNodes {
		current, stillPresent := newByID[node.ID]
		for _, port := range []string{"video", "image"} {
			media := canvasMediaURL(previous, node, port)
			if media == "" || (stillPresent && canvasMediaURL(project, current, port) != "") {
				continue
			}
			snapshot := canvasMediaSnapshot{Node: node, URL: media, OutputOnly: stillPresent, Edges: removedEdges[node.ID]}
			payload, err := json.Marshal(snapshot)
			if err != nil {
				return err
			}
			kind, fallbackLabel := recycle.CanvasImage, "图片"
			if port == "video" {
				kind, fallbackLabel = recycle.CanvasVideo, "视频"
			}
			entries = append(entries, model.RecycleItem{
				ID: newID(), OwnerID: owner, ProjectID: project.ID, ProjectTitle: clipText(project.Title, 160),
				Kind: kind, Label: clipText(orDefault(strings.TrimSpace(node.Title), fallbackLabel), 160),
				CanvasNodeID: node.ID, MediaURL: canvasHistoryPreview(media),
				Size: 1, Payload: string(payload), CreatedAt: now, ExpiresAt: recycle.Expiry(now),
			})
			// The deleted node snapshot includes its other outputs, such as a video cover.
			if !stillPresent {
				break
			}
		}
	}
	return recycle.Save(tx, entries)
}

func canvasHistoryPreview(ref string) string {
	if len(ref) > 512 {
		return ""
	}
	if strings.HasPrefix(ref, "/media/") {
		return ref
	}
	if parsed, err := url.Parse(ref); err == nil && parsed.Host != "" && parsed.User == nil &&
		(parsed.Scheme == "https" || parsed.Scheme == "http") {
		return ref
	}
	return ""
}

func (h *RecycleHandler) restoreCanvasMedia(owner, projectID, itemID string, revision int64) (*domain.Project, string, error) {
	var nodeID string
	project, err := h.Projects.UpdateOwnedTx(projectID, owner, revision, func(tx *gorm.DB, p *domain.Project) error {
		if p.Archived || p.CreationMode != "canvas" {
			return apperr.Conflict("请在未归档的原画布中恢复素材")
		}
		var item model.RecycleItem
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&item,
			"id = ? AND owner_id = ? AND project_id = ? AND expires_at > ?", itemID, owner, projectID, time.Now(),
		).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.NotFound("历史素材不存在或已恢复")
			}
			return err
		}
		var saved canvasMediaSnapshot
		if !recycle.IsCanvasMedia(item.Kind) || json.Unmarshal([]byte(item.Payload), &saved) != nil || saved.Node.ID == "" || saved.URL == "" {
			return apperr.Conflict("历史素材无法读取")
		}
		restoredID, err := restoreCanvasSnapshot(p, item.Kind, saved)
		if err != nil {
			return err
		}
		if restoredID == saved.Node.ID && len(saved.Edges) != 0 {
			waitingEdges := restoreCanvasEdges(p.Canvas, saved.Edges)
			if err := keepCanvasEdgesForLater(tx, owner, projectID, restoredID, waitingEdges); err != nil {
				return err
			}
		}
		if err := tx.Delete(&item).Error; err != nil {
			return err
		}
		nodeID = restoredID
		return nil
	})
	return project, nodeID, err
}

func restoreCanvasSnapshot(project *domain.Project, kind string, saved canvasMediaSnapshot) (string, error) {
	if project.Canvas == nil {
		project.Canvas = &domain.Canvas{Nodes: []domain.CanvasNode{}, Edges: []domain.CanvasEdge{}}
	}
	board := project.Canvas
	node := saved.Node
	port := strings.TrimPrefix(kind, "canvas_")
	if index := slices.IndexFunc(board.Nodes, func(current domain.CanvasNode) bool { return current.ID == node.ID }); index >= 0 {
		current := &board.Nodes[index]
		if canvasMediaURL(project, *current, port) == saved.URL {
			return node.ID, nil
		}
		if saved.OutputOnly && node.Kind != "" && current.Kind == node.Kind && canvasMediaURL(project, *current, port) == "" {
			setRestoredCanvasMedia(current, port, saved.URL)
			return node.ID, nil
		}
		node.ID = newID()
		node.X, node.Y = min(node.X+40, 60000), min(node.Y+40, 60000)
		node.Type, node.Kind, node.Ref, node.Subflow = "", port, "", nil
		node.Data = map[string]any{"readonly": true}
	}
	if len(board.Nodes) >= 600 {
		return "", apperr.Conflict("画布已满，请先删除部分节点再恢复")
	}
	// Legacy linked cards are displayed as notes by this canvas.
	if node.Type != "" {
		node.Type, node.Kind, node.Ref, node.Subflow = "", port, "", nil
		node.Data = map[string]any{"readonly": true}
	}
	setRestoredCanvasMedia(&node, port, saved.URL)
	if node.GroupID != "" && !slices.ContainsFunc(board.Nodes, func(n domain.CanvasNode) bool {
		return n.ID == node.GroupID && n.Kind == "group"
	}) {
		node.GroupID = ""
	}
	board.Nodes = append(board.Nodes, node)
	return node.ID, nil
}

func setRestoredCanvasMedia(node *domain.CanvasNode, port, media string) {
	if node.Data == nil {
		node.Data = make(map[string]any)
	}
	node.Data[port+"Url"] = media
	outputs, _ := node.Data["outputs"].(map[string]any)
	if outputs == nil {
		outputs = make(map[string]any)
		node.Data["outputs"] = outputs
	}
	outputs[port] = map[string]any{
		"dataType": strings.ToUpper(port), "value": map[string]any{"url": media, "mimeType": ""},
	}
}

func restoreCanvasEdges(board *domain.Canvas, previous []domain.CanvasEdge) []domain.CanvasEdge {
	live := make(map[string]domain.CanvasNode, len(board.Nodes))
	for _, node := range board.Nodes {
		live[node.ID] = node
	}
	var waiting []domain.CanvasEdge
	for _, edge := range previous {
		source, target := live[edge.From], live[edge.To]
		if source.ID == "" || target.ID == "" {
			waiting = append(waiting, edge)
			continue
		}
		if len(board.Edges) >= 1200 || edge.From == edge.To {
			continue
		}
		if edge.FromPort == "" && (source.Kind == "image" || source.Kind == "video") {
			edge.FromPort = "out-" + source.Kind
		}
		if slices.ContainsFunc(board.Edges, func(current domain.CanvasEdge) bool {
			return (current.ID != "" && current.ID == edge.ID) ||
				(current.From == edge.From && current.To == edge.To && current.FromPort == edge.FromPort && current.ToPort == edge.ToPort)
		}) {
			continue
		}
		if !canvasPathExists(board.Edges, edge.To, edge.From) {
			board.Edges = append(board.Edges, edge)
		}
	}
	return waiting
}

// If the other endpoint was also deleted, carry the link forward to its snapshot.
func keepCanvasEdgesForLater(tx *gorm.DB, owner, projectID, restoredID string, waiting []domain.CanvasEdge) error {
	if len(waiting) == 0 {
		return nil
	}
	byNode := make(map[string][]domain.CanvasEdge)
	for _, edge := range waiting {
		switch restoredID {
		case edge.From:
			byNode[edge.To] = append(byNode[edge.To], edge)
		case edge.To:
			byNode[edge.From] = append(byNode[edge.From], edge)
		}
	}
	ids := make([]string, 0, len(byNode))
	for id := range byNode {
		ids = append(ids, id)
	}
	var entries []model.RecycleItem
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "canvas_node_id", "payload").Where(
		"owner_id = ? AND project_id = ? AND canvas_node_id IN ? AND kind IN ? AND expires_at > ?",
		owner, projectID, ids, []string{recycle.CanvasImage, recycle.CanvasVideo}, time.Now(),
	).Find(&entries).Error; err != nil {
		return err
	}
	for _, entry := range entries {
		var snapshot canvasMediaSnapshot
		if json.Unmarshal([]byte(entry.Payload), &snapshot) != nil {
			continue
		}
		count := len(snapshot.Edges)
		for _, edge := range byNode[entry.CanvasNodeID] {
			if !slices.Contains(snapshot.Edges, edge) {
				snapshot.Edges = append(snapshot.Edges, edge)
			}
		}
		if len(snapshot.Edges) == count {
			continue
		}
		payload, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if err := tx.Model(&entry).UpdateColumn("payload", string(payload)).Error; err != nil {
			return err
		}
	}
	return nil
}

func canvasPathExists(edges []domain.CanvasEdge, from, to string) bool {
	visited := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == to {
			return true
		}
		for _, edge := range edges {
			if edge.From == next && !visited[edge.To] {
				visited[edge.To] = true
				queue = append(queue, edge.To)
			}
		}
	}
	return false
}
