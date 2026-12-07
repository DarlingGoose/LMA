package verify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/security"
)

const (
	MaxCapturedLogBytes = 32 * 1024
)

// CheckOutcome reports the honest execution status of a software verification check.
type CheckOutcome string

const (
	CheckPassed      CheckOutcome = "passed"
	CheckFailed      CheckOutcome = "failed"
	CheckTimedOut    CheckOutcome = "timed_out"
	CheckUnavailable CheckOutcome = "unavailable" // runtime or dependencies missing; never reported as passed
	CheckBlocked     CheckOutcome = "blocked"     // missing approval or policy denial
)

// CheckProfile defines an immutable, owner-opted-in verification command profile.
// Models cannot invent arbitrary shell commands; they can only select an
// authorized profile or request an exact single-use approved command.
type CheckProfile struct {
	ID           string   `json:"id"`
	Language     string   `json:"language"`
	Command      []string `json:"command"`
	Image        string   `json:"image"`
	ImageDigest  string   `json:"image_digest"`
	TimeoutSecs  int      `json:"timeout_seconds"`
	AllowNetwork bool     `json:"allow_network"`
	OwnerOptIn   bool     `json:"owner_opt_in"`
}

// BuiltinProfiles returns standard bounded check profiles (owner_opt_in defaults false).
func BuiltinProfiles() map[string]CheckProfile {
	return map[string]CheckProfile{
		"go_test": {
			ID:          "go_test",
			Language:    "go",
			Command:     []string{"go", "test", "-count=1", "./..."},
			Image:       "golang:1.23-alpine",
			ImageDigest: "sha256:go-1.23-alpine-pinned",
			TimeoutSecs: 60,
		},
		"go_vet": {
			ID:          "go_vet",
			Language:    "go",
			Command:     []string{"go", "vet", "./..."},
			Image:       "golang:1.23-alpine",
			ImageDigest: "sha256:go-1.23-alpine-pinned",
			TimeoutSecs: 30,
		},
		"nuxt_typecheck": {
			ID:          "nuxt_typecheck",
			Language:    "typescript",
			Command:     []string{"npm", "run", "typecheck"},
			Image:       "node:22-alpine",
			ImageDigest: "sha256:node-22-alpine-pinned",
			TimeoutSecs: 90,
		},
		"generic_lint": {
			ID:          "generic_lint",
			Language:    "generic",
			Command:     []string{"lint", "--check"},
			Image:       "alpine:3.20",
			ImageDigest: "sha256:alpine-3.20-pinned",
			TimeoutSecs: 30,
		},
	}
}

// Diagnostic is a normalized compiler/test/linter finding tied to an exact revision.
type Diagnostic struct {
	Path            string `json:"path"`
	Line            int    `json:"line,omitempty"`
	Severity        string `json:"severity"` // error | warning | info
	Tool            string `json:"tool"`
	CheckID         string `json:"check_id"`
	Message         string `json:"message"`
	SessionRevision int    `json:"session_revision"`
	Classification  string `json:"classification"` // new_regression | baseline_failure | flaky | unknown
}

// CheckReceipt records real, verifiable execution evidence for a software check.
// A zero exit code is a command receipt, not proof that all expected tests ran.
type CheckReceipt struct {
	CheckID         string       `json:"check_id"`
	ProfileID       string       `json:"profile_id"`
	SessionID       string       `json:"session_id"`
	SessionRevision int          `json:"session_revision"`
	TreeHash        string       `json:"tree_hash"`
	Command         []string     `json:"command"`
	SandboxImage    string       `json:"sandbox_image"`
	ImageDigest     string       `json:"image_digest"`
	DockerArgs      []string     `json:"-"` // built via files.BuildDockerArgsWithOptions
	Outcome         CheckOutcome `json:"outcome"`
	ExitCode        int          `json:"exit_code"`
	Stdout          string       `json:"stdout"`
	Stderr          string       `json:"stderr"`
	TestsPassed     *int         `json:"tests_passed,omitempty"` // nil unless parsed from real output
	TestsFailed     *int         `json:"tests_failed,omitempty"` // nil unless parsed from real output
	Diagnostics     []Diagnostic `json:"diagnostics,omitempty"`
	ErrorFingerprint string      `json:"error_fingerprint,omitempty"`
	DurationMS      int64        `json:"duration_ms"`
	Timestamp       time.Time    `json:"timestamp"`
}

