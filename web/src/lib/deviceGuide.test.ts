import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_TOOLS,
  DSH_STATUS_CMD,
  DSH_UNINSTALL_CMD,
  DSH_UPDATE_CMD,
  defaultPlatform,
  devicePlatformOf,
  dshCmd,
  dshSupported,
  installCmd,
  isLoopback,
  loginCmd,
  toolsCmd,
  TOKEN_PLACEHOLDER,
} from './deviceGuide.ts'

test('macOS 与 Linux 安装命令为单行，装完后当前终端立即可用 ks', () => {
  const want = 'curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/main/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"'
  assert.equal(installCmd('mac'), want)
  assert.equal(installCmd('linux'), want)
  assert.equal(installCmd('mac').includes('\n'), false)
  assert.equal(installCmd('linux').includes('\n'), false)
})

test('登录命令带完整令牌；重开指引没有令牌时写占位', () => {
  assert.equal(loginCmd('https://ks.example.com', 'kst_abc'), 'ks login --hub https://ks.example.com --token kst_abc')
  assert.equal(loginCmd('https://ks.example.com', null), `ks login --hub https://ks.example.com --token ${TOKEN_PLACEHOLDER}`)
})

test('默认全选全部四个 Harness，macOS / Linux / Windows 均支持 DSH（R-552）', () => {
  assert.deepEqual(DEFAULT_TOOLS, ['claude', 'codex', 'agy', 'dsh'])
  assert.equal(toolsCmd(DEFAULT_TOOLS), 'ks install')
  assert.equal(dshSupported('mac'), true)
  assert.equal(dshSupported('linux'), true)
  assert.equal(dshSupported('windows'), true)
  // 手动取消任一 Harness
  assert.equal(toolsCmd(DEFAULT_TOOLS.filter((t) => t !== 'agy')), 'ks install claude codex daemon')
  assert.equal(toolsCmd(DEFAULT_TOOLS.filter((t) => t !== 'codex')), 'ks install claude agy daemon')
  assert.equal(toolsCmd(DEFAULT_TOOLS.filter((t) => t !== 'claude')), 'ks install codex agy daemon')
  assert.equal(toolsCmd(DEFAULT_TOOLS.filter((t) => t !== 'dsh')), 'ks install')
})

test('ks install 全选时用默认命令，部分勾选时只装对应目标加 daemon', () => {
  assert.equal(toolsCmd(['claude', 'codex', 'agy']), 'ks install')
  assert.equal(toolsCmd(['claude', 'codex']), 'ks install claude codex daemon')
  assert.equal(toolsCmd(['claude']), 'ks install claude daemon')
  assert.equal(toolsCmd(['codex', 'dsh']), 'ks install codex daemon')
  assert.equal(toolsCmd(['dsh']), 'ks install daemon')
  assert.equal(toolsCmd(['agy']), 'ks install agy daemon')
})

test('DSH 插件统一通过内嵌命令 ks install dsh 接入，并支持指定配置与状态检查', () => {
  assert.equal(dshCmd(), 'ks install dsh')
  assert.equal(dshCmd('desktop'), 'ks install dsh --dsh-profile desktop')
  assert.equal(dshCmd('web'), 'ks install dsh --dsh-profile web')
  assert.equal(DSH_UPDATE_CMD, 'ks update')
  assert.equal(DSH_STATUS_CMD, 'ks install --status')
  assert.equal(DSH_UNINSTALL_CMD, 'ks uninstall dsh')
})

test('回环地址要提示换成局域网地址', () => {
  for (const h of ['localhost', '127.0.0.1', '[::1]', 'app.localhost', '0.0.0.0']) assert.equal(isLoopback(h), true, h)
  for (const h of ['ks.example.com', '192.168.1.5', 'host.docker.internal']) assert.equal(isLoopback(h), false, h)
})

test('默认平台与设备平台识别准确', () => {
  assert.equal(defaultPlatform('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)'), 'mac')
  assert.equal(defaultPlatform('Mozilla/5.0 (X11; Linux x86_64)'), 'linux')
  assert.equal(defaultPlatform('Mozilla/5.0 (Windows NT 10.0; Win64; x64)'), 'windows')
  assert.equal(devicePlatformOf('windows/amd64'), 'windows')
  assert.equal(devicePlatformOf('darwin/arm64'), 'mac')
  assert.equal(devicePlatformOf('linux/amd64'), 'linux')
  assert.equal(devicePlatformOf(''), null)
})

test('Windows：PowerShell 一行安装，日志在 ~\\.kitestring，支持 DSH', async () => {
  const { dshSupported, logHint } = await import('./deviceGuide.ts')
  assert.equal(installCmd('windows'), 'irm https://raw.githubusercontent.com/NekroAI/kitestring/main/scripts/install.ps1 | iex')
  assert.equal(logHint('windows'), '~\\.kitestring\\logs\\daemon.log')
  assert.equal(dshSupported('windows'), true)
  assert.equal(dshSupported('linux'), true)
})
