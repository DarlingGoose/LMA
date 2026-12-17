package apiserver

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

const maxPlaybackAuthorizationBytes = 16 << 10

var errPlaybackAuthorization = errors.New(
	"playback authorization unavailable",
)

type widgetMediaAuthorization struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

// Internal only. Never return this structure from a public
// handler or include it in widget state or audit metadata.
type resolvedWidgetResource struct {
	URL           string                    `json:"url"`
	Authorization *widgetMediaAuthorization `json:"authorization,omitempty"`
	ExpiresAt     int64                     `json:"expires_at,omitempty"`
}

type playbackAuthorizationBinding struct {
	SessionID   string
	OwnerID     string
	ConnectorID string
	PluginID    string
	WidgetID    string
	ResourceID  string
	ItemID      string
	Revision    int
}

func (b playbackAuthorizationBinding) aad() ([]byte, error) {
	if b.SessionID == "" ||
		b.OwnerID == "" ||
		b.ConnectorID == "" ||
		b.PluginID == "" ||
		b.WidgetID == "" ||
		b.ResourceID == "" ||
		b.Revision < 1 {
		return nil, errPlaybackAuthorization
	}

	return json.Marshal(b)
}

func validateResolvedWidgetResource(
	result resolvedWidgetResource,
	resource plugins.WidgetResource,
	now time.Time,
) error {
	if _, err := plugins.ValidateWidgetResourceURL(
		result.URL,
		resource.Origin,
	); err != nil {
		return errPlaybackAuthorization
	}

	if result.ExpiresAt != 0 &&
		result.ExpiresAt <= now.Unix() {
		return errPlaybackAuthorization
	}

	if result.Authorization == nil {
		return nil
	}

	auth := result.Authorization

	if auth.Type != "bearer" ||
		len(auth.Token) == 0 ||
		len(auth.Token) > 4096 ||
		result.ExpiresAt == 0 {
		return errPlaybackAuthorization
	}

	for _, c := range auth.Token {
		if !strings.ContainsRune(
			"ABCDEFGHIJKLMNOPQRSTUVWXYZ"+
				"abcdefghijklmnopqrstuvwxyz"+
				"0123456789-._~+/=",
			c,
		) {
			return errPlaybackAuthorization
		}
	}

	return nil
}

func (s *widgetRuntime) playbackAuthorizationCipher() (
	cipher.AEAD, error,
) {
	if len(s.hlsKey) < 32 {
		return nil, errPlaybackAuthorization
	}

	key := sha256.Sum256(append(
		[]byte("lma-widget-playback-authorization-v1\x00"),
		s.hlsKey...,
	))

	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, errPlaybackAuthorization
	}

	return cipher.NewGCM(block)
}

func (s *widgetRuntime) sealPlaybackAuthorization(
	binding playbackAuthorizationBinding,
	result resolvedWidgetResource,
) ([]byte, error) {
	aad, err := binding.aad()
	if err != nil {
		return nil, errPlaybackAuthorization
	}

	plain, err := json.Marshal(result)
	if err != nil ||
		len(plain) > maxPlaybackAuthorizationBytes {
		return nil, errPlaybackAuthorization
	}

	gcm, err := s.playbackAuthorizationCipher()
	if err != nil {
		return nil, errPlaybackAuthorization
	}

	nonce := make([]byte, gcm.NonceSize())

	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errPlaybackAuthorization
	}

	return gcm.Seal(nonce, nonce, plain, aad), nil
}

func (s *widgetRuntime) openPlaybackAuthorization(
	binding playbackAuthorizationBinding,
	encrypted []byte,
) (resolvedWidgetResource, error) {
	var result resolvedWidgetResource

	aad, err := binding.aad()
	if err != nil {
		return result, errPlaybackAuthorization
	}

	gcm, err := s.playbackAuthorizationCipher()
	if err != nil {
		return result, errPlaybackAuthorization
	}

	n := gcm.NonceSize()

	if len(encrypted) < n+gcm.Overhead() ||
		len(encrypted) >
			maxPlaybackAuthorizationBytes+n+gcm.Overhead() {
		return result, errPlaybackAuthorization
	}

	plain, err := gcm.Open(
		nil,
		encrypted[:n],
		encrypted[n:],
		aad,
	)
	if err != nil {
		return result, errPlaybackAuthorization
	}

	if json.Unmarshal(plain, &result) != nil {
		return resolvedWidgetResource{},
			errPlaybackAuthorization
	}

	return result, nil
}
