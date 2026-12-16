// 纸鸢移动端第二阶段（Mobile V2 Polish）可信端到端验收、手势位移与实时压测脚本。
// 覆盖任务书第七节全部 11 项可信度修正 + V01～V16 + P01～P06 专项回归 + 动态录屏/逐帧证据。
//
// 用法（从仓库根目录或 web/）：
//   HUB=http://127.0.0.1:17430 PASSWORD=test-pass-123 SEED=/tmp/ks-v2-polish/seed.json \
//   OUT_DIR=notes/private/evidence/polish-v2 BROWSER=both MODE=v2 \
//   node web/e2e/mobile-v2.mjs
//
// 环境变量：
//   HUB            隔离测试 Hub 地址（默认 http://127.0.0.1:17430）
//   PASSWORD       测试账号密码（默认 test-pass-123）
//   SEED           mobile-v2-seed.mjs 输出的 manifest JSON 路径
//   OUT_DIR        证据、逐帧截图与录屏输出目录（默认 /tmp/ks-mobile-v2-evidence）
//   BROWSER        webkit | chromium | both（默认 webkit）
//   MODE           v2 | baseline（默认 v2）
//   RECORD_VIDEO   1 | 0（默认 1，在 Chromium 下生成 deviceScaleFactor=1 的演示录屏）
//   CHROME_CHANNEL 可选，指定本机 Chrome channel（如 chrome）

import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { createRequire } from 'node:module'

const HUB = (process.env.HUB || 'http://127.0.0.1:17430').replace(/\/$/, '')
const PASSWORD = process.env.PASSWORD || 'test-pass-123'
const SEED_PATH = process.env.SEED || ''
const OUT_DIR = resolve(process.env.OUT_DIR || '/tmp/ks-mobile-v2-evidence')
const BROWSER_ARG = (process.env.BROWSER || 'webkit').toLowerCase()
const MODE = process.env.MODE === 'baseline' ? 'baseline' : 'v2'
const RECORD_VIDEO = process.env.RECORD_VIDEO !== '0'

mkdirSync(OUT_DIR, { recursive: true })

async function loadPlaywright() {
  if (process.env.PW) return import(process.env.PW)
  try {
    return await import('playwright-core')
  } catch {
    const req = createRequire(resolve('web/package.json'))
    return req('playwright-core')
  }
}

const pw = await loadPlaywright()
const seed = SEED_PATH && existsSync(SEED_PATH) ? JSON.parse(readFileSync(SEED_PATH, 'utf8')) : null

// 最小 1x1 有效 PNG（供 P03 多附件上传实测）
const TINY_PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+X2dIAAAAASUVORK5CYII=',
  'base64',
)

async function launchBrowser(kind) {
  if (kind === 'webkit') return pw.webkit.launch()
  try {
    return await pw.chromium.launch()
  } catch (e) {
    const ch = process.env.CHROME_CHANNEL || 'chrome'
    try {
      return await pw.chromium.launch({ channel: ch })
    } catch {
      throw e
    }
  }
}

// 注入测试探针（仅在自动化上下文启用，绝不污染生产代码）
const INIT_SCRIPT = () => {
  const activeListeners = []
  const origAdd = EventTarget.prototype.addEventListener
  const origRemove = EventTarget.prototype.removeEventListener
  EventTarget.prototype.addEventListener = function (type, fn, opts) {
    const passive = typeof opts === 'boolean' ? false : opts?.passive
    const capture = typeof opts === 'boolean' ? opts : !!opts?.capture
    if ((this === document || this === window) && /^(touch|gesture)/.test(type)) {
      activeListeners.push({ target: this === document ? 'document' : 'window', type, fn, capture, passive: passive ?? false })
    }
    return origAdd.call(this, type, fn, opts)
  }
  EventTarget.prototype.removeEventListener = function (type, fn, opts) {
    const capture = typeof opts === 'boolean' ? opts : !!opts?.capture
    const idx = activeListeners.findIndex(
      (x) => x.target === (this === document ? 'document' : 'window') && x.type === type && x.fn === fn && x.capture === capture,
    )
    if (idx >= 0) activeListeners.splice(idx, 1)
    return origRemove.call(this, type, fn, opts)
  }

  const windowScrollCalls = []
  const origScrollTo = window.scrollTo.bind(window)
  const origScrollBy = window.scrollBy.bind(window)
  window.scrollTo = function (...args) {
    windowScrollCalls.push({ kind: 'scrollTo', args, t: Math.round(performance.now()) })
    return origScrollTo(...args)
  }
  window.scrollBy = function (...args) {
    windowScrollCalls.push({ kind: 'scrollBy', args, t: Math.round(performance.now()) })
    return origScrollBy(...args)
  }

  const nativeVV = window.visualViewport
  const getLayoutW = () => document.documentElement?.clientWidth || window.innerWidth
  const getLayoutH = () => document.documentElement?.clientHeight || window.innerHeight
  const vvState = {
    override: false,
    width: null,
    height: null,
    offsetTop: 0,
    offsetLeft: 0,
    pageTop: 0,
    pageLeft: 0,
    scale: 1,
  }
  const vvListeners = { resize: new Set(), scroll: new Set() }
  const vvProxy = {
    get width() {
      return vvState.override ? (vvState.width ?? getLayoutW()) : (nativeVV?.width ?? getLayoutW())
    },
    get height() {
      return vvState.override ? (vvState.height ?? getLayoutH()) : (nativeVV?.height ?? getLayoutH())
    },
    get offsetTop() {
      return vvState.override ? vvState.offsetTop : (nativeVV?.offsetTop ?? 0)
    },
    get offsetLeft() {
      return vvState.override ? vvState.offsetLeft : (nativeVV?.offsetLeft ?? 0)
    },
    get pageTop() {
      return vvState.override ? vvState.pageTop : (nativeVV?.pageTop ?? 0)
    },
    get pageLeft() {
      return vvState.override ? vvState.pageLeft : (nativeVV?.pageLeft ?? 0)
    },
    get scale() {
      return vvState.override ? vvState.scale : (nativeVV?.scale ?? 1)
    },
    addEventListener(type, fn, opts) {
      if (vvListeners[type]) vvListeners[type].add(fn)
      nativeVV?.addEventListener(type, fn, opts)
    },
    removeEventListener(type, fn, opts) {
      if (vvListeners[type]) vvListeners[type].delete(fn)
      nativeVV?.removeEventListener(type, fn, opts)
    },
    dispatchEvent(ev) {
      const set = vvListeners[ev.type]
      if (set) {
        for (const fn of [...set]) {
          if (typeof fn === 'function') fn.call(vvProxy, ev)
          else fn?.handleEvent?.(ev)
        }
      }
      return true
    },
  }
  try {
    Object.defineProperty(window, 'visualViewport', { configurable: true, get: () => vvProxy })
  } catch {
    // 忽略不可重定义
  }

  const pageErrors = []
  window.addEventListener('error', (e) => pageErrors.push(String(e.message || e.error || e)))
  window.addEventListener('unhandledrejection', (e) => pageErrors.push(String(e.reason || e)))

  const longTasks = []
  try {
    const po = new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) longTasks.push({ dur: Math.round(entry.duration), t: Math.round(entry.startTime) })
    })
    po.observe({ type: 'longtask', buffered: true })
  } catch {
    // WebKit 可能不支持 PerformanceObserver longtask
  }

  // 按需统计热路径 getBoundingClientRect 调用次数（测完立刻恢复原方法）
  const origRect = Element.prototype.getBoundingClientRect
  let rectCounting = false
  let rectCalls = 0
  Element.prototype.getBoundingClientRect = function (...args) {
    if (rectCounting) rectCalls++
    return origRect.apply(this, args)
  }

  window.__ksProbe = {
    getNonPassiveDocTouch: () =>
      activeListeners
        .filter((x) => !x.passive && (x.type === 'touchmove' || x.type === 'gesturestart' || (x.target === 'document' && x.type === 'touchend')))
        .map((x) => `${x.target}:${x.type}`),
    getAllDocTouch: () => activeListeners.map((x) => `${x.target}:${x.type}:passive=${x.passive}`),
    getWindowScrollCalls: () => [...windowScrollCalls],
    clearWindowScrollCalls: () => {
      windowScrollCalls.length = 0
    },
    getErrors: () => [...pageErrors],
    clearErrors: () => {
      pageErrors.length = 0
    },
    getLongTasks: () => [...longTasks],
    clearLongTasks: () => {
      longTasks.length = 0
    },
    startRectCounter: () => {
      rectCalls = 0
      rectCounting = true
    },
    readRectCounter: () => rectCalls,
    stopRectCounter: () => {
      rectCounting = false
      return rectCalls
    },
    setVV: (patch, events = ['resize']) => {
      vvState.override = true
      if (patch.width === undefined && vvState.width === null) vvState.width = getLayoutW()
      if (patch.height === undefined && vvState.height === null) vvState.height = getLayoutH()
      Object.assign(vvState, patch)
      if (patch.offsetTop !== undefined && patch.pageTop === undefined) vvState.pageTop = patch.offsetTop
      for (const ev of events) vvProxy.dispatchEvent(new Event(ev))
    },
    resetVV: () => {
      vvState.override = false
      vvState.width = null
      vvState.height = null
      vvState.offsetTop = 0
      vvState.offsetLeft = 0
      vvState.pageTop = 0
      vvState.pageLeft = 0
      vvState.scale = 1
      vvProxy.dispatchEvent(new Event('resize'))
      vvProxy.dispatchEvent(new Event('scroll'))
    },
  }
}

// 模拟独立主屏 PWA（仅在边缘返回专项测试启用）
const STANDALONE_INIT = () => {
  const origMatch = window.matchMedia.bind(window)
  window.matchMedia = (q) => {
    if (String(q).includes('display-mode: standalone')) {
      return {
        matches: true,
        media: q,
        onchange: null,
        addListener() {},
        removeListener() {},
        addEventListener() {},
        removeEventListener() {},
        dispatchEvent() {
          return false
        },
      }
    }
    return origMatch(q)
  }
}

async function loginContext(browser, opts = {}, extraInit = null) {
  const ctx = await browser.newContext({
    deviceScaleFactor: 1,
    ...opts,
  })
  await ctx.addInitScript(INIT_SCRIPT)
  if (extraInit) await ctx.addInitScript(extraInit)
  const page = await ctx.newPage()
  const resp = await page.request.post(HUB + '/api/auth/login', { data: { password: PASSWORD } })
  if (!resp.ok()) throw new Error(`Login failed: ${resp.status()}`)
  return { ctx, page }
}

async function setTextareaValue(page, selector, val) {
  return page.evaluate(
    ({ sel, v }) => {
      const ta = [...document.querySelectorAll(sel)].find((el) => !el.closest('[inert]'))
      if (!(ta instanceof HTMLTextAreaElement || ta instanceof HTMLInputElement)) return false
      ta.focus()
      const proto = ta instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
      const set = Object.getOwnPropertyDescriptor(proto, 'value')?.set
      set?.call(ta, v)
      ta.dispatchEvent(new Event('input', { bubbles: true }))
      return true
    },
    { sel: selector, v: val },
  )
}

async function waitUntil(page, fn, arg = undefined, timeoutMs = 1200, intervalMs = 30) {
  const deadline = Date.now() + timeoutMs
  let last = null
  while (Date.now() < deadline) {
    last = await page.evaluate(fn, arg)
    if (last?.done) return last
    await page.waitForTimeout(intervalMs)
  }
  return last
}

// 读取任意元素的真实计算 transform 位移与布局包围盒（任务书第七节 #5：绝不只看 inline style）
async function readVisualBox(page, selector) {
  return page.evaluate((sel) => {
    const el = [...document.querySelectorAll(sel)].find((n) => !n.closest('[inert]'))
    if (!el) return null
    const cs = getComputedStyle(el)
    const r = el.getBoundingClientRect()
    let tx = 0
    let ty = 0
    let scale = 1
    if (cs.transform && cs.transform !== 'none') {
      try {
        const m = new DOMMatrixReadOnly(cs.transform)
        tx = Math.round(m.m41 * 10) / 10
        ty = Math.round(m.m42 * 10) / 10
        scale = Math.round(Math.hypot(m.a, m.b) * 1000) / 1000
      } catch {
        // 忽略矩阵解析异常
      }
    }
    return {
      tx,
      ty,
      scale,
      opacity: Math.round(parseFloat(cs.opacity || '1') * 1000) / 1000,
      animationName: cs.animationName,
      computedTransform: cs.transform,
      left: Math.round(r.left * 10) / 10,
      top: Math.round(r.top * 10) / 10,
      width: Math.round(r.width * 10) / 10,
      height: Math.round(r.height * 10) / 10,
    }
  }, selector)
}

// 派发真实指针轨迹（支持分段暂停以便在 25% / 50% / 反向时采样或截图）
async function emitPointer(page, selector, type, x, y, pointerId = 1) {
  return page.evaluate(
    ({ sel, t, px, py, pid }) => {
      const el = sel ? [...document.querySelectorAll(sel)].find((n) => !n.closest('[inert]')) : document.elementFromPoint(px, py)
      if (!el) return false
      const ev = new PointerEvent(t, {
        bubbles: true,
        cancelable: true,
        composed: true,
        pointerId: pid,
        pointerType: 'touch',
        isPrimary: true,
        clientX: px,
        clientY: py,
        buttons: t === 'pointerup' || t === 'pointercancel' ? 0 : 1,
        pressure: t === 'pointerup' || t === 'pointercancel' ? 0 : 0.5,
      })
      el.dispatchEvent(ev)
      return true
    },
    { sel: selector, t: type, px: x, py: y, pid: pointerId },
  )
}

async function movePointerSteps(page, selector, fromX, fromY, toX, toY, steps = 8, stepMs = 14, pointerId = 1) {
  for (let i = 1; i <= steps; i++) {
    const f = i / steps
    const x = fromX + (toX - fromX) * f
    const y = fromY + (toY - fromY) * f
    await emitPointer(page, selector, 'pointermove', x, y, pointerId)
    if (stepMs > 0) await page.waitForTimeout(stepMs)
  }
}

