import { test } from 'node:test'
import assert from 'node:assert/strict'
import { canKeepOnline, deadlineTime, KEEP_ONLINE_PRESETS, keepOnlineActive } from './keepOnline.ts'

test('deadlineTime：当天显示 HH:MM，同一年跨天显示 M 月 D 日 HH:MM，跨年显示完整日期', () => {
  const now = new Date(2026, 11, 1, 10, 0, 0).getTime() // 2026-12-01 10:00
  const today = new Date(2026, 11, 1, 18, 5, 0).toISOString()
  const tomorrow = new Date(2026, 11, 2, 9, 30, 0).toISOString()
  const nextYear = new Date(2027, 0, 3, 8, 0, 0).toISOString()

  assert.equal(deadlineTime(today, now), '18:05')
  assert.equal(deadlineTime(tomorrow, now), '12 月 2 日 09:30')
  assert.equal(deadlineTime(nextYear, now), '2027 年 1 月 3 日 08:00')
  assert.equal(deadlineTime('', now), '')
  assert.equal(deadlineTime(null, now), '')
})

test('canKeepOnline 与 keepOnlineActive：排除已结束、DSH、已停下与已过期', () => {
  const now = Date.parse('2026-12-01T10:00:00Z')
  const future = '2026-12-01T12:00:00Z'
  const past = '2026-12-01T09:00:00Z'

  assert.deepEqual([...KEEP_ONLINE_PRESETS], [2, 4, 8, 12, 24])
  assert.equal(canKeepOnline({ state: 'parked', tool: 'claude' }), true)
  assert.equal(canKeepOnline({ state: 'waiting_reply', tool: 'codex' }), true)
  assert.equal(canKeepOnline({ state: 'idle', tool: 'agy' }), true)
  assert.equal(canKeepOnline({ state: 'parked', tool: 'dsh' }), false)
  assert.equal(canKeepOnline({ state: 'ended', tool: 'claude' }), false)
  assert.equal(canKeepOnline({ state: 'parked', tool: 'claude', stopped_at: past }), false)

  assert.equal(keepOnlineActive({ state: 'parked', tool: 'claude', keep_online_until: future }, now), true)
  assert.equal(keepOnlineActive({ state: 'parked', tool: 'claude', keep_online_until: past }, now), false)
  assert.equal(keepOnlineActive({ state: 'ended', tool: 'claude', keep_online_until: future }, now), false)
  assert.equal(keepOnlineActive({ state: 'parked', tool: 'claude', stopped_at: past, keep_online_until: future }, now), false)
})
