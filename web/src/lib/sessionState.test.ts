import assert from 'node:assert/strict'
import { test } from 'node:test'
import { displayState, isRetiredQuiet, isSessionEnded } from './sessionState.ts'

const RETIRED = '2026-12-03T03:49:09.407Z'
const AFTER_10S = '2026-12-03T03:49:19.407Z'
const AFTER_35S = '2026-12-03T03:49:44.407Z'
const AFTER_5M = '2026-12-03T03:54:09.407Z'
const BEFORE_5M = '2026-12-03T03:44:09.407Z'

test('agy 交班后不关对话停在 waiting_reply（含退场收尾 Stop）：归入已结束且不计运行中', () => {
  const s = {
    tool: 'agy',
    state: 'waiting_reply',
    retired_at: RETIRED,
    last_active_at: AFTER_35S, // 退场回复触发 Stop，比 retired_at 晚 35 秒
    last_user_input_at: null,
  }
  assert.equal(isRetiredQuiet(s), true)
  assert.equal(displayState(s), 'ended')
  assert.equal(isSessionEnded(s), true)
})

test('agy 交班时若卡在 running 且无交班后用户输入：归入已结束且不计入运行中', () => {
  const s = {
    tool: 'agy',
    state: 'running',
    retired_at: RETIRED,
    last_active_at: AFTER_10S,
    last_user_input_at: BEFORE_5M,
  }
  assert.equal(isRetiredQuiet(s), true)
  assert.equal(displayState(s), 'ended')
  assert.equal(isSessionEnded(s), true)
})

test('Claude Code 交班后：已退出或终端未关停在 parked/waiting_reply 均归入已结束', () => {
  const closed = {
    tool: 'claude',
    state: 'ended',
    retired_at: RETIRED,
    last_active_at: BEFORE_5M,
    last_user_input_at: BEFORE_5M,
  }
  assert.equal(displayState(closed), 'ended')
  assert.equal(isSessionEnded(closed), true)

  const openLeft = {
    tool: 'claude',
    state: 'waiting_reply',
    retired_at: RETIRED,
    last_active_at: AFTER_10S,
    last_user_input_at: BEFORE_5M,
  }
  assert.equal(isRetiredQuiet(openLeft), true)
  assert.equal(displayState(openLeft), 'ended')
  assert.equal(isSessionEnded(openLeft), true)
})

test('Codex 交班后：终端未关停在 waiting_reply/idle 归入已结束', () => {
  for (const state of ['waiting_reply', 'idle', 'parked']) {
    const s = {
      tool: 'codex',
      state,
      retired_at: RETIRED,
      last_active_at: AFTER_10S,
      last_user_input_at: BEFORE_5M,
    }
    assert.equal(isRetiredQuiet(s), true)
    assert.equal(displayState(s), 'ended')
    assert.equal(isSessionEnded(s), true)
  }
})

test('交班后用户又在旧会话里说话（Claude Code / Codex / agy）：照实际状态显示', () => {
  for (const tool of ['claude', 'codex', 'agy']) {
    // 刚说话正在运行
    const running = {
      tool,
      state: 'running',
      retired_at: RETIRED,
      last_active_at: AFTER_10S,
      last_user_input_at: AFTER_10S,
    }
    assert.equal(isRetiredQuiet(running), false)
    assert.equal(displayState(running), 'running')
    assert.equal(isSessionEnded(running), false)

    // 说完这轮回到 waiting_reply，依然按新动静照实际状态显示
    const replied = {
      tool,
      state: 'waiting_reply',
      retired_at: RETIRED,
      last_active_at: AFTER_5M,
      last_user_input_at: AFTER_10S,
    }
    assert.equal(isRetiredQuiet(replied), false)
    assert.equal(displayState(replied), 'waiting_reply')
    assert.equal(isSessionEnded(replied), false)
  }
})

test('交班超过宽限期后出现实时运行态（无 last_user_input_at 兜底）：照实际状态显示', () => {
  const s = {
    tool: 'agy',
    state: 'running',
    retired_at: RETIRED,
    last_active_at: AFTER_5M,
    last_user_input_at: null,
  }
  assert.equal(isRetiredQuiet(s), false)
  assert.equal(displayState(s), 'running')
  assert.equal(isSessionEnded(s), false)
})

test('手动归档 done_at 与等待回答 wait_kind 原有语义不受影响', () => {
  assert.equal(displayState({ state: 'waiting_reply', wait_kind: 'question' }), 'waiting_answer')
  assert.equal(displayState({ state: 'waiting_reply', done_at: RETIRED, last_active_at: BEFORE_5M }), 'done')
  assert.equal(isSessionEnded({ state: 'waiting_reply', done_at: RETIRED, last_active_at: BEFORE_5M }), true)
})
