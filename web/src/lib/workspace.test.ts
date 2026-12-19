import { test } from 'node:test'
import assert from 'node:assert/strict'
import type { Session } from '../api/client.ts'
import { ALL } from './scope.ts'
import {
  baseSessionName,
  buildTurnProcessEntries,
  classifyTurn,
  composerShowsCapNotice,
  computeUserGroupMap,
  dedupeCapReason,
  derivePromptTitle,
  disambiguateSessionNames,
  formatRealTurnDuration,
  formatSessionPreview,
  isAutoDefaultSessionName,
  isDeviceOfflineCap,
  isUserMessageMergeable,
  matchesWorkspaceFilter,
  normalizeCommsSearch,
  parseCommsUrl,
  reconcileOptimisticSends,
  resolveDeliveryVisual,
  sanitizeClientQuote,
  sessionHandle,
  splitAndSortWorkspaceSessions,
  stripMarkdownToPlain,
  teamCommsHref,
  threadHref,
  titleContainsRole,
  turnMatchesSearch,
  type OptimisticSend,
  type Turn,
} from './workspace.ts'

function makeSession(over: Partial<Session> & { key: string }): Session {
  return {
    activity: [],
    background: false,
    branch: 'main',
    client: '',
    compactions: 0,
    context_max: 200000,
    context_tokens: 40000,
    cwd: '/demo/atlas',
    device_id: 'dev-mac',
    device_name: 'studio-mac',
    digest_done: '',
    dirty: 0,
    last_active_at: '2026-12-18T10:00:00Z',
    last_prompt: '',
    last_tool: '',
    model: 'gemini-4',
    name: '',
    note: '',
    other_terminal: false,
    parked: false,
    pending_decisions: 0,
    permission_mode: 'default',
    project_id: 'proj-atlas',
    project_name: 'atlas-core',
    recent_tools: [],
    remote_kill_terminal: false,
    requirements: [],
    role: 'dev',
    session_id: over.key,
    started_at: '2026-12-18T09:00:00Z',
    state: 'idle',
    state_detail: '',
    state_since: '2026-12-18T10:00:00Z',
    subagents: 0,
    summary: '',
    tasks: [],
    ticks: [],
    title: '默认标题',
    tool: 'agy',
    tools_stale: '',
    turn_tools: 0,
    turns: 1,
    wait_kind: '',
    worktree: false,
    ...over,
  }
}

test('threadHref 编码特殊字符且往返解析无循环', () => {
  const key = 'codex:1111-2222:sub/a?b=1'
  const href = threadHref(ALL, key)
  assert.equal(href, `/all/comms?thread=${encodeURIComponent(key)}`)
  const parsed = parseCommsUrl(href.slice(href.indexOf('?')))
  assert.equal(parsed.mode, 'workspace')
  assert.equal(parsed.thread, key)
  assert.equal(parsed.needsNormalize, false)
})

test('旧查询参数规范化到 view=team 且不混带 thread', () => {
  assert.equal(normalizeCommsSearch('?unsent=1'), '?view=team&unsent=1')
  assert.equal(normalizeCommsSearch('?chat=all'), '?view=team')
  assert.equal(normalizeCommsSearch('?chat=agy%3Asess-1'), '?view=team&session=agy%3Asess-1')
  assert.equal(normalizeCommsSearch('?session=agy%3Asess-1&msg=M-12'), '?view=team&session=agy%3Asess-1&msg=M-12')
  assert.equal(normalizeCommsSearch('?view=team&thread=agy%3Ashould-drop&relay=H-1'), '?view=team&relay=H-1')
  const normalized = normalizeCommsSearch('?view=team&session=agy%3Asess-1&msg=M-12')
  assert.equal(parseCommsUrl(normalized).needsNormalize, false)
  const projParsed = parseCommsUrl('?project=proj-atlas&unsent=1')
  assert.equal(projParsed.redirectProject, 'proj-atlas')
  assert.equal(projParsed.mode, 'team')
  assert.equal(normalizeCommsSearch('?project=proj-atlas'), '')
})

