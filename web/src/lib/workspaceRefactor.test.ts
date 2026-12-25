import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import type { InfiniteData } from '@tanstack/react-query'
import type { Session } from '../api/client.ts'
import {
  applyLiveSessionMsg,
  buildTurnTimeline,
  countVisibleTurnEntries,
  resolveTurnMessages,
  resolveTurnNotes,
  turnCompositeKey,
  type Turn,
  type TurnsPage,
} from './liveTurns.ts'
import {
  clearQueuedEdit,
  commitQueuedEditSave,
  getQueuedEditDraft,
  resetQueuedEditStoreForTest,
  startQueuedEdit,
  updateQueuedEditText,
} from './queuedEditStore.ts'
import { extractPathTail, formatToolCapsuleSummary, parseLiveToolText, presentToolCall } from './toolPresentation.ts'
import {
  applySessionPreviewUpdate,
  buildShortestUniqueDifferentiator,
  buildUniqueInstanceTags,
  composerShowsCapNotice,
  disambiguateSessionIdentities,
  findMatchedOptimisticIds,
  formatDateDividerLabel,
  formatFullTimestampWithZone,
  isTimeoutOrNetworkError,
  localClockHM,
  reconcileOptimisticSends,
  resolveComposerSendAction,
  resolveDeliveryVisual,
  turnMatchesSearch,
  type OptimisticSend,
} from './workspace.ts'
import { selectWorkspaceStatus } from './workspaceStatus.ts'
import {
  computeAppendedNewEntries,
  findLocateTarget,
  projectConversation,
  searchConversationBlocks,
} from './workspaceView.ts'

function mkSession(over: Partial<Session> & { key: string }): Session {
  return {
    activity: [],
    background: false,
    branch: 'main',
    client: '',
    compactions: 0,
    context_max: 200000,
    context_tokens: 40000,
    cwd: '/demo/repo',
    device_id: 'dev-1',
    device_name: 'mac-mini',
    digest_done: '',
    dirty: 0,
    last_active_at: '2026-12-19T10:00:00Z',
    last_prompt: '',
    last_tool: '',
    model: 'claude-opus-4-6',
    name: '开发一号',
    note: '',
    other_terminal: false,
    parked: false,
    pending_decisions: 0,
    permission_mode: 'default',
    project_id: 'proj-1',
    project_name: '纸鸢',
    recent_tools: [],
    remote_kill_terminal: false,
    requirements: [],
    role: 'dev',
    session_id: over.key,
    started_at: '2026-12-19T09:00:00Z',
    state: 'idle',
    state_detail: '',
    state_since: '2026-12-19T10:00:00Z',
    subagents: 0,
    summary: '',
    tasks: [],
    ticks: [],
    title: '开发一号',
    tool: 'claude',
    tools_stale: '',
    turn_tools: 0,
    turns: 1,
    wait_kind: '',
    worktree: false,
    ...over,
  }
}

function mkBasePage(turns: Turn[] = []): InfiniteData<TurnsPage> {
  return {
    pageParams: [''],
    pages: [{ turns, more: false, objects: [], pending: [], agent_models: {}, running: [] }],
  }
}

