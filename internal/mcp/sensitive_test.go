package mcp

import (
	"context"
	"testing"
)

func TestSensitiveCallContext(t *testing.T) {
	ctx := context.Background()

	if isSensitiveCall(ctx) {
		t.Fatal("ordinary context marked sensitive")
	}

	sensitive := WithSensitiveCall(ctx)

	if !isSensitiveCall(sensitive) {
		t.Fatal("sensitive context not recognized")
	}

	if isSensitiveCall(ctx) {
		t.Fatal("parent context was modified")
	}

	child, cancel := context.WithCancel(sensitive)
	defer cancel()

	if !isSensitiveCall(child) {
		t.Fatal("child context lost sensitive marker")
	}
}

func TestAuthorizeToolVisibility(t *testing.T) {
	for _, tc := range []struct {
		name         string
		internalOnly bool
		sensitive    bool
		allowed      bool
	}{
		{"ordinary", false, false, true},
		{"internal denied", true, false, false},
		{"internal allowed", true, true, true},
		{"ordinary sensitive denied", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			if tc.sensitive {
				ctx = WithSensitiveCall(ctx)
			}

			err := authorizeToolVisibility(
				ctx, tc.internalOnly,
			)

			if (err == nil) != tc.allowed {
				t.Fatalf(
					"allowed=%v, expected=%v, err=%v",
					err == nil, tc.allowed, err,
				)
			}
		})
	}
}
