package apiserver

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlaybackSessionMultiReplica(t *testing.T) {
	dsn := startTempMariaDB(t)

	dbA, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer dbA.Close()

	dbB, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer dbB.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		60*time.Second,
	)
	defer cancel()

	if err := migrateWidgetPlaybackSessions(ctx, dbA); err != nil {
		t.Fatal(err)
	}

	if err := migrateWidgetPlaybackRequests(ctx, dbA); err != nil {
		t.Fatal(err)
	}

	key := bytes.Repeat([]byte("a"), 32)

	a := &widgetRuntime{
		db:     dbA,
		hlsKey: key,
	}

	b := &widgetRuntime{
		db:     dbB,
		hlsKey: key,
	}

	replicas := []*widgetRuntime{a, b}

	newSession := func(owner string) widgetPlaybackSession {
		binding := testPlaybackBinding()
		binding.SessionID = ""
		binding.OwnerID = owner

		return widgetPlaybackSession{
			Binding:        binding,
			ParametersJSON: []byte("{}"),
			StateJSON:      []byte("{}"),
		}
	}

	mustExec := func(query string, args ...any) {
		t.Helper()

		if _, err := dbA.ExecContext(
			ctx, query, args...,
		); err != nil {
			t.Fatal(err)
		}
	}

	type creationResult struct {
		session widgetPlaybackSession
		err     error
	}

	var sessions []widgetPlaybackSession

	t.Run("concurrent session allocation", func(t *testing.T) {
		results := make(chan creationResult, 20)
		var wg sync.WaitGroup

		for i := 0; i < 20; i++ {
			runtime := replicas[i%len(replicas)]

			wg.Add(1)

			go func(runtime *widgetRuntime) {
				defer wg.Done()

				session := newSession("owner-a")

				err := runtime.createPlaybackSession(
					ctx, &session,
				)

				results <- creationResult{
					session: session,
					err:     err,
				}
			}(runtime)
		}

		wg.Wait()
		close(results)

		rejected := 0
		slots := map[int]bool{}

		for result := range results {
			if result.err == nil {
				if slots[result.session.OwnerSlot] {
					t.Fatal("duplicate owner slot")
				}

				slots[result.session.OwnerSlot] = true
				sessions = append(
					sessions, result.session,
				)
				continue
			}

			if !errors.Is(
				result.err,
				errPlaybackSessionLimit,
			) {
				t.Fatalf(
					"unexpected creation error: %v",
					result.err,
				)
			}

			rejected++
		}

		if len(sessions) != widgetPlaybackMaxSessions {
			t.Fatalf(
				"expected %d sessions, got %d",
				widgetPlaybackMaxSessions,
				len(sessions),
			)
		}

		if rejected != 20-widgetPlaybackMaxSessions {
			t.Fatalf(
				"unexpected rejected count: %d",
				rejected,
			)
		}
	})

	if len(sessions) == 0 {
		t.Fatal("no playback sessions available")
	}

	session := sessions[0]
	id := session.Binding.SessionID
	owner := session.Binding.OwnerID

	t.Run("independent owner limits", func(t *testing.T) {
		other := newSession("owner-b")

		if err := b.createPlaybackSession(
			ctx, &other,
		); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("cross owner isolation", func(t *testing.T) {
		if _, err := b.loadPlaybackSession(
			ctx, "owner-b", id,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatalf(
				"unexpected cross-owner result: %v",
				err,
			)
		}

		if err := b.closePlaybackSession(
			ctx, "owner-b", id,
		); err != nil {
			t.Fatal(err)
		}

		if _, err := a.loadPlaybackSession(
			ctx, owner, id,
		); err != nil {
			t.Fatal("cross-owner deletion succeeded")
		}
	})

	var requestLeases []string

	t.Run("distributed request limit", func(t *testing.T) {
		type result struct {
			lease string
			err   error
		}

		results := make(chan result, 20)
		var wg sync.WaitGroup

		for i := 0; i < 20; i++ {
			runtime := replicas[i%len(replicas)]

			wg.Add(1)

			go func(runtime *widgetRuntime) {
				defer wg.Done()

				lease, err := runtime.acquirePlaybackRequest(
					ctx, session,
				)

				results <- result{
					lease: lease,
					err:   err,
				}
			}(runtime)
		}

		wg.Wait()
		close(results)

		rejected := 0

		for result := range results {
			if result.err == nil {
				requestLeases = append(
					requestLeases, result.lease,
				)
				continue
			}

			if !errors.Is(
				result.err,
				errPlaybackRequestLimit,
			) {
				t.Fatalf(
					"unexpected request error: %v",
					result.err,
				)
			}

			rejected++
		}

		if len(requestLeases) != widgetPlaybackMaxConcurrent {
			t.Fatalf(
				"expected %d leases, got %d",
				widgetPlaybackMaxConcurrent,
				len(requestLeases),
			)
		}

		if rejected != 20-widgetPlaybackMaxConcurrent {
			t.Fatal("incorrect request rejection count")
		}
	})

	t.Run("release and reclaim request slot", func(t *testing.T) {
		if len(requestLeases) == 0 {
			t.Fatal("no request leases")
		}

		if err := b.releasePlaybackRequest(
			ctx, session, requestLeases[0],
		); err != nil {
			t.Fatal(err)
		}

		replacement, err := a.acquirePlaybackRequest(
			ctx, session,
		)
		if err != nil {
			t.Fatal(err)
		}

		requestLeases[0] = replacement

		mustExec(`
			UPDATE lma_widget_playback_requests
			SET expires_at =
				UTC_TIMESTAMP(6) - INTERVAL 1 SECOND
			WHERE lease_id = ?
		`, replacement)

		reclaimed, err := b.acquirePlaybackRequest(
			ctx, session,
		)
		if err != nil {
			t.Fatal(err)
		}

		requestLeases[0] = reclaimed
	})

	t.Run("renewal fencing and encryption", func(t *testing.T) {
		type result struct {
			token    string
			acquired bool
			err      error
		}

		results := make(chan result, 20)
		var wg sync.WaitGroup

		for i := 0; i < 20; i++ {
			runtime := replicas[i%len(replicas)]

			wg.Add(1)

			go func(runtime *widgetRuntime) {
				defer wg.Done()

				token, acquired, err :=
					runtime.acquirePlaybackRenewal(
						ctx, owner, id,
					)

				results <- result{
					token:    token,
					acquired: acquired,
					err:      err,
				}
			}(runtime)
		}

		wg.Wait()
		close(results)

		var first string
		acquiredCount := 0

		for result := range results {
			if result.err != nil {
				t.Fatal(result.err)
			}

			if result.acquired {
				first = result.token
				acquiredCount++
			}
		}

		if acquiredCount != 1 {
			t.Fatalf(
				"expected one renewal holder, got %d",
				acquiredCount,
			)
		}

		mustExec(`
			UPDATE lma_widget_playback_sessions
			SET renewal_lease_until =
				UTC_TIMESTAMP(6) - INTERVAL 1 SECOND
			WHERE session_id = ?
		`, id)

		second, acquired, err := b.acquirePlaybackRenewal(
			ctx, owner, id,
		)

		if err != nil || !acquired || first == second {
			t.Fatalf(
				"replacement renewal failed: %v",
				err,
			)
		}

		authorization := resolvedWidgetResource{
			URL: "https://media.example.com/video",
			Authorization: &widgetMediaAuthorization{
				Type:  "bearer",
				Token: "private-integration-test-token",
			},
			ExpiresAt: time.Now().Add(
				2 * time.Minute,
			).Unix(),
		}

		if err := a.completePlaybackRenewal(
			ctx, session, first, authorization,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatalf(
				"stale renewal accepted: %v",
				err,
			)
		}

		if err := a.releasePlaybackRenewal(
			ctx, owner, id, first,
		); err != nil {
			t.Fatal(err)
		}

		if err := b.completePlaybackRenewal(
			ctx, session, second, authorization,
		); err != nil {
			t.Fatal(err)
		}

		loaded, err := a.loadPlaybackSession(
			ctx, owner, id,
		)
		if err != nil {
			t.Fatal(err)
		}

		if bytes.Contains(
			loaded.AuthorizationCiphertext,
			[]byte(authorization.Authorization.Token),
		) {
			t.Fatal("plaintext credential stored")
		}

		decrypted, err := a.openPlaybackAuthorization(
			loaded.Binding,
			loaded.AuthorizationCiphertext,
		)
		if err != nil {
			t.Fatal(err)
		}

		if decrypted.Authorization == nil ||
			decrypted.Authorization.Token !=
				authorization.Authorization.Token {
			t.Fatal("cross-replica decryption failed")
		}

		_, acquired, err = a.acquirePlaybackRenewal(
			ctx, owner, id,
		)

		if err != nil || acquired {
			t.Fatal("renewal acquired for fresh credentials")
		}
	})

	t.Run("stale credential rejection preserves renewal", func(t *testing.T) {
		previous, err := a.loadPlaybackSession(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}

		mustExec(`
            UPDATE lma_widget_playback_sessions
            SET authorization_expires_at =
                UTC_TIMESTAMP(6) - INTERVAL 1 SECOND
            WHERE session_id = ?
        `, id)

		lease, acquired, err := b.acquirePlaybackRenewal(
			ctx, owner, id,
		)

		if err != nil || !acquired {
			t.Fatalf("renewal unavailable: %v", err)
		}

		replacement := resolvedWidgetResource{
			URL: "https://media.example.com/video",
			Authorization: &widgetMediaAuthorization{
				Type:  "bearer",
				Token: "replacement-test-token",
			},
			ExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
		}

		if err := b.completePlaybackRenewal(
			ctx, previous, lease, replacement,
		); err != nil {
			t.Fatal(err)
		}

		// A delayed upstream rejection for the old
		// credential must not invalidate the replacement.
		if err := a.invalidatePlaybackAuthorization(
			ctx, previous,
		); err != nil {
			t.Fatal(err)
		}

		current, err := b.loadPlaybackSession(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}

		result, err := b.openPlaybackAuthorization(
			current.Binding,
			current.AuthorizationCiphertext,
		)

		if err != nil ||
			result.Authorization == nil ||
			result.Authorization.Token != replacement.Authorization.Token {
			t.Fatal("stale rejection invalidated renewed credential")
		}

		// A rejection for the actual current credential
		// must still invalidate it.
		if err := a.invalidatePlaybackAuthorization(
			ctx, current,
		); err != nil {
			t.Fatal(err)
		}

		invalidated, err := b.loadPlaybackSession(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}

		if len(invalidated.AuthorizationCiphertext) != 0 ||
			invalidated.AuthorizationExpiresAt.Valid {
			t.Fatal("current credential was not invalidated")
		}
	})

	t.Run("absolute expiration is immutable", func(t *testing.T) {
		before, err := a.loadPlaybackSession(
			ctx, owner, id,
		)
		if err != nil {
			t.Fatal(err)
		}

		mustExec(`
			UPDATE lma_widget_playback_sessions
			SET last_accessed_at =
				UTC_TIMESTAMP(6) - INTERVAL 1 MINUTE
			WHERE session_id = ?
		`, id)

		if err := b.touchPlaybackSession(
			ctx, owner, id,
		); err != nil {
			t.Fatal(err)
		}

		after, err := a.loadPlaybackSession(
			ctx, owner, id,
		)
		if err != nil {
			t.Fatal(err)
		}

		if !before.ExpiresAt.Equal(after.ExpiresAt) {
			t.Fatal("absolute expiration changed")
		}
	})

	t.Run("session deletion cascades", func(t *testing.T) {
		if err := b.closePlaybackSession(
			ctx, owner, id,
		); err != nil {
			t.Fatal(err)
		}

		var count int

		if err := dbA.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM lma_widget_playback_requests
			WHERE session_id = ?
		`, id).Scan(&count); err != nil {
			t.Fatal(err)
		}

		if count != 0 {
			t.Fatal("request leases survived session deletion")
		}

		if _, err := a.loadPlaybackSession(
			ctx, owner, id,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatal("deleted session remained accessible")
		}
	})

	t.Run("idle expiration and cleanup", func(t *testing.T) {
		other := newSession("idle-owner")

		if err := a.createPlaybackSession(
			ctx, &other,
		); err != nil {
			t.Fatal(err)
		}

		otherID := other.Binding.SessionID

		mustExec(`
			UPDATE lma_widget_playback_sessions
			SET last_accessed_at =
				UTC_TIMESTAMP(6) - INTERVAL 6 MINUTE
			WHERE session_id = ?
		`, otherID)

		if _, err := b.loadPlaybackSession(
			ctx, "idle-owner", otherID,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatal("idle session remained accessible")
		}

		if err := b.touchPlaybackSession(
			ctx, "idle-owner", otherID,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatal("idle session was resurrected")
		}

		if err := b.cleanupPlaybackSessions(
			ctx,
		); err != nil {
			t.Fatal(err)
		}

		var count int

		if err := dbA.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM lma_widget_playback_sessions
			WHERE session_id = ?
		`, otherID).Scan(&count); err != nil {
			t.Fatal(err)
		}

		if count != 0 {
			t.Fatal("expired session was not removed")
		}
	})

	t.Run("absolute expiration rejects access", func(t *testing.T) {
		other := newSession("expired-owner")

		if err := a.createPlaybackSession(
			ctx, &other,
		); err != nil {
			t.Fatal(err)
		}

		otherID := other.Binding.SessionID

		mustExec(`
			UPDATE lma_widget_playback_sessions
			SET expires_at =
				UTC_TIMESTAMP(6) - INTERVAL 1 SECOND
			WHERE session_id = ?
		`, otherID)

		if _, err := b.loadPlaybackSession(
			ctx, "expired-owner", otherID,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatal("expired session remained accessible")
		}

		if err := b.touchPlaybackSession(
			ctx, "expired-owner", otherID,
		); !errors.Is(
			err, errPlaybackSessionUnavailable,
		) {
			t.Fatal("expired session was resurrected")
		}
	})
}

