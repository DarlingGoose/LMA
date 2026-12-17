package apiserver

import (
	"context"
	"time"
)

const widgetPlaybackCleanupInterval = time.Minute

func (s *widgetRuntime) runPlaybackCleanup(
	ctx context.Context,
) {
	ticker := time.NewTicker(widgetPlaybackCleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
			cleanupCtx, cancel := context.WithTimeout(
				ctx,
				10*time.Second,
			)

			_ = s.cleanupPlaybackSessions(cleanupCtx)
			_ = s.cleanupPlaybackRequests(cleanupCtx)

			cancel()
		}
	}
}
