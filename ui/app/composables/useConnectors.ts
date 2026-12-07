import type { ConnectorStatusState, ConnectorSummary } from '~/types/api'
import {
  classifyConnectorDiscoveryState,
  classifyConnectorState,
  countPermittedModelRoutes,
  sortConnectorsStable,
} from '~/utils/connectors'

export interface ActiveChatRoute {
  connectorId: string
  connectorName: string
  model: string
}

// Module-scoped client singleton for SSE and account-generation guarding.
let sharedEventSource: EventSource | null = null
let sharedReconnectTimer: ReturnType<typeof setTimeout> | null = null
let stateGeneration = 0

export function useConnectors() {
  const api = useApi()
  const connectors = useState<ConnectorSummary[]>('lma-connectors', () => [])
  const stale = useState<boolean>('lma-connectors-stale', () => false)
  const lastUpdatedAt = useState<string | null>('lma-connectors-updated', () => null)
  const activeRoute = useState<ActiveChatRoute | null>('lma-active-chat-route', () => null)
  const loading = useState<boolean>('lma-connectors-loading', () => false)
  const error = useState<string | null>('lma-connectors-error', () => null)

  const hasValidSnapshot = computed(() => lastUpdatedAt.value !== null)

  async function refresh(): Promise<ConnectorSummary[]> {
    const gen = stateGeneration
    loading.value = true
    try {
      const data = await api.request<{ items?: ConnectorSummary[]; connectors?: ConnectorSummary[] } | ConnectorSummary[]>('/v1/connectors')
      if (gen !== stateGeneration) {
        return connectors.value
      }
      const list = sortConnectorsStable(Array.isArray(data) ? data : (data.items ?? data.connectors ?? []))
      connectors.value = list
      stale.value = false
      error.value = null
      lastUpdatedAt.value = new Date().toISOString()
      return list
    } catch (err) {
      if (gen !== stateGeneration) {
        return connectors.value
      }
      stale.value = true
      error.value = err instanceof Error ? err.message : 'Unable to reach connector status API'
      return connectors.value
    } finally {
      if (gen === stateGeneration) {
        loading.value = false
      }
    }
  }

  function disconnectEvents() {
    if (sharedReconnectTimer) {
      clearTimeout(sharedReconnectTimer)
      sharedReconnectTimer = null
    }
    if (sharedEventSource) {
      sharedEventSource.close()
      sharedEventSource = null
    }
  }

  function reset() {
    stateGeneration++
    disconnectEvents()
    connectors.value = []
    stale.value = false
    lastUpdatedAt.value = null
    activeRoute.value = null
    loading.value = false
    error.value = null
  }

  function connectEvents() {
    if (!import.meta.client || sharedEventSource) return
    const gen = stateGeneration

    const handleEventData = (raw: string) => {
      if (gen !== stateGeneration) return
      try {
        const payload = JSON.parse(raw)
        if (!payload || typeof payload !== 'object') return
        const list = Array.isArray(payload.items)
          ? payload.items
          : Array.isArray(payload.connectors)
            ? payload.connectors
            : null
        if (list) {
          connectors.value = sortConnectorsStable(list)
          stale.value = false
          error.value = null
          lastUpdatedAt.value = new Date().toISOString()
        } else if (payload.connector && typeof payload.connector === 'object') {
          // Only apply incremental updates once a valid snapshot exists; otherwise trigger a full refresh.
          if (lastUpdatedAt.value === null) {
            void refresh()
            return
          }
          const next = [...connectors.value]
          const idx = next.findIndex(c => c.id === payload.connector.id)
          if (idx >= 0) {
            next[idx] = payload.connector
          } else {
            next.push(payload.connector)
          }
          connectors.value = sortConnectorsStable(next)
          stale.value = false
          error.value = null
          lastUpdatedAt.value = new Date().toISOString()
        }
      } catch {
        // Ignore malformed SSE heartbeats.
      }
    }

    const openStream = () => {
      if (gen !== stateGeneration) return
      try {
        sharedEventSource = new EventSource(api.resolveUrl('/v1/connectors/events'), {
          withCredentials: true,
        })

        // Do not clear stale on open before a valid snapshot is received.
        sharedEventSource.addEventListener('connectors.snapshot', (ev) => {
          handleEventData((ev as MessageEvent).data)
        })

        sharedEventSource.onmessage = (ev) => {
          handleEventData(ev.data)
        }

        sharedEventSource.onerror = () => {
          if (gen !== stateGeneration) {
            disconnectEvents()
            return
          }
          stale.value = true
          if (sharedEventSource) {
            sharedEventSource.close()
            sharedEventSource = null
          }
          if (!sharedReconnectTimer) {
            sharedReconnectTimer = setTimeout(() => {
              sharedReconnectTimer = null
              openStream()
            }, 5000)
          }
        }
      } catch {
        if (gen === stateGeneration) {
          stale.value = true
        }
      }
    }

    openStream()
  }

  const aggregate = computed(() => {
    let available = 0
    let working = 0
    let atCapacity = 0
    let queued = 0
    let offline = 0

    for (const c of connectors.value) {
      const s = classifyConnectorState(c)
      if (s === 'available') available++
      else if (s === 'working') working++
      else if (s === 'at_capacity') atCapacity++
      else if (s === 'queued') queued++
      else offline++
    }

    const online = available + working + atCapacity + queued
    let headlineState: ConnectorStatusState = 'offline'
    if (queued > 0) headlineState = 'queued'
    else if (atCapacity > 0) headlineState = 'at_capacity'
    else if (working > 0) headlineState = 'working'
    else if (available > 0) headlineState = 'available'

    return {
      total: connectors.value.length,
      online,
      available,
      working,
      atCapacity,
      queued,
      offline,
      headlineState,
    }
  })

  const modelSummary = computed(() => countPermittedModelRoutes(connectors.value))

  const discoveryState = computed(() =>
    classifyConnectorDiscoveryState({
      connectors: connectors.value,
      loading: loading.value,
      stale: stale.value,
      lastUpdatedAt: lastUpdatedAt.value,
    }),
  )

  return {
    connectors,
    stale,
    lastUpdatedAt,
    hasValidSnapshot,
    activeRoute,
    loading,
    error,
    aggregate,
    modelSummary,
    discoveryState,
    refresh,
    connectEvents,
    disconnectEvents,
    reset,
  }
}
