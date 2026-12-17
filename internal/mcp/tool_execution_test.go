package mcp

import "testing"

func TestValidateToolExecution(t *testing.T) {
	tests := []struct {
		name         string
		internal     bool
		sensitive    bool
		readOnly     bool
		destructive  bool
		confirmation bool
		allowed      bool
	}{
		{"ordinary read", false, false, true, false, false, true},
		{"ordinary write", false, false, false, false, false, true},
		{"internal normal", true, false, true, false, false, false},
		{"internal sensitive", true, true, true, false, false, true},
		{"ordinary sensitive", false, true, true, false, false, false},
		{"internal write", true, true, false, false, false, false},
		{"internal destructive", true, true, true, true, false, false},
		{"internal confirmation", true, true, true, false, true, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateToolExecution(
				tc.internal,
				tc.sensitive,
				tc.readOnly,
				tc.destructive,
				tc.confirmation,
			)

			if (err == nil) != tc.allowed {
				t.Fatalf(
					"allowed=%v, expected=%v, err=%v",
					err == nil,
					tc.allowed,
					err,
				)
			}
		})
	}
}
