package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrExecutionDisabled    = errors.New("execution is disabled by file connector policy (execute_mode=none)")
	ErrApprovalRequired     = errors.New("explicit per-run approval token is required before execution")
	ErrRuntimeUnavailable   = errors.New("configured execution runtime is unavailable or cannot enforce limits")
)

type ExecuteRequest struct {
	ApprovalToken string   `json:"approval_token"`
	Image         string   `json:"image"`
	Command       []string `json:"command"`
	InputFiles    []string `json:"input_files"`
	Actor         ActorContext `json:"actor"`
}

type ExecuteResult struct {
	JobID      string `json:"job_id"`
	Runtime    string `json:"runtime"`
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// BuildDockerArgs builds a hardened, fail-closed Docker invocation with no host
// directory mount, no Docker socket, no network by default, dropped capabilities,
// read-only rootfs, non-root user, and strict CPU/memory/PID limits.
func BuildDockerArgs(cfg Config, jobID, inputDir, scratchDir, image string, command []string) []string {
	lim := cfg.ExecLimits
	if lim.MemoryMB <= 0 {
		lim.MemoryMB = 256
	}
	if lim.CPUMillicores <= 0 {
		lim.CPUMillicores = 500
	}
	if lim.PIDsLimit <= 0 {
		lim.PIDsLimit = 64
	}
	networkMode := "none"
	if lim.AllowNetwork {
		networkMode = "bridge"
	}
	cpus := fmt.Sprintf("%.2f", float64(lim.CPUMillicores)/1000.0)
	args := []string{
		"run",
		"--rm",
		"--name", "lma-exec-" + jobID[:12],
		"--network=" + networkMode,
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
		"--user=65534:65534",
		"--pids-limit", fmt.Sprintf("%d", lim.PIDsLimit),
		"--memory", fmt.Sprintf("%dm", lim.MemoryMB),
		"--memory-swap", fmt.Sprintf("%dm", lim.MemoryMB),
		"--cpus", cpus,
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=32m",
		"-v", inputDir + ":/inputs:ro",
		"-v", scratchDir + ":/scratch:rw",
		"-w", "/scratch",
		image,
	}
	args = append(args, command...)
	return args
}

// BuildKubernetesJobSpec generates a Restricted Pod Security Standard batch/v1 Job
// in a dedicated namespace with dropped capabilities, read-only rootfs, non-root user,
// RuntimeDefault seccomp, disabled service account token mount, and strict resource limits.
func BuildKubernetesJobSpec(cfg Config, jobID, image string, command []string) map[string]any {
	lim := cfg.ExecLimits
	if lim.TimeoutSeconds <= 0 {
		lim.TimeoutSeconds = 30
	}
	if lim.MemoryMB <= 0 {
		lim.MemoryMB = 256
	}
	if lim.CPUMillicores <= 0 {
		lim.CPUMillicores = 500
	}
	ns := strings.TrimSpace(cfg.KubeNamespace)
	if ns == "" {
		ns = "lma-sandbox"
	}
	return map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata": map[string]any{
			"name":      "lma-exec-" + jobID[:12],
			"namespace": ns,
		},
		"spec": map[string]any{
			"backoffLimit":          0,
			"activeDeadlineSeconds": lim.TimeoutSeconds,
			"template": map[string]any{
				"spec": map[string]any{
					"restartPolicy":                "Never",
					"automountServiceAccountToken": false,
					"securityContext": map[string]any{
						"runAsNonRoot": true,
						"runAsUser":    65534,
						"runAsGroup":   65534,
						"seccompProfile": map[string]any{
							"type": "RuntimeDefault",
						},
					},
					"containers": []map[string]any{
						{
							"name":    "runner",
							"image":   image,
							"command": command,
							"securityContext": map[string]any{
								"allowPrivilegeEscalation": false,
								"readOnlyRootFilesystem":   true,
								"capabilities": map[string]any{
									"drop": []string{"ALL"},
								},
							},
							"resources": map[string]any{
								"limits": map[string]any{
									"cpu":               fmt.Sprintf("%dm", lim.CPUMillicores),
									"memory":            fmt.Sprintf("%dMi", lim.MemoryMB),
									"ephemeral-storage": "64Mi",
								},
							},
							"volumeMounts": []map[string]any{
								{"name": "scratch", "mountPath": "/scratch"},
							},
						},
					},
					"volumes": []map[string]any{
						{"name": "scratch", "emptyDir": map[string]any{"sizeLimit": "64Mi"}},
					},
				},
			},
		},
	}
}

