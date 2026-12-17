package apiserver

import (
	"bytes"
	"strings"
	"testing"
)

func TestWidgetSensitiveResourceRecorder(t *testing.T) {
	t.Run("valid response", func(t *testing.T) {
		w := newSensitiveResourceRecorder()

		payload := []byte(`{"result":{"url":"example"}}`)

		n, err := w.Write(payload)

		if err != nil || n != len(payload) {
			t.Fatalf("write failed: %d, %v", n, err)
		}

		if w.overflow {
			t.Fatal("valid response marked oversized")
		}

		if !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatal("response changed")
		}
	})

	t.Run("exact limit", func(t *testing.T) {
		w := newSensitiveResourceRecorder()

		_, err := w.Write(
			make([]byte, maxSensitiveResourceResponse),
		)

		if err != nil || w.overflow {
			t.Fatal("exact limit rejected")
		}
	})

	t.Run("oversized response", func(t *testing.T) {
		w := newSensitiveResourceRecorder()

		_, err := w.Write(
			make([]byte, maxSensitiveResourceResponse+1),
		)

		if err == nil || !w.overflow {
			t.Fatal("oversized response accepted")
		}

		if w.Body.Len() != 0 {
			t.Fatal("oversized response retained")
		}
	})

	t.Run("incremental overflow", func(t *testing.T) {
		w := newSensitiveResourceRecorder()

		_, _ = w.Write(
			make([]byte, maxSensitiveResourceResponse),
		)

		_, err := w.Write([]byte("extra"))

		if err == nil || !w.overflow {
			t.Fatal("incremental overflow accepted")
		}

		if w.Body.Len() != 0 {
			t.Fatal("partial sensitive response retained")
		}

		if _, err := w.Write([]byte("retry")); err == nil {
			t.Fatal("write accepted after overflow")
		}
	})

	t.Run("string overflow", func(t *testing.T) {
		w := newSensitiveResourceRecorder()

		_, err := w.WriteString(
			strings.Repeat("x", maxSensitiveResourceResponse+1),
		)

		if err == nil || !w.overflow {
			t.Fatal("oversized string accepted")
		}
	})
}
