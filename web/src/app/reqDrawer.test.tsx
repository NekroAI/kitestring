// @vitest-environment jsdom
// R-712：在工作台放行草稿（答完放行决策）后，需求由「草稿」变「待开发」，ReqView 的 coverMove 由真变假，
// 需求头部（Brief / PageHead）的 hideMovePending 随之由真变假。修前写成 `!hideMovePending && usePending(...)`，
// 这一次渲染比上一次多调了一个 hook，React 报 #310（Rendered more hooks than during the previous render）整页白屏。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import type { Requirement } from '../api/client'
import { Brief, PageHead } from './reqDrawer'
import { Crash } from '../ui/crash'
import { t } from '../i18n'

const req = (over: Partial<Requirement> = {}) =>
  ({
    id: 'r1',
    code: 'R-1',
    title: '示例需求',
    detail: '',
    acceptance: '',
    status: 'draft',
    priority: 'P2',
    project_id: 'p1',
    sessions: [],
    created_at: '2026-12-10T00:00:00Z',
    updated_at: '2026-12-10T00:00:00Z',
    ...over,
  }) as unknown as Requirement

function wrap() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } })
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>
  )
}

// R-905：会话链接会根据桌面断点选择导航方式，jsdom 没有 matchMedia。
beforeEach(() => {
  vi.stubGlobal('matchMedia', (media: string) => ({
    media, matches: true, addEventListener() {}, removeEventListener() {},
  }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('需求头部在放行草稿前后 hook 数量不变（R-712）', () => {
  it.each([
    ['Brief', (r: Requirement, hide: boolean) => <Brief r={r} hideMovePending={hide} />],
    ['PageHead', (r: Requirement, hide: boolean) => <PageHead r={r} hideMovePending={hide} />],
  ])('%s：草稿（隐藏移动标记）→ 待开发（显示移动标记）不报错', (_name, el) => {
    const errs = vi.spyOn(console, 'error').mockImplementation(() => {})
    const v = render(el(req(), true), { wrapper: wrap() })
    expect(screen.getAllByText('示例需求').length).toBeGreaterThan(0)
    // 处理完：草稿放行，hideMovePending 变假
    expect(() => v.rerender(el(req({ status: 'ready' }), false))).not.toThrow()
    // 再反过来（撤回放行）也不报错
    expect(() => v.rerender(el(req(), true))).not.toThrow()
    const hookErr = errs.mock.calls.flat().some((x) => /more hooks|fewer hooks|order of Hooks|#310|#300/i.test(String(x)))
    errs.mockRestore()
    expect(hookErr).toBe(false)
    expect(screen.getAllByText('示例需求').length).toBeGreaterThan(0)
  })
})

describe('错误边界（R-712）', () => {
  function Boom({ on }: { on: boolean }) {
    if (on) throw new Error('boom')
    return <div>正常内容</div>
  }

  it('子树出错时显示可恢复的提示，不整块白屏；切到下一件自动恢复', () => {
    const errs = vi.spyOn(console, 'error').mockImplementation(() => {})
    const onClose = vi.fn()
    const v = render(
      <Crash resetKey="a" onClose={onClose}>
        <Boom on />
      </Crash>,
    )
    expect(screen.getByRole('alert').textContent).toContain(t.crash.title)
    expect(screen.getByText(t.common.retry)).toBeTruthy()
    expect(screen.getByText(t.crash.reload)).toBeTruthy()
    screen.getByText(t.common.close).click()
    expect(onClose).toHaveBeenCalled()
    v.rerender(
      <Crash resetKey="b" onClose={onClose}>
        <Boom on={false} />
      </Crash>,
    )
    expect(screen.getByText('正常内容')).toBeTruthy()
    errs.mockRestore()
  })
})
