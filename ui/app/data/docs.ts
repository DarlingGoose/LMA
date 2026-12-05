export const GITHUB_REPO_URL = 'https://github.com/DarlingGoose/LMA'

export interface DocGuide {
  slug: string
  title: string
  summary: string
  category: 'Getting Started' | 'Connectors & Tools' | 'Privacy & Organization' | 'Sharing & Hosting'
  icon: string
  status: 'stub' | 'draft' | 'ready'
  readingTime: string
  plannedTopics: string[]
  markdown: string
  relatedSlugs?: string[]
}

export const DOC_CATEGORIES: Array<{
  id: DocGuide['category']
  description: string
  icon: string
}> = [
  {
    id: 'Getting Started',
    description: 'Set up your account, CLI, and first local Ollama connection.',
    icon: 'i-lucide-rocket',
  },
  {
    id: 'Connectors & Tools',
    description: 'Expose local MCP servers and sandboxed directories safely.',
    icon: 'i-lucide-wrench',
  },
  {
    id: 'Privacy & Organization',
    description: 'Keep data on your own device and organize chats by project.',
    icon: 'i-lucide-shield-check',
  },
  {
    id: 'Sharing & Hosting',
    description: 'Share models with others and self-host your own LMA stack.',
    icon: 'i-lucide-server',
  },
]

