package selfupdate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultModulePath       = "github.com/DarlingGoose/lma"
	DefaultReleasesBaseURL  = "https://github.com/DarlingGoose/lma/releases/download"
	maxBinaryDownloadBytes  = 256 << 20 // 256 MiB
	maxChecksumsDownloadLen = 1 << 20   // 1 MiB
)

var semverTagRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

// Options controls how the local `lma` binary is updated.
type Options struct {
	TargetVersion   string // semver tag (e.g. "v1.4.2") or ""/"latest"
	CurrentVersion  string
	ExecutablePath  string // optional override (defaults to resolved os.Executable())
	ModulePath      string // optional override (defaults to DefaultModulePath)
	ReleasesBaseURL string // optional override (defaults to DefaultReleasesBaseURL)
	HTTPClient      *http.Client
	SkipReleaseDL   bool // force go install fallback (useful for tests/dev)
}

// Result summarizes a completed self-update.
type Result struct {
	PreviousVersion string `json:"previous_version,omitempty"`
	TargetVersion   string `json:"target_version"`
	Method          string `json:"method"` // "github_release" | "go_install"
	ExecutablePath  string `json:"executable_path"`
	Message         string `json:"message,omitempty"`
}

// ValidateTargetVersion validates and normalizes a requested CLI version.
// Only "", "latest", "dev", or strict semver tags (e.g. "v1.2.3") are allowed.
func ValidateTargetVersion(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" || strings.EqualFold(v, "latest") || strings.EqualFold(v, "dev") || strings.HasPrefix(v, "(devel)") {
		return "latest", nil
	}
	if !semverTagRe.MatchString(v) {
		return "", fmt.Errorf("invalid target version %q: must be a semver tag (e.g. v1.2.3) or latest", raw)
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v, nil
}

// ResolveExecutablePath returns the symlink-resolved path of the running binary.
func ResolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	return exe, nil
}

// AssetName returns the release binary filename matching scripts/build-release.sh.
func AssetName(goos, goarch string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("lma_%s_%s%s", goos, goarch, ext)
}

// Update downloads or builds the requested version of `lma` and atomically
// replaces the running binary on disk.
func Update(ctx context.Context, opts Options) (Result, error) {
	target, err := ValidateTargetVersion(opts.TargetVersion)
	if err != nil {
		return Result{}, err
	}

	exePath := strings.TrimSpace(opts.ExecutablePath)
	if exePath == "" {
		exePath, err = ResolveExecutablePath()
		if err != nil {
			return Result{}, err
		}
	}

	modPath := strings.TrimSpace(opts.ModulePath)
	if modPath == "" {
		modPath = DefaultModulePath
	}
	releasesBase := strings.TrimRight(strings.TrimSpace(opts.ReleasesBaseURL), "/")
	if releasesBase == "" {
		releasesBase = DefaultReleasesBaseURL
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * time.Minute}
	}

	var releaseErr error
	// Prefer verified GitHub release binary when a concrete semver tag is requested.
	if !opts.SkipReleaseDL && target != "latest" {
		err := updateFromRelease(ctx, httpClient, releasesBase, target, exePath)
		if err == nil {
			return Result{
				PreviousVersion: strings.TrimSpace(opts.CurrentVersion),
				TargetVersion:   target,
				Method:          "github_release",
				ExecutablePath:  exePath,
				Message:         fmt.Sprintf("Updated lma to %s from GitHub Releases (SHA-256 verified).", target),
			}, nil
		}
		releaseErr = err
	}

	// Fallback to `go install <module>@<target>` into a staging dir and atomic swap.
	if err := updateFromGoInstall(ctx, modPath, target, exePath); err != nil {
		if releaseErr != nil {
			return Result{}, fmt.Errorf("release download failed (%v); go install fallback failed (%w)", releaseErr, err)
		}
		return Result{}, err
	}

	return Result{
		PreviousVersion: strings.TrimSpace(opts.CurrentVersion),
		TargetVersion:   target,
		Method:          "go_install",
		ExecutablePath:  exePath,
		Message:         fmt.Sprintf("Updated lma to %s via go install.", target),
	}, nil
}

