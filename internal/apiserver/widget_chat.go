package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/gorilla/mux"
)

func (s *widgetRuntime) snapshotForChat(ctx context.Context, original *http.Request, block datastore.WidgetBlock, sourceID string) (any, time.Time, error) {
	body, err := json.Marshal(widgetRequest{Revision: block.Revision, Parameters: block.Parameters})
	if err != nil {
		return nil, time.Time{}, err
	}
	request := original.Clone(ctx)
	request.Method = http.MethodPost
	request.Body = io.NopCloser(bytes.NewReader(body))
	request = mux.SetURLVars(request, map[string]string{"connectorId": block.ConnectorID, "pluginId": block.PluginID, "widgetId": block.WidgetID, "sourceId": sourceID})
	recorder := httptest.NewRecorder()
	s.HandleSnapshot(recorder, request)
	if recorder.Code != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("source %q unavailable (%d)", sourceID, recorder.Code)
	}
	if recorder.Body.Len() > widgetMaxEnvelopeBytes {
		return nil, time.Time{},
			errors.New("widget envelope exceeds limit")
	}

	var envelope struct {
		Data      json.RawMessage `json:"data"`
		Timestamp time.Time       `json:"timestamp"`
	}

	if err := json.Unmarshal(
		recorder.Body.Bytes(), &envelope,
	); err != nil {
		return nil, time.Time{},
			errors.New("invalid widget snapshot")
	}

	if len(envelope.Data) == 0 {
		return nil, time.Time{},
			errors.New("widget snapshot is missing data")
	}

	if len(envelope.Data) > widgetMaxSavedSourceBytes {
		return nil, time.Time{}, fmt.Errorf(
			"widget source %q exceeds saved snapshot limit of %d bytes; use a live widget instead",
			sourceID,
			widgetMaxSavedSourceBytes,
		)
	}

	var data any
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return nil, time.Time{},
			errors.New("invalid widget snapshot data")
	}

	return data, envelope.Timestamp, nil
}
