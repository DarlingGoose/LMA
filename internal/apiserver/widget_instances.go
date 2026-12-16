package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type widgetInstanceRecord struct {
	Block   datastore.WidgetBlock `json:"block"`
	State   map[string]any        `json:"state"`
	Version int64                 `json:"state_version"`
}
type widgetInstanceActorKey struct{}

func (s *widgetRuntime) auditInstance(r *http.Request, id, operation, outcome string) {
	if s.mcp.OnAudit == nil || s.mcp.SessionUser == nil {
		return
	}
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil {
		return
	}
	actor := "human"
	if r.Context().Value(widgetInstanceActorKey{}) == "agent" {
		actor = "agent"
	}
	s.mcp.OnAudit(r.Context(), session.UserID, "widget.instance."+operation, "user", session.UserID, outcome, map[string]any{"instance_id": id, "actor": actor})
}

func migrateWidgetInstances(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_widget_instances (
  instance_id CHAR(36) NOT NULL PRIMARY KEY, owner_user_id VARCHAR(36) NOT NULL,
  block_json MEDIUMTEXT NOT NULL, state_json TEXT NOT NULL, state_version BIGINT NOT NULL DEFAULT 1,
  updated_at DATETIME(6) NOT NULL, INDEX idx_widget_instances_owner (owner_user_id,updated_at)
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_widget_instance_operations (
  instance_id CHAR(36) NOT NULL, idempotency_key CHAR(36) NOT NULL,
  request_hash CHAR(64) NOT NULL, response_json MEDIUMTEXT NULL, status_code INT NOT NULL DEFAULT 0, created_at DATETIME(6) NOT NULL,
  PRIMARY KEY(instance_id,idempotency_key)
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return err
	}
	for _, statement := range []string{
		`ALTER TABLE lma_widget_instance_operations ADD COLUMN IF NOT EXISTS request_hash CHAR(64) NOT NULL DEFAULT ''`,
		`ALTER TABLE lma_widget_instance_operations ADD COLUMN IF NOT EXISTS status_code INT NOT NULL DEFAULT 0`,
	} {
		if _, err = db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (s *widgetRuntime) registerInstance(ctx context.Context, owner string, block datastore.WidgetBlock) error {
	if s.db == nil || owner == "" {
		return errors.New("widget instance store unavailable")
	}
	connector, err := s.connectors.GetConnector(ctx, block.ConnectorID)
	if err != nil || connector.OwnerUserID != owner {
		return errors.New("widget connector is unavailable")
	}
	if _, err := uuid.Parse(block.InstanceID); err != nil {
		return errors.New("invalid widget instance ID")
	}
	if block.Placement != "" && block.Placement != "chat" && block.Placement != "canvas" && block.Placement != "side_panel" && block.Placement != "dashboard" {
		return errors.New("invalid widget placement")
	}
	if block.PreferredSize != "" && block.PreferredSize != "compact" && block.PreferredSize != "normal" && block.PreferredSize != "wide" {
		return errors.New("invalid widget preferred size")
	}
	encoded, err := json.Marshal(block)
	if err != nil || len(encoded) > 40<<10 {
		return errors.New("widget instance exceeds limit")
	}
	var oldOwner, oldBlock string
	err = s.db.QueryRowContext(ctx, `SELECT owner_user_id,block_json FROM lma_widget_instances WHERE instance_id=?`, block.InstanceID).Scan(&oldOwner, &oldBlock)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if oldOwner != "" && oldOwner != owner {
		return errors.New("widget instance belongs to another user")
	}
	if oldOwner == "" {
		_, err = s.db.ExecContext(ctx, `INSERT INTO lma_widget_instances (instance_id,owner_user_id,block_json,state_json,state_version,updated_at) VALUES (?,?,?,?,1,?)`, block.InstanceID, owner, encoded, `{}`, time.Now().UTC())
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE lma_widget_instances SET block_json=?, state_json=IF(block_json=?,state_json,'{}'), state_version=IF(block_json=?,state_version,state_version+1),updated_at=? WHERE instance_id=? AND owner_user_id=?`, encoded, encoded, encoded, time.Now().UTC(), block.InstanceID, owner)
	if err == nil && oldBlock != string(encoded) {
		_, err = s.db.ExecContext(ctx, `DELETE FROM lma_widget_instance_operations WHERE instance_id=?`, block.InstanceID)
	}
	return err
}

func (s *widgetRuntime) pruneInstance(ctx context.Context, owner, id string) {
	if _, err := uuid.Parse(id); err != nil || s.db == nil {
		return
	}
	needle := "%\"instance_id\":\"" + id + "\"%"
	for _, query := range []string{
		`SELECT COUNT(*) FROM lma_widget_dashboards WHERE user_id=? AND layout_json LIKE ?`,
		`SELECT COUNT(*) FROM lma_named_widget_dashboards WHERE user_id=? AND layout_json LIKE ?`,
	} {
		var count int
		if s.db.QueryRowContext(ctx, query, owner, needle).Scan(&count) != nil || count > 0 {
			return
		}
	}
	var chatCount int
	if s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lma_chat_messages WHERE widget_blocks_json LIKE ?`, needle).Scan(&chatCount) != nil || chatCount > 0 {
		return
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM lma_widget_instances WHERE instance_id=? AND owner_user_id=?`, id, owner)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM lma_widget_instance_operations WHERE instance_id=?`, id)
}

func (s *widgetRuntime) loadInstance(ctx context.Context, owner, id string) (widgetInstanceRecord, error) {
	var blockJSON, stateJSON string
	var record widgetInstanceRecord
	err := s.db.QueryRowContext(ctx, `SELECT block_json,state_json,state_version FROM lma_widget_instances WHERE instance_id=? AND owner_user_id=?`, id, owner).Scan(&blockJSON, &stateJSON, &record.Version)
	if err != nil {
		return record, err
	}
	if json.Unmarshal([]byte(blockJSON), &record.Block) != nil || json.Unmarshal([]byte(stateJSON), &record.State) != nil {
		return record, errors.New("invalid saved widget instance")
	}
	if record.State == nil {
		record.State = map[string]any{}
	}
	return record, nil
}

func (s *widgetRuntime) authorizedInstance(r *http.Request, id string) (widgetInstanceRecord, plugins.WidgetDefinition, int, error) {
	if s.mcp.SessionUser == nil {
		return widgetInstanceRecord{}, plugins.WidgetDefinition{}, http.StatusUnauthorized, errors.New("authentication required")
	}
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil || session.UserID == "" {
		return widgetInstanceRecord{}, plugins.WidgetDefinition{}, http.StatusUnauthorized, errors.New("authentication required")
	}
	if _, err := uuid.Parse(id); err != nil {
		return widgetInstanceRecord{}, plugins.WidgetDefinition{}, http.StatusNotFound, errors.New("widget instance not found")
	}
	record, err := s.loadInstance(r.Context(), session.UserID, id)
	if err != nil {
		return widgetInstanceRecord{}, plugins.WidgetDefinition{}, http.StatusNotFound, errors.New("widget instance not found")
	}
	check := mux.SetURLVars(r.Clone(r.Context()), map[string]string{"connectorId": record.Block.ConnectorID, "pluginId": record.Block.PluginID, "widgetId": record.Block.WidgetID})
	definition, _, status, err := s.resolve(check, widgetRequest{Revision: record.Block.Revision})
	if err != nil {
		return record, plugins.WidgetDefinition{}, status, err
	}
	return record, definition, http.StatusOK, nil
}

func widgetInstanceSummary(record widgetInstanceRecord, definition plugins.WidgetDefinition) map[string]any {
	actions := make([]map[string]any, 0, len(definition.Actions))
	for _, action := range definition.Actions {
		humanEnabled := record.Block.Mode == "live"
		agentEnabled := humanEnabled && (action.Kind == "" || action.Kind == "tool") && !action.Confirm
		reason := ""
		if !humanEnabled {
			reason = "saved snapshot is read-only"
		} else if action.Confirm {
			reason = "human approval required"
		} else if !agentEnabled {
			reason = "browser interaction only"
		}
		actions = append(actions, map[string]any{"id": action.ID, "kind": action.Kind, "requires_approval": action.Confirm, "enabled": humanEnabled, "agent_enabled": agentEnabled, "agent_disabled_reason": reason})
	}
	sources := make([]map[string]any, 0, len(definition.Sources))
	for _, source := range definition.Sources {
		sources = append(sources, map[string]any{"id": source.ID})
	}
	return map[string]any{"instance_id": record.Block.InstanceID, "name": definition.Name, "mode": record.Block.Mode, "snapshot": record.Block.Snapshot, "placement": record.Block.Placement, "preferred_size": record.Block.PreferredSize,
		"connector_id": record.Block.ConnectorID, "plugin_id": record.Block.PluginID, "widget_id": record.Block.WidgetID,
		"revision": definition.Revision, "state_version": record.Version, "state": record.State,
		"parameters": record.Block.Parameters, "parameter_schema": definition.Parameters, "state_schema": definition.State,
		"sources": sources, "actions": actions, "controls": widgetSemanticControls(definition.Root), "tree": definition.Root}
}

func widgetSemanticControls(root plugins.WidgetNode) []map[string]any {
	controls := make([]map[string]any, 0, 16)
	var visit func(plugins.WidgetNode)
	visit = func(node plugins.WidgetNode) {
		if len(controls) >= 64 {
			return
		}
		if node.ID != "" || node.ActionID != "" {
			controls = append(controls, map[string]any{"id": node.ID, "type": node.Type, "label": node.Label, "action_id": node.ActionID})
		}
		for _, child := range node.Children {
			visit(child)
		}
		if node.Detail != nil {
			visit(*node.Detail)
		}
		for _, slot := range node.Slots {
			for _, child := range slot {
				visit(child)
			}
		}
	}
	visit(root)
	return controls
}

func (s *widgetRuntime) HandleInstanceCollection(w http.ResponseWriter, r *http.Request) {
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 || offset > 100 {
		widgetError(w, http.StatusBadRequest, "invalid offset")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit == 0 {
		limit = 6
	}
	if limit < 1 || limit > 10 {
		widgetError(w, http.StatusBadRequest, "invalid limit")
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT instance_id FROM lma_widget_instances WHERE owner_user_id=? ORDER BY updated_at DESC LIMIT ? OFFSET ?`, session.UserID, limit+1, offset)
	if err != nil {
		widgetError(w, http.StatusInternalServerError, "widget instances unavailable")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	items := make([]map[string]any, 0, limit)
	for _, id := range ids {
		if len(items) == limit {
			break
		}
		record, definition, _, err := s.authorizedInstance(r, id)
		if err == nil {
			items = append(items, map[string]any{"instance_id": id, "name": definition.Name, "mode": record.Block.Mode, "revision": definition.Revision, "state_version": record.Version})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "next_offset": offset + min(len(ids), limit), "has_more": len(ids) > limit})
}

func (s *widgetRuntime) HandleInstance(w http.ResponseWriter, r *http.Request) {
	record, definition, status, err := s.authorizedInstance(r, mux.Vars(r)["instanceId"])
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(widgetInstanceSummary(record, definition))
}

type widgetInstanceMutation struct {
	ExpectedVersion int64          `json:"expected_version"`
	IdempotencyKey  string         `json:"idempotency_key"`
	State           map[string]any `json:"state,omitempty"`
	Event           any            `json:"event,omitempty"`
	Document        map[string]any `json:"document,omitempty"`
	ApprovalID      string         `json:"approval_id,omitempty"`
	SourceID        string         `json:"source_id,omitempty"`
}

func decodeInstanceMutation(w http.ResponseWriter, r *http.Request) (widgetInstanceMutation, bool) {
	var input widgetInstanceMutation
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.ExpectedVersion < 1 {
		widgetError(w, http.StatusBadRequest, "invalid widget mutation")
		return input, false
	}
	if _, err := uuid.Parse(input.IdempotencyKey); err != nil {
		widgetError(w, http.StatusBadRequest, "idempotency_key must be a UUID")
		return input, false
	}
	return input, true
}

func (s *widgetRuntime) claimInstanceMutation(ctx context.Context, record widgetInstanceRecord, input widgetInstanceMutation, operation string, stateJSON []byte) (int64, []byte, int, error) {
	var prior sql.NullString
	var priorStatus int
	encodedInput, _ := json.Marshal(input)
	requestHash := sha256.Sum256(append([]byte(operation+"\x00"), encodedInput...))
	hash := hex.EncodeToString(requestHash[:])
	var priorHash string
	err := s.db.QueryRowContext(ctx, `SELECT response_json,status_code,request_hash FROM lma_widget_instance_operations WHERE instance_id=? AND idempotency_key=?`, record.Block.InstanceID, input.IdempotencyKey).Scan(&prior, &priorStatus, &priorHash)
	if err == nil {
		if priorHash != hash {
			return 0, nil, 0, errors.New("idempotency key was used for another operation")
		}
		if prior.Valid {
			return record.Version, []byte(prior.String), priorStatus, nil
		}
		return 0, nil, 0, errors.New("operation is still pending")
	}
	if err != sql.ErrNoRows {
		return 0, nil, 0, err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM lma_widget_instance_operations WHERE instance_id=? AND created_at<?`, record.Block.InstanceID, time.Now().UTC().Add(-7*24*time.Hour))
	var operationCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lma_widget_instance_operations WHERE instance_id=?`, record.Block.InstanceID).Scan(&operationCount); err != nil {
		return 0, nil, 0, err
	}
	if operationCount >= 1024 {
		return 0, nil, 0, errors.New("widget instance mutation limit reached")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, 0, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO lma_widget_instance_operations (instance_id,idempotency_key,request_hash,created_at) VALUES (?,?,?,?)`, record.Block.InstanceID, input.IdempotencyKey, hash, time.Now().UTC())
	if err != nil {
		return 0, nil, 0, errors.New("operation already submitted")
	}
	var result sql.Result
	if stateJSON == nil {
		result, err = tx.ExecContext(ctx, `UPDATE lma_widget_instances SET state_version=state_version+1,updated_at=? WHERE instance_id=? AND state_version=?`, time.Now().UTC(), record.Block.InstanceID, input.ExpectedVersion)
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE lma_widget_instances SET state_json=?,state_version=state_version+1,updated_at=? WHERE instance_id=? AND state_version=?`, stateJSON, time.Now().UTC(), record.Block.InstanceID, input.ExpectedVersion)
	}
	if err != nil {
		return 0, nil, 0, err
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		return 0, nil, 0, errors.New("widget state changed; inspect the instance again")
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, 0, err
	}
	return input.ExpectedVersion + 1, nil, 0, nil
}

func (s *widgetRuntime) finishInstanceMutation(ctx context.Context, id, key string, status int, output []byte) {
	_, _ = s.db.ExecContext(ctx, `UPDATE lma_widget_instance_operations SET response_json=?,status_code=? WHERE instance_id=? AND idempotency_key=?`, output, status, id, key)
}

func (s *widgetRuntime) HandleInstanceState(w http.ResponseWriter, r *http.Request) {
	outcome := "denied"
	defer func() { s.auditInstance(r, mux.Vars(r)["instanceId"], "state", outcome) }()
	record, definition, status, err := s.authorizedInstance(r, mux.Vars(r)["instanceId"])
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if record.Block.Mode != "live" {
		widgetError(w, http.StatusConflict, "saved snapshots are read-only")
		return
	}
	input, ok := decodeInstanceMutation(w, r)
	if !ok {
		return
	}
	if input.State == nil {
		widgetError(w, http.StatusBadRequest, "state is required")
		return
	}
	if input.Event != nil || input.ApprovalID != "" || input.SourceID != "" {
		widgetError(w, http.StatusBadRequest, "invalid state request")
		return
	}
	state, err := plugins.ValidateWidgetState(definition, input.State)
	if err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return
	}
	encoded, _ := json.Marshal(state)
	if len(encoded) > 8<<10 {
		widgetError(w, http.StatusBadRequest, "state exceeds limit")
		return
	}
	version, prior, priorStatus, err := s.claimInstanceMutation(r.Context(), record, input, "state", encoded)
	if err != nil {
		widgetError(w, http.StatusConflict, err.Error())
		return
	}
	if prior != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(priorStatus)
		_, _ = w.Write(prior)
		if priorStatus < 400 {
			outcome = "allowed"
		}
		return
	}
	output, _ := json.Marshal(map[string]any{"state": state, "state_version": version})
	s.finishInstanceMutation(r.Context(), record.Block.InstanceID, input.IdempotencyKey, http.StatusOK, output)
	outcome = "allowed"
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(output)
}

func (s *widgetRuntime) HandleInstanceSource(w http.ResponseWriter, r *http.Request) {
	record, definition, status, err := s.authorizedInstance(r, mux.Vars(r)["instanceId"])
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	sourceID := mux.Vars(r)["sourceId"]
	found := false
	for _, source := range definition.Sources {
		if source.ID == sourceID && !source.Internal {
			found = true
			break
		}
	}
	if !found {
		widgetError(w, http.StatusNotFound, "source not found")
		return
	}
	if record.Block.Mode == "snapshot" {
		snapshot, ok := record.Block.Snapshot[sourceID]
		if !ok {
			widgetError(w, http.StatusNotFound, "snapshot unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snapshot)
		return
	}
	vars := map[string]string{"connectorId": record.Block.ConnectorID, "pluginId": record.Block.PluginID, "widgetId": record.Block.WidgetID, "sourceId": sourceID}
	input := widgetRequest{Revision: record.Block.Revision, Parameters: record.Block.Parameters, State: record.State}
	encoded, _ := json.Marshal(input)
	check := mux.SetURLVars(r.Clone(r.Context()), vars)
	check.Body = io.NopCloser(bytes.NewReader(encoded))
	s.HandleSnapshot(w, check)
}

func (s *widgetRuntime) HandleInstanceRefresh(w http.ResponseWriter, r *http.Request) {
	outcome := "denied"
	defer func() { s.auditInstance(r, mux.Vars(r)["instanceId"], "refresh", outcome) }()
	record, definition, status, err := s.authorizedInstance(r, mux.Vars(r)["instanceId"])
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if record.Block.Mode != "live" {
		widgetError(w, http.StatusConflict, "saved snapshots are read-only")
		return
	}
	input, ok := decodeInstanceMutation(w, r)
	if !ok {
		return
	}
	if input.State != nil || input.ApprovalID != "" || input.Event != nil {
		widgetError(w, http.StatusBadRequest, "invalid refresh request")
		return
	}
	sourceIDs := make([]string, 0, len(definition.Sources))
	for _, source := range definition.Sources {
		if source.Internal {
			continue
		}
		if input.SourceID == "" || input.SourceID == source.ID {
			sourceIDs = append(sourceIDs, source.ID)
		}
	}
	if len(sourceIDs) == 0 {
		widgetError(w, http.StatusNotFound, "source not found")
		return
	}
	version, prior, priorStatus, err := s.claimInstanceMutation(r.Context(), record, input, "refresh", nil)
	if err != nil {
		widgetError(w, http.StatusConflict, err.Error())
		return
	}
	if prior != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(priorStatus)
		_, _ = w.Write(prior)
		if priorStatus < 400 {
			outcome = "allowed"
		}
		return
	}
	results := make(map[string]json.RawMessage, len(sourceIDs))
	totalBytes := 0

	fail := func(status int, message string) {
		output, _ := json.Marshal(map[string]any{
			"error":         message,
			"state_version": version,
		})

		s.finishInstanceMutation(
			r.Context(),
			record.Block.InstanceID,
			input.IdempotencyKey,
			status,
			output,
		)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(output)
	}

	for _, id := range sourceIDs {
		check := mux.SetURLVars(
			r.Clone(r.Context()),
			map[string]string{
				"instanceId": record.Block.InstanceID,
				"sourceId":   id,
			},
		)

		response := httptest.NewRecorder()
		s.HandleInstanceSource(response, check)

		if response.Code != http.StatusOK {
			fail(response.Code, "widget source unavailable")
			return
		}

		payload := response.Body.Bytes()

		if len(payload) > widgetMaxEnvelopeBytes {
			fail(
				http.StatusBadGateway,
				"widget source envelope exceeds limit",
			)
			return
		}

		if totalBytes+len(payload) > widgetMaxRefreshResponseBytes {
			fail(
				http.StatusBadGateway,
				"combined widget refresh exceeds limit; refresh individual sources",
			)
			return
		}

		if !json.Valid(payload) {
			fail(
				http.StatusBadGateway,
				"invalid widget source response",
			)
			return
		}

		totalBytes += len(payload)
		results[id] = json.RawMessage(payload)
	}

	output, err := json.Marshal(map[string]any{
		"state_version": version,
		"sources":       results,
	})

	if err != nil {
		fail(
			http.StatusBadGateway,
			"widget refresh could not be encoded",
		)
		return
	}

	if len(output) > widgetMaxRefreshResponseBytes {
		fail(
			http.StatusBadGateway,
			"combined widget refresh exceeds limit",
		)
		return
	}

	s.finishInstanceMutation(
		r.Context(),
		record.Block.InstanceID,
		input.IdempotencyKey,
		http.StatusOK,
		output,
	)

	outcome = "allowed"
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(output)
}

func (s *widgetRuntime) HandleInstanceAction(w http.ResponseWriter, r *http.Request) {
	outcome := "denied"
	defer func() { s.auditInstance(r, mux.Vars(r)["instanceId"], "invoke", outcome) }()
	record, definition, status, err := s.authorizedInstance(r, mux.Vars(r)["instanceId"])
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if record.Block.Mode != "live" {
		widgetError(w, http.StatusConflict, "saved snapshots are read-only")
		return
	}
	actionID := mux.Vars(r)["actionId"]
	var action *plugins.WidgetAction
	for i := range definition.Actions {
		if definition.Actions[i].ID == actionID {
			action = &definition.Actions[i]
			break
		}
	}
	if action == nil {
		widgetError(w, http.StatusNotFound, "action not found")
		return
	}
	if action.Kind != "" && action.Kind != "tool" {
		widgetError(w, http.StatusBadRequest, "local action is handled by the widget host")
		return
	}
	input, ok := decodeInstanceMutation(w, r)
	if !ok {
		return
	}
	if input.State != nil || input.SourceID != "" {
		widgetError(w, http.StatusBadRequest, "action state must be saved separately")
		return
	}
	if action.Confirm && input.ApprovalID == "" {
		widgetError(w, http.StatusForbidden, "human approval is required")
		return
	}
	version, prior, priorStatus, err := s.claimInstanceMutation(r.Context(), record, input, "action:"+actionID, nil)
	if err != nil {
		widgetError(w, http.StatusConflict, err.Error())
		return
	}
	if prior != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(priorStatus)
		_, _ = w.Write(prior)
		if priorStatus < 400 {
			outcome = "allowed"
		}
		return
	}
	vars := map[string]string{"connectorId": record.Block.ConnectorID, "pluginId": record.Block.PluginID, "widgetId": record.Block.WidgetID, "actionId": actionID}
	body, _ := json.Marshal(widgetRequest{Revision: record.Block.Revision, Parameters: record.Block.Parameters, State: record.State, Event: input.Event, Document: input.Document, ApprovalID: input.ApprovalID})
	check := mux.SetURLVars(r.Clone(r.Context()), vars)
	check.Body = io.NopCloser(bytes.NewReader(body))
	response := httptest.NewRecorder()
	s.HandleAction(response, check)
	if response.Code != http.StatusOK {
		output, _ := json.Marshal(map[string]any{"error": "widget action failed", "state_version": version})
		s.finishInstanceMutation(r.Context(), record.Block.InstanceID, input.IdempotencyKey, response.Code, output)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response.Code)
		_, _ = w.Write(output)
		return
	}
	output, _ := json.Marshal(map[string]any{"state_version": version, "result": json.RawMessage(response.Body.Bytes())})
	s.finishInstanceMutation(r.Context(), record.Block.InstanceID, input.IdempotencyKey, http.StatusOK, output)
	outcome = "allowed"
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(output)
}

func (s *widgetRuntime) agentInteract(ctx context.Context, original *http.Request, userID, tool string, args map[string]any, allowedServers []string) (string, error) {
	if original == nil || s.mcp.SessionUser == nil {
		return "", errors.New("widget session unavailable")
	}
	session, err := s.mcp.SessionUser(original)
	if err != nil || session == nil || session.UserID != userID {
		return "", errors.New("widget session unavailable")
	}
	if tool == "list_instances" {
		offset, _ := widgetAgentInt(args["offset"])
		limit, ok := widgetAgentInt(args["limit"])
		if !ok || limit == 0 {
			limit = 6
		}
		if offset < 0 || offset > 100 || limit < 1 || limit > 10 {
			return "", errors.New("invalid widget pagination")
		}
		rows, err := s.db.QueryContext(ctx, `SELECT instance_id FROM lma_widget_instances WHERE owner_user_id=? ORDER BY updated_at DESC LIMIT 110`, userID)
		if err != nil {
			return "", err
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		items := make([]map[string]any, 0, limit)
		matched := 0
		for _, id := range ids {
			record, definition, _, err := s.authorizedInstance(original, id)
			if err != nil || !widgetAgentPluginAllowed(record.Block.PluginID, allowedServers) {
				continue
			}
			if matched >= offset && len(items) < limit {
				items = append(items, map[string]any{"instance_id": id, "name": definition.Name, "mode": record.Block.Mode, "state_version": record.Version})
			}
			matched++
		}
		encoded, _ := json.Marshal(map[string]any{"items": items, "total": matched, "next_offset": offset + len(items)})
		s.auditInstance(original.Clone(context.WithValue(ctx, widgetInstanceActorKey{}, "agent")), "", "discover", "allowed")
		return string(encoded), nil
	}
	if tool != "use_instance" {
		return "", errors.New("unknown widget tool")
	}
	id, _ := args["instance_id"].(string)
	op, _ := args["operation"].(string)
	record, definition, _, err := s.authorizedInstance(original, id)
	if err != nil || !widgetAgentPluginAllowed(record.Block.PluginID, allowedServers) {
		return "", errors.New("widget instance unavailable")
	}
	vars := map[string]string{"instanceId": id}
	var handler http.HandlerFunc
	var body any
	switch op {
	case "inspect":
		handler = s.HandleInstance
	case "read":
		sourceID, _ := args["source_id"].(string)
		if sourceID == "" {
			return "", errors.New("source_id is required")
		}
		vars["sourceId"] = sourceID
		handler = s.HandleInstanceSource
	case "refresh":
		version, ok := widgetAgentInt(args["expected_version"])
		if !ok {
			return "", errors.New("expected_version is required")
		}
		key, _ := args["idempotency_key"].(string)
		sourceID, _ := args["source_id"].(string)
		body = widgetInstanceMutation{ExpectedVersion: int64(version), IdempotencyKey: key, SourceID: sourceID}
		handler = s.HandleInstanceRefresh
	case "state":
		version, ok := widgetAgentInt(args["expected_version"])
		if !ok {
			return "", errors.New("expected_version is required")
		}
		key, _ := args["idempotency_key"].(string)
		state, ok := args["state"].(map[string]any)
		if !ok {
			return "", errors.New("state is required")
		}
		body = widgetInstanceMutation{ExpectedVersion: int64(version), IdempotencyKey: key, State: state}
		handler = s.HandleInstanceState
	case "invoke":
		version, ok := widgetAgentInt(args["expected_version"])
		if !ok {
			return "", errors.New("expected_version is required")
		}
		key, _ := args["idempotency_key"].(string)
		actionID, _ := args["action_id"].(string)
		if actionID == "" {
			return "", errors.New("action_id is required")
		}
		vars["actionId"] = actionID
		body = widgetInstanceMutation{ExpectedVersion: int64(version), IdempotencyKey: key, Event: args["event"]}
		handler = s.HandleInstanceAction
	case "navigate":
		if record.Block.Mode == "snapshot" {
			return "", errors.New("saved snapshot is read-only")
		}
		encoded, _ := json.Marshal(map[string]any{"url": "/widget-instances/" + id, "instance_id": id, "name": definition.Name})
		s.auditInstance(original.Clone(context.WithValue(ctx, widgetInstanceActorKey{}, "agent")), id, "navigate", "allowed")
		return string(encoded), nil
	default:
		return "", errors.New("unsupported widget operation")
	}
	check := mux.SetURLVars(original.Clone(context.WithValue(ctx, widgetInstanceActorKey{}, "agent")), vars)
	if body != nil {
		encoded, _ := json.Marshal(body)
		check.Body = io.NopCloser(bytes.NewReader(encoded))
	}
	response := httptest.NewRecorder()
	handler(response, check)
	if op != "state" && op != "invoke" && op != "refresh" {
		outcome := "allowed"
		if response.Code >= 400 {
			outcome = "denied"
		}
		s.auditInstance(check, id, op, outcome)
	}
	if response.Code >= 400 {
		return "", errors.New("widget operation failed: " + strings.TrimSpace(response.Body.String()))
	}
	if op == "inspect" {
		var compact map[string]any
		if json.Unmarshal(response.Body.Bytes(), &compact) == nil {
			delete(compact, "tree")
			delete(compact, "snapshot")
			encoded, _ := json.Marshal(compact)
			if len(encoded) > 16<<10 {
				return "", errors.New("widget inspection exceeds agent limit")
			}
			return string(encoded), nil
		}
	}
	if response.Body.Len() > 16<<10 {
		return "", errors.New("widget result exceeds agent limit; use a narrower source")
	}
	return response.Body.String(), nil
}

func widgetAgentInt(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		if number >= 0 && number <= 1000000000 && number == float64(int(number)) {
			return int(number), true
		}
	case int:
		if number >= 0 {
			return number, true
		}
	}
	return 0, false
}

func widgetAgentPluginAllowed(pluginID string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if strings.EqualFold(strings.TrimSpace(item), pluginID) {
			return true
		}
	}
	return false
}
