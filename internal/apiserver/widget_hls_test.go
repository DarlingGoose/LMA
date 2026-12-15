package apiserver

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestHLSPlaylistRewritesOnlyApprovedReferences(t *testing.T) {
	svc := &widgetRuntime{hlsKey: []byte(strings.Repeat("k", 32))}
	resource := plugins.WidgetResource{ID: "stream", Origin: "https://media.example.com", MIMETypes: []string{"application/vnd.apple.mpegurl"}}
	source := "https://media.example.com/live/master.m3u8"
	query := url.Values{"revision": {"1"}, "item_id": {"show-1"}, "source": {source}}
	playlist := []byte("#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"keys/a.key\"\n#EXT-X-MAP:URI=\"init.mp4\"\nvariant/playlist.m3u8\n")
	result, err := svc.rewriteHLSPlaylist(playlist, source, resource, "user-1", "/v1/widgets/c/p/w/resources/stream/hls", query)
	if err != nil {
		t.Fatal(err)
	}
	text := string(result)
	if strings.Contains(text, "keys/a.key") || strings.Contains(text, "variant/playlist.m3u8") || !strings.Contains(text, "token=") {
		t.Fatalf("playlist not fully proxied: %s", text)
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "token=") {
			continue
		}
		ref := line
		if strings.HasPrefix(line, "#") {
			start := strings.Index(line, `URI="`) + 5
			ref = line[start : strings.Index(line[start:], `"`)+start]
		}
		u, err := url.Parse(ref)
		if err != nil {
			t.Fatal(err)
		}
		info, err := svc.openHLSURL(u.Query().Get("token"))
		if err != nil || info.Owner != "user-1" || info.Source != source || info.Resource != "stream" || info.Path != u.Path {
			t.Fatalf("bad signed reference: %+v %v", info, err)
		}
		if _, err := plugins.ValidateWidgetResourceURL(info.Target, resource.Origin); err != nil {
			t.Fatal(err)
		}
		if _, kind, ok := hlsAssetType(info.Target); kind == 0 || !ok {
			t.Fatalf("unsupported target: %s", info.Target)
		}
	}
	for _, bad := range []string{
		"#EXTM3U\nhttps://evil.example.com/segment.ts\n",
		"#EXTM3U\nhttp://media.example.com/segment.ts\n",
		"#EXTM3U\n#EXT-X-KEY:URI=\"skd://license\"\n",
		"#EXTM3U\n{$variable}/segment.ts\n",
		"<html>not a playlist</html>",
	} {
		if _, err := svc.rewriteHLSPlaylist([]byte(bad), source, resource, "user-1", "/hls", query); err == nil {
			t.Fatalf("accepted unsafe playlist %q", bad)
		}
	}
}

func TestHLSTokensRejectTamperingAndExpiry(t *testing.T) {
	svc := &widgetRuntime{hlsKey: []byte(strings.Repeat("k", 32))}
	token, err := svc.sealHLSURL(hlsToken{Target: "https://media.example.com/s.ts", Expires: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openHLSURL(token); err != nil {
		t.Fatal(err)
	}
	other := &widgetRuntime{hlsKey: []byte(strings.Repeat("z", 32))}
	if _, err := other.openHLSURL(token); err == nil {
		t.Fatal("different key accepted token")
	}
	replacement := "A"
	if token[0] == 'A' {
		replacement = "B"
	}
	bad := replacement + token[1:]
	if _, err := svc.openHLSURL(bad); err == nil {
		t.Fatal("tampered token accepted")
	}
	expired, err := svc.sealHLSURL(hlsToken{Expires: time.Now().Add(-time.Second).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openHLSURL(expired); err == nil {
		t.Fatal("expired token accepted")
	}
}
