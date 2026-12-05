import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gridCols, singleBox } from './chatImages.ts'

test('单张图按比例限宽高，过长过宽的裁切，小图不放大', () => {
  assert.deepEqual(singleBox({ w: 1600, h: 900 }, false), { w: 280, ratio: 1600 / 900 })
  assert.equal(singleBox({ w: 900, h: 1600 }, false).w, Math.round(340 * 0.5625))
  assert.equal(singleBox({ w: 100, h: 2000 }, false).ratio, 0.4)
  assert.equal(singleBox({ w: 5000, h: 100 }, true).ratio, 2.5)
  assert.equal(singleBox({ w: 120, h: 120 }, false).w, 120)
  assert.equal(singleBox({ w: 20, h: 20 }, false).w, 96)
  assert.equal(singleBox(undefined, true).w, Math.round(Math.min(220, 280 * (4 / 3))))
})

test('宫格列数：2 张和 4 张两列，其余三列', () => {
  assert.deepEqual([1, 2, 3, 4, 5, 6, 9, 12].map(gridCols), [1, 2, 3, 2, 3, 3, 3, 3])
})
