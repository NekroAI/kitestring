import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isManagedSession, stalledLine, stallShowing, stallText, stuckIdleLine } from './stuck.ts'

// R-665 退回意见：纸鸢托管的会话没有终端可回，不写「回到终端」；终端里的会话才写。
test('无进展提醒条按会话类型写', () => {
  const managed = { tool: 'agy', auto_started: true }
  const term = { tool: 'agy' }
  const claude = { tool: 'claude', auto_started: true }
  assert.equal(isManagedSession(managed), true)
  assert.equal(isManagedSession({ tool: 'codex', auto_started: true }), true)
  assert.equal(isManagedSession(term), false)
  assert.equal(isManagedSession(claude), false)
  const m = stuckIdleLine(managed, '20 分钟', '15:22')
  assert.ok(!m.includes('终端'), m)
  assert.ok(m.startsWith('无进展'), m)
  assert.ok(m.includes('在下方发消息让会话继续'), m)
  assert.ok(stuckIdleLine(term, '20 分钟', '15:22').includes('回到终端'))
  assert.ok(stuckIdleLine(claude, '20 分钟', '15:22').includes('回到终端'))
  // R-678：托管 Codex 未待命时消息送不进去，不写「发消息让会话继续」
  const codex = stuckIdleLine({ tool: 'codex', auto_started: true }, '20 分钟', '15:22')
  assert.ok(!codex.includes('发消息') && !codex.includes('终端'), codex)
  // R-679：进行中需求的处理会话无进展
  const st = stalledLine(managed, '3 分钟', 'R-676')
  assert.ok(st.startsWith('无进展 3 分钟') && st.includes('R-676') && !st.includes('终端'), st)
  assert.ok(stalledLine(term, '3 分钟', 'R-676').includes('回到终端'))
  assert.ok(!stalledLine({ tool: 'codex', auto_started: true }, '3 分钟', 'R-676').includes('发消息'))
})

// R-679：需求上的无进展：写明哪个会话、停了多久、停在哪；跨项目写会话所在项目；恢复后 10 分钟内显示已恢复。
test('需求无进展的显示', () => {
  const now = Date.parse('2026-12-07T12:00:00Z')
  const st = { session: 'agy:1', name: 'assets-agy', why: 'reply', since: '2026-12-07T11:48:00Z' }
  assert.equal(stallShowing('in_progress', st, now), 'stalled')
  assert.equal(stallShowing('review', st, now), '')
  assert.equal(stallShowing('in_progress', null, now), '')
  assert.equal(stallShowing('in_progress', { ...st, recovered_at: '2026-12-07T11:55:00Z' }, now), 'recovered')
  assert.equal(stallShowing('in_progress', { ...st, recovered_at: '2026-12-07T11:40:00Z' }, now), '')
  const role = (r: string) => (r === 'pm' ? '主调度' : r)
  assert.equal(stallText(st, '12 分钟', role), '「assets-agy」无进展 12 分钟：本轮已结束，未待命')
  assert.equal(stallText({ ...st, project_name: 'rollcall-assets', why: 'parked' }, '12 分钟', role), '「assets-agy」（项目「rollcall-assets」）无进展 12 分钟：待命，没有运行中的后台命令或子任务')
  assert.equal(stallText({ ...st, why: 'ended', muted_by: 'pm', mute_reason: '在等外部账号' }, '1 分钟', role), '「assets-agy」无进展 1 分钟：已结束。主调度已暂停提醒：在等外部账号')
})
