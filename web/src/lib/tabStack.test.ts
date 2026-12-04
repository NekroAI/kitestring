import { test } from 'node:test'
import assert from 'node:assert/strict'
import { nextLevel, parseLevel, switchPlan, tabOf } from './tabStack.ts'

test('tabOf：网址归到底部导航的哪一格（R-532）', () => {
  assert.equal(tabOf('/all/'), '')
  assert.equal(tabOf('/all'), '')
  assert.equal(tabOf('/'), '')
  assert.equal(tabOf('/all/requirements'), 'requirements')
  assert.equal(tabOf('/proj/01ABC/comms'), 'comms')
  assert.equal(tabOf('/w/01XYZ/shares/abc/edit'), 'shares')
  // 「更多」里的页面和全局页面
  assert.equal(tabOf('/all/assets'), 'more')
  assert.equal(tabOf('/proj/01ABC/usage'), 'more')
  // 连接（R-507）：胶囊满了，和资源库、用量一样归「更多」
  assert.equal(tabOf('/w/01XYZ/link'), 'more')
  assert.equal(tabOf('/all/more'), 'more')
  assert.equal(tabOf('/secrets'), 'more')
  assert.equal(tabOf('/settings'), 'more')
})

test('nextLevel：同一格里打开的页面深一步，切换导航页回到起点（R-532）', () => {
  const home = { tab: '', depth: 0 }
  // 工作台上打开需求详情（?r= 是 push）
  assert.deepEqual(nextLevel({ type: 'PUSH', switching: false, prev: home, tab: '' }), { tab: '', depth: 1 })
  // 再打开一层
  assert.deepEqual(nextLevel({ type: 'PUSH', switching: false, prev: { tab: '', depth: 1 }, tab: '' }), { tab: '', depth: 2 })
  // 底部导航切过来：起点
  assert.deepEqual(nextLevel({ type: 'REPLACE', switching: true, prev: { tab: '', depth: 2 }, tab: 'comms' }), { tab: 'comms', depth: 0 })
  // 同一格里改网址（筛选）：位置不变
  assert.deepEqual(nextLevel({ type: 'REPLACE', switching: false, prev: { tab: 'comms', depth: 1 }, tab: 'comms' }), { tab: 'comms', depth: 1 })
  // 后退回来：用记录里存着的
  assert.deepEqual(nextLevel({ type: 'POP', stored: { tab: 'requirements', depth: 1 }, switching: false, prev: home, tab: 'requirements' }), { tab: 'requirements', depth: 1 })
  // 从别处的链接进到另一格：那一格的起点
  assert.deepEqual(nextLevel({ type: 'PUSH', switching: false, prev: home, tab: 'shares' }), { tab: 'shares', depth: 0 })
})

test('switchPlan：切换时先退回这一格的起点，再换成新的一格（R-532）', () => {
  // 在工作台首页：直接换
  assert.deepEqual(switchPlan({ tab: '', depth: 0 }, 5, 'comms'), { back: 0, then: 'replace' })
  // 在工作台打开了两层详情：先退两步再换，左滑不会退回工作台
  assert.deepEqual(switchPlan({ tab: '', depth: 2 }, 5, 'comms'), { back: 2, then: 'replace' })
  // 点自己这一格：退回首页，不换
  assert.deepEqual(switchPlan({ tab: '', depth: 2 }, 5, ''), { back: 2, then: 'none' })
  // 历史里没那么多条（刷新后序号对不上）：原地换
  assert.deepEqual(switchPlan({ tab: '', depth: 3 }, 1, 'comms'), { back: 0, then: 'replace' })
  assert.deepEqual(switchPlan(undefined, undefined, 'comms'), { back: 0, then: 'replace' })
})

test('parseLevel：只认格式对的记录', () => {
  assert.deepEqual(parseLevel({ idx: 3, ksLevel: { tab: 'comms', depth: 1 } }), { tab: 'comms', depth: 1 })
  assert.equal(parseLevel({ idx: 3 }), undefined)
  assert.equal(parseLevel(null), undefined)
  assert.equal(parseLevel({ ksLevel: { tab: 1, depth: 'x' } }), undefined)
})