func updateFromRelease(ctx context.Context, client *http.Client, baseURL, tag, exePath string) error {
	asset := AssetName(runtime.GOOS, runtime.GOARCH)
	sumsURL := fmt.Sprintf("%s/%s/SHA256SUMS", baseURL, tag)
	binURL := fmt.Sprintf("%s/%s/%s", baseURL, tag, asset)

	expectedSum, err := fetchExpectedChecksum(ctx, client, sumsURL, asset)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, binURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "lma-selfupdate")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", asset, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", asset, resp.StatusCode)
	}

	dir := filepath.Dir(exePath)
	tmpFile, err := os.CreateTemp(dir, ".lma-update-*")
	if err != nil {
		return fmt.Errorf("create staging file in %s: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxBinaryDownloadBytes+1)
	n, err := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if closeErr := tmpFile.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write staging binary: %w", err)
	}
	if n == 0 || n > maxBinaryDownloadBytes {
		return fmt.Errorf("downloaded binary size out of bounds (%d bytes)", n)
	}

	actualSum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualSum, expectedSum) {
		return fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", asset, expectedSum, actualSum)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return fmt.Errorf("chmod staging binary: %w", err)
	}
	if err := replaceBinary(tmpPath, exePath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func fetchExpectedChecksum(ctx context.Context, client *http.Client, sumsURL, asset string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "lma-selfupdate")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch SHA256SUMS: HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, maxChecksumsDownloadLen))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = filepath.Base(name)
		if name == asset && len(fields[0]) == 64 {
			return strings.ToLower(fields[0]), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read SHA256SUMS: %w", err)
	}
	return "", fmt.Errorf("checksum for %s not found in SHA256SUMS", asset)
}

func updateFromGoInstall(ctx context.Context, modPath, target, exePath string) error {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return errors.New("go toolchain not found in PATH")
	}
	stageDir, err := os.MkdirTemp("", "lma-goinstall-*")
	if err != nil {
		return fmt.Errorf("create temp GOBIN: %w", err)
	}
	defer os.RemoveAll(stageDir)

	pkgSpec := fmt.Sprintf("%s@%s", modPath, target)
	cmd := exec.CommandContext(ctx, goBin, "install", pkgSpec)
	cmd.Env = append(os.Environ(), "GOBIN="+stageDir)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 512 {
			msg = msg[len(msg)-512:]
		}
		if msg != "" {
			return fmt.Errorf("go install %s failed: %w (%s)", pkgSpec, err, msg)
		}
		return fmt.Errorf("go install %s failed: %w", pkgSpec, err)
	}

	builtName := "lma"
	if runtime.GOOS == "windows" {
		builtName = "lma.exe"
	}
	builtPath := filepath.Join(stageDir, builtName)
	if _, err := os.Stat(builtPath); err != nil {
		return fmt.Errorf("expected built binary at %s: %w", builtPath, err)
	}

	// Copy into target's directory so os.Rename is atomic on the same filesystem.
	dir := filepath.Dir(exePath)
	tmpFile, err := os.CreateTemp(dir, ".lma-update-*")
	if err != nil {
		return fmt.Errorf("create staging file in %s: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	src, err := os.Open(builtPath)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}
	_, copyErr := io.Copy(tmpFile, src)
	_ = src.Close()
	if closeErr := tmpFile.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return fmt.Errorf("stage updated binary: %w", copyErr)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return fmt.Errorf("chmod staging binary: %w", err)
	}
	if err := replaceBinary(tmpPath, exePath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func replaceBinary(stagedPath, targetPath string) error {
	if runtime.GOOS == "windows" {
		backupPath := targetPath + ".old"
		_ = os.Remove(backupPath)
		if _, err := os.Stat(targetPath); err == nil {
			if err := os.Rename(targetPath, backupPath); err != nil {
				return fmt.Errorf("move running binary aside: %w", err)
			}
		}
		if err := os.Rename(stagedPath, targetPath); err != nil {
			// Try to restore previous binary on failure.
			_ = os.Rename(backupPath, targetPath)
			return fmt.Errorf("install updated binary: %w", err)
		}
		return nil
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		return fmt.Errorf("replace binary %s: %w", targetPath, err)
	}
	return nil
}
