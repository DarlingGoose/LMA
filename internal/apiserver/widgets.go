package apiserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

// widgetRuntime resolves every source/action against the connector's current,
// owner-visible catalog. Execution is forwarded into the existing MCP HTTP
// handlers so grants, approval consumption, rate limits and audit stay intact.
type widgetRuntime struct {
	db                *sql.DB
	connectors        tunnel.Store
	mcp               mcp.Service
	files             *files.Service
	sequence          atomic.Uint64
	mu                sync.Mutex
	groups            map[string]*widgetPollGroup
	subs              map[string]*widgetSubscription
	pollSlots         chan struct{}
	provider          widgetSourceProvider
	resourceCache     map[string]widgetResourceCacheEntry
	hlsKey            []byte
	actionGuards      map[widgetActionGuardKey]widgetActionGuard
	resourceFetcher   widgetResourceFetcher
	playbackTransport widgetPlaybackTransport
}

type widgetActionGuardKey struct{ pluginID, toolName string }
type widgetActionGuard func(*http.Request, string, map[string]any) error

type widgetRequest struct {
	Revision   int            `json:"revision"`
	Parameters map[string]any `json:"parameters,omitempty"`
	State      map[string]any `json:"state,omitempty"`
	Event      any            `json:"event,omitempty"`
	Document   map[string]any `json:"document,omitempty"`
	ApprovalID string         `json:"approval_id,omitempty"`
	Sources    map[string]any `json:"-"`
	Item       map[string]any `json:"-"`
}

func widgetError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": mcp.SanitizeText(message, mcp.MaxErrorBytes)})
}

func (s *widgetRuntime) fetchResource(
	ctx context.Context,
	resource plugins.WidgetResource,
	rawURL string,
) ([]byte, string, error) {
	if s.resourceFetcher != nil {
		return s.resourceFetcher(ctx, resource, rawURL)
	}

	return fetchWidgetResource(
		ctx,
		resource,
		rawURL,
		nil,
		nil,
		nil,
	)
}

func (s *widgetRuntime) resolve(r *http.Request, req widgetRequest) (plugins.WidgetDefinition, string, int, error) {
	if s.mcp.SessionUser == nil {
		return plugins.WidgetDefinition{}, "", http.StatusUnauthorized, errors.New("authentication required")
	}
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil || session.UserID == "" {
		return plugins.WidgetDefinition{}, "", http.StatusUnauthorized, errors.New("authentication required")
	}
	vars := mux.Vars(r)
	connectorID, pluginID, widgetID := vars["connectorId"], vars["pluginId"], vars["widgetId"]
	if connectorID == "" || pluginID == "" || widgetID == "" || req.Revision < 1 {
		return plugins.WidgetDefinition{}, "", http.StatusBadRequest, errors.New("connector, plugin, widget and positive revision are required")
	}
	conn, err := s.connectors.GetConnector(r.Context(), connectorID)
	if err != nil || conn.OwnerUserID != session.UserID {
		return plugins.WidgetDefinition{}, "", http.StatusNotFound, errors.New("widget not found")
	}
	if !conn.IsRoutable(time.Now()) {
		return plugins.WidgetDefinition{}, "", http.StatusServiceUnavailable, errors.New("connector is offline")
	}
	if conn.Capabilities.Plugins == nil {
		return plugins.WidgetDefinition{}, "", http.StatusNotFound, errors.New("widget not found")
	}
	for _, item := range conn.Capabilities.Plugins.Widgets {
		if item.PluginID != pluginID {
			continue
		}
		var definition plugins.WidgetDefinition
		if json.Unmarshal(item.Definition, &definition) == nil && definition.ID == widgetID && definition.Revision == req.Revision {
			return definition, connectorID, http.StatusOK, nil
		}
	}
	return plugins.WidgetDefinition{}, "", http.StatusNotFound, errors.New("widget revision not found")
}

func decodeWidgetRequest(w http.ResponseWriter, r *http.Request) (widgetRequest, bool) {
	var req widgetRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		widgetError(w, http.StatusBadRequest, "invalid widget request")
		return req, false
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		widgetError(w, http.StatusBadRequest, "invalid widget request")
		return req, false
	}
	return req, true
}

