// @vitest-environment jsdom
// 会话工作区 S9 与 U1–U7 关键交互与界面回归测试。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api, type Device, type Session } from '../../api/client'
import { qk } from '../../api/queries'
import { t } from '../../i18n'
import type { HarnessStatus } from '../../lib/autoSession'
import type { Turn } from '../../lib/liveTurns'
import { ALL } from '../../lib/scope'
import { resetQueuedEditStoreForTest, startQueuedEdit } from '../../lib/queuedEditStore'
import type { OptimisticSend, TurnItem } from '../../lib/workspace'
import { TipProvider } from '../../ui/base'
import { Md } from '../../ui/markdown'
import { NewSessionDrawer } from '../NewSessionDrawer'
import { SessionDetailBody } from '../SessionDetail'
import { QueuedMessageItem } from './ConversationMessages'
import { ConversationPane } from './ConversationPane'
import { SessionListPane } from './SessionListPane'
import { WorkspaceComposer } from './WorkspaceComposer'
import { WsContextRing } from './WsContextRing'

function mkSession(patch: Partial<Session> = {}): Session {
  return {
    activity: [0, 0, 1, 2, 3],
    background: false,
    branch: 'feat/review',
    client: '',
    compactions: 0,
    context_max: 0,
    context_tokens: 0,
    cwd: '/tmp/demo/alpha',
    device_id: 'dev-1',
    device_name: 'test-mac-mini',
    digest_done: '',
    dirty: 0,
    last_active_at: '2026-12-18T10:05:00Z',
    last_prompt: 'Q1',
    last_tool: '',
    model: 'claude-opus-4-6',
    name: '开发一号',
    note: '移动端会话工作区精修',
    other_terminal: false,
    parked: false,
    pending_decisions: 0,
    permission_mode: 'default',
    project_id: 'proj-1',
    project_name: 'kitestring-demo',
    recent_tools: [],
    remote_kill_terminal: false,
    requirements: [],
    role: 'dev',
    session_id: 'sess-alpha',
    started_at: '2026-12-18T09:00:00Z',
    state: 'running',
    state_detail: '',
    state_since: '2026-12-18T10:00:00Z',
    subagents: 0,
    summary: '正在实施会话可靠性与界面精修',
    tasks: [],
    ticks: [],
    title: '开发一号',
    tool: 'claude',
    tools_stale: '',
    turn_tools: 0,
    turns: 12,
    wait_kind: '',
    worktree: false,
    delivery_cap: {
      mode: 'busy_queue',
      can_send: true,
      can_wake_now: false,
      can_cancel_turn: false,
      queue_mutable: true,
      label: '本轮结束后送达',
      reason: '运行中，本轮结束后送达',
    },
    key: 'claude:sess-alpha',
    ...patch,
  }
}

function mkHarness(tool: 'agy' | 'codex' | 'claude', patch: Partial<HarnessStatus> = {}): HarnessStatus {
  return {
    tool,
    installed: true,
    version: '1.6.0',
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
    id: 'dev-1',
    name: 'test-mac-mini',
    hostname: 'test-mac-mini',
    platform: 'darwin/arm64',
    version: '0.22.0',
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
    harness: [mkHarness('agy'), mkHarness('codex'), mkHarness('claude')],
    rex: { state: 'ready', version: '1.2.0', checked_at: '2026-12-06T00:00:00Z', in_path: true, installable: true },
    ...patch,
  }
}

function setupApp(opts: { session?: Session; turns?: Turn[]; devices?: Device[] }) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        enabled: false,
        staleTime: Infinity,
        refetchOnMount: false,
        refetchOnWindowFocus: false,
      },
    },
  })
  const session = opts.session ?? mkSession()
  const devices = opts.devices ?? [mkDevice()]
  qc.setQueryData(qk.devices, { devices })
  qc.setQueryData(qk.sessions, { sessions: [session], devices })
  qc.setQueryData(qk.projects, { projects: [{ id: 'proj-1', name: 'kitestring-demo' }], workspaces: [] })
  qc.setQueryData(qk.decisions, { decisions: [] })
  qc.setQueryData(qk.requirements, { requirements: [] })
  qc.setQueryData(qk.session(session.key), { session, handoffs: [], relays: [] })
  qc.setQueryData(qk.turns(session.key), {
    pageParams: [''],
    pages: [
      {
        turns: opts.turns ?? [],
        more: false,
        objects: [],
        pending: [],
        agent_models: {},
        running: [],
      },
    ],
  })

  const Wrapper = ({ children }: { children: ReactNode }) => (
    <TipProvider>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/all/comms']}>{children}</MemoryRouter>
      </QueryClientProvider>
    </TipProvider>
  )
  return { qc, session, Wrapper }
}

beforeEach(() => {
  window.matchMedia = ((q: string) => ({
    matches: false,
    media: q,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
  })) as never
  HTMLElement.prototype.scrollTo = vi.fn()
  if (typeof globalThis.ResizeObserver === 'undefined') {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  }
})

afterEach(() => {
  cleanup()
  resetQueuedEditStoreForTest()
  vi.restoreAllMocks()
})

