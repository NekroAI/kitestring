import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import type { InfiniteData } from '@tanstack/react-query'
import { applyLiveSessionMsg, countVisibleTurnEntries, resolveTurnMessages, type Turn, type TurnsPage } from './liveTurns.ts'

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
})
