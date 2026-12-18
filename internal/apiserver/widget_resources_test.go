package apiserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestWidgetResourceSingleVideoSnapshotCompatibility(t *testing.T) {
	resource := plugins.WidgetResource{Path: "items", ItemKey: "video_id", Resolver: &plugins.WidgetResourceResolver{Tool: "resolve_media_resource"}}
	item := map[string]any{"video_id": "video-1", "name": "Example"}
	value, err := resolveWidgetResourcePath(item, resource)
	rows, ok := value.([]any)
	if err != nil || !ok || len(rows) != 1 || rows[0].(map[string]any)["video_id"] != "video-1" {
		t.Fatalf("single video snapshot: value=%#v err=%v", value, err)
	}
	if _, err := resolveWidgetResourcePath(map[string]any{"name": "Example"}, resource); err == nil {
		t.Fatal("accepted video without an authorization item key")
	}
	resource.Resolver = nil
	if _, err := resolveWidgetResourcePath(item, resource); err == nil {
		t.Fatal("accepted undeclared scalar resource path")
	}
}

func TestWidgetResourceNestedBookResolver(t *testing.T) {
	resource := plugins.WidgetResource{Path: "book", ItemKey: "book_id", Resolver: &plugins.WidgetResourceResolver{Tool: "resolve_media_resource"}}
	value, err := resolveWidgetResourcePath(map[string]any{
		"book": map[string]any{"book_id": "book-1", "book_name": "Example"},
	}, resource)
	rows, ok := value.([]any)
	if err != nil || !ok || len(rows) != 1 || rows[0].(map[string]any)["book_id"] != "book-1" {
		t.Fatalf("nested book snapshot: value=%#v err=%v", value, err)
	}
	if _, err := resolveWidgetResourcePath(map[string]any{
		"book": map[string]any{"book_name": "Example"},
	}, resource); err == nil {
		t.Fatal("accepted book without an authorization item key")
	}
}

func TestWidgetResourcePinnedDNSRedirectMIMEAndSize(t *testing.T) {
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0, 0, 0, 0, 0}
	mode := "ok"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "redirect":
			http.Redirect(w, r, "https://evil.example.com/file.png", http.StatusFound)
		case "html":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("<html>evil</html>"))
		case "large":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(append(png, make([]byte, 200)...))
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		}
	}))
	defer server.Close()
	resource := plugins.WidgetResource{Origin: "https://assets.example.com", MIMETypes: []string{"image/png"}, MaxBytes: 64}
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "8.8.8.8:443" {
			return nil, fmt.Errorf("unpinned dial %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	tlsTest := &tls.Config{InsecureSkipVerify: true} // Test server certificate names localhost; production passes nil.
	url := "https://assets.example.com/file.png"
	data, mime, err := fetchWidgetResource(context.Background(), resource, url, lookup, dial, tlsTest)
	if err != nil || mime != "image/png" || len(data) != len(png) {
		t.Fatalf("safe resource: %q %d %v", mime, len(data), err)
	}
	for _, next := range []string{"redirect", "html", "large"} {
		mode = next
		if _, _, err := fetchWidgetResource(context.Background(), resource, url, lookup, dial, tlsTest); err == nil {
			t.Errorf("accepted %s response", next)
		}
	}
	privateLookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
	}
	if _, _, err := fetchWidgetResource(context.Background(), resource, url, privateLookup, dial, tlsTest); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("DNS rebinding accepted: %v", err)
	}
	mixedLookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP("10.0.0.1")}}, nil
	}
	if _, _, err := fetchWidgetResource(context.Background(), resource, url, mixedLookup, dial, tlsTest); err == nil {
		t.Fatal("mixed DNS answer accepted")
	}
}

func TestWidgetPDFResourceRejectsOversizeAndHTML(t *testing.T) {
	content := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(content)
	}))
	defer server.Close()
	resource := plugins.WidgetResource{Origin: "https://files.example.com", MIMETypes: []string{"application/pdf"}, MaxBytes: len(content)}
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	tlsTest := &tls.Config{InsecureSkipVerify: true} // Test server certificate names localhost.
	if _, mime, err := fetchWidgetResource(context.Background(), resource, "https://files.example.com/manual.pdf", lookup, dial, tlsTest); err != nil || mime != "application/pdf" {
		t.Fatalf("PDF rejected: %s %v", mime, err)
	}
	resource.MaxBytes = len(content) - 1
	if _, _, err := fetchWidgetResource(context.Background(), resource, "https://files.example.com/manual.pdf", lookup, dial, tlsTest); err == nil {
		t.Fatal("oversized PDF accepted")
	}
	content = []byte("<html>not a PDF</html>")
	resource.MaxBytes = 100
	if _, _, err := fetchWidgetResource(context.Background(), resource, "https://files.example.com/manual.pdf", lookup, dial, tlsTest); err == nil {
		t.Fatal("HTML disguised as PDF accepted")
	}
}

