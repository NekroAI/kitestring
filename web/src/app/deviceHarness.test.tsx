// @vitest-environment jsdom
// 按设备配置 Harness：两个设置入口读同一份 device.harness、改同一项；Rex 安装反馈；新建会话切换设备时重算工具。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api, type Device } from '../api/client'
import { qk } from '../api/queries'
import { TipProvider } from '../ui/base'
import { t } from '../i18n'
import type { HarnessStatus } from '../lib/autoSession'
import { DeviceToolRow, HarnessDeviceList, RexPanel } from './deviceHarness'
import { NewSessionDrawer } from './NewSessionDrawer'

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
    auto_is_default: false,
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
    id: 'dev-b',
    name: 'nexus-b',
    hostname: 'nexus-b',
    platform: 'darwin/arm64',
    version: '0.21.0',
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
    harness: [mkH('agy', { installed: false, ready: false, block: 'not_installed', auto_is_default: true }), mkH('codex'), mkH('claude')],
    rex: { state: 'ready', version: '1.2.0', checked_at: '2026-12-06T00:00:00Z', in_path: true, installable: true },
    ...patch,
  }
}

function setup(devices: Device[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } })
  qc.setQueryData(qk.devices, { devices })
  qc.setQueryData(qk.sessions, { sessions: [], devices })
  qc.setQueryData(qk.projects, { projects: [], workspaces: [] })
  const Wrapper = ({ children }: { children: ReactNode }) => (
    <TipProvider>
      <QueryClientProvider client={qc}>
        <MemoryRouter>{children}</MemoryRouter>
      </QueryClientProvider>
    </TipProvider>
  )
  return { qc, Wrapper }
}