func TestPlaybackRequestCancellation(t *testing.T) {
	dsn := startTempMariaDB(t)

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		30*time.Second,
	)
	defer cancel()

	if err := migrateWidgetPlaybackSessions(ctx, db); err != nil {
		t.Fatal(err)
	}

	if err := migrateWidgetPlaybackRequests(ctx, db); err != nil {
		t.Fatal(err)
	}

	a := &widgetRuntime{db: db}
	b := &widgetRuntime{db: db}

	binding := testPlaybackBinding()
	binding.SessionID = ""

	session := widgetPlaybackSession{
		Binding:        binding,
		ParametersJSON: []byte("{}"),
		StateJSON:      []byte("{}"),
	}

	if err := a.createPlaybackSession(
		ctx, &session,
	); err != nil {
		t.Fatal(err)
	}

	lease, err := a.acquirePlaybackRequest(ctx, session)
	if err != nil {
		t.Fatal(err)
	}

	if !a.playbackRequestActive(ctx, session, lease) {
		t.Fatal("new request lease is not active")
	}

	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()

	done := make(chan struct{})

	go func() {
		defer close(done)

		a.monitorPlaybackRequest(
			streamCtx,
			stopStream,
			session,
			lease,
		)
	}()

	if err := b.closePlaybackSession(
		ctx,
		session.Binding.OwnerID,
		session.Binding.SessionID,
	); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
		if streamCtx.Err() == nil {
			t.Fatal("monitor exited without cancellation")
		}

	case <-time.After(
		widgetPlaybackMonitorInterval + 3*time.Second,
	):
		t.Fatal("deleted playback session did not cancel stream")
	}

	if a.playbackRequestActive(ctx, session, lease) {
		t.Fatal("deleted session still has an active request")
	}
}