async function runSuiteForBrowser(browserKind) {
  const browser = await launchBrowser(browserKind)
  const results = {
    browser: browserKind,
    version: browser.version(),
    mode: MODE,
    at: new Date().toISOString(),
    environmentNote:
      'Desktop headless browser simulation (WebKit/Chromium, deviceScaleFactor=1). Frame metrics and simulated touch gestures do NOT represent real iPhone 60Hz/120Hz hardware scrolling or Safari/Core Animation momentum.',
    checks: {},
    metrics: {},
    failures: [],
  }
  const shot = async (page, name) => {
    const file = join(OUT_DIR, `${MODE}-${browserKind}-${name}.png`)
    await page.screenshot({ path: file })
    return file
  }
  const record = (id, pass, detail) => {
    results.checks[id] = { pass, detail }
    if (!pass) results.failures.push(`${browserKind} ${id}: ${JSON.stringify(detail)}`)
    console.log(`[${browserKind}][${MODE}] ${pass ? 'PASS' : 'FAIL'} ${id} — ${typeof detail === 'string' ? detail : JSON.stringify(detail)}`)
  }

  try {
    // ========== 冷启动指标采集（工作台 390x844） ==========
    {
      const { ctx, page } = await loginContext(browser, {
        viewport: { width: 390, height: 844 },
        hasTouch: true,
      })
      const apiReqs = []
      const jsChunks = []
      page.on('request', (r) => {
        const u = new URL(r.url())
        if (u.pathname.startsWith('/api/')) apiReqs.push(u.pathname)
      })
      page.on('response', (r) => {
        const u = new URL(r.url())
        if (u.pathname.startsWith('/assets/') && u.pathname.endsWith('.js')) {
          jsChunks.push({ path: u.pathname.split('/').pop(), bytes: Number(r.headers()['content-length'] || 0) })
        }
      })
      const t0 = Date.now()
      await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
      const loadMs = Date.now() - t0
      await page.waitForTimeout(350)
      const domNodes = await page.evaluate(() => document.querySelectorAll('*').length)
      const docListeners = await page.evaluate(() => window.__ksProbe.getNonPassiveDocTouch())
      const wbShot = await shot(page, 'workbench-390x844')
      const hiddenPanes = await page.evaluate(() => document.querySelectorAll('[data-mobile-content] section.hidden, [data-mobile-content] aside.hidden').length)
      results.metrics.workbenchCold = {
        loadMs,
        apiReqCount: apiReqs.length,
        uniqueApiPaths: [...new Set(apiReqs)].length,
        domNodes,
        hiddenPanes,
        nonPassiveDocTouch: docListeners,
        jsChunksLoaded: jsChunks.length,
        jsTransferBytes: jsChunks.reduce((s, x) => s + x.bytes, 0),
        screenshot: wbShot,
      }
      await ctx.close()
    }

    // ========== V01, V02, V03a, V05, V14（真实列表滚动+性能门槛、真实点击进入详情、连续帧键盘、业务点击实效、媒体 Lightbox） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(HUB + '/all/requirements', { waitUntil: 'networkidle' })
      await page.waitForTimeout(350)

      // 切换到「进行中」（小夹具中条目最多的状态列，具备深度滚屏行程，用于 V01 触控滚屏压测）
      const inProgTab = page.locator('[role="tab"]', { hasText: '进行中' }).first()
      const inProgTabFound = (await inProgTab.count()) > 0
      if (inProgTabFound) await inProgTab.click()
      await page.waitForTimeout(320)

      // V01：模拟触控轨迹（竖滑、斜滑、反向、高速连续操作）+ 帧间隔/长任务/热路径 DOM 测量门槛
      const listListeners = await page.evaluate(() => window.__ksProbe.getNonPassiveDocTouch())
      const scrollPerf = await page.evaluate(async () => {
        const scroller = document.querySelector('[data-mobile-content]') || document.scrollingElement || document.documentElement
        window.__ksProbe.clearLongTasks()
        const deltas = []
        let last = performance.now()
        let active = true
        const loop = (now) => {
          deltas.push(now - last)
          last = now
          if (active) requestAnimationFrame(loop)
        }
        requestAnimationFrame(loop)

        const maxScroll = Math.max(0, scroller.scrollHeight - scroller.clientHeight)
        const dispatchGesture = async (x0, y0, x1, y1, scrollDelta) => {
          const steps = 8
          const target = document.elementFromPoint(x0, y0) || scroller
          target.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, pointerId: 11, pointerType: 'touch', isPrimary: true, clientX: x0, clientY: y0, buttons: 1 }))
          const startTop = scroller.scrollTop
          for (let i = 1; i <= steps; i++) {
            const f = i / steps
            const cx = x0 + (x1 - x0) * f
            const cy = y0 + (y1 - y0) * f
            target.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, cancelable: true, pointerId: 11, pointerType: 'touch', isPrimary: true, clientX: cx, clientY: cy, buttons: 1 }))
            scroller.scrollTop = Math.max(0, Math.min(maxScroll, Math.round(startTop + scrollDelta * f)))
            scroller.dispatchEvent(new Event('scroll'))
            await new Promise((r) => setTimeout(r, 14))
          }
          target.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, cancelable: true, pointerId: 11, pointerType: 'touch', isPrimary: true, clientX: x1, clientY: y1, buttons: 0 }))
        }

        window.__ksProbe.startRectCounter()
        // 1) 纵向连续下滑  2) 轻微斜滑（不应被横向误锁）  3) 反向回滑  4) 高速往复
        await dispatchGesture(195, 620, 195, 220, Math.round(maxScroll * 0.55))
        await dispatchGesture(195, 600, 235, 240, Math.round(maxScroll * 0.35))
        await dispatchGesture(195, 260, 195, 620, -Math.round(maxScroll * 0.5))
        await dispatchGesture(195, 580, 190, 200, Math.round(maxScroll * 0.6))
        await dispatchGesture(195, 240, 198, 600, -Math.round(maxScroll * 0.45))
        const rectCallsDuringScroll = window.__ksProbe.stopRectCounter()

        active = false
        deltas.sort((a, b) => a - b)
        const p50 = deltas.length ? Math.round(deltas[Math.floor(deltas.length * 0.5)] * 10) / 10 : 0
        const p95 = deltas.length ? Math.round(deltas[Math.floor(deltas.length * 0.95)] * 10) / 10 : 0
        const max = deltas.length ? Math.round(deltas[deltas.length - 1] * 10) / 10 : 0
        const overflowX = document.documentElement.scrollWidth - window.innerWidth
        const longTasks = window.__ksProbe.getLongTasks()
        return {
          scrollInputMode: 'simulated-pointer-and-incremental-scroll (not real iOS hardware momentum)',
          maxScroll,
          sampleFrames: deltas.length,
          p50FrameMs: p50,
          p95FrameMs: p95,
          maxFrameMs: max,
          overflowX,
          longTasksCount: longTasks.length,
          rectCallsDuringScroll,
          rectCallsPerEvent: Math.round((rectCallsDuringScroll / 40) * 100) / 100,
        }
      })
      await shot(page, 'reqs-list-390x844')
      // V01 通过条件显式约束帧间隔、长任务、热路径测量与零溢出（任务书第七节 #1）
      const v01Pass =
        listListeners.length === 0 &&
        scrollPerf.overflowX <= 1 &&
        scrollPerf.maxScroll > 0 &&
        scrollPerf.p95FrameMs <= 50 &&
        scrollPerf.longTasksCount <= 2 &&
        scrollPerf.rectCallsDuringScroll <= 20
      record('V01_list_scroll_and_listeners', v01Pass, { listListeners, ...scrollPerf })
      results.metrics.reqListScroll = { listListeners, ...scrollPerf }

      // V02：先在「待开始」真实找到并点击 R-17（禁止 page.goto 降级！任务书第七节 #2），
      // 再在「进行中」滚到列表深处通过真实点击完成 10 轮进入/切页签/返回与锚点漂移校验。
      const targetCode = seed?.reqs?.deep17 || 'R-17'
      const readyTab = page.locator('[role="tab"]', { hasText: '待开始' }).first()
      const readyTabFound = (await readyTab.count()) > 0
      if (readyTabFound) await readyTab.click()
      await page.waitForTimeout(280)
      const r17Locator = page.locator(`[data-req-code="${targetCode}"]`).first()
      const r17ExistsInReady = (await r17Locator.count()) > 0
      let r17RealClickOk = false
      if (r17ExistsInReady) {
        await r17Locator.scrollIntoViewIfNeeded()
        await page.waitForTimeout(120)
        await r17Locator.click()
        await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
        await page.waitForTimeout(220)
        const openedUrl = page.url()
        await page.locator('[data-mobile-screen="active"] button[aria-label="返回"]').first().click()
        await waitUntil(page, () => ({ done: !document.querySelector('[data-req-scroll]') }), undefined, 900)
        await page.waitForTimeout(160)
        r17RealClickOk = openedUrl.includes(`r=${targetCode}`)
      }

      // 切回「进行中」测试深处滚动条目 10 次真实点击进退循环
      if (inProgTabFound) await inProgTab.click()
      await page.waitForTimeout(280)
      const deepSetup = await page.evaluate(() => {
        const sc = document.querySelector('[data-mobile-content]')
        const cards = [...document.querySelectorAll('[data-req-code]')]
        const lastCard = cards[cards.length - 1]
        const code = lastCard?.getAttribute('data-req-code') || ''
        if (sc) {
          sc.scrollTop = Math.max(0, sc.scrollHeight - sc.clientHeight)
          sc.dispatchEvent(new Event('scroll'))
        }
        return { code, scrollTop: Math.round(sc?.scrollTop ?? 0), maxScroll: Math.max(0, (sc?.scrollHeight ?? 0) - (sc?.clientHeight ?? 0)) }
      })
      await page.waitForTimeout(220)
      const deepCode = deepSetup.code
      const deepInitialScroll = deepSetup.scrollTop
      const listenersBeforeLoop = await page.evaluate(() => window.__ksProbe.getAllDocTouch().length)
      let listenersAfterFirst = listenersBeforeLoop
      let maxDrift = 0
      let realClicks = 0
      let missingCardFail = !deepCode || deepInitialScroll <= 100
      const loopCount = MODE === 'baseline' ? 3 : 10
      for (let i = 0; i < loopCount && !missingCardFail; i++) {
        const card = page.locator(`[data-req-code="${deepCode}"]`).first()
        if ((await card.count()) === 0) {
          missingCardFail = true
          break
        }
        await card.click()
        realClicks++
        await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
        await page.waitForTimeout(260)
        if (i === 0) {
          results.metrics.reqDetailInertPages = await page.evaluate(() => document.querySelectorAll('[data-page][inert]').length)
        }
        const clickedTimeline = await page.evaluate(() => {
          const tabs = [...document.querySelectorAll('[role="tab"]')].filter((el) => !el.closest('[inert]') && el.textContent?.includes('动态'))
          if (!tabs[0]) return false
          tabs[0].click()
          return true
        })
        if (!clickedTimeline) {
          missingCardFail = true
          break
        }
        await page.waitForTimeout(100)
        const clickedBack = await page.evaluate(() => {
          const btns = [...document.querySelectorAll('button[aria-label="返回"]')].filter((el) => !el.closest('[inert]'))
          if (!btns[0]) return false
          btns[0].click()
          return true
        })
        if (!clickedBack) {
          missingCardFail = true
          break
        }
        // 等退出动画完成后检查列表阅读锚点恢复
        await waitUntil(page, () => ({ done: !document.querySelector('[data-req-scroll]') }), undefined, 900)
        await page.waitForTimeout(180)
        if (i === 0) {
          listenersAfterFirst = await page.evaluate(() => window.__ksProbe.getAllDocTouch().length)
        }
        const after = await page.evaluate(() => Math.round(document.querySelector('[data-mobile-content]')?.scrollTop ?? 0))
        const drift = Math.abs(after - deepInitialScroll)
        if (drift > maxDrift) maxDrift = drift
      }
      const afterLoopDiag = await page.evaluate(() => ({
        all: window.__ksProbe.getAllDocTouch(),
        nonPassive: window.__ksProbe.getNonPassiveDocTouch(),
      }))
      const listenersAfterLoop = afterLoopDiag.all.length
      record(
        'V02_deep_open_return_loop',
        readyTabFound &&
          r17ExistsInReady &&
          r17RealClickOk &&
          !missingCardFail &&
          realClicks === loopCount &&
          deepInitialScroll > 100 &&
          maxDrift <= 2 &&
          listenersAfterLoop === listenersAfterFirst &&
          afterLoopDiag.nonPassive.length === 0 &&
          (results.metrics.reqDetailInertPages ?? 0) === 0,
        {
          readyTabFound,
          r17ExistsInReady,
          r17RealClickOk,
          deepCode,
          realClicks,
          loops: loopCount,
          initialScrollTop: deepInitialScroll,
          maxDriftPx: maxDrift,
          listenersBeforeLoop,
          listenersAfterFirst,
          listenersAfterLoop,
          nonPassiveAfter: afterLoopDiag.nonPassive,
          inertNeighborPages: results.metrics.reqDetailInertPages ?? 0,
        },
      )

      // V03a：需求详情连续中间帧（正反向 844↔480 零跳变）+ 20 次多上沿快速开合 + 多行增长
      await page.locator(`[data-req-code="${deepCode}"]`).first().click()
      await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await page.waitForTimeout(300)
      await shot(page, 'req-detail-before-kb')
      const reqKbContinuous = await runContinuousKeyboardCheck(page, {
        inputSelector: '[data-composer] textarea',
        composerSelector: '[data-composer]',
      })
      const reqKbTrace = await runKeyboardCycle(page, {
        inputSelector: '[data-composer] textarea',
        headerSelector: '[data-req-header]',
        composerSelector: '[data-composer]',
        cycles: 20,
      })
      await shot(page, 'req-detail-kb-open')
      await page.evaluate(() => window.__ksProbe.resetVV())
      await page.waitForTimeout(140)
      record(
        'V03a_req_keyboard_continuous_and_20_cycles',
        reqKbContinuous.maxOpenJumpPx <= 1 &&
          reqKbContinuous.maxCloseJumpPx <= 1 &&
          reqKbContinuous.allFramesVisible &&
          reqKbTrace.visibleInAllOpenFrames &&
          reqKbTrace.windowScrollCalls === 0 &&
          reqKbTrace.finalDriftPx <= 2 &&
          reqKbTrace.headerStable,
        { continuous: reqKbContinuous, cycles20: reqKbTrace },
      )
      results.metrics.reqKeyboard = { continuous: reqKbContinuous, cycles20: reqKbTrace }

      // V05：真实业务结果点击实效验证（任务书第七节 #4）— 点击发送图标必须真实新增且仅新增 1 条留言，取消短拖后立即点击必须成功进入详情
      await page.evaluate(() => window.__ksProbe.clearErrors())
      const uniqueComment = `V05 实效校验 ${browserKind} ${Date.now()}`
      const postPromise = page.waitForResponse(
        (r) => r.request().method() === 'POST' && r.url().includes('/notes'),
        { timeout: 6000 },
      )
      let commentPosts = 0
      const countPost = (r) => {
        if (r.method() === 'POST' && r.url().includes('/notes')) commentPosts++
      }
      page.on('request', countPost)
      await setTextareaValue(page, '[data-composer] textarea', uniqueComment)
      await page.waitForTimeout(100)
      const sendBtn = page.locator('[data-mobile-screen="active"] [data-composer] button[aria-label="留言"], [data-mobile-screen="active"] [data-composer] button[aria-label="发送"]').first()
      const sendBtnVisible = (await sendBtn.count()) > 0
      let commentPostedOnce = false
      if (sendBtnVisible) {
        // 真实点击按钮内的 SVG，确认触摸/指针在 SVG 上触发真实业务提交且只提交一次
        const box = await sendBtn.boundingBox()
        if (box) {
          await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2)
        } else {
          await sendBtn.click()
        }
        try {
          const resp = await postPromise
          await page.waitForTimeout(300)
          // 留言展示在「动态」页签中，切到动态核查新留言真实渲染且仅提交了一次
          await page.evaluate(() => {
            const tab = [...document.querySelectorAll('[data-mobile-screen="active"] [role="tab"]')].find((el) => el.textContent?.includes('动态'))
            if (tab instanceof HTMLElement) tab.click()
          })
          await page.waitForTimeout(300)
          const rendered = await page.evaluate((txt) => document.body.innerText.includes(txt), uniqueComment)
          commentPostedOnce = resp.ok() && commentPosts === 1 && rendered
        } catch {
          commentPostedOnce = false
        }
      }
      page.off('request', countPost)

      // 返回列表验证取消短拖后立即点击条目能正常打开（真实业务导航生效）
      await page.locator('button[aria-label="返回"]').first().click()
      await waitUntil(page, () => ({ done: !document.querySelector('[data-req-scroll]') }), undefined, 900)
      await page.waitForTimeout(160)
      const firstRow = page.locator('[data-req-code]').first()
      const rowCode = (await firstRow.getAttribute('data-req-code')) || ''
      const rowBox = await firstRow.boundingBox()
      if (rowBox) {
        await emitPointer(page, `[data-req-code="${rowCode}"]`, 'pointerdown', rowBox.x + 40, rowBox.y + 24, 21)
        await emitPointer(page, `[data-req-code="${rowCode}"]`, 'pointermove', rowBox.x + 52, rowBox.y + 24, 21)
        await emitPointer(page, `[data-req-code="${rowCode}"]`, 'pointercancel', rowBox.x + 52, rowBox.y + 24, 21)
        await firstRow.click()
      }
      await page.waitForSelector('[data-req-scroll]', { timeout: 5000 })
      const reopenedAfterCancel = page.url().includes(`r=${rowCode}`) && (await page.locator('[data-req-scroll]').count()) > 0
      const tapErrors = await page.evaluate(() => window.__ksProbe.getErrors())
      record(
        'V05_tap_real_business_effect_no_conflict',
        tapErrors.length === 0 && sendBtnVisible && commentPostedOnce && commentPosts === 1 && reopenedAfterCancel,
        { tapErrors, sendBtnVisible, commentPosts, commentPostedOnce, rowCode, reopenedAfterCancel },
      )

      // V14：结构化证据 + 老式证据图片 Lightbox 打开/关闭恢复滚动与输入
      if (seed?.reqs?.first) {
        await page.goto(`${HUB}/all/requirements?r=${seed.reqs.first}`, { waitUntil: 'networkidle' })
        await page.waitForTimeout(300)
        await shot(page, 'req-evidence-structured')
      }
      if (seed?.reqs?.legacyEvidence) {
        await page.goto(`${HUB}/all/requirements?r=${seed.reqs.legacyEvidence}`, { waitUntil: 'networkidle' })
        await page.waitForTimeout(350)
        await shot(page, 'req-evidence-legacy')
        const beforeMedia = await page.evaluate(() => {
          const sc = document.querySelector('[data-req-scroll]')
          if (sc) sc.scrollTop = Math.min(180, Math.max(0, sc.scrollHeight - sc.clientHeight))
          return { scrollTop: Math.round(sc?.scrollTop ?? 0), listeners: window.__ksProbe.getAllDocTouch().length }
        })
        const imgTrigger = page.locator('[data-req-scroll] img').first()
        let viewerOpened = false
        let viewerClosed = false
        if (await imgTrigger.count()) {
          await imgTrigger.click()
          await page.waitForSelector('[data-viewer]', { timeout: 3000 })
          await page.waitForTimeout(260)
          viewerOpened = (await page.locator('[data-viewer]').count()) > 0
          if (viewerOpened) {
            await shot(page, 'lightbox-viewer-open')
            await page.locator('[data-viewer] button[aria-label="关闭"]').first().click()
            try {
              await page.waitForSelector('[data-viewer]', { state: 'detached', timeout: 2500 })
              viewerClosed = true
            } catch {
              viewerClosed = (await page.locator('[data-viewer]').count()) === 0
            }
            await page.waitForTimeout(150)
          }
        }
        const afterMedia = await page.evaluate(() => {
          const sc = document.querySelector('[data-req-scroll]')
          return {
            scrollTop: Math.round(sc?.scrollTop ?? 0),
            nonPassive: window.__ksProbe.getNonPassiveDocTouch(),
            errors: window.__ksProbe.getErrors(),
          }
        })
        const canStillType = await setTextareaValue(page, '[data-composer] textarea', '关闭大图后仍可输入')
        record(
          'V14_media_viewer_open_close_restore',
          viewerOpened && viewerClosed && Math.abs(afterMedia.scrollTop - beforeMedia.scrollTop) <= 4 && afterMedia.nonPassive.length === 0 && canStillType && afterMedia.errors.length === 0,
          { viewerOpened, viewerClosed, beforeMedia, afterMedia, canStillType },
        )
      }

      await ctx.close()
    }

    // ========== V04（表单新建需求、IME 组合态、全站搜索 Palette） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(HUB + '/all/requirements', { waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      const newBtn = page.locator('button:has-text("新建")').first()
      let formOpened = false
      let imeSafe = false
      if (await newBtn.count()) {
        await newBtn.click()
        await page.waitForTimeout(300)
        const titleInput = page.locator('[data-mobile-screen="active"] input').first()
        formOpened = (await titleInput.count()) > 0
        if (formOpened) {
          await titleInput.fill('移动端表单 IME 测试')
          const ta = page.locator('[data-mobile-screen="active"] textarea').first()
          if (await ta.count()) {
            await ta.fill('输入法草稿')
            await ta.dispatchEvent('keydown', { key: 'Enter', keyCode: 229 })
            await page.waitForTimeout(150)
            imeSafe = (await page.locator('[data-mobile-screen="active"] input').count()) > 0
          }
          await page.locator('[data-mobile-screen="active"] button:has-text("取消")').first().click()
          await page.waitForTimeout(250)
        }
      }
      const searchBtn = page.locator('[data-mobile-header] button[aria-label*="搜索"], [data-mobile-header] button[aria-label*="查找"], [data-mobile-header] button[aria-label*="命令"]').first()
      let searchOpened = false
      let searchJumped = false
      if (await searchBtn.count()) {
        await searchBtn.click()
        await page.waitForTimeout(250)
        const inp = page.locator('[data-mobile-screen="active"] input').first()
        searchOpened = (await inp.count()) > 0
        if (searchOpened) {
          await inp.fill(seed?.reqs?.first || 'R-1')
          await page.waitForTimeout(250)
          const item = page.locator('[data-mobile-screen="active"] [data-idx]').first()
          if (await item.count()) {
            await item.click()
            await page.waitForTimeout(350)
            searchJumped = page.url().includes(`r=${seed?.reqs?.first || 'R-1'}`) || (await page.locator('[data-req-scroll]').count()) > 0
          }
        }
      }
      record('V04_form_ime_and_search', formOpened && imeSafe && searchOpened && searchJumped, { formOpened, imeSafe, searchOpened, searchJumped })
      await ctx.close()
    }

    // ========== V03b, V06, P05, P06（讨论页连续键盘 + 历史翻页锚点 + 热路径零 DOM 测量 + 实时消息高压压测） ==========
    if (seed?.discussion?.id) {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(`${HUB}/all/discuss/${seed.discussion.id}`, { waitUntil: 'networkidle' })
      await page.waitForSelector('[data-stream]', { timeout: 6000 })
      await page.waitForTimeout(350)
      await shot(page, 'discuss-mobile-initial')

      const bottomBeforeKb = await page.evaluate(() => {
        const s = document.querySelector('[data-stream]')
        return s ? Math.round(s.scrollHeight - s.scrollTop - s.clientHeight) : 999
      })
      const discContinuous = await runContinuousKeyboardCheck(page, {
        inputSelector: '[data-discuss-page] textarea, [data-composer] textarea',
        composerSelector: '[data-composer]',
      })
      const discKbTrace = await runKeyboardCycle(page, {
        inputSelector: '[data-discuss-page] textarea, [data-composer] textarea',
        headerSelector: '[data-discuss-page] header',
        composerSelector: '[data-composer]',
        cycles: 20,
      })
      const bottomWhileKbOpen = await page.evaluate(() => {
        const s = document.querySelector('[data-stream]')
        return s ? Math.round(s.scrollHeight - s.scrollTop - s.clientHeight) : 999
      })
      await shot(page, 'discuss-mobile-kb-open')
      await page.evaluate(() => window.__ksProbe.resetVV())
      await page.waitForTimeout(150)
      record(
        'V03b_discuss_keyboard_20_cycles',
        discContinuous.maxOpenJumpPx <= 1 &&
          discContinuous.maxCloseJumpPx <= 1 &&
          discKbTrace.visibleInAllOpenFrames &&
          discKbTrace.windowScrollCalls === 0 &&
          discKbTrace.finalDriftPx <= 2 &&
          discKbTrace.headerStable,
        { continuous: discContinuous, ...discKbTrace, bottomBeforeKb, bottomWhileKbOpen },
      )
      results.metrics.discussKeyboard = { continuous: discContinuous, ...discKbTrace, bottomBeforeKb, bottomWhileKbOpen }

      // P05：讨论消息流热路径滚动期间零 getBoundingClientRect 测量（3.5 专项回归）
      const hotPath = await page.evaluate(async () => {
        const stream = document.querySelector('[data-stream]')
        if (!stream) return { ok: false }
        const max = Math.max(0, stream.scrollHeight - stream.clientHeight)
        window.__ksProbe.startRectCounter()
        for (let i = 1; i <= 25; i++) {
          stream.scrollTop = Math.round((max * (i % 5)) / 5)
          stream.dispatchEvent(new Event('scroll'))
        }
        const duringScrollRectCalls = window.__ksProbe.readRectCounter()
        await new Promise((r) => setTimeout(r, 260))
        const afterSettleTotalCalls = window.__ksProbe.stopRectCounter()
        return {
          ok: true,
          scrollEvents: 25,
          duringScrollRectCalls,
          settledAnchorRectCalls: afterSettleTotalCalls - duringScrollRectCalls,
        }
      })
      record(
        'P05_discuss_hot_path_zero_rect_calls',
        hotPath.ok && hotPath.duringScrollRectCalls === 0 && hotPath.settledAnchorRectCalls <= 20,
        hotPath,
      )
      results.metrics.discussScrollHotPath = hotPath

      // V06：上翻历史保持阅读锚点，远端发消息不跳底且显示「回到最新」
      const historyAnchor = await page.evaluate(async () => {
        const stream = document.querySelector('[data-stream]')
        if (!stream) return { ok: false, reason: 'no stream' }
        stream.scrollTop = 20
        stream.dispatchEvent(new Event('scroll'))
        await new Promise((r) => setTimeout(r, 700))
        const seqs = [...stream.querySelectorAll('[data-seq]')].map((e) => Number(e.getAttribute('data-seq')))
        const gapBefore = Math.round(stream.scrollHeight - stream.scrollTop - stream.clientHeight)
        return {
          ok: seqs.length > 0 && gapBefore > 120,
          msgCount: seqs.length,
          firstSeq: seqs[0] ?? 0,
          lastSeq: seqs[seqs.length - 1] ?? 0,
          gapBefore,
          hasJumpBtn: !!document.querySelector('[data-jump-latest]'),
        }
      })
      if (seed?.deviceToken && seed?.sessions?.dev) {
        await page.request.post(`${HUB}/api/agent/discussions/${seed.discussion.id}/messages`, {
          headers: { Authorization: `Bearer ${seed.deviceToken}` },
          data: { session_key: seed.sessions.dev, text: `V06 远端新消息验证（${browserKind}）` },
        })
      }
      await page.waitForTimeout(900)
      const afterIncoming = await page.evaluate(() => {
        const stream = document.querySelector('[data-stream]')
        return {
          gapAfter: stream ? Math.round(stream.scrollHeight - stream.scrollTop - stream.clientHeight) : 0,
          hasJumpBtn: !!document.querySelector('[data-jump-latest]'),
        }
      })
      record(
        'V06_discuss_history_and_live_stability',
        historyAnchor.ok && bottomWhileKbOpen < 100 && afterIncoming.gapAfter > 120 && afterIncoming.hasJumpBtn,
        { bottomBeforeKb, bottomWhileKbOpen, historyAnchor, afterIncoming },
      )

      // P06：实时消息流持续注入高压压测（任务书第七节 #10）— 阅读历史 + 输入草稿 + 高频实时推送 + 切页稳定性
      await page.evaluate(() => {
        window.__ksProbe.clearErrors()
        window.__ksProbe.clearLongTasks()
      })
      await setTextareaValue(page, '[data-composer] textarea', '压测期间持续输入的草稿')
      await page.evaluate(() => {
        const stream = document.querySelector('[data-stream]')
        if (stream) {
          stream.scrollTop = Math.min(260, Math.max(0, Math.round((stream.scrollHeight - stream.clientHeight) * 0.2)))
          stream.dispatchEvent(new Event('scroll'))
        }
      })
      await page.waitForTimeout(200)
      const stressSamplerStart = page.evaluate(() => {
        window.__stressFrames = []
        window.__stressRunning = true
        let last = performance.now()
        const tick = (now) => {
          window.__stressFrames.push(now - last)
          last = now
          if (window.__stressRunning) requestAnimationFrame(tick)
        }
        requestAnimationFrame(tick)
      })
      await stressSamplerStart

      // 并行注入 8 条实时远端消息（每 ~200ms 一条），同时用户滚动历史、续写输入
      let injectedCount = 0
      for (let i = 0; i < 8; i++) {
        if (seed?.deviceToken && seed?.sessions?.dev) {
          const r = await page.request.post(`${HUB}/api/agent/discussions/${seed.discussion.id}/messages`, {
            headers: { Authorization: `Bearer ${seed.deviceToken}` },
            data: { session_key: seed.sessions.dev, text: `P06 实时压测消息 #${i + 1} (${browserKind})` },
          })
          if (r.ok()) injectedCount++
        }
        await page.evaluate((idx) => {
          const s = document.querySelector('[data-stream]')
          if (s) {
            s.scrollTop = Math.max(40, Math.min(s.scrollHeight - s.clientHeight - 280, s.scrollTop + (idx % 2 === 0 ? 35 : -20)))
            s.dispatchEvent(new Event('scroll'))
          }
          const ta = document.querySelector('[data-composer] textarea')
          if (ta instanceof HTMLTextAreaElement) {
            const set = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
            set?.call(ta, ta.value + '.')
            ta.dispatchEvent(new Event('input', { bubbles: true }))
          }
        }, i)
        await page.waitForTimeout(200)
      }
      await page.waitForTimeout(400)
      const stressMetrics = await page.evaluate(() => {
        window.__stressRunning = false
        const frames = [...(window.__stressFrames || [])].sort((a, b) => a - b)
        const p95 = frames.length ? Math.round(frames[Math.floor(frames.length * 0.95)] * 10) / 10 : 0
        const max = frames.length ? Math.round(frames[frames.length - 1] * 10) / 10 : 0
        const stream = document.querySelector('[data-stream]')
        const gapAfter = stream ? Math.round(stream.scrollHeight - stream.scrollTop - stream.clientHeight) : 0
        const ta = document.querySelector('[data-composer] textarea')
        return {
          frameCount: frames.length,
          p95FrameMs: p95,
          maxFrameMs: max,
          gapAfter,
          hasJumpBtn: !!document.querySelector('[data-jump-latest]'),
          draftPreserved: ta instanceof HTMLTextAreaElement && ta.value.startsWith('压测期间持续输入的草稿'),
          longTasks: window.__ksProbe.getLongTasks().length,
          errors: window.__ksProbe.getErrors(),
        }
      })
      // 在实时推送后直接切到需求池再切回，确认零报错且渲染健康
      await page.goto(HUB + '/all/requirements', { waitUntil: 'networkidle' })
      await page.waitForTimeout(250)
      const switchOk = (await page.locator('[data-req-code]').count()) > 0
      const postSwitchErrors = await page.evaluate(() => window.__ksProbe.getErrors())
      record(
        'P06_live_realtime_stress_test',
        injectedCount === 8 &&
          stressMetrics.gapAfter > 150 &&
          stressMetrics.hasJumpBtn &&
          stressMetrics.draftPreserved &&
          stressMetrics.p95FrameMs <= 55 &&
          stressMetrics.errors.length === 0 &&
          switchOk &&
          postSwitchErrors.length === 0,
        { injectedCount, ...stressMetrics, switchOk, postSwitchErrors },
      )
      results.metrics.liveRealtimeStress = { injectedCount, ...stressMetrics }
      await ctx.close()
    }

    // ========== V03c（会话详情面板键盘 20 次开合） ==========
    if (seed?.sessions?.dev) {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(`${HUB}/all/?s=${encodeURIComponent(seed.sessions.dev)}`, { waitUntil: 'networkidle' })
      await page.waitForSelector('[data-timeline]', { timeout: 6000 })
      await page.waitForTimeout(300)
      await shot(page, 'session-panel-390x844')
      const sessKbTrace = await runKeyboardCycle(page, {
        inputSelector: '[data-session-panel] [data-composer] textarea',
        headerSelector: '[data-session-panel] h2',
        composerSelector: '[data-session-panel] [data-composer]',
        cycles: 20,
      })
      await page.evaluate(() => window.__ksProbe.resetVV())
      await page.waitForTimeout(100)
      record('V03c_session_keyboard_20_cycles', sessKbTrace.visibleInAllOpenFrames && sessKbTrace.windowScrollCalls === 0 && sessKbTrace.finalDriftPx <= 2, sessKbTrace)
      results.metrics.sessionKeyboard = sessKbTrace
      await ctx.close()
    }

    // ========== V03d（iPhone 横屏保活+软键盘不遮挡 & iPad 软键盘不遮挡，3.4 专项回归） ==========
    if (seed?.discussion?.id) {
      // 1) iPhone 竖屏聚焦输入 -> 旋转到 844x390 横屏 -> 保持 MobileShell、焦点与草稿、键盘 195px 不遮挡
      const phone = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await phone.page.goto(`${HUB}/all/discuss/${seed.discussion.id}`, { waitUntil: 'networkidle' })
      await phone.page.waitForSelector('[data-composer] textarea', { timeout: 6000 })
      await setTextareaValue(phone.page, '[data-composer] textarea', '旋转横屏不断焦')
      await phone.page.setViewportSize({ width: 844, height: 390 })
      await phone.page.waitForTimeout(240)
      await phone.page.evaluate(() => window.__ksProbe.setVV({ width: 844, height: 195, offsetTop: 0 }, ['resize', 'scroll']))
      await phone.page.waitForTimeout(140)
      const landCheck = await phone.page.evaluate(() => {
        const ta = document.querySelector('[data-composer] textarea')
        const cmp = document.querySelector('[data-composer]')?.getBoundingClientRect()
        return {
          hasMobileShell: !!document.querySelector('[data-mobile-shell]'),
          focused: document.activeElement === ta,
          valuePreserved: ta instanceof HTMLTextAreaElement && ta.value === '旋转横屏不断焦',
          composerBottom: cmp ? Math.round(cmp.bottom) : 999,
          overflowX: document.documentElement.scrollWidth - window.innerWidth,
        }
      })
      await shot(phone.page, 'landscape-844x390-kb')
      await phone.ctx.close()

      // 2) iPad 820x1180 保留桌面多栏 + 软键盘 vvH=720 不遮挡输入框
      const ipad = await loginContext(browser, { viewport: { width: 820, height: 1180 }, hasTouch: true })
      await ipad.page.goto(`${HUB}/all/discuss/${seed.discussion.id}`, { waitUntil: 'networkidle' })
      await ipad.page.waitForSelector('[data-composer] textarea', { timeout: 6000 })
      await ipad.page.locator('[data-composer] textarea').first().focus()
      await ipad.page.evaluate(() => window.__ksProbe.setVV({ width: 820, height: 720, offsetTop: 0 }, ['resize', 'scroll']))
      await ipad.page.waitForTimeout(160)
      const ipadKb = await ipad.page.evaluate(() => {
        const cmp = document.querySelector('[data-composer]')?.getBoundingClientRect()
        return {
          hasSidebar: !!document.querySelector('aside.side-paper'),
          hasMobileShell: !!document.querySelector('[data-mobile-shell]'),
          composerBottom: cmp ? Math.round(cmp.bottom) : 999,
          overflowX: document.documentElement.scrollWidth - window.innerWidth,
        }
      })
      await shot(ipad.page, 'ipad-820x1180-kb')
      await ipad.ctx.close()

      record(
        'V03d_landscape_and_ipad_keyboard',
        landCheck.hasMobileShell &&
          landCheck.focused &&
          landCheck.valuePreserved &&
          landCheck.composerBottom <= 198 &&
          landCheck.overflowX <= 1 &&
          ipadKb.hasSidebar &&
          !ipadKb.hasMobileShell &&
          ipadKb.composerBottom <= 724 &&
          ipadKb.overflowX <= 1,
        { landscape: landCheck, ipadKb },
      )
    }

    // ========== V03e（会话页小屏/横屏输入区防挤出 + 真实命中发送 + 需求验收横屏安全，整改重点 #1） ==========
    if (seed?.sessions?.dev) {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(`${HUB}/all/?s=${encodeURIComponent(seed.sessions.dev)}`, { waitUntil: 'networkidle' })
      await page.waitForSelector('[data-session-panel] [data-timeline]', { timeout: 6000 })
      await page.waitForTimeout(300)

      const measureSessionCombo = async (vw, vh, vvH, lines, label) => {
        await page.setViewportSize({ width: vw, height: vh })
        await page.waitForTimeout(160)
        const text =
          lines === 1
            ? '单行验证消息'
            : Array.from({ length: lines }, (_, i) => `第 ${i + 1} 行会话小屏/横屏回归验证文本`).join('\n')
        await setTextareaValue(page, '[data-session-panel] [data-composer] textarea', text)
        await page.evaluate(
          ({ w, h }) => window.__ksProbe.setVV({ width: w, height: h, offsetTop: 0 }, ['resize', 'scroll']),
          { w: vw, h: vvH },
        )
        await page.waitForTimeout(150)
        const m = await page.evaluate((targetH) => {
          const tl = document.querySelector('[data-session-panel] [data-timeline]')
          const cmp = document.querySelector('[data-session-panel] [data-composer]')
          const btn = document.querySelector('[data-session-panel] [data-composer] button[aria-label="发送"]')
          const tlR = tl?.getBoundingClientRect()
          const cmpR = cmp?.getBoundingClientRect()
          const btnR = btn?.getBoundingClientRect()
          let hitOk = false
          if (btn && btnR && btnR.width > 0 && btnR.height > 0 && btnR.bottom <= targetH + 2) {
            const cx = Math.min(window.innerWidth - 2, Math.max(2, btnR.left + btnR.width / 2))
            const cy = Math.min(targetH - 2, Math.max(2, btnR.top + btnR.height / 2))
            const hit = document.elementFromPoint(cx, cy)
            hitOk = !!hit && (hit === btn || btn.contains(hit))
          }
          return {
            timelineH: tlR ? Math.round(tlR.height) : 0,
            composerBottom: cmpR ? Math.round(cmpR.bottom) : 999,
            sendBottom: btnR ? Math.round(btnR.bottom) : 999,
            sendVisible: !!btnR && btnR.top >= 0 && btnR.bottom <= targetH + 2 && btnR.height >= 24,
            hitOk,
            overflowX: document.documentElement.scrollWidth - window.innerWidth,
          }
        }, vvH)
        return { label, vw, vh, vvH, lines, ...m, ok: m.timelineH >= 32 && m.sendVisible && m.hitOk && m.overflowX <= 1 }
      }

      const matrix = []
      for (const lines of [1, 4, 8, 32]) {
        matrix.push(await measureSessionCombo(390, 844, 480, lines, `390x844/480-${lines}L`))
      }
      for (const lines of [1, 4, 8, 32]) {
        const r = await measureSessionCombo(375, 667, 310, lines, `375x667/310-${lines}L`)
        matrix.push(r)
        if (lines === 4) await shot(page, 'session-375x310-4lines')
      }
      for (const lines of [1, 4, 8, 32]) {
        matrix.push(await measureSessionCombo(844, 390, 195, lines, `844x390/195-${lines}L`))
      }

      // 844x390 / vvH=195 下叠加 2 张图片附件 + 32 行长文
      let attachLandOk = false
      let attachLandMetrics = null
      const fileInp = page.locator('[data-session-panel] [data-composer] input[type="file"]').first()
      if (await fileInp.count()) {
        await fileInp.setInputFiles([
          { name: 'sess-1.png', mimeType: 'image/png', buffer: TINY_PNG },
          { name: 'sess-2.png', mimeType: 'image/png', buffer: TINY_PNG },
        ])
        await waitUntil(
          page,
          () => ({ done: document.querySelectorAll('[data-session-panel] [data-composer] img').length >= 2 }),
          undefined,
          4000,
        )
        await page.waitForTimeout(160)
        await shot(page, 'session-844x195-long')
        attachLandMetrics = await page.evaluate(() => {
          const tl = document.querySelector('[data-session-panel] [data-timeline]')?.getBoundingClientRect()
          const btn = document.querySelector('[data-session-panel] [data-composer] button[aria-label="发送"]')
          const btnR = btn?.getBoundingClientRect()
          const hit = btnR ? document.elementFromPoint(btnR.left + btnR.width / 2, btnR.top + btnR.height / 2) : null
          return {
            timelineH: tl ? Math.round(tl.height) : 0,
            sendBottom: btnR ? Math.round(btnR.bottom) : 999,
            hitOk: !!btn && !!hit && (hit === btn || btn.contains(hit)),
            imgs: document.querySelectorAll('[data-session-panel] [data-composer] img').length,
          }
        })
        attachLandOk =
          attachLandMetrics.imgs >= 2 &&
          attachLandMetrics.timelineH >= 24 &&
          attachLandMetrics.sendBottom <= 197 &&
          attachLandMetrics.hitOk
        // 清理附件避免影响后续测试
        await page.evaluate(() => {
          for (const b of document.querySelectorAll('[data-session-panel] [data-composer] button[aria-label="移除"], [data-session-panel] [data-composer] button[aria-label="删除"]')) {
            if (b instanceof HTMLElement) b.click()
          }
        })
        await page.waitForTimeout(140)
      }

      // 横屏折叠头部展开/收起切换：展开头部信息后发送按钮依然可见可点，收起后恢复时间线高度
      let chromeToggleOk = false
      let chromeToggleMetrics = null
      const toggleBtn = page.locator('[data-session-chrome-toggle]').first()
      if (await toggleBtn.count()) {
        await toggleBtn.click()
        await page.waitForTimeout(150)
        const expandedSt = await page.evaluate(() => {
          const t = document.querySelector('[data-session-chrome-toggle]')
          const btn = document.querySelector('[data-session-panel] [data-composer] button[aria-label="发送"]')
          const r = btn?.getBoundingClientRect()
          return { expanded: t?.getAttribute('aria-expanded') === 'true', sendBottom: r ? Math.round(r.bottom) : 999 }
        })
        await toggleBtn.click()
        await page.waitForTimeout(150)
        const collapsedSt = await page.evaluate(() => {
          const t = document.querySelector('[data-session-chrome-toggle]')
          const tl = document.querySelector('[data-session-panel] [data-timeline]')?.getBoundingClientRect()
          return { collapsed: t?.getAttribute('aria-expanded') === 'false', timelineH: tl ? Math.round(tl.height) : 0 }
        })
        chromeToggleMetrics = { expandedSt, collapsedSt }
        chromeToggleOk = expandedSt.expanded && expandedSt.sendBottom <= 197 && collapsedSt.collapsed && collapsedSt.timelineH >= 32
      }

      // 844x390 / vvH=195 下真实点击发送按钮并验证 HTTP 200（POST /api/sessions/{key}/reply）
      const landMsg = `横屏195实测发送 ${browserKind} ${Date.now()}`
      await setTextareaValue(page, '[data-session-panel] [data-composer] textarea', landMsg)
      await page.waitForTimeout(120)
      let realSendOk = false
      const sendRect = await page.locator('[data-session-panel] [data-composer] button[aria-label="发送"]').first().boundingBox()
      if (sendRect) {
        const postP = page.waitForResponse(
          (r) => r.request().method() === 'POST' && r.url().includes('/reply'),
          { timeout: 6000 },
        )
        await page.mouse.click(sendRect.x + sendRect.width / 2, sendRect.y + sendRect.height / 2)
        try {
          const resp = await postP
          realSendOk = resp.ok()
        } catch {
          realSendOk = false
        }
      }
      await page.evaluate(() => window.__ksProbe.resetVV())

      // 举一反三：审批 Verdict 在 844x390 / vvH=195 横屏键盘下同样按钮可见且正文可读
      let verdictLandOk = true
      let verdictLandMetrics = null
      if (seed?.reqs?.review3) {
        await page.setViewportSize({ width: 844, height: 390 })
        await page.goto(`${HUB}/all/?a=r:${seed.reqs.review3}`, { waitUntil: 'networkidle' })
        await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
        await setTextareaValue(page, '[data-composer] textarea', '横屏195验收附言验证\n第二行\n第三行\n第四行')
        await page.evaluate(() => window.__ksProbe.setVV({ width: 844, height: 195, offsetTop: 0 }, ['resize', 'scroll']))
        await page.waitForTimeout(160)
        verdictLandMetrics = await page.evaluate(() => {
          const body = document.querySelector('[data-req-scroll]')?.getBoundingClientRect()
          const passBtn = [...document.querySelectorAll('button')].find((b) => !b.closest('[inert]') && b.textContent?.trim() === '通过')
          const backBtn = [...document.querySelectorAll('button')].find((b) => !b.closest('[inert]') && b.textContent?.trim() === '退回')
          return {
            bodyH: body ? Math.round(body.height) : 0,
            passBottom: passBtn ? Math.round(passBtn.getBoundingClientRect().bottom) : 999,
            backBottom: backBtn ? Math.round(backBtn.getBoundingClientRect().bottom) : 999,
          }
        })
        verdictLandOk =
          verdictLandMetrics.bodyH >= 24 &&
          verdictLandMetrics.passBottom <= 197 &&
          verdictLandMetrics.backBottom <= 197
        await setTextareaValue(page, '[data-composer] textarea', '')
        await page.evaluate(() => window.__ksProbe.resetVV())
      }

      const v03ePass = matrix.every((x) => x.ok) && attachLandOk && chromeToggleOk && realSendOk && verdictLandOk
      record('V03e_session_short_screen_and_landscape', v03ePass, {
        matrix,
        attachLandMetrics,
        chromeToggleOk,
        chromeToggleMetrics,
        realSendOk,
        verdictLandMetrics,
      })
      await ctx.close()
    }

    // ========== V03f（键盘反序事件 pointerdown -> vv.resize 早于 focusin 零跳变 + Safari 地址栏微变免疫，整改重点 #5） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(`${HUB}/all/requirements?r=${seed?.reqs?.deep17 || 'R-17'}`, { waitUntil: 'networkidle' })
      await page.waitForSelector('[data-composer] textarea', { timeout: 6000 })
      await page.waitForTimeout(260)

      // 1) 反序：仅派发输入区 touch pointerdown（尚未 focus），立刻逐步收缩 vv.height 844→810→770→745→744→650→480
      await page.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
        const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
        if (ta) {
          const r = ta.getBoundingClientRect()
          ta.dispatchEvent(
            new PointerEvent('pointerdown', {
              bubbles: true,
              cancelable: true,
              pointerId: 91,
              pointerType: 'touch',
              isPrimary: true,
              clientX: r.left + 20,
              clientY: r.top + 12,
              buttons: 1,
            }),
          )
        }
      })
      const revFrames = []
      for (const h of [844, 810, 770, 745, 744, 650, 480]) {
        await page.evaluate((vh) => window.__ksProbe.setVV({ height: vh, offsetTop: 0 }, ['resize']), h)
        await page.waitForTimeout(24)
        const st = await page.evaluate(() => {
          const shell = document.querySelector('[data-mobile-shell]')
          const cmp = [...document.querySelectorAll('[data-composer]')].find((el) => !el.closest('[inert]'))
          return {
            shellH: shell ? Math.round(shell.getBoundingClientRect().height) : 0,
            cmpBottom: cmp ? Math.round(cmp.getBoundingClientRect().bottom) : 0,
          }
        })
        revFrames.push({ vvH: h, ...st })
      }
      let revMaxJump = 0
      for (let i = 1; i < revFrames.length; i++) {
        const dv = Math.abs(revFrames[i].vvH - revFrames[i - 1].vvH)
        const ds = Math.abs(revFrames[i].shellH - revFrames[i - 1].shellH)
        revMaxJump = Math.max(revMaxJump, Math.abs(ds - dv))
      }
      const revAllVisible = revFrames.every((f) => f.cmpBottom > 0 && f.cmpBottom <= f.vvH + 2)

      // 2) 非编辑态 Safari 地址栏微变（844 -> 800，44px，无输入区 pointerdown 且无焦点）：必须保持 keyboardMode='' 且 shellH=844
      await page.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
        window.__ksProbe.resetVV()
      })
      await page.waitForTimeout(720)
      await page.evaluate(() => window.__ksProbe.setVV({ height: 800, offsetTop: 0 }, ['resize']))
      await page.waitForTimeout(60)
      const safariBar = await page.evaluate(() => {
        const shell = document.querySelector('[data-mobile-shell]')
        return {
          kbAttr: document.documentElement.dataset.mobileKb || '',
          shellH: shell ? Math.round(shell.getBoundingClientRect().height) : 0,
        }
      })
      await page.evaluate(() => window.__ksProbe.resetVV())

      record(
        'V03f_reverse_order_keyboard_and_safari_bar',
        revMaxJump <= 1 && revAllVisible && safariBar.kbAttr === '' && safariBar.shellH === 844,
        { revMaxJump, revAllVisible, revFrames, safariBar },
      )
      await ctx.close()
    }

    // ========== V07, V08 & P03（审批 3 秒撤销、草稿刷新恢复、长文本 10/16/24/32 行 + 多附件 + 全屏编辑） ==========
    if (seed?.reqs?.review3) {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(`${HUB}/all/?a=r:${seed.reqs.review3}`, { waitUntil: 'networkidle' })
      await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await page.waitForTimeout(300)

      // V08: 草稿持久化与刷新恢复
      await setTextareaValue(page, '[data-composer] textarea', '验收草稿持久化测试文本')
      await page.waitForTimeout(450)
      await page.reload({ waitUntil: 'domcontentloaded' })
      await page.waitForSelector('[data-composer] textarea', { timeout: 6000 })
      await page.waitForTimeout(250)
      const restoredVal = await page.evaluate(() => {
        const list = [...document.querySelectorAll('[data-composer] textarea')].filter((el) => !el.closest('[inert]'))
        return list[0]?.value ?? ''
      })
      record('V08_draft_persist_reload', restoredVal === '验收草稿持久化测试文本', { restoredVal })

      // P03: 长审批意见（10/16/24/32 行）+ 多附件 + 键盘开启（vvH=480）+ 全屏编辑同步 + 按钮可见可点可撤销
      await page.locator('[data-composer] textarea').first().focus()
      await page.evaluate(() => window.__ksProbe.setVV({ width: 390, height: 480, offsetTop: 0 }, ['resize', 'scroll']))
      await page.waitForTimeout(150)

      const lineChecks = []
      for (const n of [10, 16, 24, 32]) {
        const text = Array.from({ length: n }, (_, i) => `第 ${i + 1} 行长审批意见，用于验证输入区封顶、正文可读且审批按钮绝不被推出视口。`).join('\n')
        await setTextareaValue(page, '[data-composer] textarea', text)
        await page.waitForTimeout(100)
        const st = await page.evaluate(() => {
          const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
          const body = document.querySelector('[data-req-scroll]')
          const passBtn = [...document.querySelectorAll('button')].find((b) => !b.closest('[inert]') && b.textContent?.trim() === '通过')
          const backBtn = [...document.querySelectorAll('button')].find((b) => !b.closest('[inert]') && b.textContent?.trim() === '退回')
          const pr = passBtn?.getBoundingClientRect()
          const br = backBtn?.getBoundingClientRect()
          const bodyR = body?.getBoundingClientRect()
          return {
            taHeight: ta ? Math.round(ta.getBoundingClientRect().height) : 0,
            taInternalScroll: ta ? ta.scrollHeight > ta.clientHeight : false,
            passBottom: pr ? Math.round(pr.bottom) : 999,
            backBottom: br ? Math.round(br.bottom) : 999,
            bodyHeight: bodyR ? Math.round(bodyR.height) : 0,
          }
        })
        lineChecks.push({ lines: n, ...st, ok: st.passBottom <= 482 && st.backBottom <= 482 && st.bodyHeight >= 90 })
      }
      await shot(page, 'p03-long-verdict-32lines-kb480')

      // 多附件上传（3 张 PNG，验证紧凑横滚且不把按钮推出 480px 视口）
      let attachCount = 0
      let passBottomWithFiles = 999
      const fileInput = page.locator('[data-composer] input[type="file"]').first()
      if (await fileInput.count()) {
        await fileInput.setInputFiles([
          { name: 'proof-1.png', mimeType: 'image/png', buffer: TINY_PNG },
          { name: 'proof-2.png', mimeType: 'image/png', buffer: TINY_PNG },
          { name: 'proof-3.png', mimeType: 'image/png', buffer: TINY_PNG },
        ])
        await waitUntil(
          page,
          () => {
            const imgs = document.querySelectorAll('[data-composer] [data-attach-strip] img, [data-composer] img')
            return { done: imgs.length >= 3, count: imgs.length }
          },
          undefined,
          4000,
        )
        const attachSt = await page.evaluate(() => {
          const passBtn = [...document.querySelectorAll('button')].find((b) => !b.closest('[inert]') && b.textContent?.trim() === '通过')
          const imgs = document.querySelectorAll('[data-composer] img')
          return { count: imgs.length, passBottom: passBtn ? Math.round(passBtn.getBoundingClientRect().bottom) : 999 }
        })
        attachCount = attachSt.count
        passBottomWithFiles = attachSt.passBottom
      }

      // 打开全屏编辑器：验证末尾光标滚入可见区、收起恢复、中间光标滚入可见区、IME Escape 不误关、草稿同步（整改重点 #4）
      let fsOpened = false
      let fsSynced = false
      let fsCaretEnd = null
      let fsCollapseBack = null
      let fsCaretMid = null
      let fsImeSafe = false
      const long32Text = Array.from({ length: 32 }, (_, i) => `第 ${i + 1} 行长审批意见，用于验证输入区封顶、正文可读且审批按钮绝不被推出视口。`).join('\n')
      await setTextareaValue(page, '[data-composer] textarea', long32Text)
      await page.evaluate((len) => {
        const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
        if (ta instanceof HTMLTextAreaElement) {
          ta.focus()
          ta.setSelectionRange(len, len)
        }
      }, long32Text.length)
      await page.waitForTimeout(80)

      const expandBtn = page.locator('[data-expand-editor]').first()
      if (await expandBtn.count()) {
        await expandBtn.click()
        await page.waitForSelector('[data-fullscreen-editor]', { timeout: 3000 })
        await page.waitForTimeout(180)
        fsOpened = (await page.locator('[data-fullscreen-editor]').count()) > 0
        fsCaretEnd = await page.evaluate((expectedLen) => {
          const ed = document.querySelector('[data-fullscreen-editor] textarea')
          if (!(ed instanceof HTMLTextAreaElement)) return null
          return {
            selStart: ed.selectionStart,
            selEnd: ed.selectionEnd,
            expectedLen,
            scrollTop: Math.round(ed.scrollTop),
            scrollHeight: Math.round(ed.scrollHeight),
            clientHeight: Math.round(ed.clientHeight),
            maxScroll: Math.max(0, Math.round(ed.scrollHeight - ed.clientHeight)),
            windowScrollY: Math.round(window.scrollY),
          }
        }, long32Text.length)
        await shot(page, 'p03-fullscreen-editor')

        // 收起编辑：验证原 textarea 保留末尾选区与滚动，且背景不滚
        await page.locator('[data-fullscreen-editor] button[aria-label="收起编辑"]').first().click()
        await page.waitForTimeout(180)
        fsCollapseBack = await page.evaluate((expectedLen) => {
          const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
          if (!(ta instanceof HTMLTextAreaElement)) return null
          return {
            selEnd: ta.selectionEnd,
            expectedLen,
            scrollTop: Math.round(ta.scrollTop),
            maxScroll: Math.max(0, Math.round(ta.scrollHeight - ta.clientHeight)),
            windowScrollY: Math.round(window.scrollY),
          }
        }, long32Text.length)

        // 中间光标（第 17 行附近）展开验证 + IME Escape 不关闭验证
        const midPos = long32Text.indexOf('第 17 行')
        await page.evaluate((pos) => {
          const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
          if (ta instanceof HTMLTextAreaElement) {
            ta.focus()
            ta.setSelectionRange(pos, pos)
          }
        }, midPos)
        await page.waitForTimeout(60)
        await expandBtn.click()
        await page.waitForSelector('[data-fullscreen-editor]', { timeout: 3000 })
        await page.waitForTimeout(180)
        fsCaretMid = await page.evaluate((expectedPos) => {
          const ed = document.querySelector('[data-fullscreen-editor] textarea')
          if (!(ed instanceof HTMLTextAreaElement)) return null
          return {
            selEnd: ed.selectionEnd,
            expectedPos,
            scrollTop: Math.round(ed.scrollTop),
            maxScroll: Math.max(0, Math.round(ed.scrollHeight - ed.clientHeight)),
            windowScrollY: Math.round(window.scrollY),
          }
        }, midPos)

        // 中文输入法组合态 Escape 不误关全屏编辑器
        await page.evaluate(() => {
          window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 229, bubbles: true, cancelable: true }))
        })
        await page.waitForTimeout(80)
        fsImeSafe = (await page.locator('[data-fullscreen-editor]').count()) > 0

        await setTextareaValue(page, '[data-fullscreen-editor] textarea', '全屏编辑器同步回归文本')
        await page.waitForTimeout(100)
        await page.locator('[data-fullscreen-editor] button[aria-label="收起编辑"]').first().click()
        await page.waitForTimeout(200)
        fsSynced = await page.evaluate(() => {
          const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
          return ta instanceof HTMLTextAreaElement && ta.value === '全屏编辑器同步回归文本'
        })
      }

      // 键盘收起后也校验按钮与全屏编辑后的真实通过+撤销（限定在激活页，避免命中底层 inert 列表左滑按钮）
      await page.evaluate(() => window.__ksProbe.resetVV())
      await page.waitForTimeout(160)
      const passBtn = page.locator('[data-mobile-screen="active"] button', { hasText: /^通过$/ }).first()
      await passBtn.click()
      await page.waitForTimeout(260)
      await shot(page, 'approval-undo-veil')
      const undoBtn = page.locator('[data-mobile-screen="active"] button[aria-label="撤销"], [data-mobile-screen="active"] button:has-text("撤销"), [data-undo-dock] button:has-text("撤销")').first()
      const undoVisible = (await undoBtn.count()) > 0
      if (undoVisible) await undoBtn.click()
      await page.waitForTimeout(300)
      const stillHere = page.url().includes(seed.reqs.review3)
      // 清理本用例写入的草稿与附件，避免污染后续演示
      await setTextareaValue(page, '[data-composer] textarea', '')
      await page.evaluate(() => {
        for (const btn of document.querySelectorAll('[data-composer] button[aria-label="移除"], [data-composer] button[aria-label="删除"]')) {
          if (btn instanceof HTMLElement) btn.click()
        }
      })

      const fsCaretEndOk =
        !!fsCaretEnd &&
        fsCaretEnd.selStart === fsCaretEnd.expectedLen &&
        fsCaretEnd.selEnd === fsCaretEnd.expectedLen &&
        fsCaretEnd.maxScroll > 100 &&
        fsCaretEnd.scrollTop >= fsCaretEnd.maxScroll - 40 &&
        fsCaretEnd.windowScrollY === 0
      const fsCollapseOk =
        !!fsCollapseBack &&
        fsCollapseBack.selEnd === fsCollapseBack.expectedLen &&
        (fsCollapseBack.maxScroll <= 1 || fsCollapseBack.scrollTop >= fsCollapseBack.maxScroll - 40) &&
        fsCollapseBack.windowScrollY === 0
      const fsCaretMidOk =
        !!fsCaretMid &&
        fsCaretMid.selEnd === fsCaretMid.expectedPos &&
        fsCaretMid.scrollTop > 20 &&
        fsCaretMid.scrollTop < fsCaretMid.maxScroll - 20 &&
        fsCaretMid.windowScrollY === 0

      record(
        'P03_long_text_attachments_and_fullscreen_editor',
        lineChecks.every((x) => x.ok) &&
          lineChecks[3].taInternalScroll &&
          attachCount >= 3 &&
          passBottomWithFiles <= 482 &&
          fsOpened &&
          fsCaretEndOk &&
          fsCollapseOk &&
          fsCaretMidOk &&
          fsImeSafe &&
          fsSynced &&
          undoVisible &&
          stillHere,
        {
          lineChecks,
          attachCount,
          passBottomWithFiles,
          fsOpened,
          fsCaretEnd,
          fsCaretEndOk,
          fsCollapseBack,
          fsCollapseOk,
          fsCaretMid,
          fsCaretMidOk,
          fsImeSafe,
          fsSynced,
          undoVisible,
          stillHere,
        },
      )

      // V07b: 手动切到队列下一条审批 + 工作台显式快捷菜单
      const urlBeforeNext = page.url()
      const clickedNext = await page.evaluate(() => {
        const btn = [...document.querySelectorAll('button[aria-label*="下一"]')].find((el) => !el.closest('[inert]') && !el.disabled)
        if (!btn) return false
        btn.click()
        return true
      })
      await page.waitForTimeout(300)
      const urlAfterNext = page.url()
      const manualNextOk = !clickedNext || urlAfterNext !== urlBeforeNext

      await page.goto(`${HUB}/all/`, { waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      const askMenuBtn = page.locator('[data-ask-actions]').first()
      let explicitMenuWorks = false
      if (await askMenuBtn.count()) {
        await askMenuBtn.click()
        await page.waitForTimeout(200)
        explicitMenuWorks = (await page.locator('[role="menuitem"]').count()) >= 2
        await page.keyboard.press('Escape')
      }

      record('V07_approval_undo_next_and_explicit_menu', undoVisible && stillHere && manualNextOk && explicitMenuWorks, {
        undoVisible,
        stillHere,
        manualNextOk,
        explicitMenuWorks,
      })
      await ctx.close()
    }

    // ========== P01（全站保留手势真实视觉位移与动画中断验证：Edge-Back / TabBar Knob / MobileSheet / MobilePager / MobileSwipeRow） ==========
    {
      // P01a: 独立主屏 PWA 左缘右滑真实位移（25% / 50%）+ 弹簧取消途中打断再拖 + 超过阈值真实返回
      const eb = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true }, STANDALONE_INIT)
      await eb.page.goto(`${HUB}/all/requirements`, { waitUntil: 'networkidle' })
      await eb.page.waitForTimeout(300)
      await eb.page.locator('[data-req-code]').first().click()
      await eb.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      // 等入场 WAAPI 完成，验证无 animation-fill-mode 残留
      await waitUntil(
        eb.page,
        () => {
          const el = document.querySelector('[data-mobile-screen="active"]')
          if (!el) return { done: false }
          const cs = getComputedStyle(el)
          const r = el.getBoundingClientRect()
          return { done: cs.animationName === 'none' && Math.abs(r.left) < 1 }
        },
        undefined,
        900,
      )
      const ebBefore = await readVisualBox(eb.page, '[data-mobile-screen="active"]')
      await emitPointer(eb.page, '[data-mobile-screen="active"]', 'pointerdown', 10, 400, 31)
      await movePointerSteps(eb.page, '[data-mobile-screen="active"]', 10, 400, 108, 400, 6, 12, 31)
      const eb25 = await readVisualBox(eb.page, '[data-mobile-screen="active"]')
      await shot(eb.page, 'p01-edge-back-25pct')
      await movePointerSteps(eb.page, '[data-mobile-screen="active"]', 108, 400, 205, 400, 6, 12, 31)
      const eb50 = await readVisualBox(eb.page, '[data-mobile-screen="active"]')
      await shot(eb.page, 'p01-edge-back-50pct')
      // 拖回 110px 停顿后释放触发弹簧回弹，55ms 后中途按住打断（验证真实中段接管），再快甩反拉回 22px 释放取消（且不负向过冲）
      await movePointerSteps(eb.page, '[data-mobile-screen="active"]', 205, 400, 110, 400, 5, 10, 31)
      await eb.page.waitForTimeout(105)
      await emitPointer(eb.page, '[data-mobile-screen="active"]', 'pointerup', 110, 400, 31)
      await eb.page.waitForTimeout(55)
      await emitPointer(eb.page, '[data-mobile-screen="active"]', 'pointerdown', 10, 400, 32)
      const ebGrabMid = await readVisualBox(eb.page, '[data-mobile-screen="active"]')
      await movePointerSteps(eb.page, '[data-mobile-screen="active"]', 10, 400, 110, 400, 5, 10, 32)
      await movePointerSteps(eb.page, '[data-mobile-screen="active"]', 110, 400, 22, 400, 5, 10, 32)
      await emitPointer(eb.page, '[data-mobile-screen="active"]', 'pointerup', 22, 400, 32)
      await waitUntil(
        eb.page,
        () => {
          const el = document.querySelector('[data-mobile-screen="active"]')
          return { done: !!el && Math.abs(el.getBoundingClientRect().left) < 1 }
        },
        undefined,
        900,
      )
      const ebAfterCancel = await readVisualBox(eb.page, '[data-mobile-screen="active"]')
      const stillOnDetailAfterCancel = (await eb.page.locator('[data-req-scroll]').count()) > 0
      // 再次右滑超过阈值（230px）提交返回
      await emitPointer(eb.page, '[data-mobile-screen="active"]', 'pointerdown', 10, 400, 33)
      await movePointerSteps(eb.page, '[data-mobile-screen="active"]', 10, 400, 230, 400, 8, 12, 33)
      await emitPointer(eb.page, '[data-mobile-screen="active"]', 'pointerup', 230, 400, 33)
      await waitUntil(eb.page, () => ({ done: !document.querySelector('[data-req-scroll]') }), undefined, 1000)
      const returnedToList = (await eb.page.locator('[data-req-scroll]').count()) === 0
      await eb.ctx.close()

      // P01b: 底部悬浮胶囊滑块：逐帧真实弹簧验证（绝不提前取消瞬移，整改重点 #3）+ 中途反向点击 + 中途抓住横拖 + 拖动后独立轻点不被吞
      const tb = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await tb.page.goto(`${HUB}/all/`, { waitUntil: 'networkidle' })
      await tb.page.waitForTimeout(300)
      const barBox = await tb.page.locator('[data-mobile-tabbar] .grid').first().boundingBox()
      const knob0 = await readVisualBox(tb.page, '[data-tab-knob]')

      // 1) 逐帧采样 Tab 0 -> Tab 4 弹簧轨迹（必须存在 >= 4 个真正中间帧与运行中 WAAPI 动画）
      const tabSpring = await tb.page.evaluate(async () => {
        const knob = document.querySelector('[data-tab-knob]')
        const btn = document.querySelector('[data-mobile-tabbar] [data-tab="4"]')
        if (!knob || !(btn instanceof HTMLElement)) return { frames: [], maxAnims: 0 }
        const frames = []
        const t0 = performance.now()
        const readTx = () => {
          const cs = getComputedStyle(knob).transform
          if (!cs || cs === 'none') return 0
          try {
            return Math.round(new DOMMatrixReadOnly(cs).m41 * 10) / 10
          } catch {
            return 0
          }
        }
        const capture = () => {
          const ms = Math.round(performance.now() - t0)
          const r = knob.getBoundingClientRect()
          const anims = knob.getAnimations ? knob.getAnimations().filter((a) => a.playState === 'running').length : 0
          frames.push({ ms, left: Math.round(r.left * 10) / 10, tx: readTx(), anims })
        }
        capture()
        btn.click()
        await new Promise((resolve) => {
          const tick = () => {
            capture()
            if (performance.now() - t0 >= 460) resolve(true)
            else requestAnimationFrame(tick)
          }
          requestAnimationFrame(tick)
        })
        return {
          frames,
          maxAnims: frames.reduce((m, f) => Math.max(m, f.anims), 0),
        }
      })
      const startTx = tabSpring.frames[0]?.tx ?? 0
      const endTx = tabSpring.frames[tabSpring.frames.length - 1]?.tx ?? 0
      const tabMidFrames = tabSpring.frames.filter((f) => f.tx > startTx + 15 && f.tx < endTx - 15)
      const tabSettleFrame = tabSpring.frames.find((f) => f.ms > 0 && Math.abs(f.tx - endTx) <= 3)
      const tabSettleMs = tabSettleFrame?.ms ?? 0
      const tabTraceLine = tabSpring.frames
        .filter((_, idx) => idx % 2 === 0 || idx === tabSpring.frames.length - 1)
        .map((f) => `${f.ms}ms:left=${f.left}:tx=${f.tx}:anim=${f.anims}`)
        .join(' | ')
      results.metrics.tabSpring = {
        startTx,
        endTx,
        midFrameCount: tabMidFrames.length,
        maxAnims: tabSpring.maxAnims,
        settleMs: tabSettleMs,
        trace: tabTraceLine,
      }

      // 2) 中途点击反向打断：从 Tab 0 点 Tab 4，约 75ms 后仍在飞行中立刻点回 Tab 0
      await tb.page.locator('[data-mobile-tabbar] [data-tab="0"]').first().click()
      await tb.page.waitForTimeout(480)
      const tabReversal = await tb.page.evaluate(async () => {
        const knob = document.querySelector('[data-tab-knob]')
        const b4 = document.querySelector('[data-mobile-tabbar] [data-tab="4"]')
        const b0 = document.querySelector('[data-mobile-tabbar] [data-tab="0"]')
        if (!knob || !(b4 instanceof HTMLElement) || !(b0 instanceof HTMLElement)) return null
        const readTx = () => {
          const cs = getComputedStyle(knob).transform
          if (!cs || cs === 'none') return 0
          return Math.round(new DOMMatrixReadOnly(cs).m41 * 10) / 10
        }
        b4.click()
        await new Promise((r) => setTimeout(r, 75))
        const txAtReverse = readTx()
        const frames = []
        const t0 = performance.now()
        b0.click()
        await new Promise((resolve) => {
          const tick = () => {
            frames.push({ ms: Math.round(performance.now() - t0), tx: readTx() })
            if (performance.now() - t0 >= 460) resolve(true)
            else requestAnimationFrame(tick)
          }
          requestAnimationFrame(tick)
        })
        const finalTx = frames[frames.length - 1]?.tx ?? 999
        const returnMid = frames.filter((f) => f.tx > 15 && f.tx < txAtReverse - 15).length
        return { txAtReverse, finalTx, returnMid, path: location.pathname }
      })

      // 3) 真实中途抓住并拖动到「通讯」，再立刻独立轻点「需求」（确认不瞬移也不吞点击）
      await tb.page.locator('[data-mobile-tabbar] [data-tab="4"]').first().click()
      await tb.page.waitForTimeout(75)
      const knobMidFlight = await readVisualBox(tb.page, '[data-tab-knob]')
      let knobDragX = 0
      let tabAfterDrag = ''
      let tabAfterImmediateTap = ''
      if (barBox) {
        const y = barBox.y + barBox.height / 2
        const startX = barBox.x + barBox.width * 0.55
        const targetX = barBox.x + barBox.width * 0.5 // 中间第 3 格「通讯」
        await emitPointer(tb.page, '[data-mobile-tabbar] .grid', 'pointerdown', startX, y, 41)
        await movePointerSteps(tb.page, '[data-mobile-tabbar] .grid', startX, y, barBox.x + barBox.width * 0.3, y, 5, 12, 41)
        await movePointerSteps(tb.page, '[data-mobile-tabbar] .grid', barBox.x + barBox.width * 0.3, y, targetX, y, 5, 12, 41)
        const knobDuringDrag = await readVisualBox(tb.page, '[data-tab-knob]')
        knobDragX = knobDuringDrag?.tx ?? 0
        await shot(tb.page, 'p01-tabbar-knob-drag')
        await emitPointer(tb.page, '[data-mobile-tabbar] .grid', 'pointerup', targetX, y, 41)
        await tb.page.waitForTimeout(320)
        tabAfterDrag = new URL(tb.page.url()).pathname
        // 紧接着独立轻点「需求」（不能被时间窗误吞）
        await tb.page.locator('[data-mobile-tabbar] [data-tab="1"]').first().click()
        await tb.page.waitForTimeout(320)
        tabAfterImmediateTap = new URL(tb.page.url()).pathname
      }
      await tb.ctx.close()

      // P01c: MobileSheet 把手拖动真实位移 + 小幅下拉弹簧回弹 + 大幅下拉关闭
      const sh = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await sh.page.goto(`${HUB}/all/discuss/${seed?.discussion?.id}`, { waitUntil: 'networkidle' })
      await sh.page.waitForSelector('button[aria-label="参与者"]', { timeout: 6000 })
      await sh.page.locator('button[aria-label="参与者"]').first().click()
      await sh.page.waitForSelector('[data-mobile-sheet="open"]', { timeout: 4000 })
      await waitUntil(
        sh.page,
        () => {
          const el = document.querySelector('[data-mobile-sheet="open"]')
          if (!el) return { done: false }
          const cs = getComputedStyle(el)
          return { done: cs.transform === 'none' || Math.abs(new DOMMatrixReadOnly(cs.transform).m42) < 1 }
        },
        undefined,
        900,
      )
      const sheetOpenBox = await readVisualBox(sh.page, '[data-mobile-sheet="open"]')
      const handleBox = await sh.page.locator('[data-sheet-handle]').first().boundingBox()
      let sheetDraggedDelta = 0
      let sheetSprangBack = false
      let sheetClosedByDrag = false
      if (handleBox && sheetOpenBox) {
        const hx = handleBox.x + handleBox.width / 2
        const hy = handleBox.y + handleBox.height / 2
        await emitPointer(sh.page, '[data-sheet-handle]', 'pointerdown', hx, hy, 51)
        await movePointerSteps(sh.page, '[data-sheet-handle]', hx, hy, hx, hy + 52, 6, 14, 51)
        const sheetDragged = await readVisualBox(sh.page, '[data-mobile-sheet="open"]')
        sheetDraggedDelta = Math.round(((sheetDragged?.top ?? 0) - sheetOpenBox.top) * 10) / 10
        // 略停顿释放以测试小距离取消弹簧回弹（而非高速快甩关闭）
        await sh.page.waitForTimeout(110)
        await emitPointer(sh.page, '[data-sheet-handle]', 'pointerup', hx, hy + 52, 51)
        await waitUntil(
          sh.page,
          (origTop) => {
            const el = document.querySelector('[data-mobile-sheet="open"]')
            return { done: !!el && Math.abs(el.getBoundingClientRect().top - origTop) <= 2 }
          },
          sheetOpenBox.top,
          900,
        )
        const sheetAfterBounce = await readVisualBox(sh.page, '[data-mobile-sheet="open"]')
        sheetSprangBack = !!sheetAfterBounce && Math.abs(sheetAfterBounce.top - sheetOpenBox.top) <= 2
        // 再次下拉 150px 超过关闭阈值
        await emitPointer(sh.page, '[data-sheet-handle]', 'pointerdown', hx, hy, 52)
        await movePointerSteps(sh.page, '[data-sheet-handle]', hx, hy, hx, hy + 150, 7, 12, 52)
        await emitPointer(sh.page, '[data-sheet-handle]', 'pointerup', hx, hy + 150, 52)
        await waitUntil(sh.page, () => ({ done: !document.querySelector('[data-mobile-sheet]') }), undefined, 900)
        sheetClosedByDrag = (await sh.page.locator('[data-mobile-sheet]').count()) === 0
      }
      await sh.ctx.close()

      // P01d: MobilePager 连续相邻摘要胶囊（1:1 跟随 + 来回拖动绝不翻转到另一侧 + 达阈切换）
      const pg = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await pg.page.goto(`${HUB}/all/?a=r:${seed?.reqs?.review3 || 'R-3'}`, { waitUntil: 'networkidle' })
      await pg.page.waitForSelector('[data-page]', { timeout: 6000 })
      await pg.page.waitForTimeout(300)
      const pagerUrlBefore = pg.page.url()
      // 从右侧中间往左滑 45px（未达阈值），检查右侧胶囊出现且未 armed
      await emitPointer(pg.page, '[data-page]', 'pointerdown', 300, 320, 61)
      await movePointerSteps(pg.page, '[data-page]', 300, 320, 240, 320, 6, 12, 61)
      const pagerMid = await pg.page.evaluate(() => {
        const p = document.querySelector('[data-pager-preview]')
        return p ? { side: p.getAttribute('data-pager-preview'), armed: p.getAttribute('data-armed'), text: p.textContent?.trim() } : null
      })
      await shot(pg.page, 'p01-pager-preview-mid')
      // 按住不松往右反拉超过起点到 x=350：胶囊必须保持 right（绝不闪烁成 left！）
      await movePointerSteps(pg.page, '[data-page]', 240, 320, 350, 320, 6, 12, 61)
      const pagerReversed = await pg.page.evaluate(() => {
        const p = document.querySelector('[data-pager-preview]')
        return p ? { side: p.getAttribute('data-pager-preview'), armed: p.getAttribute('data-armed') } : null
      })
      // 继续按住再往左拖过阈值（x=130，pull >= 120px）：胶囊进入 armed=1，松手直接切换到下一条
      await movePointerSteps(pg.page, '[data-page]', 350, 320, 130, 320, 10, 12, 61)
      const pagerArmed = await pg.page.evaluate(() => {
        const p = document.querySelector('[data-pager-preview]')
        return p ? { side: p.getAttribute('data-pager-preview'), armed: p.getAttribute('data-armed') } : null
      })
      await shot(pg.page, 'p01-pager-preview-armed')
      await emitPointer(pg.page, '[data-page]', 'pointerup', 130, 320, 61)
      await pg.page.waitForTimeout(350)
      const pagerUrlAfter = pg.page.url()
      const pagerInertCount = await pg.page.evaluate(() => document.querySelectorAll('[data-page][inert]').length)
      await shot(pg.page, 'p01-pager-after-commit')
      await pg.ctx.close()

      // P01e: MobileSwipeRow 渐进露出 + 同一时间仅展开一条
      const sr = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await sr.page.goto(`${HUB}/all/`, { waitUntil: 'networkidle' })
      await sr.page.waitForSelector('[data-swipe-row]', { timeout: 6000 })
      await sr.page.waitForTimeout(300)
      const rowCount = await sr.page.locator('[data-swipe-row]').count()
      let row0OpenTx = 0
      let row1OpenTx = 0
      let row0ClosedByRow1 = false
      if (rowCount >= 2) {
        const swipeRowAt = async (idx, pid) => {
          const r = await sr.page.locator('[data-swipe-row]').nth(idx).boundingBox()
          if (!r) return 0
          const y = r.y + r.height / 2
          await sr.page.evaluate(
            ({ i, x0, x1, py, id }) => {
              const fg = document.querySelectorAll('[data-swipe-row]')[i]?.children[1]
              if (!fg) return
              fg.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, pointerId: id, pointerType: 'touch', isPrimary: true, clientX: x0, clientY: py, buttons: 1 }))
              for (let s = 1; s <= 8; s++) {
                const cx = x0 + ((x1 - x0) * s) / 8
                fg.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, cancelable: true, pointerId: id, pointerType: 'touch', isPrimary: true, clientX: cx, clientY: py, buttons: 1 }))
              }
              fg.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, cancelable: true, pointerId: id, pointerType: 'touch', isPrimary: true, clientX: x1, clientY: py, buttons: 0 }))
            },
            { i: idx, x0: r.x + r.width - 30, x1: r.x + r.width - 170, py: y, id: pid },
          )
          await sr.page.waitForTimeout(420)
          return sr.page.evaluate((i) => {
            const fg = document.querySelectorAll('[data-swipe-row]')[i]?.children[1]
            if (!fg) return 0
            const tr = getComputedStyle(fg).transform
            return tr && tr !== 'none' ? Math.round(new DOMMatrixReadOnly(tr).m41) : 0
          }, idx)
        }
        row0OpenTx = await swipeRowAt(0, 71)
        await shot(sr.page, 'p01-swipe-row-open')
        row1OpenTx = await swipeRowAt(1, 72)
        await sr.page.waitForTimeout(180)
        const row0AfterRow1 = await sr.page.evaluate(() => {
          const fg = document.querySelectorAll('[data-swipe-row]')[0]?.children[1]
          if (!fg) return 0
          const tr = getComputedStyle(fg).transform
          return tr && tr !== 'none' ? Math.round(new DOMMatrixReadOnly(tr).m41) : 0
        })
        row0ClosedByRow1 = Math.abs(row0AfterRow1) <= 2
      }
      await sr.ctx.close()

      const p01Pass =
        // Edge-back
        ebBefore?.animationName === 'none' &&
        (eb25?.left ?? 0) >= 65 &&
        (eb50?.left ?? 0) >= 150 &&
        (ebGrabMid?.left ?? 0) > 5 &&
        Math.abs(ebAfterCancel?.left ?? 99) <= 1 &&
        stillOnDetailAfterCancel &&
        returnedToList &&
        // TabBar knob（必须有真实中间帧、运行中 WAAPI 弹簧、真实中途反向与中途抓住）
        tabMidFrames.length >= 4 &&
        tabSpring.maxAnims >= 1 &&
        tabSettleMs >= 120 &&
        !!tabReversal &&
        tabReversal.txAtReverse > 25 &&
        tabReversal.txAtReverse < endTx - 25 &&
        tabReversal.returnMid >= 2 &&
        Math.abs(tabReversal.finalTx) <= 3 &&
        tabReversal.path === '/all/' &&
        (knobMidFlight?.tx ?? 0) > (knob0?.tx ?? 0) + 20 &&
        (knobMidFlight?.tx ?? 999) < endTx - 20 &&
        knobDragX > 60 &&
        tabAfterDrag === '/all/comms' &&
        tabAfterImmediateTap === '/all/requirements' &&
        // MobileSheet
        sheetDraggedDelta >= 35 &&
        sheetSprangBack &&
        sheetClosedByDrag &&
        // MobilePager
        pagerMid?.side === 'right' &&
        pagerMid?.armed === '0' &&
        pagerReversed?.side === 'right' &&
        pagerArmed?.side === 'right' &&
        pagerArmed?.armed === '1' &&
        pagerUrlAfter !== pagerUrlBefore &&
        pagerInertCount === 0 &&
        // MobileSwipeRow
        row0OpenTx <= -80 &&
        row1OpenTx <= -80 &&
        row0ClosedByRow1

      record('P01_gesture_visual_displacement_and_interruption', p01Pass, {
        edgeBack: {
          beforeAnim: ebBefore?.animationName,
          left25: eb25?.left,
          left50: eb50?.left,
          grabMidLeft: ebGrabMid?.left,
          afterCancelLeft: ebAfterCancel?.left,
          stillOnDetailAfterCancel,
          returnedToList,
        },
        tabBar: {
          knob0Tx: knob0?.tx,
          endTx,
          midFrameCount: tabMidFrames.length,
          maxAnims: tabSpring.maxAnims,
          settleMs: tabSettleMs,
          tabReversal,
          knobMidFlightTx: knobMidFlight?.tx,
          knobDragX,
          tabAfterDrag,
          tabAfterImmediateTap,
        },
        sheet: { sheetDraggedDelta, sheetSprangBack, sheetClosedByDrag },
        pager: { pagerMid, pagerReversed, pagerArmed, switched: pagerUrlAfter !== pagerUrlBefore, pagerInertCount },
        swipeRow: { rowCount, row0OpenTx, row1OpenTx, row0ClosedByRow1 },
      })

      // ========== P01f（按钮返回 / 浏览器后退 / 退场途中重开 / MobileSheet 关闭正文存续逐帧校验，整改重点 #2） ==========
      const ex = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      const samplePageExit = async (triggerFn, captureShotName = '') => {
        // 先启动页内 rAF 采集，再触发关闭动作，逐帧记录位置、正文长度、inert 与 WAAPI 状态
        const monitorP = ex.page.evaluate(async () => {
          const frames = []
          const t0 = performance.now()
          const sample = () => {
            const el =
              document.querySelector('[data-mobile-screen="leaving"]') ||
              document.querySelector('[data-mobile-screen="active"]')
            const ms = Math.round(performance.now() - t0)
            if (!el) {
              frames.push({ ms, mounted: false, x: 390, textLen: 0, inert: false, pe: '', anims: 0 })
              return
            }
            const r = el.getBoundingClientRect()
            const cs = getComputedStyle(el)
            const anims = el.getAnimations ? el.getAnimations().filter((a) => a.playState === 'running').length : 0
            frames.push({
              ms,
              mounted: true,
              state: el.getAttribute('data-mobile-screen'),
              x: Math.round(r.left * 10) / 10,
              textLen: (el.textContent || '').trim().length,
              inert: el.hasAttribute('inert'),
              pe: cs.pointerEvents,
              anims,
            })
          }
          sample()
          await new Promise((resolve) => {
            const tick = () => {
              sample()
              if (performance.now() - t0 >= 480) resolve(true)
              else requestAnimationFrame(tick)
            }
            requestAnimationFrame(tick)
          })
          const stillLeaving = document.querySelectorAll('[data-mobile-screen="leaving"]').length
          const scrim = document.querySelector('[data-mobile-shell] > .pointer-events-none')
          const scrimHidden = !scrim || getComputedStyle(scrim).visibility === 'hidden' || parseFloat(getComputedStyle(scrim).opacity || '0') < 0.02
          return { frames, stillLeaving, scrimHidden }
        })
        await ex.page.waitForTimeout(12)
        await triggerFn()
        if (captureShotName) {
          await ex.page.waitForTimeout(68)
          await shot(ex.page, captureShotName)
        }
        const res = await monitorP
        const mid = res.frames.filter((f) => f.mounted && f.state === 'leaving' && f.x > 18 && f.x < 372)
        const minMidTextLen = mid.length ? Math.min(...mid.map((f) => f.textLen)) : 0
        const maxAnims = res.frames.reduce((m, f) => Math.max(m, f.anims), 0)
        const allMidInert = mid.length > 0 && mid.every((f) => f.inert && f.pe === 'none')
        const trace = res.frames
          .filter((_, i) => i % 2 === 0 || i === res.frames.length - 1)
          .map((f) => `${f.ms}ms:${f.mounted ? `${f.state}@x=${f.x}:len=${f.textLen}:a=${f.anims}` : 'gone'}`)
          .join(' | ')
        return {
          startTextLen: res.frames[0]?.textLen ?? 0,
          midFrames: mid.length,
          minMidTextLen,
          maxAnims,
          allMidInert,
          cleanUnmount: res.stillLeaving === 0,
          scrimHidden: res.scrimHidden,
          trace,
        }
      }

      // 1) ReqPanel 按钮返回（逐帧留证 + 中段截图）
      await ex.page.goto(`${HUB}/all/requirements`, { waitUntil: 'networkidle' })
      await ex.page.waitForTimeout(260)
      await ex.page.locator('[role="tab"]', { hasText: '待开始' }).first().click()
      await ex.page.waitForTimeout(240)
      const r17Btn = ex.page.locator(`[data-req-code="${seed?.reqs?.deep17 || 'R-17'}"]`).first()
      await r17Btn.click()
      await ex.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await ex.page.waitForTimeout(320)
      const reqExit = await samplePageExit(
        () => ex.page.locator('[data-mobile-screen="active"] button[aria-label="返回"]').first().click(),
        'p01f-req-button-back-mid',
      )

      // 2) ApprovalPanel 按钮返回
      await ex.page.goto(`${HUB}/all/?a=r:${seed?.reqs?.review3 || 'R-3'}`, { waitUntil: 'networkidle' })
      await ex.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await ex.page.waitForTimeout(320)
      const apprExit = await samplePageExit(() =>
        ex.page.locator('[data-mobile-screen="active"] button[aria-label="返回"]').first().click(),
      )

      // 3) SessionPanel 按钮返回
      let sessExit = null
      if (seed?.sessions?.dev) {
        await ex.page.goto(`${HUB}/all/?s=${encodeURIComponent(seed.sessions.dev)}`, { waitUntil: 'networkidle' })
        await ex.page.waitForSelector('[data-session-panel] [data-timeline]', { timeout: 6000 })
        await ex.page.waitForTimeout(320)
        sessExit = await samplePageExit(() =>
          ex.page.locator('[data-mobile-screen="active"] button[aria-label="返回"]').first().click(),
        )
      }

      // 4) 浏览器原生后退（page.goBack）正文存续
      await ex.page.goto(`${HUB}/all/requirements`, { waitUntil: 'networkidle' })
      await ex.page.waitForTimeout(250)
      await ex.page.locator('[data-req-code]').first().click()
      await ex.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await ex.page.waitForTimeout(320)
      const goBackExit = await samplePageExit(() => ex.page.goBack())

      // 5) 退场途中重开（点击返回 70ms 后立刻重开另一需求，不能白屏、卡死或双层残留）
      await ex.page.waitForTimeout(160)
      const cards = ex.page.locator('[data-req-code]')
      const c0 = await cards.nth(0).getAttribute('data-req-code')
      const c1 = (await cards.count()) > 1 ? await cards.nth(1).getAttribute('data-req-code') : c0
      await cards.nth(0).click()
      await ex.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await ex.page.waitForTimeout(300)
      await ex.page.locator('[data-mobile-screen="active"] button[aria-label="返回"]').first().click()
      await ex.page.waitForTimeout(70)
      await ex.page.locator(`[data-req-code="${c1}"]`).first().click()
      await ex.page.waitForTimeout(380)
      const midReopen = await ex.page.evaluate(() => {
        const active = document.querySelector('[data-mobile-screen="active"]')
        const leaving = document.querySelectorAll('[data-mobile-screen="leaving"]').length
        return {
          hasActive: !!active,
          left: active ? Math.round(active.getBoundingClientRect().left) : 999,
          textLen: active ? (active.textContent || '').trim().length : 0,
          leaving,
          errors: window.__ksProbe.getErrors(),
        }
      })

      // 6) 举一反三：MobileSheet 按钮关闭退场期间正文存续
      let sheetExit = null
      if (seed?.discussion?.id) {
        await ex.page.goto(`${HUB}/all/discuss/${seed.discussion.id}`, { waitUntil: 'networkidle' })
        await ex.page.waitForSelector('button[aria-label="参与者"]', { timeout: 6000 })
        await ex.page.locator('button[aria-label="参与者"]').first().click()
        await ex.page.waitForSelector('[data-mobile-sheet="open"]', { timeout: 4000 })
        await ex.page.waitForTimeout(320)
        const shMonP = ex.page.evaluate(async () => {
          const frames = []
          const t0 = performance.now()
          const sample = () => {
            const el = document.querySelector('[data-mobile-sheet]')
            const ms = Math.round(performance.now() - t0)
            if (!el) {
              frames.push({ ms, mounted: false, y: 999, textLen: 0 })
              return
            }
            frames.push({
              ms,
              mounted: true,
              state: el.getAttribute('data-mobile-sheet'),
              y: Math.round(el.getBoundingClientRect().top),
              textLen: (el.textContent || '').trim().length,
            })
          }
          sample()
          await new Promise((resolve) => {
            const tick = () => {
              sample()
              if (performance.now() - t0 >= 320) resolve(true)
              else requestAnimationFrame(tick)
            }
            requestAnimationFrame(tick)
          })
          return { frames, remaining: document.querySelectorAll('[data-mobile-sheet]').length }
        })
        await ex.page.waitForTimeout(12)
        await ex.page.keyboard.press('Escape')
        const shRes = await shMonP
        const shMid = shRes.frames.filter((f) => f.mounted && f.state === 'leaving')
        sheetExit = {
          midFrames: shMid.length,
          minMidTextLen: shMid.length ? Math.min(...shMid.map((f) => f.textLen)) : 0,
          cleanUnmount: shRes.remaining === 0,
        }
      }
      await ex.ctx.close()

      const checkExitOk = (x, minText = 60) =>
        !!x && x.midFrames >= 2 && x.minMidTextLen >= minText && x.allMidInert && x.maxAnims >= 1 && x.cleanUnmount && x.scrimHidden
      const p01fPass =
        checkExitOk(reqExit, 80) &&
        checkExitOk(apprExit, 60) &&
        (!sessExit || checkExitOk(sessExit, 40)) &&
        checkExitOk(goBackExit, 80) &&
        midReopen.hasActive &&
        Math.abs(midReopen.left) <= 2 &&
        midReopen.textLen >= 80 &&
        midReopen.leaving === 0 &&
        midReopen.errors.length === 0 &&
        (!sheetExit || (sheetExit.midFrames >= 1 && sheetExit.minMidTextLen >= 10 && sheetExit.cleanUnmount))

      record('P01f_exit_content_persistence_and_reopen', p01fPass, {
        reqExit,
        apprExit,
        sessExit,
        goBackExit,
        midReopen,
        sheetExit,
      })
      results.metrics.exitTraces = {
        tabSpring: tabTraceLine,
        reqExit: reqExit.trace,
        apprExit: apprExit.trace,
        sessExit: sessExit?.trace || '',
        goBackExit: goBackExit.trace,
      }
      writeFileSync(
        join(OUT_DIR, `${MODE}-${browserKind}-traces.txt`),
        [
          `=== ${browserKind.toUpperCase()} FRAME-BY-FRAME TRACES ===`,
          `[TabBar 0->4 Spring] midFrames=${tabMidFrames.length} maxAnims=${tabSpring.maxAnims} settleMs=${tabSettleMs}`,
          tabTraceLine,
          '',
          `[ReqPanel Button-Back] midFrames=${reqExit.midFrames} minMidTextLen=${reqExit.minMidTextLen} inert=${reqExit.allMidInert} clean=${reqExit.cleanUnmount}`,
          reqExit.trace,
          '',
          `[ApprovalPanel Button-Back] midFrames=${apprExit.midFrames} minMidTextLen=${apprExit.minMidTextLen} inert=${apprExit.allMidInert}`,
          apprExit.trace,
          '',
          `[SessionPanel Button-Back] midFrames=${sessExit?.midFrames ?? 0} minMidTextLen=${sessExit?.minMidTextLen ?? 0}`,
          sessExit?.trace || '(skipped)',
          '',
          `[ReqPanel Browser Back] midFrames=${goBackExit.midFrames} minMidTextLen=${goBackExit.minMidTextLen}`,
          goBackExit.trace,
          '',
        ].join('\n'),
      )
    }

    // ========== P02（跨入口/跨状态锚点唯一归属与状态恢复，任务书第七节 #6 & 3.3） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(HUB + '/all/requirements', { waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      await page.locator('[role="tab"]', { hasText: '进行中' }).first().click()
      await page.waitForTimeout(260)
      const beforeScroll = await page.evaluate(() => {
        const sc = document.querySelector('[data-mobile-content]')
        if (sc) {
          sc.scrollTop = Math.min(340, Math.max(0, sc.scrollHeight - sc.clientHeight))
          sc.dispatchEvent(new Event('scroll'))
        }
        return Math.round(sc?.scrollTop ?? 0)
      })
      await page.waitForTimeout(220)
      // 切到「待开始」，应从顶开始且不能覆盖「进行中」锚点
      await page.locator('[role="tab"]', { hasText: '待开始' }).first().click()
      await page.waitForTimeout(260)
      const readyScroll = await page.evaluate(() => Math.round(document.querySelector('[data-mobile-content]')?.scrollTop ?? 999))
      // 切回「进行中」，应精确恢复原位置
      await page.locator('[role="tab"]', { hasText: '进行中' }).first().click()
      await page.waitForTimeout(320)
      const restoredInProgScroll = await page.evaluate(() => Math.round(document.querySelector('[data-mobile-content]')?.scrollTop ?? 0))
      const inProgDrift = Math.abs(restoredInProgScroll - beforeScroll)

      // 选「待验收」-> 切底栏「更多」-> 切回「需求」-> 必须保持「待验收」选中
      await page.locator('[role="tab"]', { hasText: '待验收' }).first().click()
      await page.waitForTimeout(240)
      await page.locator('[data-mobile-tabbar] a', { hasText: '更多' }).first().click()
      await page.waitForTimeout(260)
      await page.locator('[data-mobile-tabbar] a', { hasText: '需求' }).first().click()
      await page.waitForTimeout(300)
      const selectedTabAfterReturn = await page.evaluate(() => {
        const sel = document.querySelector('[role="tab"][aria-selected="true"]')
        return sel?.textContent?.trim() ?? ''
      })
      record(
        'P02_cross_tab_and_status_anchor_restore',
        beforeScroll > 100 && readyScroll <= 4 && inProgDrift <= 4 && selectedTabAfterReturn.includes('待验收'),
        { beforeScroll, readyScroll, restoredInProgScroll, inProgDrift, selectedTabAfterReturn },
      )
      await ctx.close()
    }

    // ========== P04（动态分包真实失败与缓存穿透原地重试恢复，任务书第七节 #8 & 3.7） ==========
    {
      const { ctx, page } = await loginContext(browser, {
        viewport: { width: 390, height: 844 },
        hasTouch: true,
        serviceWorkers: 'block',
      })
      let failChunk = true
      const reqUrls = []
      await ctx.route('**/assets/Requirements-*.js*', async (route) => {
        reqUrls.push(route.request().url())
        if (failChunk) await route.abort('failed')
        else await route.continue()
      })
      await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
      await page.waitForTimeout(250)
      await page.locator('[data-mobile-tabbar] a', { hasText: '需求' }).first().click()
      await page.waitForSelector('[role="alert"]', { timeout: 6000 })
      const reqsBeforeRetry = reqUrls.length
      const alertVisible = (await page.locator('[role="alert"]').count()) > 0
      failChunk = false
      await page.locator('[role="alert"] button', { hasText: '重试' }).first().click()
      await page.waitForSelector('[data-req-code]', { timeout: 6000 })
      const reqsAfterRetry = reqUrls.length
      const hasRetryQuery = reqUrls.some((u) => u.includes('retry='))
      const recoveredReqs = (await page.locator('[data-req-code]').count()) > 0
      record(
        'P04_dynamic_chunk_failure_and_retry',
        alertVisible && reqsAfterRetry > reqsBeforeRetry && hasRetryQuery && recoveredReqs,
        { alertVisible, reqsBeforeRetry, reqsAfterRetry, hasRetryQuery, recoveredReqs, reqUrls },
      )
      await ctx.close()
    }

    // ========== V09（固定 5 入口导航、子页记忆、重选回顶） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      const navChecks = []
      const expected = [
        ['需求', '/all/requirements'],
        ['通讯', '/all/comms'],
        ['分享', '/all/shares'],
        ['更多', '/all/more'],
        ['工作台', '/all/'],
      ]
      for (const [label, wantPath] of expected) {
        const link = page.locator('[data-mobile-tabbar] a', { hasText: label }).first()
        if (await link.count()) {
          await link.click()
          await page.waitForTimeout(300)
          const p = new URL(page.url()).pathname
          const sx = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
          navChecks.push({ label, wantPath, gotPath: p, match: p === wantPath, overflowX: sx })
        }
      }
      await page.locator('[data-mobile-tabbar] a', { hasText: '需求' }).first().click()
      await page.waitForTimeout(300)
      await page.evaluate(() => {
        const sc = document.querySelector('[data-mobile-content]')
        if (sc) sc.scrollTop = 300
      })
      await page.locator('[data-mobile-tabbar] a', { hasText: '需求' }).first().click()
      await page.waitForTimeout(400)
      const scrolledBackTop = await page.evaluate(() => Math.round(document.querySelector('[data-mobile-content]')?.scrollTop ?? 999))
      await page.locator('[data-mobile-tabbar] a', { hasText: '更多' }).first().click()
      await page.waitForTimeout(250)
      await shot(page, 'more-390x844')
      const usageLink = page.locator('[data-mobile-content] a', { hasText: '用量' }).first()
      let subRouteRecalled = false
      let reselectRootOk = false
      if (await usageLink.count()) {
        await usageLink.click()
        await page.waitForTimeout(300)
        await page.locator('[data-mobile-tabbar] a', { hasText: '工作台' }).first().click()
        await page.waitForTimeout(250)
        await page.locator('[data-mobile-tabbar] a', { hasText: '更多' }).first().click()
        await page.waitForTimeout(250)
        subRouteRecalled = new URL(page.url()).pathname === '/all/usage'
        await page.locator('[data-mobile-tabbar] a', { hasText: '更多' }).first().click()
        await page.waitForTimeout(250)
        reselectRootOk = new URL(page.url()).pathname === '/all/more'
      }
      const v09Pass =
        navChecks.length === 5 &&
        navChecks.every((x) => x.match && x.overflowX <= 1) &&
        scrolledBackTop <= 5 &&
        subRouteRecalled &&
        reselectRootOk
      record('V09_five_tabs_memory_and_reselect', v09Pass, { navChecks, scrolledBackTop, subRouteRecalled, reselectRootOk })
      await ctx.close()
    }

    // ========== V10（断线与突发唤醒事件去重，无请求风暴） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
      await page.waitForTimeout(400)
      let streamCount = 0
      page.on('request', (r) => {
        if (new URL(r.url()).pathname === '/api/stream') streamCount++
      })
      await page.evaluate(() => {
        window.dispatchEvent(new Event('online'))
        window.dispatchEvent(new Event('pageshow'))
        document.dispatchEvent(new Event('visibilitychange'))
        window.dispatchEvent(new Event('online'))
      })
      await page.waitForTimeout(1200)
      record('V10_wake_dedup_single_reconnect', streamCount <= 1, { streamReconnectsInBurst: streamCount })
      await ctx.close()
    }

    // ========== V11（已登录后 /api/auth/status 临时 503 不卸载工作区；恢复 200 后正常） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true, serviceWorkers: 'block' })
      const req1 = seed?.reqs?.first || 'R-1'
      let failAuth = false
      let auth503Hits = 0
      await ctx.route('**/api/auth/status', async (route) => {
        if (failAuth) {
          auth503Hits++
          await route.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ detail: 'service unavailable' }) })
        } else {
          await route.continue()
        }
      })
      await page.goto(`${HUB}/all/requirements?r=${req1}`, { waitUntil: 'networkidle' })
      await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await setTextareaValue(page, '[data-composer] textarea', '503期间不能丢失的草稿')
      failAuth = true
      for (let attempt = 0; attempt < 2 && auth503Hits === 0; attempt++) {
        await page.waitForTimeout(attempt === 0 ? 400 : 1700)
        await page.evaluate(() => window.dispatchEvent(new Event('online')))
        await page.waitForTimeout(1600)
      }
      const stillShowsDetail = (await page.locator('[data-req-scroll]').count()) > 0
      const draftIntact = await page.evaluate(() => {
        const ta = [...document.querySelectorAll('[data-composer] textarea')].find((el) => !el.closest('[inert]'))
        return ta?.value === '503期间不能丢失的草稿'
      })
      await shot(page, 'auth-503-resilience')
      failAuth = false
      await page.waitForTimeout(1600)
      await page.evaluate(() => window.__ksProbe.resetVV())
      await page.evaluate(() => window.dispatchEvent(new Event('online')))
      await page.waitForTimeout(800)
      const recovered = (await page.locator('[data-req-scroll]').count()) > 0
      record('V11_auth_503_keeps_workspace', auth503Hits > 0 && stillShowsDetail && draftIntact && recovered, {
        auth503Hits,
        stillShowsDetail,
        draftIntact,
        recovered,
      })
      await ctx.close()
    }

    // ========== V12（启用真实 Service Worker：注册/控制页面/旧缓存清理/断网离线兜底/缓存隐私隔离/网络恢复，任务书第七节 #9） ==========
    {
      const { ctx, page } = await loginContext(browser, {
        viewport: { width: 390, height: 844 },
        hasTouch: true,
        serviceWorkers: 'allow',
      })
      const mResp = await page.request.get(HUB + '/manifest.webmanifest')
      const oResp = await page.request.get(HUB + '/offline.html')
      const sResp = await page.request.get(HUB + '/sw.js')
      const manifest = mResp.ok() ? await mResp.json() : null
      const swText = await sResp.text()
      const offText = await oResp.text()

      await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
      // 写入一个旧版本缓存名以验证 SW activate / 版本切换清理逻辑，并等待 SW 就绪与接管页面
      const swInfo = await page.evaluate(async () => {
        if (!('serviceWorker' in navigator)) return { supported: false }
        await caches.open('ks-assets-v0-legacy')
        const reg = await navigator.serviceWorker.ready
        return {
          supported: true,
          activeState: reg.active?.state ?? null,
          controlledBeforeReload: !!navigator.serviceWorker.controller,
        }
      })
      await page.reload({ waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      const swAfterReload = await page.evaluate(async () => {
        const keys = await caches.keys()
        const leakedPrivate = []
        for (const k of keys) {
          const c = await caches.open(k)
          const reqs = await c.keys()
          for (const r of reqs) {
            const p = new URL(r.url).pathname
            if (p.startsWith('/api/') || p === '/s' || p.startsWith('/s/')) leakedPrivate.push(p)
          }
        }
        return {
          controlled: !!navigator.serviceWorker.controller,
          cacheNames: keys,
          hasPublicV1: keys.includes('ks-public-v1'),
          leakedPrivate,
        }
      })

      // 真实断网导航 -> 命中离线兜底页 -> 恢复联网 -> 应用恢复
      await ctx.setOffline(true)
      let offlineFallbackRendered = false
      let offlineTitle = ''
      try {
        await page.goto(HUB + '/all/requirements', { waitUntil: 'domcontentloaded', timeout: 8000 })
        await page.waitForTimeout(250)
        const bodyText = await page.evaluate(() => document.body?.innerText || '')
        offlineTitle = await page.title()
        offlineFallbackRendered = bodyText.includes('当前无法连接纸鸢')
        await shot(page, 'v12-offline-fallback')
      } catch {
        offlineFallbackRendered = false
      }
      await ctx.setOffline(false)
      await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      const onlineRecovered = (await page.locator('[data-mobile-tabbar]').count()) > 0

      // 触发一次真实新版本 SW 注册更新并等待新 worker 真正 activated，验证 activate 事件清理旧缓存 ks-assets-v0-legacy
      const cachePurgedOnActivate = await page.evaluate(async () => {
        try {
          const reg = await navigator.serviceWorker.register('/sw.js?v=test-upgrade')
          const worker = reg.installing || reg.waiting || reg.active
          if (worker && worker.state !== 'activated') {
            await new Promise((resolve) => {
              const timer = setTimeout(resolve, 2500)
              worker.addEventListener('statechange', () => {
                if (worker.state === 'activated') {
                  clearTimeout(timer)
                  resolve(true)
                }
              })
            })
          }
          await new Promise((r) => setTimeout(r, 200))
          const keys = await caches.keys()
          return !keys.includes('ks-assets-v0-legacy')
        } catch {
          return false
        }
      })

      const v12Pass =
        mResp.ok() &&
        oResp.ok() &&
        sResp.ok() &&
        manifest?.display === 'standalone' &&
        offText.includes('当前无法连接纸鸢') &&
        swText.includes('ks-public-v1') &&
        swInfo.supported &&
        swAfterReload.controlled &&
        swAfterReload.hasPublicV1 &&
        swAfterReload.leakedPrivate.length === 0 &&
        offlineFallbackRendered &&
        onlineRecovered &&
        cachePurgedOnActivate

      record('V12_pwa_sw_real_offline_and_recovery', v12Pass, {
        manifestDisplay: manifest?.display,
        swInfo,
        swAfterReload,
        offlineFallbackRendered,
        offlineTitle,
        onlineRecovered,
        cachePurgedOnActivate,
      })
      await ctx.close()
    }

    // ========== V13（访客页隔离、密码校验与访客键盘可见） ==========
    if (seed?.shares?.guestToken && seed?.shares?.guestPwdToken) {
      const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 1, hasTouch: true })
      await ctx.addInitScript(INIT_SCRIPT)
      const page = await ctx.newPage()
      const ownerApiCalls = []
      page.on('request', (r) => {
        const p = new URL(r.url()).pathname
        if (p.startsWith('/api/') && !p.startsWith('/api/share/') && !p.startsWith('/api/accel/')) ownerApiCalls.push(p)
      })
      await page.goto(`${HUB}/s/${seed.shares.guestToken}`, { waitUntil: 'networkidle' })
      await page.waitForTimeout(350)
      await shot(page, 'guest-overview-390x844')
      const firstReqLink = page.locator(`main a[href*="/s/${seed.shares.guestToken}/r/"]`).first()
      let guestKbOk = true
      if (await firstReqLink.count()) {
        await firstReqLink.click()
        await page.waitForTimeout(350)
        if ((await page.locator('[data-guest-compose] textarea').count()) > 0) {
          const gKb = await runKeyboardCycle(page, {
            inputSelector: '[data-guest-compose] textarea',
            headerSelector: 'header',
            composerSelector: '[data-guest-compose]',
            cycles: 4,
          })
          guestKbOk = gKb.visibleInAllOpenFrames
          await page.evaluate(() => window.__ksProbe.resetVV())
        }
      }
      await page.goto(`${HUB}/s/${seed.shares.guestPwdToken}`, { waitUntil: 'networkidle' })
      await page.waitForTimeout(300)
      const hasPwdInput = (await page.locator('input[type="password"]').count()) > 0
      if (hasPwdInput) {
        await page.locator('input[type="password"]').fill(seed.shares.guestPwd)
        await page.locator('button[type="submit"]').click()
        await page.waitForTimeout(600)
      }
      const unlocked = (await page.locator('input[type="password"]').count()) === 0
      record('V13_guest_isolation_password_and_kb', ownerApiCalls.length === 0 && hasPwdInput && unlocked && guestKbOk, {
        ownerApiCalls,
        hasPwdInput,
        unlocked,
        guestKbOk,
      })
      await ctx.close()
    }

    // ========== V15（多尺寸/iPhone 横屏保留 MobileShell/临界断点/暗色主题/减少动态效果） ==========
    {
      const { ctx, page } = await loginContext(browser, { viewport: { width: 375, height: 667 }, hasTouch: true })
      const viewports = [
        ['375x667', 375, 667, true],
        ['430x932', 430, 932, true],
        // 第 3.4 节：iPhone 横屏（width <= 1023 && stableLayoutHeight <= 500）保留 MobileShell，不断焦不切走
        ['844x390', 844, 390, true],
        ['767x844', 767, 844, true],
        ['768x1024', 768, 1024, false],
      ]
      const vpChecks = []
      await page.goto(HUB + '/all/requirements', { waitUntil: 'networkidle' })
      for (const [label, width, height, expectMobile] of viewports) {
        await page.setViewportSize({ width, height })
        await page.waitForTimeout(220)
        const st = await page.evaluate(() => ({
          overflowX: document.documentElement.scrollWidth - window.innerWidth,
          hasMobileShell: !!document.querySelector('[data-mobile-shell]'),
          hasMobileAppAttr: document.documentElement.dataset.mobileApp === '1',
        }))
        vpChecks.push({ label, expectMobile, ...st, ok: st.overflowX <= 1 && st.hasMobileShell === expectMobile && st.hasMobileAppAttr === expectMobile })
        if (label === '375x667') await shot(page, 'narrow-375x667')
      }
      await page.setViewportSize({ width: 390, height: 844 })
      await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
      await page.evaluate(() => document.documentElement.classList.add('dark'))
      await page.waitForTimeout(200)
      const darkOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      await shot(page, 'dark-390x844')
      const v15Pass = vpChecks.every((x) => x.ok) && darkOverflow <= 1
      record('V15_viewports_breakpoint_dark_and_reduced_motion', v15Pass, { vpChecks, darkOverflow })
      await ctx.close()
    }

    // ========== V16（iPad 820x1180 + Android resizes-content 零双重补偿 + 桌面 1440x900 全回归） ==========
    {
      const ipad = await loginContext(browser, { viewport: { width: 820, height: 1180 }, hasTouch: true })
      await ipad.page.goto(`${HUB}/all/requirements?r=${seed?.reqs?.first || 'R-1'}`, { waitUntil: 'networkidle' })
      await ipad.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await ipad.page.waitForTimeout(250)
      const ipadCheck = await ipad.page.evaluate(() => ({
        hasSidebar: !!document.querySelector('aside.side-paper'),
        hasMobileShell: !!document.querySelector('[data-mobile-shell]'),
        overflowX: document.documentElement.scrollWidth - window.innerWidth,
      }))
      await shot(ipad.page, 'ipad-820x1180')
      await ipad.ctx.close()

      const android = await loginContext(browser, { viewport: { width: 390, height: 844 }, hasTouch: true })
      await android.page.goto(`${HUB}/all/requirements?r=${seed?.reqs?.deep17 || 'R-17'}`, { waitUntil: 'networkidle' })
      await android.page.waitForSelector('[data-composer] textarea', { timeout: 6000 })
      await android.page.locator('[data-composer] textarea').first().focus()
      await android.page.setViewportSize({ width: 390, height: 480 })
      await android.page.waitForTimeout(150)
      const androidCheck = await android.page.evaluate(() => {
        const kbInset = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--mv-kb-inset')) || 0
        const cmp = document.querySelector('[data-composer]')?.getBoundingClientRect()
        return { kbInset, cmpBottom: cmp ? Math.round(cmp.bottom) : 0, innerHeight: window.innerHeight }
      })
      const androidOk = androidCheck.kbInset === 0 && androidCheck.cmpBottom > 0 && androidCheck.cmpBottom <= androidCheck.innerHeight + 2
      await android.ctx.close()

      const desk = await loginContext(browser, { viewport: { width: 1440, height: 900 }, hasTouch: false })
      await desk.page.goto(`${HUB}/all/requirements?r=${seed?.reqs?.first || 'R-1'}`, { waitUntil: 'networkidle' })
      await desk.page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
      await desk.page.waitForTimeout(300)
      const deskCheck = await desk.page.evaluate(() => ({
        hasSidebar: !!document.querySelector('aside.side-paper'),
        hasResizeHandle: !!document.querySelector('[data-resize-handle]'),
        hasMobileShell: !!document.querySelector('[data-mobile-shell]'),
        hasMobileAppAttr: document.documentElement.dataset.mobileApp === '1',
        overflowX: document.documentElement.scrollWidth - window.innerWidth,
      }))
      await shot(desk.page, 'desktop-1440x900')
      await desk.ctx.close()

      record(
        'V16_ipad_android_and_desktop_regression',
        ipadCheck.hasSidebar &&
          !ipadCheck.hasMobileShell &&
          ipadCheck.overflowX <= 1 &&
          androidOk &&
          deskCheck.hasSidebar &&
          deskCheck.hasResizeHandle &&
          !deskCheck.hasMobileShell &&
          !deskCheck.hasMobileAppAttr &&
          deskCheck.overflowX <= 1,
        { ipadCheck, androidCheck, deskCheck },
      )
    }

    // ========== 动态证据录屏（Chromium，deviceScaleFactor=1，遵循 docs/principles.md #6） ==========
    if (RECORD_VIDEO && browserKind === 'chromium') {
      const videoFile = await recordDemoVideo(browser)
      results.metrics.demoVideo = videoFile
      console.log(`[${browserKind}][${MODE}] VIDEO recorded -> ${videoFile}`)
    }
  } finally {
    await browser.close()
  }

  return results
}

