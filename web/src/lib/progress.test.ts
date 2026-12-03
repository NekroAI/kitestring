import { test } from 'node:test'
import assert from 'node:assert/strict'
import { defaultOpen, progressByProject, roundDur } from './progress.ts'

const r = (code: string, status: string, extra: object = {}) => ({ code, title: code, status, priority: 'P2', updated_at: '2026-12-03T00:00:00Z', project_id: 'p1', project_name: 'kite', ...extra })

// 与需求页同一口径：只数四种流转状态，草稿、已完成、已搁置不算
test('按项目数四种状态', () => {
  const ps = progressByProject([
    r('R-1', 'in_progress'),
    r('R-2', 'ready'),
    r('R-3', 'ready'),
    r('R-4', 'blocked'),
    r('R-5', 'review'),
    r('R-6', 'draft'),
    r('R-7', 'done'),
    r('R-8', 'shelved'),
    r('R-9', 'in_progress', { project_id: 'p2', project_name: 'squad' }),
  ])
  assert.equal(ps.length, 2)
  assert.equal(ps[0].name, 'kite')
  assert.deepEqual(ps[0].counts, { in_progress: 1, ready: 2, blocked: 1, review: 1 })
  assert.equal(ps[0].total, 5)
  assert.deepEqual(ps[1].counts, { in_progress: 1, ready: 0, blocked: 0, review: 0 })
})

test('项目按条数排，没有项目的放最后', () => {
  const ps = progressByProject([r('R-1', 'ready', { project_id: '', project_name: '' }), r('R-2', 'ready', { project_id: 'b', project_name: 'b' }), r('R-3', 'ready', { project_id: 'a', project_name: 'a' }), r('R-4', 'review', { project_id: 'c', project_name: 'c' }), r('R-5', 'review', { project_id: 'c', project_name: 'c' })])
  assert.deepEqual(
    ps.map((p) => p.key),
    ['c', 'a', 'b', 'none'],
  )
})

// 待开始按优先级（与需求页一致），进行中按进入当前状态的先后，放得久的在前
test('列表排序', () => {
  const since: Record<string, string> = { 'R-1': '2026-12-03T02:00:00Z', 'R-2': '2026-12-03T01:00:00Z' }
  const ps = progressByProject(
    [r('R-1', 'in_progress'), r('R-2', 'in_progress'), r('R-3', 'ready', { priority: 'P3' }), r('R-4', 'ready', { priority: 'P0' })],
    (c) => since[c],
  )
  assert.deepEqual(
    ps[0].lists.in_progress.map((x) => x.code),
    ['R-2', 'R-1'],
  )
  assert.deepEqual(
    ps[0].lists.ready.map((x) => x.code),
    ['R-4', 'R-3'],
  )
})

test('默认展开', () => {
  const two = progressByProject([r('R-1', 'ready'), r('R-2', 'ready', { project_id: 'p2' })])
  assert.equal(defaultOpen(two, 'p1'), true)
  assert.equal(defaultOpen(two, 'p2'), true)
  const three = progressByProject([r('R-1', 'ready'), r('R-2', 'blocked', { project_id: 'p2' }), r('R-3', 'review', { project_id: 'p3' })])
  assert.equal(defaultOpen(three, 'p1'), false)
  assert.equal(defaultOpen(three, 'p2'), true)
  assert.equal(defaultOpen(three, 'p3'), false)
})

test('时长只取最大单位', () => {
  assert.deepEqual(roundDur(10e3), { unit: 'm', n: 1 })
  assert.deepEqual(roundDur(-5e3), { unit: 'm', n: 1 })
  assert.deepEqual(roundDur(19 * 60e3), { unit: 'm', n: 19 })
  assert.deepEqual(roundDur(150 * 60e3), { unit: 'h', n: 2 })
  assert.deepEqual(roundDur(50 * 3600e3), { unit: 'd', n: 2 })
})
