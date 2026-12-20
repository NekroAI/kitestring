import { test } from 'node:test'
import assert from 'node:assert/strict'
import type { Device, Session } from '../api/client.ts'
import {
  authActions,
  checkDeviceToolReady,
  defaultToolFor,
  deviceHarness,
  effectiveMaxConcurrent,
  manualStartCommand,
  nextStep,
  onDeviceSwitch,
  parseCodexAutoCompactLimit,
  pickQuickReviewerTarget,
  replaceDevice,
  resolvePmDevice,
  rexView,
  sortDevicesForTool,
  startFeedback,
  toolShownByDefault,
  type HarnessStatus,
} from './autoSession.ts'

function mkH(tool: 'agy' | 'codex' | 'claude', patch: Partial<HarnessStatus> = {}): HarnessStatus {
  return {
    tool,
    installed: true,
    version: '1.0.0',
    version_ok: true,
    probed: true,
    auth_state: 'logged_in',
    auth_source: 'auto',
    auto_enabled: true,
    auto_is_default: tool === 'agy',
    auto_compact_enabled: false,
    auto_compact_supported: tool === 'agy',
    codex_full_access: false,
    codex_full_access_supported: tool === 'codex',
    codex_auto_compact_supported: tool === 'codex',
    launch_mode: tool === 'agy' ? 'acp' : tool === 'codex' ? 'exec' : 'rex',
    launch_modes: tool === 'codex' ? ['rex', 'exec'] : tool === 'agy' ? ['acp'] : ['rex'],
    launch_mode_set: false,
    needs_rex: tool === 'claude',
    ready: true,
    ...patch,
  }
}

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
    supports_rex_install: true,
    supports_rex_launch: true,
    supports_codex_rex_opts: true,
    supports_dsh_bridge: true,
    harness: [mkH('agy'), mkH('codex'), mkH('claude')],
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

test('并发上限默认 3、范围 1～32', () => {
  assert.equal(effectiveMaxConcurrent(undefined), 3)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 0 }), 3)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: -1 }), 3)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 1 }), 1)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 32 }), 32)
  assert.equal(effectiveMaxConcurrent({ max_concurrent: 40 }), 32)
})

test('能否开启只读 Hub 给的 harness：Claude 不再写死为仅观察', () => {
  const d = mkDevice()
  assert.equal(checkDeviceToolReady(d, 'claude').ready, true)
  assert.equal(checkDeviceToolReady(d, 'agy').ready, true)
  const blocked = mkDevice({ harness: [mkH('claude', { ready: false, block: 'rex_not_ready', reason: 'Hub 原文' })] })
  const r = checkDeviceToolReady(blocked, 'claude')
  assert.equal(r.ready, false)
  assert.equal(r.block, 'rex_not_ready')
  assert.equal(r.reason, 'Hub 原文')
  // 不看 tools 快照自己推断：快照里装着、harness 说不可用，以 harness 为准
  assert.equal(checkDeviceToolReady(mkDevice({ harness: [mkH('agy', { ready: false, block: 'disabled' })] }), 'agy').block, 'disabled')
})

test('Hub 没给某工具的状态时兜底为不可用', () => {
  assert.equal(deviceHarness(mkDevice({ harness: [] }), 'codex').ready, false)
  assert.equal(deviceHarness(mkDevice({ harness: [] }), 'codex').block, 'not_probed')
  assert.equal(deviceHarness(mkDevice({ harness: [], online: false }), 'codex').block, 'offline')
})

test('登录标记：已登录只在未知时可标；未登录随时可标；有标记可恢复', () => {
  assert.deepEqual(authActions(mkH('agy', { auth_state: 'unknown' })), { markIn: true, markOut: true, restore: false })
  assert.deepEqual(authActions(mkH('agy', { auth_state: 'logged_out' })), { markIn: false, markOut: true, restore: false })
  assert.deepEqual(authActions(mkH('agy', { auth_state: 'logged_in', auth_source: 'manual', manual_auth_state: 'logged_in' })), {
    markIn: false,
    markOut: true,
    restore: true,
  })
  assert.deepEqual(authActions(mkH('agy', { auth_state: 'logged_out', auth_source: 'manual', manual_auth_state: 'logged_out' })), {
    markIn: false,
    markOut: false,
    restore: true,
  })
  // 保存过「已登录」、检测到已退出：不能再标已登录
  assert.equal(authActions(mkH('codex', { auth_state: 'logged_out', manual_auth_state: 'logged_in', manual_ignored: true })).markIn, false)
})

