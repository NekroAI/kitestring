'use strict'

const { app, BrowserWindow, Menu, dialog, session, shell, screen, nativeTheme } = require('electron')
const fs = require('node:fs')
const path = require('node:path')
const { pathToFileURL } = require('node:url')
const { parseHubs, profile, siteOrigin } = require('./policy.cjs')
const { createShell, windowChrome } = require('./shell.cjs')
const { browserLogin } = require('./browser-login.cjs')
const { verifyLan } = require('./lan.cjs')

const platform = process.platform
if (platform === 'win32') app.setAppUserModelId('app.kitestring.desktop.personal')
app.enableSandbox()
app.setName('纸鸢')
const root = path.join(app.getPath('appData'), 'Kite-1-personal')
fs.mkdirSync(root, { recursive: true, mode: 0o700 })
app.setPath('userData', root)
app.setPath('sessionData', root)
const file = path.join(root, 'workspace.json')
let config
try { config = JSON.parse(fs.readFileSync(file, 'utf8')) } catch {}
if (!config || typeof config !== 'object' || Array.isArray(config)) config = {}
config.origin = parseHubs(config.origin, false).length === 1 ? config.origin : ''
if (!config.pins || typeof config.pins !== 'object' || Array.isArray(config.pins)) config.pins = {}
function save(next) {
  fs.writeFileSync(file + '.tmp', JSON.stringify(next), { mode: 0o600 })
  fs.renameSync(file + '.tmp', file)
  config = next
}

const confirmations = new Set()
async function confirm(origin, code, hash) {
  confirmations.add(origin)
  try { await checkFingerprint(origin, code, hash) }
  finally { confirmations.delete(origin) }
}

async function checkFingerprint(origin, code, hash) {
  const { response } = await dialog.showMessageBox({
    type: 'question', title: '局域网直连', message: '核对电脑显示的五组指纹',
    detail: origin + '\n\n' + code + '\n\n只有全部一致才连接。纸鸢会记住这台电脑的证书。',
    buttons: ['取消', '指纹一致，连接'], defaultId: 0, cancelId: 0,
  })
  if (response === 1) {
    const next = { ...config.pins, [origin]: hash }
    save({ ...config, pins: next })
  }
}

let setup, workspace
const prepared = new Set()
function start(origin) {
  const storage = session.fromPartition(profile(false, origin).partition)
  if (!prepared.has(storage)) {
    verifyLan(storage, origin, () => config.pins[origin], confirm)
    prepared.add(storage)
  }
  const bounds = config.bounds
  const visible = bounds && screen.getAllDisplays().some(({ workArea: a }) =>
    bounds.y >= a.y && bounds.y < a.y + a.height - 60 &&
    bounds.x + bounds.width > a.x + 120 && bounds.x < a.x + a.width - 120)
  workspace = createShell({ BrowserWindow, session }, [origin], false, '/', {
    platform, dark: nativeTheme.shouldUseDarkColors,
    login: (challenge, signal) => browserLogin(origin, challenge, url => shell.openExternal(url), signal),
    confirming: () => confirmations.has(origin),
    external: url => shell.openExternal(url).catch(() =>
      dialog.showErrorBox('无法打开链接', '请检查默认浏览器设置。')),
    title: '纸鸢', bounds: visible ? bounds : undefined,
    backgroundColor: nativeTheme.shouldUseDarkColors ? '#17191d' : '#f8faff',
    onClose(win) {
      try { save({ ...config, bounds: win.getNormalBounds() }) } catch { /* Keep previous size. */ }
    },
  })
  workspace.open()
}

function configure() {
  if (setup) return setup.focus()
  const win = setup = new BrowserWindow({
    ...windowChrome(platform, nativeTheme.shouldUseDarkColors, true),
    width: 520, height: 500, resizable: false, maximizable: false, fullscreenable: false,
    title: '纸鸢', show: false, autoHideMenuBar: true,
    webPreferences: {
      partition: 'setup', sandbox: true, contextIsolation: true, nodeIntegration: false,
      preload: path.join(__dirname, 'setup.cjs'), devTools: false,
    },
  })
  const wc = win.webContents
  const url = pathToFileURL(path.join(__dirname, 'setup.html')).href
  wc.setWindowOpenHandler(() => ({ action: 'deny' }))
  wc.on('will-navigate', event => event.preventDefault())
  const trusted = event => event.senderFrame === wc.mainFrame && wc.getURL() === url
  wc.ipc.handle('site:read', event => trusted(event) ? config.origin : '')
  wc.ipc.handle('site:connect', async (event, raw) => {
    const origin = trusted(event) && siteOrigin(raw)
    if (!origin) return '请填 HTTPS 站点，不带路径、参数或密钥。'
    if (origin !== config.origin) {
      const old = workspace?.window()
      if (old) {
        const { response } = await dialog.showMessageBox(win, {
          message: '关闭当前工作区并切换？', detail: '请先保存未完成的编辑。原站点会保留登录状态和本地草稿。',
          buttons: ['取消', '切换'], defaultId: 0, cancelId: 0,
        })
        if (!response || win.isDestroyed()) return ''
      }
      save({ ...config, origin })
      workspace?.window()?.close()
      start(origin)
    } else workspace.open()
    win.close()
    return ''
  })
  win.once('closed', () => { setup = undefined })
  win.once('ready-to-show', () => win.show())
  win.loadURL(url)
}

function open() {
  if (setup) return setup.focus()
  if (workspace) return workspace.open()
  if (config.origin) start(config.origin)
  else configure()
}

function travel(direction) {
  const win = workspace?.window()
  if (!win?.isFocused()) return
  const history = win.webContents.navigationHistory
  if (direction < 0 && history.canGoBack()) history.goBack()
  if (direction > 0 && history.canGoForward()) history.goForward()
}

app.whenReady().then(() => {
  Menu.setApplicationMenu(Menu.buildFromTemplate([
    { label: '纸鸢', submenu: [
      { role: 'about', label: '关于纸鸢' },
      { label: '连接地址…', accelerator: 'CmdOrCtrl+,', click: configure },
      ...(platform === 'darwin' ? [{ type: 'separator' }, { role: 'hide', label: '隐藏纸鸢' },
      { role: 'hideOthers', label: '隐藏其他应用' }, { role: 'unhide', label: '全部显示' }] : []),
      { type: 'separator' }, { role: 'quit', label: '退出纸鸢' },
    ] },
    { label: '编辑', submenu: ['undo', 'redo', 'cut', 'copy', 'paste', 'selectAll'].map(role => ({ role })) },
    { label: '显示', submenu: [
      { label: '后退', accelerator: 'CmdOrCtrl+[', click: () => travel(-1) },
      { label: '前进', accelerator: 'CmdOrCtrl+]', click: () => travel(1) },
      { label: '重新载入工作区', accelerator: 'CmdOrCtrl+R', click: () => {
        const win = workspace?.window()
        if (win?.isFocused()) workspace.reload()
      } },
      { type: 'separator' }, { role: 'resetZoom' }, { role: 'zoomIn' }, { role: 'zoomOut' }, { role: 'togglefullscreen' },
    ] },
    { label: '窗口', submenu: [
      { label: '打开纸鸢', accelerator: 'CmdOrCtrl+1', click: open },
      { role: 'minimize' }, ...(platform === 'darwin' ? [{ role: 'zoom' }] : []), { role: 'close' },
    ] },
  ]))
  app.on('activate', open)
  app.on('window-all-closed', () => { if (process.platform !== 'darwin') app.quit() })
  open()
})
