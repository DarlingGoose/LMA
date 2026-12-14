package apiserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestWidgetInstanceActorAttribution(t *testing.T) {
	var actors []string
	runtime := widgetRuntime{mcp: mcp.Service{
		SessionUser: func(*http.Request) (*session.UserSessionData, error) {
			return &session.UserSessionData{UserID: "owner"}, nil
		},
		OnAudit: func(_ context.Context, _ string, _, _, _, _ string, detail map[string]any) {
			actors = append(actors, detail["actor"].(string))
		},
	}}
	human := httptest.NewRequest(http.MethodGet, "/", nil)
	runtime.auditInstance(human, "instance", "inspect", "allowed")
	agent := human.Clone(context.WithValue(human.Context(), widgetInstanceActorKey{}, "agent"))
	runtime.auditInstance(agent, "instance", "inspect", "allowed")
	if len(actors) != 2 || actors[0] != "human" || actors[1] != "agent" {
		t.Fatalf("widget audit actors = %+v", actors)
	}
}
