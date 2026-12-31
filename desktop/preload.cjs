'use strict'

const { contextBridge, ipcRenderer } = require('electron')

// Expose only the operations of the authorized top-level document.
const mode = process.isMainFrame && ['https:', 'http:'].includes(location.protocol) &&
  ipcRenderer.sendSync('kite:desktop')
if (mode === true || mode === 'mac') {
  // Only a real click in the authorized main document may leave the app.
  // Do not give page scripts a general-purpose native open() API.
  window.addEventListener('click', event => {
    const link = event.target.closest?.('a[target="_blank"]')
    if (!event.isTrusted || event.defaultPrevented || !link || link.hasAttribute('download')) return
    if (!['http:', 'https:'].includes(link.protocol) || link.origin === location.origin) return
    event.preventDefault()
    ipcRenderer.send('kite:external', link.href)
  })
  contextBridge.exposeInMainWorld('desktop', mode === 'mac' ? {
    version: 2, capabilities: ['browser-login', 'mac-titlebar'],
    login: challenge => ipcRenderer.invoke('kite:login', challenge),
    cancelLogin: () => ipcRenderer.send('kite:cancel'),
  } : { version: 1, capabilities: [] })
}