export const DOC_GUIDES: DocGuide[] = [
  {
    slug: 'getting-started',
    title: 'Quickstart & CLI Setup',
    summary: 'Sign in, install the lma CLI, approve your device, set a default model, and start chatting with your local Ollama models and files.',
    category: 'Getting Started',
    icon: 'i-lucide-rocket',
    status: 'ready',
    readingTime: '5 min read',
    plannedTopics: [
      'Bootstrapping the initial admin account or redeeming an invite link',
      'Enabling optional TOTP two-factor sign-in',
      'Installing the lma CLI binary or building from source',
      'Running lma auth login (desktop or headless --device) and approving in Devices',
      'Connecting Ollama and optional services with unified lma connect',
      'Setting a preferred connector and per-device default model',
      'Attaching files (text, PDF, vision images, audio) and enabling opt-in memory',
      'Quick troubleshooting for self-hosted URLs and local rebuilds',
    ],
    markdown: `## 1. Sign In or Redeem an Invite

New LMA servers default to **invite-only** registration:
- **Admin bootstrap**: Sign in with the admin account configured via \`LMA_BOOTSTRAP_ADMIN_USERNAME\` / \`LMA_BOOTSTRAP_ADMIN_PASSWORD\`, then create invite links in **Settings → Admin & Invites**.
- **Invited users**: Open the invite URL (\`/login?mode=register&invite=...\`) to create your account. You can optionally enable TOTP two-factor sign-in on your account.

## 2. Install the \`lma\` CLI

Download a prebuilt binary from [GitHub Releases](https://github.com/DarlingGoose/LMA/releases) (Linux, macOS, Windows — \`amd64\` and \`arm64\`) and verify \`SHA256SUMS\`, or install with Go 1.27+:

\`\`\`sh
# Install from GitHub
go install github.com/DarlingGoose/lma@latest

# Or install from a local git checkout
cd /path/to/lma
go install .
\`\`\`

## 3. Authenticate Your Device

\`\`\`sh
# Desktop / laptop with a local browser
lma auth login --server https://lma.darlinggoose.com

# Headless GPU server, SSH host, or Kubernetes pod (RFC 8628 device code)
lma auth login --device --server https://lma.darlinggoose.com
\`\`\`

Approve the prompt in your signed-in browser. Your device-scoped credential is saved locally with user-only \`0600\` permissions and bound strictly to that server origin.

## 4. Connect Ollama (and Optional Local Services)

\`lma connect\` opens a single outbound TLS WebSocket tunnel (no inbound firewall ports required). Only Ollama is enabled by default; optional capabilities auto-enable once configured:

\`\`\`sh
# Required: connect your local Ollama instance (127.0.0.1:11434)
lma connect

# Optional: expose one sandboxed local folder to chat (text, PDF, images, audio)
lma files setup --dir /absolute/path/to/your/folder
lma connect

# Optional: keep chats & memories encrypted on your own machine instead of hosted DB
lma data setup --encrypt
lma connect --data
\`\`\`

When connected, \`lma connect\` prints the active services (for example, \`services=[ollama files]\`).

## 5. Set Your Preferred Device & Default Model

1. Open **Devices** in the top navigation bar.
2. Click **Set preferred** on your primary machine so new chats route there first.
3. Click **Set default** next to your favorite installed model on each device — new chats and connector switches automatically pre-select it.

## 6. Personalize Chat, Attachments, & Memory

- **Attach files inline**: Click **Attach file** in the chat bar to slide up the inline attachment tray — upload directly or pick from your sandboxed folder. Text/code, PDFs (automatic bounded text extraction), vision images (\`png\`/\`jpeg\`/\`webp\`), and audio (\`wav\`/\`mp3\`/\`webm\`/\`ogg\`) are supported.
- **Cross-chat history**: On persisted chats, models can use \`lma_chat__search_history\` and \`lma_chat__read_conversation\` to look up earlier conversations in the same project.
- **Profile, themes, & memory**: In **Settings**, upload a profile picture, pick from 17 semantic themes, configure **Custom Instructions**, and optionally turn on **Long-Term Memory (Opt-in)** with an optional small local extraction model and auto-confirm toggle.

## Quick Troubleshooting

- **404 on \`/api/v1/auth/cli/authorize\`**: Pass \`--server https://lma.darlinggoose.com\` (or your dedicated API origin such as \`https://lma-api.example.com\`) to match your Ingress routing.
- **\`services=[ollama]\` missing \`files\`**: Run \`lma files setup --dir /abs/path\` first so \`~/.config/lma/files.yaml\` exists, then restart \`lma connect\`.
- **CLI seems outdated after local edits**: Run \`go install .\` from inside the repo root (not \`@latest\`), then check \`ls -la "$(which lma)"\`.`,
    relatedSlugs: ['ollama-connector', 'sandboxed-files', 'self-hosting'],
  },
  {
    slug: 'ollama-connector',
    title: 'Connecting Local Ollama',
    summary: 'Tunnel a home GPU or headless machine to LMA, manage models remotely, and route requests across connectors.',
    category: 'Getting Started',
    icon: 'i-lucide-cpu',
    status: 'ready',
    readingTime: '5 min read',
    plannedTopics: [
      'Outbound WebSocket tunnel lifecycle and automatic reconnection',
      'Inspecting, pulling, and selecting models from the Devices page',
      'Running multiple connectors and using automatic routing or Divided Work',
      'Headless GPU server enrollment from another browser',
    ],
    markdown: `## Outbound WebSocket Tunnel Lifecycle

Your local machine initiates a single outbound TLS WebSocket + yamux multiplexed tunnel to the LMA API — no inbound router port forwarding or public IP is required. Inference stays strictly on your own hardware.

\`\`\`sh
# Connect local Ollama (127.0.0.1:11434 by default) and any configured services
lma connect

# Or connect Ollama explicitly with custom concurrency capacity
lma ollama connect --capacity 2 --ollama-url http://127.0.0.1:11434
\`\`\`

- **Automatic reconnection**: If your network drops or an API pod restarts, the CLI reconnects with exponential backoff and increments its connector generation so stale pod leases expire cleanly.
- **Heartbeat & residency**: Every heartbeat reports installed models (\`/api/tags\`), currently VRAM-resident models (\`/api/ps\`), and active slot count so the top-bar activity indicator stays live.

## Inspecting, Pulling, & Setting Default Models

Open **Devices** in the top navigation bar to:
- View every authorized connector's online state, active slots, and installed/loaded models.
- Run **Preflight** before pulling a new Ollama model (checks disk headroom and policy) and confirm the pull or delete unused models.
- Click **Set preferred** on your primary machine and **Set default** on a model per device so new chats automatically pre-select your preferred machine and model.

## Multi-Device Routing & Divided Work

- **Explicit pin vs. Auto**: Pinning a specific connector never silently moves your turn to another machine. Setting the connector picker to **Auto (best permitted)** chooses among live permitted connectors carrying the exact same model tag and verified digest, preferring already-loaded instances with spare capacity.
- **Pre-output fallback only**: If an auto-routed connector fails *before* emitting any tokens or tool side effects, LMA can fall back to another eligible device; active streams are never migrated mid-turn.
- **Divided Work mode**: Click **Divided work** in the chat toolbar to split a task across explicit roles (e.g. *Planner* + *Reviewer*, sequential or parallel) with per-role model/connector assignment, provenance cards, and unified **Stop** cancellation.

## Headless GPU Server Enrollment (RFC 8628)

For SSH hosts, headless Linux rigs, or Kubernetes GPU nodes with no local browser:

\`\`\`sh
lma auth login --device --server https://lma.darlinggoose.com --profile prod
\`\`\`

Open the printed verification URL on any signed-in device, review the requested connector name and origin, and click **Approve**. For Kubernetes deployments, mount a dedicated PVC or a read-only projected Secret (without \`subPath\`) via \`--credential-file\` — see \`deploy/k8s/headless-connector.yaml\`.`,
    relatedSlugs: ['getting-started', 'mcp-tools', 'self-hosting'],
  },
  {
    slug: 'mcp-tools',
    title: 'MCP Tools & Local Gateway',
    summary: 'Register local Model Context Protocol servers, call tools from browser chats, and bridge remote tools via lma mcp serve.',
    category: 'Connectors & Tools',
    icon: 'i-lucide-wrench',
    status: 'ready',
    readingTime: '5 min read',
    plannedTopics: [
      'Registering stdio or HTTP MCP servers from the CLI',
      'Enabling and inspecting tool calls inside browser chats',
      'Using lma mcp serve as a local MCP gateway for external clients',
      'Per-tool permissions and audit visibility',
    ],
    markdown: `## Registering Local MCP Servers

LMA supports MCP protocol \`2025-03-26\` (and \`2024-11-05\`) over **stdio** (local commands configured by the device owner) and loopback-only **Streamable HTTP** endpoints.

\`\`\`sh
# Add a local stdio MCP server to ~/.config/lma/mcp.yaml
lma mcp add --id git-tools --name "Git Tools" --transport stdio --command npx --args "-y,@modelcontextprotocol/server-git"

# Or add a loopback HTTP MCP server
lma mcp add --id local-http --name "Local HTTP" --transport streamable_http --url http://127.0.0.1:8765/mcp

# Connect Ollama + MCP over the same outbound tunnel
lma connect --mcp
\`\`\`

> Remote users and models can never supply arbitrary commands or non-loopback URLs — MCP server definitions live strictly on the owner's machine.

## Using & Inspecting Tools in Browser Chats

1. Open **MCP** in the top bar to inspect registered servers, discovered tool schemas, and connection status.
2. In **Chat**, open the **Tools** popover in the toolbar to allowlist specific tools for that conversation.
3. During a turn, the compact activity bar shows live tool execution steps; all tool outputs are wrapped as untrusted data and bounded in size and rounds so malicious output cannot alter permissions.

## Using \`lma mcp serve\` as a Local Gateway

Bridge your remote LMA-registered MCP tools into external desktop or IDE clients (such as OpenCode, Claude Desktop, or VS Code) over standard stdio or loopback HTTP:

\`\`\`sh
# Stdio mode (recommended for IDE / desktop MCP client configs)
lma mcp serve --profile default

# Loopback HTTP mode (127.0.0.1 only)
lma mcp serve --transport http --listen 127.0.0.1:8765
\`\`\`

## Per-Tool Permissions, Grants, & Audit

- **Per-tool policy (\`allow\` / \`ask\` / \`deny\`)**: Configure each tool individually on the **MCP** page.
- **Scoped sharing**: Grant a specific \`server_id/tool_name\` to another user without exposing any other tools on your machine, and revoke grants anytime.
- **Audit visibility**: Every tool call (actor, server, tool, decision, and timestamp) is recorded in the **Recent Tool Audit** log on the **MCP** page without logging sensitive payloads.
- **Opt-in Web MCP**: Run \`lma web setup --allow-domain example.com\` (or \`--flaresolverr-url http://127.0.0.1:8191/v1\`) to enable bounded \`web.search\` / \`web.fetch\` with SSRF and private-IP protection.`,
    relatedSlugs: ['plugins', 'custom-mcp-sdk', 'sandboxed-files', 'ollama-connector', 'sharing-and-apps'],
  },
  {
    slug: 'plugins',
    title: 'Plugins & Plugin Store',
    summary: 'Install, review, and share YAML plugins (pre-configured MCP servers and safe allowlisted CLI commands) from ~/.config/lma/plugins/ or the Plugin Store.',
    category: 'Connectors & Tools',
    icon: 'i-lucide-blocks',
    status: 'ready',
    readingTime: '6 min read',
    plannedTopics: [],
    markdown: `## Overview

LMA Plugins let you extend your connected machines with reusable YAML manifests stored in \`~/.config/lma/plugins/*.yaml\`. Every enabled plugin is automatically loaded by \`lma connect\` and advertised as standard tools on the **MCP** page and in **Chat → Tools**.

If any plugin file has a YAML syntax error or fails validation, \`lma connect\` logs a clear warning, skips that file, continues loading the remaining plugins, and prints how many plugins loaded (\`Loaded X of Y plugins...\`).

---

## Two Plugin Kinds

### 1. Allowlisted Command Plugins (\`kind: command\`)

Expose specific local CLI commands as typed tools without writing code or running Node/Python. Parameters substitute directly into individual \`argv\` elements via \`exec.CommandContext\` — **never through \`sh -c\`** — so shell injection (\`;\`, \`|\`, \`$(...)\`, backticks) is blocked by design.

\`\`\`yaml
# ~/.config/lma/plugins/sysinfo.yaml
version: 1
id: sysinfo
name: Local System Info
description: Read-only disk usage and service checks
kind: command
enabled: true
tools:
  - name: disk_usage
    description: Show filesystem disk usage (df -h)
    command: df
    args: ["-h"]
    timeout_seconds: 10
    read_only: true
  - name: service_logs
    description: Read recent logs for an allowlisted systemd unit
    command: journalctl
    args: ["-u", "{{unit}}", "-n", "{{lines}}", "--no-pager"]
    timeout_seconds: 10
    read_only: true
    parameters:
      unit:
        type: string
        required: true
        enum: ["ollama", "docker"]
      lines:
        type: integer
        default: "30"
\`\`\`

### 2. Pre-Configured MCP Server Packs (\`kind: mcp\`)

Package any \`stdio\` or \`streamable_http\` MCP server (such as GitHub, Context7, Playwright, PostgreSQL, or SQLite) as a single YAML file:

\`\`\`yaml
# ~/.config/lma/plugins/context7.yaml
version: 1
id: context7
name: Context7 Live Docs MCP
description: Fetch up-to-date library and framework docs in coding chats
kind: mcp
enabled: true
transport: stdio
command: npx
args: ["-y", "@upstash/context7-mcp@latest"]
\`\`\`

Secrets and tokens stay strictly on your local machine in \`0600\` files — they are never sent to the LMA API server.

---

## CLI Workflow

\`\`\`sh
# List installed plugins and built-in official presets
lma plugin list

# Search the Plugin Store (sortable by popular or new, filterable by tag)
lma plugin search --sort popular --tag gpu

# Install a built-in preset, local YAML file, or store plugin (shows full YAML for review first)
lma plugin install sysinfo
lma plugin install store:gpu-monitor
lma plugin install ./my-plugin.yaml

# Scaffold a new custom plugin YAML
lma plugin init mytool --kind command

# Enable, disable, validate, or remove plugins
lma plugin enable github
lma plugin disable sysinfo
lma plugin validate
lma plugin remove mytool
\`\`\`

---

## Plugin Store & Trust Levels

Open **Plugins** (\`/plugins\`) in the top navigation bar to browse, search, filter by tags (\`#gpu\`, \`#docker\`, \`#dev\`, \`#web\`, \`#database\`, \`#readonly\`), and sort by **Popular** (unique installs) or **Newest**.

Every store plugin displays its author, unique install count, SHA-256 manifest digest, and a trust badge:
- **Official** — Curated starter plugins shipped with LMA (\`sysinfo\`, \`gpu-monitor\`, \`docker-readonly\`, \`network-diag\`, \`git-readonly\`, \`context7\`, \`sequential-thinking\`, \`fetch-mcp\`, \`playwright\`, \`github\`, \`postgres-readonly\`, \`sqlite-mcp\`).
- **Verified** — Reviewed by a platform administrator.
- **Community** — Published by another signed-in user.

> **Always review before installing:** Clicking any plugin shows its full YAML manifest and requires confirming you have read and understood what it runs locally before enabling install or download actions.

---

## Opt-In 1-Click Remote Install & Multi-Node Selection

By default, plugins can only be installed locally via the CLI. If you want 1-click **Install & start**, **Enable**, **Disable**, and **Uninstall** directly from the **Plugins** web page, opt in on each machine you want to manage remotely:

\`\`\`sh
lma connect --allow-remote-plugin-install
\`\`\`

- **Multi-node selector**: When multiple machines are connected, pick the target node in the **Plugins** toolbar or inside the install modal to see which plugins are installed on that specific machine and install/toggle them there.
- **Hot-reload**: Installing, enabling, disabling, or uninstalling a plugin updates \`~/.config/lma/plugins/\`, reloads active tools immediately, and refreshes the MCP catalog without restarting \`lma connect\`.
- **Owner-only boundary**: Remote plugin management is strictly restricted to the connector owner's browser session — shared friends and external apps can never install or modify plugins on your machines.

---

## Publishing Your Own Plugin

Share a plugin with others from the **Plugins** page (**Publish plugin**) or via the CLI:

\`\`\`sh
lma plugin publish ~/.config/lma/plugins/mytool.yaml --slug mytool --tag homelab --tag readonly
\`\`\`

LMA automatically validates your YAML schema and blocks publishing if \`env\` fields appear to contain real API keys or tokens — always use placeholders such as \`REPLACE_WITH_YOUR_TOKEN\`.`,
    relatedSlugs: ['mcp-tools', 'custom-mcp-sdk', 'sandboxed-files'],
  },
  {
    slug: 'custom-mcp-sdk',
    title: 'Build a Custom Go MCP Plugin',
    summary: 'Attach your own Go services to LMA in ~30 lines using pkg/mcpplugin — including a read-only kubectl home-cluster status example.',
    category: 'Connectors & Tools',
    icon: 'i-lucide-plug',
    status: 'ready',
    readingTime: '5 min read',
    plannedTopics: [
      'Using github.com/DarlingGoose/lma/pkg/mcpplugin for zero-dependency stdio MCP tools',
      'Enforcing strict read-only allowlists (e.g. kubectl get without secrets or mutations)',
      'Wiring your plugin binary into ~/.config/lma/mcp.yaml and lma connect',
      'Combining MCP tool policies (allow / ask / deny) in the LMA web UI',
    ],
    markdown: `## Why build a custom MCP plugin?

LMA's \`pkg/mcpplugin\` SDK lets you expose any local Go service or home-server check to your models over stdio JSON-RPC 2.0 with **zero external dependencies**. Your plugin stays on your own machine, runs only the exact allowlisted operations you write, and connects over your existing \`lma connect\` tunnel.

## 1. Write a read-only \`kubectl\` status plugin

A full working example lives in \`examples/kubectl-readonly-mcp/main.go\`. Here is the core pattern using \`mcpplugin.AddTypedTool\`:

\`\`\`go
package main

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"strings"

	"github.com/DarlingGoose/lma/pkg/mcpplugin"
)

var allowedResources = map[string]bool{
	"pods": true, "nodes": true, "deployments": true, "services": true, "httproutes": true,
}

func main() {
	srv := mcpplugin.New("kubectl-readonly", "0.1.0")

	type getArgs struct {
		Resource  string \`json:"resource"\`
		Namespace string \`json:"namespace,omitempty"\`
	}

	_ = mcpplugin.AddTypedTool(srv, mcpplugin.Tool{
		Name:        "kubectl_get",
		Description: "Read-only kubectl get for pods, nodes, deployments, services, or httproutes.",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"resource":  map[string]any{"type": "string"},
				"namespace": map[string]any{"type": "string"},
			},
			"required": []string{"resource"},
		},
	}, func(ctx context.Context, args getArgs) (string, error) {
		res := strings.ToLower(strings.TrimSpace(args.Resource))
		if !allowedResources[res] {
			return "", fmt.Errorf("resource %q is not allowed", args.Resource)
		}
		cmdArgs := []string{"get", res}
		if res != "nodes" {
			if args.Namespace != "" {
				cmdArgs = append(cmdArgs, "-n", args.Namespace)
			} else {
				cmdArgs = append(cmdArgs, "-A")
			}
		}
		out, err := exec.CommandContext(ctx, "kubectl", cmdArgs...).CombinedOutput()
		return string(out), err
	})

	if err := srv.ServeStdio(context.Background()); err != nil {
		log.Fatal(err)
	}
}
\`\`\`

## 2. Build the plugin binary

\`\`\`sh
go build -o ~/.local/bin/kubectl-readonly-mcp ./examples/kubectl-readonly-mcp
\`\`\`

## 3. Register it in \`~/.config/lma/mcp.yaml\`

\`\`\`yaml
version: 1
servers:
  - id: home-k8s
    name: Home Cluster (Read-Only)
    transport: stdio
    command: /home/your-user/.local/bin/kubectl-readonly-mcp
    enabled: true
\`\`\`

## 4. Connect with \`lma connect\`

Running \`lma connect\` automatically picks up \`~/.config/lma/mcp.yaml\` alongside Ollama, Files, and Local Data on one shared tunnel:

\`\`\`sh
lma connect
\`\`\`

Then open **Chat → Tools** (or **MCP** in the top nav) to enable \`home-k8s / kubectl_get\` and ask your local model *"How are my pods and nodes looking?"*.

## Safety checklist for custom plugins

- **Allowlist commands & resource types** — never pass raw shell strings to \`sh -c\`.
- **Never expose \`secrets\`** or credentials in tool output.
- **Set timeouts** on every subprocess (\`context.WithTimeout\`) and truncate large outputs.
- **Mark read-only tools** with \`ReadOnly: true\` and keep destructive actions behind \`Ask\` approval.`,
    relatedSlugs: ['mcp-tools', 'sandboxed-files', 'getting-started'],
  },
  {
    slug: 'sandboxed-files',
    title: 'Sandboxed Local Files',
    summary: 'Grant scoped, policy-controlled file access and optional isolated Docker/Kubernetes execution on a connected device.',
    category: 'Connectors & Tools',
    icon: 'i-lucide-folder-lock',
    status: 'ready',
    readingTime: '5 min read',
    plannedTopics: [
      'Configuring allowed root directories in files.yaml',
      'Read-only vs read-write rules and path traversal protections',
      'Browsing and attaching connector files in Chat and Files',
      'Reviewing file access audit entries and optional sandboxed execution',
    ],
    markdown: `## Configuring \`files.yaml\`

Local file access is opt-in and confined to one explicitly chosen directory — LMA **never** silently exposes your current working directory.

\`\`\`sh
# Guided or non-interactive setup (writes ~/.config/lma/files.yaml with 0600 permissions)
lma files setup --dir /absolute/path/to/shared-docs --max-bytes 536870912

# Validate effective policy (precedence: flags > LMA_FILES_* env > files.yaml > defaults)
lma files config validate
lma files config show --effective

# Connect (auto-enabled by lma connect once files.yaml exists)
lma connect
\`\`\`

Tokens are never stored in \`files.yaml\` (unknown keys including \`token\` are rejected by strict schema validation).

## Path, MIME, & Quota Protections

Every operation is enforced on both the API server (\`files.read\`, \`files.write\`, \`files.delete\`, \`files.execute\`) and the local CLI sandbox as final authority:
- **Race-resistant confinement**: Uses Go's \`os.OpenRoot\`, relative-only paths, and rejects \`..\`, absolute host paths, symlinks escaping root, hard links (\`Nlink > 1\`), and device/FIFO files.
- **Anti-MIME-spoofing**: Checks both file extension and magic bytes. Default allowed types include text/Markdown/JSON/CSV/code, \`image/png|jpeg|webp\`, \`application/pdf\`, and \`audio/wav|mpeg|webm|ogg\`.
- **Atomic uploads & quotas**: Streams to a temp file with concurrent quota reservations so interrupted uploads leave zero partial files.

## Browsing & Attaching Files in Chat

- **Inline slide-up tray**: Click **Attach file** in the chat composer to slide up a compact overlay above the input box — upload directly or pick from your sandboxed folder without leaving chat.
- **Full explorer**: Open **Files** in the top bar for nested breadcrumbs, filename search, sorting, quota usage, bounded preview, download, and delete. Your host's absolute path is never shown in the UI.
- **AI capabilities**: Attached text/code files and PDFs (automatic bounded text extraction) are readable via \`lma_files__read\`; attached \`png\`/\`jpeg\`/\`webp\` images are passed to Ollama's vision \`images\` array; audio files include a lazy on-click player.

## Local Tamper-Evident Audit & Optional Execution

- Every read, upload, rename, delete, and execution is written to a SHA-256 hash-chained local JSONL audit log strictly **outside** \`root_dir\` (fail-closed if unwritable). Verify anytime with \`lma files audit --verify\`.
- **Execution is disabled by default** (\`execute_mode: none\`). When explicitly enabled (\`docker\` or \`kubernetes\`) and individually approved per run, only a read-only copy of approved inputs is staged inside a hardened container (\`--network=none --read-only --cap-drop=ALL --user=65534:65534\`, no host home or Docker socket).`,
    relatedSlugs: ['mcp-tools', 'private-data'],
  },
  {
    slug: 'private-data',
    title: 'Local Private Data Store',
    summary: 'Choose between hosted storage and a user-owned local data connector for private chats, search, memory, and instructions.',
    category: 'Privacy & Organization',
    icon: 'i-lucide-hard-drive',
    status: 'ready',
    readingTime: '4 min read',
    plannedTopics: [
      'Switching between Hosted Store and Local Store in Settings',
      'Running the local private data connector (lma data setup & connect)',
      'Offline behavior: ephemeral browser-only chats when your local store is offline',
      'Backup, restore, retention policies, and bulk purging',
    ],
    markdown: `## Hosted vs. Local Private Storage

LMA lets you choose where your chats, full-text search index, compaction checkpoints, custom instructions, and opt-in memories live at rest:

- **Hosted store**: Stored in the LMA server's MariaDB database, always available from any browser.
- **Local private store**: Stored in a pure-Go ACID file store on your own machine with optional **AES-256-GCM encryption at rest**, exclusive single-writer locking, and monotonic writer-generation fencing. No private transcript, memory, or instruction rows are written to the hosted database.

> Note: Even in local mode, the LMA API relays live chat/storage traffic while online without persisting it server-side.

## Setup, Connect, Backup, & Restore

\`\`\`sh
# Initialize ~/.config/lma/data.yaml with optional 256-bit local encryption key (0600)
lma data setup --encrypt

# Connect your local data store (or combine with Ollama/files via lma connect --data)
lma data connect

# Inspect health, writer generation, and encryption state
lma data status

# Create and restore SHA-256 verified backups
lma data backup --out ~/lma-backups/
lma data restore --file ~/lma-backups/lma-backup-*.json
\`\`\`

## Offline Unsaved-Session Mode

If your project is configured for **Local store** and your data connector goes offline:
- LMA **never** silently switches to hosted storage.
- New chats still stream from your online Ollama connector in an explicit **Unsaved (browser-session-only)** mode with a clear warning banner.
- Once your local data connector reconnects, you are offered a reviewed choice to save the session to your local store or keep it unsaved.

## Retention & Self-Service Deletion

In **Settings → Storage & Retention**, configure separate retention periods (in days) for **Chats** and **Memories**, export project data as JSON, or run single/bulk purges (older than N days). Deleting a conversation also purges its derived non-retained memories from search, recall, and checkpoints.`,
    relatedSlugs: ['workspaces-and-projects', 'sandboxed-files'],
  },
  {
    slug: 'workspaces-and-projects',
    title: 'Workspaces & Projects',
    summary: 'Separate personal projects from shared workspaces with explicit membership, live presence, and speaker-attributed memory.',
    category: 'Privacy & Organization',
    icon: 'i-lucide-layers',
    status: 'ready',
    readingTime: '4 min read',
    plannedTopics: [
      'Using the private Default project and creating personal projects',
      'Scoping custom instructions and opt-in memories to a project',
      'Organizing shared workspaces with clear membership and storage notices',
      'Live shared project presence, Watch Live, and speaker-attributed memories',
    ],
    markdown: `## Personal Default Project & Isolation

Every user automatically receives a private **Personal** workspace with a **Default** project selected on first use.
- Chats, full-text search, compaction checkpoints, custom instructions, and opt-in memories are strictly scoped to the active \`project_id\`.
- Creating separate projects for different topics keeps history search (\`lma_chat__search_history\`) and memory recall cleanly isolated.

## Shared Workspaces & Explicit Membership

Open **Workspaces** in the top navigation bar to create a **Shared** workspace, invite existing LMA accounts, and assign explicit per-project roles (\`owner\`, \`editor\`, or \`viewer\`).
- **Storage transparency**: Before an invited member contributes to a shared project, LMA clearly displays where new shared content will be stored (hosted database vs. an owner's local data connector).
- **Separate from hardware sharing**: Joining a workspace never automatically grants access to another member's GPU connector or local files — connector access always requires its own explicit share.

## Shared Project Live Presence & Watch Live

Inside a **shared** project (never in personal \`Default\` projects):
- An **Active in shared project** bar shows which teammates are currently viewing or prompting in that project (with their profile pictures).
- Click **Watch live** on a teammate's active prompt to reattach to their live streaming response in real time.
- Toggle **Appear offline** anytime to hide your own presence.

## Custom Instructions & Speaker-Attributed Memory

- Configure global **Background**, **Tone & Style**, and **Other Guidance** in **Settings → Custom Instructions**, or override/disable them per conversation from the Chat toolbar.
- When **Long-Term Memory (Opt-in)** is enabled in **Settings → Memory**, you can pick an optional small local extraction model, toggle **Auto-confirm**, or review pending candidates. In shared projects, recalled memories include explicit speaker attribution (\`owner=current_user\` vs. \`owner=member:...\`) so personal preferences are never confused across teammates.`,
    relatedSlugs: ['private-data', 'sharing-and-apps'],
  },
  {
    slug: 'sharing-and-apps',
    title: 'Sharing & External Apps',
    summary: 'Share specific models, tools, chats, or memories with other users and authorize external OAuth + PKCE apps like jpn-learning.',
    category: 'Sharing & Hosting',
    icon: 'i-lucide-share-2',
    status: 'ready',
    readingTime: '5 min read',
    plannedTopics: [
      'Granting friends access to selected connected models or MCP tools',
      'Setting IANA time windows, daily runtime budgets, concurrency, and priority',
      'Connecting external apps with OAuth 2.0 + PKCE consent',
      'Invited live sharing of exact chats and memories',
    ],
    markdown: `## Sharing a Connector with Another User

Open **Settings → Sharing & Apps** to invite an existing LMA account to use selected capabilities of a specific connector. Your device token and local credentials never leave your machine or the server.
- **Explicit acceptance**: Invitations start \`pending\` and grant nothing until the recipient accepts — there are no public share links.
- **Strict allowlists**: Defaults to \`model.use\` only with \`allow_app_use: false\`. An empty model allowlist grants zero models; allowing all current and future models requires separate explicit confirmation.
- **Schedules, budgets, & priority**: Configure an IANA timezone, daily access window (e.g. \`09:00–17:00\`), expiration / max lifespan days, daily active-runtime minutes (queue wait is never charged), concurrency limit, and bounded scheduling priority.
- **Instant revocation**: Revoking a share immediately blocks new requests across all API pods and cancels active streams using that grant.

## Sharing Selected Chats & Memories

Separate from connector sharing, **Share Selected Chats & Memories** lets you invite a specific user (such as a spouse or teammate) to exact conversation IDs or memory IDs:
- Read-only **live view** by default, with no resharing and no external app access.
- Separate toggles for viewing a chat, viewing a memory, and allowing memory recall in the recipient's own chats.
- **Local-mode privacy**: Sharing a chat stored in your local data store routes live reads to your online data connector without copying content to the hosted database; if your connector goes offline or you delete the source item, live access stops immediately.

## Connecting External Apps (OAuth 2.0 + PKCE)

Register and authorize third-party or personal apps (such as **\`jpn-learning\`**) via RFC 9700 OAuth 2.0 + S256 PKCE:
- **Public API**: Authorized apps receive scoped \`lma_app_*\` bearer tokens (with atomic \`lma_rfr_*\` refresh-token rotation) for \`GET /v1/ext/connectors\` and \`POST /v1/ext/inference/stream\`. CLI device tokens and browser cookies are rejected on \`/v1/ext/*\`.
- **Strictest-bound intersection**: App requests enforce the intersection of the app grant, user consent, model allowlist, and (for shared connectors) the owner's \`allow_app_use\` permission, charging both the app's and share's daily runtime budgets.
- **Private instructions by default**: Your global Custom Instructions are never sent to external apps unless you explicitly toggle **Custom instructions: Shared** on that specific app grant.`,
    relatedSlugs: ['workspaces-and-projects', 'mcp-tools', 'self-hosting'],
  },
  {
    slug: 'self-hosting',
    title: 'Self-Hosting & Deployment',
    summary: 'Run Local Model Anywhere with Docker Compose, standalone Docker containers, or Kubernetes (and Helm-friendly manifests).',
    category: 'Sharing & Hosting',
    icon: 'i-lucide-server',
    status: 'ready',
    readingTime: '6 min read',
    plannedTopics: [],
    markdown: `## Container Images

LMA publishes two container images to GitHub Container Registry:

- \`ghcr.io/darlinggoose/lma-api:<version>\` — Go API server (\`lma serve\`) and CLI connector binary
- \`ghcr.io/darlinggoose/lma:<version>\` — Nuxt 4 web UI

---

## Option 1: Docker Compose (Fastest way to test)

Requires Docker Compose and OpenSSL. This builds and starts MariaDB, two Go API pods (\`api-1\`, \`api-2\`), the Nuxt 4 UI (\`ui\`), and a Caddy reverse proxy on \`http://localhost:8080\`:

\`\`\`sh
git clone https://github.com/DarlingGoose/LMA.git
cd LMA

# Generate local secrets into .env.compose (mode 0600, gitignored)
sh scripts/init-compose-env.sh

# Start MariaDB + 2 API pods + Nuxt UI + Caddy proxy
docker compose --env-file .env.compose up --build -d

# Verify API readiness through the proxy
curl http://localhost:8080/readyz
\`\`\`

To also run a local Ollama container (listens on \`127.0.0.1:11434\`):

\`\`\`sh
docker compose --env-file .env.compose --profile ollama up --build -d
\`\`\`

Open \`http://localhost:8080\` in your browser, then connect a local machine with the CLI:

\`\`\`sh
go install github.com/DarlingGoose/lma@latest
lma auth login --server http://localhost:8080
lma ollama connect
\`\`\`

> To pull prebuilt images instead of building locally, set \`LMA_REGISTRY=ghcr.io/darlinggoose\` and \`LMA_IMAGE_TAG=<version>\` in \`.env.compose\` and run \`docker compose --env-file .env.compose up -d\`.

---

## Option 2: Standalone Docker (\`docker run\`)

If you prefer running containers directly without Compose, create a bridge network and start MariaDB, the API, and the Nuxt UI:

\`\`\`sh
docker network create lma-net

# 1. Start MariaDB
docker run -d --name lma-db --network lma-net \\
  -e MARIADB_ROOT_PASSWORD=rootpass \\
  -e MARIADB_DATABASE=lma \\
  -e MARIADB_USER=lma \\
  -e MARIADB_PASSWORD=lmapass \\
  mariadb:11.8

# Grant lma user access to lma_rbac and lma_oauth databases
docker exec lma-db mariadb -uroot -prootpass -e \\
  "GRANT ALL PRIVILEGES ON lma_rbac.* TO 'lma'@'%'; GRANT ALL PRIVILEGES ON lma_oauth.* TO 'lma'@'%'; FLUSH PRIVILEGES;"

# 2. Start the Go API server
docker run -d --name lma-api --network lma-net -p 127.0.0.1:8079:8079 \\
  -e LMA_DB_DSN='lma:lmapass@tcp(lma-db:3306)/lma' \\
  -e LMA_SESSION_SECRET="$(openssl rand -hex 32)" \\
  -e LMA_PEER_SECRET="$(openssl rand -hex 32)" \\
  -e LMA_PUBLIC_URL='http://localhost:3000' \\
  -e LMA_BOOTSTRAP_ADMIN_USERNAME='admin' \\
  -e LMA_BOOTSTRAP_ADMIN_PASSWORD='change-me-now' \\
  ghcr.io/darlinggoose/lma-api:latest

# 3. Start the Nuxt 4 UI
docker run -d --name lma-ui --network lma-net -p 127.0.0.1:3000:3000 \\
  -e NUXT_PUBLIC_API_BASE='http://localhost:8079' \\
  ghcr.io/darlinggoose/lma:latest
\`\`\`

---

## Option 3: Kubernetes & Helm

LMA ships production-ready Kubernetes manifests in \`deploy/k8s/lma-stack.yaml\` (two-pod \`StatefulSet\` for \`lma-api\` with peer DNS routing, \`lma-ui\` Deployment, readiness/liveness probes, and streaming-safe Ingress annotations) plus \`deploy/k8s/headless-connector.yaml\` for headless GPU nodes.

### Deploy with \`kubectl\`

\`\`\`sh
kubectl create namespace lma

kubectl -n lma create secret generic lma-secrets \\
  --from-literal=db_dsn='lma:<password>@tcp(<db-host>:3306)/lma' \\
  --from-literal=session_secret="$(openssl rand -hex 32)" \\
  --from-literal=peer_secret="$(openssl rand -hex 32)"

# Review hostnames and image tags in deploy/k8s/lma-stack.yaml, then apply:
kubectl apply -f deploy/k8s/lma-stack.yaml
\`\`\`

### Using with Helm

An official published Helm chart is not yet packaged separately; you can deploy the Kubernetes stack directly alongside your existing Helm releases (for example Bitnami MariaDB + \`ingress-nginx\`) or wrap \`deploy/k8s/lma-stack.yaml\` in a local umbrella chart:

\`\`\`sh
# Example: install MariaDB via Helm in the same namespace, then apply LMA
helm upgrade --install lma-db oci://registry-1.docker.io/bitnamicharts/mariadb \\
  -n lma --create-namespace \\
  --set auth.database=lma \\
  --set auth.username=lma

kubectl apply -f deploy/k8s/lma-stack.yaml
\`\`\`

For headless GPU nodes in Kubernetes, apply \`deploy/k8s/headless-connector.yaml\` and enroll via \`lma auth login --device\`.

---

## Bootstrap Admin & Registration Policy

Self-hosted LMA servers default to **invite-only** registration (\`LMA_REGISTRATION_MODE=invite\`). Set an initial platform admin via environment variables (or a mounted secret file) so the account is created idempotently on first boot without overwriting passwords on later restarts:

\`\`\`sh
export LMA_BOOTSTRAP_ADMIN_USERNAME=admin
export LMA_BOOTSTRAP_ADMIN_PASSWORD='<strong-initial-password>'
# Or mount a Docker/Kubernetes secret file instead:
# export LMA_BOOTSTRAP_ADMIN_PASSWORD_FILE=/run/secrets/lma_admin_password

# Registration mode: invite (default), allowlist, closed, or open
export LMA_REGISTRATION_MODE=invite
# For allowlist mode:
# export LMA_ALLOWED_USERNAMES=alice,bob
\`\`\`

Once signed in as the admin, open **Settings → Admin & Invites** to generate single-use or multi-use invite links (optionally pinned to a specific username) and revoke active invites.`,
    relatedSlugs: ['getting-started', 'ollama-connector'],
  },
]

export function getDocGuide(slug: string): DocGuide | undefined {
  return DOC_GUIDES.find(guide => guide.slug === slug)
}

export function getGuidesByCategory(category: DocGuide['category']): DocGuide[] {
  return DOC_GUIDES.filter(guide => guide.category === category)
}

export function getAdjacentGuides(slug: string): {
  prev: DocGuide | null
  next: DocGuide | null
} {
  const index = DOC_GUIDES.findIndex(guide => guide.slug === slug)
  if (index === -1) {
    return { prev: null, next: null }
  }
  return {
    prev: index > 0 ? DOC_GUIDES[index - 1] ?? null : null,
    next: index < DOC_GUIDES.length - 1 ? DOC_GUIDES[index + 1] ?? null : null,
  }
}
