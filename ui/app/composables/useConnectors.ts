import type { ConnectorStatusState, ConnectorSummary } from '~/types/api'

export interface ActiveChatRoute {
  connectorId: string
  connectorName: string
  model: string
}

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

export function useConnectors() {
  const api = useApi()
  const connectors = useState<ConnectorSummary[]>('lma-connectors', () => [])
  const stale = useState<boolean>('lma-connectors-stale', () => false)
  const lastUpdatedAt = useState<string | null>('lma-connectors-updated', () => null)
  const activeRoute = useState<ActiveChatRoute | null>('lma-active-chat-route', () => null)
  const loading = useState<boolean>('lma-connectors-loading', () => false)

  let eventSource: EventSource | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null

  async function refresh(): Promise<ConnectorSummary[]> {
    loading.value = true
    try {
      const data = await api.request<{ items?: ConnectorSummary[]; connectors?: ConnectorSummary[] } | ConnectorSummary[]>('/v1/connectors')
      const list = Array.isArray(data) ? data : (data.items ?? data.connectors ?? [])
      connectors.value = list
      stale.value = false
      lastUpdatedAt.value = new Date().toISOString()
      return list
    } catch {
      stale.value = true
      return connectors.value
    } finally {
      loading.value = false
    }
  }

  function connectEvents() {
    if (!import.meta.client || eventSource) return

    const handleEventData = (raw: string) => {
      try {
        const payload = JSON.parse(raw)
        const list = Array.isArray(payload.items)
          ? payload.items
          : Array.isArray(payload.connectors)
            ? payload.connectors
            : null
        if (list) {
          connectors.value = list
        } else if (payload.connector) {
          const idx = connectors.value.findIndex(c => c.id === payload.connector.id)
          if (idx >= 0) {
            connectors.value[idx] = payload.connector
          } else {
            connectors.value.push(payload.connector)
          }
        }
        stale.value = false
        lastUpdatedAt.value = new Date().toISOString()
      } catch {
        // Ignore malformed SSE heartbeats.
      }
    }

    const openStream = () => {
      try {
        eventSource = new EventSource(api.resolveUrl('/v1/connectors/events'), {
          withCredentials: true,
        })

        eventSource.onopen = () => {
          stale.value = false
        }

        eventSource.addEventListener('connectors.snapshot', (ev) => {
          handleEventData((ev as MessageEvent).data)
        })

        eventSource.onmessage = (ev) => {
          handleEventData(ev.data)
        }

        eventSource.onerror = () => {
          stale.value = true
          if (eventSource) {
            eventSource.close()
            eventSource = null
          }
          if (!reconnectTimer) {
            reconnectTimer = setTimeout(() => {
              reconnectTimer = null
              openStream()
            }, 5000)
          }
        }
      } catch {
        stale.value = true
      }
    }

    openStream()
  }

  function disconnectEvents() {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    if (eventSource) {
      eventSource.close()
      eventSource = null
    }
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

  return {
    connectors,
    stale,
    lastUpdatedAt,
    activeRoute,
    loading,
    aggregate,
    refresh,
    connectEvents,
    disconnectEvents,
  }
}
