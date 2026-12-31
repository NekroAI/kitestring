'use strict'

const path = require('node:path')
const { allowBridge, allowDocument, allowRequest, matches, validEntry, profile, secureHeaders } = require('./policy.cjs')
const { offlinePage } = require('./offline.cjs')

function overlay(dark) {
  return { height: 36, color: '#00000000', symbolColor: dark ? '#e4e9f2' : '#253247' }
}

function windowChrome(platform, dark, setup = false) {
  if (platform === 'darwin') {
    return { titleBarStyle: 'hidden', trafficLightPosition: { x: 16, y: setup ? 18 : 22 } }
  }
  if (platform === 'win32') {
    return { titleBarStyle: 'hidden', titleBarOverlay: overlay(dark), autoHideMenuBar: true }
  }
  return {}
}

// A user can switch away and back to the same persistent Electron session.
const secured = new WeakSet()
function secureSession(storage, origin, page, entry) {
  if (secured.has(storage)) return
  secured.add(storage)
  storage.setPermissionRequestHandler((_contents, _permission, respond) => respond(false))
  storage.setPermissionCheckHandler(() => false)
  storage.setDevicePermissionHandler(() => false)
  storage.on('will-download', (event, item, contents) => {
    if (!entry || !item || !contents || !allowDocument(origin, contents.getURL(), entry)) {
      return event.preventDefault()
    }
    const url = item.getURL()
    if (!matches(origin, url) && !url.startsWith('blob:' + origin + '/')) return event.preventDefault()
    // Keep the native Save dialog. Never accept a destination from page code.
    item.setSaveDialogOptions({ title: '保存纸鸢文件', nameFieldLabel: '另存为' })
  })
  storage.webRequest.onBeforeRequest((request, respond) => {
    const local = request.resourceType === 'mainFrame' && request.url === page.url
    respond({ cancel: !local && !allowRequest(origin, request, entry) })
  })
  storage.webRequest.onHeadersReceived((request, respond) => {
    if (request.resourceType !== 'mainFrame' || !matches(origin, request.url)) return respond({})
    respond({ responseHeaders: secureHeaders(origin, request.responseHeaders, entry) })
  })
}

