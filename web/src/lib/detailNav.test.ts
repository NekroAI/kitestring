import { test } from 'node:test'
import assert from 'node:assert/strict'
import { closeMode, hasPanel, HistoryLog, stripPanel } from './detailNav.ts'

test('hasPanel：只认打开详情的参数', () => {
  assert.equal(hasPanel('?r=R-1'), true)
  assert.equal(hasPanel('?s=abc&tab=x'), true)
  assert.equal(hasPanel('?plan=P-3'), true)
  assert.equal(hasPanel('?a=r:R-1'), true)
  assert.equal(hasPanel('?d=D-9'), true)
  assert.equal(hasPanel('?bk=r:R-1&q=drafts'), false)
  assert.equal(hasPanel('?status=review'), false)
  assert.equal(hasPanel(''), false)
})

test('stripPanel：去掉详情参数，保留页面自己的参数', () => {
  assert.equal(stripPanel('?r=R-1'), '')
  assert.equal(stripPanel('?status=review&r=R-1&bk=d:D-2'), '?status=review')
  assert.equal(stripPanel('?r=R-3&q=drafts&qp=p1&view=pool'), '?view=pool')
  assert.equal(stripPanel(''), '')
})

test('closeMode：桌面照旧新加记录', () => {
  assert.equal(closeMode({ pathname: '/all/', search: '?r=R-1' }, { pathname: '/all/', search: '' }, false), 'push')
  assert.equal(closeMode({ pathname: '/all/', search: '?r=R-1' }, undefined, false), 'push')
})

test('closeMode：手机上从同一页打开的详情退回去', () => {
  // 工作台点开需求 → 返回回到工作台
  assert.equal(closeMode({ pathname: '/all/', search: '?r=R-1' }, { pathname: '/all/', search: '' }, true), 'pop')
  // 需求里点开会话 → 返回回到需求（上一条是另一件详情）
  assert.equal(closeMode({ pathname: '/proj/p1/requirements', search: '?s=k1' }, { pathname: '/proj/p1/requirements', search: '?r=R-2' }, true), 'pop')
})

test('closeMode：手机上直接进来的详情原地关掉', () => {
  // 分享的链接、推送：没有上一条
  assert.equal(closeMode({ pathname: '/proj/p1/requirements', search: '?r=R-1' }, undefined, true), 'replace')
  // 上一条是别的页面（在详情里切了范围之后）：不退到别的页面去
  assert.equal(closeMode({ pathname: '/proj/p2/', search: '?r=R-1' }, { pathname: '/proj/p1/', search: '?r=R-1' }, true), 'replace')
})

test('HistoryLog：按序号找上一条', () => {
  const h = new HistoryLog()
  h.record(0, { pathname: '/all/', search: '' })
  h.record(1, { pathname: '/all/', search: '?r=R-1' })
  assert.deepEqual(h.prev(1), { pathname: '/all/', search: '' })
  assert.equal(h.prev(0), undefined)
  assert.equal(h.prev(null), undefined)
  // 刷新后从中间开始：前面的记录不知道
  const g = new HistoryLog()
  g.record(5, { pathname: '/all/', search: '?r=R-1' })
  assert.equal(g.prev(5), undefined)
  // 同一序号被新记录替换（replace 或后退后再打开别的）
  h.record(1, { pathname: '/all/', search: '?s=k' })
  h.record(2, { pathname: '/all/', search: '?r=R-9' })
  assert.deepEqual(h.prev(2), { pathname: '/all/', search: '?s=k' })
})
