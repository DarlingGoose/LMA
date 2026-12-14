package pluginoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/gorilla/mux"
)

func TestStaticCredentialAPIIsWriteOnlyAndUserScoped(t *testing.T) {
	key, err := datastore.GenerateKeyFile(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := datastore.OpenLocalStore(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	user := "alice"
	svc := Service{
		Resolver: NewResolver(func(_ context.Context, _ string) (datastore.Backend, datastore.StorageMode, error) {
			return store, datastore.ModeLocal, nil
		}, nil),
		SessionUser: func(*http.Request) (*session.UserSessionData, error) {
			return &session.UserSessionData{UserID: user}, nil
		},
	}
	request := func(method, path, body string, handler http.HandlerFunc) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req = mux.SetURLVars(req, map[string]string{"key": "service"})
		res := httptest.NewRecorder()
		handler(res, req)
		return res
	}
	secret := "very-secret-key-1234"
	res := request(http.MethodPut, "/", `{"key":"service","kind":"api_key","secret":"`+secret+`","allowed_origin":"https://example.test","account_label":"Work"}`, svc.HandleUpsertStaticCredential)
	if res.Code != http.StatusOK || bytes.Contains(res.Body.Bytes(), []byte(secret)) {
		t.Fatalf("upsert response: %d %s", res.Code, res.Body.String())
	}
	res = request(http.MethodGet, "/", "", svc.HandleListStaticCredentials)
	if res.Code != http.StatusOK || bytes.Contains(res.Body.Bytes(), []byte(secret)) || !strings.Contains(res.Body.String(), "Work") {
		t.Fatalf("list response: %d %s", res.Code, res.Body.String())
	}
	res = request(http.MethodGet, "/", "", svc.HandleCredentialSchema)
	if res.Code != http.StatusOK || bytes.Contains(res.Body.Bytes(), []byte(secret)) {
		t.Fatalf("schema response: %d %s", res.Code, res.Body.String())
	}
	var schema CredentialRequirementSchema
	if err := json.Unmarshal(res.Body.Bytes(), &schema); err != nil || schema.Version != 1 {
		t.Fatalf("invalid schema: %v", err)
	}
	user = "bob"
	res = request(http.MethodGet, "/", "", svc.HandleListStaticCredentials)
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "Work") {
		t.Fatalf("cross-user list: %d %s", res.Code, res.Body.String())
	}
	user = "alice"
	res = request(http.MethodDelete, "/service", "", svc.HandleDeleteStaticCredential)
	if res.Code != http.StatusNoContent {
		t.Fatalf("delete response: %d %s", res.Code, res.Body.String())
	}
	res = request(http.MethodGet, "/", "", svc.HandleListStaticCredentials)
	if strings.Contains(res.Body.String(), "Work") {
		t.Fatalf("revoked credential listed: %s", res.Body.String())
	}
}

func TestStaticCredentialAPIFailsClosedWhenLocalStorageOffline(t *testing.T) {
	svc := Service{
		Resolver: NewResolver(func(_ context.Context, _ string) (datastore.Backend, datastore.StorageMode, error) {
			return nil, datastore.ModeLocal, datastore.ErrConnectorOffline
		}, nil),
		SessionUser: func(*http.Request) (*session.UserSessionData, error) {
			return &session.UserSessionData{UserID: "alice"}, nil
		},
	}
	res := httptest.NewRecorder()
	svc.HandleUpsertStaticCredential(res, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"key":"service","kind":"bearer","secret":"secret"}`)))
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline write status: %d", res.Code)
	}
}
