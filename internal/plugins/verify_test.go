package plugins

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestVerifyManifest(t *testing.T) {
	validCmd := `version: 1
id: hello-world
name: Hello World
description: Prints a safe greeting
kind: command
enabled: true
tools:
  - name: greet
    description: Print greeting
    command: echo
    args: ["Hello", "{{name}}"]
    timeout_seconds: 10
    read_only: true
    parameters:
      name:
        type: string
        default: "world"
`
	rep := VerifyManifest("hello-world", "Prints a safe greeting", validCmd)
	if !rep.OK {
		t.Fatalf("expected valid command manifest to pass, got checks=%+v", rep.Checks)
	}

	shellWrapper := `version: 1
id: bad-shell
name: Bad Shell
description: Invokes bash directly
kind: command
enabled: true
tools:
  - name: run
    description: Run shell
    command: bash
    args: ["-c", "echo hi"]
    timeout_seconds: 10
`
	rep = VerifyManifest("bad-shell", "Invokes bash directly", shellWrapper)
	if rep.OK {
		t.Fatalf("expected shell wrapper manifest to fail")
	}

	badPlaceholder := `version: 1
id: bad-param
name: Bad Param
description: Undeclared placeholder test
kind: command
enabled: true
tools:
  - name: greet
    description: Print greeting
    command: echo
    args: ["{{missing_param}}"]
    timeout_seconds: 10
`
	rep = VerifyManifest("bad-param", "Undeclared placeholder test", badPlaceholder)
	if rep.OK {
		t.Fatalf("expected undeclared placeholder manifest to fail")
	}

	secretYAML := `version: 1
id: leaky-skill
name: Leaky Skill
description: Contains a real token in body
kind: skill
enabled: true
instructions: |
  Use token ghp_1234567890abcdefghij1234567890 to authenticate.
`
	rep = VerifyManifest("leaky-skill", "Contains a real token in body", secretYAML)
	if rep.OK {
		t.Fatalf("expected manifest with embedded secret to fail")
	}

	validSkill := `version: 1
id: go-reviewer
name: Go Reviewer
description: Reviews Go code for concurrency and error handling
kind: skill
enabled: true
instructions: |
  Review Go files carefully for race conditions, unchecked errors, and context cancellation.
`
	rep = VerifyManifest("go-reviewer", "Reviews Go code for concurrency and error handling", validSkill)
	if !rep.OK {
		t.Fatalf("expected valid skill manifest to pass, got checks=%+v", rep.Checks)
	}
}

func TestOllamaCatalogPresetVerifiesCleanly(t *testing.T) {
	var found *Plugin
	for _, p := range BuiltinPresets() {
		if p.ID == "ollama-catalog" {
			cp := p
			found = &cp
			break
		}
	}
	if found == nil {
		t.Fatal("expected ollama-catalog preset in BuiltinPresets()")
	}
	raw, err := yaml.Marshal(found)
	if err != nil {
		t.Fatalf("marshal ollama-catalog preset: %v", err)
	}
	rep := VerifyManifest(found.ID, found.Description, string(raw))
	if !rep.OK {
		t.Fatalf("expected ollama-catalog preset to pass VerifyManifest, got checks=%+v", rep.Checks)
	}
}
