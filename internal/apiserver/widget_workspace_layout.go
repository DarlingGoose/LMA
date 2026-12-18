package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

type workspaceWidgetTile struct {
	InstanceID     string `json:"instance_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	Size           string `json:"size"`
	Height         int    `json:"height"`
}

type workspaceWidgetLayout struct {
	ProjectID     string                `json:"project_id"`
	CanvasWidgets []workspaceWidgetTile `json:"canvas_widgets"`
	SidePanels    []workspaceWidgetTile `json:"side_panels"`
	Revision      string                `json:"revision,omitempty"`
}

func (s widgetDashboardService) loadWorkspaceLayout(ctx context.Context, userID, projectID string) (workspaceWidgetLayout, error) {
	var raw string
	var updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT layout_json,updated_at FROM lma_widget_workspace_layouts WHERE user_id=? AND project_id=?`, userID, projectID).Scan(&raw, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return workspaceWidgetLayout{ProjectID: projectID, CanvasWidgets: []workspaceWidgetTile{}, SidePanels: []workspaceWidgetTile{}}, nil
	}
	if err != nil {
		return workspaceWidgetLayout{}, err
	}
	var layout workspaceWidgetLayout
	if err := json.Unmarshal([]byte(raw), &layout); err != nil {
		return workspaceWidgetLayout{}, err
	}
	layout.ProjectID = projectID
	layout.Revision = updated.UTC().Format(time.RFC3339Nano)
	return layout, nil
}

func (s widgetDashboardService) HandleWorkspaceLayout(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.actor(w, r)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	var input workspaceWidgetLayout
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			widgetError(w, http.StatusBadRequest, "invalid workspace widget layout")
			return
		}
		projectID = input.ProjectID
	}
	if _, err := uuid.Parse(projectID); err != nil {
		widgetError(w, http.StatusBadRequest, "valid project_id is required")
		return
	}
	if _, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, projectID); err != nil {
		widgetError(w, http.StatusForbidden, "project unavailable")
		return
	}
	previous, err := s.loadWorkspaceLayout(r.Context(), userID, projectID)
	if err != nil {
		widgetError(w, http.StatusInternalServerError, "workspace layout unavailable")
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(previous)
		return
	}
	if input.Revision != previous.Revision {
		widgetError(w, http.StatusConflict, "workspace layout changed in another tab; reload before saving")
		return
	}
	if len(input.CanvasWidgets) > 8 || len(input.SidePanels) > 8 {
		widgetError(w, http.StatusBadRequest, "workspace widget limit exceeded")
		return
	}
	seen := make(map[string]bool, len(input.CanvasWidgets)+len(input.SidePanels))
	for _, group := range []struct {
		name  string
		tiles []workspaceWidgetTile
	}{{"canvas_widgets", input.CanvasWidgets}, {"side_panels", input.SidePanels}} {
		for i, tile := range group.tiles {
			if _, err := uuid.Parse(tile.InstanceID); err != nil || seen[tile.InstanceID] {
				widgetError(w, http.StatusBadRequest, group.name+" contains an invalid or duplicate instance_id")
				return
			}
			seen[tile.InstanceID] = true
			if tile.ConversationID != "" {
				if _, err := uuid.Parse(tile.ConversationID); err != nil {
					widgetError(w, http.StatusBadRequest, group.name+" contains an invalid conversation_id")
					return
				}
			}
			if tile.Size != "compact" && tile.Size != "normal" && tile.Size != "wide" {
				widgetError(w, http.StatusBadRequest, group.name+" contains an invalid size")
				return
			}
			if tile.Height < 0 || tile.Height > 2 {
				widgetError(w, http.StatusBadRequest, group.name+" contains an invalid height")
				return
			}
			if s.Runtime == nil {
				widgetError(w, http.StatusInternalServerError, "widget instance registry unavailable")
				return
			}
			if _, err := s.Runtime.loadInstance(r.Context(), userID, tile.InstanceID); err != nil {
				widgetError(w, http.StatusUnprocessableEntity, group.name+"["+strconv.Itoa(i)+"].instance_id is unavailable")
				return
			}
		}
	}
	input.CanvasWidgets = append([]workspaceWidgetTile{}, input.CanvasWidgets...)
	input.SidePanels = append([]workspaceWidgetTile{}, input.SidePanels...)
	now := time.Now().UTC().Truncate(time.Microsecond)
	input.Revision = now.Format(time.RFC3339Nano)
	encoded, err := json.Marshal(input)
	if err != nil || len(encoded) > 16<<10 {
		widgetError(w, http.StatusBadRequest, "workspace widget layout exceeds limit")
		return
	}
	if previous.Revision == "" {
		_, err = s.DB.ExecContext(r.Context(), `INSERT INTO lma_widget_workspace_layouts (user_id,project_id,layout_json,updated_at) VALUES (?,?,?,?)`, userID, projectID, encoded, now)
	} else {
		oldTime, _ := time.Parse(time.RFC3339Nano, previous.Revision)
		var result sql.Result
		result, err = s.DB.ExecContext(r.Context(), `UPDATE lma_widget_workspace_layouts SET layout_json=?,updated_at=? WHERE user_id=? AND project_id=? AND updated_at=?`, encoded, now, userID, projectID, oldTime)
		if err == nil {
			var affected int64
			affected, err = result.RowsAffected()
			if err == nil && affected != 1 {
				widgetError(w, http.StatusConflict, "workspace layout changed in another tab; reload before saving")
				return
			}
		}
	}
	if err != nil {
		current, loadErr := s.loadWorkspaceLayout(r.Context(), userID, projectID)
		if loadErr == nil && current.Revision != previous.Revision {
			widgetError(w, http.StatusConflict, "workspace layout changed in another tab; reload before saving")
		} else {
			widgetError(w, http.StatusInternalServerError, "workspace layout unavailable")
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encoded)
}
