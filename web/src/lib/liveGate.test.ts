import { test } from 'node:test'
import assert from 'node:assert/strict'
import { flushDelay, MAX_WAIT, SETTLE } from './liveGate.ts'

test('flushDelay：没在操作时推送一来就补拉（R-531）', () => {
  assert.equal(flushDelay({ now: 10_000, active: false, lastInput: 0, since: 10_000 }), 0)
})

test('flushDelay：手指按着或刚滚过，等停手后再拉', () => {
  // 100ms 前刚滚过：再等 150ms
  assert.equal(flushDelay({ now: 10_000, active: false, lastInput: 9_900, since: 10_000 }), SETTLE - 100)
  // 手指还按着：过一会儿再看
  assert.equal(flushDelay({ now: 10_000, active: true, lastInput: 10_000, since: 10_000 }), SETTLE)
})

test('flushDelay：一直在滑也最多攒 2 秒', () => {
  assert.equal(flushDelay({ now: 10_000 + MAX_WAIT, active: true, lastInput: 10_000 + MAX_WAIT, since: 10_000 }), 0)
  assert.equal(flushDelay({ now: 11_900, active: true, lastInput: 11_900, since: 10_000 }), 100)
})
