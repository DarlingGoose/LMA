package apiserver

import (
	"bytes"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func testPlaybackHLSResource() (
	plugins.WidgetResource,
	resolvedWidgetResource,
) {
	resource := plugins.WidgetResource{
		Origin: "https://media.example.com",
	}

	result := resolvedWidgetResource{
		URL: "https://media.example.com/media/video-123/index.m3u8",
		Authorization: &widgetMediaAuthorization{
			Type:  "bearer",
			Token: "original-private-token",
		},
		ExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
	}

	return resource, result
}

func TestPlaybackHLSReferenceRenewal(t *testing.T) {
	s := &widgetRuntime{
		hlsKey: bytes.Repeat([]byte("a"), 32),
	}

	binding := testPlaybackBinding()
	resource, result := testPlaybackHLSResource()

	ref := playbackHLSReference{
		RootPath: "/media/video-123/index.m3u8",
		Segment:  "segment_001.ts",
	}

	token, err := s.sealPlaybackHLSReference(
		binding, ref,
	)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate renewal of the upstream credential.
	result.Authorization.Token = "renewed-private-token"
	result.ExpiresAt = time.Now().Add(4 * time.Minute).Unix()

	opened, err := s.openPlaybackHLSReference(
		binding, token,
	)
	if err != nil {
		t.Fatal(err)
	}

	target, err := playbackHLSSegmentURL(
		result, resource, opened,
	)
	if err != nil {
		t.Fatal(err)
	}

	want := "https://media.example.com/media/video-123/segment_001.ts"

	if target != want {
		t.Fatalf("unexpected segment URL: %q", target)
	}

	other := binding
	other.SessionID = "different-session"

	if _, err := s.openPlaybackHLSReference(
		other, token,
	); err == nil {
		t.Fatal("cross-session reference accepted")
	}

	other = binding
	other.OwnerID = "different-owner"

	if _, err := s.openPlaybackHLSReference(
		other, token,
	); err == nil {
		t.Fatal("cross-owner reference accepted")
	}

	other = binding
	other.ItemID = "different-item"

	if _, err := s.openPlaybackHLSReference(
		other, token,
	); err == nil {
		t.Fatal("cross-item reference accepted")
	}

	result.URL = "https://media.example.com/media/other/index.m3u8"

	if _, err := playbackHLSSegmentURL(
		result, resource, opened,
	); err == nil {
		t.Fatal("reference accepted after media path changed")
	}
}

func TestPlaybackHLSSegmentPathIsolation(t *testing.T) {
	resource, result := testPlaybackHLSResource()

	for _, segment := range []string{
		"../segment.ts",
		"/admin/export.ts",
		"other/segment.ts",
		"https://evil.example/segment.ts",
		"segment.ts?token=secret",
		"segment.ts#fragment",
		"%2e%2e.ts",
		"segment..ts",
		"segment.m3u8",
		"key.key",
		"segment\\other.ts",
	} {
		t.Run(segment, func(t *testing.T) {
			ref := playbackHLSReference{
				RootPath: "/media/video-123/index.m3u8",
				Segment:  segment,
			}

			if _, err := playbackHLSSegmentURL(
				result, resource, ref,
			); err == nil {
				t.Fatal("unsafe segment accepted")
			}
		})
	}
}

func TestPlaybackHLSPlaylistRewrite(t *testing.T) {
	s := &widgetRuntime{
		hlsKey: bytes.Repeat([]byte("a"), 32),
	}

	binding := testPlaybackBinding()
	resource, result := testPlaybackHLSResource()

	playlist := []byte(
		"#EXTM3U\n" +
			"#EXT-X-VERSION:3\n" +
			"#EXT-X-TARGETDURATION:12\n" +
			"#EXT-X-MEDIA-SEQUENCE:0\n" +
			"#EXTINF:12.000000,\n" +
			"segment_000.ts\n" +
			"#EXTINF:11.500000,\n" +
			"segment_001.ts\n" +
			"#EXT-X-ENDLIST\n",
	)

	output, err := s.rewritePlaybackHLSPlaylist(
		playlist,
		result,
		resource,
		binding,
		"/playback/session/hls",
	)

	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(output, []byte(result.URL)) ||
		bytes.Contains(output, []byte(result.Authorization.Token)) ||
		bytes.Contains(output, []byte("segment_000.ts")) {
		t.Fatal("upstream media information leaked")
	}

	count := 0

	for _, line := range strings.Split(
		string(output), "\n",
	) {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		u, err := url.Parse(line)
		if err != nil {
			t.Fatal(err)
		}

		ref, err := s.openPlaybackHLSReference(
			binding,
			u.Query().Get("asset"),
		)
		if err != nil {
			t.Fatal(err)
		}

		if !validPlaybackHLSSegment(ref.Segment) {
			t.Fatal("invalid rewritten segment")
		}

		count++
	}

	if count != 2 {
		t.Fatalf("expected two segments, got %d", count)
	}
}

func TestPlaybackHLSPlaylistRejectsUnsafeReferences(t *testing.T) {
	s := &widgetRuntime{
		hlsKey: bytes.Repeat([]byte("a"), 32),
	}

	resource, result := testPlaybackHLSResource()

	for _, body := range []string{
		"#EXTINF:12,\n../segment.ts\n",
		"#EXTINF:12,\nhttps://evil.example/segment.ts\n",
		"#EXTINF:12,\nsegment.ts?secret=value\n",
		"#EXT-X-KEY:METHOD=AES-128,URI=\"key.key\"\n",
		"#EXT-X-MAP:URI=\"init.mp4\"\n",
		"#EXT-X-STREAM-INF:BANDWIDTH=100000\nchild.m3u8\n",
		"#EXT-X-BYTERANGE:100@0\n",
		"#EXT-X-DEFINE:NAME=\"host\",VALUE=\"evil\"\n",
		"#EXTINF:NaN,\nsegment.ts\n",
		"#EXTINF:12,\n",
		"segment.ts\n",
	} {
		t.Run(body, func(t *testing.T) {
			_, err := s.rewritePlaybackHLSPlaylist(
				[]byte("#EXTM3U\n"+body),
				result,
				resource,
				testPlaybackBinding(),
				"/playback/session/hls",
			)

			if err == nil {
				t.Fatal("unsafe playlist accepted")
			}
		})
	}
}
