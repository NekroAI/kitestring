'use strict'

const { EventEmitter } = require('node:events')
const test = require('node:test')
const assert = require('node:assert/strict')
const vm = require('node:vm')
const fs = require('node:fs')
const path = require('node:path')
const { createShell } = require('../shell.cjs')

const a = 'https://a.invalid'
const b = 'https://b.invalid'
const tick = () => new Promise(resolve => setImmediate(resolve))

function fixture(t, entry) {
  const windows = []
  class BrowserWindow extends EventEmitter {
    constructor(options) {
      super()
      windows.push(this)
      this.options = options
      this.loads = []
      const mainFrame = { origin: a, url: a + '/' }
      this.webContents = Object.assign(new EventEmitter(), {
        mainFrame, ipc: new EventEmitter(), stop() {},
        getURL: () => this.loads.at(-1),
        loadURL: url => {
          this.loads.push(url)
          return new Promise((resolve, reject) => { this.reject = reject })
        },
        setWindowOpenHandler: handler => { this.popup = handler },
        navigationHistory: { clear() {} },
      })
    }
    getBounds() { return { width: 950 } }
    isVisible() { return this.visible }
    show() { this.visible = true }
    isMinimized() { return true }
    restore() { this.restored = true }
    focus() { this.focused = true }
    destroy() { this.destroyed = true; this.emit('closed') }
    event(name, url, isMainFrame = true, initiator = this.webContents.mainFrame) {
      let denied = false
      this.webContents.emit(name, { url, isMainFrame, initiator, preventDefault() { denied = true } })
      return denied
    }
    bridge() {
      const event = { sender: this.webContents, senderFrame: this.webContents.mainFrame }
      this.webContents.ipc.emit('kite:desktop', event)
      return event.returnValue
    }
    action(index) {
      const html = decodeURIComponent(this.loads.at(-1))
      return [...html.matchAll(/href="([^"]+)"/g)][index][1]
    }
  }
  const session = {
    fromPartition(partition) {
      return Object.assign(new EventEmitter(), {
        partition,
        setPermissionRequestHandler(fn) { this.permission = fn },
        setPermissionCheckHandler(fn) { this.check = fn },
        setDevicePermissionHandler(fn) { this.device = fn },
        webRequest: {
          onBeforeRequest(fn) { this.before = fn },
          onHeadersReceived(fn) { this.headers = fn },
        },
      })
    },
  }
  t.after(() => windows.forEach(win => win.destroy()))
  const shell = createShell({ BrowserWindow, session }, [a, b], true, entry)
  shell.open()
  return { shell, windows, win: windows[0], wc: windows[0].webContents }
}

test('INV-67 window policy, permissions, redirects and child frames', t => {
  const { win, wc } = fixture(t)
  const prefs = win.options.webPreferences
  assert.ok(prefs.sandbox && prefs.contextIsolation && prefs.webSecurity)
  for (const key of ['nodeIntegration', 'nodeIntegrationInSubFrames', 'webviewTag', 'devTools',
    'allowRunningInsecureContent', 'navigateOnDragDrop']) assert.equal(prefs[key], false)
  assert.deepEqual(win.popup(), { action: 'deny' })
  assert.ok(win.event('will-attach-webview'))
  for (const name of ['will-navigate', 'will-redirect', 'will-frame-navigate']) {
    assert.ok(win.event(name, b))
    assert.ok(win.event(name, 'file:///test'))
    assert.ok(win.event(name, a, false))
    assert.ok(win.event(name, a, true, {}))
    assert.ok(!win.event(name, a + '/thread'))
  }
  const storage = prefs.session
  assert.equal(storage.check(), false)
  assert.equal(storage.device(), false)
  storage.permission(wc, 'media', allowed => assert.equal(allowed, false))
  let cancelled = false
  storage.emit('will-download', { preventDefault() { cancelled = true } })
  assert.ok(cancelled)
  storage.webRequest.before({ resourceType: 'subFrame', url: a }, r => assert.ok(r.cancel))
  storage.webRequest.before({ resourceType: 'mainFrame', url: b }, r => assert.ok(r.cancel))
  storage.webRequest.headers({ resourceType: 'mainFrame', url: a }, r =>
    assert.match(r.responseHeaders['Content-Security-Policy'][0], /frame-src 'none'/))
  assert.ok(win.bridge())
})

test('INV-67 sandbox preload exposes only static metadata in an authorized main frame', () => {
  const code = fs.readFileSync(path.join(__dirname, '../preload.cjs'), 'utf8')
  function run(isMainFrame, protocol, grant) {
    const exposed = {}
    const ipcRenderer = { sendSync(channel) { assert.equal(channel, 'kite:desktop'); return grant } }
    const contextBridge = { exposeInMainWorld(key, value) { exposed[key] = JSON.parse(JSON.stringify(value)) } }
    vm.runInNewContext(code, { window: { addEventListener() {} }, process: { isMainFrame }, location: { protocol },
      require(name) { assert.equal(name, 'electron'); return { ipcRenderer, contextBridge } } })
    return exposed
  }
  assert.deepEqual(run(true, 'https:', true), { desktop: { version: 1, capabilities: [] } })
  assert.deepEqual(run(true, 'https:', false), {})
  assert.deepEqual(run(true, 'data:', true), {})
  assert.deepEqual(run(false, 'https:', true), {})
})

