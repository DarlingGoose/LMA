package apiserver

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

func TestPlaybackSessionIDValidation(t *testing.T) {
	id, err := newPlaybackSessionID()
	if err != nil {
		t.Fatal(err)
	}

	if !validPlaybackSessionID(id) {
		t.Fatal("generated ID rejected")
	}

	for _, value := range []string{
		"",
		"../session",
		"session-1",
		strings.Repeat("z", 32),
		strings.Repeat("a", 31),
		strings.Repeat("a", 33),
	} {
		if validPlaybackSessionID(value) {
			t.Fatalf("accepted invalid ID %q", value)
		}
	}
}

func TestPlaybackRouteIsolation(t *testing.T) {
	binding := testPlaybackBinding()

	vars := map[string]string{
		"connectorId": binding.ConnectorID,
		"pluginId":    binding.PluginID,
		"widgetId":    binding.WidgetID,
		"resourceId":  binding.ResourceID,
		"sessionId":   binding.SessionID,
	}

	request := httptest.NewRequest("GET", "/", nil)
	request = mux.SetURLVars(request, vars)

	if !playbackRouteMatches(request, binding) {
		t.Fatal("valid route rejected")
	}

	for field := range vars {
		t.Run(field, func(t *testing.T) {
			other := make(map[string]string)

			for k, v := range vars {
				other[k] = v
			}

			other[field] = "different"

			request := mux.SetURLVars(
				httptest.NewRequest("GET", "/", nil),
				other,
			)

			if playbackRouteMatches(request, binding) {
				t.Fatal("accepted mismatched route")
			}
		})
	}
}
