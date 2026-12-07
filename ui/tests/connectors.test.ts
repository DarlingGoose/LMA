import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import {
  classifyConnectorDiscoveryState,
  classifyConnectorState,
  countPermittedModelRoutes,
  hasUsableOllamaModel,
  sortConnectorsStable,
} from '../app/utils/connectors.ts'
import type { ConnectorSummary } from '../app/types/api.ts'

function makeConnector(overrides: Partial<ConnectorSummary> = {}): ConnectorSummary {
  return {
    id: 'conn-1',
    device_name: 'Desktop',
    connected: true,
    healthy: true,
    capacity: 2,
    active_count: 0,
    ...overrides,
  }
}

describe('ONB-01 connector discovery & model eligibility', () => {
  it('distinguishes loading and unreachable from confirmed empty', () => {
    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [],
        loading: true,
        stale: false,
        lastUpdatedAt: null,
      }),
      'loading',
    )

    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [],
        loading: false,
        stale: true,
        lastUpdatedAt: null,
      }),
      'unreachable',
    )

    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [],
        loading: false,
        stale: false,
        lastUpdatedAt: '2026-12-07T00:00:00Z',
      }),
      'empty',
    )
  })

  it('classifies offline-only connectors as offline', () => {
    const offline = makeConnector({ connected: false, healthy: false, capabilities: { ollama: { models: ['llama3'] } } })
    assert.equal(classifyConnectorState(offline), 'offline')
    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [offline],
        loading: false,
        stale: false,
        lastUpdatedAt: '2026-12-07T00:00:00Z',
      }),
      'offline',
    )
  })

  it('does not count files-only or MCP-only connectors as usable Ollama models', () => {
    const filesOnly = makeConnector({
      id: 'files-1',
      capabilities: { files: { enabled: true } },
    })
    const mcpOnly = makeConnector({
      id: 'mcp-1',
      capabilities: { mcp: { servers: [{ id: 's1', name: 'Local MCP', tools_count: 3 }] } },
    })
    const pausedInference = makeConnector({
      id: 'paused-1',
      inference_paused: true,
      capabilities: { ollama: { models: ['llama3'] } },
    })

    assert.equal(hasUsableOllamaModel(filesOnly), false)
    assert.equal(hasUsableOllamaModel(mcpOnly), false)
    assert.equal(hasUsableOllamaModel(pausedInference), false)

    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [filesOnly, mcpOnly, pausedInference],
        loading: false,
        stale: false,
        lastUpdatedAt: '2026-12-07T00:00:00Z',
      }),
      'no_models',
    )
  })

  it('classifies at-capacity and queued model connectors separately from available', () => {
    const busy = makeConnector({
      id: 'busy-1',
      capacity: 1,
      active_count: 1,
      capabilities: { ollama: { models: ['llama3'] } },
    })
    const queued = makeConnector({
      id: 'queued-1',
      capacity: 1,
      active_count: 1,
      queued_count: 2,
      capabilities: { ollama: { models: ['qwen2.5'] } },
    })

    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [busy, queued],
        loading: false,
        stale: false,
        lastUpdatedAt: '2026-12-07T00:00:00Z',
      }),
      'at_capacity',
    )
  })

  it('recognizes available owned and shared models and respects project allowlists', () => {
    const owned = makeConnector({
      id: 'owned-1',
      device_name: 'Workstation',
      capabilities: { ollama: { models: ['llama3:8b', { name: 'qwen2.5:14b' }] } },
    })
    const shared = makeConnector({
      id: 'shared-1',
      device_name: 'Team GPU',
      shared: true,
      capabilities: { ollama: { models: ['llama3:8b', 'deepseek-r1:32b'] } },
    })

    const summary = countPermittedModelRoutes([owned, shared])
    assert.equal(summary.ownedRoutes, 2)
    assert.equal(summary.sharedRoutes, 2)
    assert.equal(summary.totalRoutes, 4)
    assert.deepEqual(summary.uniqueModelNames, ['deepseek-r1:32b', 'llama3:8b', 'qwen2.5:14b'])

    const restricted = new Set(['deepseek-r1:32b'])
    const filtered = countPermittedModelRoutes([owned, shared], restricted)
    assert.equal(filtered.ownedRoutes, 0)
    assert.equal(filtered.sharedRoutes, 1)
    assert.equal(filtered.totalRoutes, 1)

    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [owned],
        loading: false,
        stale: false,
        lastUpdatedAt: '2026-12-07T00:00:00Z',
        allowedModels: restricted,
      }),
      'no_models',
    )
    assert.equal(
      classifyConnectorDiscoveryState({
        connectors: [owned, shared],
        loading: false,
        stale: false,
        lastUpdatedAt: '2026-12-07T00:00:00Z',
        allowedModels: restricted,
      }),
      'available',
    )
  })

  it('sorts connectors stably with owned before shared and online before offline', () => {
    const list = sortConnectorsStable([
      makeConnector({ id: '3', device_name: 'Shared Online', shared: true }),
      makeConnector({ id: '2', device_name: 'Owned Offline', connected: false, healthy: false }),
      makeConnector({ id: '1', device_name: 'Owned Online' }),
    ])
    assert.deepEqual(list.map(c => c.id), ['1', '2', '3'])
  })
})
