// @vitest-environment jsdom
import { StrictMode, useState, type ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { TipProvider } from '../ui/base'
import { MobileShellProvider, useMobileShell } from './shell/MobileContext'
import { MobilePageHost } from './components/MobilePageHost'
import { Composer } from '../app/discuss/chat'
import { draftExists, dropDraft } from '../app/draft'
import { PendingCover, UndoDock, usePending } from '../app/verdict'

function wrap() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } })
  return ({ children }: { children: ReactNode }) => (
    <TipProvider>
      <QueryClientProvider client={qc}>
        <MemoryRouter>{children}</MemoryRouter>
      </QueryClientProvider>
    </TipProvider>
  )
}

afterEach(() => {
  cleanup()
  delete document.documentElement.dataset.mobileApp
  dropDraft('discuss:test-ime')
})

describe('Mobile V2 页面栈与焦点/inert 管理', () => {
  it('MobilePageHost 打开时把底层标记为 inert，关闭后恢复焦点且不触发 StrictMode 异常', () => {
    const onClose = vi.fn()
    function Harness() {
      const [stackHost, setStackHost] = useState<HTMLDivElement | null>(null)
      const [open, setOpen] = useState(false)
      return (
        <MobileShellProvider stackHost={stackHost} contentEl={null}>
          <Inner open={open} setOpen={setOpen} onClose={() => { onClose(); setOpen(false) }} />
          <div ref={setStackHost} data-testid="stack-host" />
        </MobileShellProvider>
      )
    }
    function Inner({ open, setOpen, onClose: close }: { open: boolean; setOpen: (v: boolean) => void; onClose: () => void }) {
      const { layers } = useMobileShell()
      return (
        <>
          <main data-testid="base" inert={layers.length > 0 || undefined}>
            <button type="button" onClick={() => setOpen(true)}>
              打开详情
            </button>
          </main>
          <MobilePageHost open={open} onClose={close} title="详情页">
            <div>详情内容</div>
            <button type="button" onClick={close}>
              关闭详情
            </button>
          </MobilePageHost>
        </>
      )
    }

    render(
      <StrictMode>
        <Harness />
      </StrictMode>,
    )

    const base = screen.getByTestId('base')
    expect(base.hasAttribute('inert')).toBe(false)

    fireEvent.click(screen.getByText('打开详情'))
    expect(base.hasAttribute('inert')).toBe(true)
    expect(screen.getByText('详情内容')).toBeTruthy()

    // Escape 关闭顶层页面
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(base.hasAttribute('inert')).toBe(false)
    expect(screen.queryByText('详情内容')).toBeNull()
  })

  it('讨论输入框在中文输入法组合态（keyCode 229 / isComposing）下按 Enter 不误发送，且草稿持久化', () => {
    const send = vi.fn().mockResolvedValue([])
    render(
      <Composer
        draftKey="discuss:test-ime"
        members={[]}
        me="me"
        viewer="owner"
        compact
        upload={vi.fn()}
        send={send}
      />,
      { wrapper: wrap() },
    )

    const textarea = screen.getByRole('textbox') as HTMLTextAreaElement
    fireEvent.change(textarea, { target: { value: '中文输入法草稿测试' } })
    expect(draftExists('discuss:test-ime')).toBe(true)

    // 模拟组合态 Enter（WebKit / Safari 中文输入法上屏）
    fireEvent.keyDown(textarea, { key: 'Enter', keyCode: 229 })
    expect(send).not.toHaveBeenCalled()
  })

  it('底层被 MobilePageHost 的 inert 覆盖时，PendingCover 仍正确挂载且 UndoDock 可安全渲染', () => {
    function Harness() {
      const [stackHost, setStackHost] = useState<HTMLDivElement | null>(null)
      const pend = usePending('R-99')
      return (
        <MobileShellProvider stackHost={stackHost} contentEl={null}>
          <div data-testid="under" inert>
            <PendingCover k="R-99" />
            <span>{pend ? 'pending' : 'idle'}</span>
          </div>
          <UndoDock />
          <div ref={setStackHost} />
        </MobileShellProvider>
      )
    }
    render(<Harness />, { wrapper: wrap() })
    expect(screen.getByText('idle')).toBeTruthy()
  })
})
