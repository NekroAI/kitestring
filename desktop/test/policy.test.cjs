'use strict'

const test = require('node:test')
const assert = require('node:assert/strict')
const { parseHubs, profile, matches, allowRequest, allowBridge, secureHeaders } = require('../policy.cjs')

const hub = 'https://hub.invalid'
const second = 'https://backup.invalid:7443'
const local = 'http://127.0.0.1:7410'

test('explicit canonical origins, no fallback or partial acceptance', () => {
  assert.deepEqual(parseHubs(hub + '/,' + second), [hub, second])
  for (const bad of [undefined, '', 1, ' ', hub + ',', hub + ',' + hub, hub + '/..',
    hub + '/?', hub + '#', hub + '/login', hub + ':0', hub + '.', hub + ':443',
    'file:///tmp', 'https://a@hub.invalid', 'https://@hub.invalid', 'https://*.invalid',
    'https://127.1', 'https://h\\evil.invalid', 'http://localhost:8080', 'http://remote.invalid']) {
    assert.deepEqual(parseHubs(bad, true), [])
    assert.deepEqual(parseHubs(second + ',' + bad, true), [])
  }
})

test('A11 dev loopback only, dev and packaged origins have distinct storage', () => {
  for (const url of [local, 'http://[::1]:1234']) {
    assert.deepEqual(parseHubs(url, true), [url])
    assert.deepEqual(parseHubs(url, false), [])
    assert.deepEqual(parseHubs(url, 'true'), [])
  }
  const dev = profile(true, hub)
  const prod = profile(false, hub)
  assert.notEqual(dev.name, prod.name)
  assert.doesNotMatch(dev.partition, /^persist:/)
  assert.match(prod.partition, /^persist:/)
  assert.notEqual(prod.partition, profile(false, second).partition)
  assert.ok(!prod.partition.includes('hub.invalid'))
})

test('INV-67 reject frames, origin lookalikes and opaque or nested URLs', () => {
  assert.ok(matches(hub, hub + '/projects?q=1#tab'))
  for (const url of [hub + '.invalid', hub + ':8080', 'https://name@hub.invalid/',
    second, 'blob:' + hub + '/1', 'filesystem:' + hub + '/temporary/', 'file:///test',
    'data:text/html,test', 'about:blank', 'kite://test', 'javascript:void(0)', null, '']) {
    assert.equal(matches(hub, url), false)
    assert.equal(allowRequest(hub, { resourceType: 'mainFrame', url }), false)
  }
  for (const resourceType of ['object', 'subFrame']) {
    assert.equal(allowRequest(hub, { resourceType, url: hub }), false)
  }
  for (const initiatorOrigin of [second, 'null', null]) {
    assert.equal(allowRequest(hub, { resourceType: 'xhr', url: hub, initiatorOrigin }), false)
  }
})

test('A1 allow same-origin API and corresponding WebSocket only', () => {
  assert.ok(allowRequest(hub, { resourceType: 'xhr', url: hub + '/api/v1/snapshot', initiatorOrigin: hub }))
  for (const [url, pass] of [['wss://hub.invalid/api/v1/stream', true],
    ['ws://hub.invalid/', false], ['wss://backup.invalid:7443', false], [hub, false]]) {
    assert.equal(allowRequest(hub, { resourceType: 'webSocket', url }), pass)
    assert.equal(matches(hub, url), url === hub)
  }
})

test('INV-67 bridge checks sender, frame identity, effective origin and document URL', () => {
  const mainFrame = { url: hub + '/', origin: hub }
  const sender = { mainFrame }
  const access = (senderFrame, source = sender) => allowBridge(hub, sender, { sender: source, senderFrame })
  assert.ok(access(mainFrame))
  assert.ok(!access(mainFrame, { mainFrame }))
  assert.ok(!access(null))
  assert.ok(!access({ ...mainFrame }))
  mainFrame.origin = 'null'
  assert.ok(!access(mainFrame))
  mainFrame.origin = hub
  mainFrame.url = 'about:blank'
  assert.ok(!access(mainFrame))
})

test('INV-67 intersect CSP with existing Hub restrictions', () => {
  const key = 'content-security-policy'
  const original = { [key]: ["script-src 'none'"], Other: ['keep'] }
  const result = secureHeaders(hub, original)
  assert.deepEqual(result.Other, ['keep'])
  assert.equal(result[key][0], original[key][0])
  assert.match(result[key][1], /frame-src 'none'/)
  assert.match(result[key][1], /connect-src 'self' wss:\/\/hub.invalid/)
  assert.equal(original[key].length, 1)
})
