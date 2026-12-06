import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  involves,
  matches,
  matchesRelay,
  mergeCommsTimeline,
  peerToolKey,
  pickDefaultCommsProject,
  projectActivityTs,
  rangeStart,
  sortCommsProjects,
  unsent,
  type CommsFilter,
  type CommsMsgLike,
  type CommsProjectLike,
  type CommsRelayLike,
} from './comms.ts'

const msg = (x: Partial<CommsMsgLike> = {}): CommsMsgLike => ({
  system: false,
  broadcast: false,
  fyi: false,
  text: '已部署 eb0a506',
  full: 'PM「x」（claude:a） 留言：已部署 eb0a506',
  from: { key: 'claude:a', role: 'pm', title: '主调度' },
  recipients: [{ to: 'claude:b', role: 'aide', title: '主助理', status: 'delivered' }],
  ...x,
})
const f = (x: Partial<CommsFilter> = {}): CommsFilter => ({ kind: 'all', unsent: false, q: '', ...x })

test('按会话过滤：发的和收的都算，广播看每个收件人', () => {
  const cast = msg({ broadcast: true, recipients: [{ to: 'claude:b', status: 'delivered' }, { to: 'dsh:c', status: 'pending_wake' }] })
  assert.equal(involves(cast, 'dsh:c'), true)
  assert.equal(matches(msg(), f({ session: 'claude:a' })), true)
  assert.equal(matches(msg(), f({ session: 'claude:b' })), true)
  assert.equal(matches(msg(), f({ session: 'dsh:c' })), false)
})

test('按身份过滤：无身份用 none；纸鸢提醒没有发送方，看收件人', () => {
  const sys = msg({ system: true, from: undefined, recipients: [{ to: 'dsh:c', role: '', status: 'pending_wake' }] })
  assert.equal(matches(sys, f({ role: 'none' })), true)
  assert.equal(matches(sys, f({ role: 'pm' })), false)
  assert.equal(matches(msg(), f({ role: 'aide' })), true)
})

test('要动手 / 只告知 / 广播、没送到、需求、关键词', () => {
  assert.equal(matches(msg({ fyi: true }), f({ kind: 'action' })), false)
  assert.equal(matches(msg({ fyi: true }), f({ kind: 'fyi' })), true)
  assert.equal(matches(msg(), f({ kind: 'cast' })), false)
  assert.equal(unsent(msg()), false)
  assert.equal(matches(msg({ recipients: [{ to: 'x', status: 'offline' }] }), f({ unsent: true })), true)
  assert.equal(unsent(msg({ recipients: [{ to: 'x', status: 'pending_wake', held: true }] })), false) // R-294：攒着的只告知不算没送到
  assert.equal(unsent(msg({ recipients: [{ to: 'x', status: 'pending_wake' }] })), true)
  assert.equal(matches(msg({ requirement: 'R-249' }), f({ req: 'R-249' })), true)
  assert.equal(matches(msg(), f({ req: 'R-249' })), false)
  assert.equal(matches(msg(), f({ q: 'EB0A' })), true)
  assert.equal(matches(msg(), f({ q: '主助理' })), true)
  assert.equal(matches(msg(), f({ q: '没有的词' })), false)
})

test('时间范围：今天从本地零点起，1 周含今天共 7 天，1 小时按整分钟', () => {
  const now = new Date(2026, 10, 1, 16, 40, 31).getTime()
  assert.equal(rangeStart('today', now).getTime(), new Date(2026, 10, 1).getTime())
  assert.equal(rangeStart('week', now).getTime(), new Date(2026, 9, 26).getTime())
  assert.equal(rangeStart('h1', now).getTime(), new Date(2026, 10, 1, 15, 40).getTime())
})

test('项目按最近活跃时间降序排序：最近消息与会话优先，兜底项目更新时间（R-424）', () => {
  const list: CommsProjectLike[] = [
    { id: 'p-old', name: 'alpha', created_at: '2026-12-01T08:00:00Z' },
    { id: 'p-sess', name: 'beta', created_at: '2026-12-01T01:00:00Z', last_session_at: '2026-12-01T10:30:00Z' },
    { id: 'p-msg', name: 'gamma', created_at: '2026-12-01T01:00:00Z', last_session_at: '2026-12-01T09:00:00Z', last_message_at: '2026-12-01T11:15:00Z' },
    { id: 'p-brief', name: 'delta', created_at: '2026-12-01T02:00:00Z', brief_at: '2026-12-01T08:30:00Z' },
  ]
  const sorted = sortCommsProjects(list)
  assert.deepEqual(
    sorted.map((p) => p.id),
    ['p-msg', 'p-sess', 'p-brief', 'p-old'],
  )
  assert.equal(projectActivityTs(list[2]), Date.parse('2026-12-01T11:15:00Z'))
  // 未显式选择项目时：有待送达优先，否则最近活跃项目
  assert.equal(pickDefaultCommsProject(list, [{ project_id: 'p-old' }]), 'p-old')
  assert.equal(pickDefaultCommsProject(list, []), 'p-msg')
})