// 连续中间帧键盘几何检查（正反向 844↔480，重点识别 745→744 临界点零跳变，3.1 专项回归）
async function runContinuousKeyboardCheck(page, { inputSelector, composerSelector }) {
  await page.waitForSelector(inputSelector, { timeout: 6000 })
  await page.evaluate((sel) => {
    const el = [...document.querySelectorAll(sel)].find((n) => !n.closest('[inert]'))
    if (el instanceof HTMLElement) el.focus()
  }, inputSelector)

  const sampleHeights = async (seq) => {
    const frames = []
    for (const h of seq) {
      await page.evaluate((vh) => window.__ksProbe.setVV({ height: vh, offsetTop: 0 }, ['resize']), h)
      await page.waitForTimeout(24)
      const st = await page.evaluate((cmpSel) => {
        const shell = document.querySelector('[data-mobile-shell]')
        const cmp = [...document.querySelectorAll(cmpSel)].find((n) => !n.closest('[inert]'))
        return {
          shellH: shell ? Math.round(shell.getBoundingClientRect().height) : 0,
          cmpBottom: cmp ? Math.round(cmp.getBoundingClientRect().bottom) : 0,
        }
      }, composerSelector)
      frames.push({ vvH: h, ...st })
    }
    let maxJumpVsVV = 0
    for (let i = 1; i < frames.length; i++) {
      const dv = Math.abs(frames[i].vvH - frames[i - 1].vvH)
      const ds = Math.abs(frames[i].shellH - frames[i - 1].shellH)
      maxJumpVsVV = Math.max(maxJumpVsVV, Math.abs(ds - dv))
    }
    return { frames, maxJumpVsVV }
  }

  const openSeq = await sampleHeights([844, 810, 770, 745, 744, 720, 650, 480])
  const closeSeq = await sampleHeights([480, 560, 650, 720, 744, 745, 770, 810, 844])
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    window.__ksProbe.resetVV()
  })
  await page.waitForTimeout(80)
  const allFramesVisible = [...openSeq.frames, ...closeSeq.frames].every((f) => f.cmpBottom > 0 && f.cmpBottom <= f.vvH + 2)
  return {
    maxOpenJumpPx: openSeq.maxJumpVsVV,
    maxCloseJumpPx: closeSeq.maxJumpVsVV,
    allFramesVisible,
    openFrames: openSeq.frames,
    closeFrames: closeSeq.frames,
  }
}