const ok = <T,>(data: T) => ({ data, error: undefined, response: new Response(null, { status: 200 }) }) as never

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('两个设置入口共用同一份设备状态', () => {
  it('在「设置 → Harness」关掉 Codex 自动开启，设备页同一行随之更新，只发 PATCH 且只带改动的字段', async () => {
    const dev = mkDevice()
    const { qc, Wrapper } = setup([dev])
    const after = mkDevice({ harness: [dev.harness![0], mkH('codex', { auto_enabled: false, ready: false, block: 'disabled' }), dev.harness![2]] })
    const patchSpy = vi.spyOn(api, 'PATCH').mockResolvedValue(ok(after))
    const putSpy = vi.spyOn(api, 'PUT')

    function Both() {
      const d = (qc.getQueryData(qk.devices) as { devices: Device[] }).devices[0]
      return (
        <>
          <div data-testid="device-page">
            <DeviceToolRow d={d} tool="codex" />
          </div>
          <div data-testid="harness-page">
            <HarnessDeviceList tool="codex" />
          </div>
        </>
      )
    }
    const v = render(<Both />, { wrapper: Wrapper })
    const harnessSwitch = within(screen.getByTestId('harness-page')).getByRole('switch')
    expect(harnessSwitch.getAttribute('aria-checked')).toBe('true')
    await act(async () => {
      fireEvent.click(harnessSwitch)
    })
    expect(putSpy).not.toHaveBeenCalled()
    expect(patchSpy).toHaveBeenCalledTimes(1)
    const [path, init] = patchSpy.mock.calls[0] as unknown as [string, { body: unknown; params: { path: { id: string } } }]
    expect(path).toBe('/api/devices/{id}/tool-settings')
    expect(init.params.path.id).toBe('dev-b')
    expect(init.body).toEqual({ tool: 'codex', auto: 'off' })
    // 缓存里两份（设备列表、会话列表附带的设备）都换成 PATCH 返回的设备
    expect((qc.getQueryData(qk.devices) as { devices: Device[] }).devices[0]).toEqual(after)
    expect((qc.getQueryData(qk.sessions) as { devices: Device[] }).devices[0]).toEqual(after)
    v.rerender(<Both />)
    const devRow = screen.getByTestId('device-page')
    expect(within(devRow).getByRole('switch', { name: `nexus-b Codex ${t.settings.devices.tools.autoLabel}` }).getAttribute('aria-checked')).toBe('false')
    expect(within(devRow).getByText(t.settings.devices.tools.block.disabled)).toBeTruthy()
    expect(within(screen.getByTestId('harness-page')).getByRole('switch').getAttribute('aria-checked')).toBe('false')
  })

  it('Harness 页默认只列装了或设置过的设备，可展开看全部', () => {
    const a = mkDevice({ id: 'a', name: 'only-agy', harness: [mkH('agy'), mkH('codex', { installed: false, auto_is_default: true, auto_enabled: false, ready: false, block: 'disabled' }), mkH('claude', { installed: false, auto_is_default: true, auto_enabled: false, ready: false, block: 'disabled' })] })
    const b = mkDevice({ id: 'b', name: 'with-claude' })
    const { Wrapper } = setup([a, b])
    render(<HarnessDeviceList tool="claude" />, { wrapper: Wrapper })
    expect(screen.queryByText('only-agy')).toBeNull()
    expect(screen.getByText('with-claude')).toBeTruthy()
    fireEvent.click(screen.getByText(t.settings.devices.harnessDevices.showAll(2)))
    expect(screen.getByText('only-agy')).toBeTruthy()
  })

  it('Codex 未单独选择启动方式时写明沿用原有方式并推荐 Rex，Claude 不再显示仅观察', () => {
    const d = mkDevice()
    const { Wrapper } = setup([d])
    render(
      <>
        <DeviceToolRow d={d} tool="codex" />
        <DeviceToolRow d={d} tool="claude" />
      </>,
      { wrapper: Wrapper },
    )
    const exec = document.querySelector('[data-launch-option="exec"]')!
    expect(exec.getAttribute('aria-checked')).toBe('true')
    expect(document.querySelector('[data-launch-option="rex"]')!.textContent).toContain(t.settings.devices.tools.recommended)
    expect(document.querySelector('[data-launch-unset]')).toBeTruthy()
    expect(screen.queryByText('仅观察')).toBeNull()
    const claudeRow = document.querySelector('[data-device-tool-row="claude"]') as HTMLElement
    expect(within(claudeRow).getByRole('switch').hasAttribute('disabled')).toBe(false)
  })

  it('Rex 未就绪时给出原因和「查看 Rex」', () => {
    const d = mkDevice({
      rex: { state: 'not_installed', checked_at: '2026-12-06T00:00:00Z', in_path: false, installable: true },
      harness: [mkH('agy'), mkH('codex'), mkH('claude', { ready: false, block: 'rex_not_ready' })],
    })
    const { Wrapper } = setup([d])
    const go = vi.fn()
    render(<DeviceToolRow d={d} tool="claude" onGoRex={go} />, { wrapper: Wrapper })
    expect(screen.getByText(`${t.settings.devices.tools.block.rex_not_ready}（${t.settings.devices.rex.state.not_installed}）`)).toBeTruthy()
    fireEvent.click(screen.getByText(t.settings.devices.tools.goRex))
    expect(go).toHaveBeenCalled()
  })
})

