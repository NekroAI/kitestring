import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import vm from 'node:vm'

const here = dirname(fileURLToPath(import.meta.url))

type MockNotification = {
  title: string
  body: string
  tag: string
  data: Record<string, unknown>
  closed: boolean
  close: () => void
}

function loadSW() {
  const listeners = new Map<string, ((ev: any) => void)[]>()
  const shown: MockNotification[] = []
  let showCount = 0

  const selfObj: any = {
    location: { href: 'https://ks.example.test/sw.js', origin: 'https://ks.example.test' },
    skipWaiting: () => {},
    clients: {
      claim: async () => {},
      matchAll: async () => [],
      openWindow: async () => {},
    },
    registration: {
      showNotification: async (title: string, opts: any = {}) => {
        showCount++
        const tag = opts.tag || ''
        if (tag) {
          for (const item of shown) {
            if (!item.closed && item.tag === tag) item.closed = true
          }
        }
        const n: MockNotification = {
          title,
          body: opts.body || '',
          tag,
          data: opts.data || {},
          closed: false,
          close() {
            this.closed = true
          },
        }
        shown.push(n)
      },
      getNotifications: async (filter?: { tag?: string }) =>
        shown.filter((n) => !n.closed && (!filter?.tag || n.tag === filter.tag)),
    },
    addEventListener(type: string, fn: (ev: any) => void) {
      const list = listeners.get(type) ?? []
      list.push(fn)
      listeners.set(type, list)
    },
  }

  const swCode = readFileSync(resolve(here, '../../public/sw.js'), 'utf8')
  vm.runInNewContext(swCode, {
    self: selfObj,
    URL,
    Promise,
    Set,
    Array,
    Number,
    Date,
    Math,
    AbortController,
    setTimeout,
    clearTimeout,
    Response,
    fetch: async () => new Response(),
    caches: { keys: async () => [], delete: async () => true, open: async () => ({}) },
  })

  async function dispatch(type: string, eventInit: Record<string, unknown>) {
    const waits: Promise<unknown>[] = []
    const ev = {
      ...eventInit,
      waitUntil(p: Promise<unknown>) {
        waits.push(Promise.resolve(p))
      },
    }
    for (const fn of listeners.get(type) ?? []) fn(ev)
    await Promise.all(waits)
  }

  const activeTags = () => shown.filter((n) => !n.closed).map((n) => n.tag)

  return {
    dispatchPush: (payload: Record<string, unknown>) =>
      dispatch('push', {
        data: {
          json: () => payload,
          text: () => JSON.stringify(payload),
        },
      }),
    dispatchMessage: (data: Record<string, unknown>) => dispatch('message', { data }),
    activeTags,
    getShowCount: () => showCount,
  }
}

test('sw.js：按条目独立展示通知，收到静默 dismiss 推送只关已处理项、不弹新通知', async () => {
  const sw = loadSW()

  await sw.dispatchPush({ title: '新决策 D-1', body: '方案 A？', tag: 'D-1', url: '/?d=D-1' })
  await sw.dispatchPush({ title: '新决策 D-2', body: '方案 B？', tag: 'D-2', url: '/?d=D-2' })
  await sw.dispatchPush({ title: '待验收 R-647', body: '推送清理', tag: 'R-647', url: '/requirements?r=R-647' })

  assert.deepEqual(sw.activeTags(), ['D-1', 'D-2', 'R-647'])
  assert.equal(sw.getShowCount(), 3)

  await sw.dispatchPush({ type: 'dismiss', tags: ['D-1'] })
  assert.deepEqual(sw.activeTags(), ['D-2', 'R-647'])
  assert.equal(sw.getShowCount(), 3)
})

