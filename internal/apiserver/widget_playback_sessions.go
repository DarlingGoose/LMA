package apiserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

var (
	errPlaybackSessionUnavailable = errors.New(
		"playback session unavailable",
	)
	errPlaybackSessionLimit = errors.New(
		"active playback session limit reached",
	)
)

type widgetPlaybackSession struct {
	Binding playbackAuthorizationBinding

	OwnerSlot int

	ParametersJSON []byte
	StateJSON      []byte

	AuthorizationCiphertext []byte
	AuthorizationExpiresAt  sql.NullTime

	CreatedAt      time.Time
	LastAccessedAt time.Time
	ExpiresAt      time.Time
}

func newPlaybackSessionID() (string, error) {
	var value [16]byte

	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}

	return hex.EncodeToString(value[:]), nil
}

func (s *widgetRuntime) createPlaybackSession(
	ctx context.Context,
	session *widgetPlaybackSession,
) error {
	if session == nil || s.db == nil {
		return errPlaybackSessionUnavailable
	}

	id, err := newPlaybackSessionID()
	if err != nil {
		return err
	}

	session.Binding.SessionID = id

	if _, err := session.Binding.aad(); err != nil {
		return errPlaybackSessionUnavailable
	}

	if len(session.ParametersJSON) > 16<<10 ||
		len(session.StateJSON) > 16<<10 {
		return errPlaybackSessionUnavailable
	}

	if len(session.ParametersJSON) == 0 {
		session.ParametersJSON = []byte("{}")
	}

	if len(session.StateJSON) == 0 {
		session.StateJSON = []byte("{}")
	}

	// Credentials must be sealed after the final session ID
	// has been allocated.
	if len(session.AuthorizationCiphertext) != 0 ||
		session.AuthorizationExpiresAt.Valid {
		return errPlaybackSessionUnavailable
	}

	now := time.Now().UTC()

	session.CreatedAt = now
	session.LastAccessedAt = now
	session.ExpiresAt = now.Add(widgetPlaybackMaxTTL)

	// Reclaim expired slots belonging to this owner.
	_, err = s.db.ExecContext(ctx, `
		DELETE FROM lma_widget_playback_sessions
		WHERE owner_user_id = ?
		  AND (
			expires_at <= UTC_TIMESTAMP(6)
			OR last_accessed_at <=
				UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
		  )
	`, session.Binding.OwnerID)
	if err != nil {
		return err
	}

	b := session.Binding

	// The unique owner/slot index enforces the limit
	// across all API replicas.
	for slot := 1; slot <= widgetPlaybackMaxSessions; slot++ {
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO lma_widget_playback_sessions (
				session_id,
				owner_user_id,
				owner_slot,
				connector_id,
				plugin_id,
				widget_id,
				resource_id,
				revision,
				item_id,
				parameters_json,
				state_json,
				created_at,
				last_accessed_at,
				expires_at
			) VALUES (
				?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
				UTC_TIMESTAMP(6),
				UTC_TIMESTAMP(6),
				UTC_TIMESTAMP(6) + INTERVAL 24 HOUR
			)
		`,
			b.SessionID,
			b.OwnerID,
			slot,
			b.ConnectorID,
			b.PluginID,
			b.WidgetID,
			b.ResourceID,
			b.Revision,
			b.ItemID,
			session.ParametersJSON,
			session.StateJSON,
		)

		if err == nil {
			session.OwnerSlot = slot
			return nil
		}

		if !isWidgetDuplicateKey(err) {
			return err
		}
	}

	return errPlaybackSessionLimit
}

func (s *widgetRuntime) loadPlaybackSession(
	ctx context.Context,
	ownerID string,
	sessionID string,
) (widgetPlaybackSession, error) {
	var session widgetPlaybackSession

	if ownerID == "" || sessionID == "" || s.db == nil {
		return session, errPlaybackSessionUnavailable
	}

	b := &session.Binding

	err := s.db.QueryRowContext(ctx, `
		SELECT
			session_id,
			owner_user_id,
			owner_slot,
			connector_id,
			plugin_id,
			widget_id,
			resource_id,
			revision,
			item_id,
			parameters_json,
			state_json,
			authorization_ciphertext,
			authorization_expires_at,
			created_at,
			last_accessed_at,
			expires_at
		FROM lma_widget_playback_sessions
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND expires_at > UTC_TIMESTAMP(6)
		  AND last_accessed_at >
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
	`, sessionID, ownerID).Scan(
		&b.SessionID,
		&b.OwnerID,
		&session.OwnerSlot,
		&b.ConnectorID,
		&b.PluginID,
		&b.WidgetID,
		&b.ResourceID,
		&b.Revision,
		&b.ItemID,
		&session.ParametersJSON,
		&session.StateJSON,
		&session.AuthorizationCiphertext,
		&session.AuthorizationExpiresAt,
		&session.CreatedAt,
		&session.LastAccessedAt,
		&session.ExpiresAt,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return widgetPlaybackSession{},
			errPlaybackSessionUnavailable
	}

	if err != nil {
		return widgetPlaybackSession{}, err
	}

	return session, nil
}

func (s *widgetRuntime) touchPlaybackSession(
	ctx context.Context,
	ownerID string,
	sessionID string,
) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE lma_widget_playback_sessions
		SET last_accessed_at = UTC_TIMESTAMP(6)
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND expires_at > UTC_TIMESTAMP(6)
		  AND last_accessed_at >
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
	`, sessionID, ownerID)

	if err != nil {
		return err
	}

	count, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if count != 1 {
		return errPlaybackSessionUnavailable
	}

	return nil
}

func (s *widgetRuntime) closePlaybackSession(
	ctx context.Context,
	ownerID string,
	sessionID string,
) error {
	if ownerID == "" || sessionID == "" {
		return errPlaybackSessionUnavailable
	}

	_, err := s.db.ExecContext(ctx, `
		DELETE FROM lma_widget_playback_sessions
		WHERE session_id = ?
		  AND owner_user_id = ?
	`, sessionID, ownerID)

	return err
}

func (s *widgetRuntime) cleanupPlaybackSessions(
	ctx context.Context,
) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM lma_widget_playback_sessions
		WHERE expires_at <= UTC_TIMESTAMP(6)
		   OR last_accessed_at <=
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
		LIMIT 500
	`)

	return err
}
