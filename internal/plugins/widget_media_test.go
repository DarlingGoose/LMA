package plugins

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestYouTubeSearchWidgetManifestAndMediaConstraints(t *testing.T) {
	raw, err := os.ReadFile("../../configs/plugins/youtube-search-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Widgets) != 1 {
		t.Fatal("expected one widget")
	}
	bad := p
	bad.Widgets = append([]WidgetDefinition(nil), p.Widgets...)
	bad.Widgets[0].Root = p.Widgets[0].Root
	bad.Widgets[0].Root.Children = append([]WidgetNode(nil), p.Widgets[0].Root.Children...)
	video := &bad.Widgets[0].Root.Children[3]
	video.Provider = "https://evil.example/embed"
	if err := validatePluginWidgets(bad); err == nil {
		t.Fatal("accepted arbitrary iframe provider")
	}
	video.Provider = "youtube"
	video.AllowDownload = true
	if err := validatePluginWidgets(bad); err == nil {
		t.Fatal("accepted YouTube download")
	}
	video.AllowDownload = false
	video.Value = "https://youtube.com/watch?v=unsafe"
	if err := validatePluginWidgets(bad); err == nil {
		t.Fatal("accepted raw media URL")
	}
}

func TestYouTubeSearchProviderPagingAndProjection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet || r.URL.Query().Get("q") != "jazz & blues" || r.URL.Query().Get("videoEmbeddable") != "true" || r.Header.Get("X-Goog-Api-Key") != "test-key" {
			t.Errorf("unexpected provider request: %s %s %q", r.Method, r.URL.String(), r.Header.Get("X-Goog-Api-Key"))
		}
		if r.URL.Query().Get("pageToken") == "NEXT" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "nextPageToken": ""})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"id": map[string]any{"videoId": "dQw4w9WgXcQ"}, "snippet": map[string]any{"title": "Song", "channelTitle": "Artist"}}}, "nextPageToken": "NEXT"})
	}))
	defer server.Close()
	t.Setenv("YOUTUBE_API_KEY", "test-key")
	raw, err := os.ReadFile("../../configs/plugins/youtube-search-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(strings.Replace(string(raw), "https://youtube.googleapis.com/youtube/v3", server.URL, 1))
	if err != nil {
		t.Fatal(err)
	}
	first, err := callHTTPPlugin(context.Background(), p, p.Tools[0], map[string]any{"query": "jazz & blues"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Result.StructuredContent["next_cursor"] != "NEXT" {
		t.Fatalf("missing cursor: %#v", first.Result.StructuredContent)
	}
	items := first.Result.StructuredContent["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "dQw4w9WgXcQ" {
		t.Fatalf("unexpected results: %#v", items)
	}
	next, err := callHTTPPlugin(context.Background(), p, p.Tools[1], map[string]any{"query": "jazz & blues", "page_token": "NEXT"})
	if err != nil || len(next.Result.StructuredContent["items"].([]any)) != 0 {
		t.Fatalf("unexpected next page: %#v, %v", next.Result.StructuredContent, err)
	}
}

func TestPDFWidgetRequiresPDFOnlyResource(t *testing.T) {
	base := Plugin{ID: "documents", Kind: "command", Tools: []CommandToolSpec{{Name: "get_document", Command: "echo", ReadOnly: true}}}
	base.Widgets = []WidgetDefinition{{ID: "viewer", Name: "Document viewer", Revision: 1,
		Sources:   []WidgetSource{{ID: "document", Tool: "get_document"}},
		Resources: []WidgetResource{{ID: "pdf", Origin: "https://files.example.com", Source: "document", Path: "url", MIMETypes: []string{"application/pdf"}, MaxBytes: 4 << 20}},
		Root:      WidgetNode{Type: "pdf", MediaVersion: 1, ResourceID: "pdf", AllowDownload: true},
	}}
	if err := validatePluginWidgets(base); err != nil {
		t.Fatal(err)
	}
	base.Widgets[0].Resources[0].MIMETypes = []string{"application/pdf", "text/plain"}
	if err := validatePluginWidgets(base); err == nil || !strings.Contains(err.Error(), "pdf-only") {
		t.Fatalf("expected PDF-only rejection, got %v", err)
	}
}

func TestFileVideoRequiresApprovedVideoResource(t *testing.T) {
	base := Plugin{ID: "media", Kind: "command", Tools: []CommandToolSpec{{Name: "get_video", Command: "echo", ReadOnly: true}}}
	base.Widgets = []WidgetDefinition{{ID: "viewer", Name: "Video viewer", Revision: 1,
		Sources:   []WidgetSource{{ID: "video", Tool: "get_video"}},
		Resources: []WidgetResource{{ID: "clip", Kind: "https", Origin: "https://media.example.com", Source: "video", Path: "url", MIMETypes: []string{"video/mp4", "video/webm"}, MaxBytes: 256 << 20}},
		Root:      WidgetNode{Type: "video", MediaVersion: 1, Provider: "file", ResourceID: "clip"},
	}}
	if err := validatePluginWidgets(base); err != nil {
		t.Fatal(err)
	}
	base.Widgets[0].Resources[0].MIMETypes = []string{"video/mp4", "image/png"}
	if err := validatePluginWidgets(base); err == nil {
		t.Fatal("accepted image MIME for video")
	}
	base.Widgets[0].Resources[0].MIMETypes = []string{"video/mp4"}
	base.Widgets[0].Resources[0].MaxBytes = 513 << 20
	if err := validatePluginWidgets(base); err == nil {
		t.Fatal("accepted oversized video")
	}
}

func TestHLSVideoRequiresPlaylistOnlyResource(t *testing.T) {
	base := Plugin{ID: "streams", Kind: "command", Tools: []CommandToolSpec{{Name: "get_stream", Command: "echo", ReadOnly: true}}}
	base.Widgets = []WidgetDefinition{{ID: "player", Name: "Live stream", Revision: 1,
		Sources:   []WidgetSource{{ID: "stream", Tool: "get_stream"}},
		Resources: []WidgetResource{{ID: "playlist", Origin: "https://media.example.com", Source: "stream", Path: "url", MIMETypes: []string{"application/vnd.apple.mpegurl"}}},
		Root:      WidgetNode{Type: "video", MediaVersion: 1, Provider: "hls", ResourceID: "playlist"},
	}}
	if err := validatePluginWidgets(base); err != nil {
		t.Fatal(err)
	}
	base.Widgets[0].Sources[0].Arguments = map[string]any{"item": "one"}
	if err := validatePluginWidgets(base); err == nil {
		t.Fatal("accepted parameterized HLS source")
	}
	base.Widgets[0].Sources[0].Arguments = nil
	base.Widgets[0].Parameters = map[string]ParamSpec{"item": {Type: "string"}}
	if err := validatePluginWidgets(base); err == nil {
		t.Fatal("accepted parameterized HLS widget")
	}
	base.Widgets[0].Parameters = nil
	base.Widgets[0].Resources[0].MIMETypes = []string{"video/mp4"}
	if err := validatePluginWidgets(base); err == nil {
		t.Fatal("accepted video file as HLS playlist")
	}
	base.Widgets[0].Resources[0].MIMETypes = []string{"application/vnd.apple.mpegurl"}
	base.Widgets[0].Root.Provider = "file"
	if err := validatePluginWidgets(base); err == nil {
		t.Fatal("accepted HLS playlist as file video")
	}
}

func TestConnectorPDFResourceRequiresPrivateSource(t *testing.T) {
	raw, err := os.ReadFile("../../configs/plugins/connector-pdf-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	p.Widgets[0].Sources[0].Internal = false
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("accepted public file-path source")
	}
	p.Widgets[0].Sources[0].Internal = true
	p.Widgets[0].Resources[0].Origin = "https://files.example.com"
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("accepted origin on connector file resource")
	}
}

func TestHTTPProjectionKeepsBoundedPageCursor(t *testing.T) {
	result, err := projectHTTPResponse([]byte(`{"items":[{"id":{"videoId":"dQw4w9WgXcQ"},"snippet":{"title":"Song"}}],"nextPageToken":"NEXT"}`), HTTPResponseSpec{Path: "items", CursorPath: "nextPageToken", Fields: map[string]string{"id": "id.videoId", "title": "snippet.title"}, Limit: 8})
	if err != nil {
		t.Fatal(err)
	}
	if result["next_cursor"] != "NEXT" || result["items"].([]any)[0].(map[string]any)["id"] != "dQw4w9WgXcQ" {
		t.Fatalf("unexpected projection: %#v", result)
	}
	result, err = projectHTTPResponse([]byte(`{"items":[],"nextPageToken":"`+strings.Repeat("x", 257)+`"}`), HTTPResponseSpec{Path: "items", CursorPath: "nextPageToken"})
	if err != nil || result["next_cursor"] != nil {
		t.Fatalf("unbounded cursor: %#v, %v", result, err)
	}
}