test('tab=link 与跨范围链接退路', () => {
  assert.equal(parseCommsUrl('?tab=link').redirectLink, true)
  assert.equal(threadHref({ kind: 'project', id: 'proj-atlas' }, 'agy:s1', { projectId: 'proj-atlas' }), '/proj/proj-atlas/comms?thread=agy%3As1')
  assert.equal(threadHref({ kind: 'project', id: 'proj-atlas' }, 'agy:s2', { projectId: 'proj-beacon' }), '/all/comms?thread=agy%3As2')
  assert.equal(teamCommsHref({ kind: 'project', id: 'proj-atlas' }, { unsent: true }), '/proj/proj-atlas/comms?view=team&unsent=1')
})

test('会话排序：置顶在前且不重复、心跳不改排、同时间按会话键稳定打破平局', () => {
  const a = makeSession({ key: 'agy:b', name: '开发 B', last_interaction_at: '2026-12-18T11:00:00Z', last_active_at: '2026-12-18T11:00:00Z' })
  const b = makeSession({ key: 'agy:a', name: '开发 A', last_interaction_at: '2026-12-18T11:00:00Z', last_active_at: '2026-12-18T11:59:00Z' })
  const pin = makeSession({ key: 'agy:pin', name: '置顶主调度', workspace_pinned: true, workspace_pinned_at: '2026-12-18T08:00:00Z', last_interaction_at: '2026-12-18T09:00:00Z' })
  const ended = makeSession({ key: 'agy:old', name: '历史会话', state: 'ended', last_interaction_at: '2026-12-18T12:00:00Z' })

  const { pinned, recent, history } = splitAndSortWorkspaceSessions([a, b, pin, ended])
  assert.deepEqual(pinned.map((s) => s.key), ['agy:pin'])
  assert.deepEqual(recent.map((s) => s.key), ['agy:a', 'agy:b'])
  assert.deepEqual(history.map((s) => s.key), ['agy:old'])
  assert.equal(recent.some((s) => s.key === 'agy:pin'), false)
})

test('同名会话按设备或工具消歧与条件筛选', () => {
  const s1 = makeSession({ key: 'agy:1', name: '开发', device_name: 'studio-mac', tool: 'agy' })
  const s2 = makeSession({ key: 'codex:2', name: '开发', device_name: 'linux-box', tool: 'codex' })
  const s3 = makeSession({ key: 'agy:3', name: '唯一主调度', device_name: 'studio-mac', tool: 'agy' })
  const map = disambiguateSessionNames([s1, s2, s3])
  assert.equal(map.get('agy:1'), 'studio-mac')
  assert.equal(map.get('codex:2'), 'linux-box')
  assert.equal(map.get('agy:3'), '')

  const s = makeSession({ key: 'codex:rex-1', name: '后端开发', device_id: 'dev-linux', device_name: 'linux-box', tool: 'codex', role: 'dev', state: 'running' })
  assert.equal(matchesWorkspaceFilter(s, { q: 'linux', device: 'dev-linux', tool: 'codex', role: 'dev', status: 'running' }), true)
  assert.equal(matchesWorkspaceFilter(s, { q: '', device: 'dev-mac', tool: '', role: '', status: '' }), false)

  // U3: 同设备不同项目同名 -> 按项目名消歧
  const p1 = makeSession({ key: 'claude:p1', name: '开发一号', device_name: 'studio-mac', project_name: 'kitestring-demo', tool: 'claude' })
  const p2 = makeSession({ key: 'claude:p2', name: '开发一号', device_name: 'studio-mac', project_name: 'nebula-demo', tool: 'claude' })
  const pMap = disambiguateSessionNames([p1, p2])
  assert.equal(pMap.get('claude:p1'), 'kitestring-demo')
  assert.equal(pMap.get('claude:p2'), 'nebula-demo')

  // U3: 同设备同项目同工具同名 -> 补实例短标识保证可区分
  const i1 = makeSession({ key: 'claude:sess-a1b2', session_id: 'sess-a1b2', name: '开发一号', device_name: 'studio-mac', project_name: 'kitestring-demo', tool: 'claude' })
  const i2 = makeSession({ key: 'claude:sess-c3d4', session_id: 'sess-c3d4', name: '开发一号', device_name: 'studio-mac', project_name: 'kitestring-demo', tool: 'claude' })
  const iMap = disambiguateSessionNames([i1, i2])
  assert.notEqual(iMap.get('claude:sess-a1b2'), iMap.get('claude:sess-c3d4'))
  assert.ok(iMap.get('claude:sess-a1b2')?.includes('#a1b2'))
  assert.ok(iMap.get('claude:sess-c3d4')?.includes('#c3d4'))

  // U6: 可达性重复说明去重
  assert.equal(dedupeCapReason('本轮结束后送达', '运行中，本轮结束后送达', '运行中'), '')
  assert.equal(dedupeCapReason('本轮结束后送达', '本轮结束后送达', '运行中'), '')
  assert.equal(dedupeCapReason('设备离线，消息仅暂存', '设备离线，无法确认会话是否仍在待命，消息仅暂存', '运行中'), '设备离线，无法确认会话是否仍在待命，消息仅暂存')
})

