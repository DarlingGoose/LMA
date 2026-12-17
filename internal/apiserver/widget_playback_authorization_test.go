package apiserver

import (
	"bytes"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func testPlaybackBinding() playbackAuthorizationBinding {
	return playbackAuthorizationBinding{
		SessionID:   "session-1",
		OwnerID:     "user-1",
		ConnectorID: "connector-1",
		PluginID:    "plugin-1",
		WidgetID:    "widget-1",
		ResourceID:  "video",
		ItemID:      "video-1",
		Revision:    1,
	}
}

func TestPlaybackAuthorizationEncryption(t *testing.T) {
	s := &widgetRuntime{
		hlsKey: bytes.Repeat([]byte("a"), 32),
	}

	binding := testPlaybackBinding()

	input := resolvedWidgetResource{
		URL: "https://media.example.com/video",
		Authorization: &widgetMediaAuthorization{
			Type:  "bearer",
			Token: "private-test-token",
		},
		ExpiresAt: time.Now().Add(time.Minute).Unix(),
	}

	encrypted, err := s.sealPlaybackAuthorization(
		binding,
		input,
	)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(encrypted, []byte(input.URL)) ||
		bytes.Contains(
			encrypted,
			[]byte(input.Authorization.Token),
		) {
		t.Fatal("plaintext credential leaked")
	}

	output, err := s.openPlaybackAuthorization(
		binding,
		encrypted,
	)
	if err != nil {
		t.Fatal(err)
	}

	if output.URL != input.URL ||
		output.Authorization == nil ||
		output.Authorization.Token != input.Authorization.Token ||
		output.ExpiresAt != input.ExpiresAt {
		t.Fatal("authorization round trip failed")
	}

	second, err := s.sealPlaybackAuthorization(
		binding,
		input,
	)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Equal(encrypted, second) {
		t.Fatal("encryption nonce was reused")
	}

	cases := map[string]func(*playbackAuthorizationBinding){
		"owner": func(b *playbackAuthorizationBinding) {
			b.OwnerID = "user-2"
		},
		"session": func(b *playbackAuthorizationBinding) {
			b.SessionID = "session-2"
		},
		"connector": func(b *playbackAuthorizationBinding) {
			b.ConnectorID = "connector-2"
		},
		"plugin": func(b *playbackAuthorizationBinding) {
			b.PluginID = "plugin-2"
		},
		"widget": func(b *playbackAuthorizationBinding) {
			b.WidgetID = "widget-2"
		},
		"resource": func(b *playbackAuthorizationBinding) {
			b.ResourceID = "other-resource"
		},
		"item": func(b *playbackAuthorizationBinding) {
			b.ItemID = "video-2"
		},
		"revision": func(b *playbackAuthorizationBinding) {
			b.Revision++
		},
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			other := binding
			mutate(&other)

			if _, err := s.openPlaybackAuthorization(
				other,
				encrypted,
			); err == nil {
				t.Fatal("accepted mismatched binding")
			}
		})
	}

	tampered := bytes.Clone(encrypted)
	tampered[len(tampered)-1] ^= 1

	if _, err := s.openPlaybackAuthorization(
		binding,
		tampered,
	); err == nil {
		t.Fatal("accepted tampered credentials")
	}

	otherRuntime := &widgetRuntime{
		hlsKey: bytes.Repeat([]byte("b"), 32),
	}

	if _, err := otherRuntime.openPlaybackAuthorization(
		binding,
		encrypted,
	); err == nil {
		t.Fatal("accepted incorrect encryption key")
	}
}

func TestValidatePlaybackAuthorization(t *testing.T) {
	now := time.Now()

	resource := plugins.WidgetResource{
		Origin: "https://media.example.com",
	}

	cases := []struct {
		name    string
		url     string
		kind    string
		token   string
		expires int64
		valid   bool
	}{
		{
			"valid bearer",
			"https://media.example.com/video",
			"bearer", "abc.def-123",
			now.Add(time.Minute).Unix(), true,
		},
		{
			"expired",
			"https://media.example.com/video",
			"bearer", "abc",
			now.Add(-time.Minute).Unix(), false,
		},
		{
			"missing expiration",
			"https://media.example.com/video",
			"bearer", "abc", 0, false,
		},
		{
			"wrong origin",
			"https://other.example.com/video",
			"bearer", "abc",
			now.Add(time.Minute).Unix(), false,
		},
		{
			"header injection",
			"https://media.example.com/video",
			"bearer", "abc\r\nX-Test: injected",
			now.Add(time.Minute).Unix(), false,
		},
		{
			"unsupported authorization",
			"https://media.example.com/video",
			"basic", "abc",
			now.Add(time.Minute).Unix(), false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := resolvedWidgetResource{
				URL: tc.url,
				Authorization: &widgetMediaAuthorization{
					Type:  tc.kind,
					Token: tc.token,
				},
				ExpiresAt: tc.expires,
			}

			err := validateResolvedWidgetResource(
				result,
				resource,
				now,
			)

			if (err == nil) != tc.valid {
				t.Fatalf("unexpected validation result: %v", err)
			}
		})
	}
}
