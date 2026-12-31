'use strict'

const { contextBridge, ipcRenderer } = require('electron')

// Expose only the operations of the authorized top-level document.
const mode = process.isMainFrame && ['https:', 'http:'].includes(location.protocol) &&
  ipcRenderer.sendSync('kite:desktop')
if (mode === 'windows') {
  // Only the symbol contrast is adjustable from the workspace.
  window.addEventListener('DOMContentLoaded', () => {
    const root = document.getElementById('root')
    if (!root) return
    let last
    const sync = () => {
      const theme = root.querySelector('.kite-workspace')?.dataset.theme
      if (!theme || theme === last) return
      last = theme
      ipcRenderer.send('kite:appearance', theme === 'dark')
    }
    new MutationObserver(sync).observe(root, { subtree: true, attributeFilter: ['data-theme'] })
    new MutationObserver(sync).observe(root, { childList: true })
    sync()
  })
}
if (mode === true || mode === 'mac' || mode === 'windows') {
  // Only a real click in the authorized main document may leave the app.
  // Do not give page scripts a general-purpose native open() API.
  window.addEventListener('click', event => {
    const link = event.target.closest?.('a[target="_blank"]')
    if (!event.isTrusted || event.defaultPrevented || !link || link.hasAttribute('download')) return
    if (!['http:', 'https:'].includes(link.protocol) || link.origin === location.origin) return
    event.preventDefault()
    ipcRenderer.send('kite:external', link.href)
  })
  contextBridge.exposeInMainWorld('desktop', mode !== true ? {
    version: 2, capabilities: ['browser-login', mode + '-titlebar'],
    login: challenge => ipcRenderer.invoke('kite:login', challenge),
    cancelLogin: () => ipcRenderer.send('kite:cancel'),
  } : { version: 1, capabilities: [] })
}
