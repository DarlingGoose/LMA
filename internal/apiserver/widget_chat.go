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
	if recorder.Body.Len() > 16<<10 {
		return nil, time.Time{}, errors.New("widget source exceeds snapshot limit")
	}
	var envelope struct {
		Data      any       `json:"data"`
		Timestamp time.Time `json:"timestamp"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		return nil, time.Time{}, errors.New("invalid widget snapshot")
	}
	return envelope.Data, envelope.Timestamp, nil
}
