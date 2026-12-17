package apiserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

func (s *widgetRuntime) invokeWidgetResourceResolver(
	r *http.Request,
	req widgetRequest,
	resource plugins.WidgetResource,
) (string, error) {
	result, err := s.invokeWidgetResourceResolverResult(
		r,
		req,
		resource,
	)
	if err != nil {
		return "", err
	}

	// Existing URL-only consumers cannot safely handle
	// separately supplied authorization.
	if result.Authorization != nil {
		return "", errPlaybackAuthorization
	}

	return result.URL, nil
}

func (s *widgetRuntime) invokeWidgetResourceResolverResult(
	r *http.Request,
	req widgetRequest,
	resource plugins.WidgetResource,
) (resolvedWidgetResource, error) {
	resolver := resource.Resolver

	if resolver == nil || req.Item == nil {
		return resolvedWidgetResource{}, errors.New("resource resolver unavailable")
	}

	vars := mux.Vars(r)
	connectorID := vars["connectorId"]
	pluginID := vars["pluginId"]

	if connectorID == "" || pluginID == "" {
		return resolvedWidgetResource{}, errors.New("resource connector unavailable")
	}

	tool, err := s.mcp.Store.GetTool(
		r.Context(),
		connectorID,
		pluginID,
		resolver.Tool,
	)

	if err != nil || tool == nil {
		return resolvedWidgetResource{}, errors.New("resource resolver unavailable")
	}

	if err := mcp.ValidateToolExecution(
		tool.InternalOnly,
		true,
		tool.ReadOnlyHint,
		tool.DestructiveHint,
		tool.RequireConfirmation,
	); err != nil {
		return resolvedWidgetResource{}, errors.New("resource resolver forbidden")
	}

	args := make(map[string]any, len(resolver.Arguments))

	for name, binding := range resolver.Arguments {
		if text, ok := binding.(string); ok &&
			strings.HasPrefix(text, "$") &&
			!strings.HasPrefix(text, "$item.") {
			return resolvedWidgetResource{}, errors.New("invalid resolver binding")
		}

		value, err := resolveWidgetValue(binding, req)
		if err != nil {
			return resolvedWidgetResource{}, errors.New("resource argument unavailable")
		}

		switch value.(type) {
		case string, bool, int, int64, float64:
			args[name] = value
		default:
			return resolvedWidgetResource{}, errors.New("invalid resolver argument")
		}
	}

	body, err := json.Marshal(map[string]any{
		"connector_id":         connectorID,
		"arguments":            args,
		"expected_schema_hash": tool.SchemaHash,
		"timeout_ms":           15000,
	})
	if err != nil {
		return resolvedWidgetResource{}, errors.New("resource request unavailable")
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

	if recorder.overflow || recorder.Body.Len() > maxSensitiveResourceResponse {
		return resolvedWidgetResource{}, errors.New("resource resolver response too large")
	}
	if recorder.Code != http.StatusOK {
		return resolvedWidgetResource{}, fmt.Errorf("resource resolver HTTP %d", recorder.Code)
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
		return resolvedWidgetResource{}, errors.New("invalid resource resolver response")
	}

	if response.Truncated || response.Result.IsError {
		return resolvedWidgetResource{}, errors.New("resource resolver returned an error or truncated result")
	}

	rawURL, ok := response.Result.StructuredContent[resolver.URLField].(string)

	if !ok || rawURL == "" || len(rawURL) > 2048 {
		return resolvedWidgetResource{}, errors.New("resource URL unavailable")
	}

	if _, err := plugins.ValidateWidgetResourceURL(
		rawURL,
		resource.Origin,
	); err != nil {
		return resolvedWidgetResource{}, errors.New("resource URL is not approved")
	}

	result := resolvedWidgetResource{
		URL: rawURL,
	}

	if resolver.ExpiresAtField != "" {
		value, ok := response.Result.StructuredContent[resolver.ExpiresAtField].(float64)

		if !ok ||
			value <= 0 ||
			value > 253402300799 ||
			float64(int64(value)) != value {
			return resolvedWidgetResource{},
				errPlaybackAuthorization
		}

		result.ExpiresAt = int64(value)
	}

	if resolver.AuthorizationField != "" {
		value, ok := response.Result.StructuredContent[resolver.AuthorizationField].(map[string]any)

		if !ok || len(value) != 2 {
			return resolvedWidgetResource{},
				errPlaybackAuthorization
		}

		kind, kindOK := value["type"].(string)
		token, tokenOK := value["token"].(string)

		if !kindOK || !tokenOK {
			return resolvedWidgetResource{},
				errPlaybackAuthorization
		}

		result.Authorization = &widgetMediaAuthorization{
			Type:  kind,
			Token: token,
		}
	}

	if err := validateResolvedWidgetResource(
		result,
		resource,
		time.Now(),
	); err != nil {
		return resolvedWidgetResource{}, err
	}

	return result, nil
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
