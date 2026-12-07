import { test } from 'node:test'
import assert from 'node:assert/strict'
import { askQueue, type QItem } from './askQueue.ts'

const item = (key: string, kind: string, projectId: string, counted = true): QItem => ({ key, kind, projectId, counted })

test('审批抽屉队列只算计件条目：已放行的会话草稿不进，「第 n / m 项」与待处理件数一致（R-668）', () => {
  const asks = [item('f:R-1', 'noted', 'p1'), item('f:R-2', 'released', 'p1', false), item('r:R-3', 'review', 'p1'), item('d:D-4', 'decide', 'p2'), item('al:x', 'alert', '')]
  const q = askQueue(asks, (pid) => pid === 'p1')
  assert.deepEqual(q.map((a) => a.key), ['f:R-1', 'r:R-3', 'al:x'])
  assert.equal(q.length, asks.filter((a) => a.counted && (a.projectId === 'p1' || !a.projectId)).length)
})

test('全部范围：除只告知的条目外都在队列里', () => {
  const asks = [item('f:R-2', 'released', 'p1', false), item('d:D-4', 'decide', 'p2')]
  assert.deepEqual(askQueue(asks, () => true).map((a) => a.key), ['d:D-4'])
})
