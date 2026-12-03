import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { Arrangement, MorningReport } from '../api/client.ts'
import { buildTopTicker, headlineOf, type BriefProjectInput } from './brief.ts'

const NOW = Date.parse('2026-12-03T04:30:00Z')

function makeArr(overrides: Partial<Arrangement>): Arrangement {
  return {
    id: 'a-1',
    code: 'N-1',
    project_id: 'p1',
    project_name: 'rollcall-squad',
    text: '今晚暂停发版',
    by_session: 'claude:s1',
    by_title: 'pm',
    by_role: 'pm',
    created_at: '2026-12-03T01:00:00Z',
    expires_at: '2026-12-03T15:00:00Z',
    status: 'active',
    ...overrides,
  }
}

function makeProj(overrides: Partial<BriefProjectInput>): BriefProjectInput {
  return {
    id: 'p1',
    name: 'rollcall-squad',
    brief: '0.2.7 已公开，第二关扩图进行中',
    brief_by: 'claude:s1',
    brief_at: '2026-12-03T03:00:00Z',
    brief_headline: '0.2.7 已公开；第二关扩图进行中',
    brief_look: [],
    hidden: false,
    ...overrides,
  }
}

test('有一句话结论就用它', () => {
  assert.equal(headlineOf(' R-12 已交验收 ', '很长的总述。'), 'R-12 已交验收')
})

test('老数据没有结论：取第一句', () => {
  assert.equal(headlineOf('', '今天推进了三件事。其余见下方。'), '今天推进了三件事。')
  assert.equal(headlineOf(undefined, ''), '')
})

test('第一句不按 40 字截，交给界面按宽度省略', () => {
  const mid = '字'.repeat(60) + '。'
  assert.equal(headlineOf('', mid), mid)
})

test('异常长的第一句兜底截到 160 字', () => {
  const long = '字'.repeat(300) + '。'
  const h = headlineOf('', long)
  assert.equal([...h].length, 161)
  assert.ok(h.endsWith('…'))
})

test('顶部滚动条按优先级合并：未读离开报告 → 当前安排 → 项目简报（新到旧）', () => {
  const res = buildTopTicker({
    arrangements: [makeArr({ code: 'N-34', project_id: 'p1', project_name: 'rollcall-squad' })],
    pending: new Map(),
    projects: [
      makeProj({ id: 'p1', name: 'rollcall-squad', brief_at: '2026-12-03T00:01:00Z' }),
      makeProj({ id: 'p2', name: 'kitestring', brief_at: '2026-12-03T04:00:00Z', brief_headline: '工作台改版推进中' }),
    ],
    reports: [],
    now: NOW,
    awayReport: { id: 'aw-1', head: '离开 2 小时，离开报告已生成', at: '2026-12-03T04:20:00Z' },
  })
  assert.deepEqual(
    res.ticker.map((x) => `${x.kind}:${x.id}`),
    ['report:away:aw-1', 'arrange:arrange:N-34', 'brief:pm:p2', 'brief:pm:p1'],
  )
  assert.equal(res.multiProject, true)
})

test('撤销期走完的安排离开滚动条，等待撤销期内的仍保留', () => {
  const arrs = [makeArr({ code: 'N-1' }), makeArr({ code: 'N-2' })]
  const res = buildTopTicker({
    arrangements: arrs,
    pending: new Map([
      ['arrange:N-1', { phase: 'wait' }],
      ['arrange:N-2', { phase: 'send' }],
    ]),
    projects: [],
    reports: [],
    now: NOW,
  })
  assert.deepEqual(
    res.arrangements.map((a) => a.code),
    ['N-1'],
  )
  assert.deepEqual(
    res.ticker.map((x) => x.id),
    ['arrange:N-1'],
  )
  assert.equal(res.multiProject, false)
})

test('超时或已隐藏项目的简报不入滚动条，主助理离开总述正常纳入', () => {
  const rep = {
    project_id: 'p2',
    project_name: 'kitestring',
    note: { headline: '离开期间完成 3 条验收准备', text: '详情', at: '2026-12-03T04:10:00Z' },
  } as unknown as MorningReport
  const res = buildTopTicker({
    arrangements: [],
    pending: new Map(),
    projects: [
      makeProj({ id: 'p1', name: 'old', brief_at: '2026-12-02T15:00:00Z' }), // 超过 12h
      makeProj({ id: 'p3', name: 'hidden', hidden: true, brief_at: '2026-12-03T04:20:00Z' }),
    ],
    reports: [rep],
    now: NOW,
  })
  assert.deepEqual(
    res.ticker.map((x) => x.id),
    ['aide:p2'],
  )
  assert.equal(res.multiProject, false)
})
