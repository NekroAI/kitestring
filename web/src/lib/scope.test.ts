import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ALL, countByProject, entryScope, inScope, legacyTarget, outsideCount, parseScope, parseScopeKey, recentProjects, scopedPath, scopeKey, searchProjects, sectionOf, switchScopePath, writeDefault, type Scope } from './scope.ts'

const P = (id: string): Scope => ({ kind: 'project', id })
const W = (id: string): Scope => ({ kind: 'workspace', id })

test('范围前缀与路径', () => {
  assert.equal(scopedPath(ALL), '/all/')
  assert.equal(scopedPath(P('01ABC'), 'requirements'), '/proj/01ABC/requirements')
  assert.equal(scopedPath(W('w1'), 'shares/new', 'with=R-1'), '/w/w1/shares/new?with=R-1')
  assert.equal(scopedPath(P('a b'), '', '?r=R-2'), '/proj/a%20b/?r=R-2')
})

test('解析范围路径', () => {
  assert.deepEqual(parseScope('/all'), { scope: ALL, rest: '' })
  assert.deepEqual(parseScope('/all/'), { scope: ALL, rest: '' })
  assert.deepEqual(parseScope('/all/requirements'), { scope: ALL, rest: '/requirements' })
  assert.deepEqual(parseScope('/all/shares/new'), { scope: ALL, rest: '/shares/new' })
  assert.deepEqual(parseScope('/proj/01ABC'), { scope: P('01ABC'), rest: '' })
  assert.deepEqual(parseScope('/proj/01ABC/comms'), { scope: P('01ABC'), rest: '/comms' })
  assert.equal(sectionOf('/link'), 'link')
  assert.deepEqual(parseScope('/proj/a%20b/'), { scope: P('a b'), rest: '' })
  assert.deepEqual(parseScope('/w/w1/settings'), { scope: W('w1'), rest: '/settings' })
  assert.equal(parseScope('/proj'), null)
  assert.equal(parseScope('/w/'), null)
  assert.equal(parseScope('/allx'), null)
  assert.equal(parseScope('/requirements'), null)
  assert.equal(parseScope('/p/token/index.html'), null) // 原型沙箱不是范围
})

test('页面段', () => {
  assert.equal(sectionOf(''), '')
  assert.equal(sectionOf('/requirements'), 'requirements')
  assert.equal(sectionOf('/shares/abc/edit'), 'shares')
  assert.equal(sectionOf('/nope'), '')
  // 手机「更多」页（R-510）
  assert.equal(sectionOf('/more'), 'more')
  assert.equal(switchScopePath('/proj/p1/more', '', { kind: 'workspace', id: 'w1' }), '/w/w1/more')
  assert.equal(switchScopePath('/w/w1/more', '?r=R-1&x=1', ALL), '/all/more?r=R-1')
})

test('存储键往返', () => {
  for (const s of [ALL, P('x'), W('y')]) assert.deepEqual(parseScopeKey(scopeKey(s)), s)
  assert.equal(parseScopeKey(''), null)
  assert.equal(parseScopeKey('q:1'), null)
  assert.equal(parseScopeKey(null), null)
})

test('打开纸鸢的默认范围：本标签页 → 最后关闭的标签页 → 全部', () => {
  assert.deepEqual(entryScope('p:a', 'w:b'), P('a'))
  assert.deepEqual(entryScope(null, 'w:b'), W('b'))
  assert.deepEqual(entryScope(null, 'bad'), ALL)
  assert.deepEqual(entryScope(undefined, undefined), ALL)
})

test('换范围：保留页面和抽屉参数，丢掉页内参数', () => {
  assert.equal(switchScopePath('/proj/a/requirements', '?r=R-1&view=pool', P('b')), '/proj/b/requirements?r=R-1')
  assert.equal(switchScopePath('/proj/a/settings', '', ALL), '/all/')
  assert.equal(switchScopePath('/proj/a/settings', '', W('w')), '/w/w/settings')
  assert.equal(switchScopePath('/proj/a/shares/xyz/edit', '', ALL), '/all/shares')
  assert.equal(switchScopePath('/secrets', '?k=1&s=key', P('a')), '/proj/a/?s=key')
})

test('项目是否在范围里', () => {
  assert.equal(inScope(ALL, ''), true)
  assert.equal(inScope(P('a'), 'a'), true)
  assert.equal(inScope(P('a'), 'b'), false)
  assert.equal(inScope(P('a'), ''), false)
  assert.equal(inScope(W('w'), 'a', ['a', 'b']), true)
  assert.equal(inScope(W('w'), 'c', ['a', 'b']), false)
  assert.equal(inScope(W('w'), 'c'), true) // 成员表未到时先放行
})

