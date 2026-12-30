'use strict'

const fs = require('node:fs')
const path = require('node:path')

// Only these two bundled style sheets are read. The document has no file URL,
// scripts, network resources, form input or bridge. Hubs are canonical origins.
function offlinePage(hubs, active) {
  const tokens = fs.readFileSync(path.join(__dirname, '../web/src/tokens.css'), 'utf8')
  const light = tokens.slice(tokens.indexOf('[data-theme="light"]')).replace('[data-theme="light"]', ':root')
  const css = fs.readFileSync(path.join(__dirname, 'offline.css'), 'utf8')
  const action = index => 'https://offline.invalid/select/' + index
  const others = hubs.map((origin, index) => index === active ? '' :
    `<li><a href="${action(index)}">${origin}</a></li>`).join('')
  const html = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
    <meta name="referrer" content="no-referrer">
    <title>纸鸢 · 无法连接</title><style>${tokens}
    @media (prefers-color-scheme: light) { ${light} }
    ${css}</style></head>
    <body><main>
      <div>纸鸢 · Kite</div>
      <h1>无法连接工作区</h1>
      <p>${hubs[active]}</p>
      <p>请检查网络、站点地址和证书后重试。</p>
      <a class="retry" href="${action(active)}" autofocus>重试</a>
      ${others ? '<section><h2>切换工作区</h2><ul>' + others + '</ul></section>' : ''}
    </main></body></html>`
  return { url: 'data:text/html;charset=utf-8,' + encodeURIComponent(html),
    actions: new Map(hubs.map((_, index) => [action(index), index])) }
}

module.exports = { offlinePage }
