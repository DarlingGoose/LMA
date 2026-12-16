package apiserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

const (
	widgetSelectorMaxRequestBytes  = 4 << 10
	widgetSelectorMaxResponseBytes = 64 << 10
	widgetSelectorMaxValueBytes    = 1024
	widgetSelectorMaxLabelBytes    = 256
	widgetSelectorMaxDescBytes     = 512
	widgetSelectorTimeout          = 15 * time.Second
)

type widgetSelectorRequest struct {
	Revision int    `json:"revision"`
	Query    string `json:"query"`
}

type widgetSelectorOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type widgetSelectorResponse struct {
	Options   []widgetSelectorOption `json:"options"`
	Truncated bool                   `json:"truncated"`
}

func (s *widgetRuntime) HandleParameterOptions(
	w http.ResponseWriter,
	r *http.Request,
) {
	var req widgetSelectorRequest

	dec := json.NewDecoder(http.MaxBytesReader(
		w, r.Body, widgetSelectorMaxRequestBytes,
	))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil {
		widgetError(w, http.StatusBadRequest,
			"invalid selector request")
		return
	}

	var extra any
	if dec.Decode(&extra) != io.EOF {
		widgetError(w, http.StatusBadRequest,
			"invalid selector request")
		return
	}

	req.Query = strings.TrimSpace(req.Query)

	if len(req.Query) > plugins.MaxWidgetSelectorQueryLength {
		widgetError(w, http.StatusBadRequest,
			"selector query exceeds limit")
		return
	}

	definition, connectorID, status, err := s.resolve(
		r, widgetRequest{Revision: req.Revision},
	)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}

	vars := mux.Vars(r)
	parameterID := vars["parameterId"]

	selector, ok := definition.ParameterSelectors[parameterID]
	spec, declared := definition.Parameters[parameterID]

	if !ok || !declared {
		widgetError(w, http.StatusNotFound,
			"parameter selector not found")
		return
	}
	if selector.MaxQueryLength > 0 &&
		utf8.RuneCountInString(req.Query) > selector.MaxQueryLength {
		widgetError(w, http.StatusBadRequest,
			"selector query exceeds configured limit")
		return
	}

	if spec.Type != "" && spec.Type != "string" {
		widgetError(w, http.StatusBadRequest,
			"unsupported selector parameter type")
		return
	}

	if utf8.RuneCountInString(req.Query) <
		selector.MinQueryLength {
		writeWidgetSelectorResponse(w, widgetSelectorResponse{
			Options: []widgetSelectorOption{},
		})
		return
	}

	tool, err := s.mcp.Store.GetTool(
		r.Context(),
		connectorID,
		vars["pluginId"],
		selector.Tool,
	)

	if err != nil || tool == nil ||
		!tool.ReadOnlyHint ||
		tool.DestructiveHint ||
		tool.RequireConfirmation {
		widgetError(w, http.StatusForbidden,
			"selector tool is not available as an unconfirmed read-only tool")
		return
	}

	args := make(map[string]any, len(selector.Arguments))

	if len(selector.Arguments) > 32 {
		widgetError(w, http.StatusBadRequest,
			"too many selector arguments")
		return
	}

	for name, value := range selector.Arguments {
		switch v := value.(type) {
		case string:
			if v == "$query" {
				args[name] = req.Query
			} else if strings.HasPrefix(v, "$") {
				widgetError(w, http.StatusBadRequest,
					"unsupported selector binding")
				return
			} else {
				args[name] = v
			}

		case bool, int, int64, float64:
			args[name] = v

		default:
			widgetError(w, http.StatusBadRequest,
				"unsupported selector argument")
			return
		}
	}

	ctx, cancel := context.WithTimeout(
		r.Context(), widgetSelectorTimeout,
	)
	defer cancel()

	r = r.WithContext(ctx)

	recorder := httptest.NewRecorder()

	s.forward(
		recorder,
		r,
		s.mcp.HandleCallTool,
		map[string]string{
			"serverId": vars["pluginId"],
			"toolName": selector.Tool,
		},
		map[string]any{
			"connector_id":         connectorID,
			"arguments":            args,
			"expected_schema_hash": tool.SchemaHash,
		},
	)

	response := recorder.Result()
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		for key, values := range response.Header {
			if strings.EqualFold(key, "Content-Length") {
				continue
			}

			for _, value := range values {
				w.Header().Add(key, value)
			}
		}

		w.WriteHeader(response.StatusCode)

		_, _ = io.Copy(w, io.LimitReader(
			response.Body, widgetArtifactThreshold,
		))
		return
	}

	var call struct {
		Result      mcp.CallToolResult `json:"result"`
		RawResponse string             `json:"raw_response"`
	}

	if err := json.NewDecoder(io.LimitReader(
		response.Body, mcp.HardMaxOutputBytes,
	)).Decode(&call); err != nil {
		widgetError(w, http.StatusBadGateway,
			"selector returned an invalid response")
		return
	}

	source := plugins.WidgetSource{
		Decoder:      "json",
		ResponseView: "raw",
	}

	data, err := decodeWidgetSourceResultLimit(
		widgetSourceResult(
			call.Result, call.RawResponse, source,
		),
		source,
		widgetMaxSourceBytes,
	)
	if err != nil {
		widgetError(w, http.StatusBadGateway,
			"selector returned invalid structured data")
		return
	}

	result, ok := projectWidgetSelectorOptions(
		data, selector, parameterID, spec,
		req.Query,
	)

	if !ok {
		widgetError(w, http.StatusBadGateway,
			"selector items binding did not resolve to an array")
		return
	}

	writeWidgetSelectorResponse(w, result)
}