describe('Rex 安装', () => {
  const rexBase = { checked_at: '2026-12-06T00:00:00Z', in_path: false, installable: true, platform: 'windows_amd64' }

  it('确认框写明设备、渠道、安装位置、权限，可选自动运行；确认后发安装请求', async () => {
    const d = mkDevice({ name: 'win-box', platform: 'windows/amd64', rex: { ...rexBase, state: 'not_installed' } })
    const { Wrapper } = setup([d])
    const post = vi.spyOn(api, 'POST').mockResolvedValue(ok({ ...d, rex: { ...d.rex!, state: 'installing' } }))
    render(<RexPanel d={d} />, { wrapper: Wrapper })
    fireEvent.click(screen.getByText(t.settings.devices.rex.install))
    const dialog = document.querySelector('[data-rex-dialog="install"]') as HTMLElement
    expect(dialog).toBeTruthy()
    expect(within(dialog).getByText('win-box')).toBeTruthy()
    expect(within(dialog).getByText(t.settings.devices.rex.channelStable)).toBeTruthy()
    expect(within(dialog).getByText(t.settings.devices.rex.locationWindows)).toBeTruthy()
    expect(within(dialog).getByText(t.settings.devices.rex.permissionUser)).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('checkbox'))
    await act(async () => {
      fireEvent.click(document.querySelector('[data-rex-confirm="install"]')!)
    })
    const [path, init] = post.mock.calls[0] as unknown as [string, { body: unknown }]
    expect(path).toBe('/api/devices/{id}/rex')
    expect(init.body).toEqual({ action: 'install', persist: false })
  })

  it('安装中锁住按钮并显示进度；失败给出原因、可复制命令、官方说明和重试', () => {
    const busy = mkDevice({ rex: { ...rexBase, state: 'installing', install: { req_id: 'q1', action: 'install', phase: 'downloading', updated_at: '2026-12-06T00:00:00Z' } } })
    const { Wrapper } = setup([busy])
    const v = render(<RexPanel d={busy} />, { wrapper: Wrapper })
    expect(screen.getByText(t.settings.devices.rex.phase.downloading)).toBeTruthy()
    expect((document.querySelector('[data-rex-action]') as HTMLButtonElement).disabled).toBe(true)

    const failed = mkDevice({
      rex: {
        ...rexBase,
        state: 'not_installed',
        install: { req_id: 'q1', action: 'install', phase: 'failed', message: '校验未通过', commands: ['rex server install --user'], doc_url: 'https://docs.example.com/rex', updated_at: '2026-12-06T00:00:00Z' },
      },
    })
    v.rerender(<RexPanel d={failed} />)
    expect(screen.getByText('校验未通过')).toBeTruthy()
    expect(screen.getByText('rex server install --user')).toBeTruthy()
    expect(screen.getByText(t.settings.devices.rex.doc).closest('a')!.getAttribute('href')).toBe('https://docs.example.com/rex')
    const retry = screen.getByText(t.settings.devices.rex.retry).closest('button')!
    expect(retry.disabled).toBe(false)
  })

  it('离线设备可以看到 Rex 情况但不能安装；服务未运行时给「启动 Rex 服务」', () => {
    const off = mkDevice({ online: false, rex: { ...rexBase, state: 'not_installed' } })
    const { Wrapper } = setup([off])
    const v = render(<RexPanel d={off} />, { wrapper: Wrapper })
    expect((document.querySelector('[data-rex-action]') as HTMLButtonElement).disabled).toBe(true)
    expect(document.querySelector('[data-rex-disabled="offline"]')).toBeTruthy()
    const stopped = mkDevice({ rex: { ...rexBase, state: 'server_stopped' } })
    v.rerender(<RexPanel d={stopped} />)
    expect(screen.getByText(t.settings.devices.rex.start)).toBeTruthy()
  })

  it('窄屏：行内容可换行，不靠固定宽度', () => {
    const d = mkDevice()
    const { Wrapper } = setup([d])
    render(<DeviceToolRow d={d} tool="codex" />, { wrapper: Wrapper })
    const row = document.querySelector('[data-device-tool-row="codex"]') as HTMLElement
    expect(row.querySelector('.flex-wrap')).toBeTruthy()
    expect(document.querySelector('[data-tool-launch-picker="codex"]')!.className).toContain('flex-wrap')
  })
})

