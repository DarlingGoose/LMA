package apiserver

import (
	"context"
	"database/sql"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

func TestStoreModularPackageRoundTrip(t *testing.T) {
	db, err := sql.Open("mysql", startTempMariaDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := plugins.MigrateStore(ctx, db); err != nil {
		t.Fatal(err)
	}
	pkg, err := plugins.LoadSDKPackage(filepath.Join("..", "..", "examples", "plugin-sdk", "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	store := plugins.Store{DB: db}
	published, err := store.Publish(ctx, "sdk-catalog", "Catalog", "SDK catalog", nil, string(pkg.Root.Candidate.Manifest), "author", "author", plugins.TrustCommunity)
	if err != nil {
		t.Fatal(err)
	}
	bundles := []plugins.StoreDependencyBundle{}
	for _, dependency := range pkg.Dependencies {
		bundles = append(bundles, plugins.StoreDependencyBundle{YAMLManifest: string(dependency.Candidate.Manifest), ManifestSHA256: dependency.Candidate.ManifestSHA256, WidgetPackages: dependency.WidgetPackages})
	}
	if err := store.SaveDependencyBundles(ctx, published.ID, bundles); err != nil {
		t.Fatal(err)
	}
	fetched, err := store.GetBySlug(ctx, "sdk-catalog")
	if err != nil || len(fetched.DependencyBundles) != 1 {
		t.Fatalf("store dependency round trip: %+v %v", fetched, err)
	}
	listed, _, err := store.List(ctx, plugins.StoreListFilter{Capability: "components", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 0 {
		t.Fatalf("root incorrectly indexed as component: %+v", listed)
	}
	listed, _, err = store.List(ctx, plugins.StoreListFilter{Capability: "widgets", Limit: 10})
	if err != nil || len(listed) != 1 {
		t.Fatalf("capability search: %+v %v", listed, err)
	}
	parsed, err := plugins.ParseYAML(fetched.DependencyBundles[0].YAMLManifest)
	if err != nil {
		t.Fatal(err)
	}
	root := plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: pkg.Root.Candidate.Plugin, Manifest: []byte(fetched.YAMLManifest), ManifestSHA256: fetched.ManifestSHA256}, WidgetPackages: fetched.WidgetPackages}
	dep := plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: parsed, Manifest: []byte(fetched.DependencyBundles[0].YAMLManifest), ManifestSHA256: fetched.DependencyBundles[0].ManifestSHA256}, WidgetPackages: fetched.DependencyBundles[0].WidgetPackages}
	dir := t.TempDir()
	if _, err := plugins.InstallComponentBundle(dir, root, []plugins.ComponentBundle{dep}); err != nil {
		t.Fatal(err)
	}
	if _, err := plugins.ReadComponentLock(dir, "sdk-catalog"); err != nil {
		t.Fatal(err)
	}
}

func TestStoreWidgetDiscoveryPaginationAndLegacy(t *testing.T) {
	db, err := sql.Open("mysql", startTempMariaDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := plugins.MigrateStore(ctx, db); err != nil {
		t.Fatal(err)
	}
	store := plugins.Store{DB: db}
	raw, err := os.ReadFile("../../configs/plugins/system-widgets.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.Publish(ctx, "system-widgets", "System metrics", "CPU, memory, disk and GPU widgets", nil, string(raw), "publisher", "publisher", plugins.TrustCommunity)
	if err != nil {
		t.Fatal(err)
	}
	imageData, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9WlXqXcAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SavePreview(ctx, parent.ID, "System widgets", "image/png", imageData, map[string]map[string]any{"machine": {"metrics": map[string]any{"cpu_usage": 0.42}}}); err != nil {
		t.Fatal(err)
	}
	legacy := `version: 1
id: legacy-tool
name: Legacy tool
description: A legacy read-only command plugin
kind: command
enabled: true
tools:
  - name: hello
    description: Print hello
    command: echo
    args: [hello]
    read_only: true
`
	if _, err := store.Publish(ctx, "legacy-tool", "Legacy tool", "A legacy read-only command plugin", nil, legacy, "publisher", "publisher", plugins.TrustCommunity); err != nil {
		t.Fatal(err)
	}
	all, more, err := store.Browse(ctx, plugins.StoreBrowseFilter{StoreListFilter: plugins.StoreListFilter{Sort: "new", Limit: 2}, View: "all"})
	if err != nil || !more || len(all) != 2 {
		t.Fatalf("first page: %+v more=%v err=%v", all, more, err)
	}
	second, more, err := store.Browse(ctx, plugins.StoreBrowseFilter{StoreListFilter: plugins.StoreListFilter{Sort: "new", Limit: 2}, View: "all", Offset: 2})
	if err != nil || more || len(second) != 2 {
		t.Fatalf("second page: %+v more=%v err=%v", second, more, err)
	}
	seen := map[string]bool{}
	for _, entry := range append(all, second...) {
		if seen[entry.ID] {
			t.Fatalf("duplicate mixed entry %s", entry.ID)
		}
		seen[entry.ID] = true
	}
	widgets, more, err := store.Browse(ctx, plugins.StoreBrowseFilter{StoreListFilter: plugins.StoreListFilter{Query: "graphics", Limit: 10}, View: "widgets"})
	if err != nil || more || len(widgets) != 1 || widgets[0].ParentSlug != "system-widgets" || widgets[0].Widget.ID != "graphics" {
		t.Fatalf("widget search: %+v more=%v err=%v", widgets, more, err)
	}
	legacyDetail, err := store.GetBySlug(ctx, "legacy-tool")
	if err != nil || legacyDetail.Summary == "" || len(legacyDetail.Widgets) != 0 {
		t.Fatalf("legacy detail: %+v %v", legacyDetail, err)
	}
	service := plugins.StoreService{Store: store}
	unauthorized := httptest.NewRecorder()
	service.HandlePreview(unauthorized, httptest.NewRequest(http.MethodGet, "/v1/plugins/store/system-widgets/preview", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("preview leaked without actor: %d", unauthorized.Code)
	}
	service.SessionUser = func(*http.Request) (*session.UserSessionData, error) {
		return &session.UserSessionData{UserID: "viewer"}, nil
	}
	authorized := httptest.NewRecorder()
	request := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/v1/plugins/store/system-widgets/preview", nil), map[string]string{"slug": "system-widgets"})
	service.HandlePreview(authorized, request)
	if authorized.Code != http.StatusOK || authorized.Header().Get("Content-Type") != "image/png" || authorized.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("preview response: %d %v", authorized.Code, authorized.Header())
	}
	if err := store.Delete(ctx, "system-widgets", "publisher", false); err != nil {
		t.Fatal(err)
	}
	widgets, _, err = store.Browse(ctx, plugins.StoreBrowseFilter{StoreListFilter: plugins.StoreListFilter{Limit: 10}, View: "widgets"})
	if err != nil || len(widgets) != 0 {
		t.Fatalf("removed widget still listed: %+v %v", widgets, err)
	}
}