test('轮次内部动态与工具折叠，绝不折叠待答复决策，支持正文与折叠内容搜索', () => {
  const turn: Turn = {
    id: 't-1',
    start: '2026-12-18T11:00:00Z',
    end: '2026-12-18T11:02:00Z',
    source: 'web',
    prompt: 'ok继续',
    reply: '已完成改造。',
    inbox: [
      { id: 'w-1', kind: 'inbox', at: '2026-12-18T11:00:00Z', web: true, text: 'ok继续', refs: [] },
      { id: 'in-1', kind: 'inbox', at: '2026-12-18T11:00:05Z', via: 'tell', fyi: true, text: 'R-102 已开始', req: 'R-102', refs: ['R-102'] },
      { id: 'in-2', kind: 'inbox', at: '2026-12-18T11:00:06Z', via: 'tell', fyi: true, text: '进度同步', refs: [] },
    ],
    items: [
      { id: 'act-1', kind: 'comment', at: '2026-12-18T11:00:10Z', text: '记录进度', refs: [] },
      { id: 'dec-pending', kind: 'raise', at: '2026-12-18T11:01:00Z', dec: 'D-99', dec_status: 'pending', dec_title: '是否切流', refs: ['D-99'] },
    ],
    tools: { n: 52, sub: 0, names: [{ name: 'Read', n: 20 }, { name: 'Edit', n: 15 }, { name: 'Bash', n: 17 }], list: [{ name: 'Bash', brief: 'go test', at: '2026-12-18T11:01:10Z' }] },
    after: [],
    after_tools: { n: 0, sub: 0, names: {}, list: [] },
    notes: [],
  }

  const c = classifyTurn(turn)
  assert.equal(c.webInputs.length, 1)
  assert.equal(c.internalTotal, 3)
  assert.deepEqual(c.urgentItems.map((i) => i.id), ['dec-pending'])
  assert.equal(c.toolCount, 52)
  assert.deepEqual(turnMatchesSearch(turn, 'go test'), { matched: true, inInternal: false, inTools: true })
  assert.deepEqual(turnMatchesSearch(turn, '进度同步'), { matched: true, inInternal: true, inTools: false })
})

