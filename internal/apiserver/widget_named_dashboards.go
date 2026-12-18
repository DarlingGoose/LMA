package apiserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type namedWidgetDashboard struct {
	dashboardPayload
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
}

type namedDashboardInput struct {
	ProjectID         string            `json:"project_id"`
	Name              string            `json:"name"`
	Widgets           []dashboardWidget `json:"widgets"`
	ConfirmName       string            `json:"confirm_name"`
	ExpectedUpdatedAt string            `json:"expected_updated_at,omitempty"`
}

func readNamedDashboardInput(w http.ResponseWriter, r *http.Request) (namedDashboardInput, bool) {
	var input namedDashboardInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
		widgetError(w, http.StatusBadRequest, "invalid dashboard request")
		return input, false
	}
	return input, true
}

func validDashboardName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && len([]rune(name)) <= 80 && !strings.ContainsAny(name, "\r\n\x00")
}

func (s widgetDashboardService) namedAccess(w http.ResponseWriter, r *http.Request, projectID string, write bool) (string, bool) {
	userID, ok := s.actor(w, r)
	if !ok {
		return "", false
	}
	if _, err := uuid.Parse(projectID); err != nil {
		widgetError(w, http.StatusBadRequest, "valid project_id is required")
		return "", false
	}
	access, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, projectID)
	if err != nil || (write && !access.CanWrite) {
		widgetError(w, http.StatusForbidden, "project unavailable")
		return "", false
	}
	return userID, true
}

func (s widgetDashboardService) readNamed(w http.ResponseWriter, r *http.Request, userID, projectID, id string) (namedWidgetDashboard, bool) {
	if _, err := uuid.Parse(id); err != nil {
		widgetError(w, http.StatusNotFound, "dashboard not found")
		return namedWidgetDashboard{}, false
	}
	var name, raw string
	var updated time.Time
	err := s.DB.QueryRowContext(r.Context(), "SELECT name,layout_json,updated_at FROM lma_named_widget_dashboards WHERE id=? AND user_id=? AND project_id=?", id, userID, projectID).Scan(&name, &raw, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		widgetError(w, http.StatusNotFound, "dashboard not found")
		return namedWidgetDashboard{}, false
	}
	if err != nil {
		widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
		return namedWidgetDashboard{}, false
	}
	var payload dashboardPayload
	if json.Unmarshal([]byte(raw), &payload) != nil {
		widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
		return namedWidgetDashboard{}, false
	}
	return namedWidgetDashboard{dashboardPayload: payload, ID: id, Name: name, UpdatedAt: updated}, true
}

func (s widgetDashboardService) HandleNamedCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
		userID, ok := s.namedAccess(w, r, projectID, false)
		if !ok {
			return
		}
		rows, err := s.DB.QueryContext(r.Context(), "SELECT id,name,layout_json,updated_at FROM lma_named_widget_dashboards WHERE user_id=? AND project_id=? ORDER BY updated_at DESC,id ASC", userID, projectID)
		if err != nil {
			widgetError(w, http.StatusInternalServerError, "dashboards unavailable")
			return
		}
		defer rows.Close()
		items := make([]map[string]any, 0)
		for rows.Next() {
			var id, name, raw string
			var updated time.Time
			if rows.Scan(&id, &name, &raw, &updated) != nil {
				widgetError(w, http.StatusInternalServerError, "dashboards unavailable")
				return
			}
			var payload dashboardPayload
			if json.Unmarshal([]byte(raw), &payload) != nil {
				widgetError(w, http.StatusInternalServerError, "dashboards unavailable")
				return
			}
			items = append(items, map[string]any{"id": id, "name": name, "project_id": projectID, "widget_count": len(payload.Widgets), "updated_at": updated})
		}
		if rows.Err() != nil {
			widgetError(w, http.StatusInternalServerError, "dashboards unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"dashboards": items})
		return
	}
	input, ok := readNamedDashboardInput(w, r)
	if !ok {
		return
	}
	userID, ok := s.namedAccess(w, r, input.ProjectID, true)
	if !ok {
		return
	}
	if !validDashboardName(input.Name) || len(input.Widgets) != 0 {
		widgetError(w, http.StatusBadRequest, "create a dashboard with a valid name and no widgets")
		return
	}
	var count int
	if err := s.DB.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM lma_named_widget_dashboards WHERE user_id=? AND project_id=?", userID, input.ProjectID).Scan(&count); err != nil {
		widgetError(w, http.StatusInternalServerError, "dashboards unavailable")
		return
	}
	if count >= 20 {
		widgetError(w, http.StatusConflict, "dashboard limit reached")
		return
	}
	id := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	payload := dashboardPayload{ProjectID: input.ProjectID, Widgets: []dashboardWidget{}}
	raw, _ := json.Marshal(payload)
	_, err := s.DB.ExecContext(r.Context(), "INSERT INTO lma_named_widget_dashboards (id,user_id,project_id,name,layout_json,updated_at) VALUES (?,?,?,?,?,?)", id, userID, input.ProjectID, strings.TrimSpace(input.Name), raw, now)
	if err != nil {
		widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(namedWidgetDashboard{dashboardPayload: payload, ID: id, Name: strings.TrimSpace(input.Name), UpdatedAt: now})
}

