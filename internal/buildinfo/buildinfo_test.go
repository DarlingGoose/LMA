package buildinfo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.1.0", "v0.1.0", 0},
		{"0.1.0", "v0.1.0", 0},
		{"v0.1.0", "v0.2.0", -1},
		{"v1.2.0", "v1.1.9", 1},
		{"v1.0.0-rc1", "v1.0.0", -1},
		{"v1.0.0", "v1.0.0-rc1", 1},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckForUpdateAndHandler(t *testing.T) {
	origV, origC, origD, origMin := Version, Commit, BuildDate, MinCLIVersion
	defer func() {
		Version, Commit, BuildDate, MinCLIVersion = origV, origC, origD, origMin
	}()

	Version = "v1.4.0"
	Commit = "abc123def456"
	BuildDate = "2026-12-05T00:00:00Z"
	MinCLIVersion = "v1.2.0"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/info/version" {
			http.NotFound(w, r)
			return
		}
		Handler(w, r)
	}))
	defer srv.Close()

	// Newer version available (not required).
	res, err := CheckForUpdate(context.Background(), srv.Client(), srv.URL, "v1.3.0")
	if err != nil {
		t.Fatalf("CheckForUpdate: %v", err)
	}
	if !res.UpdateAvailable || res.UpdateRequired {
		t.Fatalf("expected UpdateAvailable=true UpdateRequired=false, got %+v", res)
	}
	if res.InstallCmd != "go install github.com/DarlingGoose/lma@v1.4.0" {
		t.Fatalf("unexpected install cmd: %q", res.InstallCmd)
	}

	// Below MinSupported -> UpdateRequired=true.
	resOld, err := CheckForUpdate(context.Background(), srv.Client(), srv.URL, "v1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if !resOld.UpdateRequired || !resOld.UpdateAvailable {
		t.Fatalf("expected UpdateRequired=true, got %+v", resOld)
	}

	// Already on latest -> no update.
	resSame, err := CheckForUpdate(context.Background(), srv.Client(), srv.URL, "v1.4.0")
	if err != nil {
		t.Fatal(err)
	}
	if resSame.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false on latest, got %+v", resSame)
	}

	// Dev build -> never nags.
	resDev, err := CheckForUpdate(context.Background(), srv.Client(), srv.URL, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if resDev.UpdateAvailable {
		t.Fatalf("expected dev build to skip update nag, got %+v", resDev)
	}

	// Verify JSON payload shape.
	resp, err := srv.Client().Get(srv.URL + "/v1/info/version")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var info InfoResponse
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if info.Server != "v1.4.0" || info.Commit != "abc123def456" || info.CLI.Latest != "v1.4.0" {
		t.Fatalf("unexpected info payload: %+v", info)
	}
}
