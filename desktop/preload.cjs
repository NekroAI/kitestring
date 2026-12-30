'use strict'

const { contextBridge, ipcRenderer } = require('electron')

// No callable IPC surface. The main process independently verifies this frame.
if (process.isMainFrame && ['https:', 'http:'].includes(location.protocol) &&
    ipcRenderer.sendSync('kite:desktop') === true) {
  // Only a real click in the authorized main document may leave the app.
  // Do not give page scripts a general-purpose native open() API.
  window.addEventListener('click', event => {
    const link = event.target.closest?.('a[target="_blank"]')
    if (!event.isTrusted || event.defaultPrevented || !link || link.hasAttribute('download')) return
    if (!['http:', 'https:'].includes(link.protocol) || link.origin === location.origin) return
    event.preventDefault()
    ipcRenderer.send('kite:external', link.href)
  })
  contextBridge.exposeInMainWorld('desktop', { version: 1, capabilities: [] })
}