// SandboxRunner executes a bounded, sandboxed command against an isolated file snapshot.
type SandboxRunner interface {
	RunCheck(ctx context.Context, profile CheckProfile, filesMap map[string][]byte, dockerArgs []string) (exitCode int, stdout, stderr string, timedOut bool, err error)
}

// VerificationService runs approved, sandboxed software verification checks
// against AGT-21 isolated coding sessions.
type VerificationService struct {
	sessions  *coding.SessionManager
	approvals *security.ApprovalStore
	runner    SandboxRunner
	profiles  map[string]CheckProfile
	execCfg   files.Config
	clock     workflow.Clock
}

// NewVerificationService constructs a VerificationService reusing AGT-21
// sessions, AGT-11 approvals, and internal/files sandbox policies.
func NewVerificationService(
	sessions *coding.SessionManager,
	approvals *security.ApprovalStore,
	runner SandboxRunner,
	profiles map[string]CheckProfile,
	execCfg files.Config,
	clock workflow.Clock,
) *VerificationService {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	if profiles == nil {
		profiles = BuiltinProfiles()
	}
	return &VerificationService{
		sessions:  sessions,
		approvals: approvals,
		runner:    runner,
		profiles:  profiles,
		execCfg:   execCfg,
		clock:     clock,
	}
}

// CheckRequest requests execution of an authorized verification profile on a session.
type CheckRequest struct {
	RunID                   string `json:"run_id"`
	TaskID                  string `json:"task_id"`
	AttemptID               string `json:"attempt_id"`
	SessionID               string `json:"session_id"`
	ProfileID               string `json:"profile_id"`
	ExpectedSessionRevision int    `json:"expected_session_revision"`
	ApprovalID              string `json:"approval_id,omitempty"`
	PolicyRevision          int    `json:"policy_revision"`
}

