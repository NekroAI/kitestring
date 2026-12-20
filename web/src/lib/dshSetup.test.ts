import { test } from 'node:test'
import assert from 'node:assert/strict'
import { evalDshDevice, dshStatusTone } from './dshSetup.ts'

test('evalDshDevice：离线、旧版后台服务、未安装、未初始化、未接入与已接入六类状态准确分类', () => {
  assert.equal(evalDshDevice({ online: false, revoked: false, supports_dsh_bridge: true }).state, 'offline')

  const old = evalDshDevice({ online: true, revoked: false, supports_dsh_bridge: false })
  assert.equal(old.state, 'old_daemon')
  assert.equal(old.needsUpdate, true)
  assert.equal(dshStatusTone(old.state), 'wait')

  const notInst = evalDshDevice({
    online: true,
    revoked: false,
    supports_dsh_bridge: true,
    tools: [{ tool: 'dsh', installed: false, min_version_ok: false, auth_state: 'unknown', auth_source: 'auto', checked_at: '2026-12-21T00:00:00Z' }],
  })
  assert.equal(notInst.state, 'not_installed')
  assert.equal(dshStatusTone(notInst.state), 'neutral')

  const noProf = evalDshDevice({
    online: true,
    revoked: false,
    supports_dsh_bridge: true,
    tools: [{ tool: 'dsh', installed: true, version: '0.3.0-rc.4', min_version_ok: true, auth_state: 'unknown', auth_source: 'auto', checked_at: '2026-12-21T00:00:00Z' }],
  })
  assert.equal(noProf.state, 'not_initialized')
  assert.equal(noProf.version, '0.3.0-rc.4')

  const unconn = evalDshDevice({
    online: true,
    revoked: false,
    supports_dsh_bridge: true,
    tools: [
      {
        tool: 'dsh',
        installed: true,
        version: '0.3.0-rc.4',
        min_version_ok: true,
        auth_state: 'unknown',
        auth_source: 'auto',
        dsh_profiles: ['desktop'],
        checked_at: '2026-12-21T00:00:00Z',
      },
    ],
  })
  assert.equal(unconn.state, 'not_connected')
  assert.deepEqual(unconn.pending, ['desktop'])

  const conn = evalDshDevice({
    online: true,
    revoked: false,
    supports_dsh_bridge: true,
    tools: [
      {
        tool: 'dsh',
        installed: true,
        version: '0.3.0-rc.4',
        min_version_ok: true,
        auth_state: 'unknown',
        auth_source: 'auto',
        dsh_profiles: ['desktop', 'web'],
        dsh_connected_profiles: ['desktop'],
        checked_at: '2026-12-21T00:00:00Z',
      },
    ],
  })
  assert.equal(conn.state, 'connected')
  assert.deepEqual(conn.connected, ['desktop'])
  assert.deepEqual(conn.pending, ['web'])
  assert.equal(dshStatusTone(conn.state), 'run')
})
