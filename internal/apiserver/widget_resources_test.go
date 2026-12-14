package apiserver

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/plugins"
)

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
