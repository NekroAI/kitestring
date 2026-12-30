'use strict'

const test = require('node:test')
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const { mkdtempSync, writeFileSync, readFileSync, rmSync } = require('node:fs')
const { tmpdir } = require('node:os')
const { join } = require('node:path')
const { siteOrigin } = require('../policy.cjs')
const { verifyLan } = require('../lan.cjs')

test('one site only, without credentials or a project path', () => {
  assert.equal(siteOrigin('  HUB.invalid:8443/ '), 'https://hub.invalid:8443')
  assert.equal(siteOrigin('https://hub.invalid:443/'), 'https://hub.invalid')
  for (const raw of ['http://hub.invalid', 'hub.invalid/private', 'a.invalid,b.invalid',
    'person@hub.invalid', 'hub.invalid#secret', 'hub.invalid?secret', '127.1']) {
    assert.equal(siteOrigin(raw), undefined)
  }
})

test('personal LAN keeps the confirmed leaf and refuses a replacement without re-prompting', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'kite-cert-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const hostname = '192.168.17.17'
  writeFileSync(join(cwd, 'test.cnf'), `[req]
distinguished_name=dn
prompt=no
x509_extensions=ext
[dn]
CN=synthetic
[ext]
basicConstraints=critical,CA:FALSE
subjectAltName=IP:${hostname}
extendedKeyUsage=serverAuth
`)
  function generate() {
    execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
      '-sha256', '-config', 'test.cnf', '-keyout', 'private', '-out', 'cert'], { cwd, stdio: 'ignore' })
    return readFileSync(join(cwd, 'cert'), 'utf8')
  }
  let proc, pinned
  const storage = { setCertificateVerifyProc(fn) { proc = fn } }
  let prompts = 0
  const site = 'https://' + hostname
  verifyLan(storage, site, () => pinned, async (origin, code, hash) => {
    assert.equal(origin, site)
    assert.equal(code.replaceAll(' ', ''), hash.slice(0, 20))
    prompts++
    pinned = hash
  })
  const verify = data => new Promise(resolve => proc({
    hostname, certificate: { data }, verificationResult: 'net::ERR_CERT_AUTHORITY_INVALID',
  }, resolve))
  return (async () => {
    const first = generate()
    assert.equal(await verify(first), 0)
    assert.equal(await verify(first), 0)
    assert.equal(await verify(generate()), -2)
    assert.equal(prompts, 1)
  })()
})
