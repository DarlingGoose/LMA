package mcp

import (
	"context"
	"testing"
)

func TestCallOriginOnlyUsesTrustedContext(t *testing.T) {
	if got := callOrigin(context.Background()); got != "api" {
		t.Fatalf("default origin = %q", got)
	}
	ctx := WithCallOrigin(context.Background(), "widget:audio/outputs/action/choose")
	if got := callOrigin(ctx); got != "widget:audio/outputs/action/choose" {
		t.Fatalf("widget origin = %q", got)
	}
}
