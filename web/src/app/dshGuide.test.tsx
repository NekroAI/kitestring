// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import type { ReactNode } from 'react'
import type { Device } from '../api/client'
import { qk } from '../api/queries'
import { t } from '../i18n'
import { TipProvider } from '../ui/base'
import { DeviceGuide } from './deviceGuide'
import { DeviceDshRow, DshHarnessSection } from './dshGuide'

function mkDev(patch: Partial<Device> = {}): Device {
  return {
    id: 'dev-win',
    name: 'nexus-win',
    hostname: 'nexus-pc',
    platform: 'windows/amd64',
    version: '0.10.3',
    revoked: false,
    online: true,
    supports_route: true,
    supports_auto_session: true,
    supports_rex_launch: true,
    supports_rex_install: true,
    supports_codex_rex_opts: true,
    supports_dsh_bridge: true,
    active_auto_sessions: 0,
    created_at: '2026-12-20T00:00:00Z',
    ...patch,
  }
}

function wrap(devices: Device[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } })
  qc.setQueryData(qk.devices, { devices })
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <TipProvider>{children}</TipProvider>
      </MemoryRouter>
    </QueryClientProvider>
  )
}

afterEach(() => cleanup())

describe('DSH 新用户接入与设备配置指引', () => {
  it('DeviceGuide：Windows 平台支持勾选 DSH 并展示简洁的 ks install dsh 步骤', () => {
    const dev = mkDev()
    render(<DeviceGuide open deviceId={dev.id} name={dev.name} token="kst_demo" initialPlatform="windows" onClose={() => {}} />, {
      wrapper: wrap([dev]),
    })

    // Windows 平台下 DSH 工具按钮可见且默认开启
    const dshBtn = screen.getByRole('button', { name: 'DSH' })
    expect(dshBtn.getAttribute('aria-pressed')).toBe('true')
    expect(screen.getByText(t.settings.devices.g.dsh)).toBeTruthy()
    expect(screen.getByText('ks install dsh')).toBeTruthy()

    // 取消勾选 DSH 后隐藏 DSH 步骤
    fireEvent.click(dshBtn)
    expect(dshBtn.getAttribute('aria-pressed')).toBe('false')
    expect(screen.queryByText(t.settings.devices.g.dsh)).toBeNull()
  })

  it('DeviceDshRow：未接入时默认展开 ks install dsh，旧版后台服务先提示 ks update，已接入默认折叠', () => {
    const unconn = mkDev({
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
    render(<DeviceDshRow d={unconn} />, { wrapper: wrap([unconn]) })
    expect(document.querySelector('[data-dsh-state="not_connected"]')).toBeTruthy()
    expect(document.querySelector('[data-device-dsh-steps="dev-win"]')).toBeTruthy()
    expect(screen.getByText('ks install dsh')).toBeTruthy()
    expect(screen.queryByText('ks update')).toBeNull()

    // 旧版后台服务：先提示 ks update 再 ks install dsh
    cleanup()
    const old = mkDev({ supports_dsh_bridge: false, tools: [] })
    render(<DeviceDshRow d={old} />, { wrapper: wrap([old]) })
    expect(document.querySelector('[data-dsh-state="old_daemon"]')).toBeTruthy()
    expect(screen.getByText('ks update')).toBeTruthy()
    expect(screen.getByText('ks install dsh')).toBeTruthy()

    // 已接入：默认折叠，点按钮可展开排查/移除命令
    cleanup()
    const conn = mkDev({
      tools: [
        {
          tool: 'dsh',
          installed: true,
          version: '0.3.0-rc.4',
          min_version_ok: true,
          auth_state: 'unknown',
          auth_source: 'auto',
          dsh_profiles: ['desktop'],
          dsh_connected_profiles: ['desktop'],
          checked_at: '2026-12-21T00:00:00Z',
        },
      ],
    })
    render(<DeviceDshRow d={conn} />, { wrapper: wrap([conn]) })
    expect(document.querySelector('[data-dsh-state="connected"]')).toBeTruthy()
    expect(document.querySelector('[data-device-dsh-steps="dev-win"]')).toBeNull()
    fireEvent.click(document.querySelector('[data-device-dsh-toggle="dev-win"]')!)
    expect(screen.getByText('ks install --status')).toBeTruthy()
  })

  it('DshHarnessSection：展示设备状态与 3 步快速配置指引，无设备时引导去设备设置', () => {
    const dev = mkDev({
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
    render(<DshHarnessSection />, { wrapper: wrap([dev]) })
    expect(document.querySelector('[data-dsh-harness-device="dev-win"]')).toBeTruthy()
    expect(document.querySelector('[data-dsh-quickstart]')).toBeTruthy()
    expect(screen.getByText('ks install dsh')).toBeTruthy()
    expect(screen.getByText('ks install dsh --dsh-profile desktop')).toBeTruthy()

    cleanup()
    render(<DshHarnessSection />, { wrapper: wrap([]) })
    expect(screen.getByText(t.settings.harness.dshGuide.addDeviceLink)).toBeTruthy()
  })
})