func TestPlaybackPermissionCancellation(t *testing.T) {
	dsn := startTempMariaDB(t)

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		30*time.Second,
	)
	defer cancel()

	if err := migrateWidgetPlaybackSessions(
		ctx, db,
	); err != nil {
		t.Fatal(err)
	}

	if err := migrateWidgetPlaybackRequests(
		ctx, db,
	); err != nil {
		t.Fatal(err)
	}

	runtime := &widgetRuntime{db: db}

	binding := testPlaybackBinding()
	binding.SessionID = ""

	session := widgetPlaybackSession{
		Binding:        binding,
		ParametersJSON: []byte("{}"),
		StateJSON:      []byte("{}"),
	}

	if err := runtime.createPlaybackSession(
		ctx, &session,
	); err != nil {
		t.Fatal(err)
	}

	lease, err := runtime.acquirePlaybackRequest(
		ctx, session,
	)
	if err != nil {
		t.Fatal(err)
	}

	streamCtx, stop := context.WithCancel(ctx)
	defer stop()

	var permitted atomic.Bool
	permitted.Store(true)

	checked := make(chan struct{}, 1)
	done := make(chan struct{})

	go func() {
		defer close(done)

		runtime.monitorPlaybackRequest(
			streamCtx,
			stop,
			session,
			lease,
			func(ctx context.Context) bool {
				allowed := permitted.Load()

				select {
				case checked <- struct{}{}:
				default:
				}

				return allowed
			},
		)
	}()

	// Verify that the monitor performs permission checks
	// without cancelling an authorized request.
	select {
	case <-checked:
	case <-time.After(
		widgetPlaybackMonitorInterval + 3*time.Second,
	):
		t.Fatal("permission check was not performed")
	}

	if streamCtx.Err() != nil {
		t.Fatal("authorized stream was cancelled")
	}

	// Simulate permission revocation.
	permitted.Store(false)

	select {
	case <-done:
		if streamCtx.Err() == nil {
			t.Fatal("stream was not cancelled")
		}

	case <-time.After(
		widgetPlaybackMonitorInterval + 3*time.Second,
	):
		t.Fatal("revoked permission did not cancel stream")
	}

	// Permission cancellation should not depend on
	// deleting the underlying session or request lease.
	if !runtime.playbackRequestActive(
		ctx, session, lease,
	) {
		t.Fatal("request lease unexpectedly disappeared")
	}
}
