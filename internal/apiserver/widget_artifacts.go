package apiserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const widgetArtifactTTL = time.Hour

func migrateWidgetArtifacts(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_widget_artifacts (
		id CHAR(36) PRIMARY KEY,
		owner_user_id VARCHAR(128) NOT NULL,
		connector_id CHAR(36) NOT NULL,
		plugin_id VARCHAR(128) NOT NULL,
		widget_id VARCHAR(128) NOT NULL,
		revision INT NOT NULL,
		source_id VARCHAR(128) NOT NULL,
		content MEDIUMBLOB NOT NULL,
		digest CHAR(64) NOT NULL,
		created_at DATETIME(6) NOT NULL,
		expires_at DATETIME(6) NOT NULL,
		INDEX idx_lma_widget_artifact_expiry (expires_at),
		INDEX idx_lma_widget_artifact_digest (digest)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

func (s *widgetRuntime) saveWidgetArtifact(r *http.Request, definition plugins.WidgetDefinition, source plugins.WidgetSource, content []byte) (map[string]any, error) {
	if len(content) == 0 || len(content) > widgetMaxSourceBytes || s.connectors.DB == nil {
		return nil, errors.New("widget artifact is too large or storage is unavailable")
	}
	principal, err := s.mcp.SessionUser(r)
	if err != nil || principal == nil || principal.UserID == "" {
		return nil, errors.New("widget artifact owner is unavailable")
	}
	vars := mux.Vars(r)
	now, expires := time.Now().UTC(), time.Now().UTC().Add(widgetArtifactTTL)
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	var id string
	var existingExpiry time.Time
	err = s.connectors.DB.QueryRowContext(r.Context(), `SELECT id,expires_at FROM lma_widget_artifacts WHERE digest=? AND owner_user_id=? AND connector_id=? AND plugin_id=? AND widget_id=? AND revision=? AND source_id=? AND expires_at>? LIMIT 1`, digest, principal.UserID, vars["connectorId"], vars["pluginId"], definition.ID, definition.Revision, source.ID, now).Scan(&id, &existingExpiry)
	if err == nil {
		expires = existingExpiry
	} else if err == sql.ErrNoRows {
		id = uuid.NewString()
		_, err = s.connectors.DB.ExecContext(r.Context(), `INSERT INTO lma_widget_artifacts (id,owner_user_id,connector_id,plugin_id,widget_id,revision,source_id,content,digest,created_at,expires_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, id, principal.UserID, vars["connectorId"], vars["pluginId"], definition.ID, definition.Revision, source.ID, content, digest, now, expires)
	}
	if err != nil {
		return nil, err
	}
	// Expiry is enforced on reads. Cleanup is opportunistic and does not affect
	// the result if a janitor or concurrent read is active.
	_, _ = s.connectors.DB.ExecContext(r.Context(), `DELETE FROM lma_widget_artifacts WHERE expires_at<? LIMIT 100`, now)
	path := fmt.Sprintf("/v1/widgets/%s/%s/%s/sources/%s/artifacts/%s?revision=%d", vars["connectorId"], vars["pluginId"], definition.ID, source.ID, id, definition.Revision)
	return map[string]any{"type": "widget_source", "id": id, "uri": path, "total_bytes": len(content), "expires_at": expires, "preview_truncated": true, "untrusted": true}, nil
}

// HandleArtifact pages a widget source result after repeating the connector,
// revision, source and read-only tool checks. IDs are never bearer tokens.
func (s *widgetRuntime) HandleArtifact(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 {
		widgetError(w, http.StatusBadRequest, "positive revision is required")
		return
	}
	definition, connectorID, status, err := s.resolve(r, widgetRequest{Revision: revision})
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	vars := mux.Vars(r)
	var source *plugins.WidgetSource
	for i := range definition.Sources {
		if definition.Sources[i].ID == vars["sourceId"] {
			source = &definition.Sources[i]
			break
		}
	}
	if source == nil || source.Internal {
		widgetError(w, http.StatusNotFound, "source not found")
		return
	}
	tool, err := s.mcp.Store.GetTool(r.Context(), connectorID, vars["pluginId"], source.Tool)
	if err != nil || tool == nil ||
		tool.InternalOnly ||
		!tool.ReadOnlyHint ||
		tool.DestructiveHint {
		widgetError(w, http.StatusNotFound, "artifact not found")
		return
	}
	policy, err := s.mcp.Store.GetToolPolicy(r.Context(), connectorID, vars["pluginId"], source.Tool)
	if err != nil || (policy != nil && !policy.Allowed) {
		widgetError(w, http.StatusNotFound, "artifact not found")
		return
	}
	principal, err := s.mcp.SessionUser(r)
	if err != nil || principal == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.connectors.DB == nil {
		widgetError(w, http.StatusServiceUnavailable, "artifact storage is unavailable")
		return
	}
	var content []byte
	var created, expires time.Time
	err = s.connectors.DB.QueryRowContext(r.Context(), `SELECT content,created_at,expires_at FROM lma_widget_artifacts WHERE id=? AND owner_user_id=? AND connector_id=? AND plugin_id=? AND widget_id=? AND revision=? AND source_id=? AND expires_at>?`, vars["artifactId"], principal.UserID, connectorID, vars["pluginId"], definition.ID, definition.Revision, source.ID, time.Now().UTC()).Scan(&content, &created, &expires)
	if err != nil {
		widgetError(w, http.StatusNotFound, "artifact not found")
		return
	}
	meta := map[string]any{"version": 1, "id": vars["artifactId"], "type": "widget_source", "connector_id": connectorID, "plugin_id": vars["pluginId"], "widget_id": definition.ID, "revision": definition.Revision, "source_id": source.ID, "created_at": created, "expires_at": expires, "total_bytes": len(content), "untrusted": true}
	switch r.URL.Query().Get("view") {
	case "", "summary", "inspect":
		var data any
		if json.Unmarshal(content, &data) != nil {
			widgetError(w, http.StatusBadGateway, "artifact content is invalid")
			return
		}
		meta["projection"] = "ui"
		meta["preview"] = widgetDataPreview(data)
		meta["preview_truncated"] = true
	case "page":
		offset, limit := 0, 4096
		if raw := r.URL.Query().Get("offset"); raw != "" {
			offset, err = strconv.Atoi(raw)
			if err != nil {
				widgetError(w, http.StatusBadRequest, "invalid offset")
				return
			}
		}
		if raw := r.URL.Query().Get("limit"); raw != "" {
			limit, err = strconv.Atoi(raw)
			if err != nil {
				widgetError(w, http.StatusBadRequest, "invalid limit")
				return
			}
		}
		if offset < 0 || offset > len(content) || limit < 1 || limit > 8192 || (offset < len(content) && !utf8.RuneStart(content[offset])) {
			widgetError(w, http.StatusBadRequest, "offset or limit is outside artifact bounds")
			return
		}
		end := min(len(content), offset+limit)
		for end < len(content) && end > offset && !utf8.RuneStart(content[end]) {
			end--
		}
		if end == offset && end < len(content) {
			widgetError(w, http.StatusBadRequest, "limit is too small for the next character")
			return
		}
		meta["projection"], meta["offset"], meta["next_offset"], meta["content"], meta["has_more"], meta["truncated"] = "page", offset, end, string(content[offset:end]), end < len(content), end < len(content)
	default:
		widgetError(w, http.StatusBadRequest, "invalid artifact view")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(meta)
}

func widgetDataPreview(data any) any {
	preview := widgetPreviewValue(data, 0)
	encoded, err := json.Marshal(preview)
	if err != nil || len(encoded) > widgetMaxPreviewBytes {
		return nil
	}
	return preview
}

func widgetPreviewValue(value any, depth int) any {
	if depth >= widgetMaxPreviewDepth {
		return nil
	}

	switch v := value.(type) {
	case string:
		if len(v) <= widgetMaxPreviewStringSize {
			return v
		}

		return strings.ToValidUTF8(
			v[:widgetMaxPreviewStringSize], "",
		) + "…"

	case []any:
		count := min(len(v), widgetMaxPreviewItems)
		out := make([]any, 0, count)

		for _, item := range v[:count] {
			out = append(
				out,
				widgetPreviewValue(item, depth+1),
			)
		}

		return out

	case map[string]any:
		count := min(len(v), widgetMaxPreviewFields)
		out := make(map[string]any, count)

		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}

		sort.Strings(keys)

		for _, key := range keys[:count] {
			out[key] = widgetPreviewValue(v[key], depth+1)
		}

		return out

	default:
		return value
	}
}