test('旧链接跳转', () => {
  const fb = P('last')
  // 推送里的链接
  assert.equal(legacyTarget('/', '?s=c%3Aabc', fb), '/proj/last/?s=c%3Aabc')
  assert.equal(legacyTarget('/', '', ALL), '/all/')
  assert.equal(legacyTarget('/requirements', '?r=R-12', fb), '/proj/last/requirements?r=R-12')
  assert.equal(legacyTarget('/requirements', '?plan=P-3', ALL), '/all/requirements?plan=P-3')
  assert.equal(legacyTarget('/projects/01ABC', '', fb), '/proj/01ABC/')
  assert.equal(legacyTarget('/projects/01ABC/', '', fb), '/proj/01ABC/')
  assert.equal(legacyTarget('/projects', '', fb), '/all/')
  assert.equal(legacyTarget('/comms', '', fb), '/proj/last/comms')
  assert.equal(legacyTarget('/comms', '?project=01X&unsent=1', ALL), '/proj/01X/comms?unsent=1')
  // 以前通讯页的「连接」页签（R-507）：现在是单独的连接页，其余参数带着走
  assert.equal(legacyTarget('/comms', '?tab=link&addr=h1', fb), '/proj/last/link?addr=h1')
  assert.equal(legacyTarget('/comms', '?project=01X&tab=link', ALL), '/proj/01X/link')
  assert.equal(legacyTarget('/shares/abc', '', fb), '/proj/last/shares/abc')
  assert.equal(legacyTarget('/shares/new', '?with=R-1', ALL), '/all/shares/new?with=R-1')
  assert.equal(legacyTarget('/shares/abc/edit', '', ALL), '/all/shares/abc/edit')
  assert.equal(legacyTarget('/shares', '', ALL), '/all/shares')
  assert.equal(legacyTarget('/usage', '?pricing=1', ALL), '/all/usage?pricing=1')
  assert.equal(legacyTarget('/assets', '?p=01X&b=G1', ALL), '/proj/01X/assets?b=G1')
  assert.equal(legacyTarget('/assets', '', W('w')), '/w/w/assets')
  assert.equal(legacyTarget('/sessions', '', ALL), '/all/')
  assert.equal(legacyTarget('/decisions', '?d=D-1', ALL), '/all/?d=D-1')
  // 全局页面与新网址不动
  assert.equal(legacyTarget('/settings', '?tab=notify', fb), null)
  assert.equal(legacyTarget('/secrets', '?k=1', fb), null)
  assert.equal(legacyTarget('/proj/a/comms', '', fb), null)
  assert.equal(legacyTarget('/all', '', fb), null)
})

test('最近活跃的项目：沿用后端顺序取前几个，置顶的全列，隐藏的不列', () => {
  // 后端已排好：置顶在前，其余按最近活跃
  const list = [
    { id: 'p1', name: 'P1', pinned: true },
    { id: 'p2', name: 'P2', pinned: true },
    { id: 'b', name: 'B' },
    { id: 'c', name: 'C', hidden: true },
    { id: 'a', name: 'A' },
  ]
  assert.deepEqual(recentProjects(list, 5).map((p) => p.id), ['p1', 'p2', 'b', 'a'])
  assert.deepEqual(recentProjects(list, 1).map((p) => p.id), ['p1', 'p2'])
  assert.deepEqual(recentProjects(list, 3).map((p) => p.id), ['p1', 'p2', 'b'])
  assert.deepEqual(recentProjects(list, 5, 'c').map((p) => p.id), ['p1', 'p2', 'b', 'c', 'a'])
})

test('全部项目搜索：含隐藏项目，隐藏的排后', () => {
  const list = [
    { id: 'a', name: 'kite', remote: 'github.com/x/kite' },
    { id: 'b', name: 'other', remote: 'github.com/x/kitestring', hidden: true },
    { id: 'c', name: 'zzz' },
  ]
  assert.deepEqual(searchProjects(list, 'KITE').map((p) => p.id), ['a', 'b'])
  assert.deepEqual(searchProjects(list, '').map((p) => p.id), ['a', 'c', 'b'])
})

test('待处理按项目计数与范围外计数', () => {
  const items = [{ projectId: 'a' }, { projectId: 'a' }, { projectId: 'b' }, { projectId: '' }]
  assert.deepEqual([...countByProject(items)], [['a', 2], ['b', 1]])
  assert.equal(outsideCount(items, ALL), 0)
  assert.equal(outsideCount(items, P('a')), 2)
  assert.equal(outsideCount(items, W('w'), ['a', 'b']), 1)
})

test('写操作默认落点：单项目就是它，多项目范围用上次用的且须在候选里', () => {
  const p: Scope = { kind: 'project', id: 'A' }
  const w: Scope = { kind: 'workspace', id: 'W' }
  assert.equal(writeDefault(p, [], 'B'), 'A')
  assert.equal(writeDefault(ALL, ['A', 'B'], 'B'), 'B')
  assert.equal(writeDefault(ALL, ['A', 'B'], ''), undefined)
  assert.equal(writeDefault(w, ['A'], 'B'), undefined) // 上次用的不在工作空间里：不预选
  assert.equal(writeDefault(w, ['A', 'B'], 'B'), 'B')
  assert.equal(writeDefault(ALL, ['A'], null), undefined)
})
