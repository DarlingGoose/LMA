import type { OnboardingFeatureId } from '~/types/api'
import { GITHUB_REPO_URL } from '~/data/docs'

export type FeaturePillarId = 'compute' | 'context' | 'capabilities' | 'trust'

export interface FeaturePillar {
  id: FeaturePillarId
  title: string
  tagline: string
  icon: string
}

export interface FeatureRegistryItem {
  id: OnboardingFeatureId
  pillar: FeaturePillarId
  title: string
  shortDescription: string
  description: string
  icon: string
  docsUrl: string
  docsExternal?: boolean
  appRoute: string
  setupCommands?: string[]
  optional: boolean
  permissionNote?: string
}

export const FEATURE_PILLARS: FeaturePillar[] = [
  {
    id: 'compute',
    title: 'Compute',
    tagline: 'Bring your own local Ollama hardware with outbound tunnels, capacity controls, and divided work.',
    icon: 'i-lucide-cpu',
  },
  {
    id: 'context',
    title: 'Context',
    tagline: 'Organize work across personal and shared workspaces, projects, instructions, storage, and opt-in memory.',
    icon: 'i-lucide-layers',
  },
  {
    id: 'capabilities',
    title: 'Capabilities',
    tagline: 'Opt into local repository coding, MCP tools, sandboxed folders, plugins, and authorized external apps.',
    icon: 'i-lucide-wrench',
  },
  {
    id: 'trust',
    title: 'Trust',
    tagline: 'Configure evidence tracking, deterministic and model-assisted verification, policies, and audit trails.',
    icon: 'i-lucide-shield-check',
  },
]

