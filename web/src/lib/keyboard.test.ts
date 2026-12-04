import { test } from 'node:test'
import assert from 'node:assert/strict'
import { blocksTouch, isTextField, keyboardBox, keyboardMode, keyboardOpen, revealDelta } from './keyboard.ts'

test('isTextField：只认会弹键盘的输入框', () => {
  assert.equal(isTextField('textarea', '', false), true)
  assert.equal(isTextField('INPUT', 'text', false), true)
  assert.equal(isTextField('input', 'search', false), true)
  assert.equal(isTextField('input', 'checkbox', false), false)
  assert.equal(isTextField('input', 'file', false), false)
  assert.equal(isTextField('div', '', true), true)
  assert.equal(isTextField('button', '', false), false)
})

test('keyboardOpen：触屏、在输入、挡住超过 120px 才算', () => {
  const base = { coarse: true, editing: true, covered: 320, resized: 0, scale: 1 }
  assert.equal(keyboardOpen(base), true)
  assert.equal(keyboardOpen({ ...base, coarse: false }), false)
  assert.equal(keyboardOpen({ ...base, editing: false }), false)
  // 浏览器工具栏伸缩只差几十像素
  assert.equal(keyboardOpen({ ...base, covered: 80 }), false)
  // 双指缩放时 visual viewport 变小不算
  assert.equal(keyboardOpen({ ...base, scale: 2 }), false)
  // Android：窗口本身变矮
  assert.equal(keyboardOpen({ ...base, covered: 0, resized: 300 }), true)
})

test('keyboardBox：iOS 键盘弹起时可见区的位置、高度与键盘挡住的高度（R-531）', () => {
  // 844 高的屏，键盘 336，visual viewport 没平移
  assert.deepEqual(keyboardBox({ open: true, layoutHeight: 844, vvHeight: 508, vvTop: 0, scale: 1 }), { top: 0, height: 508, inset: 336 })
  // iOS 为露出输入框把 visual viewport 往下平移了 120：可见区上沿跟着下移，键盘挡住的高度相应变小
  assert.deepEqual(keyboardBox({ open: true, layoutHeight: 844, vvHeight: 508, vvTop: 120, scale: 1 }), { top: 120, height: 508, inset: 216 })
  // 小数取整
  assert.deepEqual(keyboardBox({ open: true, layoutHeight: 844, vvHeight: 507.6, vvTop: 0.4, scale: 1 }), { top: 0, height: 508, inset: 336 })
  // 没弹键盘、双指缩放、Android 缩布局视口（visual viewport 与布局视口一样高）都不写
  assert.equal(keyboardBox({ open: false, layoutHeight: 844, vvHeight: 508, vvTop: 0, scale: 1 }), null)
  assert.equal(keyboardBox({ open: true, layoutHeight: 844, vvHeight: 508, vvTop: 0, scale: 1.5 }), null)
  assert.equal(keyboardBox({ open: true, layoutHeight: 508, vvHeight: 508, vvTop: 0, scale: 1 }), null)
})

test('revealDelta：输入框滚进键盘上方的可见区（R-531）', () => {
  const vis = { top: 0, bottom: 500 }
  // 已经看得见：不滚
  assert.equal(revealDelta({ top: 100, bottom: 200 }, vis), 0)
  // 在键盘后面：往下滚到下沿离可见区底边 12px
  assert.equal(revealDelta({ top: 600, bottom: 660 }, vis), 172)
  // 在可见区上面：往上滚
  assert.equal(revealDelta({ top: -80, bottom: -20 }, vis), -92)
  // 框比可见区还高：让下沿（打字的位置）露出来
  assert.equal(revealDelta({ top: 0, bottom: 900 }, vis), 412)
  // 可见区小到放不下留白：不动
  assert.equal(revealDelta({ top: 600, bottom: 660 }, { top: 0, bottom: 20 }), 0)
})

test('blocksTouch：键盘弹着时只放行能朝这个方向继续滚的区域，滑不动就拦，不让它去滚背后的页面（R-539）', () => {
  const box = (top: number, height: number, client: number, scrollable = true) => ({ top, height, client, scrollable })
  // 不在弹层里（背后的页面）一律拦
  assert.equal(blocksTouch([], 0, 10, false), true)
  // 输入框和全屏页都滚不动（内容没满）：拦
  assert.equal(blocksTouch([box(0, 100, 100), box(0, 400, 400)], 0, -10, true), true)
  // 输入框里还能往下翻：放行
  assert.equal(blocksTouch([box(0, 300, 100), box(0, 400, 400)], 0, -10, true), false)
  // 输入框已在底、全屏页还能往下翻：放行（滚上层页面）
  assert.equal(blocksTouch([box(200, 300, 100), box(0, 900, 400)], 0, -10, true), false)
  // 手指往下（内容往上翻）而各级都在顶：拦
  assert.equal(blocksTouch([box(0, 300, 100), box(0, 900, 400)], 0, 10, true), true)
  // 不可滚的元素（overflow visible）不算
  assert.equal(blocksTouch([box(50, 300, 100, false)], 0, 10, true), true)
  // 横滑交给翻页等手势、没动不拦
  assert.equal(blocksTouch([], 20, 5, true), false)
  assert.equal(blocksTouch([], 0, 0, true), false)
})

test('keyboardMode：iOS 键盘盖住布局视口记 cover，Android 缩布局视口记 resize，没弹键盘为空（R-543）', () => {
  const box = keyboardBox({ open: true, layoutHeight: 844, vvHeight: 508, vvTop: 0, scale: 1 })
  assert.equal(keyboardMode(true, box), 'cover')
  // Android：布局视口跟着缩，可见区等于整屏，没有 box
  assert.equal(keyboardMode(true, keyboardBox({ open: true, layoutHeight: 508, vvHeight: 508, vvTop: 0, scale: 1 })), 'resize')
  assert.equal(keyboardMode(false, null), '')
  assert.equal(keyboardMode(false, box), '')
})