describe('新建会话：先选设备再选工具', () => {
  beforeEach(() => {
    window.matchMedia = ((q: string) => ({ matches: true, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })) as never
  })
  const A = mkDevice({ id: 'A', name: 'box-a', harness: [mkH('agy'), mkH('codex', { installed: false, ready: false, block: 'disabled' }), mkH('claude', { installed: false, ready: false, block: 'disabled' })] })
  const B = mkDevice({ id: 'B', name: 'box-b', harness: [mkH('agy', { installed: false, ready: false, block: 'not_installed' }), mkH('codex', { ready: false, block: 'disabled' }), mkH('claude')] })

  const pressed = (tool: string) => document.querySelector(`[data-new-session-tool="${tool}"]`)!.closest('button')!.getAttribute('aria-pressed')

  it('切换设备重算工具；明确选过的工具保留并写明不能开启的原因，不能提交', async () => {
    const { Wrapper } = setup([A, B])
    render(<NewSessionDrawer open onClose={() => {}} preset={{ device: 'A' }} />, { wrapper: Wrapper })
    expect(pressed('agy')).toBe('true')
    await act(async () => {
      fireEvent.click(document.querySelector('[data-new-session-device="B"]')!)
    })
    expect(pressed('claude')).toBe('true')
    expect(pressed('agy')).toBe('false')
    // 明确选 Antigravity，再切到 B：保留选择，写明原因，提交不可用，给手动命令
    await act(async () => {
      fireEvent.click(document.querySelector('[data-new-session-device="A"]')!)
    })
    await act(async () => {
      fireEvent.click(document.querySelector('[data-new-session-tool="agy"]')!.closest('button')!)
    })
    await act(async () => {
      fireEvent.click(document.querySelector('[data-new-session-device="B"]')!)
    })
    expect(pressed('agy')).toBe('true')
    expect(document.querySelector('[data-new-session-unavailable="not_installed"]')).toBeTruthy()
    expect((document.querySelector('[data-new-session-submit]') as HTMLButtonElement).disabled).toBe(true)
    expect(document.querySelector('[data-new-session-manual]')).toBeTruthy()
  })

  it('切换设备不会将自动接受编辑带到另一台，Codex 只展示支持的模式；多设备也不再显示无意义的「选择顺序」切换', async () => {
    const C = mkDevice({ id: 'C', name: 'box-c', harness: [mkH('codex')] })
    const { Wrapper } = setup([A, B, C])
    render(<NewSessionDrawer open onClose={() => {}} preset={{ device: 'A', mode: 'accept_edits' }} />, { wrapper: Wrapper })
    expect(document.querySelector('[data-new-session-order]')).toBeNull()
    const mode = () => document.querySelector<HTMLButtonElement>('[data-session-mode]')!
    expect(mode().tagName).toBe('BUTTON')
    expect(mode().getAttribute('data-value')).toBe('accept_edits')
    fireEvent.click(document.querySelector('[data-new-session-device="B"]')!)
    expect(mode().getAttribute('data-value')).toBe('')
    fireEvent.click(document.querySelector('[data-new-session-device="C"]')!)
    expect((mode().getAttribute('data-options') ?? '').split(',')).toEqual(['', 'plan'])
  })

  it('A 手动扫描返回较晚时，不能把 A 的路径填到 B', async () => {
    const { qc, Wrapper } = setup([A, B])
    qc.setQueryData(qk.projects, { projects: [{ id: 'p', name: 'demo' }], workspaces: [] })
    qc.setQueryData(qk.projectPaths('p'), { paths: [
      { device_id: 'A', is_default: true, path: '/a/repo' },
      { device_id: 'B', is_default: true, path: '/b/repo' },
    ] })
    let finish!: () => void
    const pending = new Promise<never>((resolve) => {
      finish = () => resolve(ok({ matched_path: '/a/another' }))
    })
    const request = vi.spyOn(api, 'POST').mockReturnValue(pending)
    render(<NewSessionDrawer open onClose={() => {}} preset={{ device: 'A', projectId: 'p' }} />, { wrapper: Wrapper })
    expect(screen.getByTitle('/a/repo')).toBeTruthy()
    fireEvent.click(screen.getByText(t.settings.newSession.cwdProbe))
    expect(request).toHaveBeenCalledOnce()
    fireEvent.click(document.querySelector('[data-new-session-device="B"]')!)
    await act(async () => { finish(); await pending })
    expect(screen.getByTitle('/b/repo')).toBeTruthy()
    expect(screen.queryByTitle('/a/another')).toBeNull()
  })

  it('没有能用的工具时不预选 Antigravity', () => {
    const none = mkDevice({ id: 'N', name: 'bare', harness: [mkH('agy', { installed: false, ready: false, block: 'not_installed' }), mkH('codex', { installed: false, ready: false, block: 'disabled' }), mkH('claude', { installed: false, ready: false, block: 'disabled' })] })
    const { Wrapper } = setup([none])
    render(<NewSessionDrawer open onClose={() => {}} preset={{ device: 'N' }} />, { wrapper: Wrapper })
    expect(pressed('agy')).toBe('false')
    expect(screen.getByText(t.settings.newSession.pickTool)).toBeTruthy()
  })
})