func normalizeWidgetRequest(w http.ResponseWriter, definition plugins.WidgetDefinition, req *widgetRequest) bool {
	params, err := plugins.ValidateWidgetParameters(definition, req.Parameters)
	if err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return false
	}
	req.Parameters = params
	state, err := plugins.ValidateWidgetState(definition, req.State)
	if err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return false
	}
	req.State = state
	return true
}

type widgetDepthKey struct{}
type widgetBudgetKey struct{}
type widgetInternalResourceKey struct{}

func (s *widgetRuntime) hydrateSourceDependencies(r *http.Request, req *widgetRequest, source plugins.WidgetSource) error {
	names := map[string]struct{}{}
	collectActionSources(source.Arguments, names)
	collectActionSources(source.When, names)
	if len(names) == 0 {
		return nil
	}
	if len(names) > 2 {
		return errors.New("source dependency limit exceeded")
	}
	req.Sources = make(map[string]any, len(names))
	for name := range names {
		vars := make(map[string]string)
		for key, value := range mux.Vars(r) {
			vars[key] = value
		}
		vars["sourceId"] = name
		encoded, err := json.Marshal(req)
		if err != nil {
			return err
		}
		check := r.Clone(r.Context())
		check.Body = io.NopCloser(bytes.NewReader(encoded))
		check = mux.SetURLVars(check, vars)
		w := httptest.NewRecorder()
		s.HandleSnapshot(w, check)
		if w.Code != http.StatusOK {
			return fmt.Errorf("source dependency %q is unavailable", name)
		}
		var envelope struct {
			Data any `json:"data"`
		}
		if json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
			return fmt.Errorf("source dependency %q is invalid", name)
		}
		req.Sources[name] = envelope.Data
	}
	return nil
}

