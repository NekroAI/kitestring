import { test } from 'node:test'
import assert from 'node:assert/strict'
import { buildDecWindow, DEC_INDEX_LIMIT, isHistoricalDecRef } from './refdec.ts'

test('未满 500 条时不将索引外的 D-x 误判为历史决策', () => {
  const win = buildDecWindow(['D-10', 'D-9', 'D-8'])
  assert.equal(win.truncated, false)
  assert.equal(isHistoricalDecRef('D-1', win), false)
  assert.equal(isHistoricalDecRef('D-999', win), false)
})

test('满 500 条时序号小于窗口下限的历史 D-x 可点击，非法或超上限的不误伤', () => {
  const codes = Array.from({ length: DEC_INDEX_LIMIT }, (_, i) => `D-${1200 - i}`) // D-1200 .. D-701
  const win = buildDecWindow(codes)
  assert.equal(win.truncated, true)
  assert.equal(win.minSeq, 701)

  assert.equal(isHistoricalDecRef('D-1', win), true)
  assert.equal(isHistoricalDecRef('D-700', win), true)
  assert.equal(isHistoricalDecRef('D-701', win), false)
  assert.equal(isHistoricalDecRef('D-999999', win), false)
  assert.equal(isHistoricalDecRef('D-0', win), false)
  assert.equal(isHistoricalDecRef('R-10', win), false)
  assert.equal(isHistoricalDecRef('D-10', null), false)
})
