'use strict'
const { contextBridge, ipcRenderer } = require('electron')
contextBridge.exposeInMainWorld('site', {
  read: () => ipcRenderer.invoke('site:read'),
  connect: value => ipcRenderer.invoke('site:connect', value),
})