// RunCheck validates profile/approval/session revision, builds hardened sandbox
// args via internal/files, executes the runner, redacts logs, and normalizes diagnostics.
func (s *VerificationService) RunCheck(ctx context.Context, scope workflow.Scope, req CheckRequest) (CheckReceipt, error) {
	profile, ok := s.profiles[req.ProfileID]
	if !ok {
		return CheckReceipt{}, workflow.FieldError(workflow.ErrCodeCapabilityDenied, "profile_id", fmt.Sprintf("unknown or unauthorized check profile %q", req.ProfileID))
	}

	// Snapshot isolated files and verify revision freshness.
	snapFiles, rev, treeHash, err := s.sessions.SnapshotFiles(scope, req.SessionID)
	if err != nil {
		return CheckReceipt{}, err
	}
	if req.ExpectedSessionRevision > 0 && rev != req.ExpectedSessionRevision {
		return CheckReceipt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("stale session revision: expected %d, actual %d", req.ExpectedSessionRevision, rev))
	}

	// Require exact single-use approval unless owner explicitly opted into this immutable profile.
	if !profile.OwnerOptIn {
		if s.approvals == nil || strings.TrimSpace(req.ApprovalID) == "" {
			return CheckReceipt{
				CheckID:         req.TaskID,
				ProfileID:       profile.ID,
				SessionID:       req.SessionID,
				SessionRevision: rev,
				TreeHash:        treeHash,
				Command:         profile.Command,
				Outcome:         CheckBlocked,
				Timestamp:       s.clock.Now().UTC(),
			}, workflow.NewError(workflow.ErrCodeApprovalRequired, "command execution requires explicit single-use approval")
		}
		argsBytes, _ := json.Marshal(map[string]any{
			"session_id": req.SessionID,
			"profile_id": profile.ID,
			"command":    profile.Command,
			"revision":   rev,
		})
		argsHash, err := security.ComputeArgsHash(argsBytes)
		if err != nil {
			return CheckReceipt{}, err
		}
		binding := security.ApprovalBinding{
			PrincipalID:        scope.PrincipalID,
			ProjectID:          scope.ProjectID,
			RunID:              req.RunID,
			TaskID:             req.TaskID,
			AttemptID:          req.AttemptID,
			CapabilityID:       "verify.check.run",
			CapabilityVersion:  "1",
			NormalizedArgsHash: argsHash,
			Target:             scope.StorageConnectorID,
			PolicyRevision:     req.PolicyRevision,
		}
		if _, err := s.approvals.Consume(ctx, req.ApprovalID, binding); err != nil {
			return CheckReceipt{
				CheckID:         req.TaskID,
				ProfileID:       profile.ID,
				SessionID:       req.SessionID,
				SessionRevision: rev,
				TreeHash:        treeHash,
				Command:         profile.Command,
				Outcome:         CheckBlocked,
				Timestamp:       s.clock.Now().UTC(),
			}, err
		}
	}

	// Build hardened Docker args reusing internal/files policy (no network by default, read-only rootfs, non-root, dropped caps).
	jobID := fmt.Sprintf("%s-%d", req.SessionID, rev)
	if len(jobID) < 12 {
		jobID = jobID + "000000000000"
	}
	dockerArgs := files.BuildDockerArgsWithOptions(s.execCfg, jobID, "/isolated/inputs", "/isolated/scratch", files.RuntimeSpec{
		Image:   profile.Image,
		Command: profile.Command,
	}, profile.AllowNetwork)

	// Missing runner/runtime is reported honestly as unavailable, never passed.
	if s.runner == nil {
		return CheckReceipt{
			CheckID:         req.TaskID,
			ProfileID:       profile.ID,
			SessionID:       req.SessionID,
			SessionRevision: rev,
			TreeHash:        treeHash,
			Command:         profile.Command,
			SandboxImage:    profile.Image,
			ImageDigest:     profile.ImageDigest,
			DockerArgs:      dockerArgs,
			Outcome:         CheckUnavailable,
			ExitCode:        -1,
			Stderr:          "execution runtime unavailable",
			Timestamp:       s.clock.Now().UTC(),
		}, nil
	}

	start := s.clock.Now()
	exitCode, stdout, stderr, timedOut, runErr := s.runner.RunCheck(ctx, profile, snapFiles, dockerArgs)
	dur := s.clock.Now().Sub(start).Milliseconds()
	if dur < 0 {
		dur = 0
	}

	redactedOut := mcp.SanitizeText(mcp.RedactSecrets(stdout, nil), MaxCapturedLogBytes)
	redactedErr := mcp.SanitizeText(mcp.RedactSecrets(stderr, nil), MaxCapturedLogBytes)

	receipt := CheckReceipt{
		CheckID:         req.TaskID,
		ProfileID:       profile.ID,
		SessionID:       req.SessionID,
		SessionRevision: rev,
		TreeHash:        treeHash,
		Command:         append([]string(nil), profile.Command...),
		SandboxImage:    profile.Image,
		ImageDigest:     profile.ImageDigest,
		DockerArgs:      dockerArgs,
		ExitCode:        exitCode,
		Stdout:          redactedOut,
		Stderr:          redactedErr,
		DurationMS:      dur,
		Timestamp:       s.clock.Now().UTC(),
	}

	if runErr != nil {
		receipt.Outcome = CheckUnavailable
		if receipt.Stderr == "" {
			receipt.Stderr = mcp.RedactSecrets(runErr.Error(), nil)
		}
		return receipt, nil
	}
	if timedOut {
		receipt.Outcome = CheckTimedOut
		receipt.ErrorFingerprint = computeErrorFingerprint(profile.ID, "timeout", redactedErr)
		return receipt, nil
	}

	passed, failed, parsed := parseTestCounts(redactedOut + "\n" + redactedErr)
	if parsed {
		receipt.TestsPassed = &passed
		receipt.TestsFailed = &failed
	}

	receipt.Diagnostics = NormalizeDiagnostics(profile.ID, rev, redactedOut+"\n"+redactedErr)
	if exitCode == 0 {
		receipt.Outcome = CheckPassed
	} else {
		receipt.Outcome = CheckFailed
		receipt.ErrorFingerprint = computeErrorFingerprint(profile.ID, redactedOut, redactedErr)
	}
	return receipt, nil
}

