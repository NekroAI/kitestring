'use strict'

const { createHash } = require('node:crypto')

function parseHubs(value, development) {
  if (typeof value !== 'string' || !value || value.length > 4096) return []
  const hubs = []
  for (const raw of value.split(',')) {
    // Require a canonical ASCII origin. Reject normalized paths, IP aliases,
    // credentials, wildcards and empty query/fragment delimiters too.
    const url = URL.parse(raw)
    if (!url || (raw !== url.origin && raw !== url.origin + '/')) return []
    const local = ['127.0.0.1', '[::1]'].includes(url.hostname)
    if (url.protocol !== 'https:' && !(development === true && local && url.protocol === 'http:')) return []
    if (!local && !url.hostname.split('.').every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) return []
    if (url.port === '0' || hubs.includes(url.origin)) return []
    hubs.push(url.origin)
  }
  return hubs
}

function siteOrigin(raw) {
  if (typeof raw !== 'string' || raw.length > 512) return
  const value = raw.trim()
  if (!value || /[,\s\\?#@]/.test(value)) return
  const address = value.replace(/^https:\/\//i, '').replace(/\/$/, '').toLowerCase()
  if (!address || address.includes('/')) return
  return parseHubs('https://' + address.replace(/:443$/, ''), false)[0]
}

// An explicit entry selects a document on the configured Hub, never a URL.
// Unset keeps the original same-origin navigation contract.
function validEntry(entry) {
  return entry === undefined || entry === '/' || entry === '/workspace.html'
}

function allowDocument(origin, raw, entry) {
  if (entry === undefined) return matches(origin, raw)
  if (!validEntry(entry) || typeof raw !== 'string') return false
  const target = origin + entry
  if (raw === target) return true
  if (!raw.startsWith(target + '#') || raw.length > 4096) return false
  const hash = raw.slice(target.length)
  return /^#conversation(?:\/[0-7][0-9A-HJKMNP-TV-Z]{25}){2}(?:\?turn=[^&#]+&item=[^&#]+)?$/.test(hash) ||
    /^#new\/[0-7][0-9A-HJKMNP-TV-Z]{25}$/.test(hash) ||
    /^#desk\/[a-z]+(?:\?(?:project|view)=[^&#]+&id=[^&#]+(?:&version=[^&#]+)?)?$/.test(hash)
}

function profile(development, origin) {
  const name = development ? 'Kite-1-dev' : 'Kite-1'
  const key = createHash('sha256').update(origin).digest('hex')
  return { name, partition: (development ? '' : 'persist:') + name + '-' + key }
}

function matches(origin, raw) {
  if (typeof raw !== 'string' || /[\s\\\x00-\x1f]/.test(raw)) return false
  const url = URL.parse(raw)
  return !!url && !url.username && !url.password &&
    url.protocol === new URL(origin).protocol && url.origin === origin
}

function socketOrigin(origin) {
  return origin.replace(/^http/, 'ws')
}

function allowRequest(origin, { resourceType, url, initiatorOrigin }, entry) {
  if (resourceType === 'object') return false
  if (initiatorOrigin !== undefined && initiatorOrigin !== origin) return false
  if (resourceType === 'subFrame') return !!entry && url === origin + '/resource-frame.html'
  if (resourceType === 'mainFrame') return allowDocument(origin, url, entry)
  return matches(resourceType === 'webSocket' ? socketOrigin(origin) : origin, url)
}

function allowBridge(origin, contents, event, entry) {
  const frame = event.senderFrame
  return !!frame && event.sender === contents && frame === contents.mainFrame &&
    frame.origin === origin && allowDocument(origin, frame.url, entry)
}

function secureHeaders(origin, headers = {}, entry) {
  // Preserve stricter Hub policies. Multiple CSP headers are intersected.
  const key = Object.keys(headers).find(name => name.toLowerCase() === 'content-security-policy') ??
    'Content-Security-Policy'
  // The Hub hashes its tiny theme bootstrap at build time. Mirror only
  // SHA-256 script hashes, never unsafe-inline or a second script origin.
  const hashes = (headers[key] ?? []).flatMap(value => {
    const scripts = value.split(';').find(part => /^\s*script-src\s/i.test(part))
    return scripts?.match(/'sha256-[A-Za-z0-9+/]{43}='/g) ?? []
  })
  const policy = [
    ["script-src 'self'", ...hashes].join(' '),
    "default-src 'self'", "base-uri 'none'", "object-src 'none'", entry ? 'frame-src ' + origin + '/resource-frame.html' : "frame-src 'none'",
    "frame-ancestors 'none'", "form-action 'self'", entry ? 'worker-src ' + origin + '/kite-play.js' : "worker-src 'none'",
    "media-src 'self' blob:",
    "img-src 'self' data: blob:", "style-src 'self' 'unsafe-inline'",
    "connect-src 'self' " + socketOrigin(origin),
  ].join('; ')
  return { ...headers, [key]: [...(headers[key] ?? []), policy] }
}

module.exports = { siteOrigin, parseHubs, validEntry, allowDocument, profile, matches, allowRequest, allowBridge, secureHeaders }