export const FEATURE_REGISTRY: FeatureRegistryItem[] = [
  {
    id: 'ollama-compute',
    pillar: 'compute',
    title: 'Local Ollama Compute & Routing',
    shortDescription: 'Run inference on your own desktop, workstation, or GPU server.',
    description: 'Connect one or more Ollama hosts over outbound authenticated tunnels with RAM/VRAM safety ceilings, capacity queues, shared model access, and divided work routing.',
    icon: 'i-lucide-cpu',
    docsUrl: '/doc/ollama-connector',
    appRoute: '/devices',
    setupCommands: ['lma auth login', 'lma connect --ollama'],
    optional: false,
    permissionNote: 'Device enrollment requires explicit browser or device-code approval.',
  },
  {
    id: 'workspaces-projects',
    pillar: 'context',
    title: 'Workspaces & Projects',
    shortDescription: 'Separate personal and shared projects with clear access boundaries.',
    description: 'Group conversations, instructions, model allowlists, and optional collaborators into scoped projects inside personal or shared workspaces.',
    icon: 'i-lucide-layers',
    docsUrl: '/doc/workspaces-and-projects',
    appRoute: '/workspaces',
    optional: false,
  },
  {
    id: 'local-storage',
    pillar: 'context',
    title: 'Hosted or Local Private Storage',
    shortDescription: 'Choose hosted gateway storage or an encrypted local data connector.',
    description: 'Store project chats and memories on the LMA server or keep them on your own machine with optional local encryption. Offline local stores never fall back silently to hosted storage.',
    icon: 'i-lucide-hard-drive',
    docsUrl: '/doc/private-data',
    appRoute: '/settings?tab=storage',
    setupCommands: ['lma data setup --encrypt', 'lma data connect'],
    optional: true,
    permissionNote: 'Residency is enforced per project; no silent migration or hosted fallback.',
  },
  {
    id: 'agent-memory',
    pillar: 'context',
    title: 'Opt-in Long-Term Memory',
    shortDescription: 'Recall durable preferences and project facts with candidate review.',
    description: 'Off by default. When enabled, LMA extracts candidate memories that you can review before confirmation, with independent chat and memory retention settings.',
    icon: 'i-lucide-brain',
    docsUrl: '/doc/chat-context',
    appRoute: '/settings?tab=memory',
    optional: true,
    permissionNote: 'Opt-in only; automatic confirmation stays off unless explicitly enabled.',
  },
  {
    id: 'custom-instructions',
    pillar: 'context',
    title: 'Custom Instructions',
    shortDescription: 'Guide response style, background context, and project conventions.',
    description: 'Configure global or project-scoped instructions that are sent with your prompts without storing personal details you do not want to share.',
    icon: 'i-lucide-sliders-horizontal',
    docsUrl: '/doc/chat-context',
    appRoute: '/settings?tab=instructions',
    optional: true,
  },
  {
    id: 'opencode',
    pillar: 'capabilities',
    title: 'OpenCode Repository Coding',
    shortDescription: 'Code against an approved local repository with reviewed diffs.',
    description: 'Run owner-authorized coding sessions against a local repository on your connector. Diffs are reviewed and command execution is disabled by default unless explicitly enabled on the connector.',
    icon: 'i-lucide-code-2',
    docsUrl: `${GITHUB_REPO_URL}/blob/main/docs/OPENCODE_WORKSPACE.md`,
    docsExternal: true,
    appRoute: '/opencode',
    setupCommands: [
      'lma opencode setup --repo /absolute/path/to/repo',
      'lma opencode status',
      'lma opencode connect',
    ],
    optional: true,
    permissionNote: 'Configured locally on your machine; command execution is off by default.',
  },
  {
    id: 'mcp-tools',
    pillar: 'capabilities',
    title: 'MCP Servers & Tool Policies',
    shortDescription: 'Connect local Model Context Protocol servers with per-tool approvals.',
    description: 'Register local MCP servers and govern tool execution with explicit per-tool approval policies, OAuth flows, and audit logs.',
    icon: 'i-lucide-wrench',
    docsUrl: '/doc/mcp-tools',
    appRoute: '/mcp',
    optional: true,
    permissionNote: 'Connecting a server never grants blanket tool approval.',
  },
  {
    id: 'plugins',
    pillar: 'capabilities',
    title: 'Plugins & Reusable Skills',
    shortDescription: 'Extend workflows with verified plugins and prompt skills.',
    description: 'Browse official presets or install connector plugins and prompt skills with explicit installation controls.',
    icon: 'i-lucide-blocks',
    docsUrl: '/doc/plugins',
    appRoute: '/plugins',
    optional: true,
    permissionNote: 'Remote plugin installs require explicit opt-in on the connector.',
  },
  {
    id: 'sandboxed-files',
    pillar: 'capabilities',
    title: 'Sandboxed Local Files',
    shortDescription: 'Expose one explicitly approved folder to chat and attachments.',
    description: 'Attach or edit files inside a strictly scoped root directory on your machine without exposing your full filesystem.',
    icon: 'i-lucide-folder-lock',
    docsUrl: '/doc/sandboxed-files',
    appRoute: '/files',
    setupCommands: ['lma files setup', 'lma files connect'],
    optional: true,
    permissionNote: 'Only folders explicitly approved on your local machine are accessible.',
  },
  {
    id: 'external-apps',
    pillar: 'capabilities',
    title: 'Sharing & Authorized External Apps',
    shortDescription: 'Share specific models or connect OAuth applications with budgets.',
    description: 'Grant scoped model access to collaborators or authorize external OAuth apps with explicit model allowlists and daily usage budgets.',
    icon: 'i-lucide-share-2',
    docsUrl: '/doc/sharing-and-apps',
    appRoute: '/settings?tab=sharing',
    optional: true,
    permissionNote: 'Every share and OAuth grant requires explicit user authorization.',
  },
  {
    id: 'reliability-verification',
    pillar: 'trust',
    title: 'Reliability & Verification Engine',
    shortDescription: 'Evidence tracking, deterministic checks, and optional verifier models.',
    description: 'Choose Off, Fast, Balanced, or Strict verification modes. Track tool receipts, citations, and bounded repair while keeping security and authorization active in every mode.',
    icon: 'i-lucide-shield-check',
    docsUrl: `${GITHUB_REPO_URL}/blob/main/docs/RELIABILITY.md`,
    docsExternal: true,
    appRoute: '/settings?tab=reliability',
    optional: true,
    permissionNote: 'Passing configured checks is not proof of factual truth; cross-device verification is off unless authorized.',
  },
]

export function getFeaturesByPillar(pillar: FeaturePillarId): FeatureRegistryItem[] {
  return FEATURE_REGISTRY.filter(f => f.pillar === pillar)
}

export function getFeatureById(id: OnboardingFeatureId): FeatureRegistryItem | undefined {
  return FEATURE_REGISTRY.find(f => f.id === id)
}
