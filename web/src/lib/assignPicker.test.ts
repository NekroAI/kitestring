import { test } from 'node:test'
import assert from 'node:assert/strict'
import { assignPickerTarget, closeAssignPicker, openAssignPicker, subscribeAssignPicker } from './assignPicker.ts'

test('assignPicker：确认框点「重选会话」后重新打开会话列表，选完或关掉即收起（R-539）', () => {
  let n = 0
  const off = subscribeAssignPicker(() => n++)
  assert.equal(assignPickerTarget(), null)
  openAssignPicker('R-1', 'p1')
  assert.deepEqual(assignPickerTarget(), { code: 'R-1', projectId: 'p1' })
  openAssignPicker('R-1', 'p1') // 再次重选：仍打开
  assert.equal(n, 2)
  closeAssignPicker()
  assert.equal(assignPickerTarget(), null)
  closeAssignPicker() // 已关再关不重复通知
  assert.equal(n, 3)
  off()
  openAssignPicker('R-2', null)
  assert.equal(n, 3)
  closeAssignPicker()
})