func widgetSelectorPath(
	value any,
	path string,
	root string,
) (any, bool) {
	if path == root {
		return value, true
	}

	prefix := root + "."

	if !strings.HasPrefix(path, prefix) {
		return nil, false
	}

	fields := strings.Split(
		strings.TrimPrefix(path, prefix), ".",
	)

	if len(fields) > 8 {
		return nil, false
	}

	for _, field := range fields {
		if field == "" {
			return nil, false
		}

		record, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}

		value, ok = record[field]
		if !ok {
			return nil, false
		}
	}

	return value, true
}

func widgetSelectorText(value string, limit int) string {
	value = strings.TrimSpace(value)

	if len(value) <= limit {
		return value
	}

	value = value[:limit]

	for !utf8.ValidString(value) && len(value) > 0 {
		value = value[:len(value)-1]
	}

	return value
}

func projectWidgetSelectorOptions(
	data any,
	selector plugins.WidgetParameterSelector,
	parameterID string,
	spec plugins.ParamSpec,
	query string,
) (widgetSelectorResponse, bool) {
	result := widgetSelectorResponse{
		Options: []widgetSelectorOption{},
	}

	raw, ok := widgetSelectorPath(
		data, selector.Items, "$result",
	)
	if !ok {
		return result, false
	}

	items, ok := raw.([]any)
	if !ok {
		return result, false
	}

	seen := make(map[string]bool)

	parameterDefinition := plugins.WidgetDefinition{
		Parameters: map[string]plugins.ParamSpec{
			parameterID: spec,
		},
	}

	// List-only selectors use local filtering of the
	// bounded result. Search tools filter at the provider.
	searchTool := false

	for _, arg := range selector.Arguments {
		if text, ok := arg.(string); ok && text == "$query" {
			searchTool = true
			break
		}
	}

	query = strings.ToLower(strings.TrimSpace(query))

	for _, item := range items {
		rawValue, ok := widgetSelectorPath(
			item, selector.Value, "$item",
		)
		if !ok {
			continue
		}

		value, ok := rawValue.(string)
		if !ok || strings.TrimSpace(value) == "" ||
			len(value) > widgetSelectorMaxValueBytes {
			continue
		}

		normalized, err := plugins.ValidateWidgetParameters(
			parameterDefinition,
			map[string]any{parameterID: value},
		)
		if err != nil {
			continue
		}

		value, ok = normalized[parameterID].(string)
		if !ok || value == "" || seen[value] {
			continue
		}

		rawLabel, _ := widgetSelectorPath(
			item, selector.LabelField, "$item",
		)
		label, _ := rawLabel.(string)

		label = widgetSelectorText(
			label, widgetSelectorMaxLabelBytes,
		)
		if label == "" {
			label = widgetSelectorText(
				value, widgetSelectorMaxLabelBytes,
			)
		}

		description := ""

		if selector.DescriptionField != "" {
			rawDescription, _ := widgetSelectorPath(
				item,
				selector.DescriptionField,
				"$item",
			)

			description, _ = rawDescription.(string)
			description = widgetSelectorText(
				description, widgetSelectorMaxDescBytes,
			)
		}

		if !searchTool && query != "" &&
			!strings.Contains(strings.ToLower(
				label+" "+description+" "+value,
			), query) {
			continue
		}

		if len(result.Options) >=
			plugins.MaxWidgetSelectorOptions {
			result.Truncated = true
			break
		}

		seen[value] = true

		result.Options = append(
			result.Options,
			widgetSelectorOption{
				Value:       value,
				Label:       label,
				Description: description,
			},
		)
	}

	return result, true
}

func writeWidgetSelectorResponse(
	w http.ResponseWriter,
	result widgetSelectorResponse,
) {
	for {
		encoded, err := json.Marshal(result)
		if err != nil {
			widgetError(w, http.StatusBadGateway,
				"selector response could not be encoded")
			return
		}

		if len(encoded) <= widgetSelectorMaxResponseBytes {
			w.Header().Set(
				"Content-Type", "application/json",
			)
			w.Header().Set("Cache-Control", "no-store")

			_, _ = w.Write(encoded)
			return
		}

		if len(result.Options) == 0 {
			widgetError(w, http.StatusBadGateway,
				"selector response exceeds limit")
			return
		}

		result.Options = result.Options[:len(result.Options)-1]
		result.Truncated = true
	}
}