async function runKeyboardCycle(page, { inputSelector, headerSelector, composerSelector, cycles }) {
  await page.evaluate(() => window.__ksProbe.clearWindowScrollCalls())
  await page.waitForSelector(inputSelector, { timeout: 6000 })

  const focusInput = () =>
    page.evaluate((sel) => {
      const list = [...document.querySelectorAll(sel)].filter((el) => !el.closest('[inert]'))
      const el = list[0]
      if (el instanceof HTMLElement) el.focus()
      return !!el
    }, inputSelector)

  const measure = async () =>
    page.evaluate(
      ({ inputSel, headerSel, composerSel }) => {
        const pick = (sel) => [...document.querySelectorAll(sel)].filter((el) => !el.closest('[inert]'))[0] || null
        const inp = pick(inputSel)
        const hdr = pick(headerSel)
        const cmp = pick(composerSel)
        const vv = window.visualViewport
        return {
          vvH: Math.round(vv?.height ?? window.innerHeight),
          vvTop: Math.round(vv?.offsetTop ?? 0),
          inpRect: inp ? { top: Math.round(inp.getBoundingClientRect().top), bottom: Math.round(inp.getBoundingClientRect().bottom) } : null,
          hdrRect: hdr ? { top: Math.round(hdr.getBoundingClientRect().top), bottom: Math.round(hdr.getBoundingClientRect().bottom) } : null,
          cmpRect: cmp ? { top: Math.round(cmp.getBoundingClientRect().top), bottom: Math.round(cmp.getBoundingClientRect().bottom) } : null,
          docScrollY: Math.round(window.scrollY),
        }
      },
      { inputSel: inputSelector, headerSel: headerSelector, composerSel: composerSelector },
    )

  const initial = await measure()
  const samples = []
  let visibleInAllOpenFrames = true
  let headerStable = true

  const offsets = [0, 120, 364, 0]
  for (let i = 0; i < cycles; i++) {
    const offTop = offsets[i % offsets.length]
    const reverse = i % 3 === 1
    if (!reverse) {
      await focusInput()
      await page.evaluate((top) => window.__ksProbe.setVV({ height: 480, offsetTop: top }, ['resize', 'scroll']), offTop)
    } else {
      await page.evaluate((top) => window.__ksProbe.setVV({ height: 480, offsetTop: top }, ['resize', 'scroll']), offTop)
      await focusInput()
    }
    await page.waitForTimeout(40)
    const openState = await measure()
    const visTop = openState.vvTop
    const visBottom = openState.vvTop + openState.vvH
    const inputVisible = !!openState.inpRect && openState.inpRect.top >= visTop - 2 && openState.inpRect.bottom <= visBottom + 4
    const hdrOk = !openState.hdrRect || (openState.hdrRect.top >= visTop - 2 && openState.hdrRect.top <= visTop + 28)
    if (!inputVisible) visibleInAllOpenFrames = false
    if (!hdrOk) headerStable = false
    if (i < 4 || !inputVisible) samples.push({ cycle: i, offTop, reverse, ...openState, inputVisible, hdrOk })

    if (i < cycles - 1) {
      await page.evaluate(() => {
        if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
        window.__ksProbe.resetVV()
      })
      await page.waitForTimeout(40)
    }
  }

  const lastOpen = await measure()
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    window.__ksProbe.resetVV()
  })
  await page.waitForTimeout(70)
  const afterClose = await measure()
  await focusInput()
  await page.evaluate(() => window.__ksProbe.setVV({ height: 480, offsetTop: 0 }, ['resize', 'scroll']))
  await page.waitForTimeout(60)

  const windowScrollCalls = await page.evaluate(() => window.__ksProbe.getWindowScrollCalls().length)
  const finalDriftPx =
    initial.inpRect && afterClose.inpRect
      ? Math.max(Math.abs(afterClose.inpRect.bottom - initial.inpRect.bottom), Math.abs(afterClose.docScrollY - initial.docScrollY))
      : 0

  return {
    cycles,
    initial,
    lastOpen,
    afterClose,
    visibleInAllOpenFrames,
    headerStable,
    windowScrollCalls,
    finalDriftPx,
    samples,
  }
}

