package mcp

import "context"

type callOriginKey struct{}

// WithCallOrigin marks an internal MCP invocation without accepting a forgeable
// origin header from the external caller.
func WithCallOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, callOriginKey{}, SanitizeText(origin, 128))
}

func callOrigin(ctx context.Context) string {
	if origin, ok := ctx.Value(callOriginKey{}).(string); ok && origin != "" {
		return origin
	}
	return "api"
}
