import type { ConnectorStatusState, ConnectorSummary, OllamaModelInfo } from '~/types/api'

export type ConnectorDiscoveryState =
  | 'loading'
  | 'unreachable'
  | 'empty'
  | 'offline'
  | 'no_models'
  | 'at_capacity'
  | 'available'

export function classifyConnectorState(c: ConnectorSummary): ConnectorStatusState {
  if (!c.connected || !c.healthy) return 'offline'
  if ((c.queued_count ?? 0) > 0) return 'queued'
  if (c.capacity > 0 && c.active_count >= c.capacity) return 'at_capacity'
  if (c.active_count > 0) return 'working'
  return 'available'
}

export function connectorStateLabel(state: ConnectorStatusState): string {
  switch (state) {
    case 'available':
      return 'Available'
    case 'working':
      return 'Working'
    case 'at_capacity':
      return 'At capacity'
    case 'queued':
      return 'Queued'
    case 'offline':
      return 'Offline'
  }
}

export function extractConnectorOllamaModels(c: ConnectorSummary): OllamaModelInfo[] {
  const raw = c.capabilities?.ollama?.models
  if (!Array.isArray(raw) || raw.length === 0) return []
  const out: OllamaModelInfo[] = []
  for (const item of raw) {
    if (typeof item === 'string') {
      const name = item.trim()
      if (name) out.push({ name })
    } else if (item && typeof item.name === 'string' && item.name.trim()) {
      out.push({ ...item, name: item.name.trim() })
    }
  }
  return out
}

/**
 * Returns true only when a connector is online, healthy, not paused for inference,
 * and exposes at least one Ollama model. Files-only or MCP-only connectors return false.
 */
export function hasUsableOllamaModel(c: ConnectorSummary, allowedModels?: ReadonlySet<string>): boolean {
  if (!c.connected || !c.healthy || c.inference_paused) return false
  const models = extractConnectorOllamaModels(c)
  if (models.length === 0) return false
  if (!allowedModels || allowedModels.size === 0) return true
  return models.some(m => allowedModels.has(m.name.toLowerCase()))
}

/**
 * Counts permitted model routes (connector x model pairs) across online healthy
 * connectors that are not paused for inference.
 */
export function countPermittedModelRoutes(
  connectors: readonly ConnectorSummary[],
  allowedModels?: ReadonlySet<string>,
): { totalRoutes: number; ownedRoutes: number; sharedRoutes: number; uniqueModelNames: string[] } {
  let ownedRoutes = 0
  let sharedRoutes = 0
  const unique = new Set<string>()
  for (const c of connectors) {
    if (!c.connected || !c.healthy || c.inference_paused) continue
    const models = extractConnectorOllamaModels(c)
    const seenOnConnector = new Set<string>()
    for (const m of models) {
      const key = m.name.toLowerCase()
      if (allowedModels && allowedModels.size > 0 && !allowedModels.has(key)) continue
      if (seenOnConnector.has(key)) continue
      seenOnConnector.add(key)
      unique.add(m.name)
      if (c.shared) sharedRoutes++
      else ownedRoutes++
    }
  }
  return {
    totalRoutes: ownedRoutes + sharedRoutes,
    ownedRoutes,
    sharedRoutes,
    uniqueModelNames: Array.from(unique).sort((a, b) => a.localeCompare(b)),
  }
}

export function sortConnectorsStable(list: ConnectorSummary[]): ConnectorSummary[] {
  return [...list].sort((a, b) => {
    const sharedCmp = Number(Boolean(a.shared)) - Number(Boolean(b.shared))
    if (sharedCmp !== 0) return sharedCmp
    const onlineCmp = Number(Boolean(b.connected && b.healthy)) - Number(Boolean(a.connected && a.healthy))
    if (onlineCmp !== 0) return onlineCmp
    const connCmp = Number(Boolean(b.connected)) - Number(Boolean(a.connected))
    if (connCmp !== 0) return connCmp
    const nameCmp = (a.device_name || a.id).localeCompare(b.device_name || b.id, undefined, { sensitivity: 'base' })
    if (nameCmp !== 0) return nameCmp
    return a.id.localeCompare(b.id)
  })
}

export interface DiscoveryStateInput {
  connectors: readonly ConnectorSummary[]
  loading: boolean
  stale: boolean
  lastUpdatedAt: string | null
  allowedModels?: ReadonlySet<string>
}

export function classifyConnectorDiscoveryState(input: DiscoveryStateInput): ConnectorDiscoveryState {
  const { connectors, loading, stale, lastUpdatedAt, allowedModels } = input
  const hasSnapshot = lastUpdatedAt !== null

  if (!hasSnapshot) {
    if (loading) return 'loading'
    if (stale) return 'unreachable'
    return 'loading'
  }

  if (connectors.length === 0) {
    return 'empty'
  }

  const online = connectors.filter(c => c.connected && c.healthy)
  if (online.length === 0) {
    return 'offline'
  }

  const modelConnectors = online.filter(c => hasUsableOllamaModel(c, allowedModels))
  if (modelConnectors.length === 0) {
    return 'no_models'
  }

  const hasCapacity = modelConnectors.some((c) => {
    const s = classifyConnectorState(c)
    return s === 'available' || s === 'working'
  })
  if (!hasCapacity) {
    return 'at_capacity'
  }

  return 'available'
}