describe('按申请压缩上下文授权开关（R-904）', () => {
  it('仅 Antigravity 显示独立开关且默认关闭；切换只发 auto_compact PATCH，不影响自动开启', async () => {
    const dev = mkDevice({
      harness: [
        mkH('agy', { version: '1.6.0', auto_enabled: true, auto_compact_enabled: false, auto_compact_supported: true }),
        mkH('codex'),
        mkH('claude'),
      ],
    })
    const after = mkDevice({
      harness: [
        mkH('agy', { version: '1.6.0', auto_enabled: true, auto_compact_enabled: true, auto_compact_supported: true }),
        mkH('codex'),
        mkH('claude'),
      ],
    })
    const { Wrapper } = setup([dev])
    const patchSpy = vi.spyOn(api, 'PATCH').mockResolvedValue(ok(after))

    render(
      <>
        <DeviceToolRow d={dev} tool="agy" />
        <DeviceToolRow d={dev} tool="codex" />
        <DeviceToolRow d={dev} tool="claude" />
      </>,
      { wrapper: Wrapper },
    )
    expect(document.querySelector('[data-device-tool-row="codex"] [data-tool-auto-compact]')).toBeNull()
    expect(document.querySelector('[data-device-tool-row="claude"] [data-tool-auto-compact]')).toBeNull()

    const compactRow = document.querySelector('[data-device-tool-row="agy"] [data-tool-auto-compact="agy"]') as HTMLElement
    expect(compactRow).toBeTruthy()
    const sw = within(compactRow).getByRole('switch')
    expect(sw.getAttribute('aria-checked')).toBe('false')

    await act(async () => {
      fireEvent.click(sw)
    })
    expect(patchSpy).toHaveBeenCalledTimes(1)
    const [, init] = patchSpy.mock.calls[0] as unknown as [string, { body: unknown }]
    expect(init.body).toEqual({ tool: 'agy', auto_compact: 'on' })
  })

  it('版本不达标或不支持时显式展示不可用原因；Harness 列表仅为 agy 展示独立压缩开关', () => {
    const dev = mkDevice({
      harness: [
        mkH('agy', { version: '1.5.28', auto_compact_enabled: false, auto_compact_supported: false, auto_compact_reason: '需要 Antigravity 1.6.0 及以上' }),
        mkH('codex'),
        mkH('claude'),
      ],
    })
    const { Wrapper } = setup([dev])
    render(
      <>
        <DeviceToolRow d={dev} tool="agy" />
        <div data-testid="harness-agy">
          <HarnessDeviceList tool="agy" />
        </div>
        <div data-testid="harness-codex">
          <HarnessDeviceList tool="codex" />
        </div>
      </>,
      { wrapper: Wrapper },
    )
    expect(document.querySelector('[data-auto-compact-reason]')?.textContent).toContain('需要 Antigravity 1.6.0 及以上')
    expect(within(screen.getByTestId('harness-agy')).getAllByRole('switch').length).toBe(2)
    expect(within(screen.getByTestId('harness-codex')).getAllByRole('switch').length).toBe(1)
  })
})

