package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workspace"
	"github.com/google/uuid"
)

type dashboardWidget struct {
	Block  datastore.WidgetBlock `json:"block"`
	Size   string                `json:"size"`
	Height *int                  `json:"height,omitempty"`
}
type dashboardPayload struct {
	ProjectID   string            `json:"project_id"`
	Widgets     []dashboardWidget `json:"widgets"`
	SystemTiles []systemTile      `json:"system_tiles,omitempty"`
	Revision    string            `json:"revision,omitempty"`
}
type systemTile struct {
	ID     string `json:"id"`
	Size   string `json:"size"`
	Height int    `json:"height,omitempty"`
}
type widgetDashboardService struct {
	DB          *sql.DB
	Workspaces  workspace.Store
	Connectors  tunnel.Store
	Runtime     *widgetRuntime
	SessionUser func(*http.Request) (*session.UserSessionData, error)
}

func migrateWidgetDashboards(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_widget_dashboards (
  user_id VARCHAR(36) NOT NULL, project_id CHAR(36) NOT NULL, layout_json MEDIUMTEXT NOT NULL,
  updated_at DATETIME(6) NOT NULL, PRIMARY KEY(user_id, project_id)
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_named_widget_dashboards (
  id CHAR(36) NOT NULL PRIMARY KEY, user_id VARCHAR(36) NOT NULL, project_id CHAR(36) NOT NULL,
  name VARCHAR(80) NOT NULL, layout_json MEDIUMTEXT NOT NULL, updated_at DATETIME(6) NOT NULL,
  INDEX idx_named_widget_dashboards_owner (user_id, project_id, updated_at)
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_widget_workspace_layouts (
  user_id VARCHAR(36) NOT NULL, project_id CHAR(36) NOT NULL, layout_json MEDIUMTEXT NOT NULL,
  updated_at DATETIME(6) NOT NULL, PRIMARY KEY(user_id, project_id)
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}
func (s widgetDashboardService) actor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.SessionUser == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return "", false
	}
	user, err := s.SessionUser(r)
	if err != nil || user == nil || user.UserID == "" {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return "", false
	}
	return user.UserID, true
}
func (s widgetDashboardService) load(ctx context.Context, userID, projectID string) (dashboardPayload, error) {
	var raw string
	var updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT layout_json,updated_at FROM lma_widget_dashboards WHERE user_id=? AND project_id=?`, userID, projectID).Scan(&raw, &updated)
	if err == sql.ErrNoRows {
		return dashboardPayload{ProjectID: projectID, Widgets: []dashboardWidget{}}, nil
	}
	if err != nil {
		return dashboardPayload{}, err
	}
	var payload dashboardPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return dashboardPayload{}, err
	}
	payload.Revision = updated.UTC().Format(time.RFC3339Nano)
	return payload, nil
}
func (s widgetDashboardService) Handle(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.actor(w, r)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if r.Method == http.MethodPut {
		var payload dashboardPayload
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&payload) != nil || dec.Decode(new(any)) != io.EOF {
			widgetError(w, http.StatusBadRequest, "invalid dashboard layout")
			return
		}
		projectID = payload.ProjectID
		if projectID == "" || len(payload.Widgets) > 24 {
			widgetError(w, http.StatusBadRequest, "invalid dashboard layout")
			return
		}
		if _, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, projectID); err != nil {
			widgetError(w, http.StatusForbidden, "project unavailable")
			return
		}
		previous, err := s.load(r.Context(), userID, projectID)
		if err != nil {
			widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
			return
		}
		if payload.Revision != "" && payload.Revision != previous.Revision {
			widgetError(w, http.StatusConflict, "dashboard changed in another tab; reload before saving")
			return
		}
		if headerRevision := r.Header.Get("X-LMA-Layout-Revision"); headerRevision != "" && headerRevision != payload.Revision {
			widgetError(w, http.StatusBadRequest, "dashboard revision header does not match layout")
			return
		}
		if !s.validateLayout(w, r, userID, &payload, previous) {
			return
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		payload.Revision = now.Format(time.RFC3339Nano)
		encoded, err := json.Marshal(payload)
		if err != nil || len(encoded) > 64<<10 {
			widgetError(w, http.StatusBadRequest, "dashboard layout exceeds limit")
			return
		}
		if previous.Revision != "" && r.Header.Get("X-LMA-Layout-Revision") != "" {
			previousTime, parseErr := time.Parse(time.RFC3339Nano, previous.Revision)
			if parseErr != nil {
				widgetError(w, http.StatusConflict, "dashboard revision unavailable")
				return
			}
			var result sql.Result
			result, err = s.DB.ExecContext(r.Context(), `UPDATE lma_widget_dashboards SET layout_json=?,updated_at=? WHERE user_id=? AND project_id=? AND updated_at=?`, encoded, now, userID, projectID, previousTime)
			if err == nil {
				var affected int64
				affected, err = result.RowsAffected()
				if err == nil && affected != 1 {
					widgetError(w, http.StatusConflict, "dashboard changed in another tab; reload before saving")
					return
				}
			}
		} else {
			_, err = s.DB.ExecContext(r.Context(), `INSERT INTO lma_widget_dashboards (user_id,project_id,layout_json,updated_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE layout_json=VALUES(layout_json),updated_at=VALUES(updated_at)`, userID, projectID, encoded, now)
		}
		if err != nil {
			widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
			return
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
		_, _ = w.Write(encoded)
		return
	}
	if projectID == "" {
		widgetError(w, http.StatusBadRequest, "project_id is required")
		return
	}
	if _, err := s.Workspaces.CheckProjectAccess(r.Context(), userID, projectID); err != nil {
		widgetError(w, http.StatusForbidden, "project unavailable")
		return
	}
	payload, err := s.load(r.Context(), userID, projectID)
	if err != nil {
		widgetError(w, http.StatusInternalServerError, "dashboard unavailable")
		return
	}
	if s.Runtime != nil {
		for _, item := range payload.Widgets {
			_ = s.Runtime.registerInstance(r.Context(), userID, item.Block)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}
func (s widgetDashboardService) validateLayout(w http.ResponseWriter, r *http.Request, userID string, payload *dashboardPayload, previous dashboardPayload) bool {
	if payload.SystemTiles == nil {
		payload.SystemTiles = previous.SystemTiles
	}
	if len(payload.SystemTiles) > 4 {
		widgetError(w, http.StatusBadRequest, "invalid Overview tile layout")
		return false
	}
	seenSystem := make(map[string]bool, len(payload.SystemTiles))
	for _, tile := range payload.SystemTiles {
		switch tile.ID {
		case "system:devices", "system:workspaces", "system:config", "system:recent-conversations":
		default:
			widgetError(w, http.StatusBadRequest, "unknown Overview tile")
			return false
		}
		if seenSystem[tile.ID] || (tile.Size != "compact" && tile.Size != "normal" && tile.Size != "wide") || tile.Height < 0 || tile.Height > 2 {
			widgetError(w, http.StatusBadRequest, "invalid Overview tile layout")
			return false
		}
		seenSystem[tile.ID] = true
	}
	old := make(map[string]dashboardWidget)
	for _, item := range previous.Widgets {
		old[item.Block.InstanceID] = item
	}
	seen := make(map[string]bool)
	for i := range payload.Widgets {
		item := &payload.Widgets[i]
		if item.Size != "compact" && item.Size != "normal" && item.Size != "wide" {
			widgetError(w, http.StatusBadRequest, "invalid widget size")
			return false
		}
		if item.Height == nil {
			if prior, exists := old[item.Block.InstanceID]; exists {
				item.Height = prior.Height // Legacy clients do not erase saved geometry.
			}
		}
		if item.Height != nil && (*item.Height < 0 || *item.Height > 2) {
			widgetError(w, http.StatusBadRequest, "invalid widget height")
			return false
		}
		if _, err := uuid.Parse(item.Block.InstanceID); err != nil || seen[item.Block.InstanceID] {
			widgetError(w, http.StatusBadRequest, "invalid widget instance")
			return false
		}
		seen[item.Block.InstanceID] = true
		if item.Block.Mode != "live" && item.Block.Mode != "snapshot" {
			widgetError(w, http.StatusBadRequest, "invalid widget mode")
			return false
		}
		if item.Block.Mode == "live" && len(item.Block.Snapshot) > 0 {
			widgetError(w, http.StatusBadRequest, "live widget cannot carry snapshot data")
			return false
		}
		if prior, exists := old[item.Block.InstanceID]; exists && sameWidgetBlock(prior.Block, item.Block) {
			continue
		}
		conn, err := s.Connectors.GetConnector(r.Context(), item.Block.ConnectorID)
		if err != nil || conn.OwnerUserID != userID || !conn.IsRoutable(time.Now()) || conn.Capabilities.Plugins == nil {
			widgetError(w, http.StatusForbidden, "widget unavailable")
			return false
		}
		var definition *plugins.WidgetDefinition
		for _, advertised := range conn.Capabilities.Plugins.Widgets {
			if advertised.PluginID != item.Block.PluginID {
				continue
			}
			var candidate plugins.WidgetDefinition
			if json.Unmarshal(advertised.Definition, &candidate) == nil && candidate.ID == item.Block.WidgetID && candidate.Revision == item.Block.Revision {
				definition = &candidate
				break
			}
		}
		if definition == nil {
			widgetError(w, http.StatusForbidden, "widget unavailable")
			return false
		}
		params, err := plugins.ValidateWidgetParameters(*definition, item.Block.Parameters)
		if err != nil {
			widgetError(w, http.StatusBadRequest, err.Error())
			return false
		}
		item.Block.Parameters = params
		item.Block.Label = definition.Name
		item.Block.Snapshot = nil // Browser-supplied samples are never trusted.
		if item.Block.Mode == "snapshot" {
			if s.Runtime == nil {
				widgetError(w, http.StatusServiceUnavailable, "snapshot unavailable")
				return false
			}
			item.Block.Snapshot = make(map[string]datastore.WidgetSourceSnapshot)
			for _, source := range definition.Sources {
				data, timestamp, err := s.Runtime.snapshotForChat(r.Context(), r, item.Block, source.ID)
				if err != nil {
					widgetError(w, http.StatusBadGateway, "snapshot source unavailable")
					return false
				}
				item.Block.Snapshot[source.ID] = datastore.WidgetSourceSnapshot{Data: data, Timestamp: timestamp}
			}
			snapshotBytes, err := json.Marshal(item.Block.Snapshot)
			if err != nil {
				widgetError(
					w,
					http.StatusBadGateway,
					"snapshot could not be encoded",
				)
				return false
			}

			if len(snapshotBytes) > widgetMaxSavedSnapshotBytes {
				widgetError(
					w,
					http.StatusBadRequest,
					"saved snapshot exceeds limit; use a live widget instead",
				)
				return false
			}
		}
	}
	return true
}

func sameWidgetBlock(a, b datastore.WidgetBlock) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
