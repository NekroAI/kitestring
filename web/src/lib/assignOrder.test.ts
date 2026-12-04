import { test } from 'node:test'
import assert from 'node:assert/strict'
import { assignOrder, crossProject, readyOrder, type AssignKey } from './assignOrder.ts'

const k = (name: string, o: Partial<AssignKey>): AssignKey & { name: string } => ({
  name,
  project_id: 'p1',
  role: '',
  group: 'later',
  heavy: 0,
  last_active_at: '2026-12-04T01:00:00Z',
  ...o,
})

test('assignOrder：本项目在前；在线主助理第一、在线主调度第二，其他在线、已归档靠后，其他项目最后（R-539）', () => {
  const list = [
    k('别项目主助理', { project_id: 'p2', role: 'aide', group: 'now' }),
    k('已归档主助理', { role: 'aide', group: 'stale' }),
    k('开发-待命', { role: 'dev', group: 'now' }),
    k('开发-运行中', {
      role: 'dev',
      group: 'later',
      last_active_at: '2026-12-04T02:00:00Z',
    }),
    k('主调度-运行中', { role: 'pm', group: 'later' }),
    k('主助理-空闲', { role: 'aide', group: 'later' }),
    k('别项目已归档', { project_id: 'p2', group: 'stale' }),
    k('别项目开发', { project_id: 'p2', role: 'dev', group: 'now' }),
  ]
  const got = [...list].sort((a, b) => assignOrder(a, b, 'p1')).map((x) => x.name)
  assert.deepEqual(got, ['主助理-空闲', '主调度-运行中', '开发-待命', '开发-运行中', '已归档主助理', '别项目主助理', '别项目开发', '别项目已归档'])
})

test('assignOrder：同档按待命先、上下文轻先、最近活跃先', () => {
  const list = [k('重', { heavy: 2, group: 'now' }), k('旧', { group: 'now', last_active_at: '2026-12-03T00:00:00Z' }), k('新', { group: 'now' })]
  assert.deepEqual(
    [...list].sort((a, b) => assignOrder(a, b, 'p1')).map((x) => x.name),
    ['新', '旧', '重'],
  )
})

test('readyOrder：默认指派不看身份，只看能不能马上接手', () => {
  const list = [k('主助理-运行中', { role: 'aide' }), k('开发-待命', { role: 'dev', group: 'now' })]
  assert.equal([...list].sort(readyOrder)[0].name, '开发-待命')
})

test('crossProject：两边都有项目且不同才算跨项目', () => {
  assert.equal(crossProject('p1', 'p2'), true)
  assert.equal(crossProject('p1', 'p1'), false)
  assert.equal(crossProject('', 'p2'), false)
  assert.equal(crossProject('p1', undefined), false)
})
