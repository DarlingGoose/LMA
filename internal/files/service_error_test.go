package files

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestFileStreamErrorStatusPreservesQuotaAndMissingPath(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{"quota", &tunnel.TunnelError{Code: "quota_exceeded", Message: ErrQuotaExceeded.Error()}, http.StatusRequestEntityTooLarge},
		{"missing", &tunnel.TunnelError{Code: tunnel.ErrCodeNotFound, Message: "unknown directory label"}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeStreamErr(w, FileStreamResponse{}, tc.err)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.err.Error()) {
				t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
			}
		})
	}
	if code := errCodeFor(os.ErrNotExist); code != tunnel.ErrCodeNotFound {
		t.Fatalf("missing local path code = %s", code)
	}
}