test('下一步：Rex 未就绪跳到 Rex、未允许给开关、状态未知可检测或标记、离线不给', () => {
  assert.equal(nextStep(mkH('claude', { ready: false, block: 'rex_not_ready' })), 'rex')
  assert.equal(nextStep(mkH('codex', { ready: false, block: 'disabled' })), 'enable')
  assert.equal(nextStep(mkH('codex', { ready: false, block: 'auth_unknown' })), 'probe_mark')
  assert.equal(nextStep(mkH('codex', { ready: false, block: 'not_installed' })), 'probe')
  assert.equal(nextStep(mkH('codex', { ready: false, block: 'offline' })), 'none')
  assert.equal(nextStep(mkH('codex')), 'none')
})

test('Harness 页默认只列装了或设置过的设备', () => {
  assert.equal(toolShownByDefault(mkH('claude', { installed: false, auto_is_default: true })), false)
  assert.equal(toolShownByDefault(mkH('claude', { installed: true })), true)
  assert.equal(toolShownByDefault(mkH('codex', { installed: false, auto_is_default: false })), true)
  assert.equal(toolShownByDefault(mkH('codex', { installed: false, auto_is_default: true, manual_auth_state: 'logged_out' })), true)
  assert.equal(toolShownByDefault(mkH('codex', { installed: false, auto_is_default: true, launch_mode_set: true })), true)
})

test('Rex：未安装给安装、服务未运行给启动、离线和旧版本不可点、安装中锁住', () => {
  const rex = (patch: Record<string, unknown>) => ({ state: 'not_installed', checked_at: '2026-12-06T00:00:00Z', in_path: false, installable: true, ...patch }) as never
  const base = { supports_rex_install: true, supports_rex_launch: true }
  let v = rexView(mkDevice({ ...base, rex: rex({}) }))
  assert.equal(v.action, 'install')
  assert.equal(v.disabled, '')
  v = rexView(mkDevice({ ...base, rex: rex({ state: 'server_stopped' }) }))
  assert.equal(v.action, 'start_server')
  v = rexView(mkDevice({ ...base, online: false, rex: rex({}) }))
  assert.equal(v.disabled, 'offline')
  v = rexView(mkDevice({ ...base, supports_rex_install: false, rex: rex({}) }))
  assert.equal(v.disabled, 'old')
  v = rexView(mkDevice({ ...base, rex: rex({ installable: false }) }))
  assert.equal(v.disabled, 'not_installable')
  v = rexView(mkDevice({ ...base, rex: rex({ install: { req_id: 'q1', action: 'install', phase: 'downloading', updated_at: '2026-12-06T00:00:00Z' } }) }))
  assert.equal(v.busy, true)
  assert.equal(v.state, 'installing')
  assert.equal(v.disabled, 'busy')
  v = rexView(mkDevice({ ...base, rex: rex({ install: { req_id: 'q1', action: 'install', phase: 'failed', updated_at: '2026-12-06T00:00:00Z', commands: ['x'] } }) }))
  assert.equal(v.result, 'failed')
  assert.equal(v.action, 'install')
  assert.equal(v.busy, false)
  v = rexView(mkDevice({ ...base, rex: rex({ state: 'ready', version: '1.2.0' }) }))
  assert.equal(v.ready, true)
  assert.equal(v.action, null)
  assert.equal(rexView(mkDevice({ platform: 'windows/amd64' })).windows, true)
})

test('PATCH 返回的设备替换缓存里的同一台，其他设备不动', () => {
  const a = mkDevice({ id: 'a' })
  const b = mkDevice({ id: 'b' })
  const b2 = mkDevice({ id: 'b', harness: [mkH('codex', { auto_enabled: false, ready: false, block: 'disabled' })] })
  const out = replaceDevice([a, b], b2)!
  assert.equal(out[0], a)
  assert.equal(out[1], b2)
  assert.equal(replaceDevice(undefined, b2), undefined)
})

test('新建会话：设备上默认挑能开启的工具，都不行时不预选未安装的 Antigravity', () => {
  const onlyCodex = mkDevice({
    harness: [mkH('agy', { installed: false, ready: false, block: 'not_installed' }), mkH('codex'), mkH('claude', { ready: false, block: 'rex_not_ready' })],
  })
  assert.equal(defaultToolFor(onlyCodex), 'codex')
  const none = mkDevice({ harness: [mkH('agy', { installed: false, ready: false, block: 'not_installed' }), mkH('codex', { installed: false, ready: false }), mkH('claude', { installed: false, ready: false })] })
  assert.equal(defaultToolFor(none), '')
  assert.equal(defaultToolFor(undefined), '')
})