describe('会话工作区 Bug #04-#28 纯逻辑全量回归', () => {
  it('#14：完整工具明细恢复真实交错时序（Q → Read → 进展 → Bash → 答复），仅就地合并相邻工具', () => {
    const turn: Turn = {
      id: 't-interleave',
      start: '2026-12-19T07:00:00Z',
      end: '2026-12-19T07:05:00Z',
      source: 'terminal',
      prompt: '检查投递顺序',
      prompt_id: 'p1',
      inbox: [],
      items: [],
      tools: {
        n: 4,
        sub: 0,
        names: [{ name: 'Read', n: 2 }, { name: 'Bash', n: 2 }],
        list: [
          { name: 'Read', brief: 'web/src/lib/workspace.ts', at: '2026-12-19T07:00:10Z' },
          { name: 'Read', brief: 'web/src/lib/liveTurns.ts', at: '2026-12-19T07:00:20Z' },
          { name: 'Bash', brief: 'pnpm test', at: '2026-12-19T07:02:10Z' },
          { name: 'Bash', brief: 'go test ./internal/hub', at: '2026-12-19T07:02:20Z' },
        ],
      },
      messages: [
        { id: 'c1', source_id: 'sc1', phase: 'commentary', seq: 1, text: '先看源码确认逻辑。', at: '2026-12-19T07:00:05Z' },
        { id: 'c2', source_id: 'sc2', phase: 'commentary', seq: 2, text: '源码已定位，接下来跑测试。', at: '2026-12-19T07:01:00Z' },
        { id: 'f1', source_id: 'sf1', phase: 'final', seq: 3, text: '已确认，两次请求均已入队。', at: '2026-12-19T07:03:00Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }

    const tl = buildTurnTimeline(turn)
    assert.deepEqual(
      tl.map((e) => {
        if (e.kind === 'terminal_prompt') return `Q:${e.text}`
        if (e.kind === 'process') return `PROC:${e.toolCount}`
        if (e.kind === 'message') return `${e.msg.phase}:${e.msg.text}`
        return e.kind
      }),
      [
        'Q:检查投递顺序',
        'commentary:先看源码确认逻辑。',
        'PROC:2',
        'commentary:源码已定位，接下来跑测试。',
        'PROC:2',
        'final:已确认，两次请求均已入队。',
      ],
    )
  })

  it('评审验收集 1：12 次交错工具 + 3 段进展 + 3 句连续短答 + 追问 + 待答卡分组与边界正确', () => {
    const toolsList = Array.from({ length: 12 }, (_, i) => ({
      name: i < 4 ? 'Read' : i < 8 ? 'Grep' : 'Bash',
      brief: i < 4 ? `src/file_${i}.ts` : i < 8 ? `pattern_${i}` : `cmd_${i}`,
      at: new Date(Date.parse('2026-12-19T07:00:10Z') + (i < 4 ? i * 5000 : i < 8 ? 60000 + i * 5000 : 120000 + i * 5000)).toISOString(),
    }))
    const turn: Turn = {
      id: 't-complex',
      start: '2026-12-19T07:00:00Z',
      end: '2026-12-19T07:10:00Z',
      source: 'terminal',
      prompt: '排查并修复问题',
      prompt_id: 'p-c1',
      inbox: [
        {
          id: 'w-follow',
          kind: 'inbox',
          web: true,
          text: '顺便把离线恢复也看看',
          at: '2026-12-19T07:06:00Z',
          delivered_at: '2026-12-19T07:06:02Z',
          refs: [],
        },
      ],
      items: [
        {
          id: 'dec-42',
          kind: 'raise',
          at: '2026-12-19T07:07:00Z',
          dec: 'D-42',
          dec_status: 'pending',
          dec_title: '是否切流到新逻辑',
          refs: ['D-42'],
        },
      ],
      tools: { n: 12, sub: 0, names: [{ name: 'Read', n: 4 }, { name: 'Grep', n: 4 }, { name: 'Bash', n: 4 }], list: toolsList },
      messages: [
        { id: 'c1', source_id: 'c1', phase: 'commentary', seq: 1, text: '阶段进展一', at: '2026-12-19T07:00:05Z' },
        { id: 'c2', source_id: 'c2', phase: 'commentary', seq: 2, text: '阶段进展二', at: '2026-12-19T07:01:05Z' },
        { id: 'c3', source_id: 'c3', phase: 'commentary', seq: 3, text: '阶段进展三', at: '2026-12-19T07:02:05Z' },
        { id: 'f1', source_id: 'f1', phase: 'final', seq: 4, text: '已确认。', at: '2026-12-19T07:04:00Z' },
        { id: 'f2', source_id: 'f2', phase: 'final', seq: 5, text: '继续。', at: '2026-12-19T07:04:10Z' },
        { id: 'f3', source_id: 'f3', phase: 'final', seq: 6, text: '完成。', at: '2026-12-19T07:04:20Z' },
        { id: 'f4', source_id: 'f4', phase: 'final', seq: 7, text: '离线恢复已核对。', at: '2026-12-19T07:08:00Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }

    const proj = projectConversation([turn], [], [], { isActivelyRunning: false, now: Date.parse('2026-12-19T08:00:00Z') })
    const kinds = proj.blocks.map((b) => b.kind)
    // 日期分隔 → 用户提问 → 助手组1(3进展+3段工具+3短答合并为1组) → 追问气泡 → 待答决策边界卡 → 助手组2(离线回复)
    assert.deepEqual(kinds, ['date_divider', 'user_msg', 'assistant_group', 'user_msg', 'boundary_card', 'assistant_group'])

    const ag1 = proj.blocks[2]
    assert.equal(ag1.kind, 'assistant_group')
    if (ag1.kind === 'assistant_group') {
      assert.deepEqual(ag1.finalEntryIds, ['m:f1', 'm:f2', 'm:f3'])
      // 结束后 3 段进展，自动收起较早 2 段，保留最后 1 段与全部 3 条 final
      assert.equal(ag1.earlyCommentaryKeys.length, 2)
    }
  })

  it('#15：同毫秒 seq=1 final 与 seq=2 commentary 保持助手内部源顺序', () => {
    const turn: Turn = {
      id: 't-seq',
      start: '2026-12-19T07:00:00Z',
      source: 'terminal',
      prompt: 'hi',
      prompt_id: 'p1',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [
        { id: 'm-b', source_id: 'sb', phase: 'commentary', seq: 2, text: '补充说明', at: '2026-12-19T07:00:05.000Z' },
        { id: 'm-a', source_id: 'sa', phase: 'final', seq: 1, text: '先给结论', at: '2026-12-19T07:00:05.000Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const tl = buildTurnTimeline(turn).filter((e) => e.kind === 'message')
    assert.deepEqual(
      tl.map((e) => (e.kind === 'message' ? [e.msg.phase, e.msg.text] : [])),
      [
        ['final', '先给结论'],
        ['commentary', '补充说明'],
      ],
    )
  })

  it('#16 & #17 & #18：note 独立 entryId 解耦 note.to；复合轮次键防碰撞；note 与 Stop 去重不误吞同文短答', () => {
    const t1a: Turn = {
      id: 't1',
      start: '2026-12-19T07:00:00Z',
      end: '2026-12-19T07:01:00Z',
      source: 'web',
      inbox: [{ id: 'web1', kind: 'inbox', web: true, text: '请确认', at: '2026-12-19T07:00:00Z', refs: [] }],
      items: [],
      tools: { n: 1, sub: 0, names: [{ name: 'Read', n: 1 }], list: [{ name: 'Read', brief: 'a.ts', at: '2026-12-19T07:00:10Z' }] },
      notes: [
        { at: '2026-12-19T07:00:20Z', text: '收到，马上处理', to: 'web1' },
        { at: '2026-12-19T07:00:59Z', text: '全部完成', to: 'web1' },
      ],
      reply: '全部完成',
      reply_id: 'ev-stop-1',
      reply_kind: 'full',
      messages: [],
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
    }
    const t1b: Turn = {
      ...t1a,
      start: '2026-12-19T07:10:00Z',
      end: '2026-12-19T07:11:00Z',
      inbox: [],
      notes: [],
      reply: undefined,
      reply_id: undefined,
      reply_kind: 'none',
      messages: [
        { id: 'm1', source_id: 's1', phase: 'final', seq: 1, text: '收到', at: '2026-12-19T07:10:10Z' },
        { id: 'm2', source_id: 's2', phase: 'final', seq: 2, text: '收到', at: '2026-12-19T07:10:30Z' },
      ],
    }

    assert.notEqual(turnCompositeKey(t1a), turnCompositeKey(t1b))

    const tlA = buildTurnTimeline(t1a)
    const noteEntry = tlA.find((e) => e.kind === 'note')
    assert.ok(noteEntry && noteEntry.kind === 'note')
    // #16: note entryId 不等于 web1，replyTo 单独表达关联
    assert.notEqual(noteEntry.entryId, 'web1')
    assert.equal(noteEntry.replyTo, 'web1')
    // #18: 与 Stop 同文的 note「全部完成」不重复展示
    const allTextsA = tlA
      .filter((e) => e.kind === 'note' || e.kind === 'message')
      .map((e) => (e.kind === 'note' ? e.note.text : e.kind === 'message' ? e.msg.text : ''))
    assert.deepEqual(allTextsA, ['收到，马上处理', '全部完成'])

    // #17: 两个同 id 不同 start 的轮次拥有独立过程 anchorKey
    const procA = tlA.find((e) => e.kind === 'process')
    const procB = buildTurnTimeline(t1b).find((e) => e.kind === 'process')
    assert.ok(procA && procA.kind === 'process' && procB && procB.kind === 'process')
    assert.notEqual(procA.anchorKey, procB.anchorKey)

    // #18: 两条真实同文短答「收到」都保留
    assert.equal(resolveTurnMessages(t1b).length, 2)
  })

  it('#19 & #28：渲染并索引 after 与 after_tools', () => {
    const turn: Turn = {
      id: 't-after',
      start: '2026-12-19T07:00:00Z',
      end: '2026-12-19T07:01:00Z',
      source: 'terminal',
      prompt: '启动后台检查',
      prompt_id: 'p1',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply: '已派出子任务',
      reply_id: 'r1',
      reply_kind: 'full',
      messages: [],
      after: [{ id: 'af-1', kind: 'comment', at: '2026-12-19T07:02:00Z', text: '子任务留下的关键结论', refs: [] }],
      after_tools: {
        n: 2,
        sub: 2,
        names: [{ name: 'Bash', n: 2 }],
        list: [
          { name: 'Bash', brief: 'go test -race ./internal/daemon', at: '2026-12-19T07:02:10Z', sub: true },
          { name: 'Bash', brief: 'pnpm run build', at: '2026-12-19T07:02:20Z', sub: true },
        ],
      },
      notes: [],
    }

    assert.equal(turnMatchesSearch(turn, '关键结论').matched, true)
    assert.equal(turnMatchesSearch(turn, '-race').matched, true)

    const proj = projectConversation([turn], [], [], { isActivelyRunning: false })
    const afterHits = searchConversationBlocks(proj.blocks, '关键结论')
    assert.equal(afterHits.length, 1)
    assert.equal(afterHits[0].entryId, 'af-1')

    const afterToolHits = searchConversationBlocks(proj.blocks, '-race')
    assert.equal(afterToolHits.length, 1)
    assert.equal(afterToolHits[0].targetType, 'process_row')
    assert.ok(afterToolHits[0].processKey?.endsWith(':after'))
    assert.ok(afterToolHits[0].rowId)
  })

  it('#20：SSE 增量主代理提问不埋入工具计数（同时覆盖新 item 推送与旧 tool 推送兜底）', () => {
    const base = mkBasePage([
      {
        id: 't1',
        start: '2026-12-19T07:00:00Z',
        source: 'terminal',
        prompt: '开始',
        prompt_id: 'p1',
        inbox: [],
        items: [],
        tools: { n: 0, sub: 0, names: [], list: [] },
        reply_kind: 'none',
        after: [],
        after_tools: { n: 0, sub: 0, names: [], list: [] },
        messages: [],
      },
    ])

    // 新协议 kind: 'item'
    const res1 = applyLiveSessionMsg(base, {
      rev: 1,
      session_key: 'claude:s1',
      kind: 'item',
      turn_id: 't1',
      item: { id: 'ev-ask-1', kind: 'ask', at: '2026-12-19T07:00:10Z', text: '是否继续？', via: 'AskUserQuestion', refs: [] },
    })
    assert.equal(res1.patched, true)
    assert.equal(res1.needsRefetch, false)
    assert.equal(res1.data?.pages[0].turns?.[0].tools.n, 0)
    assert.equal(res1.data?.pages[0].turns?.[0].items?.length, 1)

    // 旧协议兜底 kind: 'tool' + !sub + AskUserQuestion
    const res2 = applyLiveSessionMsg(base, {
      rev: 2,
      session_key: 'claude:s1',
      kind: 'tool',
      turn_id: 't1',
      tool: { name: 'AskUserQuestion', brief: '选哪个方案？', at: '2026-12-19T07:00:10Z', sub: false },
    })
    assert.equal(res2.needsRefetch, true)
    assert.equal(res2.data?.pages[0].turns?.[0].tools.n, 0)
    assert.equal(res2.data?.pages[0].turns?.[0].items?.[0]?.kind, 'ask')
  })

  it('#21：空 wake 轮不虚计 1，且可见条目 ID 增量精确区分历史前插、乐观替换与真实新增', () => {
    const emptyWake: Turn = {
      id: 'w1',
      start: '2026-12-19T07:00:00Z',
      source: 'wake',
      wake: 'bg',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [],
    }
    assert.equal(countVisibleTurnEntries([emptyWake]), 0)
    const withInput: Turn = {
      ...emptyWake,
      inbox: [{ id: 'web-1', kind: 'inbox', web: true, text: 'hello', at: '2026-12-19T07:00:05Z', refs: [] }],
    }
    assert.equal(countVisibleTurnEntries([withInput]), 1)

    // 历史前插 old-1, old-2 -> 尾部新增为 0
    assert.equal(computeAppendedNewEntries(['m:1', 'm:2'], ['old-1', 'old-2', 'm:1', 'm:2']), 0)
    // 尾部真实新增 m:3 -> 1
    assert.equal(computeAppendedNewEntries(['m:1', 'm:2'], ['m:1', 'm:2', 'm:3']), 1)
    // 乐观消息替换为服务端同 ID -> 0
    assert.equal(computeAppendedNewEntries(['m:1', 'opt:req-1'], ['m:1', 'srv-1'], new Set(['srv-1'])), 0)
  })

  it('#22：侧栏预览与最近互动时间按解析后时间戳原子更新，拒绝较旧乱序 final 覆盖', () => {
    const cur = {
      last_preview: '最新答复',
      last_preview_kind: 'reply',
      last_interaction_at: '2026-12-19T10:05:00Z',
      last_active_at: '2026-12-19T10:05:00Z',
    }
    // 较旧的乱序 final 到达：预览与时间均保持不变
    const older = applySessionPreviewUpdate(cur, '旧答复', '2026-12-19T10:02:00Z')
    assert.equal(older, cur)
    assert.equal(older.last_preview, '最新答复')
    assert.equal(older.last_interaction_at, '2026-12-19T10:05:00Z')

    // 更新的 final 到达（含时区格式差异）：解析后时间戳更新则原子联动
    const newer = applySessionPreviewUpdate(cur, '更新后的答复', '2026-12-19T18:06:00+08:00')
    assert.equal(newer.last_preview, '更新后的答复')
    assert.equal(newer.last_interaction_at, '2026-12-19T18:06:00+08:00')
  })

  it('#23：末四位碰撞自动扩位生成唯一实例短码，且折叠历史不污染活跃会话标签', () => {
    const s1 = mkSession({ key: 'claude:sess-12abcd', session_id: 'sess-12abcd', name: '开发一号' })
    const s2 = mkSession({ key: 'claude:sess-13abcd', session_id: 'sess-13abcd', name: '开发一号' })
    const tags = buildUniqueInstanceTags([s1, s2])
    assert.equal(tags.get(s1.key), '#2abcd')
    assert.equal(tags.get(s2.key), '#3abcd')

    // 活跃会话唯一，历史中有同名已结束会话 -> 活跃会话不被污染，历史会话获得消歧
    const live = mkSession({ key: 'claude:live-1111', session_id: 'live-1111', name: '主调度', state: 'parked' })
    const archived = mkSession({ key: 'claude:old-2222', session_id: 'old-2222', name: '主调度', state: 'ended' })
    const idMap = disambiguateSessionIdentities([live, archived])
    assert.equal(idMap.get(live.key)?.label, '')
    assert.equal(idMap.get(live.key)?.instanceTag, '')
    assert.ok(idMap.get(archived.key)?.instanceTag)
  })

  it('#24：统一状态派生优先级——等待授权/等待回答/离线/压缩不亮旧 last_tool，列表离线高于运行', () => {
    const base = mkSession({
      key: 'claude:s1',
      last_tool: 'Bash',
      last_tool_at: '2026-12-19T10:00:00Z',
    })

    const approval = selectWorkspaceStatus({ ...base, state: 'waiting_approval', wait_kind: 'approval' }, { hasOpenTurn: true })
    assert.equal(approval.liveActivity, null)
    assert.equal(approval.isWaitingApproval, true)
    assert.equal(approval.listBadge, 'waiting')

    const answer = selectWorkspaceStatus({ ...base, state: 'waiting_reply', wait_kind: 'question' }, { hasOpenTurn: true })
    assert.equal(answer.liveActivity, null)
    assert.equal(answer.isWaitingAnswer, true)

    const offline = selectWorkspaceStatus(
      {
        ...base,
        state: 'running',
        delivery_cap: { mode: 'offline_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '设备离线', reason: '' },
      },
      { hasOpenTurn: true },
    )
    assert.equal(offline.liveActivity, null)
    assert.equal(offline.listBadge, 'offline')

    const compacting = selectWorkspaceStatus(
      { ...base, state: 'running', compact: { request_id: 'c1', status: 'running' } as Session['compact'] },
      { hasOpenTurn: true },
    )
    assert.equal(compacting.liveActivity, null)
    assert.equal(compacting.listBadge, 'compacting')

    const trulyRunning = selectWorkspaceStatus({ ...base, state: 'running' }, { hasOpenTurn: true })
    assert.deepEqual(trulyRunning.liveActivity, {
      kind: 'tool',
      tool: 'Bash',
      since: '2026-12-19T10:00:00Z',
      toolAt: '2026-12-19T10:00:00Z',
    })
    assert.equal(trulyRunning.listBadge, 'running')
  })

  it('#04/#05/#10/#25：断网识别、原地确认去重、路径尾部优先、截断工具如实披露与带时区完整时间', () => {
    assert.equal(isTimeoutOrNetworkError(new TypeError('Failed to fetch')), true)
    assert.equal(isTimeoutOrNetworkError(new Error('业务校验失败')), false)

    const opt: OptimisticSend = {
      clientRequestId: 'req-1',
      sessionKey: 's1',
      text: '已发送',
      files: [],
      at: '2026-12-19T10:00:00Z',
      state: 'confirmed',
      serverId: 'dec-99',
      delivery: { status: 'queued', stage: 'saved', reason: '已保存待送', version: 1, mutable: true },
    }
    assert.equal(resolveDeliveryVisual(opt.delivery, opt.state, true).icon, 'clock')
    // 快照未包含时继续保留，快照包含 serverId 后自动去重
    assert.equal(reconcileOptimisticSends([opt], [], []).length, 1)
    assert.equal(
      reconcileOptimisticSends([opt], [], [{ id: 'dec-99', kind: 'inbox', web: true, at: opt.at, text: opt.text, refs: [] }]).length,
      0,
    )

    // #10 路径尾部提取与截断披露
    assert.deepEqual(extractPathTail('web/src/app/workspace/ConversationPane.tsx'), {
      dir: 'web/src/app/workspace/',
      base: 'ConversationPane.tsx',
      full: 'web/src/app/workspace/ConversationPane.tsx',
    })
    const presented = presentToolCall({ name: 'Read', brief: 'web/src/app/workspace/ConversationPane.tsx', at: '2026-12-19T10:00:00Z' })
    assert.equal(presented.verb, '读取')
    assert.equal(presented.primaryObject, 'ConversationPane.tsx')

    const truncSum = formatToolCapsuleSummary({
      tools: Array.from({ length: 200 }, (_, i) => ({ name: 'Read', brief: `f${i}.ts`, at: '2026-12-19T10:00:00Z' })),
      toolCount: 237,
      internalTotal: 0,
      truncated: true,
    })
    assert.equal(truncSum.headline, '本轮共 237 步')
    assert.equal(truncSum.meta, '已记录 200 条明细')
    assert.equal(truncSum.headline.includes('f199.ts'), false)

    // 语义解析：write_file / update_steps / parseLiveToolText 均输出自然中文动作与分类图标
    const upd = presentToolCall({ name: 'update_steps', brief: '', at: '2026-12-19T10:00:00Z' })
    assert.equal(upd.verb, '更新任务清单')
    assert.equal(upd.category, 'plan')
    assert.equal(upd.recognized, true)
    const live = parseLiveToolText('write_file · CommandPaletteModal.tsx')
    assert.equal(live?.text, '写入 CommandPaletteModal.tsx')
    assert.equal(live?.category, 'write')

    // 连续静默纯工具回合合并为单个过程胶囊（3 + 2 + 4 = 9 步），不堆叠碎块
    const mkToolTurn = (id: string, start: string, end: string, count: number, toolName: string, brief: string): Turn => ({
      id,
      start,
      end,
      source: 'wake',
      standalone: true,
      inbox: [],
      items: [],
      tools: {
        n: count,
        sub: 0,
        names: [{ name: toolName, n: count }],
        list: Array.from({ length: count }, (_, i) => ({ name: toolName, brief: `${brief}-${i}`, at: start })),
      },
      messages: [],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    })
    const mergedProj = projectConversation(
      [
        mkToolTurn('t-p1', '2026-12-19T10:28:00Z', '2026-12-19T10:28:50Z', 3, 'read_file', 'main_test.go'),
        mkToolTurn('t-p2', '2026-12-19T10:29:00Z', '2026-12-19T10:29:30Z', 2, 'edit_file', 'atlas_next.go'),
        mkToolTurn('t-p3', '2026-12-19T10:29:40Z', '', 4, 'write_file', 'CommandPaletteModal.tsx'),
      ],
      [],
      [],
      { sessionKey: 'agy:merge-tools', now: Date.parse('2026-12-19T10:31:00Z') },
    )
    const ags = mergedProj.blocks.filter((b) => b.kind === 'assistant_group')
    assert.equal(ags.length, 1)
    assert.equal(ags[0].items.length, 1)
    assert.equal(ags[0].items[0].kind, 'process')
    if (ags[0].items[0].kind === 'process') {
      assert.equal(ags[0].items[0].block.toolCount, 9)
    }

    // #25 完整带时区时间与日期分隔
    const full = formatFullTimestampWithZone('2025-11-05T06:08:09Z')
    assert.match(full, /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} \(GMT[+-]\d+/)
    assert.match(localClockHM('2025-11-05T06:08:09Z'), /^\d{2}:\d{2}$/)
    assert.equal(formatDateDividerLabel('2026-12-19T06:00:00Z', Date.parse('2026-12-19T08:00:00Z')), '今天')
    assert.equal(formatDateDividerLabel('2026-12-18T06:00:00Z', Date.parse('2026-12-19T08:00:00Z')), '昨天')

    // #29 findLocateTarget 支持跨过程定位与早期进展展开标记
    const locProj = projectConversation(
      [
        {
          id: 't-loc',
          start: '2026-12-19T07:00:00Z',
          end: '2026-12-19T07:05:00Z',
          source: 'terminal',
          prompt: 'Q',
          prompt_id: 'p1',
          inbox: [],
          items: [{ id: 'act-hidden', kind: 'comment', at: '2026-12-19T07:00:10Z', text: '隐藏在过程里的留言', refs: [] }],
          tools: { n: 0, sub: 0, names: [], list: [] },
          messages: [
            { id: 'c1', source_id: 'c1', phase: 'commentary', seq: 1, text: '早进展1', at: '2026-12-19T07:01:00Z' },
            { id: 'c2', source_id: 'c2', phase: 'commentary', seq: 2, text: '早进展2', at: '2026-12-19T07:02:00Z' },
            { id: 'c3', source_id: 'c3', phase: 'commentary', seq: 3, text: '最近进展3', at: '2026-12-19T07:03:00Z' },
          ],
          reply_kind: 'none',
          after: [],
          after_tools: { n: 0, sub: 0, names: [], list: [] },
          notes: [],
        },
      ],
      [],
      [],
      { isActivelyRunning: false },
    )
    const locProc = findLocateTarget(locProj.blocks, 'act-hidden')
    assert.ok(locProc?.processKey)
    const locEarly = findLocateTarget(locProj.blocks, 'm:c1')
    assert.ok(locEarly?.earlyCommentaryGroupKey)
  })

  it('V2 A4 / A5：已接管确认消息精准回收；跨设备同名长前缀生成唯一短区分标识', () => {
    const opt1: OptimisticSend = {
      clientRequestId: 'creq-a4-1',
      sessionKey: 'claude:s1',
      text: 'v1',
      files: [],
      at: '2026-12-19T09:00:00Z',
      state: 'confirmed',
      serverId: 'srv-a4-1',
    }
    const opt2: OptimisticSend = {
      clientRequestId: 'creq-a4-2',
      sessionKey: 'claude:s1',
      text: 'still-pending',
      files: [],
      at: '2026-12-19T09:01:00Z',
      state: 'sending',
    }
    const matched = findMatchedOptimisticIds(
      [opt1, opt2],
      [],
      [{ id: 'srv-a4-1', kind: 'inbox', web: true, at: opt1.at, text: 'v2', refs: [] }],
    )
    assert.deepEqual(matched, ['creq-a4-1'])

    assert.deepEqual(
      buildShortestUniqueDifferentiator(['研发机房节点-上海-01', '研发机房节点-上海-02']),
      ['上海-01', '上海-02'],
    )
    const d1 = mkSession({
      key: 'claude:sh-1',
      session_id: 'sh-1',
      name: '开发一号',
      device_name: '研发机房节点-上海-01',
      project_name: '纸鸢工作区国际化与体验优化',
    })
    const d2 = mkSession({
      key: 'claude:sh-2',
      session_id: 'sh-2',
      name: '开发一号',
      device_name: '研发机房节点-上海-02',
      project_name: '纸鸢工作区国际化与体验优化',
    })
    const dis = disambiguateSessionIdentities([d1, d2])
    assert.equal(dis.get(d1.key)?.uniqueBadge, '上海-01')
    assert.equal(dis.get(d2.key)?.uniqueBadge, '上海-02')
    assert.notEqual(dis.get(d1.key)?.uniqueBadge, dis.get(d2.key)?.uniqueBadge)

    assert.equal(composerShowsCapNotice({ mode: 'next_turn_only', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '未待命', reason: '' }), false)
    assert.equal(composerShowsCapNotice({ mode: 'busy_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '本轮结束后送达', reason: '' }), false)
    assert.equal(resolveComposerSendAction({ mode: 'busy_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '', reason: '' }), 'queue')
    assert.equal(resolveComposerSendAction({ mode: 'next_turn_only', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '', reason: '' }), 'save')
    assert.equal(resolveComposerSendAction({ mode: 'standby_wake', can_send: true, can_wake_now: true, can_cancel_turn: false, queue_mutable: true, label: '', reason: '' }), 'send')
  })

  it('V2 B1 / B2 / B3 / B4：等待授权不折叠进展、结束后进展与工具一起折；跨轮必切组；note 禁用子串误删；after 与 after_tools 按时间归并', () => {
    const openTurn: Turn = {
      id: 't-open-b1',
      start: '2026-12-19T08:00:00Z',
      source: 'terminal',
      prompt: '检查写入',
      prompt_id: 'p-b1',
      inbox: [],
      items: [],
      tools: {
        n: 4,
        sub: 0,
        names: [{ name: 'Read', n: 4 }],
        list: [
          { name: 'Read', brief: 'a.ts', at: '2026-12-19T08:00:10Z' },
          { name: 'Read', brief: 'b.ts', at: '2026-12-19T08:00:11Z' },
          { name: 'Read', brief: 'c.ts', at: '2026-12-19T08:00:30Z' },
          { name: 'Read', brief: 'd.ts', at: '2026-12-19T08:00:50Z' },
        ],
      },
      messages: [
        { id: 'c1', source_id: 'c1', phase: 'commentary', seq: 1, text: '第一段说明', at: '2026-12-19T08:00:05Z' },
        { id: 'c2', source_id: 'c2', phase: 'commentary', seq: 2, text: '第二段说明', at: '2026-12-19T08:00:20Z' },
        { id: 'c3', source_id: 'c3', phase: 'commentary', seq: 3, text: '第三段说明', at: '2026-12-19T08:00:40Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const waitingProj = projectConversation([openTurn], [], [], { isActivelyRunning: false, isSessionEnded: false })
    const waitingGroup = waitingProj.blocks.find((b) => b.kind === 'assistant_group')
    assert.ok(waitingGroup && waitingGroup.kind === 'assistant_group')
    assert.equal(waitingGroup.isOpenTurn, true)
    assert.equal(waitingGroup.earlyFoldKeys.length, 0)

    const endedTurn: Turn = { ...openTurn, end: '2026-12-19T08:01:00Z' }
    const endedProj = projectConversation([endedTurn], [], [], { isActivelyRunning: false, isSessionEnded: false })
    const endedGroup = endedProj.blocks.find((b) => b.kind === 'assistant_group')
    assert.ok(endedGroup && endedGroup.kind === 'assistant_group')
    assert.equal(endedGroup.earlyCommentaryCount, 2)
    assert.equal(endedGroup.earlyToolCount, 3)
    assert.ok(endedGroup.earlyFoldKeys.length >= 4)

    const tDone: Turn = {
      id: 't-done',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:01:00Z',
      source: 'terminal',
      prompt: '任务一',
      prompt_id: 'p1',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [{ id: 'm-1', source_id: 'm-1', phase: 'final', seq: 1, text: '任务一完成', at: '2026-12-19T08:01:00Z' }],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const tWake: Turn = {
      id: 't-wake',
      start: '2026-12-19T09:24:00Z',
      source: 'wake',
      wake: 'bg',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [{ id: 'm-2', source_id: 'm-2', phase: 'final', seq: 1, text: '后台唤醒结果', at: '2026-12-19T09:24:10Z' }],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const splitProj = projectConversation([tDone, tWake], [], [], { isActivelyRunning: true })
    const agBlocks = splitProj.blocks.filter((b) => b.kind === 'assistant_group')
    assert.equal(agBlocks.length, 2)
    assert.equal(agBlocks[0].kind === 'assistant_group' && agBlocks[0].isRunning, false)
    assert.equal(agBlocks[1].kind === 'assistant_group' && agBlocks[1].isRunning, true)

    const subTurn: Turn = {
      id: 't-sub',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:02:00Z',
      source: 'web',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply: '目前还没准备好，稍后继续。',
      reply_id: 'r-sub',
      reply_kind: 'full',
      messages: [],
      notes: [
        { at: '2026-12-19T08:00:10Z', text: '好', to: 'w1' },
        { at: '2026-12-19T08:01:59Z', text: '目前还没准备好，稍后继续。', to: 'w2' },
      ],
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
    }
    const keptNotes = resolveTurnNotes(subTurn)
    assert.equal(keptNotes.length, 1)
    assert.equal(keptNotes[0].note.text, '好')

    const afterTurn: Turn = {
      id: 't-b4',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:01:00Z',
      source: 'terminal',
      prompt: '结束',
      prompt_id: 'p-b4',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [{ id: 'm-b4', source_id: 'm-b4', phase: 'final', seq: 1, text: '答复完毕', at: '2026-12-19T08:01:00Z' }],
      reply_kind: 'none',
      after: [{ id: 'af-99', kind: 'comment', at: '2026-12-19T08:02:39Z', text: '99 秒处留言', refs: [] }],
      after_tools: {
        n: 2,
        sub: 2,
        names: [{ name: 'Bash', n: 2 }],
        list: [
          { name: 'Bash', brief: 'step1', at: '2026-12-19T08:01:11Z', sub: true },
          { name: 'Bash', brief: 'step2', at: '2026-12-19T08:01:25Z', sub: true },
        ],
      },
      notes: [],
    }
    const b4Proj = projectConversation([afterTurn], [], [], { isActivelyRunning: false })
    const b4Kinds = b4Proj.blocks.filter((b) => b.kind !== 'date_divider').map((b) => b.kind)
    assert.deepEqual(b4Kinds, ['user_msg', 'assistant_group', 'after_process', 'boundary_card'])
    const ap = b4Proj.blocks.find((b) => b.kind === 'after_process')
    assert.ok(ap && ap.kind === 'after_process')
    assert.equal(ap.endAt, '2026-12-19T08:01:25Z')
  })

  it('V2 B5 / B6 / B7 / B9 / B10：队尾待送不吞新回复计数、过程内 26/27 条逐行命中、Stop 替换别名可定位、旧工具不假报、主/子同刻调用不合并', () => {
    assert.equal(computeAppendedNewEntries(['a', 'q1'], ['a', 'm:new', 'q1']), 1)
    assert.equal(computeAppendedNewEntries(['a', 'q1'], ['old-0', 'a', 'm:new', 'q1']), 1)
    assert.equal(computeAppendedNewEntries(['a', 'q1'], ['old-0', 'a', 'q1']), 0)

    const tools27 = Array.from({ length: 27 }, (_, i) => ({
      name: 'Read',
      brief: i >= 25 ? `目标-file-${i + 1}.ts` : `normal-${i + 1}.ts`,
      at: `2026-12-19T08:00:${String(i).padStart(2, '0')}Z`,
    }))
    const b6Turn: Turn = {
      id: 't-b6',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:01:00Z',
      source: 'terminal',
      prompt: '查文件',
      prompt_id: 'p-b6',
      inbox: [],
      items: [],
      tools: { n: 27, sub: 0, names: [{ name: 'Read', n: 27 }], list: tools27 },
      messages: [{ id: 'm-b6', source_id: 'm-b6', phase: 'final', seq: 1, text: '完成', at: '2026-12-19T08:01:00Z' }],
      reply: '完成',
      reply_id: 'r-stop',
      reply_kind: 'full',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const b6Proj = projectConversation([b6Turn], [], [], { isActivelyRunning: false })
    const hits = searchConversationBlocks(b6Proj.blocks, '目标')
    assert.equal(hits.length, 2)
    assert.equal(hits[0].rowIndex, 25)
    assert.equal(hits[1].rowIndex, 26)
    assert.notEqual(hits[0].rowId, hits[1].rowId)

    const aliasLoc = findLocateTarget(b6Proj.blocks, 'r:r-stop')
    assert.ok(aliasLoc)
    assert.equal(aliasLoc.entryId, 'm:m-b6')

    const staleToolSess = mkSession({
      state: 'running',
      last_tool: '上轮旧命令',
      last_tool_at: '2026-12-16T08:00:00Z',
      state_since: '2026-12-19T09:00:00Z',
    })
    const b9St = selectWorkspaceStatus(staleToolSess, {
      hasOpenTurn: true,
      activeTurnStart: '2026-12-19T09:00:00Z',
    })
    assert.equal(b9St.liveActivity?.kind, 'turn')
    assert.equal(b9St.liveActivity?.since, '2026-12-19T09:00:00Z')

    const base = mkBasePage([
      {
        id: 't-b10',
        start: '2026-12-19T08:00:00Z',
        source: 'terminal',
        prompt: '开始',
        prompt_id: 'p-b10',
        inbox: [],
        items: [],
        tools: { n: 0, sub: 0, names: [], list: [] },
        reply_kind: 'none',
        after: [],
        after_tools: { n: 0, sub: 0, names: [], list: [] },
        messages: [],
      },
    ])
    const r1 = applyLiveSessionMsg(base, {
      rev: 1,
      session_key: 'claude:s1',
      kind: 'tool',
      turn_id: 't-b10',
      tool: { name: 'Read', brief: 'same.ts', at: '2026-12-19T08:00:05Z', sub: false },
    })
    const r2 = applyLiveSessionMsg(r1.data, {
      rev: 2,
      session_key: 'claude:s1',
      kind: 'tool',
      turn_id: 't-b10',
      tool: { name: 'Read', brief: 'same.ts', at: '2026-12-19T08:00:05Z', sub: true },
    })
    assert.equal(r2.data?.pages[0].turns?.[0].tools.n, 2)
    assert.equal(r2.data?.pages[0].turns?.[0].tools.sub, 1)
    assert.equal(r2.data?.pages[0].turns?.[0].tools.list.length, 2)
  })

  it('V3 #01 / #03 / #07 / #09 / #10：修订号保存保草稿、无 pending 推高游标、长后缀短标、不跨 after_tools/wake 合并、保留独立同文 note', () => {
    // #01：保存 A 期间用户继续键入 B，旧提交回报只推进 baseVersion 绝不清空 B
    resetQueuedEditStoreForTest()
    const draft1 = startQueuedEdit({
      sessionKey: 'claude:s1',
      messageId: 'm-q1',
      baseVersion: 1,
      originalText: '原文',
      originalFiles: [],
      draftText: '草稿 A',
    })
    const submittedEditId = draft1.editId
    const submittedRev = draft1.revision
    updateQueuedEditText('claude:s1', 'm-q1', '草稿 B（保存期间追加）')
    const cleared = commitQueuedEditSave('claude:s1', 'm-q1', submittedEditId, submittedRev, 2, '草稿 A', [])
    assert.equal(cleared, false)
    const kept = getQueuedEditDraft('claude:s1', 'm-q1')
    assert.equal(kept?.draftText, '草稿 B（保存期间追加）')
    assert.equal(kept?.baseVersion, 2)
    const cleared2 = commitQueuedEditSave('claude:s1', 'm-q1', kept!.editId, kept!.revision, 3, kept!.draftText, [])
    assert.equal(cleared2, true)
    assert.equal(getQueuedEditDraft('claude:s1', 'm-q1'), undefined)
    clearQueuedEdit('claude:s1', 'm-q1')

    // #07：长共享后缀设备名提取紧凑开头差异，极长无短差异时退回短码 #xxxx
    const shortHead = buildShortestUniqueDifferentiator([
      '北京生产机房核心节点服务器',
      '上海生产机房核心节点服务器',
    ])
    assert.deepEqual(shortHead, ['北京', '上海'])
    const overlong = disambiguateSessionIdentities([
      { key: 'claude:aaaa1111', session_id: 'aaaa1111', title: '开发一号', device_name: '超长设备名称没有任何共同前后缀甲一二三四五六七' } as Session,
      { key: 'claude:bbbb2222', session_id: 'bbbb2222', title: '开发一号', device_name: '另外一台完全不相同的长名字设备乙八九十十一十二' } as Session,
    ])
    assert.ok((overlong.get('claude:aaaa1111')?.uniqueBadge.length ?? 99) <= 10)
    assert.ok((overlong.get('claude:bbbb2222')?.uniqueBadge.length ?? 99) <= 10)
    assert.notEqual(overlong.get('claude:aaaa1111')?.uniqueBadge, overlong.get('claude:bbbb2222')?.uniqueBadge)

    // #03 & #09：pending 不推高 lastLoadedAt；Stop 后的 after_tools 绝不与 83 分钟后的 wake 工具合并
    const tAfter: Turn = {
      id: 't-prev',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:02:00Z',
      source: 'terminal',
      prompt: '第一轮',
      prompt_id: 'p1',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply: '第一轮完成',
      reply_id: 'r1',
      reply_kind: 'final',
      after: [],
      after_tools: {
        n: 1,
        sub: 1,
        names: [{ name: 'Read', n: 1 }],
        list: [{ name: 'Read', brief: 'sub.go', at: '2026-12-19T08:03:00Z', sub: true }],
      },
      messages: [{ id: 'm1', source_id: 's1', phase: 'final', seq: 1, text: '第一轮完成', at: '2026-12-19T08:01:50Z' }],
    }
    const tWake: Turn = {
      id: 't-wake',
      start: '2026-12-19T09:26:00Z',
      source: 'wake',
      wake: 'timer',
      prompt: '',
      inbox: [],
      items: [],
      tools: {
        n: 1,
        sub: 0,
        names: [{ name: 'Bash', n: 1 }],
        list: [{ name: 'Bash', brief: 'go test', at: '2026-12-19T09:26:10Z' }],
      },
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [],
    }
    const proj = projectConversation(
      [tAfter, tWake],
      [{ id: 'pend-1', kind: 'inbox', web: true, text: '排队消息', at: '2026-12-19T10:00:00Z', refs: [] }],
      [],
      {
        sessionKey: 'claude:v3-check',
        isActivelyRunning: false,
        isSessionEnded: false,
        now: Date.parse('2026-12-19T10:05:00Z'),
      },
    )
    assert.equal(proj.lastLoadedAt, '2026-12-19T08:02:00Z')
    const afterBlocks = proj.blocks.filter((b) => b.kind === 'after_process')
    assert.equal(afterBlocks.length, 1, 'Stop 后的 after_tools 必须保持独立，不得与后续 wake 工具合并')

    // #10：早期 note 明确回复 q1 且正文为「好」，很久之后 Stop 也是「好」，独立 note 不得被误删
    const tNote: Turn = {
      id: 't-note',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:10:00Z',
      source: 'terminal',
      prompt: '主问题',
      prompt_id: 'p1',
      inbox: [{ id: 'q1', kind: 'inbox', web: true, text: '先确认一下', at: '2026-12-19T08:01:00Z', refs: [] }],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply: '好',
      reply_id: 'r-stop',
      reply_kind: 'final',
      notes: [{ at: '2026-12-19T08:01:05Z', text: '好', to: 'q1' }],
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
    }
    const notesKept = resolveTurnNotes(tNote)
    assert.equal(notesKept.length, 1)
    assert.equal(notesKept[0].note.text, '好')
  })

  it('v0.10.1 复评 P0-01 / P0-03 / P1-10：独立编辑生命周期 ID、严格服务端未读语义游标、统一 mid_reply 实时与历史去重', () => {
    // P0-01：保存 A -> 取消 -> 重新编辑 B（revision 同样为 2），旧 PATCH A 回执绝不得清除或污染 B
    resetQueuedEditStoreForTest()
    const editA = startQueuedEdit({
      sessionKey: 'claude:p001',
      messageId: 'm-1',
      baseVersion: 1,
      originalText: '原文',
      originalFiles: [],
      draftText: '原文',
    })
    updateQueuedEditText('claude:p001', 'm-1', '草稿 A')
    const snapA = getQueuedEditDraft('claude:p001', 'm-1')!
    assert.equal(snapA.revision, 2)

    // 取消并重新进入编辑 B（新 editId，但 revision 经一次输入后同样是 2）
    clearQueuedEdit('claude:p001', 'm-1')
    const editB = startQueuedEdit({
      sessionKey: 'claude:p001',
      messageId: 'm-1',
      baseVersion: 1,
      originalText: '原文',
      originalFiles: [],
      draftText: '原文',
    })
    assert.notEqual(editB.editId, editA.editId)
    updateQueuedEditText('claude:p001', 'm-1', '草稿 B')
    const snapB = getQueuedEditDraft('claude:p001', 'm-1')!
    assert.equal(snapB.revision, 2)

    // 旧 PATCH A 回执迟到 -> 既不清空 B，也不改写 B 的 baseVersion / originalText
    const staleResult = commitQueuedEditSave('claude:p001', 'm-1', snapA.editId, snapA.revision, 2, '草稿 A', [])
    assert.equal(staleResult, false)
    const afterStale = getQueuedEditDraft('claude:p001', 'm-1')!
    assert.equal(afterStale.editId, snapB.editId)
    assert.equal(afterStale.draftText, '草稿 B')
    assert.equal(afterStale.baseVersion, 1)
    assert.equal(afterStale.originalText, '原文')

    // 只有 B 自己的回执才清空 B
    const commitB = commitQueuedEditSave('claude:p001', 'm-1', snapB.editId, snapB.revision, 3, '草稿 B', [])
    assert.equal(commitB, true)
    assert.equal(getQueuedEditDraft('claude:p001', 'm-1'), undefined)

    // P0-03：正文 T、工具/内部过程/commentary/prompt 在 T+3s 时，lastLoadedAt 必须停留在 T，绝不推进至 T+3s
    const tP003: Turn = {
      id: 't-p003',
      start: '2026-12-19T10:00:00Z',
      source: 'terminal',
      prompt: '查状态',
      prompt_id: 'p-p003',
      inbox: [
        { id: 'in-int', kind: 'inbox', web: false, text: '团队内部消息', at: '2026-12-19T10:00:02Z', refs: [] },
        { id: 'in-web', kind: 'inbox', web: true, text: '网页追问', at: '2026-12-19T10:00:03Z', delivered_at: '2026-12-19T10:00:03Z', refs: [] },
      ],
      items: [
        { id: 'ask-tool', kind: 'ask', at: '2026-12-19T10:00:03Z', text: 'PreToolUse 提问', via: 'AskUserQuestion', refs: [] },
        { id: 'st-int', kind: 'status', to: 'review', at: '2026-12-19T10:00:03Z', refs: [] },
      ],
      tools: {
        n: 1,
        sub: 0,
        names: [{ name: 'Bash', n: 1 }],
        list: [{ name: 'Bash', brief: 'go test', at: '2026-12-19T10:00:03Z' }],
      },
      messages: [
        { id: 'm-final-T', source_id: 's-final-T', phase: 'final', seq: 1, text: '正式回复 T', at: '2026-12-19T10:00:00Z' },
        { id: 'm-comm-T3', source_id: 's-comm-T3', phase: 'commentary', seq: 2, text: '中间进展 T+3s', at: '2026-12-19T10:00:03Z' },
      ],
      notes: [{ at: '2026-12-19T10:00:03Z', text: '中途短答', to: 'in-web' }],
      reply_kind: 'none',
      after: [{ id: 'af-comment', kind: 'comment', at: '2026-12-19T10:00:04Z', text: '轮后评论', refs: [] }],
      after_tools: {
        n: 1,
        sub: 1,
        names: [{ name: 'Read', n: 1 }],
        list: [{ name: 'Read', brief: 'x.go', at: '2026-12-19T10:00:04Z', sub: true }],
      },
    }
    const projT = projectConversation([tP003], [], [], { isActivelyRunning: true })
    assert.equal(projT.lastLoadedAt, '2026-12-19T10:00:00Z')

    // 待处理决策（kind='raise' 且 dec_status='pending'）属于服务端未读语义，计入 lastLoadedAt
    const tWithPendingDec: Turn = {
      ...tP003,
      items: [
        ...tP003.items,
        { id: 'dec-1', kind: 'raise', dec: 'D-9', dec_status: 'pending', dec_title: '是否合并', at: '2026-12-19T10:00:02Z', refs: [] },
      ],
    }
    const projDec = projectConversation([tWithPendingDec], [], [], { isActivelyRunning: true })
    assert.equal(projDec.lastLoadedAt, '2026-12-19T10:00:02Z')

    // 仅有 prompt 与工具、无任何正式答复与待处理决策时，lastLoadedAt 为空，绝不伪造安全游标
    const tOnlyTools: Turn = {
      id: 't-tools-only',
      start: '2026-12-19T10:00:00Z',
      source: 'terminal',
      prompt: '跑测试',
      prompt_id: 'p-only',
      inbox: [],
      items: [],
      tools: { n: 1, sub: 0, names: [{ name: 'Bash', n: 1 }], list: [{ name: 'Bash', brief: 'pnpm test', at: '2026-12-19T10:00:03Z' }] },
      messages: [],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    assert.equal(projectConversation([tOnlyTools], [], [], { isActivelyRunning: true }).lastLoadedAt, '')

    // P1-10：无 note.to 的早期独立短答遇到同文 Stop 绝不仅凭文本相等删除
    const noToFarStop: Turn = {
      id: 't-p110-1',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:02:00Z',
      source: 'terminal',
      prompt: '主任务',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply: '好',
      reply_id: 'r-1',
      reply_kind: 'full',
      messages: [],
      notes: [{ at: '2026-12-19T08:00:30Z', text: '好' }],
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
    }
    assert.equal(resolveTurnNotes(noToFarStop).length, 1, '无 to 且距 Stop 90s 的独立短答不得被误删')

    // 无 note.to 但后方来了更新的网页消息，即使距 Stop <= 15s 也不得误删
    const noToNewerWeb: Turn = {
      ...noToFarStop,
      end: '2026-12-19T08:00:40Z',
      inbox: [{ id: 'q2', kind: 'inbox', web: true, text: '补充一句', at: '2026-12-19T08:00:35Z', delivered_at: '2026-12-19T08:00:35Z', refs: [] }],
    }
    assert.equal(resolveTurnNotes(noToNewerWeb).length, 1, '无 to 但之后有新网页消息时不得被误删')

    // 同一轮两条 note，前一条与 Stop 同文但非末尾 note，不得被误删
    const nonLastNote: Turn = {
      ...noToFarStop,
      end: '2026-12-19T08:00:38Z',
      notes: [
        { at: '2026-12-19T08:00:30Z', text: '好', to: 'q1' },
        { at: '2026-12-19T08:00:34Z', text: '正在检查', to: 'q1' },
      ],
    }
    assert.equal(resolveTurnNotes(nonLastNote).length, 2, '非末尾 note 不得与 Stop 误合并')

    // SSE 实时推送带 to 的 mid_reply 后遇到新网页消息与同文 Stop，保留独立短答
    const liveBase = mkBasePage([
      {
        id: 't-live-mid',
        start: '2026-12-19T08:00:00Z',
        source: 'terminal',
        prompt: '开始',
        inbox: [
          { id: 'q1', kind: 'inbox', web: true, text: '先确认', at: '2026-12-19T08:00:10Z', delivered_at: '2026-12-19T08:00:10Z', refs: [] },
          { id: 'q2', kind: 'inbox', web: true, text: '继续吗', at: '2026-12-19T08:00:25Z', delivered_at: '2026-12-19T08:00:25Z', refs: [] },
        ],
        items: [],
        tools: { n: 0, sub: 0, names: [], list: [] },
        messages: [],
        notes: [],
        reply_kind: 'none',
        after: [],
        after_tools: { n: 0, sub: 0, names: [], list: [] },
      },
    ])
    const afterMid = applyLiveSessionMsg(liveBase, {
      rev: 1,
      session_key: 'claude:s1',
      kind: 'mid_reply',
      turn_id: 't-live-mid',
      mid_reply: { at: '2026-12-19T08:00:12Z', text: '好', to: 'q1' },
    })
    const afterStop = applyLiveSessionMsg(afterMid.data, {
      rev: 2,
      session_key: 'claude:s1',
      kind: 'stop',
      turn_id: 't-live-mid',
      stop: { id: 'st-1', turn_id: 't-live-mid', at: '2026-12-19T08:00:30Z', reply: '好', reply_kind: 'full' },
    })
    const liveTurn = afterStop.data!.pages[0].turns![0]
    const liveNotes = resolveTurnNotes(liveTurn)
    assert.equal(liveNotes.length, 1)
    assert.equal(liveNotes[0].note.to, 'q1')
    assert.equal(liveNotes[0].note.text, '好')
  })

  it('防闪烁稳定性：前插内部动态不换组 key/后段过程 key；stop_blocked 补写 source_id 不换消息 key；并发工具保序；拆轮归属与 pending 回显去重；用户气泡全周期同 key', () => {
    // 1. AssistantGroupBlock key 与后段过程块 key 在前段补入 internalInbox 后保持完全稳定
    const beforeRefetch: Turn = {
      id: 't-stable',
      start: '2026-12-21T12:00:00Z',
      source: 'wake',
      wake: 'bg',
      inbox: [],
      items: [],
      tools: {
        n: 1,
        sub: 0,
        names: [{ name: 'Bash', n: 1 }],
        list: [{ name: 'Bash', brief: 'ks wait', at: '2026-12-21T12:00:20Z' }],
      },
      messages: [
        { id: 'ev-msg-1', source_id: '', phase: 'commentary', seq: 1, text: '先同步状态', at: '2026-12-21T12:00:10Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const afterRefetch: Turn = {
      ...beforeRefetch,
      // 全量拉取在 commentary 前补入了一条团队消息 internalInbox，且给 ev-msg-1 补写了 source_id
      inbox: [
        { id: 'act-tell-1', kind: 'inbox', web: false, text: '开发汇报完成', at: '2026-12-21T12:00:02Z', delivered_at: '2026-12-21T12:00:02Z', refs: [] },
      ],
      messages: [
        { id: 'ev-msg-1', source_id: 'agy:42', phase: 'commentary', seq: 1, text: '先同步状态', at: '2026-12-21T12:00:10Z' },
      ],
    }
    const projBefore = projectConversation([beforeRefetch], [], [], { isActivelyRunning: true })
    const projAfter = projectConversation([afterRefetch], [], [], { isActivelyRunning: true })
    const agBefore = projBefore.blocks.find((b) => b.kind === 'assistant_group')
    const agAfter = projAfter.blocks.find((b) => b.kind === 'assistant_group')
    assert.ok(agBefore && agBefore.kind === 'assistant_group' && agAfter && agAfter.kind === 'assistant_group')
    assert.equal(agBefore.key, agAfter.key, '前段补入 internalInbox 不得改变 AssistantGroupBlock key')

    const msgBefore = agBefore.items.find((it) => it.kind === 'commentary')
    const msgAfter = agAfter.items.find((it) => it.kind === 'commentary')
    assert.ok(msgBefore && msgAfter)
    assert.equal(msgBefore.key, msgAfter.key, '补写 source_id 不得改变同条消息的 React key')

    const procBefore = agBefore.items.find((it) => it.kind === 'process')
    const procAfterTail = agAfter.items.filter((it) => it.kind === 'process').at(-1)
    assert.ok(procBefore && procBefore.kind === 'process' && procAfterTail && procAfterTail.kind === 'process')
    assert.equal(procBefore.key, procAfterTail.key, '前段新增过程块不得导致后段过程块 key 顺移重挂')
    assert.equal(procBefore.anchorKey, procAfterTail.anchorKey)

    // 2. addToolCall 乱序到达时按时间戳排序，tools[last] 与服务端 ORDER BY time 一致
    let liveData = mkBasePage([
      {
        id: 't-order',
        start: '2026-12-21T12:00:00Z',
        source: 'terminal',
        prompt: '并发检查',
        inbox: [],
        items: [],
        tools: { n: 0, sub: 0, names: [], list: [] },
        messages: [],
        reply_kind: 'none',
        after: [],
        after_tools: { n: 0, sub: 0, names: [], list: [] },
        notes: [],
      },
    ])
    liveData = applyLiveSessionMsg(liveData, {
      rev: 1,
      session_key: 'agy:s1',
      kind: 'tool',
      turn_id: 't-order',
      tool: { name: 'Bash', brief: 'later-cmd', at: '2026-12-21T12:00:15Z' },
    }).data!
    liveData = applyLiveSessionMsg(liveData, {
      rev: 2,
      session_key: 'agy:s1',
      kind: 'tool',
      turn_id: 't-order',
      tool: { name: 'Read', brief: 'earlier-sub.ts', at: '2026-12-21T12:00:10Z', sub: true },
    }).data!
    const orderedTools = liveData.pages[0].turns![0].tools.list
    assert.deepEqual(
      orderedTools.map((x) => x.brief),
      ['earlier-sub.ts', 'later-cmd'],
    )

    // 3. placeMidWeb 拆出 web:<id> 半轮后，SSE 携带原 turn_id 的工具和消息仍归属拆出半轮（用户气泡下方）
    const splitBase = mkBasePage([
      {
        id: 'turn-agy-1',
        start: '2026-12-21T12:00:00Z',
        source: 'wake',
        wake: 'bg',
        inbox: [],
        items: [],
        tools: { n: 0, sub: 0, names: [], list: [] },
        messages: [],
        reply_kind: 'none',
        after: [],
        after_tools: { n: 0, sub: 0, names: [], list: [] },
        notes: [],
      },
      {
        id: 'web:act-99',
        start: '2026-12-21T12:01:00Z',
        source: 'web',
        inbox: [{ id: 'act-99', kind: 'inbox', web: true, text: '重开 codex', at: '2026-12-21T12:01:00Z', delivered_at: '2026-12-21T12:01:00Z', client_request_id: 'req-99', refs: [] }],
        items: [],
        tools: { n: 0, sub: 0, names: [], list: [] },
        messages: [],
        reply_kind: 'none',
        after: [],
        after_tools: { n: 0, sub: 0, names: [], list: [] },
        notes: [],
      },
    ])
    const afterSplitTool = applyLiveSessionMsg(splitBase, {
      rev: 3,
      session_key: 'agy:s1',
      kind: 'tool',
      turn_id: 'turn-agy-1',
      tool: { name: 'Bash', brief: 'ks session stop codex:1', at: '2026-12-21T12:01:05Z' },
    })
    assert.equal(afterSplitTool.data!.pages[0].turns![0].tools.n, 0, '插话后的工具不得跳到前半轮用户气泡上方')
    assert.equal(afterSplitTool.data!.pages[0].turns![1].tools.n, 1, '插话后的工具必须落在 web:<id> 拆出半轮')

    // 4. SSE prompt(wake) 缺省 wake 时自动补齐 'bg'，且托管回显命中 page0.pending 时原地迁移不闪双气泡
    const pendingPage: InfiniteData<TurnsPage> = {
      pageParams: [''],
      pages: [
        {
          turns: [],
          more: false,
          objects: [],
          pending: [
            {
              id: 'act-web-echo',
              kind: 'inbox',
              web: true,
              text: 'codex那个开发重新开一下',
              at: '2026-12-21T12:02:00Z',
              client_request_id: 'req-echo-1',
              delivery: { status: 'queued', stage: 'dispatched', reason: '已送入会话', version: 1 },
              refs: [],
            },
          ],
          agent_models: {},
          running: [],
        },
      ],
    }
    const afterWake = applyLiveSessionMsg(pendingPage, {
      rev: 4,
      session_key: 'agy:s1',
      kind: 'prompt',
      prompt: { id: 'ev-wake-1', source: 'wake', at: '2026-12-21T12:01:50Z' },
    })
    assert.equal(afterWake.data!.pages[0].turns![0].wake, 'bg')

    const afterEcho = applyLiveSessionMsg(afterWake.data, {
      rev: 5,
      session_key: 'agy:s1',
      kind: 'prompt',
      prompt: { id: 'ev-echo-1', source: 'terminal', text: 'codex那个开发重新开一下', at: '2026-12-21T12:02:02Z' },
    })
    assert.equal(afterEcho.data!.pages[0].pending.length, 0, '回显命中 pending 应即时移出 pending 消除双气泡')
    const echoedTurn = afterEcho.data!.pages[0].turns![1]
    assert.equal(echoedTurn.source, 'web')
    assert.equal(echoedTurn.inbox.length, 1)
    assert.equal(echoedTurn.inbox[0].id, 'act-web-echo')

    // 5. 同一网页消息从 optimistic -> pending -> turn.inbox 保持一致的 React key
    const opt: OptimisticSend = {
      clientRequestId: 'req-echo-1',
      sessionKey: 'agy:s1',
      text: 'codex那个开发重新开一下',
      files: [],
      at: '2026-12-21T12:02:00Z',
      state: 'sending',
    }
    const kOpt = projectConversation([], [], [opt], { isActivelyRunning: false }).blocks.find((b) => b.kind === 'user_msg')?.key
    const kPending = projectConversation([], pendingPage.pages[0].pending, [], { isActivelyRunning: false }).blocks.find((b) => b.kind === 'user_msg')?.key
    const kInbox = projectConversation([echoedTurn], [], [], { isActivelyRunning: true }).blocks.find((b) => b.kind === 'user_msg')?.key
    assert.equal(kOpt, 'u:req:req-echo-1')
    assert.equal(kPending, kOpt)
    assert.equal(kInbox, kOpt)
  })
})
