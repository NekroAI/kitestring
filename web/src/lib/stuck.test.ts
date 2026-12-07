import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isManagedSession, stuckIdleLine } from './stuck.ts'

// R-665 退回意见：纸鸢托管的会话没有终端可回，不写「回到终端」；终端里的会话才写。
test('长时间空闲提醒条按会话类型写', () => {
  const managed = { tool: 'agy', auto_started: true }
  const term = { tool: 'agy' }
  const claude = { tool: 'claude', auto_started: true }
  assert.equal(isManagedSession(managed), true)
  assert.equal(isManagedSession({ tool: 'codex', auto_started: true }), true)
  assert.equal(isManagedSession(term), false)
  assert.equal(isManagedSession(claude), false)
  const m = stuckIdleLine(managed, '20 分钟', '15:22')
  assert.ok(!m.includes('终端'), m)
  assert.ok(m.includes('在下方发消息让会话继续'), m)
  assert.ok(stuckIdleLine(term, '20 分钟', '15:22').includes('回到终端'))
  assert.ok(stuckIdleLine(claude, '20 分钟', '15:22').includes('回到终端'))
  // R-678：托管 Codex 未待命时消息送不进去，不写「发消息让会话继续」
  const codex = stuckIdleLine({ tool: 'codex', auto_started: true }, '20 分钟', '15:22')
  assert.ok(!codex.includes('发消息') && !codex.includes('终端'), codex)
})
