package apiserver

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	widgetPlaybackRequestTimeout  = 90 * time.Second
	widgetPlaybackRequestLeaseTTL = 120 * time.Second
)

var errPlaybackRequestLimit = errors.New(
	"playback concurrent request limit reached",
)

func (s *widgetRuntime) acquirePlaybackRequest(
	ctx context.Context,
	session widgetPlaybackSession,
) (string, error) {
	id, err := newPlaybackSessionID()
	if err != nil {
		return "", err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	b := session.Binding

	// Serialize allocation against other replicas and
	// concurrent session deletion.
	var lockedID string

	err = tx.QueryRowContext(ctx, `
		SELECT session_id
		FROM lma_widget_playback_sessions
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND expires_at > UTC_TIMESTAMP(6)
		  AND last_accessed_at >
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
		FOR UPDATE
	`, b.SessionID, b.OwnerID).Scan(&lockedID)

	if errors.Is(err, sql.ErrNoRows) {
		return "", errPlaybackSessionUnavailable
	}

	if err != nil {
		return "", err
	}

	_, err = tx.ExecContext(ctx, `
		DELETE FROM lma_widget_playback_requests
		WHERE session_id = ?
		  AND expires_at <= UTC_TIMESTAMP(6)
	`, b.SessionID)

	if err != nil {
		return "", err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT request_slot
		FROM lma_widget_playback_requests
		WHERE session_id = ?
	`, b.SessionID)

	if err != nil {
		return "", err
	}

	occupied := make(map[int]bool)

	for rows.Next() {
		var slot int

		if err := rows.Scan(&slot); err != nil {
			rows.Close()
			return "", err
		}

		occupied[slot] = true
	}

	err = rows.Err()
	rows.Close()

	if err != nil {
		return "", err
	}

	slot := 0

	for candidate := 1; candidate <= widgetPlaybackMaxConcurrent; candidate++ {
		if !occupied[candidate] {
			slot = candidate
			break
		}
	}

	if slot == 0 {
		return "", errPlaybackRequestLimit
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO lma_widget_playback_requests (
			lease_id,
			session_id,
			request_slot,
			created_at,
			expires_at
		) VALUES (
			?, ?, ?,
			UTC_TIMESTAMP(6),
			TIMESTAMPADD(
				SECOND, ?, UTC_TIMESTAMP(6)
			)
		)
	`,
		id,
		b.SessionID,
		slot,
		int(widgetPlaybackRequestLeaseTTL.Seconds()),
	)

	if err != nil {
		return "", err
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE lma_widget_playback_sessions
		SET last_accessed_at = UTC_TIMESTAMP(6)
		WHERE session_id = ?
		  AND owner_user_id = ?
	`, b.SessionID, b.OwnerID)

	if err != nil {
		return "", err
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}

	return id, nil
}

func (s *widgetRuntime) releasePlaybackRequest(
	ctx context.Context,
	session widgetPlaybackSession,
	leaseID string,
) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM lma_widget_playback_requests
		WHERE session_id = ?
		  AND lease_id = ?
	`, session.Binding.SessionID, leaseID)

	return err
}

func (s *widgetRuntime) cleanupPlaybackRequests(
	ctx context.Context,
) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM lma_widget_playback_requests
		WHERE expires_at <= UTC_TIMESTAMP(6)
		LIMIT 500
	`)

	return err
}
