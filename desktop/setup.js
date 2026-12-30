'use strict'
const field = document.querySelector('input')
const button = document.querySelector('button')
const alertBox = document.querySelector('[role=alert]')
window.site.read().then(value => { if (!field.value) { field.value = value; field.select() } })
document.querySelector('form').onsubmit = async event => {
  event.preventDefault()
  if (button.disabled) return
  button.disabled = true
  button.textContent = '正在连接…'
  alertBox.textContent = ''
  try { alertBox.textContent = await window.site.connect(field.value) }
  catch { alertBox.textContent = '未能保存地址，请检查本机存储。' }
  finally { button.disabled = false; button.textContent = '连接' }
}
