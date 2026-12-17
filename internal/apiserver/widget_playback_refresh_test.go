package apiserver

import (
	"bytes"
	"database/sql"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestPlaybackCachedAuthorization(t *testing.T) {
	s := &widgetRuntime{
		hlsKey: bytes.Repeat([]byte("a"), 32),
	}

	now := time.Now().UTC()

	resource := plugins.WidgetResource{
		Origin: "https://media.example.com",
	}

	cases := []struct {
		name  string
		ttl   time.Duration
		valid bool
	}{
		{"fresh", 2 * time.Minute, true},
		{"renewal margin", 10 * time.Second, false},
		{"expired", -time.Second, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binding := testPlaybackBinding()
			expires := now.Add(tc.ttl)

			result := resolvedWidgetResource{
				URL: "https://media.example.com/video",
				Authorization: &widgetMediaAuthorization{
					Type:  "bearer",
					Token: "private-test-token",
				},
				ExpiresAt: expires.Unix(),
			}

			encrypted, err := s.sealPlaybackAuthorization(
				binding,
				result,
			)
			if err != nil {
				t.Fatal(err)
			}

			session := widgetPlaybackSession{
				Binding:                 binding,
				AuthorizationCiphertext: encrypted,
				AuthorizationExpiresAt: sql.NullTime{
					Time:  expires,
					Valid: true,
				},
			}

			_, ok := s.cachedPlaybackAuthorization(
				session,
				resource,
				now,
			)

			if ok != tc.valid {
				t.Fatal("unexpected cache validity")
			}

			session.Binding.OwnerID = "other-user"

			if _, ok := s.cachedPlaybackAuthorization(
				session,
				resource,
				now,
			); ok {
				t.Fatal("accepted cross-owner authorization")
			}
		})
	}
}