describe('会话工作区 S9 与 U1–U7 回归', () => {
  it('S9 + U3 + U4 + U5：同一开放轮 Q1→A1→Q2→A2 顺序正确，顶栏/输入框用会话名，底栏合并状态，工具栏可读且不虚构截断统计', () => {
    const turn: Turn = {
      id: 't-open',
      start: '2026-12-18T10:00:00Z',
      source: 'terminal',
      prompt: '第一轮问题 Q1',
      prompt_id: 'ev-p1',
      inbox: [
        {
          id: 'web-q2',
          kind: 'inbox',
          web: true,
          text: '第二条追问 Q2',
          at: '2026-12-18T10:02:00Z',
          delivered_at: '2026-12-18T10:02:05Z',
          delivery: { status: 'woke', stage: 'processing', reason: '已送达，处理中', version: 1 },
          refs: [],
        },
      ],
      items: [],
      tools: {
        n: 7,
        sub: 0,
        names: [
          { name: 'Read', n: 5 },
          { name: 'Bash', n: 2 },
        ],
        list: [
          { name: 'Read', brief: 'web/src/app/workspace/ConversationPane.tsx', at: '2026-12-18T10:00:10Z' },
          { name: 'Bash', brief: 'pnpm test', at: '2026-12-18T10:00:20Z' },
        ],
      },
      messages: [
        { id: 'm-a1', source_id: 's-a1', phase: 'final', seq: 1, text: '第一次正式回复 A1', at: '2026-12-18T10:01:00Z' },
        { id: 'm-a2', source_id: 's-a2', phase: 'final', seq: 2, text: '第二次正式回复 A2', at: '2026-12-18T10:03:00Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }

    const { session, Wrapper } = setupApp({ turns: [turn] })
    render(
      <ConversationPane
        sessionKey={session.key}
        listSession={session}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )

    // S9: DOM 顺序严格为 Q1 -> A1 -> Q2 -> A2
    const entries = Array.from(document.querySelectorAll<HTMLElement>('[data-ws-turn="t-open"] [data-entry]')).map(
      (el) => el.dataset.entry,
    )
    expect(entries).toEqual(['p:ev-p1', 'm:m-a1', 'web-q2', 'm:m-a2'])

    // U3: 顶栏显示会话名 + 第二行项目/工具，输入框占位显示「发给开发一号…」而非「发给开发…」
    expect(document.querySelector('[data-ws-title]')?.textContent).toBe('开发一号')
    expect(document.querySelector('[data-ws-header-sub]')?.textContent).toContain('kitestring-demo')
    expect(document.querySelector('[data-ws-input]')?.getAttribute('placeholder')).toBe(t.turns.to('开发一号'))

    // U4: 运行态落在输入区上方，不再常驻「本轮结束后送达」重复提示条，改由发送按钮表达「加入队列」语义；顶栏不再重复可见「· 运行中」
    const statusBar = document.querySelector('[data-ws-status-bar]') as HTMLElement
    expect(statusBar).toBeTruthy()
    expect(statusBar.querySelector('[data-ws-live-step="turn"]')).toBeTruthy()
    expect(statusBar.querySelector('[data-ws-cap-notice]')).toBeNull()
    expect(document.querySelector('[data-ws-send]')?.getAttribute('aria-label')).toBe(t.ws.sendQueue)
    // 顶栏始终保持与右栏详情一致的主状态指示，底部用语义化浮起实时胶囊呈现当前步骤
    expect(document.querySelector('[data-ws-primary-status]')).toBeTruthy()

    // U5: 可见操作入口存在，且工具条可读并忠实披露截断（n=7, list.length=2）
    expect(document.querySelectorAll('[data-ws-msg-more]').length).toBeGreaterThanOrEqual(2)
    expect(document.querySelectorAll('[data-ws-reply-more]').length).toBeGreaterThanOrEqual(2)
    const procBar = document.querySelector('[data-ws-process-bar]') as HTMLButtonElement
    expect(procBar.textContent).toContain('7 步')
    fireEvent.click(procBar)
    expect(document.querySelector('[data-ws-process-truncated]')?.textContent).toContain('2 / 7')
  })

  it('U6：SessionDetailBody 去重可达性重复说明、空上下文明确文案、默认折叠环境与诊断', () => {
    const { session, Wrapper } = setupApp({})
    render(<SessionDetailBody sessionKey={session.key} />, { wrapper: Wrapper })

    // 可达性不再把「运行中，本轮结束后送达」重复排在「本轮结束后送达」下面
    expect(document.querySelector('[data-detail-cap-reason]')).toBeNull()
    expect(screen.getByText('本轮结束后送达')).toBeTruthy()
    // 上下文缺失时显示明确说明而非单个短横线
    expect(document.querySelector('[data-detail-no-context]')?.textContent).toBe(t.ws.detail.noContext)
    // 环境与诊断默认折叠，展开后可见目录与恢复命令
    const diagBtn = document.querySelector('[data-detail-diag-toggle]') as HTMLButtonElement
    expect(diagBtn.getAttribute('aria-expanded')).toBe('false')
    expect(diagBtn.textContent).toContain('kitestring-demo')
    fireEvent.click(diagBtn)
    expect(diagBtn.getAttribute('aria-expanded')).toBe('true')
    expect(screen.getByText('/tmp/demo/alpha')).toBeTruthy()
  })

  it('U7：单设备且自动选择命中主调度设备时折叠重复卡片与选择顺序，任务说明置前且可按需展开更改设备', () => {
    const pmSession = mkSession({ key: 'claude:pm-1', role: 'pm', name: '调度一号', state: 'parked', parked: true })
    const { Wrapper } = setupApp({ session: pmSession, devices: [mkDevice()] })
    render(<NewSessionDrawer open onClose={() => {}} />, { wrapper: Wrapper })

    // 单设备不渲染选择顺序，不重复展示自动选择与具体设备两张卡片
    expect(document.querySelector('[data-new-session-order]')).toBeNull()
    expect(document.querySelector('[data-new-session-devices]')).toBeNull()
    const singleBox = document.querySelector('[data-new-session-single-device]') as HTMLElement
    expect(singleBox).toBeTruthy()
    expect(singleBox.textContent).toContain('自动选择 · test-mac-mini')

    // 任务说明位于单设备区块之前
    const taskEl = document.querySelector('[data-new-session-task]') as HTMLElement
    expect(Boolean(taskEl.compareDocumentPosition(singleBox) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)

    // 点击「更改设备」可展开显式设备选择
    fireEvent.click(document.querySelector('[data-new-session-toggle-device]')!)
    expect(document.querySelector('[data-new-session-devices]')).toBeTruthy()
    expect(document.querySelector('[data-new-session-device="auto"]')).toBeTruthy()
    expect(document.querySelector('[data-new-session-device="dev-1"]')).toBeTruthy()
  })

  it('U7 + #32：单设备但无主调度会话时自动展开显式设备选择，展示「请选择设备」而非无效收起按钮', () => {
    const devOnly = mkSession({ key: 'claude:dev-only', role: 'dev', name: '开发一号' })
    const { Wrapper } = setupApp({ session: devOnly, devices: [mkDevice()] })
    render(<NewSessionDrawer open onClose={() => {}} />, { wrapper: Wrapper })

    expect(document.querySelector('[data-new-session-order]')).toBeNull()
    expect(document.querySelector('[data-new-session-devices]')).toBeTruthy()
    expect(document.querySelector('[data-new-session-device="dev-1"]')).toBeTruthy()
    expect(document.querySelector('[data-new-session-toggle-device]')).toBeNull()
    expect(document.querySelector('[data-new-session-pick-device-hint]')?.textContent).toContain('请选择设备')
  })
})

describe('会话工作区 Bug #01–#32 组件级回归', () => {
  it('#01：同一 ConversationPane 实例在无数据骨架 ↔ 就绪会话之间切换不触发 React Hook 崩溃', () => {
    const session = mkSession({ key: 'claude:s-switch' })
    const { Wrapper } = setupApp({ session, turns: [] })
    const baseProps = {
      sessionKey: 'claude:s-other-unloaded',
      listSession: undefined as Session | undefined,
      explicitOpen: true,
      detailOpen: false,
      onToggleDetail: () => {},
      optimisticList: [] as OptimisticSend[],
      onOptimisticSend: () => {},
      onSendConfirmed: () => {},
      onSendUnknown: () => {},
      onSendFailed: () => {},
      onDiscardOptimistic: () => {},
    }

    const { rerender } = render(<ConversationPane {...baseProps} />, { wrapper: Wrapper })
    expect(document.querySelector('[data-ws-loading="claude:s-other-unloaded"]')).toBeTruthy()

    rerender(<ConversationPane {...baseProps} sessionKey={session.key} listSession={session} />)
    expect(document.querySelector(`[data-ws-conversation="${session.key}"]`)).toBeTruthy()

    rerender(<ConversationPane {...baseProps} sessionKey="claude:s-missing-2" listSession={undefined} />)
    expect(document.querySelector('[data-ws-loading="claude:s-missing-2"]')).toBeTruthy()
  })

  it('#02：WorkspaceComposer 快捷键仅绑定在 Textarea，聚焦加号按 Enter 绝不误发，IME 合成期不误发', () => {
    const session = mkSession({ key: 'claude:s-enter' })
    const { Wrapper } = setupApp({ session })
    const onOptimisticSend = vi.fn()
    render(
      <WorkspaceComposer
        s={session}
        who="开发一号"
        quote={null}
        onClearQuote={() => {}}
        onNewReq={() => {}}
        onOptimisticSend={onOptimisticSend}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
      />,
      { wrapper: Wrapper },
    )

    const textarea = document.querySelector('[data-ws-input]') as HTMLTextAreaElement
    fireEvent.change(textarea, { target: { value: '草稿内容' } })

    const plusBtn = document.querySelector('[data-ws-composer-plus]') as HTMLButtonElement
    plusBtn.focus()
    fireEvent.keyDown(plusBtn, { key: 'Enter', code: 'Enter' })
    expect(onOptimisticSend).not.toHaveBeenCalled()

    // IME 合成期按 Enter 不误发
    fireEvent.keyDown(textarea, { key: 'Enter', isComposing: true, keyCode: 229 })
    expect(onOptimisticSend).not.toHaveBeenCalled()

    // Shift+Enter 换行不误发
    fireEvent.keyDown(textarea, { key: 'Enter', shiftKey: true })
    expect(onOptimisticSend).not.toHaveBeenCalled()

    // Textarea 直接按 Enter 才发送
    fireEvent.keyDown(textarea, { key: 'Enter' })
    expect(onOptimisticSend).toHaveBeenCalledTimes(1)
  })

  it('#03 & #06：排队消息编辑锁定 baseVersion 防 v1→v2 静默覆盖，领取后切只读可复制草稿，仅保留附件可保存', () => {
    const session = mkSession({ key: 'claude:s-queue' })
    const { Wrapper } = setupApp({ session })
    const itemV1: TurnItem = {
      id: 'q-1',
      kind: 'inbox',
      web: true,
      at: '2026-12-19T08:00:00Z',
      text: 'v1 原文',
      files: [{ id: 'f-1', name: 'spec.png', mime: 'image/png', size: 1200 }],
      version: 1,
      delivery: { status: 'queued', stage: 'saved', version: 1, mutable: true, reason: '已保存待送' },
      refs: [],
    }

    const { rerender } = render(
      <QueuedMessageItem sessionKey={session.key} item={itemV1} onQuote={() => {}} onAfterMutate={() => {}} />,
      { wrapper: Wrapper },
    )

    // 进入编辑模式：展示保留的附件，清空文字后仍可保存（#06）
    fireEvent.click(document.querySelector('[data-queued-edit="q-1"]')!)
    expect(document.querySelector('[data-queued-edit-files]')).toBeTruthy()
    const ta = document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement
    fireEvent.change(ta, { target: { value: '' } })
    const saveBtn = document.querySelector('[data-queued-edit-save]') as HTMLButtonElement
    expect(saveBtn.disabled).toBe(false)

    // 修改草稿后模拟另一设备将服务端更新为 v2 -> 暴露双版本冲突，隐藏普通保存按钮防止静默提交 expected_version: 2（#03）
    fireEvent.change(ta, { target: { value: '从v1编辑' } })
    const itemV2: TurnItem = {
      ...itemV1,
      text: '另一设备改成的 v2',
      version: 2,
      delivery: { ...itemV1.delivery!, version: 2, mutable: true },
    }
    rerender(<QueuedMessageItem sessionKey={session.key} item={itemV2} onQuote={() => {}} onAfterMutate={() => {}} />)
    expect(document.querySelector('[data-queued-edit-conflict]')).toBeTruthy()
    expect(document.querySelector('[data-conflict-server-text]')?.textContent).toContain('另一设备改成的 v2')
    expect(document.querySelector('[data-conflict-local-text]')?.textContent).toContain('从v1编辑')
    expect(document.querySelector('[data-queued-edit-save]')).toBeNull()

    // 模拟已被 daemon 领取（mutable: false）-> 切只读并支持复制草稿
    const itemClaimed: TurnItem = {
      ...itemV2,
      delivery: { ...itemV2.delivery!, status: 'delivered', stage: 'claimed', mutable: false },
    }
    rerender(<QueuedMessageItem sessionKey={session.key} item={itemClaimed} onQuote={() => {}} onAfterMutate={() => {}} />)
    expect(document.querySelector('[data-queued-edit-claimed]')).toBeTruthy()
    expect((document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement).readOnly).toBe(true)
    expect(document.querySelector('[data-queued-copy-draft]')).toBeTruthy()
  })

  it('#04 & #05：重试断网沿用原 clientRequestId 并进入 unknown（不丢弃重造 ID），确认态气泡原地常驻', async () => {
    const session = mkSession({ key: 'claude:s-retry' })
    const { Wrapper } = setupApp({ session, turns: [] })
    const postSpy = vi.spyOn(api, 'POST').mockRejectedValue(new TypeError('Failed to fetch'))

    const onOptimisticSend = vi.fn()
    const onSendConfirmed = vi.fn()
    const onSendUnknown = vi.fn()
    const onSendFailed = vi.fn()
    const onDiscardOptimistic = vi.fn()

    const failedEntry: OptimisticSend = {
      clientRequestId: 'web-fixed-id-42',
      sessionKey: session.key,
      text: '需要重试的消息',
      files: [],
      at: '2026-12-19T08:00:00Z',
      state: 'failed',
      error: '临时错误',
    }
    const confirmedEntry: OptimisticSend = {
      clientRequestId: 'web-confirmed-99',
      sessionKey: session.key,
      text: '已确认待刷新消息',
      files: [],
      at: '2026-12-19T08:01:00Z',
      state: 'confirmed',
      serverId: 'dec-99',
      delivery: { status: 'queued', stage: 'saved', version: 1, mutable: true, reason: '已保存待送' },
    }

    render(
      <ConversationPane
        sessionKey={session.key}
        listSession={session}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[failedEntry, confirmedEntry]}
        onOptimisticSend={onOptimisticSend}
        onSendConfirmed={onSendConfirmed}
        onSendUnknown={onSendUnknown}
        onSendFailed={onSendFailed}
        onDiscardOptimistic={onDiscardOptimistic}
      />,
      { wrapper: Wrapper },
    )

    // #05：已确认但快照尚未到达的气泡仍原地常驻渲染
    expect(document.querySelector('[data-entry="dec-99"]')).toBeTruthy()

    // #04：点击重试遭遇 TypeError: Failed to fetch -> 不 discard、沿用原 ID、进入 unknown
    fireEvent.click(document.querySelector('[data-ws-retry-send]')!)
    await waitFor(() => {
      expect(onSendUnknown).toHaveBeenCalledWith(session.key, 'web-fixed-id-42')
    })
    expect(postSpy).toHaveBeenCalledWith(
      '/api/sessions/{key}/reply',
      expect.objectContaining({
        body: expect.objectContaining({ client_request_id: 'web-fixed-id-42' }),
      }),
    )
    expect(onDiscardOptimistic).not.toHaveBeenCalled()
    expect(onSendFailed).not.toHaveBeenCalled()
    expect(onOptimisticSend).toHaveBeenCalledWith(expect.objectContaining({ clientRequestId: 'web-fixed-id-42', state: 'sending' }))
    postSpy.mockRestore()
  })

  it('#07 & #08：48 行长代码块在父组件重渲染后保持展开，公开进展渲染真实 Markdown 无源文泄漏', () => {
    const code48 = '```ts\n' + Array.from({ length: 48 }, (_, i) => `const line${i + 1} = ${i + 1}`).join('\n') + '\n```'
    const { rerender } = render(<Md text={code48} richCode className="ws-prose" refVariant="plain" />)
    const toggle = document.querySelector('[data-ws-code-toggle]') as HTMLButtonElement
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')

    // 模拟父级周期重渲染：展开态必须保持不变（#07）
    rerender(<Md text={code48} richCode className="ws-prose" refVariant="plain" />)
    expect(document.querySelector('[data-ws-code-toggle]')?.getAttribute('aria-expanded')).toBe('true')

    // 公开进展走同一 Markdown 渲染树，绝不裸露 **模块**、`code`、[页面](url)（#08）
    const session = mkSession({ key: 'claude:s-md' })
    const turn: Turn = {
      id: 't-md',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:01:00Z',
      source: 'terminal',
      prompt: '检查一下',
      prompt_id: 'p-md',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [
        {
          id: 'c-md',
          source_id: 'sc-md',
          phase: 'commentary',
          seq: 1,
          text: '检查 **状态** 与 `delivery.stage` 及 [页面](https://example.invalid)',
          at: '2026-12-19T08:00:10Z',
        },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const { Wrapper } = setupApp({ session, turns: [turn] })
    render(
      <ConversationPane
        sessionKey={session.key}
        listSession={session}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )
    const commentary = document.querySelector('[data-ws-msg="commentary"]') as HTMLElement
    expect(commentary.querySelector('strong')?.textContent).toBe('状态')
    expect(commentary.querySelector('code')?.textContent).toBe('delivery.stage')
    expect(commentary.querySelector('a')?.getAttribute('href')).toBe('https://example.invalid')
    expect(commentary.textContent).not.toContain('**状态**')
  })

  it('#17 & #23 & #24 & #27 & #28：复合轮次面板唯一、实例短码独立保宽、等待授权不亮旧 Bash、搜索首按 Enter 跳 1/2 且关闭清词', () => {
    const waitingSession = mkSession({
      key: 'claude:sess-12abcd',
      session_id: 'sess-12abcd',
      state: 'waiting_approval',
      wait_kind: 'approval',
      state_detail: 'Bash: pnpm test',
      last_tool: 'Bash',
      last_tool_at: '2026-12-19T08:00:00Z',
      context_tokens: 80000,
      context_max: 200000,
    })
    const t1: Turn = {
      id: 't1',
      start: '2026-12-19T08:00:00Z',
      end: '2026-12-19T08:01:00Z',
      source: 'terminal',
      prompt: '第一次',
      prompt_id: 'p1',
      inbox: [],
      items: [],
      tools: { n: 1, sub: 0, names: [{ name: 'Read', n: 1 }], list: [{ name: 'Read', brief: 'alpha.ts', at: '2026-12-19T08:00:10Z' }] },
      messages: [{ id: 'm1', source_id: 's1', phase: 'final', seq: 1, text: '命中关键词 foo 一', at: '2026-12-19T08:00:30Z' }],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const t2: Turn = {
      ...t1,
      start: '2026-12-19T08:05:00Z',
      end: '2026-12-19T08:06:00Z',
      prompt_id: 'p2',
      tools: { n: 1, sub: 0, names: [{ name: 'Read', n: 1 }], list: [{ name: 'Read', brief: 'beta.ts', at: '2026-12-19T08:05:10Z' }] },
      messages: [{ id: 'm2', source_id: 's2', phase: 'final', seq: 1, text: '命中关键词 foo 二', at: '2026-12-19T08:05:30Z' }],
    }

    const { Wrapper } = setupApp({ session: waitingSession, turns: [t1, t2] })
    render(
      <ConversationPane
        sessionKey={waitingSession.key}
        listSession={waitingSession}
        disambig={{ label: '#2abcd', instanceTag: '#2abcd', uniqueBadge: '#2abcd', contextLabel: '' }}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )

    // #23：顶栏实例短码独立存在，输入框占位带上唯一短码
    expect(document.querySelector('[data-ws-header] [data-ws-instance-tag]')?.textContent).toBe('#2abcd')
    expect(document.querySelector('[data-ws-input]')?.getAttribute('placeholder')).toContain('#2abcd')

    // #24：等待授权态绝不在底部亮出绿色「当前步骤 Bash」
    expect(document.querySelector('[data-ws-blocker="waiting_approval"]')).toBeTruthy()
    expect(document.querySelector('[data-ws-live-step="tool"]')).toBeNull()

    // #17：同 ID 不同 start 的两个过程胶囊 aria-controls 互不冲突
    const bars = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-ws-process-bar]'))
    expect(bars.length).toBe(2)
    expect(bars[0].getAttribute('aria-controls')).not.toBe(bars[1].getAttribute('aria-controls'))

    // #27 & #28：搜索初显「找到 2 处」，首次 Enter 跳 1 / 2，再按顶栏搜索图标关闭清词
    const searchToggle = document.querySelector('[data-ws-inthread-search-toggle]') as HTMLButtonElement
    fireEvent.click(searchToggle)
    const searchInput = document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement
    fireEvent.change(searchInput, { target: { value: 'foo' } })
    expect(document.querySelector('[data-ws-search-count]')?.textContent).toContain('找到 2 处')
    fireEvent.keyDown(searchInput, { key: 'Enter' })
    expect(document.querySelector('[data-ws-search-count]')?.textContent).toBe('1 / 2')
    fireEvent.keyDown(searchInput, { key: 'Enter' })
    expect(document.querySelector('[data-ws-search-count]')?.textContent).toBe('2 / 2')

    // 再次点击顶栏搜索图标关闭，重新打开时关键词已清空
    fireEvent.click(searchToggle)
    expect(document.querySelector('[data-ws-inthread-search]')).toBeNull()
    fireEvent.click(searchToggle)
    expect((document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement).value).toBe('')
  })

  it('侧栏统一头像、离线角标优先于运行态、实例短码展示 & 上下文环已知/未知上限表现', () => {
    const s1 = mkSession({
      key: 'claude:sess-12abcd',
      session_id: 'sess-12abcd',
      name: '开发一号',
      role: 'dev',
      tool: 'claude',
      state: 'running',
      delivery_cap: { mode: 'offline_queue', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '设备离线', reason: '' },
      context_tokens: 90000,
      context_max: 200000,
    })
    const s2 = mkSession({
      key: 'claude:sess-13abcd',
      session_id: 'sess-13abcd',
      name: '开发一号',
      role: '',
      tool: 'claude',
      state: 'running',
      context_tokens: 50000,
      context_max: 0,
    })
    const { Wrapper } = setupApp({ session: s1 })

    render(
      <div>
        <SessionListPane
          sessions={[s1, s2]}
          devices={[mkDevice()]}
          scope={ALL}
          activeKey={s1.key}
          unsentCount={0}
          onSelect={() => {}}
          onOpenDetail={() => {}}
          onNewSession={() => {}}
          onSwitchAllSpaces={() => {}}
        />
        <WsContextRing s={s1} />
        <WsContextRing s={s2} />
      </div>,
      { wrapper: Wrapper },
    )

    // 侧栏头像统一（有/无 role 均带 data-ws-role-avatar 与角落工具角标）
    expect(document.querySelectorAll('[data-ws-role-avatar]').length).toBe(2)
    expect(document.querySelectorAll('[data-ws-avatar-tool]').length).toBe(2)
    // s1 虽 state=running 但 delivery_cap=offline_queue，列表角标优先显示 offline（#24）
    expect(document.querySelector(`[data-ws-row="${s1.key}"] [data-ws-badge="offline"]`)).toBeTruthy()
    // 末四位碰撞自动扩位（#23）
    expect(document.querySelector(`[data-ws-row="${s1.key}"] [data-ws-instance-tag]`)?.textContent).toBe('#2abcd')
    expect(document.querySelector(`[data-ws-row="${s2.key}"] [data-ws-instance-tag]`)?.textContent).toBe('#3abcd')

    // 上下文环：已知上限画比例弧，未知上限不画假百分比弧
    const rings = Array.from(document.querySelectorAll('[data-ws-context-ring]'))
    expect(rings.length).toBe(2)
    expect(rings[0].getAttribute('data-context-known-max')).toBe('1')
    expect(rings[0].querySelectorAll('circle').length).toBe(2)
    expect(rings[1].getAttribute('data-context-known-max')).toBe('0')
    expect(rings[1].querySelectorAll('circle').length).toBe(1)
  })

  it('V2 A1 / A2：待送消息移出 pending 进入已送达 inbox 仍保留恢复卡且支持填入输入框；剪贴板拒绝不丢草稿', async () => {
    const session = mkSession({ key: 'claude:s-a1' })
    const itemV1: TurnItem = {
      id: 'q-a1',
      kind: 'inbox',
      web: true,
      at: '2026-12-19T08:00:00Z',
      text: '原始待送消息 v1',
      version: 1,
      files: [],
      delivery: { status: 'queued', stage: 'saved', version: 1, mutable: true, reason: '已保存待送' },
      refs: [],
    }
    const { qc, Wrapper } = setupApp({ session, turns: [] })
    qc.setQueryData(qk.turns(session.key), {
      pageParams: [undefined],
      pages: [{ turns: [], pending: [itemV1], agent_models: {}, running: [] }],
    })

    // 模拟剪贴板拒绝写入（A2）
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockRejectedValue(new Error('Clipboard denied')) },
    })

    const view = render(
      <ConversationPane
        sessionKey={session.key}
        listSession={session}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )

    fireEvent.click(document.querySelector('[data-queued-edit="q-a1"]') as HTMLButtonElement)
    const ta = document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement
    fireEvent.change(ta, { target: { value: '我的未保存重要草稿' } })

    // 先触发 v1 → v2 冲突并测试剪贴板拒绝（A2）：面板绝不关闭，草稿保留并提示失败
    const itemV2: TurnItem = {
      ...itemV1,
      text: '另一端修改后的 v2',
      version: 2,
      delivery: { ...itemV1.delivery!, version: 2, mutable: true },
    }
    qc.setQueryData(qk.turns(session.key), {
      pageParams: [undefined],
      pages: [{ turns: [], pending: [itemV2], agent_models: {}, running: [] }],
    })
    await waitFor(() => expect(document.querySelector('[data-queued-edit-conflict]')).toBeTruthy())
    fireEvent.click(document.querySelector('[data-conflict-adopt-server]') as HTMLButtonElement)
    await waitFor(() => expect(document.querySelector('[data-queued-copy-failed]')).toBeTruthy())
    expect((document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement).value).toBe('我的未保存重要草稿')

    // 再模拟服务端送达：q-a1 从 pending 移入 turn.inbox（A1）-> 独立恢复卡接住草稿且可安全填入输入框
    const deliveredTurn: Turn = {
      id: 't-deliv',
      start: '2026-12-19T08:01:00Z',
      source: 'web',
      inbox: [{ ...itemV2, delivered_at: '2026-12-19T08:01:00Z', delivery: { status: 'delivered', stage: 'replied', version: 2, mutable: false, reason: '已送达' } }],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    qc.setQueryData(qk.turns(session.key), {
      pageParams: [undefined],
      pages: [{ turns: [deliveredTurn], pending: [], agent_models: {}, running: [] }],
    })
    await waitFor(() => expect(document.querySelector('[data-ws-orphaned-draft="q-a1"]')).toBeTruthy())
    expect((document.querySelector('[data-orphaned-draft-text]') as HTMLTextAreaElement).value).toBe('我的未保存重要草稿')

    // 点击「填入输入框」把草稿安全移入本会话输入框（不静默发送）
    fireEvent.click(document.querySelector('[data-orphaned-move-input]') as HTMLButtonElement)
    await waitFor(() => {
      expect((document.querySelector('[data-ws-input]') as HTMLTextAreaElement).value).toContain('我的未保存重要草稿')
    })
    expect(document.querySelector('[data-ws-orphaned-draft="q-a1"]')).toBeNull()
    view.unmount()
  })

  it('V2 A3 / A4 / A5 / B1 / B6 / B7：冷加载 0 次 /read、权威接管回收乐观消息、跨设备短标与搜索逐行定位 26/27 & 别名定位', async () => {
    const postSpy = vi.spyOn(api, 'POST').mockResolvedValue({ data: {} } as never)

    // A3：有 3 条未读，但 turns 仍在冷加载（无缓存页面）时绝不发 /read
    const coldSession = mkSession({
      key: 'claude:cold',
      unread_count: 3,
      last_interaction_at: '2026-12-19T09:00:00Z',
    })
    const qcCold = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qcCold.setQueryData(qk.session(coldSession.key), { session: coldSession, handoffs: [], relays: [] })
    qcCold.setQueryData(qk.decisions, [])
    // 保持 turns 为 pending 状态（不预灌 turns 缓存且拦截 GET 永不 resolve）
    const getSpy = vi.spyOn(api, 'GET').mockReturnValue(new Promise(() => {}) as never)
    const ColdWrapper = ({ children }: { children: ReactNode }) => (
      <TipProvider>
        <QueryClientProvider client={qcCold}>
          <MemoryRouter initialEntries={['/all/comms']}>{children}</MemoryRouter>
        </QueryClientProvider>
      </TipProvider>
    )
    const coldView = render(
      <ConversationPane
        sessionKey={coldSession.key}
        listSession={coldSession}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: ColdWrapper },
    )
    expect(document.querySelector('[data-ws-bottom-sentinel]')).toBeNull()
    expect(postSpy).not.toHaveBeenCalled()
    coldView.unmount()
    getSpy.mockRestore()

    // A4 + A5 + B1 + B6 + B7 + 无「留到终端下一轮」提示条
    const tools27 = Array.from({ length: 27 }, (_, i) => ({
      name: 'Read',
      brief: i >= 25 ? `目标条目-${i + 1}.ts` : `plain-${i + 1}.ts`,
      at: `2026-12-19T08:00:${String(i).padStart(2, '0')}Z`,
    }))
    const richSession = mkSession({
      key: 'codex:sh-1',
      tool: 'codex',
      name: '开发一号',
      device_name: '研发机房节点-上海-01',
      project_name: '纸鸢工作区国际化与体验优化',
      state: 'waiting_approval',
      wait_kind: 'approval',
      state_detail: 'Bash: pnpm test',
      delivery_cap: {
        mode: 'next_turn_only',
        can_send: true,
        can_wake_now: false,
        can_cancel_turn: false,
        queue_mutable: true,
        label: '未待命',
        reason: '未待命，等用户下次发消息',
      },
    })
    const openWaitingTurn: Turn = {
      id: 't-rich',
      start: '2026-12-19T08:00:00Z',
      source: 'web',
      inbox: [{ id: 'srv-a4', kind: 'inbox', web: true, at: '2026-12-19T08:00:00Z', text: 'v2 服务端正文', refs: [] }],
      items: [],
      tools: { n: 27, sub: 0, names: [{ name: 'Read', n: 27 }], list: tools27 },
      messages: [
        { id: 'c1', source_id: 'c1', phase: 'commentary', seq: 1, text: '第一段决策前说明', at: '2026-12-19T08:00:01Z' },
        { id: 'c2', source_id: 'c2', phase: 'commentary', seq: 2, text: '第二段决策前说明', at: '2026-12-19T08:00:02Z' },
        { id: 'c3', source_id: 'c3', phase: 'commentary', seq: 3, text: '第三段决策前说明', at: '2026-12-19T08:00:03Z' },
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const { Wrapper } = setupApp({ session: richSession, turns: [openWaitingTurn] })
    const onReclaimOptimistic = vi.fn()
    const onClearLocate = vi.fn()
    const confirmedOpt: OptimisticSend = {
      clientRequestId: 'creq-a4',
      sessionKey: richSession.key,
      text: 'v1 本地旧文案',
      files: [],
      at: '2026-12-19T08:00:00Z',
      state: 'confirmed',
      serverId: 'srv-a4',
    }

    render(
      <ConversationPane
        sessionKey={richSession.key}
        listSession={richSession}
        disambig={{ label: '研发机房节点-上海-01', instanceTag: '', uniqueBadge: '上海-01', contextLabel: '研发机房节点-上海-01' }}
        explicitOpen
        locateId="missing-id-999"
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[confirmedOpt]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
        onReclaimOptimistic={onReclaimOptimistic}
        onClearLocate={onClearLocate}
      />,
      { wrapper: Wrapper },
    )

    // A4：服务端已接管 srv-a4，父级立即收到回收通知
    await waitFor(() => expect(onReclaimOptimistic).toHaveBeenCalledWith(richSession.key, ['creq-a4']))

    // A5：顶栏与悬浮输入舱占位均清晰展示「上海-01」，且不再出现「留到终端下一轮」提示条
    expect(document.querySelector('[data-ws-header] [data-ws-instance-tag]')?.textContent).toBe('上海-01')
    expect(document.querySelector('[data-ws-input]')?.getAttribute('placeholder')).toContain('上海-01')
    expect(document.querySelector('[data-ws-cap-notice]')).toBeNull()
    expect(document.querySelector('[data-ws-bottom-dock="floating"]')).toBeTruthy()
    expect(document.querySelector('[data-ws-send]')?.getAttribute('aria-label')).toBe(t.ws.sendSave)

    // B1：waiting_approval 开放轮绝不折叠 3 段说明
    expect(document.querySelector('[data-ws-earlier-progress]')).toBeNull()
    expect(document.querySelectorAll('[data-ws-msg="commentary"]').length).toBe(3)

    // B7：关闭未找到横幅后横幅彻底消失，不再重查复现
    await waitFor(() => expect(document.querySelector('[data-ws-locate-banner="not_found"]')).toBeTruthy())
    fireEvent.click(document.querySelector('[data-ws-locate-dismiss]') as HTMLButtonElement)
    await waitFor(() => expect(document.querySelector('[data-ws-locate-banner="not_found"]')).toBeNull())
    expect(onClearLocate).toHaveBeenCalledTimes(1)

    // B6：搜索「目标条目」命中 26/27 两条（显示「找到 2 处」），按 Enter 跳 1 / 2 与 2 / 2 且展开可见第 26、27 行
    fireEvent.click(document.querySelector('[data-ws-inthread-search-toggle]') as HTMLButtonElement)
    const sInput = document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement
    fireEvent.change(sInput, { target: { value: '目标条目' } })
    expect(document.querySelector('[data-ws-search-count]')?.textContent).toContain('找到 2 处')
    fireEvent.keyDown(sInput, { key: 'Enter' })
    expect(document.querySelector('[data-ws-search-count]')?.textContent).toBe('1 / 2')
    await waitFor(() => expect(document.body.textContent).toContain('目标条目-26.ts'))
    fireEvent.keyDown(sInput, { key: 'Enter' })
    expect(document.querySelector('[data-ws-search-count]')?.textContent).toBe('2 / 2')
    await waitFor(() => expect(document.body.textContent).toContain('目标条目-27.ts'))
  })

  it('项目方印头像在列表与顶栏一致关联，摘要剥离 Markdown，历史折叠展示未读数，悬浮输入舱取消触屏顶边阴影标记', () => {
    const kiteSess = mkSession({
      key: 'agy:kite-brand',
      tool: 'agy',
      project_id: 'proj-kite',
      project_name: 'kitestring',
      cwd: '/Users/miose/Projects/kitestring',
      role: '',
      state: 'waiting_reply',
      name: 'kitestring-agy',
      name_custom: false,
      title: '',
      note: '',
      first_prompt: '/goal 修复超宽屏表格与主题品牌感',
      last_preview: '已依据 [review-v2.md](file:///Users/miose/review',
    })
    const workingSess = mkSession({
      key: 'agy:working-1',
      tool: 'agy',
      project_id: 'proj-vault',
      project_name: 'vault',
      cwd: '/Users/miose/Obsidian-Vault',
      role: '',
      state: 'running',
      name: 'Obsidian-Vault-agy',
      title: '重构星图数据采集',
      last_tool: 'write_file · StarChart.tsx',
      last_tool_at: '2026-12-19T10:00:00Z',
    })
    const histSess = mkSession({
      key: 'codex:hist-unread',
      tool: 'codex',
      project_id: 'proj-vault',
      project_name: 'vault',
      cwd: '/Users/miose/Obsidian-Vault',
      role: '',
      name: 'Obsidian-Vault-codex',
      state: 'ended',
      unread_count: 7,
      last_preview: '**总结** 完成整理',
    })

    const { Wrapper, qc } = setupApp({ session: kiteSess, turns: [] })
    qc.setQueryData(qk.projects, {
      projects: [
        { id: 'proj-kite', name: 'kitestring', color: 'cinnabar' },
        { id: 'proj-vault', name: 'vault', color: 'purple' },
      ],
      workspaces: [],
    })

    render(
      <div>
        <SessionListPane
          sessions={[kiteSess, workingSess, histSess]}
          devices={[]}
          scope={ALL}
          activeKey={kiteSess.key}
          unsentCount={0}
          onSelect={() => {}}
          onOpenDetail={() => {}}
          onNewSession={() => {}}
          onSwitchAllSpaces={() => {}}
        />
        <ConversationPane
          sessionKey={kiteSess.key}
          listSession={kiteSess}
          disambig={{ label: '', instanceTag: '', uniqueBadge: '', contextLabel: '' }}
          explicitOpen
          detailOpen={false}
          onToggleDetail={() => {}}
          optimisticList={[]}
          onOptimisticSend={() => {}}
          onSendConfirmed={() => {}}
          onSendUnknown={() => {}}
          onSendFailed={() => {}}
          onDiscardOptimistic={() => {}}
          onReclaimOptimistic={() => {}}
        />
      </div>,
      { wrapper: Wrapper },
    )

    // 1. 自动句柄 kitestring-agy 让位于首条真实任务标题，侧栏摘要无裸 Markdown
    const activeRow = document.querySelector(`[data-ws-row="${kiteSess.key}"]`)!
    expect(activeRow.textContent).toContain('修复超宽屏表格与主题品牌感')
    expect(activeRow.textContent).not.toContain('kitestring-agy')
    expect(activeRow.textContent).toContain('已依据 review-v2.md')
    expect(activeRow.textContent).not.toContain('file:///')

    // 2. 侧栏与顶栏头像均复用项目朱砂方印（cinnabar + 大写 K），视觉完全贯通
    const listAvatar = activeRow.querySelector('[data-ws-project-avatar]')
    const headerAvatar = document.querySelector('[data-ws-header] [data-ws-project-avatar]')
    expect(listAvatar?.getAttribute('data-ws-project-avatar')).toBe('cinnabar')
    expect(headerAvatar?.getAttribute('data-ws-project-avatar')).toBe('cinnabar')
    expect(listAvatar?.textContent?.trim()).toBe('K')
    expect(headerAvatar?.textContent?.trim()).toBe('K')

    // 3. 折叠的历史区标出未读数，解释左导红标来源
    expect(document.querySelector('[data-ws-history-unread]')?.textContent).toContain('7')

    // 4. 悬浮输入舱带 data-floating-composer="1"，在 iPad 触屏上屏蔽旧顶边分界阴影；未选中工作中会话展示语义动态步骤
    expect(document.querySelector('[data-composer]')?.getAttribute('data-floating-composer')).toBe('1')
    const workingRow = document.querySelector(`[data-ws-row="${workingSess.key}"]`)!
    expect(workingRow.querySelector('[data-ws-row-working]')?.textContent).toContain('写入 StarChart.tsx')
  })

  it('V3 #04 / #11：只读会话隐藏孤儿恢复卡「填入输入框」且延迟投递输入非空时明确显示「排队 / 待送」', () => {
    const readOnlySess = mkSession({
      key: 'claude:readonly-v3',
      state: 'ended',
      delivery_cap: { mode: 'readonly', can_send: false, can_wake_now: false, can_cancel_turn: false, queue_mutable: false, label: '已结束', reason: '会话已结束' },
    })
    startQueuedEdit({
      sessionKey: readOnlySess.key,
      messageId: 'm-orphan-ro',
      baseVersion: 1,
      originalText: '旧',
      originalFiles: [],
      draftText: '尚未发出的重要草稿',
    })
    const { Wrapper: RoWrap } = setupApp({ session: readOnlySess, turns: [] })
    const { unmount } = render(
      <ConversationPane
        sessionKey={readOnlySess.key}
        listSession={readOnlySess}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: RoWrap },
    )
    expect(document.querySelector('[data-ws-dock-above] [data-ws-orphaned-draft="m-orphan-ro"]')).toBeTruthy()
    expect(document.querySelector('[data-orphaned-move-input]')).toBeNull()
    unmount()

    // #11：未待命（next_turn_only）输入非空时发送按钮显式显示「待送」，而非仅靠悬停提示的裸箭头
    const idleSess = mkSession({
      key: 'claude:idle-v3',
      state: 'waiting_reply',
      delivery_cap: { mode: 'next_turn_only', can_send: true, can_wake_now: false, can_cancel_turn: false, queue_mutable: true, label: '暂存待送', reason: '会话未待命，将在下轮开始时送达' },
    })
    const { Wrapper: IdleWrap } = setupApp({ session: idleSess, turns: [] })
    render(
      <ConversationPane
        sessionKey={idleSess.key}
        listSession={idleSess}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: IdleWrap },
    )
    const ta = document.querySelector('[data-ws-input]') as HTMLTextAreaElement
    fireEvent.change(ta, { target: { value: '请继续处理' } })
    const sendBtn = document.querySelector('[data-ws-send]') as HTMLButtonElement
    expect(sendBtn.getAttribute('data-ws-send-mode')).toBe('save')
    expect(sendBtn.textContent).toContain('待送')
  })

  it('v0.10.1 复评 P0-01：保存 A 后切换会话、取消并重新编辑 B，迟到的旧 PATCH A 回执绝不清除 B', async () => {
    const sA = mkSession({ key: 'claude:p001-a', title: '会话 A' })
    const sB = mkSession({ key: 'claude:p001-b', title: '会话 B' })
    const qItem: TurnItem = {
      id: 'q-race',
      kind: 'inbox',
      web: true,
      at: '2026-12-19T08:00:00Z',
      text: '原始排队消息',
      version: 1,
      files: [],
      delivery: { status: 'queued', stage: 'saved', version: 1, mutable: true, reason: '已保存待送' },
      refs: [],
    }
    const { qc, Wrapper } = setupApp({ session: sA, turns: [] })
    qc.setQueryData(qk.session(sB.key), { session: sB, handoffs: [], relays: [] })
    qc.setQueryData(qk.turns(sA.key), {
      pageParams: [''],
      pages: [{ turns: [], pending: [qItem], agent_models: {}, running: [] }],
    })
    qc.setQueryData(qk.turns(sB.key), {
      pageParams: [''],
      pages: [{ turns: [], pending: [], agent_models: {}, running: [] }],
    })

    let resolvePatchA!: (val: unknown) => void
    const patchSpy = vi.spyOn(api, 'PATCH').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolvePatchA = resolve
        }) as never,
    )

    const commonProps = {
      explicitOpen: true,
      detailOpen: false,
      onToggleDetail: () => {},
      optimisticList: [] as OptimisticSend[],
      onOptimisticSend: () => {},
      onSendConfirmed: () => {},
      onSendUnknown: () => {},
      onSendFailed: () => {},
      onDiscardOptimistic: () => {},
    }

    const { rerender } = render(<ConversationPane {...commonProps} sessionKey={sA.key} listSession={sA} />, {
      wrapper: Wrapper,
    })

    // 1. 打开编辑并输入草稿 A，点击保存发出 PATCH A（悬空未返回）
    fireEvent.click(document.querySelector('[data-queued-edit="q-race"]') as HTMLButtonElement)
    fireEvent.change(document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement, {
      target: { value: '草稿 A' },
    })
    fireEvent.click(document.querySelector('[data-queued-edit-save]') as HTMLButtonElement)
    expect(patchSpy).toHaveBeenCalledTimes(1)

    // 2. 切去会话 B 再切回会话 A，点击取消并重新编辑 B（revision 与 A 同样为 2）
    rerender(<ConversationPane {...commonProps} sessionKey={sB.key} listSession={sB} />)
    rerender(<ConversationPane {...commonProps} sessionKey={sA.key} listSession={sA} />)
    fireEvent.click(screen.getByRole('button', { name: t.ws.editCancel }))
    expect(document.querySelector('[data-queued-editing="q-race"]')).toBeNull()

    fireEvent.click(document.querySelector('[data-queued-edit="q-race"]') as HTMLButtonElement)
    fireEvent.change(document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement, {
      target: { value: '草稿 B（新编辑）' },
    })
    const editIdB = document.querySelector('[data-queued-editing="q-race"]')?.getAttribute('data-edit-id')
    expect(editIdB).toBeTruthy()

    // 3. 旧 PATCH A 此时成功返回 -> B 的编辑器与内容必须完好无损
    resolvePatchA({
      data: {
        id: 'q-race',
        text: '草稿 A',
        version: 2,
        delivery: { status: 'queued', stage: 'saved', version: 2, mutable: true, reason: '已保存待送' },
      },
    })
    await waitFor(() => {
      const ta = document.querySelector('[data-queued-edit-textarea]') as HTMLTextAreaElement | null
      expect(ta?.value).toBe('草稿 B（新编辑）')
    })
    expect(document.querySelector('[data-queued-editing="q-race"]')?.getAttribute('data-edit-id')).toBe(editIdB)
    expect(document.querySelector('[data-queued-editing="q-race"]')?.getAttribute('data-edit-base-version')).toBe('1')
    patchSpy.mockRestore()
  })

  it('v0.10.1 复评 P0-02 & P0-03：悬浮草稿卡遮挡瞬间绝不发 /read，解除遮挡后按安全游标 T（非工具 T+3s / 元信息 T+1s）标读', async () => {
    const postSpy = vi.spyOn(api, 'POST').mockResolvedValue({ data: {} } as never)
    const sess = mkSession({
      key: 'claude:p002-003',
      unread_count: 1,
      last_interaction_at: '2026-12-19T10:00:01Z', // T+1s（有未加载新回复）
      read_cursor_at: '2026-12-19T09:59:00Z',
    })
    // 预置一个孤儿编辑草稿，挂载即渲染草稿恢复卡
    startQueuedEdit({
      sessionKey: sess.key,
      messageId: 'q-orphan-p002',
      baseVersion: 1,
      originalText: '旧消息',
      originalFiles: [],
      draftText: '草稿恢复卡内容',
    })

    const turnWithLateTool: Turn = {
      id: 't-p002',
      start: '2026-12-19T10:00:00Z',
      source: 'terminal',
      prompt: '检查',
      prompt_id: 'p-1',
      inbox: [],
      items: [],
      tools: {
        n: 1,
        sub: 0,
        names: [{ name: 'Bash', n: 1 }],
        list: [{ name: 'Bash', brief: 'go test', at: '2026-12-19T10:00:03Z' }], // T+3s 工具
      },
      messages: [
        { id: 'm-T', source_id: 'm-T', phase: 'final', seq: 1, text: '正式答复 T', at: '2026-12-19T10:00:00Z' }, // T 正文
      ],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }

    // 模拟真实 DOM 布局：初始帧 dockBody 高度已展开（top=420）盖住底部回复（sentinel top=560），即使 dockHeight 尚未同步
    let occluded = true
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.hasAttribute('data-ws-timeline')) {
        return { top: 56, bottom: 700, left: 0, right: 900, width: 900, height: 644, x: 0, y: 56, toJSON() {} } as DOMRect
      }
      if (this.hasAttribute('data-ws-dock-body') || this.hasAttribute('data-ws-dock-above')) {
        return { top: 420, bottom: 684, left: 60, right: 840, width: 780, height: 264, x: 60, y: 420, toJSON() {} } as DOMRect
      }
      if (this.hasAttribute('data-ws-bottom-sentinel')) {
        const y = occluded ? 560 : 380
        return { top: y, bottom: y + 1, left: 60, right: 840, width: 780, height: 1, x: 60, y, toJSON() {} } as DOMRect
      }
      if (this.getAttribute('data-entry') === 'm:m-T') {
        const top = occluded ? 500 : 320
        return { top, bottom: top + 56, left: 60, right: 840, width: 780, height: 56, x: 60, y: top, toJSON() {} } as DOMRect
      }
      return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0, x: 0, y: 0, toJSON() {} } as DOMRect
    })

    const { qc, Wrapper } = setupApp({ session: sess, turns: [turnWithLateTool] })
    const { rerender } = render(
      <ConversationPane
        sessionKey={sess.key}
        listSession={sess}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )

    // 1. 被草稿恢复卡真实 DOM 遮挡时，绝不发送 /read
    expect(document.querySelector('[data-ws-orphaned-draft="q-orphan-p002"]')).toBeTruthy()
    expect(postSpy).not.toHaveBeenCalled()

    // 2. 模拟滚动留白生效后回复露到恢复卡上方（occluded=false）触发滚动 -> 仅推进至正文时间 T，绝不推进至 T+1s 或 T+3s
    occluded = false
    const timeline = document.querySelector('[data-ws-timeline]') as HTMLDivElement
    fireEvent.scroll(timeline)
    await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
    expect(postSpy).toHaveBeenCalledWith(
      '/api/sessions/{key}/read',
      expect.objectContaining({
        params: { path: { key: sess.key } },
        body: { cursor_at: '2026-12-19T10:00:00Z' },
      }),
    )

    // 3. 若 read_cursor_at 已在 T，面对 T+1s 元信息与 T+3s 工具也不重复发越界 /read
    postSpy.mockClear()
    const alreadyAtT = { ...sess, read_cursor_at: '2026-12-19T10:00:00Z' }
    qc.setQueryData(qk.session(sess.key), { session: alreadyAtT, handoffs: [], relays: [] })
    rerender(
      <ConversationPane
        sessionKey={sess.key}
        listSession={alreadyAtT}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
    )
    fireEvent.scroll(timeline)
    expect(postSpy).not.toHaveBeenCalled()
    rectSpy.mockRestore()
    postSpy.mockRestore()
  })

  it('v0.10.1 复评 P1-08：搜索长代码末行 -> 手动收起 -> 关闭搜索 -> 重新搜索同词，代码块必须重新展开', async () => {
    const code48 =
      '```ts\n' +
      Array.from({ length: 47 }, (_, i) => `const line${i + 1} = ${i + 1}`).join('\n') +
      '\nconst FINAL_SENTINEL_TOKEN = 48\n```'
    const sess = mkSession({ key: 'claude:p108' })
    const turn: Turn = {
      id: 't-p108',
      start: '2026-12-19T10:00:00Z',
      end: '2026-12-19T10:01:00Z',
      source: 'terminal',
      prompt: '看长代码',
      prompt_id: 'p-108',
      inbox: [],
      items: [],
      tools: { n: 0, sub: 0, names: [], list: [] },
      messages: [{ id: 'm-code', source_id: 'm-code', phase: 'final', seq: 1, text: code48, at: '2026-12-19T10:00:10Z' }],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }
    const { Wrapper } = setupApp({ session: sess, turns: [turn] })
    render(
      <ConversationPane
        sessionKey={sess.key}
        listSession={sess}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )

    const codeBlock = () => document.querySelector('[data-ws-code-block]') as HTMLElement
    const codeToggle = () => document.querySelector('[data-ws-code-toggle]') as HTMLButtonElement
    expect(codeBlock().getAttribute('data-expanded')).toBe('0')

    // 1. 打开搜索，输入长代码末行关键词并按 Enter -> 自动展开
    fireEvent.click(document.querySelector('[data-ws-inthread-search-toggle]') as HTMLButtonElement)
    fireEvent.change(document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement, {
      target: { value: 'FINAL_SENTINEL_TOKEN' },
    })
    fireEvent.keyDown(document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement, { key: 'Enter' })
    expect(codeBlock().getAttribute('data-expanded')).toBe('1')

    // 2. 手动收起长代码块
    fireEvent.click(codeToggle())
    expect(codeBlock().getAttribute('data-expanded')).toBe('0')

    // 3. 关闭搜索
    fireEvent.click(document.querySelector('[data-ws-inthread-search-close]') as HTMLButtonElement)
    expect(document.querySelector('[data-ws-inthread-search]')).toBeNull()
    expect(codeBlock().getAttribute('data-expanded')).toBe('0')

    // 4. 重新打开搜索并搜索同一关键词 -> 必须重新展开
    fireEvent.click(document.querySelector('[data-ws-inthread-search-toggle]') as HTMLButtonElement)
    fireEvent.change(document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement, {
      target: { value: 'FINAL_SENTINEL_TOKEN' },
    })
    fireEvent.keyDown(document.querySelector('[data-ws-inthread-search-input]') as HTMLInputElement, { key: 'Enter' })
    expect(codeBlock().getAttribute('data-expanded')).toBe('1')
  })

  it('防闪烁 UI 回归：工具胶囊原地更新不挂 ws-ticker-in；右侧速览按 hover 挂载；静态送达图标不闪 ws-state-enter；悬浮状态条位于 dock-body 之外不抖动高度', async () => {
    const sess = mkSession({
      key: 'agy:no-flicker',
      tool: 'agy',
      state: 'running',
      last_tool: 'run_command · ks wait',
      last_tool_at: '2026-12-21T12:00:05Z',
    })
    const turn1: Turn = {
      id: 't-nf',
      start: '2026-12-21T12:00:00Z',
      source: 'web',
      inbox: [
        {
          id: 'w-nf',
          kind: 'inbox',
          web: true,
          text: '排查闪烁',
          at: '2026-12-21T12:00:00Z',
          delivered_at: '2026-12-21T12:00:01Z',
          delivery: { status: 'woke', stage: 'processing', reason: '已送达，处理中', version: 1 },
          refs: [],
        },
      ],
      items: [],
      tools: {
        n: 1,
        sub: 0,
        names: [{ name: 'run_command', n: 1 }],
        list: [{ name: 'run_command', brief: 'ks wait', at: '2026-12-21T12:00:05Z' }],
      },
      messages: [],
      reply_kind: 'none',
      after: [],
      after_tools: { n: 0, sub: 0, names: [], list: [] },
      notes: [],
    }

    const { qc, Wrapper } = setupApp({ session: sess, turns: [turn1] })
    render(
      <ConversationPane
        sessionKey={sess.key}
        listSession={sess}
        explicitOpen
        detailOpen={false}
        onToggleDetail={() => {}}
        optimisticList={[]}
        onOptimisticSend={() => {}}
        onSendConfirmed={() => {}}
        onSendUnknown={() => {}}
        onSendFailed={() => {}}
        onDiscardOptimistic={() => {}}
      />,
      { wrapper: Wrapper },
    )

    // 1. 聊天流与底部实时条不再挂 ws-ticker-in 透明淡入闪动；静态送达图标初次渲染不挂 ws-state-enter
    expect(document.querySelectorAll('.ws-ticker-in').length).toBe(0)
    expect(document.querySelectorAll('.ws-state-enter').length).toBe(0)

    // 2. 桌面悬浮模式下，瞬态状态条位于 data-ws-dock-body 之外，避免显隐引起 dockHeight 38px 上下跳动
    const dockBody = document.querySelector('[data-ws-dock-body]') as HTMLElement
    const statusBar = document.querySelector('[data-ws-status-bar]') as HTMLElement
    expect(dockBody).toBeTruthy()
    expect(statusBar).toBeTruthy()
    expect(dockBody.contains(statusBar)).toBe(false)

    // 3. 工具胶囊更新新步骤时原地更新文字、保留同一 DOM 节点（不销毁重建 span）
    const capsuleTextSpan = document.querySelector('[data-ws-capsule-face] .truncate') as HTMLElement
    expect(capsuleTextSpan?.textContent).toContain('ks wait')
    const turn2: Turn = {
      ...turn1,
      tools: {
        n: 2,
        sub: 0,
        names: [{ name: 'run_command', n: 2 }],
        list: [
          ...(turn1.tools.list ?? []),
          { name: 'run_command', brief: 'ks session stop codex:1', at: '2026-12-21T12:00:10Z' },
        ],
      },
    }
    qc.setQueryData(qk.turns(sess.key), {
      pageParams: [''],
      pages: [{ turns: [turn2], more: false, objects: [], pending: [], agent_models: {}, running: [] }],
    })
    await waitFor(() => {
      const capsuleTextSpanAfter = document.querySelector('[data-ws-capsule-face] .truncate') as HTMLElement
      expect(capsuleTextSpanAfter).toBe(capsuleTextSpan)
      expect(capsuleTextSpanAfter?.textContent).toContain('ks session stop')
    })
    expect(document.querySelector('[data-ws-right-peek]')).toBeNull()
  })
})
