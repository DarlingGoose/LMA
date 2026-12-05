package plugins

import (
	"strings"
	"testing"
)

func TestCheckDependenciesDetectsMissingAndPassesInstalled(t *testing.T) {
	// 1. Explicit + inferred missing binaries are blocked with install hints.
	pMissing := Plugin{
		Version: SchemaVersion,
		ID:      "missing-deps-test",
		Name:    "Missing Deps Test",
		Kind:    "command",
		Enabled: true,
		Dependencies: []DependencySpec{
			{
				Name:        "lma-definitely-missing-binary-xyz123",
				Description: "Test CLI",
				InstallHint: "brew install test-cli",
			},
		},
		Tools: []CommandToolSpec{
			{
				Name:        "run",
				Description: "Run tool",
				Command:     "lma-inferred-missing-bin-abc987",
			},
		},
	}
	missing := CheckDependencies(pMissing)
	if len(missing) != 2 {
		t.Fatalf("expected 2 missing dependencies, got %d: %+v", len(missing), missing)
	}
	err := FormatMissingDependenciesError(missing)
	if err == nil || !strings.Contains(err.Error(), "brew install test-cli") || !strings.Contains(err.Error(), "lma-inferred-missing-bin-abc987") {
		t.Fatalf("unexpected formatted error: %v", err)
	}

	// 2. Installed binary (sh) passes cleanly.
	pPresent := Plugin{
		Version: SchemaVersion,
		ID:      "present-deps-test",
		Name:    "Present Deps Test",
		Kind:    "command",
		Enabled: true,
		Dependencies: []DependencySpec{
			{Name: "sh"},
		},
		Tools: []CommandToolSpec{
			{Name: "ok", Description: "OK", Command: "sh"},
		},
	}
	if got := CheckDependencies(pPresent); len(got) != 0 {
		t.Fatalf("expected 0 missing dependencies for sh, got %+v", got)
	}
}
