# OpenCode Remote Coding Workspace (`lma opencode`)

LMA lets a signed-in owner expose one explicitly chosen local Git repository to an isolated OpenCode coding session from the regular Chat view. Open **Code** beside the chat controls to select a coding device and session, then talk to the assistant in the usual conversation. Repository access, diff application, and command execution are separate, owner-only capabilities (`coding.workspace`) — shared connectors and external apps receive **no** coding workspace access by default.

## 1. Setup & Connect

```sh
# 1. Sign in with the LMA CLI (once per machine)
lma auth login

# 2. Configure an explicit repository and isolation mode (default: execute=none)
lma opencode setup --repo /absolute/path/to/my-repo --execute docker

# 3. Inspect effective policy
lma opencode status

# 4. Connect the coding workspace over LMA's outbound TLS tunnel
lma opencode connect
```

- `repo_path` must be an explicit absolute path; LMA **never** infers a repository from your current working directory.
- Settings are stored in `~/.config/lma/opencode.yaml` (`0600`) with strict schema validation (`KnownFields`). Tokens are never stored in `opencode.yaml`.

## 2. How Repository Isolation & Diffs Work

- LMA opens the repository via Go's race-resistant `os.OpenRoot`, blocking symlinks escaping the repo, `..` traversal, `.git/`, `.gitmodules`, and `.env*` files.
- Each coding session stages proposed edits as reviewable diffs (`OldContent` vs `NewContent`). Nothing touches your repository until you explicitly click **Apply diff** in Chat's **Code** panel.
- Every read, diff apply, command request, approval decision, and execution is recorded in a fail-closed, SHA-256 hash-chained local audit log outside the repository.
- `git push` and credential publication are unconditionally denied.

## 3. How Docker & Kubernetes Isolation Works

Command execution is **disabled by default** (`execute_mode: none`). When you explicitly enable `--execute docker` (or `kubernetes`):

- Every command starts as `pending` and shows an **Allow once / Reject** prompt in Chat's **Code** panel with the exact command, arguments, working directory, network mode, and timeout.
- Approvals are **single-use** and bound to the exact `(session_id, command, args, policy_version)`. There is no persistent "allow always".
- Approved commands run inside an ephemeral container mounting **only** the session's isolated working directory — **never** your host home directory, SSH agent, cloud credentials, or Docker socket:
  ```
  docker run --rm \
    --network=none \
    --read-only \
    --cap-drop=ALL \
    --security-opt=no-new-privileges:true \
    --user=65534:65534 \
    --pids-limit 64 \
    --memory 512m \
    --cpus 1.00 \
    --tmpfs /tmp:rw,noexec,nosuid,size=32m \
    -v <session-worktree>:/inputs:ro \
    -v <session-worktree>:/scratch:rw \
    -w /scratch \
    <image> <command...>
  ```

## 4. Using LMA Models Inside OpenCode

LMA exposes an authenticated OpenAI-compatible endpoint at `POST /v1/openai/v1/chat/completions` (`model`, `connector_id`, `messages`) that honors your connector/model grants and returns `lma_route` (`connector_id`, `device_name`, `model`) so you can use your local Ollama models from OpenCode while keeping LMA's routing and capacity policies intact.
