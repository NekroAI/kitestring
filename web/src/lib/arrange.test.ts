import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { Arrangement } from '../api/client.ts'
import { arrangeNeedsReason, arrangeStripState, previewTip } from './arrange.ts'

function makeItem(overrides: Partial<Arrangement>): Arrangement {
  return {
    id: 'id-1',
    code: 'N-1',
    project_id: 'p1',
    project_name: '项目甲',
    text: '第一条安排',
    by_session: 'agy:s1',
    by_title: '设计会话',
    by_role: 'pm',
    created_at: '2026-11-30T02:00:00Z',
    expires_at: '',
    status: 'active',
    ...overrides,
  }
}

test('默认折叠：无论 1 条还是多条，open=false 时保持折叠态', () => {
  const one = [makeItem({ code: 'N-1' })]
  const three = [
    makeItem({ code: 'N-1', project_id: 'p1', project_name: 'rollcall-squad' }),
    makeItem({ code: 'N-2', project_id: 'p2', project_name: 'nekro-portal' }),
    makeItem({ code: 'N-3', project_id: 'p2', project_name: 'nekro-portal' }),
  ]
  const s1 = arrangeStripState(one, new Map(), false)
  assert.equal(s1.expanded, false)
  assert.equal(s1.list.length, 1)
  assert.equal(s1.multi, false)
  assert.equal(s1.head?.code, 'N-1')

  const s3 = arrangeStripState(three, new Map(), false)
  assert.equal(s3.expanded, false)
  assert.equal(s3.list.length, 3)
  assert.equal(s3.multi, true)
  assert.equal(s3.head?.code, 'N-1')
})

test('展开态与撤销至 0 条自动收起', () => {
  const one = [makeItem({ code: 'N-1' })]
  const expanded = arrangeStripState(one, new Map(), true)
  assert.equal(expanded.expanded, true)

  // 3 秒撤销期内（phase=wait）仍在列表里，展开态保持
  const waiting = arrangeStripState(one, new Map([['arrange:N-1', { phase: 'wait' }]]), true)
  assert.equal(waiting.list.length, 1)
  assert.equal(waiting.expanded, true)

  // 撤销期走完（phase=send）后剩 0 条，自动收起回到空态
  const done = arrangeStripState(one, new Map([['arrange:N-1', { phase: 'send' }]]), true)
  assert.equal(done.list.length, 0)
  assert.equal(done.expanded, false)
  assert.equal(done.head, undefined)
})

test('折叠态预览 hover 文案在跨多项目时带上项目名', () => {
  const item = makeItem({ project_name: 'rollcall-squad', text: 'R-12 验收合入后调整刷新频率' })
  assert.equal(previewTip(item, false, ' · '), 'R-12 验收合入后调整刷新频率')
  assert.equal(previewTip(item, true, ' · '), 'rollcall-squad · R-12 验收合入后调整刷新频率')
})

test('有效期超过 24 小时判定须填写延长理由（R-481）', () => {
  assert.equal(arrangeNeedsReason('2h'), false)
  assert.equal(arrangeNeedsReason('6h'), false)
  assert.equal(arrangeNeedsReason('24h'), false)
  assert.equal(arrangeNeedsReason('1d'), false)
  assert.equal(arrangeNeedsReason('25h'), true)
  assert.equal(arrangeNeedsReason('3d'), true)
})