test('offline, main-frame-only retry, stale rejection and successful recovery', async t => {
  const { wc, win } = fixture(t)
  const rejectOld = win.reject
  wc.emit('did-fail-load', {}, -105, '', a, false)
  assert.deepEqual(win.loads, [a + '/'])
  wc.emit('did-fail-load', {}, -105, '', a, true)
  wc.emit('did-finish-load')
  assert.ok(win.visible && !win.bridge())
  const html = decodeURIComponent(wc.getURL())
  assert.match(html, /重试/)
  assert.match(html, /prefers-color-scheme: light/)
  assert.doesNotMatch(html, /<script|<iframe|<form|file:\/\//i)
  const retry = win.action(0)
  win.event('will-frame-navigate', retry, false)
  win.event('will-frame-navigate', retry, true, {})
  win.event('will-frame-navigate', retry + '?external')
  await tick()
  assert.equal(win.loads.length, 2)
  assert.ok(win.event('will-frame-navigate', retry))
  win.event('will-frame-navigate', retry)
  await tick()
  rejectOld()
  await tick()
  assert.equal(win.loads.length, 3)
  assert.equal(wc.getURL(), a + '/')
  wc.emit('did-finish-load')
  assert.ok(win.bridge())
})

test('A11 switch to configured Hub replaces session, reactivation reuses window', async t => {
  const { wc, win, shell, windows } = fixture(t)
  wc.emit('did-navigate', {}, a, 503)
  const next = win.action(1)
  win.event('will-frame-navigate', next)
  await tick()
  const replacement = windows[1]
  assert.ok(win.destroyed && !win.bridge())
  assert.equal(replacement.options.width, 950)
  assert.notEqual(win.options.webPreferences.session, replacement.options.webPreferences.session)
  assert.deepEqual(replacement.loads, [b + '/'])
  shell.open()
  assert.ok(replacement.restored && replacement.focused)
  assert.equal(windows.length, 2)
  replacement.destroy()
  shell.open()
  assert.deepEqual(windows[2].loads, [b + '/'])
})

test('timeout goes offline once, successful load and close disarm deadline', t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const { wc, win, shell, windows } = fixture(t)
  t.mock.timers.tick(15000)
  assert.match(wc.getURL().slice(0, 20), /^data:text\/html/)
  wc.emit('render-process-gone')
  assert.equal(win.loads.length, 2)
  win.destroy()
  shell.open()
  windows[1].webContents.emit('did-finish-load')
  t.mock.timers.tick(15000)
  assert.equal(windows[1].loads.length, 1)
  windows[1].webContents.emit('render-process-gone')
  assert.equal(windows[1].loads.length, 2)
})

test('INV-67 explicit workspace separates navigations and bridge from API and WS traffic', t => {
  for (const entry of ['/', '/workspace.html']) {
    const { wc, win } = fixture(t, entry)
    const target = a + entry
    assert.deepEqual(win.loads, [target])
    const storage = win.options.webPreferences.session
    const request = (resourceType, url, initiatorOrigin = a) => {
      let result
      storage.webRequest.before({ resourceType, url, initiatorOrigin }, r => { result = r })
      return !result.cancel
    }
    const hash = '#conversation/' + '1'.repeat(26) + '/' + '2'.repeat(26)
    for (const url of [target, target + hash]) {
      wc.mainFrame.url = url
      assert.ok(request('mainFrame', url))
      assert.ok(!win.event('will-frame-navigate', url))
      assert.ok(win.bridge())
    }
    for (const url of [b + entry, a + '/api/v1/session', a + '/api/v1/logout', a + '/media/original',
      target + '?token=private', target + '#private', target + hash + '?next=private',
      a + '/redirect', a + '/assets/workspace-x.js', 'kite://private', 'file:///private',
      'mailto:test@example.invalid', 'data:text/html,test', 'blob:' + a + '/private']) {
      for (const event of ['will-navigate', 'will-frame-navigate', 'will-redirect']) {
        assert.ok(win.event(event, url))
      }
      assert.ok(!request('mainFrame', url))
      wc.mainFrame.url = url
      assert.ok(!win.bridge())
      assert.deepEqual(win.popup({ url }), { action: 'deny' })
    }
    assert.ok(request('script', a + '/assets/workspace-x.js'))
    assert.ok(request('stylesheet', a + '/assets/workspace-x.css'))
    for (const path of ['login', 'session', 'snapshot', 'project', 'logout']) {
      assert.ok(request('xhr', a + '/api/v1/' + path))
      assert.ok(!request('xhr', b + '/api/v1/' + path))
      assert.ok(!request('xhr', a + '/api/v1/' + path, b))
    }
    const stream = 'wss://a.invalid/api/v1/stream?epoch=test&cursor=0'
    assert.ok(request('webSocket', stream))
    assert.ok(!request('webSocket', stream, 'null'))
    assert.ok(!request('webSocket', stream.replace('a.invalid', 'b.invalid')))
    let cancelled = false
    storage.emit('will-download', { preventDefault() { cancelled = true } })
    assert.ok(cancelled)
    assert.deepEqual(win.loads, [target])
  }
})

test('A11 missing workspace never falls back to the prototype, retry and switch retain entry', async t => {
  const entry = '/workspace.html'
  const { wc, win, windows } = fixture(t, entry)
  wc.emit('did-navigate', {}, a + entry, 404)
  assert.match(wc.getURL(), /^data:/)
  assert.ok(!win.bridge())
  win.event('will-frame-navigate', win.action(0))
  await tick()
  assert.equal(wc.getURL(), a + entry)
  wc.emit('did-navigate', {}, a + entry, 503)
  win.event('will-frame-navigate', win.action(1))
  await tick()
  assert.deepEqual(windows[1].loads, [b + entry])
  assert.notEqual(win.options.webPreferences.session, windows[1].options.webPreferences.session)
  assert.ok(!win.loads.includes(a + '/'))
})
