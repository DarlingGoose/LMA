package apiserver

import (
	"context"
	"time"
)

const widgetPlaybackMonitorInterval = 5 * time.Second

func (s *widgetRuntime) playbackRequestActive(
	ctx context.Context,
	session widgetPlaybackSession,
	leaseID string,
) bool {
	var active int

	err := s.db.QueryRowContext(ctx, `
		SELECT 1
		FROM lma_widget_playback_sessions AS session
		JOIN lma_widget_playback_requests AS request
		  ON request.session_id = session.session_id
		WHERE session.session_id = ?
		  AND session.owner_user_id = ?
		  AND request.lease_id = ?
		  AND request.expires_at > UTC_TIMESTAMP(6)
		  AND session.expires_at > UTC_TIMESTAMP(6)
		  AND session.last_accessed_at >
			UTC_TIMESTAMP(6) - INTERVAL 5 MINUTE
	`,
		session.Binding.SessionID,
		session.Binding.OwnerID,
		leaseID,
	).Scan(&active)

	return err == nil && active == 1
}

func (s *widgetRuntime) monitorPlaybackRequest(
	ctx context.Context,
	cancel context.CancelFunc,
	session widgetPlaybackSession,
	leaseID string,
	permissionChecks ...func(context.Context) bool,
) {
	ticker := time.NewTicker(widgetPlaybackMonitorInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
			checkCtx, checkCancel := context.WithTimeout(
				ctx,
				2*time.Second,
			)

			active := s.playbackRequestActive(
				checkCtx,
				session,
				leaseID,
			)

			if active {
				for _, check := range permissionChecks {
					if check == nil || !check(checkCtx) {
						active = false
						break
					}
				}
			}

			checkCancel()

			if !active {
				cancel()
				return
			}
		}
	}
}