function createShell({ BrowserWindow, session }, hubs, development, entry, options = {}) {
  if (!validEntry(entry)) throw Error('Invalid desktop entry')
  const sessions = new Map()
  let current
  let selected = 0
  let reload

  function open() {
    if (current) {
      if (current.isMinimized()) current.restore()
      current.focus()
      return
    }
    create(selected, options.bounds)
  }

  function create(index, bounds) {
    const origin = hubs[index]
    const page = offlinePage(hubs, index)
    const { name, partition } = profile(development, origin)
    if (!sessions.has(partition)) {
      const storage = session.fromPartition(partition)
      secureSession(storage, origin, page, entry)
      sessions.set(partition, storage)
    }
    const win = new BrowserWindow({
      ...windowChrome(options.platform, options.dark),
      width: 1200, height: 800, minWidth: 680, minHeight: 480, ...bounds,
      title: options.title ?? name, show: false, backgroundColor: options.backgroundColor,
      webPreferences: {
        session: sessions.get(partition), preload: path.join(__dirname, 'preload.cjs'),
        sandbox: true, contextIsolation: true, nodeIntegration: false,
        nodeIntegrationInSubFrames: false, nodeIntegrationInWorker: false, webviewTag: false,
        webSecurity: true, allowRunningInsecureContent: false, devTools: false,
        navigateOnDragDrop: false, disableDialogs: true, experimentalFeatures: false,
      },
    })
    selected = index
    current = win
    const contents = win.webContents
    let offline = false
    let timer
    let attempt = 0
    let closing = false
    win.on('close', () => {
      closing = true
      options.bounds = win.getNormalBounds?.()
      options.onClose?.(win)
    })
    win.on('closed', () => {
      clearTimeout(timer)
      if (current === win) current = undefined
    })
    win.on('page-title-updated', event => event.preventDefault())
    contents.setWindowOpenHandler(() => ({ action: 'deny' }))
    contents.on('will-attach-webview', event => event.preventDefault())
    contents.ipc.on('kite:desktop', event => {
      const trusted = current === win && !offline && allowBridge(origin, contents, event, entry)
      const mode = { darwin: 'mac', win32: 'windows' }[options.platform]
      event.returnValue = trusted ? mode ?? true : false
    })

    if (options.platform === 'win32') {
      contents.ipc.on('kite:appearance', (event, dark) => {
        if (current === win && !offline && typeof dark === 'boolean' && allowBridge(origin, contents, event, entry))
          win.setTitleBarOverlay(overlay(dark))
      })
    }

    if (options.login) {
      let login
      const cancel = () => login?.abort()
      contents.on('did-start-navigation', event => {
        if (event.isMainFrame && !event.isSameDocument) cancel()
      })
      win.on('closed', cancel)
      contents.on('render-process-gone', cancel)
      contents.ipc.on('kite:cancel', event => {
        if (allowBridge(origin, contents, event, entry)) cancel()
      })
      contents.ipc.handle('kite:login', async (event, challenge) => {
        if (current !== win || offline || closing || !allowBridge(origin, contents, event, entry)) return null
        cancel()
        const request = login = new AbortController()
        try {
          const result = await options.login(challenge, request.signal)
          if (request.signal.aborted || closing || current !== win || offline) return null
          win.show()
          win.focus()
          return result
        } finally { if (login === request) login = undefined }
      })
    }

    contents.ipc.on('kite:external', (event, raw) => {
      if (!options.external || current !== win || offline || !allowBridge(origin, contents, event, entry)) return
      const url = typeof raw === 'string' && raw.length <= 8192 && URL.parse(raw)
      if (!url || !['https:', 'http:'].includes(url.protocol) || url.origin === origin ||
          url.username || url.password) return
      options.external(url.href)
    })

    function fail() {
      if (closing || current !== win || offline || contents.isDestroyed?.()) return
      offline = true
      clearTimeout(timer)
      contents.stop()
      contents.loadURL(page.url).catch(() => {
        // A failed HTTP navigation can reject after Electron has already
        // committed the fallback. Keep the live retry page in that case.
        if (!closing && current === win && offline && !contents.isDestroyed?.() &&
            contents.getURL() !== page.url) win.destroy()
      })
    }

    function timeout() {
      // Reading a fingerprint on the other device is not network latency.
      if (options.confirming?.()) timer = setTimeout(timeout, 1000)
      else fail()
    }

    function connect() {
      offline = false
      const id = ++attempt
      clearTimeout(timer)
      timer = setTimeout(timeout, 15000)
      // A rejected promise can belong to the previous attempt or to a window
      // already replaced by the user. Neither may overwrite the new page.
      contents.loadURL(origin + (entry ?? '/')).catch(() => {
        if (id === attempt) fail()
      })
    }

    reload = () => offline ? connect() : contents.reload()
    function guard(event) {
      if (entry && !offline && !event.isMainFrame && event.initiator === contents.mainFrame &&
          event.url === origin + '/resource-frame.html') return
      if (!offline && event.isMainFrame && (!event.initiator || event.initiator === contents.mainFrame) &&
          allowDocument(origin, event.url, entry)) return
      event.preventDefault()
    }
    contents.on('will-redirect', guard)
    contents.on('will-navigate', guard)
    contents.on('will-frame-navigate', event => {
      guard(event)
      if (!offline || current !== win || !event.isMainFrame || contents.getURL() !== page.url ||
          event.initiator !== contents.mainFrame || !page.actions.has(event.url)) return
      const next = page.actions.get(event.url)
      queueMicrotask(() => {
        if (current !== win || !offline || contents.getURL() !== page.url) return
        if (next === index) return connect()
        // New WebContents prevents carrying history, cookies or an old bridge
        // across Hub changes. Create it before closing the last window.
        create(next, win.getBounds())
        win.destroy()
      })
    })
    contents.on('did-navigate', (_event, url, status) => {
      if (!offline && (!allowDocument(origin, url, entry) || status >= (entry ? 400 : 500))) fail()
    })
    contents.on('did-fail-load', (_event, code, _message, url, main) => {
      if (main && code !== -3 && matches(origin, url)) fail()
    })
    contents.on('render-process-gone', fail)
    contents.on('did-finish-load', () => {
      if (current !== win) return
      if (offline ? contents.getURL() !== page.url : !allowDocument(origin, contents.getURL(), entry)) return
      clearTimeout(timer)
      contents.navigationHistory.clear()
      if (!win.isVisible()) win.show()
    })
    connect()
  }
  return { open, window: () => current, reload: () => current && reload() }
}

module.exports = { createShell, windowChrome }
