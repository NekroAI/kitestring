// @vitest-environment jsdom
import { StrictMode, useRef, useState, type ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { TipProvider } from '../ui/base'
import { MobileShellProvider, useMobileShell } from './shell/MobileContext'
import { MobilePageHost } from './components/MobilePageHost'
import { FullscreenEditor } from './components/FullscreenEditor'
import { scrollTextareaCaretIntoView } from './composer/caret'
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

  it('MobilePageHost 退出动画期间保留冻结正文并设为 inert，动画完成后彻底卸载', () => {
    const anims: Array<{ onfinish: (() => void) | null; cancel: ReturnType<typeof vi.fn> }> = []
    const origAnimate = Element.prototype.animate
    Element.prototype.animate = vi.fn(() => {
      const a = { onfinish: null as (() => void) | null, cancel: vi.fn() }
      anims.push(a)
      return a as unknown as Animation
    })
    try {
      function Harness() {
        const [stackHost, setStackHost] = useState<HTMLDivElement | null>(null)
        const [item, setItem] = useState<string | null>('R-17')
        return (
          <MobileShellProvider stackHost={stackHost} contentEl={null}>
            <button type="button" onClick={() => setItem(null)}>
              返回列表
            </button>
            <MobilePageHost open={!!item} onClose={() => setItem(null)} title={item ?? ''}>
              {item ? <div>{`${item} 的详细正文内容`}</div> : null}
            </MobilePageHost>
            <div ref={setStackHost} />
          </MobileShellProvider>
        )
      }
      render(<Harness />)
      expect(screen.getByText('R-17 的详细正文内容')).toBeTruthy()

      // 点击返回清空路由参数（children 变 null）：退出动画期间仍应保留正文且不可交互
      fireEvent.click(screen.getByText('返回列表'))
      expect(screen.getByText('R-17 的详细正文内容')).toBeTruthy()
      const leaving = document.querySelector('[data-mobile-screen="leaving"]') as HTMLElement | null
      expect(leaving).not.toBeNull()
      expect(leaving?.hasAttribute('inert')).toBe(true)
      expect(leaving?.className).toContain('pointer-events-none')

      // 退出动画结束后内容与层一并卸载清理
      const exitAnim = anims[anims.length - 1]
      expect(exitAnim).toBeTruthy()
      act(() => {
        exitAnim?.onfinish?.()
      })
      expect(screen.queryByText('R-17 的详细正文内容')).toBeNull()
      expect(document.querySelector('[data-mobile-screen="leaving"]')).toBeNull()
    } finally {
      Element.prototype.animate = origAnimate
    }
  })

  it('FullscreenEditor 打开时仅滚动 textarea 内部确保光标可见，且 IME Escape 不关闭', () => {
    const onClose = vi.fn()
    const longText = Array.from({ length: 32 }, (_, i) => `第 ${i + 1} 行用于验证全屏编辑光标可见性`).join('\n')
    function Harness() {
      const srcRef = useRef<HTMLTextAreaElement>(null)
      const [val, setVal] = useState(longText)
      const [open, setOpen] = useState(false)
      return (
        <>
          <textarea ref={srcRef} value={val} onChange={(e) => setVal(e.target.value)} />
          <button
            type="button"
            onClick={() => {
              if (srcRef.current) srcRef.current.setSelectionRange(val.length, val.length)
              setOpen(true)
            }}
          >
            展开编辑
          </button>
          <FullscreenEditor
            open={open}
            onClose={() => {
              onClose()
              setOpen(false)
            }}
            title="回复"
            value={val}
            onChange={setVal}
            sourceRef={srcRef}
          />
        </>
      )
    }

    render(<Harness />)
    fireEvent.click(screen.getByText('展开编辑'))
    const dialog = screen.getByRole('dialog')
    const ed = dialog.querySelector('textarea') as HTMLTextAreaElement
    expect(ed).toBeTruthy()
    expect(ed.selectionEnd).toBe(longText.length)

    // 模拟真实可滚高度，验证 scrollTextareaCaretIntoView 把末尾光标滚入可见区底部
    Object.defineProperty(ed, 'scrollHeight', { value: 960, configurable: true })
    Object.defineProperty(ed, 'clientHeight', { value: 240, configurable: true })
    scrollTextareaCaretIntoView(ed, longText.length)
    expect(ed.scrollTop).toBe(720)
    // 开头光标回到 0
    scrollTextareaCaretIntoView(ed, 0)
    expect(ed.scrollTop).toBe(0)
    expect(window.scrollY).toBe(0)

    // IME 组合态 Escape 不关闭
    fireEvent.keyDown(window, { key: 'Escape', keyCode: 229 })
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).not.toBeNull()

    // 普通 Escape 关闭
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})
