# Sandboxed File Connector & Isolated Execution Threat Model

This document analyzes the security boundaries for LMA's sandboxed local file connector (`internal/files/`, `cmd/files.go`) and optional isolated execution (`execute_mode: docker|kubernetes`).

## Trust Boundaries

1. **Browser / Model / Remote API Pod** (untrusted input): Can supply relative paths, filenames, search queries, upload byte streams, and tool arguments. Must NEVER supply raw host absolute paths or bypass CLI policy.
2. **API Server Authorization (`authz.Policy`)**: Enforces `files.read`, `files.write`, `files.delete`, `files.execute`, and `files.audit` before opening `StreamFile` (`0x05`) or `StreamExecute` (`0x06`).
3. **CLI File Sandbox (`internal/files/sandbox.go`)** (final authority): Re-validates every operation against `files.yaml` + env + flag policy, confines all filesystem access via `os.OpenRoot`, verifies MIME/extension and quotas, and writes tamper-evident local audit logs outside `root_dir`.
4. **Optional Execution Sandbox (`internal/files/exec.go`)**: Disabled by default (`execute_mode: none`). Requires explicit enablement AND a per-run approval token. Receives only a read-only copy of approved input files plus an isolated scratch volume.

## Threat Matrix & Mitigations

| Threat | Mitigation | Verification |
| --- | --- | --- |
| **Malicious filenames / path traversal** (`..`, `/etc/passwd`, NUL bytes, backslashes, drive prefixes) | `SanitizeRelPath` rejects all non-relative, traversal, control-char, and backslash paths on both API and CLI before any syscall. | `TestSandboxTraversalSymlinkHardlinkAndMIMESpoofing` |
| **Symlink swaps & traversal** | `os.OpenRoot` confines opens to the canonical root handle; `List` skips symlinks; `ReadBounded` rejects symlinks escaping root. | `TestSandboxTraversalSymlinkHardlinkAndMIMESpoofing` |
| **Hard-link / device / FIFO tricks** | `checkRegularNoHardLink` rejects non-regular files and Unix files with `Nlink > 1`. | `TestSandboxTraversalSymlinkHardlinkAndMIMESpoofing` |
| **Archive extraction escapes** | Archives are not auto-extracted inside the sandbox; archive types are excluded from `DefaultAllowedTypes`. | Default policy + `isAllowedMIME` |
| **MIME spoofing** (e.g., ELF binary renamed `.txt` or `.png`) | Both extension mapping and `http.DetectContentType` magic-byte inspection must agree and match `allowed_types`. | `TestSandboxTraversalSymlinkHardlinkAndMIMESpoofing` |
| **Concurrent quota races across pods** | `Sandbox` holds `quotaMu` and reserves worst-case `reservedBytes`/`reservedCount` before writing temp files, releasing on completion/error. | `TestSandboxConcurrentQuotasDisconnectedUploadAndAuditFailClosed` |
| **Disconnected upload leaving partial files** | Uploads stream to `.lma-upload-*.tmp` and commit via atomic `Rename` only after EOF, MIME verification, and audit persistence; errors remove the temp file. | `TestSandboxConcurrentQuotasDisconnectedUploadAndAuditFailClosed` |
| **Cross-user access & forged tool calls** | API checks `authz.Policy` per action; `lma_files__read` only accepts `file_id`/`name` explicitly attached to the current turn. | Live two-pod `TestSandboxedFilesTwoPodEndToEnd` |
| **Container escape / host mount / network exfiltration** | Execution disabled by default; stages copied inputs only (never `root_dir`, Docker socket, home, or credentials); Docker enforces `--network=none --read-only --cap-drop=ALL --security-opt=no-new-privileges:true --user=65534:65534 --pids-limit --memory --cpus`; K8s enforces Restricted PSS + `RuntimeDefault` seccomp + `automountServiceAccountToken: false`. | `TestExecutionDisabledByDefaultAndHardenedSpecs` |
| **Audit tampering / audit write failure** | `Config.Validate` rejects `audit_log_path` inside `root_dir`; SHA-256 hash-chained JSONL with `VerifyIntegrity()`; failed audit writes abort side-effectful `upload`, `rename`, `delete`, and `execute` operations (fail-closed). | `TestConfigPrecedenceValidationAndUserOnlySave`, `TestSandboxConcurrentQuotasDisconnectedUploadAndAuditFailClosed` |
| **Token leakage in `files.yaml`** | `files.yaml` uses strict `KnownFields(true)` decoding (rejecting `token`/`secret` keys), stores zero tokens, and saves with `0600` permissions; tokens stay in the profile-bound credentials store. | `TestConfigPrecedenceValidationAndUserOnlySave` |
