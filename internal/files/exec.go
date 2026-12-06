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
	ApprovalToken string       `json:"approval_token"`
	Runtime       string       `json:"runtime,omitempty"`       // "" | "go" | "python_uv"
	Image         string       `json:"image,omitempty"`
	Command       []string     `json:"command,omitempty"`
	Code          string       `json:"code,omitempty"`          // optional inline script/main.go staged in /scratch
	Packages      []string     `json:"packages,omitempty"`      // optional go get / uv --with packages (requires allow_network)
	AllowNetwork  bool         `json:"allow_network,omitempty"` // per-run opt-in; honored only if connector config also allows network
	InputFiles    []string     `json:"input_files,omitempty"`
	OutputDir     string       `json:"output_dir,omitempty"` // optional default save folder prefix for exported artifacts
	Actor         ActorContext `json:"actor"`
}

type ExecuteResult struct {
	JobID      string   `json:"job_id"`
	Runtime    string   `json:"runtime"`
	ExitCode   int      `json:"exit_code"`
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	SavedFiles []string `json:"saved_files,omitempty"`
	TimedOut   bool     `json:"timed_out,omitempty"`
	DurationMs int64    `json:"duration_ms"`
}

// BuildDockerArgs builds a hardened, fail-closed Docker invocation with no host
// directory mount, no Docker socket, no network by default, dropped capabilities,
// read-only rootfs, non-root user, and strict CPU/memory/PID limits.
func BuildDockerArgs(cfg Config, jobID, inputDir, scratchDir, image string, command []string) []string {
	return BuildDockerArgsWithOptions(cfg, jobID, inputDir, scratchDir, RuntimeSpec{
		Image:        image,
		Command:      command,
		TmpfsOptions: "/tmp:rw,noexec,nosuid,size=32m",
	}, cfg.ExecLimits.AllowNetwork)
}

