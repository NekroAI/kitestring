import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import type { InfiniteData } from '@tanstack/react-query'
import {
  applyLiveSessionMsg,
  buildTurnTimeline,
  countVisibleTurnEntries,
  resolveTurnMessages,
  type Turn,
  type TurnsPage,
} from './liveTurns.ts'
import { mergePages } from './turns.ts'

function basePage(turns: Turn[] = []): InfiniteData<TurnsPage> {
  return {
    pageParams: [''],
    pages: [
      {
        turns,
        more: false,
        objects: [],
        pending: [],
        agent_models: {},
        running: [],
      },
    ],
  }
}

describe('liveTurns (R-909)', () => {
  it('applies prompt, commentary, multi-final without Stop, progressive update, late ordering, and tool incrementally', () => {
    let data: InfiniteData<TurnsPage> | undefined = basePage([])

    let res = applyLiveSessionMsg(data, {
      rev: 1,
      session_key: 'codex:s1',
      kind: 'prompt',
      turn_id: 'turn-1',
      prompt: { id: 'ev-p1', turn_id: 'turn-1', source: 'terminal', text: '[USER_1]', at: '2026-12-18T10:04:17Z' },
    })
    assert.equal(res.patched, true)
    data = res.data

    res = applyLiveSessionMsg(data, {
      rev: 2,
      session_key: 'codex:s1',
      kind: 'message',
      turn_id: 'turn-1',
      message: { id: 'm1', source_id: 'msg_c1', phase: 'commentary', seq: 1, text: '正在核对日志', at: '2026-12-18T10:04:34Z' },
    })
    data = res.data

    res = applyLiveSessionMsg(data, {
      rev: 3,
      session_key: 'codex:s1',
      kind: 'tool',
      turn_id: 'turn-1',
      tool: { name: 'exec', brief: 'git status', at: '2026-12-18T10:04:40Z' },
    })
    data = res.data

    // 乱序到达（f2 先于 f1）且无 Stop
    res = applyLiveSessionMsg(data, {
      rev: 4,
      session_key: 'codex:s1',
      kind: 'message',
      turn_id: 'turn-1',
      message: { id: 'm3', source_id: 'msg_f2', phase: 'final', seq: 3, text: '[FINAL_2]', at: '2026-12-18T10:09:00Z' },
    })
    data = res.data
    res = applyLiveSessionMsg(data, {
      rev: 5,
      session_key: 'codex:s1',
      kind: 'message',
      turn_id: 'turn-1',
      message: { id: 'm2', source_id: 'msg_f1', phase: 'final', seq: 2, text: '[FINAL_1]', at: '2026-12-18T10:05:49Z' },
    })
    data = res.data

    // 同 source_id 渐进更新同条
    res = applyLiveSessionMsg(data, {
      rev: 6,
      session_key: 'codex:s1',
      kind: 'message',
      turn_id: 'turn-1',
      message: { id: 'm3', source_id: 'msg_f2', phase: 'final', seq: 3, text: '[FINAL_2] 已补全', at: '2026-12-18T10:09:00Z' },
    })
    data = res.data

    const turns = data?.pages[0].turns ?? []
    assert.equal(turns.length, 1)
    assert.equal(turns[0].end, undefined)
    assert.equal(turns[0].tools.n, 1)
    const msgs = resolveTurnMessages(turns[0])
    assert.deepEqual(
      msgs.map((m) => [m.phase, m.text]),
      [
        ['commentary', '正在核对日志'],
        ['final', '[FINAL_1]'],
        ['final', '[FINAL_2] 已补全'],
      ],
    )
    assert.equal(countVisibleTurnEntries(turns), 4)

    // Stop 到达且正文相同：与既有 final 去重
    res = applyLiveSessionMsg(data, {
      rev: 7,
      session_key: 'codex:s1',
      kind: 'stop',
      turn_id: 'turn-1',
      stop: { id: 'ev-stop', turn_id: 'turn-1', at: '2026-12-18T10:09:01Z', reply: '[FINAL_2] 已补全', reply_kind: 'full' },
    })
    data = res.data
    assert.equal(resolveTurnMessages(data!.pages[0].turns![0]).length, 3)
    assert.equal(data!.pages[0].turns![0].end, '2026-12-18T10:09:01Z')
  })

  it('keeps legacy Stop-only turns unchanged when messages is empty', () => {
    const legacy: Turn = {
      id: 't-old',
      start: '2026-12-18T09:00:00Z',
      end: '2026-12-18T09:01:00Z',
      source: 'terminal',
      prompt: 'hi',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      reply: 'legacy reply',
      reply_id: 'ev-r1',
      reply_kind: 'full',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
    }
    const msgs = resolveTurnMessages(legacy)
    assert.equal(msgs.length, 1)
    assert.equal(msgs[0].entryId, 'r:ev-r1')
    assert.equal(msgs[0].text, 'legacy reply')
  })

  it('S9: orders Q1 -> A1 -> web Q2 (via ks wait) -> A2 chronologically in one open turn and splits non-truncated tools accurately', () => {
    const turn: Turn = {
      id: 'turn-open',
      start: '2026-12-18T10:00:00Z',
      source: 'terminal',
      prompt: 'Q1',
      prompt_id: 'ev-p1',
      inbox: [
        {
          id: 'web-q2',
          kind: 'inbox',
          web: true,
          text: 'Q2 追问',
          at: '2026-12-18T10:02:00Z',
          delivered_at: '2026-12-18T10:02:05Z',
          delivery: { status: 'woke', stage: 'processing', reason: '已送达，处理中', version: 1 },
          refs: [],
        },
      ],
      items: [],
      tools: {
        n: 3,
        sub: 0,
        names: [
          { name: 'Read', n: 2 },
          { name: 'Bash', n: 1 },
        ],
        list: [
          { name: 'Read', brief: 'a.go', at: '2026-12-18T10:00:10Z' },
          { name: 'Bash', brief: 'go test', at: '2026-12-18T10:00:20Z' },
          { name: 'Read', brief: 'b.go', at: '2026-12-18T10:02:15Z' },
        ],
      },
      messages: [
        { id: 'm1', source_id: 's1', phase: 'final', seq: 1, text: 'A1', at: '2026-12-18T10:01:00Z' },
        { id: 'm2', source_id: 's2', phase: 'final', seq: 2, text: 'A2', at: '2026-12-18T10:03:00Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }

    const timeline = buildTurnTimeline(turn)
    assert.deepEqual(
      timeline.map((e) => {
        if (e.kind === 'terminal_prompt') return `user:${e.text}`
        if (e.kind === 'web_input') return `web:${e.item.text}@${e.at}->${e.deliveredAt}`
        if (e.kind === 'process') return `proc:${e.toolCount}`
        if (e.kind === 'message') return `msg:${e.msg.text}`
        return e.kind
      }),
      [
        'user:Q1',
        'proc:2',
        'msg:A1',
        'web:Q2 追问@2026-12-18T10:02:00Z->2026-12-18T10:02:05Z',
        'proc:1',
        'msg:A2',
      ],
    )
    assert.equal(countVisibleTurnEntries([turn]), 4)
  })

  it('S9: preserves actual send time for mid-turn interjection, breaks equal-timestamp ties by delivery causality, and never fabricates counts on truncated tools', () => {
    // 1. 轮内插话：Q2 在 A1 发出前已发送，但送达在 A1 之后
    const interject: Turn = {
      id: 'turn-interject',
      start: '2026-12-18T10:00:00Z',
      source: 'terminal',
      prompt: 'Q1',
      prompt_id: 'p1',
      inbox: [
        {
          id: 'w-q2',
          kind: 'inbox',
          web: true,
          text: 'Q2 插话',
          at: '2026-12-18T10:00:30Z',
          delivered_at: '2026-12-18T10:01:05Z',
          refs: [],
        },
      ],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [
        { id: 'm1', source_id: 's1', phase: 'final', seq: 1, text: 'A1', at: '2026-12-18T10:01:00Z' },
        { id: 'm2', source_id: 's2', phase: 'final', seq: 2, text: 'A2', at: '2026-12-18T10:02:00Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    assert.deepEqual(
      buildTurnTimeline(interject).map((e) => (e.kind === 'terminal_prompt' ? e.text : e.kind === 'web_input' ? e.item.text : e.kind === 'message' ? e.msg.text : e.kind)),
      ['Q1', 'Q2 插话', 'A1', 'A2'],
    )

    // 2. 相同时间戳：A1 与 Q2 同秒但 Q2 稍晚送达 -> A1 在前，Q2 在后；Q2 与 A2 同秒送达 -> Q2 在前
    const equalTs: Turn = {
      id: 'turn-eq',
      start: '2026-12-18T10:00:00Z',
      source: 'web',
      inbox: [
        { id: 'q1', kind: 'inbox', web: true, text: 'Q1', at: '2026-12-18T10:00:00Z', delivered_at: '2026-12-18T10:00:00Z', refs: [] },
        { id: 'q2', kind: 'inbox', web: true, text: 'Q2', at: '2026-12-18T10:01:00Z', delivered_at: '2026-12-18T10:01:02Z', refs: [] },
      ],
      items: [],
      tools: {
        n: 250, // 截断工具列表：n > list.length
        sub: 0,
        names: [{ name: 'Read', n: 200 }],
        list: [
          { name: 'Read', brief: '1.go', at: '2026-12-18T10:00:10Z' },
          { name: 'Read', brief: '2.go', at: '2026-12-18T10:01:10Z' },
        ],
      },
      messages: [
        { id: 'a1', source_id: 'sa1', phase: 'final', seq: 1, text: 'A1', at: '2026-12-18T10:01:00Z' },
        { id: 'a2', source_id: 'sa2', phase: 'final', seq: 2, text: 'A2', at: '2026-12-18T10:01:02Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const eqTimeline = buildTurnTimeline(equalTs)
    assert.deepEqual(
      eqTimeline.map((e) => (e.kind === 'web_input' ? e.item.text : e.kind === 'message' ? e.msg.text : e.kind === 'process' ? `proc:${e.toolCount}:${e.truncated}` : e.kind)),
      ['Q1', 'proc:250:true', 'A1', 'Q2', 'A2'],
    )
  })

  it('S9: handles standalone web messages, pagination merge, and SSE commentary->final upgrade cleanly', () => {
    const page0: TurnsPage = {
      turns: [
        {
          id: 'web:w-standalone',
          start: '2026-12-18T10:05:00Z',
          source: 'web',
          standalone: true,
          inbox: [{ id: 'w-standalone', kind: 'inbox', web: true, text: '独立网页消息', at: '2026-12-18T10:05:00Z', delivered_at: '2026-12-18T10:05:01Z', refs: [] }],
          items: [],
          tools: { n: 0, sub: 0, names: [], list: [] },
          reply_kind: 'none',
          after: [],
          after_tools: { n: 0, sub: 0, names: [], list: [] },
          messages: [],
        },
        {
          id: 't-open',
          start: '2026-12-18T10:06:00Z',
          source: 'terminal',
          prompt: 'Q1',
          prompt_id: 'p-open',
          inbox: [],
          items: [],
          tools: { n: 0, sub: 0, names: [], list: [] },
          reply_kind: 'none',
          after: [],
          after_tools: { n: 0, sub: 0, names: [], list: [] },
          messages: [{ id: 'm-up', source_id: 'src-up', phase: 'commentary', seq: 1, text: '正在检查', at: '2026-12-18T10:06:10Z' }],
        },
      ],
      more: true,
      objects: [],
      pending: [],
      agent_models: {},
      running: [],
    }
    const page1: TurnsPage = {
      turns: [
        {
          id: 't-old',
          start: '2026-12-18T09:50:00Z',
          end: '2026-12-18T09:51:00Z',
          source: 'terminal',
          prompt: 'Q0',
          prompt_id: 'p-old',
          inbox: [],
          items: [],
          tools: { n: 0, sub: 0, names: [], list: [] },
          reply: 'A0',
          reply_id: 'r-old',
          reply_kind: 'full',
          after: [],
          after_tools: { n: 0, sub: 0, names: [], list: [] },
        },
      ],
      more: false,
      objects: [],
      pending: [],
      agent_models: {},
      running: [],
    }

    // S8 SSE 原地升级 commentary -> final
    const upgraded = applyLiveSessionMsg({ pageParams: ['', 'cursor'], pages: [page0, page1] }, {
      rev: 10,
      session_key: 'codex:s1',
      kind: 'message',
      turn_id: 't-open',
      message: { id: 'm-up', source_id: 'src-up', phase: 'final', seq: 1, text: '正在检查', at: '2026-12-18T10:06:10Z' },
    })
    assert.equal(upgraded.patched, true)
    const merged = mergePages(upgraded.data!.pages)
    assert.deepEqual(merged.map((x) => x.id), ['t-old', 'web:w-standalone', 't-open'])
    const openTimeline = buildTurnTimeline(merged[2])
    assert.equal(openTimeline.length, 2)
    assert.equal(openTimeline[1].kind, 'message')
    if (openTimeline[1].kind === 'message') {
      assert.equal(openTimeline[1].msg.phase, 'final')
    }
  })
})
