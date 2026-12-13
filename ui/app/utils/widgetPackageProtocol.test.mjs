import { test } from 'node:test'
import assert from 'node:assert/strict'
import { verifyWidgetPackageMessage } from './widgetPackageProtocol.ts'

const frame = {}
const data = { protocol: 'lma-widget-v1', instance: 'instance-1', token: 'secret-1', kind: 'request', id: '1', method: 'getParameters' }
const event = overrides => ({ source: frame, origin: 'null', data, ...overrides })

test('accepts only the frame with the current instance and token', () => {
  assert.deepEqual(verifyWidgetPackageMessage(event(), frame, 'instance-1', 'secret-1'), data)
  assert.equal(verifyWidgetPackageMessage(event({ source: {} }), frame, 'instance-1', 'secret-1'), null)
  assert.equal(verifyWidgetPackageMessage(event({ origin: 'https://attacker.invalid' }), frame, 'instance-1', 'secret-1'), null)
  assert.equal(verifyWidgetPackageMessage(event(), frame, 'other-instance', 'secret-1'), null)
  assert.equal(verifyWidgetPackageMessage(event(), frame, 'instance-1', 'other-token'), null)
})

test('rejects oversized and malformed bridge messages', () => {
  assert.equal(verifyWidgetPackageMessage(event({ data: { ...data, args: 'x'.repeat(8192) } }), frame, 'instance-1', 'secret-1'), null)
  assert.equal(verifyWidgetPackageMessage(event({ data: [data] }), frame, 'instance-1', 'secret-1'), null)
  const cyclic = { ...data }; cyclic.self = cyclic
  assert.equal(verifyWidgetPackageMessage(event({ data: cyclic }), frame, 'instance-1', 'secret-1'), null)
})
