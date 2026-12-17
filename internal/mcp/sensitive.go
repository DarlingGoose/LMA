package mcp

import (
	"context"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

type sensitiveCallKey struct{}

// WithSensitiveCall marks an internal call whose result
// contains credentials or other transient sensitive data.
//
// This must only be used by trusted server-side execution
// paths. Never derive it from client-provided headers,
// request arguments, or query parameters.
func WithSensitiveCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, sensitiveCallKey{}, true)
}

func isSensitiveCall(ctx context.Context) bool {
	value, _ := ctx.Value(sensitiveCallKey{}).(bool)
	return value
}

func authorizeToolVisibility(
	ctx context.Context,
	internalOnly bool,
) error {
	if internalOnly != isSensitiveCall(ctx) {
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeForbidden,
			Message: "tool unavailable in this execution context",
		}
	}

	return nil
}

func ValidateToolExecution(
	internalOnly bool,
	sensitive bool,
	readOnly bool,
	destructive bool,
	requireConfirmation bool,
) error {
	if internalOnly != sensitive {
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeForbidden,
			Message: "tool unavailable in this execution context",
		}
	}

	if sensitive &&
		(!readOnly || destructive || requireConfirmation) {
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeForbidden,
			Message: "sensitive execution requires a read-only tool without confirmation",
		}
	}

	return nil
}

func IsSensitiveCall(ctx context.Context) bool {
	return isSensitiveCall(ctx)
}
