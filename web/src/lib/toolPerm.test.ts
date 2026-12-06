import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  allowOptionsOf,
  canCancelSessionTurn,
  defaultAllowOptionId,
  defaultRejectOptionId,
  findPendingToolPerm,
  isToolPermReq,
  shouldSuppressSessionPermit,
} from './toolPerm.ts'

test('isToolPermReq 识别越界授权请求', () => {
  assert.equal(isToolPermReq({ request_kind: 'tool_permission' }), true)
  assert.equal(isToolPermReq({ request_kind: 'session_start' }), false)
  assert.equal(isToolPermReq(null), false)
})

test('待处理去重：waiting_approval 且有待批 tool_permission 时不重复列会话条目', () => {
  const decs = [{ code: 'D-1', status: 'pending', request_kind: 'tool_permission', session_key: 'agy:1' }]
  assert.equal(shouldSuppressSessionPermit('waiting_approval', decs), true)
  assert.equal(shouldSuppressSessionPermit('waiting_answer', decs), false)
  assert.equal(shouldSuppressSessionPermit('waiting_approval', [{ code: 'D-2', status: 'pending', request_kind: 'devs', session_key: 'agy:1' }]), false)
  assert.equal(findPendingToolPerm(decs, 'agy:1')?.code, 'D-1')
  assert.equal(findPendingToolPerm([{ code: 'D-1', status: 'delivered', request_kind: 'tool_permission', session_key: 'agy:1' }], 'agy:1'), undefined)
})

test('canCancelSessionTurn 仅对纸鸢开启且活跃中的会话返回 true', () => {
  assert.equal(canCancelSessionTurn({ auto_started: true, state: 'running' }), true)
  assert.equal(canCancelSessionTurn({ auto_started: true, state: 'waiting_approval' }), true)
  assert.equal(canCancelSessionTurn({ auto_started: true, state: 'parked' }), false)
  assert.equal(canCancelSessionTurn({ auto_started: true, state: 'ended' }), false)
  assert.equal(canCancelSessionTurn({ auto_started: true, state: 'running', retired_at: '2026-12-06T00:00:00Z' }), false)
  assert.equal(canCancelSessionTurn({ auto_started: false, state: 'running' }), false)
})

test('授权选项排序与默认值优先单次允许和单次拒绝', () => {
  const opts = [
    { option_id: 'allow_always', name: 'Always allow', kind: 'allow_always' },
    { option_id: 'allow', name: 'Allow once', kind: 'allow_once' },
    { option_id: 'deny', name: 'Deny', kind: 'reject_once' },
  ]
  assert.deepEqual(
    allowOptionsOf(opts).map((o) => o.option_id),
    ['allow', 'allow_always'],
  )
  assert.equal(defaultAllowOptionId(opts), 'allow')
  assert.equal(defaultRejectOptionId(opts), 'deny')
})
