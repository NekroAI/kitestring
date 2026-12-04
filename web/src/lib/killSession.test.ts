import { test } from 'node:test'
import assert from 'node:assert/strict'
import { activeKillReqs, canShowKill, defaultKillMode, formatKillToast, killBgCount, killDisabledReason, killHarnessLabel } from './killSession.ts'

const labels = {
  unsupported: '该会话不支持远程结束',
  offlineReason: '设备离线，无法远程结束',
}

test('canShowKill：已结束与后台占位会话不显示，其余显示', () => {
  assert.equal(canShowKill({ state: 'running', background: false }), true)
  assert.equal(canShowKill({ state: 'lost', background: false }), true)
  assert.equal(canShowKill({ state: 'ended', background: false }), false)
  assert.equal(canShowKill({ state: 'running', background: true }), false)
})

test('killDisabledReason：支持返回 null，不支持与离线返回对应文案', () => {
  assert.equal(killDisabledReason({ state: 'running', remote_kill: true }, labels), null)
  assert.equal(killDisabledReason({ state: 'running', remote_kill: false, remote_kill_reason: '该会话不支持远程结束' }, labels), '该会话不支持远程结束')
  assert.equal(killDisabledReason({ state: 'running', remote_kill: false, remote_kill_reason: '设备离线' }, labels), '设备离线，无法远程结束')
  assert.equal(killDisabledReason({ state: 'lost', remote_kill: false }, labels), '设备离线，无法远程结束')
  assert.equal(killDisabledReason({ state: 'running', remote_kill: false, remote_kill_reason: '后台服务版本过旧，更新后可使用' }, labels), '后台服务版本过旧，更新后可使用')
})

test('defaultKillMode：运行或待命默认收尾后结束，空闲或已预约默认立即结束', () => {
  assert.equal(defaultKillMode({ state: 'running' }), 'graceful')
  assert.equal(defaultKillMode({ state: 'waiting_reply', parked: true }), 'graceful')
  assert.equal(defaultKillMode({ state: 'waiting_reply', parked: false }), 'immediate')
  assert.equal(defaultKillMode({ state: 'running', offline_at: '2026-12-04T00:00:00Z' }), 'immediate')
  assert.equal(defaultKillMode({ state: 'running', kill_after_stop: true }), 'immediate')
})

test('activeKillReqs、killBgCount、killHarnessLabel 与 formatKillToast', () => {
  const reqs = activeKillReqs({
    requirements: [
      { code: 'R-1', title: '进行中', status: 'in_progress' },
      { code: 'R-2', title: '已完成', status: 'done' },
      { code: 'R-3', title: '待验收', status: 'review' },
      { code: 'R-4', title: '受阻', status: 'blocked' },
      { code: 'R-5', title: '已搁置', status: 'shelved' },
    ],
  })
  assert.deepEqual(
    reqs.map((r) => r.code),
    ['R-1', 'R-3', 'R-4'],
  )
  assert.equal(killBgCount({}), 0)
  assert.equal(killBgCount({ remote_kill_bg_count: 3 }), 3)
  assert.equal(
    killHarnessLabel({ tool: 'agy', client: 'cli' }, { agy: 'Antigravity' }, (n) => `${n} 命令行`),
    'Antigravity 命令行',
  )
  assert.equal(
    killHarnessLabel({ tool: 'claude', client: 'cli' }, { claude: 'Claude Code' }, (n) => `${n} 命令行`),
    'Claude Code',
  )
  assert.deepEqual(
    formatKillToast({
      result: 'exited',
      message: '已结束会话进程。',
      bg_detail: '已同时结束 2 个后台任务',
      terminal_detail: '已关闭对应 tmux 窗格',
    }),
    {
      title: '已结束会话进程。',
      description: '已同时结束 2 个后台任务；已关闭对应 tmux 窗格',
    },
  )
})