func TestWidgetVideoRangeUsesPinnedApprovedOrigin(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=2-5" {
			t.Errorf("range not forwarded: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes 2-5/12")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("data"))
	}))
	defer server.Close()
	resource := plugins.WidgetResource{Origin: "https://media.example.com", MIMETypes: []string{"video/mp4"}, MaxBytes: 12}
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}
	dial := func(ctx context.Context, _, address string) (net.Conn, error) {
		if address != "8.8.8.8:443" {
			return nil, fmt.Errorf("unpinned dial %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	response, closeTransport, err := openWidgetResource(context.Background(), resource, "https://media.example.com/video.mp4", "bytes=2-5", lookup, dial, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTransport()
	defer response.Body.Close()
	if response.StatusCode != http.StatusPartialContent || response.Header.Get("Content-Range") != "bytes 2-5/12" {
		t.Fatalf("unexpected range response: %d %q", response.StatusCode, response.Header.Get("Content-Range"))
	}
}

func TestWidgetPrivateResourceFetch(t *testing.T) {
	const secret = "private-test-secret"

	png := []byte{
		137, 80, 78, 71, 13, 10, 26, 10,
		0, 0, 0, 0, 0, 0, 0, 0,
	}

	var requests atomic.Int64
	var redirected atomic.Int64
	var revoked atomic.Bool

	server := httptest.NewTLSServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)

			if r.URL.Path == "/redirected.png" {
				redirected.Add(1)
			}

			if r.URL.Query().Get("capability") != secret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			if revoked.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			if r.URL.Path == "/redirect.png" {
				http.Redirect(
					w, r,
					"/redirected.png?capability="+secret,
					http.StatusFound,
				)
				return
			}

			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		}),
	)
	defer server.Close()

	resource := plugins.WidgetResource{
		Origin:    "https://assets.example.com",
		MIMETypes: []string{"image/png"},
		MaxBytes:  512 << 10,
		Resolver: &plugins.WidgetResourceResolver{
			Tool:     "resolve_private_cover",
			URLField: "url",
		},
	}

	lookup := func(
		context.Context, string,
	) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("8.8.8.8")},
		}, nil
	}

	dial := func(
		ctx context.Context,
		network, address string,
	) (net.Conn, error) {
		if address != "8.8.8.8:443" {
			return nil, fmt.Errorf("unexpected destination")
		}

		return (&net.Dialer{}).DialContext(
			ctx,
			network,
			server.Listener.Addr().String(),
		)
	}

	tlsTest := &tls.Config{
		InsecureSkipVerify: true, // Test fixture only.
	}

	fetch := func(path string) ([]byte, string, error) {
		return fetchWidgetResource(
			context.Background(),
			resource,
			resource.Origin+path+"?capability="+secret,
			lookup,
			dial,
			tlsTest,
		)
	}

	t.Run("authorized image", func(t *testing.T) {
		data, mime, err := fetch("/one.png")

		if err != nil || mime != "image/png" ||
			!bytes.Equal(data, png) {
			t.Fatal("authorized image fetch failed")
		}
	})

	t.Run("same origin redirect forbidden", func(t *testing.T) {
		_, _, err := fetch("/redirect.png")

		if err == nil {
			t.Fatal("private redirect accepted")
		}

		if redirected.Load() != 0 {
			t.Fatal("redirect destination was contacted")
		}

		if strings.Contains(err.Error(), secret) {
			t.Fatal("capability leaked through error")
		}
	})

	t.Run("revoked capability rejected", func(t *testing.T) {
		revoked.Store(true)
		defer revoked.Store(false)

		_, _, err := fetch("/one.png")

		if err == nil {
			t.Fatal("revoked capability accepted")
		}

		if strings.Contains(err.Error(), secret) {
			t.Fatal("capability leaked through error")
		}
	})

	if requests.Load() != 3 {
		t.Fatalf("unexpected request count: %d", requests.Load())
	}
}
