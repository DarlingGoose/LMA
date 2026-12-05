package buildinfo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// Build-time overridable metadata injected via -ldflags during container or
// release builds:
//
//	-X github.com/DarlingGoose/lma/internal/buildinfo.Version=v1.2.3
//	-X github.com/DarlingGoose/lma/internal/buildinfo.Commit=abc1234
//	-X github.com/DarlingGoose/lma/internal/buildinfo.BuildDate=2026-01-01T00:00:00Z
var (
	Version       = "dev"
	Commit        = "none"
	BuildDate     = "unknown"
	MinCLIVersion = ""
)

const (
	ModulePath  = "github.com/DarlingGoose/lma"
	ReleasesURL = "https://github.com/DarlingGoose/lma/releases"
)

// EffectiveVersion returns the build-injected tag version, falling back to
// Go module build info (so `go install github.com/DarlingGoose/lma@vX.Y.Z`
// automatically reports its exact tag version even without -ldflags).
func EffectiveVersion() string {
	v := strings.TrimSpace(Version)
	if v != "" && v != "dev" {
		return v
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi != nil {
		mv := strings.TrimSpace(bi.Main.Version)
		if mv != "" && mv != "(devel)" {
			return mv
		}
	}
	if v == "" {
		return "dev"
	}
	return v
}

// EffectiveCommit returns the injected commit SHA or VCS revision from Go build info.
func EffectiveCommit() string {
	c := strings.TrimSpace(Commit)
	if c != "" && c != "none" {
		return c
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi != nil {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && strings.TrimSpace(s.Value) != "" {
				if len(s.Value) > 12 {
					return s.Value[:12]
				}
				return s.Value
			}
		}
	}
	if c == "" {
		return "none"
	}
	return c
}

// EffectiveBuildDate returns the injected build timestamp or VCS time from Go build info.
func EffectiveBuildDate() string {
	d := strings.TrimSpace(BuildDate)
	if d != "" && d != "unknown" {
		return d
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi != nil {
		for _, s := range bi.Settings {
			if s.Key == "vcs.time" && strings.TrimSpace(s.Value) != "" {
				return s.Value
			}
		}
	}
	if d == "" {
		return "unknown"
	}
	return d
}

// CLIVersionInfo describes the latest and minimum supported `lma` CLI version.
type CLIVersionInfo struct {
	Latest       string `json:"latest"`
	MinSupported string `json:"min_supported,omitempty"`
	InstallCmd   string `json:"install_cmd"`
	ReleasesURL  string `json:"releases_url"`
}

// InfoResponse is returned by GET /v1/info/version.
type InfoResponse struct {
	Server          string         `json:"server"`
	Commit          string         `json:"commit,omitempty"`
	BuildDate       string         `json:"build_date,omitempty"`
	ProtocolVersion int            `json:"protocol_version"`
	CLI             CLIVersionInfo `json:"cli"`
}

// InstallCommand returns the `go install` command for targetVersion (or @latest).
func InstallCommand(targetVersion string) string {
	v := strings.TrimSpace(targetVersion)
	if v == "" || v == "dev" || strings.HasPrefix(v, "(devel)") {
		return fmt.Sprintf("go install %s@latest", ModulePath)
	}
	if !strings.HasPrefix(v, "v") && isSemverLike(v) {
		v = "v" + v
	}
	return fmt.Sprintf("go install %s@%s", ModulePath, v)
}

// CurrentInfo builds the live version payload for the running server container.
func CurrentInfo() InfoResponse {
	v := EffectiveVersion()
	return InfoResponse{
		Server:          v,
		Commit:          EffectiveCommit(),
		BuildDate:       EffectiveBuildDate(),
		ProtocolVersion: tunnel.ProtocolVersion,
		CLI: CLIVersionInfo{
			Latest:       v,
			MinSupported: strings.TrimSpace(MinCLIVersion),
			InstallCmd:   InstallCommand(v),
			ReleasesURL:  ReleasesURL,
		},
	}
}

// Handler serves GET /v1/info/version.
func Handler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(CurrentInfo())
}

// UpdateCheckResult summarizes how a local `lma` binary compares against a
// running LMA server's /v1/info/version response.
type UpdateCheckResult struct {
	Current         string
	Latest          string
	MinSupported    string
	ServerVersion   string
	UpdateAvailable bool
	UpdateRequired  bool
	InstallCmd      string
	ReleasesURL     string
}

// CheckForUpdate queries <serverURL>/v1/info/version with a short timeout and
// compares currentVersion against the server's advertised tag version.
func CheckForUpdate(ctx context.Context, httpClient *http.Client, serverURL, currentVersion string) (*UpdateCheckResult, error) {
	base := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if base == "" {
		return nil, fmt.Errorf("empty server URL")
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/v1/info/version", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", fmt.Sprintf("lma/%s (%s/%s)", currentVersion, runtime.GOOS, runtime.GOARCH))

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("version check returned HTTP %d", resp.StatusCode)
	}
	var info InfoResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&info); err != nil {
		return nil, fmt.Errorf("decode version info: %w", err)
	}

	latest := strings.TrimSpace(info.CLI.Latest)
	if latest == "" {
		latest = strings.TrimSpace(info.Server)
	}
	installCmd := strings.TrimSpace(info.CLI.InstallCmd)
	if installCmd == "" {
		installCmd = InstallCommand(latest)
	}
	relURL := strings.TrimSpace(info.CLI.ReleasesURL)
	if relURL == "" {
		relURL = ReleasesURL
	}

	res := &UpdateCheckResult{
		Current:       currentVersion,
		Latest:        latest,
		MinSupported:  strings.TrimSpace(info.CLI.MinSupported),
		ServerVersion: strings.TrimSpace(info.Server),
		InstallCmd:    installCmd,
		ReleasesURL:   relURL,
	}

	// Only report updates when both current and latest are real semver tags.
	if isSemverLike(currentVersion) && isSemverLike(latest) {
		if CompareSemver(currentVersion, latest) < 0 {
			res.UpdateAvailable = true
		}
		if res.MinSupported != "" && isSemverLike(res.MinSupported) && CompareSemver(currentVersion, res.MinSupported) < 0 {
			res.UpdateRequired = true
			res.UpdateAvailable = true
		}
	}
	return res, nil
}

func isSemverLike(v string) bool {
	s := strings.TrimPrefix(strings.TrimSpace(v), "v")
	if s == "" {
		return false
	}
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	for _, p := range parts {
		if _, err := strconv.Atoi(p); err != nil {
			return false
		}
	}
	return true
}

// CompareSemver compares two semver strings (with or without leading "v").
// Returns -1 if a < b, 0 if a == b, and 1 if a > b.
func CompareSemver(a, b string) int {
	pa, preA := parseSemver(a)
	pb, preB := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	// Release > prerelease (e.g. v1.0.0 > v1.0.0-rc1).
	if preA == preB {
		return 0
	}
	if preA == "" {
		return 1
	}
	if preB == "" {
		return -1
	}
	return strings.Compare(preA, preB)
}

func parseSemver(raw string) ([3]int, string) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	var out [3]int
	parts := strings.Split(s, ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out, pre
}
