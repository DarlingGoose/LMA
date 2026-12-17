package apiserver

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/DarlingGoose/lma/internal/plugins"
)

const (
	maxPlaybackHLSReference = 4096
	maxPlaybackHLSRewritten = 2 << 20
)

var (
	errPlaybackHLSReference = errors.New(
		"invalid playback HLS reference",
	)

	playbackHLSSegmentName = regexp.MustCompile(
		`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}\.ts$`,
	)
)

type playbackHLSReference struct {
	RootPath string `json:"root"`
	Segment  string `json:"segment"`
}

func validPlaybackHLSSegment(name string) bool {
	return playbackHLSSegmentName.MatchString(name) &&
		!strings.Contains(name, "..")
}

func playbackHLSReferenceAAD(
	binding playbackAuthorizationBinding,
) ([]byte, error) {
	aad, err := binding.aad()
	if err != nil {
		return nil, errPlaybackHLSReference
	}

	return append(
		[]byte("lma-widget-playback-hls-reference-v1\x00"),
		aad...,
	), nil
}

func (s *widgetRuntime) sealPlaybackHLSReference(
	binding playbackAuthorizationBinding,
	ref playbackHLSReference,
) (string, error) {
	if !validPlaybackHLSSegment(ref.Segment) ||
		ref.RootPath == "" ||
		len(ref.RootPath) > 2048 {
		return "", errPlaybackHLSReference
	}

	aad, err := playbackHLSReferenceAAD(binding)
	if err != nil {
		return "", err
	}

	gcm, err := s.hlsCipher()
	if err != nil {
		return "", errPlaybackHLSReference
	}

	plain, err := json.Marshal(ref)
	if err != nil {
		return "", errPlaybackHLSReference
	}

	nonce := make([]byte, gcm.NonceSize())

	if _, err := rand.Read(nonce); err != nil {
		return "", errPlaybackHLSReference
	}

	raw := base64.RawURLEncoding.EncodeToString(
		gcm.Seal(nonce, nonce, plain, aad),
	)

	if len(raw) > maxPlaybackHLSReference {
		return "", errPlaybackHLSReference
	}

	return raw, nil
}

func (s *widgetRuntime) openPlaybackHLSReference(
	binding playbackAuthorizationBinding,
	raw string,
) (playbackHLSReference, error) {
	var ref playbackHLSReference

	if len(raw) == 0 ||
		len(raw) > maxPlaybackHLSReference {
		return ref, errPlaybackHLSReference
	}

	aad, err := playbackHLSReferenceAAD(binding)
	if err != nil {
		return ref, err
	}

	gcm, err := s.hlsCipher()
	if err != nil {
		return ref, errPlaybackHLSReference
	}

	encoded, err := base64.RawURLEncoding.DecodeString(raw)

	if err != nil ||
		len(encoded) < gcm.NonceSize()+gcm.Overhead() {
		return ref, errPlaybackHLSReference
	}

	n := gcm.NonceSize()

	plain, err := gcm.Open(
		nil,
		encoded[:n],
		encoded[n:],
		aad,
	)

	if err != nil ||
		json.Unmarshal(plain, &ref) != nil ||
		!validPlaybackHLSSegment(ref.Segment) ||
		ref.RootPath == "" ||
		len(ref.RootPath) > 2048 {
		return playbackHLSReference{},
			errPlaybackHLSReference
	}

	return ref, nil
}

func playbackHLSRoot(
	result resolvedWidgetResource,
	resource plugins.WidgetResource,
) (*url.URL, error) {
	u, err := plugins.ValidateWidgetResourceURL(
		result.URL,
		resource.Origin,
	)

	if err != nil {
		return nil, errPlaybackHLSReference
	}

	// Private HLS v1 requires header-based authorization.
	// Signed query URLs cannot safely authorize sibling
	// media assets without a separate provider contract.
	if result.Authorization == nil ||
		result.Authorization.Type != "bearer" ||
		result.Authorization.Token == "" {
		return nil, errPlaybackHLSReference
	}

	if u.RawQuery != "" ||
		u.ForceQuery ||
		u.RawPath != "" ||
		u.Fragment != "" ||
		path.Clean(u.Path) != u.Path ||
		path.Ext(u.Path) != ".m3u8" ||
		strings.ContainsAny(u.Path, "\\%\r\n\x00") {
		return nil, errPlaybackHLSReference
	}

	return u, nil
}

func playbackHLSSegmentURL(
	result resolvedWidgetResource,
	resource plugins.WidgetResource,
	ref playbackHLSReference,
) (string, error) {
	root, err := playbackHLSRoot(result, resource)

	if err != nil ||
		root.Path != ref.RootPath ||
		!validPlaybackHLSSegment(ref.Segment) {
		return "", errPlaybackHLSReference
	}

	target := *root
	target.Path = path.Join(
		path.Dir(root.Path),
		ref.Segment,
	)
	target.RawPath = ""

	if path.Dir(target.Path) != path.Dir(root.Path) {
		return "", errPlaybackHLSReference
	}

	if _, err := plugins.ValidateWidgetResourceURL(
		target.String(),
		resource.Origin,
	); err != nil {
		return "", errPlaybackHLSReference
	}

	return target.String(), nil
}