test('新建会话：切换设备重算工具、清掉目录和模型；明确选过的工具保留', () => {
  const agyOnly = mkDevice({ id: 'A', harness: [mkH('agy'), mkH('codex', { installed: false, ready: false }), mkH('claude', { installed: false, ready: false })] })
  const claudeBox = mkDevice({ id: 'B', harness: [mkH('agy', { installed: false, ready: false }), mkH('codex', { ready: false, block: 'disabled' }), mkH('claude')] })
  const auto = onDeviceSwitch({ tool: 'agy', toolExplicit: false, cwd: '/Users/a/proj', model: 'gemini-x' }, claudeBox)
  assert.deepEqual(auto, { tool: 'claude', toolExplicit: false, cwd: '', model: '' })
  const kept = onDeviceSwitch({ tool: 'claude', toolExplicit: true, cwd: 'D:\\proj', model: 'opus' }, agyOnly)
  assert.deepEqual(kept, { tool: 'claude', toolExplicit: true, cwd: '', model: '' })
  assert.equal(checkDeviceToolReady(agyOnly, kept.tool).ready, false)
  // 先选工具时可用设备排前面
  assert.deepEqual(sortDevicesForTool([agyOnly, claudeBox], 'claude').map((d) => d.id), ['B', 'A'])
})

test('开启后的反馈按 stage 区分', () => {
  assert.deepEqual(startFeedback({ status: 'pending_approval', decision_code: 'D-1' }), { kind: 'pending', code: 'D-1' })
  assert.equal(startFeedback({ status: 'started', stage: 'online', session_key: 'k', device_name: 'B' }).kind, 'online')
  assert.deepEqual(startFeedback({ status: 'started', stage: 'terminal_created', launch: 'rex', terminal: 'ks-dev', device_name: 'B' }), {
    kind: 'terminal',
    device: 'B',
    terminal: 'ks-dev',
  })
  assert.equal(startFeedback({ status: 'started', stage: 'needs_user', terminal: 't', message: '等待信任目录' }).kind, 'needs_user')
  assert.equal(startFeedback({ status: 'started', stage: 'failed', message: 'x' }).kind, 'failed')
  assert.equal(startFeedback({ status: 'started', online: true }).kind, 'online')
  assert.equal(startFeedback({ status: 'started' }, 'A').kind, 'accepted')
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
  const d2 = mkDevice({ id: 'dev-2', name: 'nexus-win', online: false, harness: [mkH('agy', { ready: false, block: 'offline' }), mkH('codex', { ready: false, block: 'offline' })] })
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

test('parseCodexAutoCompactLimit 支持留空、250k、250000、250,000、0.25m 并拒绝非法或越界输入', () => {
  assert.deepEqual(parseCodexAutoCompactLimit(''), { ok: true, value: 0 })
  assert.deepEqual(parseCodexAutoCompactLimit('   '), { ok: true, value: 0 })
  assert.deepEqual(parseCodexAutoCompactLimit('250k'), { ok: true, value: 250_000 })
  assert.deepEqual(parseCodexAutoCompactLimit('250K'), { ok: true, value: 250_000 })
  assert.deepEqual(parseCodexAutoCompactLimit('250 k'), { ok: true, value: 250_000 })
  assert.deepEqual(parseCodexAutoCompactLimit('250000'), { ok: true, value: 250_000 })
  assert.deepEqual(parseCodexAutoCompactLimit('250,000'), { ok: true, value: 250_000 })
  assert.deepEqual(parseCodexAutoCompactLimit('0.25m'), { ok: true, value: 250_000 })
  assert.deepEqual(parseCodexAutoCompactLimit('250.5k'), { ok: true, value: 250_500 })
  assert.equal(parseCodexAutoCompactLimit('250.1234k').ok, false)
  assert.equal(parseCodexAutoCompactLimit('0').ok, false)
  assert.equal(parseCodexAutoCompactLimit('999').ok, false)
  assert.equal(parseCodexAutoCompactLimit('20m').ok, false)
  assert.equal(parseCodexAutoCompactLimit('-250k').ok, false)
  assert.equal(parseCodexAutoCompactLimit('abc').ok, false)
})