// Execute runs an individually approved workload on a copied subset of sandboxed inputs.
func (s *Sandbox) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error) {
	mode := strings.ToLower(strings.TrimSpace(s.cfg.ExecuteMode))
	if mode == "" || mode == "none" {
		_ = s.audit.Record(AuditEntry{ActorUserID: req.Actor.UserID, ConnectorID: req.Actor.ConnectorID, Operation: "execute", Outcome: "deny", Error: ErrExecutionDisabled.Error()})
		return ExecuteResult{}, ErrExecutionDisabled
	}
	if strings.TrimSpace(req.ApprovalToken) == "" {
		_ = s.audit.Record(AuditEntry{ActorUserID: req.Actor.UserID, ConnectorID: req.Actor.ConnectorID, Operation: "execute", Outcome: "deny", Error: ErrApprovalRequired.Error()})
		return ExecuteResult{}, ErrApprovalRequired
	}
	if strings.TrimSpace(req.Image) == "" || len(req.Command) == 0 {
		return ExecuteResult{}, errors.New("image and command are required")
	}

	jobID := uuid.NewString()

	// Stage ONLY a read-only copy of explicitly approved input files; never mount RootDir!
	stageBase, err := os.MkdirTemp("", "lma-stage-*")
	if err != nil {
		return ExecuteResult{}, err
	}
	defer os.RemoveAll(stageBase)

	inputDir := filepath.Join(stageBase, "inputs")
	scratchDir := filepath.Join(stageBase, "scratch")
	if err := os.MkdirAll(inputDir, 0o700); err != nil {
		return ExecuteResult{}, err
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return ExecuteResult{}, err
	}

	for _, rel := range req.InputFiles {
		data, entry, _, rerr := s.ReadBounded(req.Actor, rel, s.cfg.MaxFileBytes)
		if rerr != nil {
			return ExecuteResult{}, fmt.Errorf("stage input %q: %w", rel, rerr)
		}
		dst := filepath.Join(inputDir, filepath.Base(entry.Path))
		if werr := os.WriteFile(dst, data, 0o400); werr != nil {
			return ExecuteResult{}, werr
		}
	}

	// Fail-closed audit record BEFORE launching the container/job.
	if err := s.audit.Record(AuditEntry{
		ActorUserID:    req.Actor.UserID,
		ConnectorID:    req.Actor.ConnectorID,
		ConversationID: req.Actor.ConversationID,
		Operation:      "execute",
		SandboxJobID:   jobID,
		Outcome:        "allow",
	}); err != nil {
		return ExecuteResult{}, fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}

	timeout := time.Duration(s.cfg.ExecLimits.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	maxOut := s.cfg.ExecLimits.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = 64 << 10
	}

	switch mode {
	case "docker":
		if _, err := exec.LookPath("docker"); err != nil {
			return ExecuteResult{}, fmt.Errorf("%w: docker binary not found", ErrRuntimeUnavailable)
		}
		args := BuildDockerArgs(s.cfg, jobID, inputDir, scratchDir, req.Image, req.Command)
		cmd := exec.CommandContext(runCtx, "docker", args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &limitedWriter{w: &stdout, max: maxOut}
		cmd.Stderr = &limitedWriter{w: &stderr, max: maxOut}
		err := cmd.Run()
		exitCode := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}
		return ExecuteResult{
			JobID:      jobID,
			Runtime:    "docker",
			ExitCode:   exitCode,
			Stdout:     stdout.String(),
			Stderr:     stderr.String(),
			TimedOut:   errors.Is(runCtx.Err(), context.DeadlineExceeded),
			DurationMs: time.Since(start).Milliseconds(),
		}, nil

	case "kubernetes":
		if _, err := exec.LookPath("kubectl"); err != nil {
			return ExecuteResult{}, fmt.Errorf("%w: kubectl binary not found", ErrRuntimeUnavailable)
		}
		spec := BuildKubernetesJobSpec(s.cfg, jobID, req.Image, req.Command)
		specBytes, _ := json.Marshal(spec)
		cmd := exec.CommandContext(runCtx, "kubectl", "apply", "-f", "-")
		cmd.Stdin = bytes.NewReader(specBytes)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &limitedWriter{w: &stdout, max: maxOut}
		cmd.Stderr = &limitedWriter{w: &stderr, max: maxOut}
		err := cmd.Run()
		if err != nil {
			return ExecuteResult{JobID: jobID, Runtime: "kubernetes", ExitCode: 1, Stderr: stderr.String(), DurationMs: time.Since(start).Milliseconds()}, err
		}
		return ExecuteResult{
			JobID:      jobID,
			Runtime:    "kubernetes",
			ExitCode:   0,
			Stdout:     stdout.String(),
			DurationMs: time.Since(start).Milliseconds(),
		}, nil
	default:
		return ExecuteResult{}, ErrExecutionDisabled
	}
}

type limitedWriter struct {
	w   *bytes.Buffer
	max int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	rem := l.max - int64(l.w.Len())
	if rem <= 0 {
		return len(p), nil
	}
	if int64(len(p)) > rem {
		_, _ = l.w.Write(p[:rem])
		return len(p), nil
	}
	return l.w.Write(p)
}
