package media

import (
	"errors"
	"testing"
)

func TestValidateAvatarBytesMagicAndSize(t *testing.T) {
	// Valid minimal PNG header.
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d}
	ct, err := ValidateAvatarBytes(pngBytes)
	if err != nil || ct != "image/png" {
		t.Fatalf("expected image/png, got ct=%q err=%v", ct, err)
	}

	// SVG / HTML must be rejected to prevent stored XSS.
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := ValidateAvatarBytes(svg); !errors.Is(err, ErrUnsupportedImage) {
		t.Fatalf("expected ErrUnsupportedImage for SVG, got %v", err)
	}

	// Oversized payload rejected.
	big := make([]byte, MaxAvatarBytes+1)
	copy(big, pngBytes)
	if _, err := ValidateAvatarBytes(big); !errors.Is(err, ErrAvatarTooLarge) {
		t.Fatalf("expected ErrAvatarTooLarge, got %v", err)
	}
}