test('sw.js：新可见推送携带 dismiss 列表时显示新通知并顺手清掉已处理旧通知（iOS D-11664）', async () => {
  const sw = loadSW()

  await sw.dispatchPush({ title: '新决策 D-1', body: '已处理', tag: 'D-1', url: '/?d=D-1' })
  await sw.dispatchPush({ title: '新决策 D-2', body: '未处理', tag: 'D-2', url: '/?d=D-2' })
  await sw.dispatchPush({ title: '待验收 R-10', body: '已处理', tag: 'R-10', url: '/requirements?r=R-10' })

  await sw.dispatchPush({
    title: '新决策 D-3',
    body: '新问题',
    tag: 'D-3',
    url: '/?d=D-3',
    dismiss: ['D-1', 'R-10', 'D-3'],
  })

  assert.deepEqual(sw.activeTags(), ['D-2', 'D-3'])
  assert.equal(sw.getShowCount(), 4)
})

test('sw.js：本机 dismiss 与打开纸鸢 sync-active 只清已处理受管通知，保留未处理项与测试/离开/讨论通知', async () => {
  const sw = loadSW()

  await sw.dispatchPush({ title: '新决策 D-1', body: '1', tag: 'D-1', url: '/' })
  await sw.dispatchPush({ title: '新决策 D-2', body: '2', tag: 'D-2', url: '/' })
  await sw.dispatchPush({ title: '待验收 R-5', body: '3', tag: 'R-5', url: '/' })
  await sw.dispatchPush({ title: '阶段验收 P-2', body: '4', tag: 'P-2:S1', url: '/' })
  await sw.dispatchPush({ title: '系统受阻', body: '5', tag: 'alert:a1', url: '/' })
  await sw.dispatchPush({ title: '等待授权', body: '6', tag: 'session:claude:s1:waiting_approval', url: '/' })
  await sw.dispatchPush({ title: '测试推送', body: '7', tag: 'test', url: '/settings?tab=notify' })
  await sw.dispatchPush({ title: '离开小结', body: '8', tag: 'away_settled', url: '/' })
  await sw.dispatchPush({ title: '讨论 @ 你', body: '9', tag: 'discuss:C-1', url: '/' })

  await sw.dispatchMessage({ type: 'dismiss', tags: ['R-5'] })
  assert.ok(!sw.activeTags().includes('R-5'))
  assert.ok(sw.activeTags().includes('D-1'))
  assert.ok(sw.activeTags().includes('D-2'))

  await sw.dispatchMessage({ type: 'sync-active', active: ['D-2'] })
  assert.deepEqual(sw.activeTags(), ['D-2', 'test', 'away_settled', 'discuss:C-1'])
})

test('sw.js：严格缓存隔离，绝不拦截 /api/* 与 /s/*，断网导航回退公开离线页', async () => {
  const listeners = new Map<string, ((ev: any) => void)[]>()
  const cacheStore = new Map<string, Response>()
  cacheStore.set('/offline.html', new Response('<h1>离线回退</h1>', { status: 200, headers: { 'Content-Type': 'text/html' } }))
  const cacheObj = {
    add: async (u: string) => {
      cacheStore.set(u, new Response('<h1>离线回退</h1>', { status: 200 }))
    },
    match: async (k: string) => cacheStore.get(k),
    put: async (k: string, r: Response) => {
      cacheStore.set(k, r)
    },
    keys: async () => [...cacheStore.keys()],
    delete: async (k: string) => cacheStore.delete(k),
  }
  const selfObj: any = {
    location: { href: 'https://ks.example.test/sw.js', origin: 'https://ks.example.test' },
    skipWaiting: () => {},
    clients: { claim: async () => {}, matchAll: async () => [], openWindow: async () => {} },
    registration: { showNotification: async () => {}, getNotifications: async () => [] },
    addEventListener(type: string, fn: (ev: any) => void) {
      listeners.set(type, [...(listeners.get(type) ?? []), fn])
    },
  }
  const swCode = readFileSync(resolve(here, '../../public/sw.js'), 'utf8')
  vm.runInNewContext(swCode, {
    self: selfObj,
    URL,
    Promise,
    Set,
    Array,
    Number,
    Date,
    Math,
    AbortController,
    setTimeout,
    clearTimeout,
    Response,
    fetch: async () => {
      throw new Error('offline')
    },
    caches: { keys: async () => [], delete: async () => true, open: async () => cacheObj },
  })

  const runFetch = (url: string, mode = 'cors') => {
    let responded: Promise<Response> | null = null
    const ev = {
      request: { url, method: 'GET', mode, headers: new Headers() },
      respondWith(p: Promise<Response>) {
        responded = Promise.resolve(p)
      },
    }
    for (const fn of listeners.get('fetch') ?? []) fn(ev)
    return responded
  }

  // /api/* 与 /s/* 绝不拦截也不进缓存
  assert.equal(runFetch('https://ks.example.test/api/requirements'), null)
  assert.equal(runFetch('https://ks.example.test/api/stream'), null)
  assert.equal(runFetch('https://ks.example.test/s/guest-token/d', 'navigate'), null)

  // 所有者页导航在断网时返回公开离线回退页
  const offResp = await runFetch('https://ks.example.test/all/requirements', 'navigate')
  assert.ok(offResp)
  const text = await offResp!.text()
  assert.ok(text.includes('离线回退'))
})

