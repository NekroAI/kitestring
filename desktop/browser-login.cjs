'use strict'

const http = require('node:http')
const { randomBytes } = require('node:crypto')
const fs = require('node:fs')
const path = require('node:path')

// The browser performs WebAuthn at the real HTTPS origin. Only the public
// challenge leaves the app. The request id and the session cookie stay there.
function browserLogin(origin, challenge, open, signal) {
  if (new URL(origin).origin !== origin || !/^https:\/\//.test(origin) || typeof challenge !== 'string' ||
      !/^[A-Za-z0-9_-]{32,128}$/.test(challenge) || signal.aborted) return Promise.resolve(null)
  const token = randomBytes(32).toString('base64url')
  const route = '/' + token
  const nonce = randomBytes(18).toString('base64')
  const template = fs.readFileSync(path.join(__dirname, 'browser-login.html'), 'utf8')
  return new Promise(resolve => {
    let local, finished = false
    const server = http.createServer({ requestTimeout: 6000, headersTimeout: 5000 }, (req, res) => {
      res.setHeader('Cache-Control', 'no-store')
      res.setHeader('Referrer-Policy', 'no-referrer')
      res.setHeader('X-Content-Type-Options', 'nosniff')
      res.setHeader('Content-Security-Policy', "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; connect-src 'self'; style-src 'unsafe-inline'; script-src 'nonce-" + nonce + "'")
      function reject() { res.writeHead(404).end() }
      if (finished || !local || req.headers.host !== local.slice(7) || req.url !== route) return reject()
      if (req.method === 'GET') {
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        return res.end(template.replaceAll('__NONCE__', nonce).replace('__SITE__', origin).replace('__CHALLENGE__', challenge))
      }
      if (req.method !== 'POST' || req.headers.origin !== local ||
          req.headers['content-type'] !== 'application/json') return reject()
      const length = Number(req.headers['content-length'])
      if (!Number.isInteger(length) || length < 2 || length > 32768) return reject()
      const chunks = []
      req.on('data', chunk => chunks.push(chunk))
      req.on('error', () => {})
      req.on('end', () => {
        if (finished) return reject()
        let reply
        try { reply = JSON.parse(Buffer.concat(chunks).toString()) } catch { return reject() }
        if (reply?.type !== 'public-key' && reply?.cancel !== true) return reject()
        res.writeHead(204, { Connection: 'close' })
        res.end(() => finish(reply.type === 'public-key' ? reply : null))
      })
    })
    function finish(value) {
      if (finished) return
      finished = true
      clearTimeout(timer)
      signal.removeEventListener('abort', abort)
      server.close()
      if (!value) server.closeAllConnections()
      resolve(value)
    }
    const abort = () => finish(null)
    const timer = setTimeout(abort, 115000)
    signal.addEventListener('abort', abort, { once: true })
    server.on('error', abort)
    server.listen(0, '127.0.0.1', () => {
      if (finished) return server.close()
      local = 'http://127.0.0.1:' + server.address().port
      open(local + route).catch(abort)
    })
  })
}
module.exports = { browserLogin }
