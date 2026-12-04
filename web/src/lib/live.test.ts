import { test, mock } from 'node:test'
import assert from 'node:assert/strict'
import { LiveLink, LiveRefused, type LiveConfig, type PollStep, type SourceLike } from './live.ts'

class FakeSource implements SourceLike {
  readyState = 0
  onerror: ((ev: unknown) => void) | null = null
  closed = false
  fns = new Map<string, ((ev: MessageEvent<string>) => void)[]>()
  url: string
  constructor(url: string) {
    this.url = url
  }
  addEventListener(type: string, fn: (ev: MessageEvent<string>) => void) {
    this.fns.set(type, [...(this.fns.get(type) ?? []), fn])
  }
  emit(type: string, data: string) {
    this.readyState = 1
    for (const f of this.fns.get(type) ?? []) f({ data } as MessageEvent<string>)
  }
  close() {
    this.closed = true
    this.readyState = 2
  }
}

const flush = () => new Promise<void>((r) => setImmediate(r))

type Pending = { resolve: (s: PollStep) => void; reject: (e: unknown) => void; signal: AbortSignal; done: boolean }

function setup(over: Partial<LiveConfig> = {}) {
  const sources: FakeSource[] = []
  const log: string[] = []
  const polls: Pending[] = []
  let handshakes = 0
  let handshakeOk = true
  const c: LiveConfig = {
    sse: '/api/stream',
    events: ['changed', 'ping'],
    handshake: async () => {
      handshakes++
      if (!handshakeOk) throw new Error('网络不通')
      return '{"now":1}'
    },
    poll: (signal) =>
      new Promise<PollStep>((resolve, reject) => {
        const p: Pending = {
          resolve: (v) => ((p.done = true), resolve(v)),
          reject: (e) => ((p.done = true), reject(e)),
          signal,
          done: false,
        }
        polls.push(p)
        signal.addEventListener('abort', () => p.reject(new DOMException('aborted', 'AbortError')))
      }),
    onHello: (d) => log.push(`hello ${d}`),
    onEvent: (e, d) => log.push(`${e} ${d}`),
    onDown: (refused) => log.push(`down ${refused}`),
    onBuffered: () => log.push('buffered'),
    makeSource: (u) => {
      const s = new FakeSource(u)
      sources.push(s)
      return s
    },
    ...over,
  }
  const link = new LiveLink(c)
  return {
    link,
    sources,
    log,
    polls,
    handshakes: () => handshakes,
    failHandshake: () => (handshakeOk = false),
    active: () => polls.filter((p) => !p.done),
  }
}

test('LiveLink：3 秒内收到 hello 就一直用 SSE（R-556）', async () => {
  mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  try {
    const t = setup()
    t.link.start()
    mock.timers.tick(1000)
    t.sources[0].emit('hello', '{"now":5}')
    t.sources[0].emit('changed', '"sessions"')
    mock.timers.tick(10_000)
    await flush()
    assert.equal(t.link.mode, 'sse')
    assert.equal(t.handshakes(), 0)
    assert.equal(t.sources.length, 1)
    assert.equal(t.sources[0].closed, false)
    assert.deepEqual(t.log, ['hello {"now":5}', 'changed "sessions"'])
    t.link.stop()
  } finally {
    mock.timers.reset()
  }
})

test('LiveLink：3 秒没收到 hello 改用长轮询，消息交给同一个处理函数', async () => {
  mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  try {
    const t = setup()
    t.link.start()
    mock.timers.tick(2999)
    await flush()
    assert.equal(t.handshakes(), 0, '不到 3 秒不切')
    mock.timers.tick(1)
    await flush()
    assert.equal(t.sources[0].closed, true, '关掉没有 hello 的事件流')
    assert.equal(t.link.mode, 'poll')
    assert.deepEqual(t.log, ['buffered', 'hello {"now":1}'])
    assert.equal(t.active().length, 1)
    t.active()[0].resolve({ events: [{ event: 'changed', data: '"requirements"' }, { event: 'ping', data: '{"now":2}' }] })
    await flush()
    assert.deepEqual(t.log.slice(2), ['changed "requirements"', 'ping {"now":2}'])
    assert.equal(t.active().length, 1, '处理完立刻发下一次')
    assert.equal(t.polls.length, 2)
    // 之后的 SSE 事件不再理会，也不再新开事件流
    t.sources[0].emit('changed', '"x"')
    assert.equal(t.sources.length, 1)
    t.link.stop()
    assert.equal(t.active().length, 0, '停止时中止在途的长轮询')
  } finally {
    mock.timers.reset()
  }
})

test('LiveLink：没有 hello 但长轮询也不通时留在 SSE 重连，不标为被缓冲', async () => {
  mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  try {
    const t = setup()
    t.failHandshake()
    t.link.start()
    mock.timers.tick(3000)
    await flush()
    assert.equal(t.link.mode, 'sse')
    assert.deepEqual(t.log, ['down false'])
    mock.timers.tick(3000)
    assert.equal(t.sources.length, 2, '3 秒后重新连事件流')
    t.sources[1].emit('hello', '{"now":3}')
    mock.timers.tick(5000)
    await flush()
    assert.equal(t.link.mode, 'sse')
    assert.equal(t.handshakes(), 1)
    t.link.stop()
  } finally {
    mock.timers.reset()
  }
})

test('LiveLink：长轮询时重连（切后台回来）只留一条轮询；出错后 3 秒重新握手', async () => {
  mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  try {
    const t = setup()
    t.link.start()
    mock.timers.tick(3000)
    await flush()
    assert.equal(t.active().length, 1)
    t.link.reconnect()
    t.link.reconnect()
    await flush()
    assert.equal(t.active().length, 1, '旧的轮询被中止，只剩一条')
    assert.equal(t.handshakes(), 3)
    assert.equal(t.sources.length, 1, '改用长轮询后重连不再试 SSE')
    // 服务端拒绝：通知上层，3 秒后重新握手
    t.active()[0].reject(new LiveRefused('401'))
    await flush()
    assert.equal(t.log.at(-1), 'down true')
    assert.equal(t.active().length, 0)
    mock.timers.tick(3000)
    await flush()
    assert.equal(t.handshakes(), 4)
    assert.equal(t.active().length, 1)
    t.link.stop()
  } finally {
    mock.timers.reset()
  }
})

test('LiveLink：处理函数里停掉连接（访客链接失效）后不再轮询；delay 推迟下一次', async () => {
  mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  try {
    const t = setup()
    t.link.start()
    mock.timers.tick(3000)
    await flush()
    t.active()[0].resolve({ events: [{ event: 'changed', data: '' }], delay: 2000 })
    await flush()
    assert.equal(t.active().length, 0, '等 2 秒再发下一次')
    mock.timers.tick(2000)
    await flush()
    assert.equal(t.active().length, 1)
    const t2 = setup({ onEvent: (e) => e === 'gone' && t2.link.stop() })
    t2.link.start()
    mock.timers.tick(3000)
    await flush()
    t2.active()[0].resolve({ events: [{ event: 'gone', data: '' }] })
    await flush()
    assert.equal(t2.polls.length, 1)
    t.link.stop()
  } finally {
    mock.timers.reset()
  }
})
