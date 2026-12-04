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
    summary: 'Sign in, build or install the lma CLI, approve your device in the browser, and connect your first local model.',
    category: 'Getting Started',
    icon: 'i-lucide-rocket',
    status: 'stub',
    readingTime: '3 min stub',
    plannedTopics: [
      'Bootstrapping the initial admin account or redeeming an invite link',
      'Enabling optional TOTP two-factor sign-in',
      'Installing the lma CLI binary or building from source',
      'Running lma auth login and approving the device in Devices',
      'Sending your first chat prompt through a connected local model',
    ],
    markdown: `## Overview

Local Model Anywhere (LMA) uses a single Go binary (\`lma\`) for both the server and outbound device connectors. New servers default to **invite-only** registration — sign in with your bootstrapped admin account, or register using an invite link (\`/login?mode=register&invite=...\`) generated in **Settings → Admin & Invites**.

## Basic CLI Flow

\`\`\`sh
# Build the CLI from source (Go 1.27.4+)
go build -o ./bin/lma .

# Authenticate this device against your LMA server
./bin/lma auth login --server http://localhost:8079

# Connect your local Ollama instance
./bin/lma ollama connect
\`\`\`

## Next Steps

After approving the device in the browser, open **Devices** to verify connector presence and available models, then start a chat from the main **Chat** view.

> _Documentation stub — screenshots, troubleshooting tips, and binary download links will be expanded here._`,
    relatedSlugs: ['ollama-connector', 'self-hosting'],
  },
  {
    slug: 'ollama-connector',
    title: 'Connecting Local Ollama',
    summary: 'Tunnel a home GPU or headless machine to LMA, manage models remotely, and route requests across connectors.',
    category: 'Getting Started',
    icon: 'i-lucide-cpu',
    status: 'stub',
    readingTime: '4 min stub',
    plannedTopics: [
      'Outbound WebSocket tunnel lifecycle and automatic reconnection',
      'Inspecting, pulling, and selecting models from the Devices page',
      'Running multiple connectors and using automatic routing or Divided Work',
      'Headless GPU server enrollment from another browser',
    ],
    markdown: `## Outbound Connection Model

Your local machine initiates an authenticated outbound connection to the LMA server. Inference stays on your hardware — LMA never forwards your prompts to a third-party model provider.

\`\`\`sh
# Start the Ollama connector (requires local Ollama on 127.0.0.1:11434)
./bin/lma ollama connect
\`\`\`

## Multi-Device Routing

When multiple machines are connected, you can pick a specific connector in Chat or leave routing on **Auto** so LMA selects a healthy connector with the requested model.

> _Documentation stub — headless enrollment, GPU residency, and queue priority details will be documented here._`,
    relatedSlugs: ['getting-started', 'mcp-tools'],
  },
  {
    slug: 'mcp-tools',
    title: 'MCP Tools & Local Gateway',
    summary: 'Register local Model Context Protocol servers, call tools from browser chats, and bridge remote tools via lma mcp serve.',
    category: 'Connectors & Tools',
    icon: 'i-lucide-wrench',
    status: 'stub',
    readingTime: '4 min stub',
    plannedTopics: [
      'Registering stdio or HTTP MCP servers from the CLI',
      'Enabling and inspecting tool calls inside browser chats',
      'Using lma mcp serve as a local MCP gateway for external clients',
      'Per-tool permissions and audit visibility',
    ],
    markdown: `## Registering Local Tools

LMA lets your connected machine advertise local MCP servers so you can invoke them from the web UI or from another machine through the local MCP gateway.

\`\`\`sh
# Run the local MCP gateway for compatible desktop/CLI clients
./bin/lma mcp serve
\`\`\`

## Using Tools in Chat

Open the **MCP** page to review registered servers and tool schemas, then toggle tools per conversation from the Chat composer.

> _Documentation stub — full configuration examples and client setup guides (e.g. Claude Desktop, OpenCode, IDEs) will be added here._`,
    relatedSlugs: ['sandboxed-files', 'ollama-connector'],
  },
  {
    slug: 'sandboxed-files',
    title: 'Sandboxed Local Files',
    summary: 'Grant scoped, policy-controlled file access and optional command execution on a connected device.',
    category: 'Connectors & Tools',
    icon: 'i-lucide-folder-lock',
    status: 'stub',
    readingTime: '4 min stub',
    plannedTopics: [
      'Configuring allowed root directories in files.yaml',
      'Read-only vs read-write rules and path traversal protections',
      'Browsing and attaching connector files in Chat and Files',
      'Reviewing file access audit entries',
    ],
    markdown: `## Policy-First File Access

Local file access is opt-in and restricted to explicit directory roots defined on the connector machine. Path traversal, symlink escapes, and disallowed commands are blocked by the connector sandbox.

\`\`\`sh
# Connect with a local file policy config
./bin/lma files connect --config configs/files.example.yaml
\`\`\`

> _Documentation stub — complete policy schema reference and threat-model summary will be added here._`,
    relatedSlugs: ['mcp-tools', 'private-data'],
  },
  {
    slug: 'private-data',
    title: 'Local Private Data Store',
    summary: 'Choose between hosted storage and a user-owned local data connector for private chats, search, memory, and instructions.',
    category: 'Privacy & Organization',
    icon: 'i-lucide-hard-drive',
    status: 'stub',
    readingTime: '3 min stub',
    plannedTopics: [
      'Switching between Hosted Store and Local Store in Settings',
      'Running the local private data connector (lma data connect)',
      'Offline behavior: ephemeral browser-only chats when your local store is offline',
      'Configuring retention policies and purging old chats or memories',
    ],
    markdown: `## Your Storage, Your Choice

LMA supports two storage modes in **Settings → Storage & Retention**:

- **Hosted store**: Chats, memories, and instructions are stored in the LMA server database.
- **Local store**: Private data stays on your own device through the CLI data connector. If the local connector is offline, new chats stay only in your current browser session and are not saved on the server.

\`\`\`sh
# Start the local private data connector
./bin/lma data connect
\`\`\`

> _Documentation stub — migration, backup, and search indexing details will be documented here._`,
    relatedSlugs: ['workspaces-and-projects', 'sandboxed-files'],
  },
  {
    slug: 'workspaces-and-projects',
    title: 'Workspaces & Projects',
    summary: 'Separate personal projects from shared workspaces so chats, custom instructions, and opt-in memories stay cleanly scoped.',
    category: 'Privacy & Organization',
    icon: 'i-lucide-layers',
    status: 'stub',
    readingTime: '3 min stub',
    plannedTopics: [
      'Using the private Default project and creating personal projects',
      'Scoping custom instructions and opt-in memories to a project',
      'Organizing shared workspaces with clear membership boundaries',
      'Switching active projects from the header and Chat sidebar',
    ],
    markdown: `## Scoped Context by Default

Every account starts with a private **Default** project. Create additional personal projects for distinct topics, or organize collaborative work inside dedicated workspaces.

Chats, instructions, and opt-in memories follow project boundaries so context from one project does not leak into another.

> _Documentation stub — workspace roles, invitations, and project templates will be expanded here._`,
    relatedSlugs: ['private-data', 'sharing-and-apps'],
  },
  {
    slug: 'sharing-and-apps',
    title: 'Sharing & External Apps',
    summary: 'Share specific models or tools with friends and external applications under explicit limits and consent.',
    category: 'Sharing & Hosting',
    icon: 'i-lucide-share-2',
    status: 'stub',
    readingTime: '3 min stub',
    plannedTopics: [
      'Granting friends access to selected connected models or MCP tools',
      'Setting rate limits, quotas, and revocation rules',
      'Connecting external apps with OAuth consent',
      'Invited sharing of specific chats and memories',
    ],
    markdown: `## Owner-Controlled Sharing

LMA is designed so the hardware owner decides who may use each connected model or tool, and under what limits.

- **Connector sharing**: Share access to a specific model or tool without exposing your full device.
- **External apps**: Authorize third-party or personal apps (like translation or coding tools) with revocable consent.

> _Documentation stub — sharing workflows and OAuth app registration guides will be completed as those features land._`,
    relatedSlugs: ['workspaces-and-projects', 'self-hosting'],
  },
  {
    slug: 'self-hosting',
    title: 'Self-Hosting & Deployment',
    summary: 'Run the Go API server, MariaDB, and Nuxt 4 UI locally with Docker Compose or deploy to your own infrastructure.',
    category: 'Sharing & Hosting',
    icon: 'i-lucide-server',
    status: 'stub',
    readingTime: '4 min stub',
    plannedTopics: [
      'Bootstrapping the initial admin account via env vars or secret files',
      'Configuring registration modes: invite (default), allowlist, closed, or open',
      'Local Docker Compose stack with optional Ollama profile',
      'TLS/reverse proxy setup and running the Nuxt UI frontend',
      'Multi-replica API routing and container images',
    ],
    markdown: `## Bootstrap Admin & Registration Policy

Self-hosted LMA servers default to **invite-only** registration (\`LMA_REGISTRATION_MODE=invite\`). Set an initial platform admin via environment variables (or a secret file) so the account is created idempotently on first boot without overwriting passwords on later restarts:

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

Once signed in as the admin, open **Settings → Admin & Invites** to generate single-use or multi-use invite links (optionally pinned to a specific username) and revoke active invites.

## Local Stack with Docker Compose

You can build and run the API and MariaDB locally without pulling prebuilt application images:

\`\`\`sh
sh scripts/init-compose-env.sh
docker compose --env-file .env.compose up --build -d
curl http://localhost:8079/readyz
\`\`\`

To include a local Ollama container as well:

\`\`\`sh
docker compose --env-file .env.compose --profile ollama up --build -d
\`\`\`

> _Documentation stub — production reverse proxy, container registry images, and Kubernetes deployment guides will be added here._`,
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
