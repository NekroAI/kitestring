'use strict'

const { X509Certificate } = require('node:crypto')
const { isIPv4 } = require('node:net')

function privateIP(host) {
  if (!isIPv4(host)) return false
  const [a, b] = host.split('.').map(Number)
  return a === 10 || a === 172 && b >= 16 && b <= 31 || a === 192 && b === 168
}

// Only the personal Studio leaf, never a CA or a generic invalid chain.
function fingerprint(host, pem) {
  if (!privateIP(host)) return
  try {
    const cert = new X509Certificate(pem)
    if (!cert.ca && cert.checkIP(host) && cert.subject === cert.issuer &&
        cert.verify(cert.publicKey) && cert.keyUsage?.includes('1.3.6.1.5.5.7.3.1') &&
        Date.parse(cert.validFrom) <= Date.now() && Date.now() < Date.parse(cert.validTo)) {
      return cert.fingerprint256.replaceAll(':', '')
    }
  } catch { return }
}

function verifyLan(storage, origin, pinned, confirm) {
  const host = new URL(origin).hostname
  if (!privateIP(host)) return
  let pending
  storage.setCertificateVerifyProc((request, done) => {
    if (request.hostname !== host) return done(-2)
    const hash = fingerprint(host, request.certificate.data)
    if (pinned() !== undefined) return done(hash && pinned() === hash ? 0 : -2)
    if (!hash || request.verificationResult !== 'net::ERR_CERT_AUTHORITY_INVALID') return done(-3)
    // Concurrent requests must all match the one fingerprint the user saw.
    pending ??= confirm(origin, hash.slice(0, 20).match(/.{4}/g).join(' '), hash)
      .finally(() => { pending = undefined })
    pending.then(() => done(pinned() === hash ? 0 : -2), () => done(-2))
  })
}

module.exports = { fingerprint, verifyLan }
