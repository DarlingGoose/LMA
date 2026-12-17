package apiserver

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestPlaybackTransportInjection(t *testing.T) {
	ctx := context.Background()

	resource := plugins.WidgetResource{
		ID:        "video",
		Origin:    "https://media.example.com",
		MIMETypes: []string{"video/mp4"},
	}

	auth := &widgetMediaAuthorization{
		Type:  "bearer",
		Token: "private-test-token",
	}

	called := false
	closed := false

	runtime := &widgetRuntime{
		playbackTransport: func(
			gotCtx context.Context,
			gotResource plugins.WidgetResource,
			target string,
			rangeHeader string,
			gotAuth *widgetMediaAuthorization,
		) (*http.Response, func(), error) {
			called = true

			if gotCtx != ctx ||
				gotResource.ID != resource.ID ||
				gotResource.Origin != resource.Origin ||
				target != "https://media.example.com/video.mp4" ||
				rangeHeader != "bytes=0-3" ||
				gotAuth != auth {
				t.Fatal("incorrect upstream request")
			}

			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				ContentLength: 4,
				Body: io.NopCloser(
					strings.NewReader("data"),
				),
			}, func() {
				closed = true
			}, nil
		},
	}

	response, cleanup, err := runtime.openPlaybackUpstream(
		ctx,
		resource,
		"https://media.example.com/video.mp4",
		"bytes=0-3",
		auth,
	)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	cleanup()

	if !called || !closed || string(body) != "data" {
		t.Fatal("transport lifecycle failed")
	}
}

func TestPlaybackTransportDefaultRejectsOrigin(t *testing.T) {
	runtime := &widgetRuntime{}

	resource := plugins.WidgetResource{
		Origin: "https://media.example.com",
	}

	_, _, err := runtime.openPlaybackUpstream(
		context.Background(),
		resource,
		"https://evil.example.com/video.mp4",
		"",
		nil,
	)

	if err == nil {
		t.Fatal("unapproved origin accepted")
	}
}
