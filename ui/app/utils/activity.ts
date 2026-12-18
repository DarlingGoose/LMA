import type { ActivityEventItem, ActivityEventV1, ChatMessage } from '../types/api'

const terminalStates = new Set(['succeeded', 'failed', 'rejected', 'cancelled', 'interrupted', 'budget_exhausted'])

/** Fold versioned activity events into one visible row per operation. */
export function activityRows(events: ActivityEventV1[]): ActivityEventItem[] {
  const ordered = [...events].sort((a, b) => a.activity_seq - b.activity_seq)
  const seen = new Set<string>()
  const terminal = new Set<string>()
  const rows: ActivityEventItem[] = []
  const byId = new Map<string, ActivityEventItem>()

  for (const event of ordered) {
    if (event.version !== 1 || !event.event_id || !event.turn_id || !event.operation_id || seen.has(event.event_id)) continue
    if (terminal.has(event.turn_id) || terminal.has(event.operation_id)) continue
    seen.add(event.event_id)

    let key = event.operation_id
    let kind: ActivityEventItem['kind']
    let label: string
    const name = String(event.payload?.tool_name || 'tool')
    switch (event.kind) {
      case 'phase':
        key += ':phase'
        kind = 'status'
        label = String(event.payload?.phase || 'Working').replace(/_/g, ' ')
        break
      case 'tool':
        kind = 'tool'
        label = event.state === 'approval_required' ? `Waiting for approval: ${name}`
          : event.state === 'rejected' ? `Tool rejected: ${name}`
            : event.state === 'failed' ? `Tool failed: ${name}`
              : event.state === 'succeeded' ? `Tool finished: ${name}`
                : `Calling tool ${String(event.payload?.server_id || '')}/${name}`
        break
      case 'verification':
        kind = 'verification'
        label = event.state === 'running' ? 'Verifying response' : `Verification ${event.state}`
        break
      case 'retrieval':
        kind = 'retrieval'
        label = event.state === 'failed' ? 'Evidence retrieval failed' : 'Evidence retrieved'
        break
      case 'repair':
        kind = 'repair'
        label = 'Repairing response'
        break
      case 'compaction':
        kind = 'compaction'
        label = `Context compaction ${event.state}`
        break
      case 'turn':
        if (event.state === 'succeeded') {
          terminal.add(event.operation_id)
          for (const row of rows) row.turn_outcome = 'succeeded'
          if (rows.length) rows[rows.length - 1]!.timestamp = event.timestamp
          continue
        }
        kind = event.state === 'cancelled' ? 'cancelled' : 'error'
        label = event.state === 'budget_exhausted'
          ? `${String(event.payload?.budget || 'Tool')} budget exhausted`
          : event.state === 'cancelled' ? 'Stopped' : 'Response interrupted'
        break
      default:
        continue
    }

    const status: ActivityEventItem['status'] = terminalStates.has(event.state)
      ? (event.state === 'succeeded' || event.state === 'cancelled' ? 'completed' : 'failed')
      : 'running'
    const existing = byId.get(key)
    if (existing) {
      existing.label = label
      existing.status = status
      existing.seq = event.activity_seq
      existing.timestamp = event.timestamp
      existing.duration_ms = typeof event.payload?.duration_ms === 'number' ? event.payload.duration_ms : existing.duration_ms
      existing.outcome = event.state
      existing.artifact_id = typeof event.payload?.artifact_id === 'string' ? event.payload.artifact_id : existing.artifact_id
      existing.argument_fields = typeof event.payload?.argument_fields === 'string' ? event.payload.argument_fields : existing.argument_fields
      existing.failure_code = typeof event.payload?.failure_code === 'string' ? event.payload.failure_code : existing.failure_code
      existing.transport_status = typeof event.payload?.transport_status === 'string' ? event.payload.transport_status : existing.transport_status
    } else {
      const row: ActivityEventItem = {
        id: key, operation_id: event.operation_id, seq: event.activity_seq,
        kind, label, detail: event.kind === 'turn' ? label : undefined, status, timestamp: event.timestamp,
        started_at: event.timestamp,
        parent_id: event.parent_id,
        server_id: event.kind === 'tool' ? String(event.payload?.server_id || '') : undefined,
        tool_name: event.kind === 'tool' ? name : undefined,
        connector_id: event.kind === 'tool' ? String(event.payload?.connector_id || '') : undefined,
        duration_ms: typeof event.payload?.duration_ms === 'number' ? event.payload.duration_ms : undefined,
        outcome: event.state,
        artifact_id: typeof event.payload?.artifact_id === 'string' ? event.payload.artifact_id : undefined,
        argument_fields: typeof event.payload?.argument_fields === 'string' ? event.payload.argument_fields : undefined,
        failure_code: typeof event.payload?.failure_code === 'string' ? event.payload.failure_code : undefined,
        transport_status: typeof event.payload?.transport_status === 'string' ? event.payload.transport_status : undefined,
      }
      byId.set(key, row)
      rows.push(row)
    }
    if (terminalStates.has(event.state) && event.kind !== 'phase') terminal.add(event.operation_id)
    if (event.kind === 'turn') for (const row of rows) row.turn_outcome = event.state
  }
  return rows
}

/** Read-only adapter for chat messages saved before activity events existed. */
export function legacyActivityRows(message: ChatMessage): ActivityEventItem[] {
  const rows: ActivityEventItem[] = (message.tool_calls || []).map((call, index) => ({
    id: call.call_id || `${message.id}:tool:${index}`,
    operation_id: call.call_id,
    kind: 'tool',
    label: call.status === 'failed' ? `Tool failed: ${call.tool_name}` : `Tool finished: ${call.tool_name}`,
    status: call.status === 'failed' ? 'failed' : 'completed',
    timestamp: message.created_at || '',
    server_id: call.server_id,
    tool_name: call.tool_name,
    connector_id: call.connector_id,
    duration_ms: call.duration_ms,
    outcome: call.status === 'failed' ? 'failed' : 'succeeded',
  }))
  if (message.interrupted) rows.push({
    id: `${message.id}:interrupted`, kind: 'error', label: 'Response interrupted', status: 'failed', timestamp: message.created_at || '',
  })
  return rows
}

export interface ActivityGroup {
  id: string
  kind: 'tools' | 'event'
  label: string
  calls: ActivityEventItem[]
  completed: number
  failed: number
  rejected: number
  running: number
}

/** Adjacent calls sharing exact tool identity and parent form one group. */
export function groupActivity(rows: ActivityEventItem[]): ActivityGroup[] {
  const groups: ActivityGroup[] = []
  for (const row of rows) {
    if (row.kind === 'status' || row.kind === 'connection') continue
    const last = groups[groups.length - 1]
    const identity = row.kind === 'tool' && row.server_id && row.tool_name
      ? JSON.stringify([row.parent_id || '', row.connector_id || '', row.server_id, row.tool_name]) : ''
    const group = identity && last?.kind === 'tools' && last.id.startsWith(`${identity}:`) ? last : null
    if (group) group.calls.push(row)
    else groups.push({ id: identity ? `${identity}:${row.id}` : row.id, kind: identity ? 'tools' : 'event', label: identity ? `${row.server_id}/${row.tool_name}` : row.label, calls: [row], completed: 0, failed: 0, rejected: 0, running: 0 })
  }
  for (const group of groups) for (const call of group.calls) {
    if (call.outcome === 'rejected' || call.outcome === 'cancelled' || call.outcome === 'interrupted') group.rejected++
    else if (call.status === 'failed') group.failed++
    else if (call.status === 'running') group.running++
    else group.completed++
  }
  return groups
}