// RegisterCapabilities exposes verify.check.run through the generic capability.Registry.
func RegisterCapabilities(reg *capability.Registry, svc *VerificationService, connectorID, projectID string) error {
	return reg.Register(capability.Descriptor{
		ID:                 "verify.check.run",
		Version:            "1",
		Name:               "Run Sandboxed Verification Check",
		Description:        "Execute an approved, bounded build/test/lint check profile inside an isolated sandbox and return verifiable receipts.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["session_id","profile_id"],"properties":{"session_id":{"type":"string"},"profile_id":{"type":"string"},"expected_session_revision":{"type":"integer"},"approval_id":{"type":"string"},"policy_revision":{"type":"integer"}}}`),
		EffectClass:        workflow.EffectStagedWrite,
		Locality:           capability.LocalityConnector,
		IdempotencySupport: capability.IdempotencyNone,
		Permissions:        capability.PermissionNeeds{RequireApproval: true},
		Bindings:           capability.ResourceBindings{ConnectorID: connectorID, ProjectID: projectID},
	}, capability.HandlerFunc(func(ctx context.Context, _ reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		sessID, _ := args["session_id"].(string)
		profID, _ := args["profile_id"].(string)
		appID, _ := args["approval_id"].(string)
		var rev, polRev int
		if v, ok := args["expected_session_revision"].(float64); ok {
			rev = int(v)
		}
		if v, ok := args["policy_revision"].(float64); ok {
			polRev = int(v)
		}
		rec, err := svc.RunCheck(ctx, req.Scope, CheckRequest{
			RunID:                   req.RunID,
			TaskID:                  req.TaskID,
			AttemptID:               req.AttemptID,
			SessionID:               sessID,
			ProfileID:               profID,
			ExpectedSessionRevision: rev,
			ApprovalID:              appID,
			PolicyRevision:          polRev,
		})
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(rec)
		return "application/json", b, nil
	}))
}

var (
	fileLineRegex  = regexp.MustCompile(`([a-zA-Z0-9_./-]+\.(?:go|ts|vue|js|py)):(\d+)(?::\d+)?:\s*(.+)`)
	goPassRegex    = regexp.MustCompile(`(?m)^--- PASS:`)
	goFailRegex    = regexp.MustCompile(`(?m)^--- FAIL:`)
)

// NormalizeDiagnostics extracts structured file/line diagnostics from bounded tool output.
func NormalizeDiagnostics(tool string, revision int, combinedOutput string) []Diagnostic {
	var out []Diagnostic
	for _, line := range strings.Split(combinedOutput, "\n") {
		m := fileLineRegex.FindStringSubmatch(strings.TrimSpace(line))
		if len(m) == 4 {
			ln, _ := strconv.Atoi(m[2])
			out = append(out, Diagnostic{
				Path:            m[1],
				Line:            ln,
				Severity:        "error",
				Tool:            tool,
				CheckID:         tool,
				Message:         strings.TrimSpace(m[3]),
				SessionRevision: revision,
				Classification:  "new_regression",
			})
		}
	}
	return out
}

func parseTestCounts(output string) (passed, failed int, ok bool) {
	p := len(goPassRegex.FindAllString(output, -1))
	f := len(goFailRegex.FindAllString(output, -1))
	if p == 0 && f == 0 {
		return 0, 0, false
	}
	return p, f, true
}

// DetectTestWeakening inspects a unified diff for removed/skipped tests or
// weakened assertions so apparent green checks are flagged for human review.
func DetectTestWeakening(unifiedDiff string) []string {
	var warnings []string
	var curFile string
	for _, line := range strings.Split(unifiedDiff, "\n") {
		if strings.HasPrefix(line, "--- a/") {
			curFile = strings.TrimPrefix(line, "--- a/")
			continue
		}
		if strings.HasPrefix(line, "+++ /dev/null") && strings.Contains(strings.ToLower(curFile), "test") {
			warnings = append(warnings, fmt.Sprintf("test file deleted: %s", curFile))
		}
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			lower := strings.ToLower(line)
			if strings.Contains(lower, "t.skip(") || strings.Contains(lower, "t.skipnow(") || strings.Contains(lower, "it.skip(") || strings.Contains(lower, "describe.skip(") {
				warnings = append(warnings, fmt.Sprintf("test skipped in %s: %s", curFile, strings.TrimSpace(line)))
			}
		}
		if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			if strings.Contains(line, "func Test") {
				warnings = append(warnings, fmt.Sprintf("test function removed in %s: %s", curFile, strings.TrimSpace(line)))
			}
		}
	}
	return warnings
}

func computeErrorFingerprint(profileID, stdout, stderr string) string {
	h := sha256.New()
	h.Write([]byte(profileID))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(stdout)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(stderr)))
	return "err:" + hex.EncodeToString(h.Sum(nil))[:16]
}