func (s widgetDashboardService) HandleNamedItem(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if r.Method == http.MethodPut || r.Method == http.MethodDelete {
		input, ok := readNamedDashboardInput(w, r)
		if !ok {
			return
		}
		if input.ProjectID != projectID {
			widgetError(w, http.StatusBadRequest, "project_id mismatch")
			return
		}
		userID, ok := s.namedAccess(w, r, projectID, true)
		if !ok {
			return
		}
		id := mux.Vars(r)["dashboardId"]
		previous, ok := s.readNamed(w, r, userID, projectID, id)
		if !ok {
			return
		}
		if input.ExpectedUpdatedAt != "" && input.ExpectedUpdatedAt != previous.UpdatedAt.UTC().Format(time.RFC3339Nano) {
			widgetError(w, http.StatusConflict, "dashboard changed in another tab; reload before saving")
			return
		}
		if r.Method == http.MethodDelete {
			if input.ConfirmName != previous.Name {
				widgetError(w, http.StatusBadRequest, "dashboard name confirmation does not match")
				return
			}
			if _, err := s.DB.ExecContext(r.Context(), "DELETE FROM lma_named_widget_dashboards WHERE id=? AND user_id=? AND project_id=?", id, userID, projectID); err != nil {
				widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
				return
			}
			if s.Runtime != nil {
				for _, item := range previous.Widgets {
					s.Runtime.pruneInstance(r.Context(), userID, item.Block.InstanceID)
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !validDashboardName(input.Name) || len(input.Widgets) > 24 {
			widgetError(w, http.StatusBadRequest, "invalid dashboard layout")
			return
		}
		payload := dashboardPayload{ProjectID: projectID, Widgets: input.Widgets}
		if !s.validateLayout(w, r, userID, &payload, previous.dashboardPayload) {
			return
		}
		raw, err := json.Marshal(payload)
		if err != nil || len(raw) > 64<<10 {
			widgetError(w, http.StatusBadRequest, "dashboard layout exceeds limit")
			return
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		query := "UPDATE lma_named_widget_dashboards SET name=?,layout_json=?,updated_at=? WHERE id=? AND user_id=? AND project_id=?"
		arguments := []any{strings.TrimSpace(input.Name), raw, now, id, userID, projectID}
		if input.ExpectedUpdatedAt != "" {
			query += " AND updated_at=?"
			arguments = append(arguments, previous.UpdatedAt)
		}
		result, updateErr := s.DB.ExecContext(r.Context(), query, arguments...)
		if updateErr != nil {
			widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
			return
		}
		if input.ExpectedUpdatedAt != "" {
			affected, affectedErr := result.RowsAffected()
			if affectedErr != nil || affected != 1 {
				widgetError(w, http.StatusConflict, "dashboard changed in another tab; reload before saving")
				return
			}
		}
		for _, item := range payload.Widgets {
			if err := s.Runtime.registerInstance(r.Context(), userID, item.Block); err != nil {
				widgetError(w, http.StatusInternalServerError, "widget instance unavailable")
				return
			}
		}
		kept := make(map[string]bool, len(payload.Widgets))
		for _, item := range payload.Widgets {
			kept[item.Block.InstanceID] = true
		}
		for _, item := range previous.Widgets {
			if !kept[item.Block.InstanceID] {
				s.Runtime.pruneInstance(r.Context(), userID, item.Block.InstanceID)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(namedWidgetDashboard{dashboardPayload: payload, ID: id, Name: strings.TrimSpace(input.Name), UpdatedAt: now})
		return
	}
	userID, ok := s.namedAccess(w, r, projectID, false)
	if !ok {
		return
	}
	dashboard, ok := s.readNamed(w, r, userID, projectID, mux.Vars(r)["dashboardId"])
	if !ok {
		return
	}
	if s.Runtime != nil {
		for _, item := range dashboard.Widgets {
			_ = s.Runtime.registerInstance(r.Context(), userID, item.Block)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(dashboard)
}
