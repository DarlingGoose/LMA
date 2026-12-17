package apiserver

import (
	"context"
	"net/http"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

const (
	widgetPlaybackRefreshTimeout = 45 * time.Second
	widgetPlaybackRefreshPoll    = 250 * time.Millisecond
	widgetPlaybackResolveTimeout = 15 * time.Second
)

func (s *widgetRuntime) cachedPlaybackAuthorization(
	session widgetPlaybackSession,
	resource plugins.WidgetResource,
	now time.Time,
) (resolvedWidgetResource, bool) {
	var empty resolvedWidgetResource

	if !session.AuthorizationExpiresAt.Valid ||
		len(session.AuthorizationCiphertext) == 0 {
		return empty, false
	}

	if !session.AuthorizationExpiresAt.Time.After(
		now.Add(widgetPlaybackRenewBefore),
	) {
		return empty, false
	}

	result, err := s.openPlaybackAuthorization(
		session.Binding,
		session.AuthorizationCiphertext,
	)
	if err != nil {
		return empty, false
	}

	if result.ExpiresAt <= now.Add(
		widgetPlaybackRenewBefore,
	).Unix() {
		return empty, false
	}

	if err := validateResolvedWidgetResource(
		result,
		resource,
		now,
	); err != nil {
		return empty, false
	}

	return result, true
}

func (s *widgetRuntime) refreshPlaybackAuthorization(
	r *http.Request,
	session widgetPlaybackSession,
	resource plugins.WidgetResource,
	req widgetRequest,
) (widgetPlaybackCredential, error) {
	var empty widgetPlaybackCredential

	ctx, cancel := context.WithTimeout(
		r.Context(),
		widgetPlaybackRefreshTimeout,
	)
	defer cancel()

	b := session.Binding

	for {
		current, err := s.loadPlaybackSession(
			ctx,
			b.OwnerID,
			b.SessionID,
		)
		if err != nil || current.Binding != b {
			return empty, errPlaybackSessionUnavailable
		}

		if result, ok := s.cachedPlaybackAuthorization(
			current,
			resource,
			time.Now(),
		); ok {
			return widgetPlaybackCredential{
				Resource: result,
				Session:  current,
			}, nil
		}

		if current.AuthorizationExpiresAt.Valid &&
			current.AuthorizationExpiresAt.Time.After(
				time.Now().Add(widgetPlaybackRenewBefore),
			) &&
			len(current.AuthorizationCiphertext) != 0 {
			if err := s.invalidatePlaybackAuthorization(
				ctx,
				current,
			); err != nil {
				return empty, errPlaybackAuthorization
			}
		}

		lease, acquired, err := s.acquirePlaybackRenewal(
			ctx,
			b.OwnerID,
			b.SessionID,
		)
		if err != nil {
			return empty, errPlaybackAuthorization
		}

		if acquired {
			_, err := s.resolvePlaybackAuthorization(
				r.Clone(ctx),
				current,
				resource,
				req,
				lease,
			)
			if err != nil {
				return empty, err
			}

			committed, err := s.loadPlaybackSession(
				ctx,
				b.OwnerID,
				b.SessionID,
			)

			if err != nil || committed.Binding != b {
				return empty, errPlaybackSessionUnavailable
			}

			result, ok := s.cachedPlaybackAuthorization(
				committed,
				resource,
				time.Now(),
			)

			if !ok {
				return empty, errPlaybackAuthorization
			}

			return widgetPlaybackCredential{
				Resource: result,
				Session:  committed,
			}, nil
		}

		// Another replica is renewing the authorization.
		timer := time.NewTimer(widgetPlaybackRefreshPoll)

		select {
		case <-ctx.Done():
			timer.Stop()
			return empty, errPlaybackAuthorization

		case <-timer.C:
		}
	}
}

func (s *widgetRuntime) resolvePlaybackAuthorization(
	r *http.Request,
	session widgetPlaybackSession,
	resource plugins.WidgetResource,
	req widgetRequest,
	lease string,
) (resolvedWidgetResource, error) {
	var empty resolvedWidgetResource

	b := session.Binding

	defer func() {
		ctx, cancel := context.WithTimeout(
			context.Background(),
			3*time.Second,
		)
		defer cancel()

		_ = s.releasePlaybackRenewal(
			ctx,
			b.OwnerID,
			b.SessionID,
			lease,
		)
	}()

	ctx, cancel := context.WithTimeout(
		r.Context(),
		widgetPlaybackResolveTimeout,
	)
	defer cancel()

	// Revalidate source membership before issuing
	// another upstream capability.
	result, err := s.resolveWidgetResourceResult(
		r.Clone(ctx),
		req,
		resource,
	)
	if err != nil {
		return empty, errPlaybackAuthorization
	}

	now := time.Now()

	if err := validateResolvedWidgetResource(
		result,
		resource,
		now,
	); err != nil {
		return empty, errPlaybackAuthorization
	}

	if result.ExpiresAt == 0 {
		result.ExpiresAt = now.Add(
			5 * time.Minute,
		).Unix()
	}

	if err := s.completePlaybackRenewal(
		ctx,
		session,
		lease,
		result,
	); err != nil {
		return empty, errPlaybackAuthorization
	}

	return result, nil
}
