package apiserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

func (s *widgetRuntime) invokeWidgetResourceResolver(
	r *http.Request,
	req widgetRequest,
	resource plugins.WidgetResource,
) (string, error) {
	resolver := resource.Resolver

	if resolver == nil || req.Item == nil {
		return "", errors.New("resource resolver unavailable")
	}

	vars := mux.Vars(r)
	connectorID := vars["connectorId"]
	pluginID := vars["pluginId"]

	if connectorID == "" || pluginID == "" {
		return "", errors.New("resource connector unavailable")
	}

	tool, err := s.mcp.Store.GetTool(
		r.Context(),
		connectorID,
		pluginID,
		resolver.Tool,
	)

	if err != nil || tool == nil {
		return "", errors.New("resource resolver unavailable")
	}

	if err := mcp.ValidateToolExecution(
		tool.InternalOnly,
		true,
		tool.ReadOnlyHint,
		tool.DestructiveHint,
		tool.RequireConfirmation,
	); err != nil {
		return "", errors.New("resource resolver forbidden")
	}

	args := make(map[string]any, len(resolver.Arguments))

	for name, binding := range resolver.Arguments {
		if text, ok := binding.(string); ok &&
			strings.HasPrefix(text, "$") &&
			!strings.HasPrefix(text, "$item.") {
			return "", errors.New("invalid resolver binding")
		}

		value, err := resolveWidgetValue(binding, req)
		if err != nil {
			return "", errors.New("resource argument unavailable")
		}

		switch value.(type) {
		case string, bool, int, int64, float64:
			args[name] = value
		default:
			return "", errors.New("invalid resolver argument")
		}
	}

	body, err := json.Marshal(map[string]any{
		"connector_id":         connectorID,
		"arguments":            args,
		"expected_schema_hash": tool.SchemaHash,
		"timeout_ms":           15000,
	})
	if err != nil {
		return "", errors.New("resource request unavailable")
	}

	ctx := mcp.WithSensitiveCall(r.Context())

	ctx = mcp.WithCallOrigin(
		ctx,
		"widget:"+pluginID+"/"+vars["widgetId"]+
			"/resource/"+resource.ID,
	)

	call := r.Clone(ctx)
	call.Header = r.Header.Clone()
	call.Header.Del("Idempotency-Key")

	call = mux.SetURLVars(call, map[string]string{
		"serverId": pluginID,
		"toolName": resolver.Tool,
	})

	// Use an in-memory response recorder only.
	// Never forward this response to the browser.
	recorder := newSensitiveResourceRecorder()

	call.Body = newResourceRequestBody(body)
	call.ContentLength = int64(len(body))

	s.mcp.HandleCallTool(recorder, call)

	if recorder.overflow ||
		recorder.Code != http.StatusOK ||
		recorder.Body.Len() > maxSensitiveResourceResponse {
		return "", errors.New("resource resolver failed")
	}

	var response struct {
		Result struct {
			StructuredContent map[string]any `json:"structuredContent"`
			IsError           bool           `json:"isError"`
		} `json:"result"`
		Truncated bool `json:"truncated"`
	}

	if err := json.Unmarshal(
		recorder.Body.Bytes(),
		&response,
	); err != nil {
		return "", errors.New("invalid resource resolver response")
	}

	if response.Truncated || response.Result.IsError {
		return "", errors.New("resource resolver failed")
	}

	rawURL, ok := response.Result.StructuredContent[resolver.URLField].(string)

	if !ok || rawURL == "" || len(rawURL) > 2048 {
		return "", errors.New("resource URL unavailable")
	}

	if _, err := plugins.ValidateWidgetResourceURL(
		rawURL,
		resource.Origin,
	); err != nil {
		return "", errors.New("resource URL is not approved")
	}

	return rawURL, nil
}

const maxSensitiveResourceResponse = 16 << 10

type sensitiveResourceRecorder struct {
	*httptest.ResponseRecorder
	overflow bool
}

func newSensitiveResourceRecorder() *sensitiveResourceRecorder {
	return &sensitiveResourceRecorder{
		ResponseRecorder: httptest.NewRecorder(),
	}
}

func (w *sensitiveResourceRecorder) Write(p []byte) (int, error) {
	if w.overflow {
		return 0, errors.New("sensitive response exceeds limit")
	}

	if len(p) > maxSensitiveResourceResponse-w.Body.Len() {
		w.overflow = true
		w.Body.Reset()

		return 0, errors.New("sensitive response exceeds limit")
	}

	return w.ResponseRecorder.Write(p)
}

func (w *sensitiveResourceRecorder) WriteString(value string) (int, error) {
	return w.Write([]byte(value))
}

func newResourceRequestBody(body []byte) io.ReadCloser {
	return io.NopCloser(bytes.NewReader(body))
}
