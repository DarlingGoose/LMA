package files

import (
	"strings"
	"testing"
)

func TestValidateDirectRun(t *testing.T) {
	valid := ExecuteRequest{Runtime: "go", Code: "package main\nfunc main() {}", Command: []string{"go", "run", "main.go"}}
	if err := validateDirectRun(valid, true); err != nil {
		t.Fatal(err)
	}
	if err := validateDirectRun(ExecuteRequest{Runtime: "python_uv", Code: "print('ok')", Command: []string{"python", "script.py"}}, true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		req       ExecuteRequest
		confirmed bool
	}{
		{"unconfirmed", valid, false},
		{"empty code", ExecuteRequest{Runtime: "go", Command: valid.Command}, true},
		{"oversized code", ExecuteRequest{Runtime: "go", Code: strings.Repeat("a", MaxInlineSandboxCodeBytes+1)}, true},
		{"unsupported runtime", ExecuteRequest{Runtime: "shell", Code: "echo hi"}, true},
		{"wrong command", ExecuteRequest{Runtime: "go", Code: valid.Code, Command: []string{"sh", "-c", "echo hi"}}, true},
		{"extra command arguments", ExecuteRequest{Runtime: "go", Code: valid.Code, Command: []string{"go", "run", "main.go", "--extra"}}, true},
		{"null argument", ExecuteRequest{Runtime: "go", Code: valid.Code, Command: []string{"go", "run", "bad\x00arg"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateDirectRun(tc.req, tc.confirmed); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
