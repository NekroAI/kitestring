import assert from 'node:assert/strict'
import { test } from 'node:test'
import { diffStat, lineDiff } from './lineDiff.ts'

// R-493：改项目工作方式申请的改前改后对比
test('增删条目：保留相同行，标出删去与新增', () => {
  const d = lineDiff('- A\n- B\n- C', '- B\n- C\n- D')
  assert.deepEqual(d, [
    { kind: 'del', text: '- A' },
    { kind: 'same', text: '- B' },
    { kind: 'same', text: '- C' },
    { kind: 'add', text: '- D' },
  ])
  assert.deepEqual(diffStat(d), { add: 1, del: 1 })
})

test('从空写入与清空', () => {
  assert.deepEqual(lineDiff('', '- A\n- B'), [
    { kind: 'add', text: '- A' },
    { kind: 'add', text: '- B' },
  ])
  assert.deepEqual(lineDiff('- A', ''), [{ kind: 'del', text: '- A' }])
})

test('改一行 = 删旧行加新行', () => {
  assert.deepEqual(diffStat(lineDiff('- A\n- B', '- A\n- B2')), { add: 1, del: 1 })
})
