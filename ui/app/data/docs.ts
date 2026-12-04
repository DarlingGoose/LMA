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
# Install the CLI (Go 1.27.4+)
go install github.com/DarlingGoose/lma@latest

# Authenticate this device against your LMA server
lma auth login --server http://localhost:8080

# Connect your local Ollama instance
lma ollama connect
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

For headless GPU nodes in Kubernetes, apply \`deploy/k8s/headless-connector.yaml\` and enroll via \`lma auth login --device-code\`.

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
