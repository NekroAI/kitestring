// 实时连接（R-556）：先用 SSE；连上后 3 秒内没收到 hello（反向代理把事件流整段缓冲了，一个字节都到不了），
// 就改用长轮询：单次最长 POLL_WAIT 秒，有变化立即返回，收到的消息交给与 SSE 相同的处理函数。
// 改用长轮询后本页一直用它，不反复回头试 SSE；页面重新加载时再试一次。
// 同一时刻只有一条连接：重连、切后台回来、改用长轮询都先作废旧的（gen 递增、中止在途请求）。

export type LiveEvent = { event: string; data: string }

// PollStep：一次长轮询的结果。delay 是发下一次前要等的毫秒数（访客页按 2 秒合并变化）。
export type PollStep = { events: LiveEvent[]; delay?: number }

// LiveRefused：服务端拒绝（登录失效、链接失效），与 SSE 被关闭同义。
export class LiveRefused extends Error {}

export interface SourceLike {
  readyState: number
  onerror: ((ev: unknown) => void) | null
  addEventListener(type: string, fn: (ev: MessageEvent<string>) => void): void
  close(): void
}

export interface LiveConfig {
  sse: string
  // SSE 里要转给 onEvent 的事件名（hello 另走 onHello）
  events: string[]
  // 长轮询握手：成功时返回与 SSE hello 相同格式的 data（带 now）
  handshake: (signal: AbortSignal) => Promise<string>
  poll: (signal: AbortSignal) => Promise<PollStep>
  onHello: (data: string) => void
  onEvent: (event: string, data: string) => void
  // 连接出错；refused 为 true 表示服务端拒绝（要重新确认登录 / 链接状态）
  onDown: (refused: boolean) => void
  // 改用了长轮询
  onBuffered?: () => void
  helloTimeout?: number
  retryDelay?: number
  pollTimeout?: number
  makeSource?: (url: string) => SourceLike
}

export const HELLO_TIMEOUT = 3_000
export const RETRY_MS = 3_000
// 长轮询单次等待（秒）：与 SSE 20 秒一次的心跳量级相当，也在实测不受反代影响的 50 秒以内
export const POLL_WAIT = 25
// 单次长轮询超过这么久没回来就中止重来（网络静默断开时）
export const POLL_TIMEOUT = (POLL_WAIT + 15) * 1000

const OPEN = 1
const CLOSED = 2

export class LiveLink {
  mode: 'sse' | 'poll' = 'sse'
  // 最近一次收到服务端消息的时间（毫秒）
  lastSeen = Date.now()
  private es: SourceLike | null = null
  private helloTimer: ReturnType<typeof setTimeout> | undefined
  private retryTimer: ReturnType<typeof setTimeout> | undefined
  private ctrl: AbortController | null = null
  private gen = 0
  private stopped = false
  private c: LiveConfig

  constructor(c: LiveConfig) {
    this.c = c
  }

  start() {
    this.connect()
  }

  // SSE 是否开着（长轮询时看最近是否收到过响应）
  get open() {
    if (this.mode === 'poll') return Date.now() - this.lastSeen < (this.c.pollTimeout ?? POLL_TIMEOUT)
    return this.es?.readyState === OPEN
  }

  // reconnect：作废当前连接立刻重连（长轮询时重新握手）
  reconnect() {
    if (this.stopped) return
    this.teardown()
    this.connect()
  }

  stop() {
    this.stopped = true
    this.teardown()
  }

  private teardown() {
    this.gen++
    this.es?.close()
    this.es = null
    if (this.helloTimer !== undefined) clearTimeout(this.helloTimer)
    if (this.retryTimer !== undefined) clearTimeout(this.retryTimer)
    this.helloTimer = this.retryTimer = undefined
    this.ctrl?.abort()
    this.ctrl = null
  }

  private live(gen: number) {
    return !this.stopped && gen === this.gen
  }

  private seen() {
    this.lastSeen = Date.now()
  }

  private retry() {
    this.retryTimer = setTimeout(() => {
      this.retryTimer = undefined
      this.connect()
    }, this.c.retryDelay ?? RETRY_MS)
  }

  private connect() {
    if (this.stopped) return
    if (this.mode === 'poll') {
      void this.runPoll(++this.gen)
      return
    }
    const c = this.c
    const es = (c.makeSource ?? ((u: string) => new EventSource(u) as unknown as SourceLike))(c.sse)
    this.es = es
    this.seen()
    es.addEventListener('hello', (ev) => {
      if (this.es !== es) return
      if (this.helloTimer !== undefined) clearTimeout(this.helloTimer)
      this.helloTimer = undefined
      this.seen()
      c.onHello(ev.data)
    })
    for (const name of c.events) {
      es.addEventListener(name, (ev) => {
        if (this.es !== es) return
        this.seen()
        c.onEvent(name, ev.data)
      })
    }
    es.onerror = () => {
      if (this.es !== es) return
      if (es.readyState === CLOSED) {
        // 服务端拒绝时浏览器不会自动重连：通知上层确认状态，过一会儿手动重连
        this.es = null
        if (this.helloTimer !== undefined) clearTimeout(this.helloTimer)
        this.helloTimer = undefined
        c.onDown(true)
        this.retry()
      } else {
        c.onDown(false)
      }
    }
    this.helloTimer = setTimeout(() => {
      this.helloTimer = undefined
      if (this.es !== es) return
      // 连上 3 秒还没有 hello：试长轮询，通了就改用它
      es.close()
      this.es = null
      void this.runPoll(++this.gen)
    }, c.helloTimeout ?? HELLO_TIMEOUT)
  }

  private async timed<T>(fn: (s: AbortSignal) => Promise<T>): Promise<T> {
    const ctrl = new AbortController()
    this.ctrl = ctrl
    const t = setTimeout(() => ctrl.abort(), this.c.pollTimeout ?? POLL_TIMEOUT)
    try {
      return await fn(ctrl.signal)
    } finally {
      clearTimeout(t)
    }
  }

  // runPoll：握手后循环长轮询。从 SSE 切过来时握手通了才算改用长轮询，不通就留在 SSE 重试。
  private async runPoll(gen: number) {
    const c = this.c
    try {
      const hello = await this.timed(c.handshake)
      if (!this.live(gen)) return
      if (this.mode !== 'poll') {
        this.mode = 'poll'
        c.onBuffered?.()
      }
      this.seen()
      c.onHello(hello)
    } catch (e) {
      if (!this.live(gen)) return
      c.onDown(e instanceof LiveRefused)
      this.retry() // 从 SSE 切过来的试探没通时仍是 SSE 模式，按 SSE 重连
      return
    }
    while (this.live(gen)) {
      let step: PollStep
      try {
        step = await this.timed(c.poll)
      } catch (e) {
        if (!this.live(gen)) return
        c.onDown(e instanceof LiveRefused)
        this.retry() // 重新握手，上层按重连补拉
        return
      }
      if (!this.live(gen)) return
      this.seen()
      for (const ev of step.events) {
        c.onEvent(ev.event, ev.data)
        if (!this.live(gen)) return // 处理函数里可能停掉了连接（访客链接失效）
      }
      if (step.delay) {
        await new Promise<void>((r) => {
          this.retryTimer = setTimeout(() => {
            this.retryTimer = undefined
            r()
          }, step.delay)
        })
      }
    }
  }
}