test('sw.js：notificationclick 避开 /s/ 访客窗口，优先通知所有者窗口走 SPA 跳转并校验同源', async () => {
  const listeners = new Map<string, ((ev: any) => void)[]>()
  const events: string[] = []
  let openUrl = ''
  const guestWin = {
    url: 'https://ks.example.test/s/abc/d',
    focus: async () => {
      events.push('focus:guest')
    },
    postMessage: () => {
      events.push('post:guest')
    },
    navigate: async () => {
      events.push('nav:guest')
    },
  }
  const ownerWin = {
    url: 'https://ks.example.test/all/',
    focus: async () => {
      events.push('focus:owner')
    },
    postMessage: (msg: any) => {
      events.push(`post:owner:${msg.url}`)
      // 模拟在线 SPA 回发确认
      for (const fn of listeners.get('message') ?? []) fn({ data: { type: 'ks-navigate-ack', id: msg.id } })
    },
    navigate: async (u: string) => {
      events.push(`nav:owner:${u}`)
    },
  }
  const selfObj: any = {
    location: { href: 'https://ks.example.test/sw.js', origin: 'https://ks.example.test' },
    skipWaiting: () => {},
    clients: {
      claim: async () => {},
      matchAll: async () => [guestWin, ownerWin],
      openWindow: async (u: string) => {
        openUrl = u
      },
    },
    registration: { showNotification: async () => {}, getNotifications: async () => [] },
    addEventListener(type: string, fn: (ev: any) => void) {
      listeners.set(type, [...(listeners.get(type) ?? []), fn])
    },
  }
  const swCode = readFileSync(resolve(here, '../../public/sw.js'), 'utf8')
  vm.runInNewContext(swCode, {
    self: selfObj,
    URL,
    Promise,
    Set,
    Array,
    Number,
    Date,
    Math,
    AbortController,
    setTimeout,
    clearTimeout,
    Response,
    fetch: async () => new Response(),
    caches: { keys: async () => [], delete: async () => true, open: async () => ({}) },
  })

  const click = async (url: string) => {
    const waits: Promise<unknown>[] = []
    const ev = {
      notification: { data: { url }, close: () => {} },
      waitUntil: (p: Promise<unknown>) => waits.push(Promise.resolve(p)),
    }
    for (const fn of listeners.get('notificationclick') ?? []) fn(ev)
    await Promise.all(waits)
  }

  await click('/all/requirements?r=R-42')
  assert.deepEqual(events, ['focus:owner', 'post:owner:/all/requirements?r=R-42'])
  assert.equal(openUrl, '')

  // 跨域地址被拒绝，回落到根路径
  events.length = 0
  await click('https://evil.example.com/steal')
  assert.deepEqual(events, ['focus:owner', 'post:owner:/'])
})