func actionEventAllowed(node plugins.WidgetNode, actionID string, event any) bool {
	if node.Type == "video" && node.ProgressActionID == actionID {
		return validPlaybackProgressEvent(event)
	}
	if node.ActionID == actionID {
		switch node.Type {
		case "button":
			if event == nil {
				return true
			}
		case "form":
			if event == nil {
				return true
			}
		case "list", "table":
			if key, ok := event.(string); ok && key != "" && len(key) <= 128 {
				return true
			}
		case "date":
			if value, ok := event.(string); ok && len(value) == 10 && regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`).MatchString(value) {
				if parsed, err := time.Parse("2006-01-02", value); err == nil && parsed.Format("2006-01-02") == value {
					return true
				}
			}
		case "input", "select":
			if value, ok := event.(string); ok && len(value) <= 512 {
				return true
			}
		case "toggle":
			if _, ok := event.(bool); ok {
				return true
			}
		case "slider":
			if value, ok := event.(float64); ok && value >= 0 && value <= 100 {
				return true
			}
		}
	}
	for _, child := range node.Children {
		if actionEventAllowed(child, actionID, event) {
			return true
		}
	}
	if node.Detail != nil && actionEventAllowed(*node.Detail, actionID, event) {
		return true
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if actionEventAllowed(child, actionID, event) {
				return true
			}
		}
	}
	return false
}

func validPlaybackProgressEvent(event any) bool {
	values, ok := event.(map[string]any)
	if !ok || len(values) != 5 {
		return false
	}
	item, ok := values["item_id"].(string)
	if !ok || item == "" || len(item) > 128 {
		return false
	}
	position, ok := values["position_seconds"].(float64)
	if !ok || math.IsNaN(position) || math.IsInf(position, 0) || position < 0 {
		return false
	}
	duration, ok := values["duration_seconds"].(float64)
	if !ok || math.IsNaN(duration) || math.IsInf(duration, 0) || duration < 0 || duration > 0 && position > duration {
		return false
	}
	finished, ok := values["finished"].(bool)
	if !ok {
		return false
	}
	name, ok := values["event"].(string)
	if !ok {
		return false
	}
	switch name {
	case "play", "progress", "pause", "seek", "ended", "close":
		return !finished || name == "ended"
	default:
		return false
	}
}

func findSelectAction(node plugins.WidgetNode, actionID string) *plugins.WidgetNode {
	if node.Type == "select" && node.ActionID == actionID {
		return &node
	}
	for _, child := range node.Children {
		if found := findSelectAction(child, actionID); found != nil {
			return found
		}
	}
	if node.Detail != nil {
		return findSelectAction(*node.Detail, actionID)
	}
	return nil
}

func findCollectionAction(node plugins.WidgetNode, actionID string) *plugins.WidgetNode {
	if (node.Type == "list" || node.Type == "table") && node.ActionID == actionID {
		return &node
	}
	for _, child := range node.Children {
		if found := findCollectionAction(child, actionID); found != nil {
			return found
		}
	}
	if node.Detail != nil {
		return findCollectionAction(*node.Detail, actionID)
	}
	return nil
}

func (s *widgetRuntime) collectionEventItem(r *http.Request, req widgetRequest, node plugins.WidgetNode) (map[string]any, bool) {
	parts := strings.Split(strings.TrimPrefix(node.Items, "$"), ".")
	if len(parts) < 2 || parts[0] != "sources" || node.ItemKey == "" {
		return nil, false
	}
	vars := make(map[string]string)
	for key, value := range mux.Vars(r) {
		vars[key] = value
	}
	vars["sourceId"] = parts[1]
	encoded, err := json.Marshal(req)
	if err != nil {
		return nil, false
	}
	check := mux.SetURLVars(r.Clone(r.Context()), vars)
	check.Body = io.NopCloser(bytes.NewReader(encoded))
	w := httptest.NewRecorder()
	s.HandleSnapshot(w, check)
	if w.Code != http.StatusOK {
		return nil, false
	}
	var envelope struct {
		Data any `json:"data"`
	}
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
		return nil, false
	}
	var current any = envelope.Data
	for _, field := range parts[2:] {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[field]
		if !ok {
			return nil, false
		}
	}
	rows, ok := current.([]any)
	if !ok {
		return nil, false
	}
	key, ok := req.Event.(string)
	if !ok {
		return nil, false
	}
	matches := 0
	var selected map[string]any
	for _, row := range rows {
		object, ok := row.(map[string]any)
		if !ok {
			continue
		}
		if value, ok := object[node.ItemKey]; ok && fmt.Sprint(value) == key {
			matches++
			selected = object
		}
	}
	return selected, matches == 1
}

func (s *widgetRuntime) selectEventAllowed(r *http.Request, req widgetRequest, node plugins.WidgetNode) bool {
	parts := strings.Split(strings.TrimPrefix(node.Options, "$"), ".")
	if len(parts) < 2 || parts[0] != "sources" {
		return false
	}
	vars := make(map[string]string)
	for key, value := range mux.Vars(r) {
		vars[key] = value
	}
	vars["sourceId"] = parts[1]
	encoded, err := json.Marshal(req)
	if err != nil {
		return false
	}
	check := r.Clone(r.Context())
	check.Body = io.NopCloser(bytes.NewReader(encoded))
	check = mux.SetURLVars(check, vars)
	w := httptest.NewRecorder()
	s.HandleSnapshot(w, check)
	if w.Code != http.StatusOK {
		return false
	}
	var envelope struct {
		Data any `json:"data"`
	}
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
		return false
	}
	var current any = envelope.Data
	for _, field := range parts[2:] {
		object, ok := current.(map[string]any)
		if !ok {
			return false
		}
		current, ok = object[field]
		if !ok {
			return false
		}
	}
	options, ok := current.([]any)
	if !ok {
		return false
	}
	value, ok := req.Event.(string)
	if !ok {
		return false
	}
	for _, option := range options {
		object, ok := option.(map[string]any)
		if !ok {
			continue
		}
		selected := object[node.OptionValue]
		if selected != nil && fmt.Sprint(selected) == value {
			return true
		}
	}
	return false
}

func resolveWidgetValue(value any, req widgetRequest) (any, error) {
	switch v := value.(type) {
	case string:
		if !strings.HasPrefix(v, "$") {
			return v, nil
		}
		parts := strings.Split(strings.TrimPrefix(v, "$"), ".")
		if len(parts) < 2 {
			return nil, fmt.Errorf("invalid widget binding")
		}
		var current any
		switch parts[0] {
		case "params":
			current = req.Parameters
		case "sources":
			current = req.Sources
		case "state":
			current = req.State
		case "event":
			event := map[string]any{"value": req.Event}
			if fields, ok := req.Event.(map[string]any); ok {
				for key, field := range fields {
					if key != "value" {
						event[key] = field
					}
				}
			}
			current = event
		case "item":
			current = req.Item
		case "document":
			current = req.Document
		default:
			return nil, fmt.Errorf("widget binding %q is not supported for server actions", parts[0])
		}
		for _, part := range parts[1:] {
			object, ok := current.(map[string]any)
			if !ok {
				return nil, errors.New("widget binding is unavailable")
			}
			current, ok = object[part]
			if !ok {
				return nil, errors.New("widget binding is unavailable")
			}
		}
		return current, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			resolved, err := resolveWidgetValue(item, req)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			resolved, err := resolveWidgetValue(item, req)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return v, nil
	}
}

func collectActionSources(value any, names map[string]struct{}) {
	switch v := value.(type) {
	case string:
		if strings.HasPrefix(v, "$sources.") {
			parts := strings.Split(v, ".")
			if len(parts) > 1 {
				names[parts[1]] = struct{}{}
			}
		}
	case map[string]any:
		for _, item := range v {
			collectActionSources(item, names)
		}
	case []any:
		for _, item := range v {
			collectActionSources(item, names)
		}
	}
}

func (s *widgetRuntime) hydrateActionSources(r *http.Request, req *widgetRequest, args map[string]any) error {
	names := map[string]struct{}{}
	collectActionSources(args, names)
	if len(names) == 0 {
		return nil
	}
	req.Sources = make(map[string]any, len(names))
	for name := range names {
		vars := make(map[string]string)
		for key, value := range mux.Vars(r) {
			vars[key] = value
		}
		vars["sourceId"] = name
		encoded, err := json.Marshal(req)
		if err != nil {
			return err
		}
		check := r.Clone(r.Context())
		check.Body = io.NopCloser(bytes.NewReader(encoded))
		check = mux.SetURLVars(check, vars)
		w := httptest.NewRecorder()
		s.HandleSnapshot(w, check)
		if w.Code != http.StatusOK {
			return fmt.Errorf("action source %q is unavailable", name)
		}
		var envelope struct {
			Data any `json:"data"`
		}
		if json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
			return fmt.Errorf("action source %q is invalid", name)
		}
		req.Sources[name] = envelope.Data
	}
	return nil
}

func widgetArguments(args map[string]any, req widgetRequest) (map[string]any, error) {
	resolved, err := resolveWidgetValue(args, req)
	if err != nil {
		return nil, err
	}
	if resolved == nil {
		return map[string]any{}, nil
	}
	return resolved.(map[string]any), nil
}

func (s *widgetRuntime) forward(w http.ResponseWriter, r *http.Request, handler http.HandlerFunc, vars map[string]string, body any) {
	encoded, err := json.Marshal(body)
	if err != nil {
		widgetError(w, http.StatusBadRequest, "invalid widget arguments")
		return
	}
	forwarded := r.Clone(r.Context())
	originVars := mux.Vars(r)
	origin := "widget:" + originVars["pluginId"] + "/" + originVars["widgetId"]
	if actionID := originVars["actionId"]; actionID != "" {
		origin += "/action/" + actionID
	}
	if sourceID := originVars["sourceId"]; sourceID != "" {
		origin += "/source/" + sourceID
	}
	if parameterID := originVars["parameterId"]; parameterID != "" {
		origin += "/selector/" + parameterID
	}
	forwarded = forwarded.WithContext(mcp.WithCallOrigin(forwarded.Context(), origin))
	forwarded.Body = io.NopCloser(bytes.NewReader(encoded))
	forwarded.ContentLength = int64(len(encoded))
	forwarded = mux.SetURLVars(forwarded, vars)
	result := httptest.NewRecorder()
	handler(result, forwarded)
	response := result.Result()
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, mcp.HardMaxOutputBytes+1))
	if err != nil || len(responseBody) > mcp.HardMaxOutputBytes {
		widgetError(w, http.StatusBadGateway, "widget tool response exceeds limit")
		return
	}
	for key, values := range response.Header {
		if strings.EqualFold(key, "Content-Length") {
			continue
		}
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(responseBody)
}

func (s *widgetRuntime) HandleSnapshot(w http.ResponseWriter, r *http.Request) {
	budget, _ := r.Context().Value(widgetBudgetKey{}).(*atomic.Int32)
	if budget == nil {
		budget = &atomic.Int32{}
		r = r.WithContext(context.WithValue(r.Context(), widgetBudgetKey{}, budget))
	}
	if budget.Add(1) > 8 {
		widgetError(w, http.StatusBadRequest, "source dependency execution limit exceeded")
		return
	}
	depth, _ := r.Context().Value(widgetDepthKey{}).(int)
	if depth >= 8 {
		widgetError(w, http.StatusBadRequest, "source dependency depth exceeded")
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), widgetDepthKey{}, depth+1))
	req, ok := decodeWidgetRequest(w, r)
	if !ok {
		return
	}
	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if !normalizeWidgetRequest(w, definition, &req) {
		return
	}
	sourceID := mux.Vars(r)["sourceId"]
	var source *plugins.WidgetSource
	for i := range definition.Sources {
		if definition.Sources[i].ID == sourceID {
			source = &definition.Sources[i]
			break
		}
	}
	if source == nil {
		widgetError(w, http.StatusNotFound, "source not found")
		return
	}
	if source.Internal && r.Context().Value(widgetInternalResourceKey{}) != true {
		widgetError(w, http.StatusNotFound, "source not found")
		return
	}
	if source.When != "" && !strings.HasPrefix(source.When, "$sources.") {
		condition, err := resolveWidgetValue(source.When, req)
		if err != nil || !widgetCondition(condition) {
			widgetEmptySource(w, s.sequence.Add(1))
			return
		}
	}
	if err := s.hydrateSourceDependencies(r, &req, *source); err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.HasPrefix(source.When, "$sources.") {
		condition, err := resolveWidgetValue(source.When, req)
		if err != nil || !widgetCondition(condition) {
			widgetEmptySource(w, s.sequence.Add(1))
			return
		}
	}
	tool, err := s.mcp.Store.GetTool(r.Context(), connectorID, mux.Vars(r)["pluginId"], source.Tool)
	if err != nil || tool == nil ||
		tool.InternalOnly ||
		!tool.ReadOnlyHint ||
		tool.DestructiveHint {
		widgetError(
			w,
			http.StatusForbidden,
			"source tool is not available as read-only",
		)
		return
	}
	args, err := widgetArguments(source.Arguments, req)
	if err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return
	}
	callBody := map[string]any{"connector_id": connectorID, "arguments": args, "expected_schema_hash": tool.SchemaHash}
	if source.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, done := context.WithTimeout(r.Context(), time.Duration(source.TimeoutSeconds)*time.Second)
		cancel = done
		defer cancel()
		r = r.WithContext(ctx)
	}
	recorder := httptest.NewRecorder()
	s.forward(recorder, r, s.mcp.HandleCallTool, map[string]string{"serverId": mux.Vars(r)["pluginId"], "toolName": source.Tool}, callBody)
	response := recorder.Result()
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		for key, values := range response.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(response.Body, widgetArtifactThreshold))
		return
	}
	var call struct {
		Result      mcp.CallToolResult `json:"result"`
		RawResponse string             `json:"raw_response"`
	}
	// A projected HTTP call can include a 256 KiB original alongside its
	// model-facing result. Read the bounded envelope before selecting a view.
	if json.NewDecoder(io.LimitReader(response.Body, mcp.HardMaxOutputBytes)).Decode(&call) != nil {
		widgetError(w, http.StatusBadGateway, "source returned an error")
		return
	}
	data, err := decodeWidgetSourceResultLimit(widgetSourceResult(call.Result, call.RawResponse, *source), *source, widgetMaxSourceBytes)
	if err != nil {
		widgetError(w, http.StatusBadGateway, err.Error())
		return
	}
	result := map[string]any{
		"sequence":  s.sequence.Add(1),
		"timestamp": time.Now().UTC(),
		"status":    "ready",
		"data":      data,
	}

	dataJSON, err := json.Marshal(data)
	if err != nil {
		widgetError(w, http.StatusBadGateway,
			"source result could not be encoded")
		return
	}

	if !source.Internal && len(dataJSON) > widgetArtifactThreshold {
		artifact, err := s.saveWidgetArtifact(
			r, definition, *source, dataJSON,
		)
		if err != nil {
			widgetError(w, http.StatusServiceUnavailable,
				"widget artifact storage is unavailable")
			return
		}

		// Artifacts retain large results for inspection.
		// Widget bindings must receive the original validated
		// structured data, not a lossy diagnostic preview.
		result["artifact"] = artifact
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func widgetCondition(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return strings.TrimSpace(v) != ""
	case float64:
		return v != 0
	default:
		return true
	}
}

func widgetEmptySource(w http.ResponseWriter, sequence uint64) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"sequence": sequence, "timestamp": time.Now().UTC(), "status": "empty", "data": nil})
}

func widgetSourceResult(result mcp.CallToolResult, rawResponse string, source plugins.WidgetSource) mcp.CallToolResult {
	if rawResponse != "" && source.ResponseView != "projected" && !result.IsError {
		return mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": rawResponse}}}
	}
	return result
}

func decodeWidgetSourceResult(result mcp.CallToolResult, source plugins.WidgetSource) (any, error) {
	return decodeWidgetSourceResultLimit(result, source, widgetArtifactThreshold)
}

func decodeWidgetSourceResultLimit(result mcp.CallToolResult, source plugins.WidgetSource, limit int) (any, error) {
	if result.IsError {
		return nil, errors.New("source returned an error")
	}
	var data any
	if result.StructuredContent != nil {
		data = result.StructuredContent
	} else {
		text := ""
		for _, content := range result.Content {
			if content["type"] == "text" {
				text, _ = content["text"].(string)
				break
			}
		}
		if source.Decoder == "text" {
			data = text
		} else if json.Unmarshal([]byte(text), &data) != nil {
			return nil, errors.New("source did not return JSON")
		}
	}
	dataJSON, err := json.Marshal(data)
	if err != nil || len(dataJSON) > limit {
		return nil, errors.New("source result exceeds limit")
	}
	if len(source.OutputSchema) > 0 {
		schema, _ := json.Marshal(source.OutputSchema)
		check, err := reliability.ValidateJSONAgainstSchema(schema, dataJSON, reliability.SchemaOptions{MaxPayloadBytes: limit})
		if err != nil || check.Status != reliability.StatusPassed {
			return nil, errors.New("source result failed schema validation")
		}
	}
	return data, nil
}

func (s *widgetRuntime) HandleApprove(w http.ResponseWriter, r *http.Request) {
	s.handleAction(w, r, true)
}
func (s *widgetRuntime) HandleAction(w http.ResponseWriter, r *http.Request) {
	s.handleAction(w, r, false)
}

func validateWidgetDocument(action plugins.WidgetAction, document map[string]any) error {
	if document == nil {
		if action.DocumentInput {
			return errors.New("document context is required")
		}
		return nil
	}
	if !action.HostButton || !action.DocumentInput || len(document) != 3 {
		return errors.New("document context is unavailable")
	}
	for _, key := range []string{"content", "language", "title"} {
		value, ok := document[key].(string)
		limit := 12000
		if key != "content" {
			limit = 120
		}
		if !ok || len(value) > limit {
			return errors.New("invalid document context")
		}
	}
	return nil
}

func (s *widgetRuntime) handleAction(w http.ResponseWriter, r *http.Request, approve bool) {
	req, ok := decodeWidgetRequest(w, r)
	if !ok {
		return
	}
	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if !normalizeWidgetRequest(w, definition, &req) {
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
		widgetError(w, http.StatusBadRequest, "local action cannot invoke a tool")
		return
	}
	if err := validateWidgetDocument(*action, req.Document); err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return
	}
	if (action.HostButton && req.Event != nil) || (!action.HostButton && !actionEventAllowed(definition.Root, actionID, req.Event)) {
		widgetError(w, http.StatusBadRequest, "invalid action event")
		return
	}
	if node := findSelectAction(definition.Root, actionID); node != nil && req.Event != nil && !s.selectEventAllowed(r, req, *node) {
		widgetError(w, http.StatusBadRequest, "selected option is unavailable")
		return
	}
	if node := findCollectionAction(definition.Root, actionID); node != nil {
		item, allowed := s.collectionEventItem(r, req, *node)
		if !allowed {
			widgetError(w, http.StatusBadRequest, "selected item is unavailable")
			return
		}
		req.Item = item
	}
	if !approve && action.Confirm && req.ApprovalID == "" {
		widgetError(w, http.StatusForbidden, "action approval is required")
		return
	}
	if err := s.hydrateActionSources(r, &req, action.Arguments); err != nil {
		widgetError(w, http.StatusBadGateway, err.Error())
		return
	}
	args, err := widgetArguments(action.Arguments, req)
	if err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return
	}
	vars := map[string]string{"serverId": mux.Vars(r)["pluginId"], "toolName": action.Tool}
	if approve {
		if !action.Confirm {
			widgetError(w, http.StatusBadRequest, "action does not require confirmation")
			return
		}
		s.forward(w, r, s.mcp.HandleCreateApproval, vars, map[string]any{"connector_id": connectorID, "server_id": vars["serverId"], "tool_name": action.Tool, "arguments": args})
		return
	}
	if guard := s.actionGuards[widgetActionGuardKey{pluginID: vars["serverId"], toolName: action.Tool}]; guard != nil {
		if err := guard(r, connectorID, args); err != nil {
			if session, sessionErr := s.mcp.SessionUser(r); sessionErr == nil && session != nil && s.mcp.OnAudit != nil {
				s.mcp.OnAudit(r.Context(), session.UserID, "widget.action.guard", "user", session.UserID, "denied", map[string]any{"connector_id": connectorID, "plugin_id": vars["serverId"], "widget_id": definition.ID, "action_id": actionID})
			}
			widgetError(w, http.StatusConflict, err.Error())
			return
		}
	}
	s.forward(w, r, s.mcp.HandleCallTool, vars, map[string]any{"connector_id": connectorID, "arguments": args, "approval_id": req.ApprovalID})
}

var widgetPercent = regexp.MustCompile(`([0-9]{1,3})%`)

func maxAudioVolume(text string) (int, error) {
	matches := widgetPercent.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return 0, errors.New("output volume is unavailable")
	}
	max := 0
	for _, match := range matches {
		value, err := strconv.Atoi(match[1])
		if err != nil || value > 150 {
			return 0, errors.New("output volume is invalid")
		}
		if value > max {
			max = value
		}
	}
	return max, nil
}

func widgetToolText(response *httptest.ResponseRecorder) (string, error) {
	if response.Code != http.StatusOK {
		return "", errors.New("audio safety tool failed")
	}
	var call struct {
		Result mcp.CallToolResult `json:"result"`
	}
	if json.Unmarshal(response.Body.Bytes(), &call) != nil || call.Result.IsError {
		return "", errors.New("audio safety tool failed")
	}
	for _, part := range call.Result.Content {
		if part["type"] == "text" {
			if value, ok := part["text"].(string); ok {
				return value, nil
			}
		}
	}
	return "", errors.New("audio safety result is unavailable")
}

func (s *widgetRuntime) guardAudioDestination(r *http.Request, connectorID string, actionArgs map[string]any) error {
	sink, ok := actionArgs["sink"].(string)
	if !ok || sink == "" {
		return errors.New("audio output is required")
	}
	readVolume := func() (int, error) {
		w := httptest.NewRecorder()
		s.forward(w, r, s.mcp.HandleCallTool, map[string]string{"serverId": "audio", "toolName": "get_volume"}, map[string]any{
			"connector_id": connectorID, "arguments": map[string]any{"sink": sink},
		})
		text, err := widgetToolText(w)
		if err != nil {
			return 0, err
		}
		return maxAudioVolume(text)
	}
	lowerVolume := func() error {
		arguments := map[string]any{"sink": sink, "volume": "15%"}
		approval := httptest.NewRecorder()
		s.forward(approval, r, s.mcp.HandleCreateApproval, nil, map[string]any{
			"connector_id": connectorID, "server_id": "audio", "tool_name": "set_volume", "arguments": arguments,
		})
		if approval.Code != http.StatusCreated {
			return errors.New("audio safety approval failed")
		}
		var approved struct {
			ID string `json:"approval_id"`
		}
		if json.Unmarshal(approval.Body.Bytes(), &approved) != nil || approved.ID == "" {
			return errors.New("audio safety approval failed")
		}
		set := httptest.NewRecorder()
		s.forward(set, r, s.mcp.HandleCallTool, map[string]string{"serverId": "audio", "toolName": "set_volume"}, map[string]any{
			"connector_id": connectorID, "arguments": arguments, "approval_id": approved.ID,
		})
		if _, err := widgetToolText(set); err != nil {
			return fmt.Errorf("audio safety reduction failed: %w", err)
		}
		return nil
	}
	return ensureSafeAudioVolume(readVolume, lowerVolume)
}

func ensureSafeAudioVolume(read func() (int, error), lower func() error) error {
	volume, err := read()
	if err != nil {
		return fmt.Errorf("audio safety check failed: %w", err)
	}
	if volume <= 15 {
		return nil
	}
	if err := lower(); err != nil {
		return err
	}
	volume, err = read()
	if err != nil || volume > 15 {
		return errors.New("audio safety verification failed")
	}
	return nil
}
