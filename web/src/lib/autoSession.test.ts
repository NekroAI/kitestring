import { test } from 'node:test'
import assert from 'node:assert/strict'
import type { Device, Session } from '../api/client.ts'
import {
  checkDeviceToolReady,
  effectiveMaxConcurrent,
  effectiveToolAuthState,
  effectiveToolAutoEnabled,
  manualStartCommand,
  pickQuickReviewerTarget,
  resolvePmDevice,
} from './autoSession.ts'

function mkDevice(patch: Partial<Device> = {}): Device {
  return {
    id: 'dev-1',
    name: 'nexus-mini',
    hostname: 'nexus-mini',
    platform: 'darwin/arm64',
    version: '0.20.0',
    online: true,
    revoked: false,
    created_at: '2026-12-06T00:00:00Z',
    active_auto_sessions: 0,
    supports_route: true,
    supports_auto_session: true,
    tools: [
      {
        tool: 'agy',
        installed: true,
        version: '1.5.25',
        min_version_ok: true,
        auth_state: 'logged_in',
        auth_source: 'auto',
        checked_at: '2026-12-06T00:00:00Z',
      },
      {
        tool: 'codex',
        installed: true,
        version: '0.173.0',
        min_version_ok: true,
        auth_state: 'logged_in',
        auth_source: 'auto',
        checked_at: '2026-12-06T00:00:00Z',
      },
      {
        tool: 'claude',
        installed: true,
        version: '2.1.326',
        min_version_ok: true,
        auth_state: 'logged_in',
        auth_source: 'auto',
        checked_at: '2026-12-06T00:00:00Z',
      },
    ],
    ...patch,
  }
}

test('默认开关与上限：agy 默认开、codex 默认关、claude 始终关、并发默认 3', () => {
  assert.equal(effectiveToolAutoEnabled('agy', undefined), true)
  assert.equal(effectiveToolAutoEnabled('codex', undefined), false)
  assert.equal(effectiveToolAutoEnabled('claude', { tools: { claude: { auto_enabled: true } } }), false)
  assert.equal(effectiveToolAutoEnabled('codex', { tools: { codex: { auto_enabled: true } } }), true)
  assert.equal(effectiveMaxConcurrent(undefined), 3)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 0 }), 3)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: -1 }), 3)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 1 }), 1)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 16 }), 16)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 32 }), 32)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 40 }), 32)
})

test('登录状态结合手动覆盖计算', () => {
  const d = mkDevice({
    tools: [
      {
        tool: 'agy',
        installed: true,
        version: '1.5.25',
        min_version_ok: true,
        auth_state: 'unknown',
        auth_source: 'auto',
        checked_at: '2026-12-06T00:00:00Z',
      },
    ],
  })
  assert.deepEqual(effectiveToolAuthState('agy', d.tools?.[0], undefined), { state: 'unknown', source: 'auto' })
  assert.equal(checkDeviceToolReady(d, 'agy').kind, 'unknown_auth')

  const overridden = mkDevice({
    ...d,
    tool_config: { tools: { agy: { manual_auth_state: 'logged_in' } } },
  })
  assert.deepEqual(effectiveToolAuthState('agy', overridden.tools?.[0], overridden.tool_config), {
    state: 'logged_in',
    source: 'manual',
  })
  assert.equal(checkDeviceToolReady(overridden, 'agy').ready, true)
})

test('checkDeviceToolReady 各类不可用原因准确区分', () => {
  assert.equal(checkDeviceToolReady(mkDevice(), 'agy').ready, true)
  assert.equal(checkDeviceToolReady(mkDevice(), 'codex').kind, 'off')
  assert.equal(checkDeviceToolReady(mkDevice(), 'claude').kind, 'observe')
  assert.equal(checkDeviceToolReady(mkDevice({ online: false }), 'agy').kind, 'offline')
  assert.equal(checkDeviceToolReady(mkDevice({ supports_auto_session: false }), 'agy').kind, 'old')
})

test('resolvePmDevice 严格只选项目主调度所在设备（D-11072 #2）', () => {
  const d1 = mkDevice({ id: 'dev-1', name: 'nexus-mini' })
  const d2 = mkDevice({ id: 'dev-2', name: 'nexus-win' })
  const pmSess = {
    key: 'claude:pm-1',
    role: 'pm',
    project_id: 'proj-1',
    device_id: 'dev-2',
    state: 'parked',
    last_active_at: '2026-12-06T08:00:00Z',
  } as unknown as Session

  assert.equal(resolvePmDevice('proj-1', [pmSess], [d1, d2]).device?.id, 'dev-2')
  assert.equal(resolvePmDevice('proj-1', [], [d1, d2]).device, undefined)
  assert.ok(resolvePmDevice('proj-1', [], [d1, d2]).reason?.includes('主调度'))
})

test('pickQuickReviewerTarget 优先主调度设备，退回任意可用设备', () => {
  const d1 = mkDevice({ id: 'dev-1', name: 'nexus-mini', online: true })
  const d2 = mkDevice({ id: 'dev-2', name: 'nexus-win', online: false })
  const pmOnD2 = {
    key: 'claude:pm-1',
    role: 'pm',
    project_id: 'proj-1',
    device_id: 'dev-2',
    state: 'parked',
    last_active_at: '2026-12-06T08:00:00Z',
  } as unknown as Session
  const target = pickQuickReviewerTarget('proj-1', [pmOnD2], [d1, d2])
  assert.equal(target?.device.id, 'dev-1')
  assert.equal(target?.tool, 'agy')
})

test('manualStartCommand 按工具生成手动开启命令', () => {
  assert.ok(manualStartCommand('claude', 'dev', 'kitestring').startsWith('claude '))
  assert.ok(manualStartCommand('codex', 'reviewer', 'kitestring').startsWith('codex '))
  assert.ok(manualStartCommand('agy', 'pm', 'kitestring').startsWith('agy -i '))
})