test('乐观发送按 client_request_id 幂等对齐，不按文本去重，且引用清洗过滤内部信息', () => {
  const opt1: OptimisticSend = { clientRequestId: 'req-1', sessionKey: 's1', text: '继续', files: [], at: '2026-12-18T11:00:00Z', state: 'sending' }
  const opt2: OptimisticSend = { clientRequestId: 'req-2', sessionKey: 's1', text: '继续', files: [], at: '2026-12-18T11:00:02Z', state: 'sending' }
  const remaining = reconcileOptimisticSends(
    [opt1, opt2],
    [],
    [{ id: 'd-1', kind: 'inbox', at: '2026-12-18T11:00:00Z', web: true, text: '继续', client_request_id: 'req-1', refs: [] }],
  )
  assert.deepEqual(remaining.map((o) => o.clientRequestId), ['req-2'])

  const raw = `[Kitestring] hidden notice\nks secret run S-1\n正常回复正文：${'字'.repeat(300)}`
  const cleaned = sanitizeClientQuote({ id: 'r:t1', role: 'assistant', preview: raw })
  assert.ok(cleaned)
  assert.equal(cleaned.preview.includes('[Kitestring]'), false)
  assert.equal(cleaned.preview.includes('ks secret'), false)
  assert.equal([...cleaned.preview].length, 281)
})

test('标题已含身份名时识别去重，避免列表与顶栏重复展示身份挤掉摘要', () => {
  assert.equal(titleContainsRole('atlas-主调度', '主调度'), true)
  assert.equal(titleContainsRole('atlas-开发', '开发'), true)
  assert.equal(titleContainsRole('worker-dev', '开发'), false)
  assert.equal(titleContainsRole('atlas-主调度', ''), false)
})

test('第 10 节状态图标映射：发送中旋转、排队静态琥珀时钟、确认送入单勾、开始处理/已回复双勾、未知与失败独立可行动', () => {
  assert.equal(resolveDeliveryVisual(undefined, 'sending', true).icon, 'spinner')
  assert.equal(resolveDeliveryVisual(undefined, 'unknown', true).actionable, true)
  assert.equal(resolveDeliveryVisual(undefined, 'failed', true).icon, 'failed')
  assert.equal(resolveDeliveryVisual({ status: 'offline', stage: 'saved', reason: '设备离线' }, undefined, true).icon, 'clock')
  assert.equal(resolveDeliveryVisual({ status: 'offline', stage: 'saved', reason: '设备离线' }, undefined, true).actionable, false)
  assert.equal(resolveDeliveryVisual({ status: 'offline', stage: 'saved', reason: '待接任', command: 'ks takeover pm' }, undefined, true).actionable, true)
  assert.equal(resolveDeliveryVisual({ status: 'queued', stage: 'dispatched', reason: '已送入会话' }, undefined, true).icon, 'check')
  assert.equal(resolveDeliveryVisual({ status: 'delivered', stage: 'claimed', reason: '未匹配新一轮' }, undefined, true).icon, 'check')
  assert.equal(resolveDeliveryVisual({ status: 'woke', stage: 'processing', reason: '处理中' }, undefined, true).icon, 'double_check')
  assert.equal(resolveDeliveryVisual({ status: 'delivered', stage: 'replied', reason: '已送达' }, undefined, true).icon, 'double_check')
  assert.equal(resolveDeliveryVisual({ status: 'closed', stage: 'cancelled', reason: '已撤回' }, undefined, true).icon, 'cancelled')
})

