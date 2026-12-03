import { test } from 'node:test'
import assert from 'node:assert/strict'
import { intent, nearest, outside, shrink, slide } from './tabDrag.ts'

test('intent：横移 8px 起算拖动，竖移 10px 且比横移大算放弃（R-531）', () => {
  assert.equal(intent(3, 2), 'wait')
  assert.equal(intent(8, 2), 'drag')
  assert.equal(intent(-9, 4), 'drag')
  assert.equal(intent(4, 12), 'cancel')
  // 斜着拉、横向更多：仍是拖动
  assert.equal(intent(14, 11), 'drag')
})

test('slide：滑块跟着手指，夹在第一格和最后一格之间（R-531）', () => {
  // 每格 70px，五格；从第 2 格（下标 1）按下往右拖 50px
  assert.equal(slide(1, 50, 70, 5), 120)
  // 拖出两端被夹住
  assert.equal(slide(0, -40, 70, 5), 0)
  assert.equal(slide(4, 90, 70, 5), 280)
  // 捡起时滑块还在半路（离按下的格子差 -30px）：先带着差距
  assert.equal(slide(2, 10, 70, 5, -30), 120)
})

test('nearest：松手吸附到格子中线最近的一格（R-531）', () => {
  assert.equal(nearest(0, 70, 5), 0)
  assert.equal(nearest(34, 70, 5), 0)
  assert.equal(nearest(36, 70, 5), 1)
  assert.equal(nearest(120, 70, 5), 2)
  assert.equal(nearest(999, 70, 5), 4)
  assert.equal(nearest(-50, 70, 5), 0)
  assert.equal(nearest(10, 0, 5), 0)
})

test('shrink：捡起时的差距逐次收拢，到半像素以内归零', () => {
  assert.equal(shrink(-30), -18)
  assert.equal(shrink(0.4), 0)
  let c = 40
  for (let i = 0; i < 20; i++) c = shrink(c)
  assert.equal(c, 0)
})

test('outside：手指离开胶囊 36px 以外放弃拖动', () => {
  const r = { left: 12, right: 378, top: 770, bottom: 830 }
  assert.equal(outside(200, 800, r), false)
  assert.equal(outside(200, 740, r), false)
  assert.equal(outside(200, 730, r), true)
  assert.equal(outside(-30, 800, r), true)
})