// 录制核心精修交互动态演示视频（deviceScaleFactor=1，遵循 docs/principles.md #6）
async function recordDemoVideo(browser) {
  const ctx = await browser.newContext({
    viewport: { width: 390, height: 844 },
    deviceScaleFactor: 1,
    hasTouch: true,
    recordVideo: { dir: OUT_DIR, size: { width: 390, height: 844 } },
  })
  await ctx.addInitScript(INIT_SCRIPT)
  await ctx.addInitScript(STANDALONE_INIT)
  const page = await ctx.newPage()
  await page.request.post(HUB + '/api/auth/login', { data: { password: PASSWORD } })

  // 1) 工作台卡片左滑渐进露出快捷操作 + 弹簧收起
  await page.goto(HUB + '/all/', { waitUntil: 'networkidle' })
  await page.waitForTimeout(500)
  const rowBox = await page.locator('[data-swipe-row]').first().boundingBox()
  if (rowBox) {
    const y = rowBox.y + rowBox.height / 2
    await emitPointer(page, '[data-swipe-row] > :nth-child(2)', 'pointerdown', rowBox.x + rowBox.width - 25, y, 81)
    await movePointerSteps(page, '[data-swipe-row] > :nth-child(2)', rowBox.x + rowBox.width - 25, y, rowBox.x + rowBox.width - 170, y, 12, 22, 81)
    await emitPointer(page, '[data-swipe-row] > :nth-child(2)', 'pointerup', rowBox.x + rowBox.width - 170, y, 81)
    await page.waitForTimeout(600)
    // 点回卡片收起
    await page.locator('[data-swipe-row]').first().click({ position: { x: 40, y: 24 } })
    await page.waitForTimeout(450)
  }

  // 2) 底部悬浮毛玻璃胶囊滑块：真实物理弹簧点击跨 5 格 + 中途反向 + 跟手拖动
  await page.locator('[data-mobile-tabbar] [data-tab="4"]').first().click()
  await page.waitForTimeout(480)
  await page.locator('[data-mobile-tabbar] [data-tab="0"]').first().click()
  await page.waitForTimeout(100)
  await page.locator('[data-mobile-tabbar] [data-tab="3"]').first().click()
  await page.waitForTimeout(450)
  const barBox = await page.locator('[data-mobile-tabbar] .grid').first().boundingBox()
  if (barBox) {
    const y = barBox.y + barBox.height / 2
    await emitPointer(page, '[data-mobile-tabbar] .grid', 'pointerdown', barBox.x + barBox.width * 0.7, y, 82)
    await movePointerSteps(page, '[data-mobile-tabbar] .grid', barBox.x + barBox.width * 0.7, y, barBox.x + barBox.width * 0.3, y, 10, 24, 82)
    await emitPointer(page, '[data-mobile-tabbar] .grid', 'pointerup', barBox.x + barBox.width * 0.3, y, 82)
    await page.waitForTimeout(550)
  }

  // 2b) 需求详情按钮返回（正文随退出动画完整滑出，无空白页）
  await page.locator('[data-req-code]').first().click()
  await page.waitForSelector('[data-req-scroll]', { timeout: 6000 })
  await page.waitForTimeout(420)
  await page.locator('[data-mobile-screen="active"] button[aria-label="返回"]').first().click()
  await page.waitForTimeout(450)

  // 3) 进入审批详情 -> 横滑连续展示相邻条目摘要胶囊 -> 反拉不翻边 -> 达阈平滑切换
  await page.goto(`${HUB}/all/?a=r:${seed?.reqs?.review3 || 'R-3'}`, { waitUntil: 'networkidle' })
  await page.waitForSelector('[data-page]', { timeout: 6000 })
  await page.waitForTimeout(450)
  await emitPointer(page, '[data-page]', 'pointerdown', 310, 340, 83)
  await movePointerSteps(page, '[data-page]', 310, 340, 220, 340, 10, 22, 83)
  await page.waitForTimeout(200)
  await movePointerSteps(page, '[data-page]', 220, 340, 345, 340, 10, 20, 83)
  await page.waitForTimeout(180)
  await movePointerSteps(page, '[data-page]', 345, 340, 130, 340, 14, 22, 83)
  await page.waitForTimeout(220)
  await emitPointer(page, '[data-page]', 'pointerup', 130, 340, 83)
  await page.waitForTimeout(600)

  // 4) 连续视口收起软键盘 + 长意见 + 全屏编辑展开收起
  await page.locator('[data-composer] textarea').first().focus()
  for (const h of [780, 720, 620, 480]) {
    await page.evaluate((vh) => window.__ksProbe.setVV({ height: vh, offsetTop: 0 }, ['resize']), h)
    await page.waitForTimeout(70)
  }
  await setTextareaValue(
    page,
    '[data-composer] textarea',
    Array.from({ length: 32 }, (_, i) => `第 ${i + 1} 行验收意见：全屏展开后光标自动滚入可见区，按钮保持可见。`).join('\n'),
  )
  await page.waitForTimeout(350)
  const exp = page.locator('[data-expand-editor]').first()
  if (await exp.count()) {
    await exp.click()
    await page.waitForTimeout(650)
    await page.locator('[data-fullscreen-editor] button[aria-label="收起编辑"]').first().click()
    await page.waitForTimeout(350)
  }
  await setTextareaValue(page, '[data-composer] textarea', '')
  for (const h of [620, 745, 844]) {
    await page.evaluate((vh) => window.__ksProbe.setVV({ height: vh, offsetTop: 0 }, ['resize']), h)
    await page.waitForTimeout(70)
  }
  await page.evaluate(() => window.__ksProbe.resetVV())
  await page.waitForTimeout(300)

  // 5) 独立主屏 PWA 左缘右滑返回跟手演示
  await emitPointer(page, '[data-mobile-screen="active"]', 'pointerdown', 10, 400, 84)
  await movePointerSteps(page, '[data-mobile-screen="active"]', 10, 400, 220, 400, 14, 24, 84)
  await emitPointer(page, '[data-mobile-screen="active"]', 'pointerup', 220, 400, 84)
  await page.waitForTimeout(550)

  const rawPath = await page.video()?.path()
  await ctx.close()
  const finalPath = join(OUT_DIR, 'mobile-v2-polish-demo.webm')
  if (rawPath && existsSync(rawPath)) {
    renameSync(rawPath, finalPath)
    return finalPath
  }
  return rawPath || ''
}

const browsers = BROWSER_ARG === 'both' ? ['webkit', 'chromium'] : [BROWSER_ARG]
const all = []
for (const b of browsers) {
  all.push(await runSuiteForBrowser(b))
}

const reportPath = join(OUT_DIR, `${MODE}-report.json`)
writeFileSync(reportPath, JSON.stringify(all, null, 2))
console.log(`\nReport written to ${reportPath}`)

const totalFailures = all.flatMap((r) => r.failures)
if (MODE === 'v2' && totalFailures.length > 0) {
  console.error(`\nFAILED (${totalFailures.length} checks):\n- ${totalFailures.join('\n- ')}`)
  process.exit(1)
}
