import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isStoppableForAll, stoppableByProject } from './stopAll.ts'

test('isStoppableForAll：排除已结束、失联、已交接、已下线、停下中、后台占位、已归档与无项目会话', () => {
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'running' }), true)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'parked' }), true)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'ended' }), false)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'lost' }), false)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'running', retired_at: '2026-12-04T00:00:00Z' }), false)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'running', offline_at: '2026-12-04T00:00:00Z' }), false)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'running', stopped_at: '2026-12-04T00:00:00Z' }), false)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'running', background: true }), false)
  assert.equal(isStoppableForAll({ project_id: 'p1', state: 'running', done_at: '2026-12-04T00:00:00Z' }), false)
  assert.equal(isStoppableForAll({ project_id: '', state: 'running' }), false)
})

test('stoppableByProject：按项目汇总并按会话数降序、名称升序排列', () => {
  const projects = [
    { id: 'p1', name: 'kitestring' },
    { id: 'p2', name: 'rollcall-squad' },
    { id: 'p3', name: 'alpha' },
  ]
  const sessions = [
    { project_id: 'p1', state: 'running' },
    { project_id: 'p1', state: 'ended' },
    { project_id: 'p2', state: 'parked' },
    { project_id: 'p2', state: 'running' },
    { project_id: 'p3', state: 'idle' },
    { project_id: 'p3', state: 'idle', done_at: '2026-12-04T00:00:00Z' },
  ]
  assert.deepEqual(stoppableByProject(sessions, projects), [
    { id: 'p2', name: 'rollcall-squad', count: 2 },
    { id: 'p3', name: 'alpha', count: 1 },
    { id: 'p1', name: 'kitestring', count: 1 },
  ])
})
