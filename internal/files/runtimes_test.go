package files

import (
	"strings"
	"testing"
)

func TestPrepareRuntimeSpecGoAndPythonUV(t *testing.T) {
	// 1. Go offline inline snippet.
	goSpec, err := PrepareRuntimeSpec(ExecuteRequest{
		Runtime: "go",
		Code:    "package main\nfunc main(){}\n",
	}, false)
	if err != nil {
		t.Fatalf("go offline spec failed: %v", err)
	}
	if goSpec.Image != DefaultGoSandboxImage || goSpec.InlineFiles["main.go"] == "" || goSpec.Env["GOCACHE"] != "/tmp/go-build" {
		t.Fatalf("unexpected go spec: %+v", goSpec)
	}
	if !strings.Contains(goSpec.TmpfsOptions, ",exec,") {
		t.Fatalf("expected explicit exec mount option on Go tmpfs so `go run` can execute compiled binaries, got %q", goSpec.TmpfsOptions)
	}

	// 2. Go with packages denied when network is disabled.
	if _, err := PrepareRuntimeSpec(ExecuteRequest{
		Runtime:  "go",
		Packages: []string{"github.com/google/uuid@latest"},
		Command:  []string{"go", "test", "./..."},
	}, false); err == nil {
		t.Fatal("expected go package fetch without network to fail")
	}

	// 3. Python uv offline adds --offline flag automatically.
	pySpec, err := PrepareRuntimeSpec(ExecuteRequest{
		Runtime: "python_uv",
		Code:    "print(1 + 1)",
	}, false)
	if err != nil {
		t.Fatalf("python_uv offline spec failed: %v", err)
	}
	joined := strings.Join(pySpec.Command, " ")
	if pySpec.Image != DefaultPythonUVImage || !strings.Contains(joined, "uv run --no-project --offline python script.py") {
		t.Fatalf("unexpected python_uv spec: %+v", pySpec)
	}

	// 4. Python uv with packages & network enabled adds --with flags and rejects shell injection.
	pyPkg, err := PrepareRuntimeSpec(ExecuteRequest{
		Runtime:  "python_uv",
		Code:     "import httpx; print(httpx.__version__)",
		Packages: []string{"httpx>=0.27"},
	}, true)
	if err != nil || !strings.Contains(strings.Join(pyPkg.Command, " "), "--with httpx>=0.27") {
		t.Fatalf("expected --with httpx>=0.27, got %+v err=%v", pyPkg, err)
	}
	if _, err := PrepareRuntimeSpec(ExecuteRequest{
		Runtime:  "python_uv",
		Code:     "print(1)",
		Packages: []string{"httpx; rm -rf /"},
	}, true); err == nil {
		t.Fatal("expected shell metacharacters in package spec to be rejected")
	}
}