test('会话标签 Harness 图标解析：覆盖在线会话、tool_key、会话键前缀与展示名（R-424）', () => {
  assert.equal(peerToolKey('claude:abc', 'Claude Code', 'claude', 'claude'), 'claude')
  assert.equal(peerToolKey('claude:abc', 'claude-x', '', ''), 'claude')
  assert.equal(peerToolKey('codex:123', '', '', ''), 'codex')
  assert.equal(peerToolKey('agy:uuid-1', 'Antigravity', '', ''), 'agy')
  assert.equal(peerToolKey('dsh:s1', 'DSH', '', ''), 'dsh')
  assert.equal(peerToolKey('custom', 'Codex App', '', ''), 'codex')
  assert.equal(peerToolKey('custom', 'Antigravity IDE', '', ''), 'agy')
  assert.equal(peerToolKey('unknown', '', '', ''), '')
})

test('按消息编号搜索命中（R-424 / R-638）', () => {
  assert.equal(matches(msg({ code: 'M-5024' }), f({ q: 'm-5024' })), true)
})

test('通讯页交班记录筛选与时间线合并排序（R-426）', () => {
  const relay: CommsRelayLike = {
    code: 'H-1',
    status: 'completed',
    from: { key: 'agy:old-1', role: 'lite', title: '开发轻接入' },
    to: { key: 'agy:new-1', role: 'lite', title: '开发轻接入 · 接班 #1' },
    to_short_id: 'e5f6a7b8',
    doing: '推进 R-426 上下文提醒',
    requirements: ['R-426'],
    created_at: '2026-12-01T12:05:00Z',
  }
  const baseFilter: CommsFilter = { kind: 'all', unsent: false, q: '' }
  assert.equal(matchesRelay(relay, baseFilter), true)
  assert.equal(matchesRelay(relay, { ...baseFilter, kind: 'relay' }), true)
  assert.equal(matchesRelay(relay, { ...baseFilter, kind: 'fyi' }), false)
  assert.equal(matchesRelay(relay, { ...baseFilter, session: 'agy:new-1' }), true)
  assert.equal(matchesRelay(relay, { ...baseFilter, req: 'R-426' }), true)
  assert.equal(matchesRelay(relay, { ...baseFilter, q: 'e5f6a7b8' }), true)
  assert.equal(matches(msg(), { ...baseFilter, kind: 'relay' }), false)

  const timeline = mergeCommsTimeline(
    [
      { code: 'M-1', created_at: '2026-12-01T12:00:00Z' },
      { code: 'M-2', created_at: '2026-12-01T12:10:00Z' },
    ],
    [relay],
  )
  assert.deepEqual(
    timeline.map((x) => `${x.kind}:${x.kind === 'msg' ? x.msg.code : x.relay.code}`),
    ['msg:M-2', 'relay:H-1', 'msg:M-1'],
  )
})

test('通讯页按无身份筛选不误命中 pending 交班单（R-427）', () => {
  const baseFilter: CommsFilter = { kind: 'all', unsent: false, q: '' }
  const pendingWithRole: CommsRelayLike = {
    code: 'H-10',
    status: 'pending',
    from: { key: 'agy:pm-1', role: 'pm', title: '主调度' },
    to: null,
    created_at: '2026-12-01T12:15:00Z',
  }
  const pendingNoRole: CommsRelayLike = {
    code: 'H-11',
    status: 'pending',
    from: { key: 'agy:anon-1', role: '', title: '临时会话' },
    to: undefined,
    created_at: '2026-12-01T12:16:00Z',
  }
  const completedToNoRole: CommsRelayLike = {
    code: 'H-12',
    status: 'completed',
    from: { key: 'agy:pm-2', role: 'pm', title: '主调度' },
    to: { key: 'agy:new-2', role: '', title: '新会话' },
    created_at: '2026-12-01T12:17:00Z',
  }

  assert.equal(matchesRelay(pendingWithRole, { ...baseFilter, role: 'none' }), false)
  assert.equal(matchesRelay(pendingWithRole, { ...baseFilter, role: 'pm' }), true)
  assert.equal(matchesRelay(pendingNoRole, { ...baseFilter, role: 'none' }), true)
  assert.equal(matchesRelay(completedToNoRole, { ...baseFilter, role: 'none' }), true)
})

test('通讯页统一交接/停下指令筛选与搜索命中发起人、理由、延后理由与确认单（R-438）', () => {
  const baseFilter: CommsFilter = { kind: 'all', unsent: false, q: '' }
  const directive: CommsRelayLike = {
    code: 'RA-8',
    directive_kind: 'relay',
    status: 'deferred',
    from: { key: 'agy:lite-1', role: 'lite', title: '前端轻接入' },
    issuer_key: 'agy:pm-1',
    authorized_by: '项目主调度',
    auth_reason: 'R-437 验收通过切干净会话',
    defer_reason: '正在跑端到端构建',
    confirm_code: 'D-901',
    created_at: '2026-12-02T10:30:00Z',
  }
  assert.equal(matchesRelay(directive, { ...baseFilter, kind: 'relay' }), true)
  assert.equal(matchesRelay(directive, { ...baseFilter, session: 'agy:pm-1' }), true)
  assert.equal(matchesRelay(directive, { ...baseFilter, session: 'agy:lite-1' }), true)
  assert.equal(matchesRelay(directive, { ...baseFilter, q: '项目主调度' }), true)
  assert.equal(matchesRelay(directive, { ...baseFilter, q: '验收通过' }), true)
  assert.equal(matchesRelay(directive, { ...baseFilter, q: '端到端构建' }), true)
  assert.equal(matchesRelay(directive, { ...baseFilter, q: 'D-901' }), true)
})
