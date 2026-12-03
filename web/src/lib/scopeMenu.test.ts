import { test } from 'node:test'
import assert from 'node:assert/strict'
import { allProjectsList, pinnedProjects, scopeMenu } from './scopeMenu.ts'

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
