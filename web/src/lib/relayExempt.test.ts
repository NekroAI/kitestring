import { test } from 'node:test'
import assert from 'node:assert/strict'
import { canRelayExempt, canWebFreshRelay, RELAY_EXEMPT_PRESETS, relayExemptActive } from './relayExempt.ts'

test('canRelayExempt 与 relayExemptActive 判定边界正确', () => {
  const now = Date.parse('2026-12-02T10:00:00Z')
  const future = '2026-12-02T14:00:00Z'
  const past = '2026-12-02T09:00:00Z'

  assert.deepEqual([...RELAY_EXEMPT_PRESETS], [2, 4, 8, 12, 24])
  assert.equal(canRelayExempt({ state: 'parked', tool: 'agy' }), true)
  assert.equal(canRelayExempt({ state: 'parked', tool: 'dsh' }), false)
  assert.equal(canRelayExempt({ state: 'ended', tool: 'agy' }), false)
  assert.equal(canRelayExempt({ state: 'parked', tool: 'agy', retired_at: past }), false)
  assert.equal(canRelayExempt({ state: 'parked', tool: 'agy', stopped_at: past }), false)

  assert.equal(relayExemptActive({ state: 'running', tool: 'agy', relay_exempt_until: future }, now), true)
  assert.equal(relayExemptActive({ state: 'running', tool: 'agy', relay_exempt_until: past }, now), false)
  assert.equal(relayExemptActive({ state: 'ended', tool: 'agy', relay_exempt_until: future }, now), false)
  assert.equal(relayExemptActive({ state: 'running', tool: 'agy', retired_at: past, relay_exempt_until: future }, now), false)
})

test('canWebFreshRelay 仅在无主调度项目、无项目会话或主调度自身时放行', () => {
  assert.equal(canWebFreshRelay({ state: 'parked', tool: 'agy', project_id: 'p1', role: 'dev' }, false), true)
  assert.equal(canWebFreshRelay({ state: 'parked', tool: 'agy', project_id: 'p1', role: 'dev' }, true), false)
  assert.equal(canWebFreshRelay({ state: 'parked', tool: 'agy', project_id: 'p1', role: 'pm' }, true), true)
  assert.equal(canWebFreshRelay({ state: 'parked', tool: 'agy', project_id: '' }, true), true)
  assert.equal(canWebFreshRelay({ state: 'parked', tool: 'dsh', project_id: 'p1' }, false), false)
})