test('第 10 节输入区提示策略、设备离线判定与真实耗时格式化', () => {
  assert.equal(composerShowsCapNotice({ mode: 'acp_immediate', can_send: true, can_wake_now: true, can_cancel_turn: false, queue_mutable: false, label: '可直接发送', reason: '' }), false)
  assert.equal(composerShowsCapNotice({ mode: 'rex_queue', can_send: true, can_wake_now: true, can_cancel_turn: false, queue_mutable: true, label: '可唤醒新一轮', reason: '' }), false)
  assert.equal(composerShowsCapNotice({ mode: 'busy_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '本轮结束后送达', reason: '' }), false)
  assert.equal(composerShowsCapNotice({ mode: 'next_turn_only', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '未待命', reason: '' }), false)
  assert.equal(composerShowsCapNotice({ mode: 'offline_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '设备离线，消息仅暂存', reason: '' }), true)
  assert.equal(isDeviceOfflineCap({ state: 'waiting_reply', delivery_cap: { mode: 'offline_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '', reason: '' } }), true)
  assert.equal(isDeviceOfflineCap({ state: 'waiting_reply', offline_at: '2026-12-18T10:00:00Z', delivery_cap: { mode: 'offline_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '', reason: '' } }), false)
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T10:00:00Z'), '')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', ''), '')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T10:00:00.800Z'), '')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T10:00:38Z'), '38s')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T10:01:35Z'), '1m 35s')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T10:12:00Z'), '12m')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T11:00:00Z'), '1h')
  assert.equal(formatRealTurnDuration('2026-12-18T10:00:00Z', '2026-12-18T11:05:00Z'), '1h 5m')
})

test('第 10 条统一过程时间线：工具、inbox、actions 按实际时间稳定混排且绝不收入待审批/待答复', () => {
  const turn: Turn = {
    id: 't-mix',
    start: '2026-12-18T11:00:00Z',
    end: '2026-12-18T11:12:00Z',
    source: 'web',
    prompt: 'ok继续',
    reply: '处理完成',
    inbox: [
      { id: 'w-1', kind: 'inbox', at: '2026-12-18T11:00:00Z', web: true, text: 'ok继续', refs: [] },
      { id: 'in-early', kind: 'inbox', at: '2026-12-18T10:59:50Z', delivered_at: '2026-12-18T11:00:00Z', via: 'tell', fyi: true, text: '启动通知', refs: [] },
      { id: 'in-mid', kind: 'inbox', at: '2026-12-18T11:01:00Z', delivered_at: '2026-12-18T11:01:00Z', via: 'tell', fyi: true, text: '中途补充', refs: [] },
      { id: 'in-same', kind: 'inbox', at: '2026-12-18T11:02:00Z', via: 'tell', fyi: true, text: '同毫秒到达', refs: [] },
    ],
    items: [
      { id: 'act-mid', kind: 'comment', at: '2026-12-18T11:00:45Z', text: '记录阶段进展', refs: [] },
      { id: 'act-same', kind: 'comment', at: '2026-12-18T11:02:00Z', text: '同毫秒动作', refs: [] },
      { id: 'dec-urgent', kind: 'raise', at: '2026-12-18T11:00:30Z', dec: 'D-99', dec_status: 'pending', dec_title: '待确认', refs: ['D-99'] },
      { id: 'act-no-time', kind: 'comment', at: '', text: '无时间戳兜底', refs: [] },
    ],
    tools: {
      n: 3,
      sub: 0,
      names: [{ name: 'Read', n: 2 }, { name: 'Bash', n: 1 }],
      list: [
        { name: 'Read', brief: 'a.ts', at: '2026-12-18T11:00:20Z' },
        { name: 'Bash', brief: 'npm test', at: '2026-12-18T11:01:30Z' },
        { name: 'Read', brief: 'same-ms.ts', at: '2026-12-18T11:02:00Z' },
      ],
    },
    after: [],
    after_tools: { n: 0, sub: 0, names: {}, list: [] },
    notes: [],
  }

  const entries = buildTurnProcessEntries(turn)
  assert.deepEqual(
    entries.map((e) => (e.kind === 'tool' ? `tool:${e.tool.brief}` : `${e.kind}:${e.id}`)),
    [
      'inbox:in-early',
      'tool:a.ts',
      'action:act-mid',
      'inbox:in-mid',
      'tool:npm test',
      // 同毫秒严格按 inbox → tool → action 稳定排序
      'inbox:in-same',
      'tool:same-ms.ts',
      'action:act-same',
      // 缺时间戳沉底，不破坏排序
      'action:act-no-time',
    ],
  )
  // 待答复决策绝不进入过程折叠面板
  assert.equal(entries.some((e) => e.id === 'dec-urgent'), false)

  // 单类场景：仅工具 / 仅内部动态
  const toolsOnly = buildTurnProcessEntries({ ...turn, inbox: [], items: [] })
  assert.equal(toolsOnly.length, 3)
  assert.equal(toolsOnly.every((e) => e.kind === 'tool'), true)

  const internalOnly = buildTurnProcessEntries({ ...turn, tools: { n: 0, sub: 0, names: [], list: [] } })
  assert.equal(internalOnly.length, 6)
  assert.equal(internalOnly.some((e) => e.kind === 'tool'), false)
})

test('R-905 §11.2 连续用户消息分组：同源 5 分钟内合并仅末尾显时间，待送/失败/附件/跨源/超窗/穿插均不合并', () => {
  const m = computeUserGroupMap([
    { kind: 'user', entry: { key: 'u1', source: 'web', at: '2026-12-18T10:00:00Z' } },
    { kind: 'user', entry: { key: 'u2', source: 'web', at: '2026-12-18T10:02:00Z' } },
    { kind: 'user', entry: { key: 'u3', source: 'web', at: '2026-12-18T10:04:30Z' } },
    // 超过 5 分钟断开新组
    { kind: 'user', entry: { key: 'u4', source: 'web', at: '2026-12-18T10:12:00Z' } },
    // 来源不同（terminal vs web）断开
    { kind: 'user', entry: { key: 'u5', source: 'terminal', at: '2026-12-18T10:12:30Z' } },
    // 带附件不合并
    { kind: 'user', entry: { key: 'u6', source: 'terminal', at: '2026-12-18T10:13:00Z', hasFiles: true } },
    // 穿插非用户内容断开
    { kind: 'user', entry: { key: 'u7', source: 'web', at: '2026-12-18T10:14:00Z' } },
    { kind: 'break' },
    { kind: 'user', entry: { key: 'u8', source: 'web', at: '2026-12-18T10:14:30Z' } },
    // 待送排队与失败绝不合并
    {
      kind: 'user',
      entry: {
        key: 'u9',
        source: 'web',
        at: '2026-12-18T10:15:00Z',
        delivery: { id: 'm9', status: 'queued', stage: 'saved', mutable: true },
      },
    },
    { kind: 'user', entry: { key: 'u10', source: 'web', at: '2026-12-18T10:15:10Z', optimisticState: 'failed' } },
  ])

  assert.deepEqual(m.get('u1'), { pos: 'first', showMeta: false, tightTop: false })
  assert.deepEqual(m.get('u2'), { pos: 'middle', showMeta: false, tightTop: true })
  assert.deepEqual(m.get('u3'), { pos: 'last', showMeta: true, tightTop: true })
  assert.deepEqual(m.get('u4'), { pos: 'single', showMeta: true, tightTop: false })
  assert.deepEqual(m.get('u5'), { pos: 'single', showMeta: true, tightTop: false })
  assert.deepEqual(m.get('u6'), { pos: 'single', showMeta: true, tightTop: false })
  assert.deepEqual(m.get('u7'), { pos: 'single', showMeta: true, tightTop: false })
  assert.deepEqual(m.get('u8'), { pos: 'single', showMeta: true, tightTop: false })
  assert.deepEqual(m.get('u9'), { pos: 'single', showMeta: true, tightTop: false })
  assert.deepEqual(m.get('u10'), { pos: 'single', showMeta: true, tightTop: false })

  assert.equal(isUserMessageMergeable({ key: 'ok', source: 'web', at: '2026-12-18T10:00:00Z' }), true)
  assert.equal(isUserMessageMergeable({ key: 'att', source: 'web', at: '2026-12-18T10:00:00Z', hasFiles: true }), false)
  assert.equal(
    isUserMessageMergeable({
      key: 'off',
      source: 'web',
      at: '2026-12-18T10:00:00Z',
      delivery: { id: 'off', status: 'offline', stage: 'saved', mutable: false },
    }),
    false,
  )
})

test('stripMarkdownToPlain 与 formatSessionPreview 彻底清除原始链接、粗体与截断反引号', () => {
  assert.equal(
    formatSessionPreview('已依据 [review-v2.md](file:///Users/miose/.codex/visualizations/review'),
    '已依据 review-v2.md',
  )
  assert.equal(
    formatSessionPreview('这轮重构有明显进步。**桌面端排版'),
    '这轮重构有明显进步。桌面端排版',
  )
  assert.equal(
    formatSessionPreview('对，上一轮我只盯着 `.atlas-nav'),
    '对，上一轮我只盯着 .atlas-nav',
  )
  assert.equal(
    stripMarkdownToPlain('## 标题\n- [x] 完成 `R-909` [查看](https://example.com) 与 **回归**'),
    '标题 完成 R-909 查看 与 回归',
  )
})

test('会话语义标题优先展示任务内容，不被自动生成的 项目-工具 寻址代号压死', () => {
  // 1. 系统自动生成的 kitestring-agy / kitestring-codex-2 被识别为自动句柄
  const autoAgy = makeSession({
    key: 'agy:1',
    tool: 'agy',
    cwd: '/Users/miose/Projects/kitestring',
    project_name: 'kitestring',
    name: 'kitestring-agy',
    name_custom: false,
    title: '',
    first_prompt: '/goal 请在 /Users/miose/Projects/kitestring 仓库完成会话工作区重构与回归。',
    last_prompt: '继续',
  })
  assert.equal(isAutoDefaultSessionName(autoAgy), true)
  assert.equal(baseSessionName(autoAgy), '会话工作区重构与回归')
  assert.equal(sessionHandle(autoAgy), 'kitestring-agy')

  // 2. 带 -2 序号的默认名同样降级，优先模型标题 > note > 关联需求 > 首条提问
  const withModelTitle = makeSession({
    key: 'codex:2',
    tool: 'codex',
    cwd: '/Users/miose/Projects/kitestring',
    project_name: 'kitestring',
    name: 'kitestring-codex-2',
    title: '排查 PDF 缩放偏移',
    first_prompt: '请排查缩放偏移问题',
  })
  assert.equal(baseSessionName(withModelTitle), '排查 PDF 缩放偏移')

  const withReq = makeSession({
    key: 'agy:3',
    tool: 'agy',
    cwd: '/Users/miose/Projects/kitestring',
    project_name: 'kitestring',
    name: 'kitestring-agy-2',
    title: '',
    requirements: [{ id: 'r1', code: 'R-905', title: '统一会话工作区', status: 'in_progress' }],
  })
  assert.equal(baseSessionName(withReq), 'R-905 统一会话工作区')

  // 3. 人工/代理显式自定义名永远最高优先级（即使形似连字符英文）
  const custom = makeSession({
    key: 'agy:4',
    tool: 'agy',
    cwd: '/Users/miose/Projects/kitestring',
    project_name: 'kitestring',
    name: '前端精修专员',
    name_custom: true,
    title: '模型标题不应覆盖自定义名',
  })
  assert.equal(isAutoDefaultSessionName(custom), false)
  assert.equal(baseSessionName(custom), '前端精修专员')
  assert.equal(sessionHandle(custom), '')

  // 4. derivePromptTitle 缩短文件路径、忽略斜杠命令并优先在逗号处整句收尾
  assert.equal(
    derivePromptTitle('/Users/miose/.codex/review-v2.md 根据报告进一步整改，不要降级'),
    'review-v2.md 根据报告进一步整改',
  )
})
