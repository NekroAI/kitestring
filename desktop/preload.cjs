'use strict'

const { contextBridge, ipcRenderer } = require('electron')

// No callable IPC surface. The main process independently verifies this frame.
if (process.isMainFrame && ['https:', 'http:'].includes(location.protocol) &&
    ipcRenderer.sendSync('kite:desktop') === true) {
  contextBridge.exposeInMainWorld('desktop', { version: 1, capabilities: [] })
}