func BuildDockerArgsWithOptions(cfg Config, jobID, inputDir, scratchDir string, spec RuntimeSpec, allowNetwork bool) []string {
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
	if allowNetwork && lim.AllowNetwork {
		networkMode = "bridge"
	}
	tmpfs := spec.TmpfsOptions
	if tmpfs == "" {
		tmpfs = "/tmp:rw,noexec,nosuid,size=32m"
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
		"--tmpfs", tmpfs,
		"-v", inputDir + ":/inputs:ro",
		"-v", scratchDir + ":/scratch:rw",
		"-w", "/scratch",
	}
	for k, v := range spec.Env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, spec.Image)
	args = append(args, spec.Command...)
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
	effectiveNetwork := req.AllowNetwork && s.cfg.ExecLimits.AllowNetwork
	spec, err := PrepareRuntimeSpec(req, effectiveNetwork)
	if err != nil {
		return ExecuteResult{}, err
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
	if err := os.MkdirAll(inputDir, 0o755); err != nil {
		return ExecuteResult{}, err
	}
	if err := os.Chmod(inputDir, 0o755); err != nil {
		return ExecuteResult{}, err
	}
	if err := os.MkdirAll(scratchDir, 0o777); err != nil {
		return ExecuteResult{}, err
	}
	if err := os.Chmod(scratchDir, 0o777); err != nil {
		return ExecuteResult{}, err
	}

	const (
		maxStagedTotalFiles = 100
		maxStagedTotalBytes = int64(32 << 20)
	)
	stagedCount := 0
	var stagedBytes int64
	stageSingleFile := func(entryPath string, data []byte) error {
		if stagedCount >= maxStagedTotalFiles || stagedBytes+int64(len(data)) > maxStagedTotalBytes {
			return nil
		}
		cleanRel, cerr := safeStageRelPath(entryPath)
		if cerr != nil {
			return cerr
		}
		dstIn := filepath.Join(inputDir, filepath.FromSlash(cleanRel))
		_ = os.MkdirAll(filepath.Dir(dstIn), 0o755)
		if werr := os.WriteFile(dstIn, data, 0o444); werr != nil {
			return werr
		}
		if strings.TrimSpace(req.Runtime) != "" {
			dstScratch := filepath.Join(scratchDir, filepath.FromSlash(cleanRel))
			_ = os.MkdirAll(filepath.Dir(dstScratch), 0o777)
			if werr := os.WriteFile(dstScratch, data, 0o644); werr != nil {
				return werr
			}
		}
		stagedCount++
		stagedBytes += int64(len(data))
		return nil
	}

	for _, rel := range req.InputFiles {
		data, entry, _, rerr := s.ReadBounded(req.Actor, rel, s.cfg.MaxFileBytes)
		if rerr == nil {
			if serr := stageSingleFile(entry.Path, data); serr != nil {
				return ExecuteResult{}, serr
			}
			continue
		}
		entries, _, lerr := s.List(req.Actor, ListOptions{Dir: rel, Limit: maxStagedTotalFiles})
		if lerr != nil || len(entries) == 0 {
			return ExecuteResult{}, fmt.Errorf("stage input %q: %w", rel, rerr)
		}
		stagedFromDir := 0
		for _, ent := range entries {
			if ent.IsDir {
				continue
			}
			if stagedCount >= maxStagedTotalFiles || stagedBytes >= maxStagedTotalBytes {
				break
			}
			fdata, fentry, _, ferr := s.ReadBounded(req.Actor, ent.Path, s.cfg.MaxFileBytes)
			if ferr != nil {
				continue
			}
			if serr := stageSingleFile(fentry.Path, fdata); serr != nil {
				return ExecuteResult{}, serr
			}
			stagedFromDir++
		}
		if stagedFromDir == 0 {
			return ExecuteResult{}, fmt.Errorf("stage input %q: %w", rel, rerr)
		}
	}
	for name, content := range spec.InlineFiles {
		cleanRel, cerr := safeStageRelPath(name)
		if cerr != nil {
			return ExecuteResult{}, cerr
		}
		dst := filepath.Join(scratchDir, filepath.FromSlash(cleanRel))
		if werr := os.WriteFile(dst, []byte(content), 0o644); werr != nil {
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
		beforeScratch := snapshotScratchFiles(scratchDir)
		args := BuildDockerArgsWithOptions(s.cfg, jobID, inputDir, scratchDir, spec, effectiveNetwork)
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
		var savedFiles []string
		if s.cfg.AllowWrite {
			savedFiles = s.collectScratchArtifacts(req.Actor, jobID, scratchDir, req.OutputDir, beforeScratch)
		}
		return ExecuteResult{
			JobID:      jobID,
			Runtime:    "docker",
			ExitCode:   exitCode,
			Stdout:     stdout.String(),
			Stderr:     stderr.String(),
			SavedFiles: savedFiles,
			TimedOut:   errors.Is(runCtx.Err(), context.DeadlineExceeded),
			DurationMs: time.Since(start).Milliseconds(),
		}, nil

	case "kubernetes":
		if _, err := exec.LookPath("kubectl"); err != nil {
			return ExecuteResult{}, fmt.Errorf("%w: kubectl binary not found", ErrRuntimeUnavailable)
		}
		k8sSpec := BuildKubernetesJobSpec(s.cfg, jobID, spec.Image, spec.Command)
		specBytes, _ := json.Marshal(k8sSpec)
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

func snapshotScratchFiles(scratchDir string) map[string]bool {
	out := make(map[string]bool)
	_ = filepath.WalkDir(scratchDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, rerr := filepath.Rel(scratchDir, p); rerr == nil {
			out[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	return out
}

func isExportableArtifactExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg", ".pdf", ".csv", ".json", ".html", ".txt", ".md":
		return true
	default:
		return false
	}
}

func (s *Sandbox) collectScratchArtifacts(actor ActorContext, jobID, scratchDir, outputDir string, before map[string]bool) []string {
	const (
		maxExportFiles = 10
		maxExportBytes = int64(10 << 20) // 10 MiB per artifact
	)
	shortID := jobID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	baseOut := strings.Trim(strings.TrimSpace(outputDir), "/")
	if baseOut != "" && baseOut != "." {
		if clean, err := SanitizeRelPath(baseOut); err == nil {
			baseOut = clean
		} else {
			baseOut = ""
		}
	} else {
		baseOut = ""
	}
	destPrefix := "sandbox-outputs/" + shortID
	if baseOut != "" {
		destPrefix = baseOut + "/" + shortID
		if s.multiMount && len(s.mounts) > 0 {
			hasMountPrefix := false
			for i := range s.mounts {
				lbl := s.mounts[i].label
				if baseOut == lbl || strings.HasPrefix(baseOut, lbl+"/") {
					hasMountPrefix = true
					break
				}
			}
			if !hasMountPrefix {
				destPrefix = s.mounts[0].label + "/" + destPrefix
			}
		}
	} else if s.multiMount && len(s.mounts) > 0 {
		destPrefix = s.mounts[0].label + "/" + destPrefix
	}
	var saved []string
	_ = filepath.WalkDir(scratchDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(saved) >= maxExportFiles {
			return nil
		}
		if d.IsDir() {
			if p != scratchDir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, rerr := filepath.Rel(scratchDir, p)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if before[relSlash] {
			return nil
		}
		if !isExportableArtifactExt(d.Name()) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() <= 0 || info.Size() > maxExportBytes {
			return nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil || len(raw) == 0 {
			return nil
		}
		entry, uerr := s.Upload(actor, destPrefix+"/"+relSlash, int64(len(raw)), bytes.NewReader(raw))
		if uerr != nil {
			return nil
		}
		saved = append(saved, entry.Path)
		return nil
	})
	return saved
}
