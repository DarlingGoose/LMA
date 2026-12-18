import assert from 'node:assert/strict'
import { activityRows, groupActivity, legacyActivityRows } from './activity.ts'

const base = { version: 1, turn_id: 'turn-1', timestamp: '2026-12-13T00:00:00Z', source: 'tool', kind: 'tool', operation_id: 'call-1', parent_id: 'turn-1', payload: { server_id: 'fixture', tool_name: 'read' } }
const started = { ...base, event_id: 'turn-1:1', activity_seq: 1, state: 'running' }
const finished = { ...base, event_id: 'turn-1:2', activity_seq: 2, state: 'succeeded' }
const late = { ...base, event_id: 'turn-1:3', activity_seq: 3, state: 'failed' }
const rejected = { ...base, operation_id: 'call-2', event_id: 'turn-1:4', activity_seq: 4, state: 'rejected' }
const final = { ...base, kind: 'turn', operation_id: 'turn-1', event_id: 'turn-1:5', activity_seq: 5, state: 'budget_exhausted', payload: { budget: 'rounds' } }
const afterFinal = { ...base, operation_id: 'call-3', event_id: 'turn-1:6', activity_seq: 6, state: 'running' }

const rows = activityRows([afterFinal, finished, started, finished, final, rejected, late])
assert.equal(rows.length, 3)
assert.equal(rows[0].operation_id, 'call-1')
assert.equal(rows[0].status, 'completed')
assert.equal(rows[1].operation_id, 'call-2')
assert.equal(rows[1].status, 'failed')
assert.equal(rows[2].label, 'rounds budget exhausted')

const oldRows = legacyActivityRows({ id: 'message-1', role: 'assistant', content: 'done', created_at: '2026-12-13T00:00:00Z', tool_calls: [{ call_id: 'old-call', server_id: 'fixture', tool_name: 'read', status: 'failed', summary: 'private result' }] })
assert.equal(oldRows.length, 1)
assert.equal(oldRows[0].operation_id, 'old-call')
assert.equal(oldRows[0].status, 'failed')
assert.ok(!JSON.stringify(oldRows).includes('private result'))

const many = []
let seq = 1
for (let i = 0; i < 12; i++) {
  const call = `repeat-${i}`
  many.push({ ...base, operation_id: call, event_id: `many:${seq}`, activity_seq: seq++, state: 'running' })
  many.push({ ...base, operation_id: call, event_id: `many:${seq}`, activity_seq: seq++, state: i < 10 ? 'succeeded' : 'rejected', payload: { ...base.payload, duration_ms: 120 + i, artifact_id: i === 0 ? 'artifact-one' : '' } })
}
many.push({ ...base, event_id: `many:${seq}`, activity_seq: seq++, kind: 'turn', operation_id: 'turn-1', state: 'succeeded' })
const twelve = activityRows(many)
assert.equal(twelve.length, 12)
assert.equal(twelve[0].duration_ms, 120)
assert.equal(twelve[0].artifact_id, 'artifact-one')
assert.equal(twelve[0].turn_outcome, 'succeeded')
const diagnosticRows = activityRows([
  { ...started, payload: { ...base.payload, argument_fields: 'count, video_id' } },
  { ...finished, state: 'failed', payload: { ...base.payload, failure_code: 'unavailable', transport_status: 'failed' } },
])
assert.equal(diagnosticRows[0].argument_fields, 'count, video_id')
assert.equal(diagnosticRows[0].failure_code, 'unavailable')
assert.equal(diagnosticRows[0].transport_status, 'failed')
const grouped = groupActivity(twelve)
assert.equal(grouped.length, 1)
assert.equal(grouped[0].calls.length, 12)
assert.equal(grouped[0].completed, 10)
assert.equal(grouped[0].rejected, 2)
assert.equal(grouped[0].failed, 0)
assert.deepEqual(grouped[0].calls.slice(10).map(call => call.operation_id), ['repeat-10', 'repeat-11'])

const mixed = [
  { ...twelve[0], id: 'a', operation_id: 'a' },
  { ...twelve[0], id: 'b', operation_id: 'b', tool_name: 'write' },
  { ...twelve[0], id: 'c', operation_id: 'c' },
  { ...twelve[0], id: 'd', operation_id: 'd', parent_id: 'other-turn' },
  { ...twelve[0], id: 'e', operation_id: 'e', server_id: '' },
]
assert.equal(groupActivity(mixed).length, 5)
assert.deepEqual(groupActivity(mixed).map(group => group.calls[0].id), ['a', 'b', 'c', 'd', 'e'])
const large = Array.from({ length: 1200 }, (_, i) => ({ ...twelve[0], id: `large-${i}`, operation_id: `large-${i}` }))
assert.equal(groupActivity(large)[0].calls.length, 1200)
