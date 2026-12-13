package apiserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPluginCredentialHostedStorageAndBrowserIsolation(t *testing.T) {
	dsn := startTempMariaDB(t)
	secret := strings.Repeat("s", 48)
	podA, urlA, _ := startTestPod(t, dsn, "https://lma.darlinggoose.com", secret, strings.Repeat("p", 48))
	_, urlB, _ := startTestPod(t, dsn, "https://lma.darlinggoose.com", secret, strings.Repeat("p", 48))
	_, _, _, aliceCookies := registerUserAndDevice(t, podA, urlA, "static_alice", "AliceStrongPass!2026")
	_, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "static_bob", "BobStrongPass!2026")
	client := &http.Client{}
	do := func(method, target string, cookies []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, target, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", "https://lma.darlinggoose.com")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, out
	}
	value := "hosted-secret-1234"
	status, body := do(http.MethodPut, urlA+"/v1/integrations/credentials", aliceCookies, map[string]any{
		"key": "search-work", "kind": "api_key", "secret": value, "allowed_origin": "https://api.example.test", "account_label": "Work",
	})
	if status != http.StatusOK || bytes.Contains(body, []byte(value)) {
		t.Fatalf("save: %d %s", status, body)
	}
	status, body = do(http.MethodGet, urlB+"/v1/integrations/credentials", aliceCookies, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte("search-work")) || bytes.Contains(body, []byte(value)) {
		t.Fatalf("alice list: %d %s", status, body)
	}
	status, body = do(http.MethodGet, urlB+"/v1/integrations/credentials", bobCookies, nil)
	if status != http.StatusOK || bytes.Contains(body, []byte("search-work")) {
		t.Fatalf("bob list: %d %s", status, body)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var encrypted []byte
	if err := db.QueryRow(`SELECT payload_enc FROM lma_plugin_credentials WHERE credential_key='search-work'`).Scan(&encrypted); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encrypted, []byte(value)) {
		t.Fatal("hosted credential stored in plaintext")
	}
	status, body = do(http.MethodDelete, urlB+"/v1/integrations/credentials/search-work", aliceCookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, body)
	}
	status, body = do(http.MethodGet, urlA+"/v1/integrations/credentials", aliceCookies, nil)
	if status != http.StatusOK || bytes.Contains(body, []byte("search-work")) {
		t.Fatalf("revoked list: %d %s", status, body)
	}
}
