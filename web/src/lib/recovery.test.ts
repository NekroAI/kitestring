import assert from 'node:assert/strict'
import test from 'node:test'
import { classifyQueryWave, createWakeCoalescer, sanitizeNotificationTarget } from './recovery.ts'

test('createWakeCoalescer：短时间内连续到达的 online + pageshow + visibilitychange 只触发一次重连', () => {
  const wake = createWakeCoalescer({ minGapMs: 1500, silentMs: 20_000 })
  assert.equal(wake.shouldReconnect({ now: 10_000, silentForMs: 25_000, connected: true, visible: true }), true)
  // 200ms 后连续触发 online / pageshow：去重跳过
  assert.equal(wake.shouldReconnect({ now: 10_200, silentForMs: 25_200, connected: false, force: true, visible: true }), false)
  assert.equal(wake.shouldReconnect({ now: 11_000, silentForMs: 26_000, connected: false, force: true, visible: true }), false)
  // 超过去重窗口后再次断线恢复：允许重连
  assert.equal(wake.shouldReconnect({ now: 12_000, silentForMs: 500, connected: false, force: true, visible: true }), true)
})

test('createWakeCoalescer：页面在后台或刚收到心跳且在线时不误触发重连', () => {
  const wake = createWakeCoalescer({ minGapMs: 1500, silentMs: 20_000 })
  assert.equal(wake.shouldReconnect({ now: 5_000, silentForMs: 60_000, connected: false, force: true, visible: false }), false)
  assert.equal(wake.shouldReconnect({ now: 5_000, silentForMs: 3_000, connected: true, visible: true }), false)
})

test('classifyQueryWave：核心详情与会话进第 1 波，次级列表进第 2 波', () => {
  assert.equal(classifyQueryWave(['auth']), 1)
  assert.equal(classifyQueryWave(['sessions']), 1)
  assert.equal(classifyQueryWave(['requirements', 'detail', 'R-1']), 1)
  assert.equal(classifyQueryWave(['decisions', 'detail', 'D-1']), 1)
  assert.equal(classifyQueryWave(['discussions', 'detail', 'disc-1']), 1)
  assert.equal(classifyQueryWave(['usage', '7d']), 2)
  assert.equal(classifyQueryWave(['activity']), 2)
  assert.equal(classifyQueryWave(['assets']), 2)
  assert.equal(classifyQueryWave(['shares']), 2)
})

test('sanitizeNotificationTarget：只允许同源所有者站内路径，拒绝跨域与 /s/ 访客路径', () => {
  const origin = 'https://ks.example.test'
  assert.equal(sanitizeNotificationTarget('/all/requirements?r=R-12', origin), '/all/requirements?r=R-12')
  assert.equal(sanitizeNotificationTarget('https://ks.example.test/all/?a=r:R-12#top', origin), '/all/?a=r:R-12#top')
  assert.equal(sanitizeNotificationTarget('https://evil.example.com/all/', origin), null)
  assert.equal(sanitizeNotificationTarget('/s/guest-token/d', origin), null)
  assert.equal(sanitizeNotificationTarget('/api/auth/status', origin), null)
  assert.equal(sanitizeNotificationTarget('', origin), null)
})
