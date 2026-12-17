package apiserver

import (
	"context"
	"time"
)

const widgetPlaybackRenewalLease = 20 * time.Second

func (s *widgetRuntime) acquirePlaybackRenewal(
	ctx context.Context,
	ownerID string,
	sessionID string,
) (string, bool, error) {
	token, err := newPlaybackSessionID()
	if err != nil {
		return "", false, err
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE lma_widget_playback_sessions
		SET renewal_lease_token = ?,
		    renewal_lease_until =
			UTC_TIMESTAMP(6) + INTERVAL 20 SECOND
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND expires_at > UTC_TIMESTAMP(6)
		  AND last_accessed_at >
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
		  AND (
			renewal_lease_until IS NULL
			OR renewal_lease_until <= UTC_TIMESTAMP(6)
		  )
		  AND (
			authorization_ciphertext IS NULL
			OR authorization_expires_at IS NULL
			OR authorization_expires_at <=
				UTC_TIMESTAMP(6) + INTERVAL 30 SECOND
		  )
	`, token, sessionID, ownerID)

	if err != nil {
		return "", false, err
	}

	count, err := result.RowsAffected()
	if err != nil {
		return "", false, err
	}

	if count != 1 {
		return "", false, nil
	}

	return token, true, nil
}

func (s *widgetRuntime) completePlaybackRenewal(
	ctx context.Context,
	session widgetPlaybackSession,
	leaseToken string,
	authorization resolvedWidgetResource,
) error {
	if leaseToken == "" {
		return errPlaybackAuthorization
	}

	now := time.Now().UTC()

	// Providers without explicit expiration are refreshed
	// periodically rather than cached indefinitely.
	if authorization.ExpiresAt == 0 {
		if authorization.Authorization != nil {
			return errPlaybackAuthorization
		}

		authorization.ExpiresAt =
			now.Add(5 * time.Minute).Unix()
	}

	expires := time.Unix(
		authorization.ExpiresAt, 0,
	).UTC()

	if !expires.After(now) {
		return errPlaybackAuthorization
	}

	encrypted, err := s.sealPlaybackAuthorization(
		session.Binding,
		authorization,
	)
	if err != nil {
		return err
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE lma_widget_playback_sessions
		SET authorization_ciphertext = ?,
		    authorization_expires_at = ?,
		    renewal_lease_token = NULL,
		    renewal_lease_until = NULL
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND renewal_lease_token = ?
		  AND renewal_lease_until > UTC_TIMESTAMP(6)
		  AND expires_at > UTC_TIMESTAMP(6)
		  AND last_accessed_at >
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
	`,
		encrypted,
		expires,
		session.Binding.SessionID,
		session.Binding.OwnerID,
		leaseToken,
	)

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

func (s *widgetRuntime) releasePlaybackRenewal(
	ctx context.Context,
	ownerID string,
	sessionID string,
	leaseToken string,
) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE lma_widget_playback_sessions
		SET renewal_lease_token = NULL,
		    renewal_lease_until = NULL
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND renewal_lease_token = ?
	`, sessionID, ownerID, leaseToken)

	return err
}

func (s *widgetRuntime) invalidatePlaybackAuthorization(
	ctx context.Context,
	session widgetPlaybackSession,
) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE lma_widget_playback_sessions
		SET authorization_ciphertext = NULL,
		    authorization_expires_at = NULL
		WHERE session_id = ?
		  AND owner_user_id = ?
		  AND authorization_ciphertext = ?
	`,
		session.Binding.SessionID,
		session.Binding.OwnerID,
		session.AuthorizationCiphertext,
	)

	return err
}