describe('Codex 默认完整访问与自动压缩阈值配置', () => {
  it('仅 Codex 显示这两项配置；开启完整访问前弹风险范围确认框，取消不发请求，确认才发 PATCH；关闭直接发 PATCH', async () => {
    const dev = mkDevice({
      harness: [
        mkH('agy'),
        mkH('codex', {
          launch_mode: 'rex',
          launch_mode_set: true,
          needs_rex: true,
          codex_full_access: false,
          codex_full_access_supported: true,
          codex_auto_compact_supported: true,
        }),
        mkH('claude'),
      ],
    })
    const afterOn = mkDevice({
      harness: [
        mkH('agy'),
        mkH('codex', {
          launch_mode: 'rex',
          launch_mode_set: true,
          needs_rex: true,
          codex_full_access: true,
          codex_full_access_supported: true,
          codex_auto_compact_supported: true,
        }),
        mkH('claude'),
      ],
    })
    const afterOff = dev
    const { Wrapper } = setup([dev])
    const patchSpy = vi.spyOn(api, 'PATCH').mockResolvedValueOnce(ok(afterOn)).mockResolvedValueOnce(ok(afterOff))

    const view = render(
      <>
        <DeviceToolRow d={dev} tool="agy" />
        <DeviceToolRow d={dev} tool="codex" />
        <DeviceToolRow d={dev} tool="claude" />
      </>,
      { wrapper: Wrapper },
    )

    expect(document.querySelector('[data-device-tool-row="agy"] [data-device-codex-options]')).toBeNull()
    expect(document.querySelector('[data-device-tool-row="claude"] [data-device-codex-options]')).toBeNull()

    const fullRow = document.querySelector('[data-tool-codex-full-access]') as HTMLElement
    const sw = within(fullRow).getByRole('switch')
    expect(sw.getAttribute('aria-checked')).toBe('false')

    // 点开启先弹确认框，不直接发 PATCH
    fireEvent.click(sw)
    expect(patchSpy).not.toHaveBeenCalled()
    const dialog = document.querySelector('[data-codex-full-access-dialog]') as HTMLElement
    expect(dialog).toBeTruthy()
    expect(dialog.textContent).toContain('never + danger-full-access')
    expect(dialog.textContent).toContain('提示词不替代你的授权')

    // 取消不发请求
    fireEvent.click(screen.getByText(t.common.cancel))
    expect(patchSpy).not.toHaveBeenCalled()

    // 再次点击并确认
    fireEvent.click(sw)
    await act(async () => {
      fireEvent.click(document.querySelector('[data-codex-full-access-confirm]')!)
    })
    expect(patchSpy).toHaveBeenCalledTimes(1)
    expect((patchSpy.mock.calls[0] as unknown as [string, { body: unknown }])[1].body).toEqual({
      tool: 'codex',
      codex_full_access: 'on',
    })

    // 渲染开启态，再点关闭直接发 off，不再弹窗
    view.rerender(
      <>
        <DeviceToolRow d={afterOn} tool="agy" />
        <DeviceToolRow d={afterOn} tool="codex" />
        <DeviceToolRow d={afterOn} tool="claude" />
      </>,
    )
    expect(document.querySelector('[data-codex-full-access-active]')).toBeTruthy()
    const swOn = within(document.querySelector('[data-tool-codex-full-access]') as HTMLElement).getByRole('switch')
    expect(swOn.getAttribute('aria-checked')).toBe('true')
    await act(async () => {
      fireEvent.click(swOn)
    })
    expect(patchSpy).toHaveBeenCalledTimes(2)
    expect((patchSpy.mock.calls[1] as unknown as [string, { body: unknown }])[1].body).toEqual({
      tool: 'codex',
      codex_full_access: 'off',
    })
  })

  it('自动压缩阈值支持 250k、250000 实时预览与保存，支持清空恢复默认，非法输入拦截并报错', async () => {
    const dev = mkDevice({
      harness: [
        mkH('agy'),
        mkH('codex', {
          launch_mode: 'rex',
          launch_mode_set: true,
          needs_rex: true,
          codex_full_access: false,
          codex_full_access_supported: true,
          codex_auto_compact_supported: true,
        }),
        mkH('claude'),
      ],
    })
    const saved = mkDevice({
      harness: [
        mkH('agy'),
        mkH('codex', {
          launch_mode: 'rex',
          launch_mode_set: true,
          needs_rex: true,
          codex_full_access: false,
          codex_full_access_supported: true,
          codex_auto_compact_token_limit: 250000,
          codex_auto_compact_supported: true,
        }),
        mkH('claude'),
      ],
    })
    const { Wrapper } = setup([dev])
    const patchSpy = vi.spyOn(api, 'PATCH').mockResolvedValueOnce(ok(saved)).mockResolvedValueOnce(ok(dev))

    const view = render(<DeviceToolRow d={dev} tool="codex" />, { wrapper: Wrapper })
    const input = document.querySelector('[data-codex-compact-input]') as HTMLInputElement
    const saveBtn = document.querySelector('[data-codex-compact-save]') as HTMLButtonElement
    expect(saveBtn.disabled).toBe(true)

    // 非法输入：禁保存并显示错误
    fireEvent.change(input, { target: { value: 'abc' } })
    expect(saveBtn.disabled).toBe(true)
    expect(document.querySelector('[data-codex-compact-error]')).toBeTruthy()

    // 输入 250k：预览显示 250,000 token 并可保存
    fireEvent.change(input, { target: { value: '250k' } })
    expect(saveBtn.disabled).toBe(false)
    expect(document.querySelector('[data-codex-compact-preview]')?.textContent).toContain('250,000 token')

    await act(async () => {
      fireEvent.click(saveBtn)
    })
    expect(patchSpy).toHaveBeenCalledTimes(1)
    expect((patchSpy.mock.calls[0] as unknown as [string, { body: unknown }])[1].body).toEqual({
      tool: 'codex',
      codex_auto_compact_token_limit: '250k',
    })

    // 已保存 250000 后清空并保存恢复默认
    view.rerender(<DeviceToolRow d={saved} tool="codex" />)
    expect(document.querySelector('[data-codex-compact-badge]')?.textContent).toContain('250,000 token')
    fireEvent.change(input, { target: { value: '' } })
    expect(saveBtn.disabled).toBe(false)
    await act(async () => {
      fireEvent.click(saveBtn)
    })
    expect(patchSpy).toHaveBeenCalledTimes(2)
    expect((patchSpy.mock.calls[1] as unknown as [string, { body: unknown }])[1].body).toEqual({
      tool: 'codex',
      codex_auto_compact_token_limit: '',
    })
  })

  it('不支持对应能力或非 Rex 模式时显式给出原因提示', () => {
    const dev = mkDevice({
      harness: [
        mkH('agy'),
        mkH('codex', {
          launch_mode: 'exec',
          codex_full_access: false,
          codex_full_access_supported: false,
          codex_full_access_reason: '设备上的后台服务版本较旧，更新后可用',
          codex_auto_compact_supported: false,
          codex_auto_compact_reason: '设备上的 Codex 版本不支持传入自动压缩阈值，请更新后重新检测',
        }),
        mkH('claude'),
      ],
    })
    const { Wrapper } = setup([dev])
    render(<DeviceToolRow d={dev} tool="codex" />, { wrapper: Wrapper })
    expect(document.querySelector('[data-codex-rex-only-hint]')).toBeTruthy()
    expect(document.querySelector('[data-codex-full-access-reason]')?.textContent).toContain('后台服务版本较旧')
    expect(document.querySelector('[data-codex-compact-reason]')?.textContent).toContain('不支持传入自动压缩阈值')
  })
})
