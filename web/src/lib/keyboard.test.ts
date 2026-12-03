import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isTextField, keyboardOpen } from './keyboard.ts'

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
