package apiserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPlaybackResponseController(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			wrapped := &statusRecorder{
				ResponseWriter: w,
			}

			controller := http.NewResponseController(wrapped)

			if err := controller.SetWriteDeadline(
				time.Now().Add(5 * time.Second),
			); err != nil {
				http.Error(w, "deadline unsupported", 500)
				return
			}

			defer controller.SetWriteDeadline(time.Time{})

			wrapped.WriteHeader(http.StatusOK)
			_, _ = wrapped.Write([]byte("stream"))
		}),
	)
	defer server.Close()

	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	if response.StatusCode != http.StatusOK ||
		string(body) != "stream" {
		t.Fatalf(
			"unexpected response: %d %q",
			response.StatusCode,
			body,
		)
	}
}
