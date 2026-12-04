import { test } from 'node:test'
import assert from 'node:assert/strict'
import { fitRows, recentQueryLimit } from './recentFit.ts'

test('fitRows：按行高算条数，至少 4 条', () => {
  assert.equal(fitRows(245, 44.4), 5)
  assert.equal(fitRows(220, 44.4), 4)
  assert.equal(fitRows(100, 44.4), 4)
  assert.equal(fitRows(600, 29), 20)
})

test('fitRows：首行在进场动画中量到很矮或量不到时按最小行高算', () => {
  assert.equal(fitRows(300, 3), fitRows(300, 29))
  assert.equal(fitRows(300, 0), 10)
  assert.equal(fitRows(300, undefined), 10)
})

test('recentQueryLimit：非填满模式用给定条数', () => {
  assert.equal(recentQueryLimit(false, 7, 14), 14)
})

test('recentQueryLimit：填满模式按 20 取整，显示条数小幅变化不换查询（R-562）', () => {
  assert.equal(recentQueryLimit(true, 0, 14), 20)
  assert.equal(recentQueryLimit(true, 4, 14), 20)
  assert.equal(recentQueryLimit(true, 5, 14), 20)
  assert.equal(recentQueryLimit(true, 20, 14), 20)
  assert.equal(recentQueryLimit(true, 21, 14), 40)
})
