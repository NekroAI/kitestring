import { test } from 'node:test'
import assert from 'node:assert/strict'
import { allProjectsList, outsidePendingTarget, pinnedProjects, scopeMenu } from './scopeMenu.ts'

const proj = (id: string, o: { pinned_at?: string; hidden?: boolean; remote?: string } = {}) => ({ id, name: id, pinned: !!o.pinned_at, pinned_at: o.pinned_at, hidden: o.hidden, remote: o.remote })

test('空间切换：置顶按置顶先后、最近活跃不含置顶和隐藏', () => {
  // 后端顺序：置顶在前，其余按最近活跃
  const list = [proj('b', { pinned_at: '2026-12-02' }), proj('a', { pinned_at: '2026-12-01' }), proj('c'), proj('h', { hidden: true }), proj('d'), proj('e'), proj('f'), proj('g'), proj('x')]
  const spaces = [{ id: 'w1', name: '核心联动', project_ids: ['a', 'c'] }]
  const m = scopeMenu(list, spaces, '')
  assert.equal(m.searching, false)
  assert.deepEqual(m.pinned.map((p) => p.id), ['a', 'b'])
  assert.deepEqual(m.recent.map((p) => p.id), ['c', 'd', 'e', 'f', 'g'])
  assert.deepEqual(m.spaces.map((w) => w.id), ['w1'])
  assert.deepEqual(m.projects, [])
  // 当前范围是隐藏项目时照列
  assert.deepEqual(scopeMenu(list, spaces, '', 'h').recent.map((p) => p.id), ['c', 'h', 'd', 'e', 'f'])
  // 隐藏的置顶项目不列
  assert.deepEqual(pinnedProjects([proj('p', { pinned_at: '1', hidden: true })]).length, 0)
})

test('空间切换：搜索项目名、仓库地址和工作空间名', () => {
  const list = [proj('kitestring', { remote: 'git@example.com:me/ks.git' }), proj('rollcall'), proj('old-kite', { hidden: true })]
  const spaces = [{ id: 'w1', name: 'Kite 联动', project_ids: [] }, { id: 'w2', name: '游戏线', project_ids: [] }]
  const m = scopeMenu(list, spaces, ' KITE ')
  assert.equal(m.searching, true)
  assert.deepEqual(m.projects.map((p) => p.id), ['kitestring', 'old-kite']) // 隐藏的排在最后
  assert.deepEqual(m.spaces.map((w) => w.id), ['w1'])
  assert.deepEqual(m.pinned, [])
  assert.deepEqual(scopeMenu(list, spaces, 'me/ks').projects.map((p) => p.id), ['kitestring'])
  assert.deepEqual(scopeMenu(list, spaces, 'zzz').projects, [])
})

test('全部项目二级列表：隐藏的单独分组', () => {
  const list = [proj('a'), proj('h', { hidden: true }), proj('b')]
  const r = allProjectsList(list, '')
  assert.deepEqual(r.shown.map((p) => p.id), ['a', 'b'])
  assert.deepEqual(r.hidden.map((p) => p.id), ['h'])
  assert.deepEqual(allProjectsList(list, 'h').shown, [])
})

test('范围外待处理定位：优先主下拉（置顶 → 最近 → 工作空间），不在主下拉时进二级列表', () => {
  const list = [proj('p1', { pinned_at: '2026-12-01' }), proj('p2'), proj('p3'), proj('p4'), proj('p5'), proj('p6'), proj('p7')]
  const spaces = [
    { id: 'w1', name: '工作空间一', project_ids: ['p1', 'p2'] },
    { id: 'w2', name: '工作空间二', project_ids: ['p7'] },
  ]
  // 所有项目范围无范围外
  assert.equal(outsidePendingTarget(list, spaces, { kind: 'all' }, undefined, new Map([['p2', 2]])), null)
  // 当前在 p1，p2 在最近活跃中 -> 主下拉定位 p2
  assert.deepEqual(outsidePendingTarget(list, spaces, { kind: 'project', id: 'p1' }, undefined, new Map([['p1', 1], ['p2', 3]])), { kind: 'project', id: 'p2', inMenu: true })
  // 当前在 w1（含 p1/p2），只有 p7 有待处理且属于 w2 -> 主下拉定位 w2
  assert.deepEqual(outsidePendingTarget(list, spaces, { kind: 'workspace', id: 'w1' }, ['p1', 'p2'], new Map([['p7', 2]])), { kind: 'workspace', id: 'w2', inMenu: true })
  // 当前在 p1，只有 p7 有待处理且不属于任何工作空间 -> 主下拉里没有，进全部项目二级列表定位 p7
  assert.deepEqual(outsidePendingTarget(list, [], { kind: 'project', id: 'p1' }, undefined, new Map([['p7', 1]])), { kind: 'project', id: 'p7', inMenu: false })
})
