package files

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

const (
	DefaultGoSandboxImage     = "golang:1.27-bookworm"
	DefaultPythonUVImage      = "ghcr.io/astral-sh/uv:python3.12-bookworm-slim"
	MaxInlineSandboxCodeBytes = 128 << 10 // 128 KiB
)

type RuntimeSpec struct {
	Image        string
	Env          map[string]string
	Command      []string
	InlineFiles  map[string]string // relative path -> content staged into /scratch
	TmpfsOptions string
}

// PrepareRuntimeSpec builds the container image, safe environment variables,
// staged inline files, and command for Go or Python (uv) ephemeral sandboxes.
func PrepareRuntimeSpec(req ExecuteRequest, effectiveNetwork bool) (RuntimeSpec, error) {
	rt := strings.ToLower(strings.TrimSpace(req.Runtime))
	if int64(len(req.Code)) > MaxInlineSandboxCodeBytes {
		return RuntimeSpec{}, errors.New("inline code exceeds 128 KiB limit")
	}

	switch rt {
	case "":
		if strings.TrimSpace(req.Image) == "" || len(req.Command) == 0 {
			return RuntimeSpec{}, errors.New("image and command are required")
		}
		return RuntimeSpec{
			Image:        strings.TrimSpace(req.Image),
			Command:      req.Command,
			TmpfsOptions: "/tmp:rw,noexec,nosuid,size=32m",
		}, nil

	case "go":
		img := strings.TrimSpace(req.Image)
		if img == "" {
			img = DefaultGoSandboxImage
		}
		inline := map[string]string{}
		if strings.TrimSpace(req.Code) != "" {
			inline["main.go"] = req.Code
		}
		cmd := req.Command
		if len(cmd) == 0 {
			if len(inline) > 0 {
				cmd = []string{"go", "run", "main.go"}
			} else {
				cmd = []string{"go", "test", "./..."}
			}
		}
		if len(req.Packages) > 0 {
			if !effectiveNetwork {
				return RuntimeSpec{}, errors.New("go package installation requires allow_network=true in both connector config and per-run approval")
			}
			// Validate package specs (reject shell metacharacters).
			for _, pkg := range req.Packages {
				if !isSafePackageSpec(pkg) {
					return RuntimeSpec{}, fmt.Errorf("invalid go package spec %q", pkg)
				}
			}
			// Run go mod init (if needed) + go get + user command inside the ephemeral container.
			var script strings.Builder
			script.WriteString("set -e\n")
			script.WriteString("if [ ! -f go.mod ]; then go mod init sandbox; fi\n")
			script.WriteString("go get " + strings.Join(req.Packages, " ") + "\n")
			script.WriteString("exec " + shellJoin(cmd) + "\n")
			cmd = []string{"sh", "-c", script.String()}
		}
		return RuntimeSpec{
			Image: img,
			Env: map[string]string{
				"HOME":        "/tmp",
				"GOTMPDIR":    "/tmp",
				"GOCACHE":     "/tmp/go-build",
				"GOPATH":      "/tmp/gopath",
				"GOMODCACHE":  "/tmp/gopath/pkg/mod",
				"CGO_ENABLED": "0",
			},
			Command:      cmd,
			InlineFiles:  inline,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=256m",
		}, nil

	case "python_uv", "python":
		img := strings.TrimSpace(req.Image)
		if img == "" {
			img = DefaultPythonUVImage
		}
		inline := map[string]string{}
		if strings.TrimSpace(req.Code) != "" {
			inline["script.py"] = req.Code
		}
		if len(req.Packages) > 0 && !effectiveNetwork {
			return RuntimeSpec{}, errors.New("uv package installation requires allow_network=true in both connector config and per-run approval")
		}
		uvArgs := []string{"uv", "run", "--no-project"}
		if !effectiveNetwork {
			uvArgs = append(uvArgs, "--offline")
		}
		for _, pkg := range req.Packages {
			if !isSafePackageSpec(pkg) {
				return RuntimeSpec{}, fmt.Errorf("invalid python package spec %q", pkg)
			}
			uvArgs = append(uvArgs, "--with", pkg)
		}
		if len(req.Command) > 0 {
			uvArgs = append(uvArgs, req.Command...)
		} else if len(inline) > 0 {
			uvArgs = append(uvArgs, "python", "script.py")
		} else {
			return RuntimeSpec{}, errors.New("python_uv runtime requires code or command")
		}
		return RuntimeSpec{
			Image: img,
			Env: map[string]string{
				"HOME":                 "/tmp",
				"UV_CACHE_DIR":         "/tmp/uv-cache",
				"UV_PYTHON_PREFERENCE": "only-system",
			},
			Command:      uvArgs,
			InlineFiles:  inline,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=256m",
		}, nil

	default:
		return RuntimeSpec{}, fmt.Errorf("unsupported sandbox runtime %q (use go or python_uv)", req.Runtime)
	}
}

func isSafePackageSpec(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 160 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			strings.ContainsRune("._-/@>=<!~[]+", r) {
			continue
		}
		return false
	}
	return true
}

func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func safeStageRelPath(rel string) (string, error) {
	clean, err := SanitizeRelPath(rel)
	if err != nil || clean == "." {
		return "", ErrPathEscape
	}
	return path.Clean(clean), nil
}
