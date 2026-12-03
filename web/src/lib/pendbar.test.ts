import { test } from 'node:test'
import assert from 'node:assert/strict'
import { pendSummary } from './pendbar.ts'

test('会话卡片底部的待处理条：共几项、按类型分、编号去重（R-480）', () => {
  const s = pendSummary([
    { kind: 'unstarted', code: 'R-472' },
    { kind: 'unstarted', code: 'R-473' },
    { kind: 'decide', code: 'D-12' },
    { kind: 'unstarted', code: 'R-472' },
    { kind: 'permit' },
  ])
  assert.equal(s.n, 5)
  assert.deepEqual(s.kinds, [
    { kind: 'unstarted', n: 3 },
    { kind: 'decide', n: 1 },
    { kind: 'permit', n: 1 },
  ])
  assert.deepEqual(s.codes, ['R-472', 'R-473', 'D-12'])
  assert.deepEqual(pendSummary([]), { n: 0, kinds: [], codes: [] })
})
