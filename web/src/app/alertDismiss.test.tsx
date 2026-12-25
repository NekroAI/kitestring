// @vitest-environment jsdom
// 工作台推进受阻告警卡片一键忽略交互回归测试。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api, type StallAlert } from '../api/client'
import { qk } from '../api/queries'
import { TipProvider } from '../ui/base'
import { AskItem, type Ask } from './asks'
import { OutboxProvider } from './outbox'

beforeEach(() => {
  vi.stubGlobal('matchMedia', (media: string) => ({
    media,
    matches: true,
    addEventListener() {},
    removeEventListener() {},
  }))
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('工作台推进受阻告警支持一键忽略', () => {
  it('点击告警卡片右下角「忽略」调用 /api/alerts/{id}/dismiss、立刻移除缓存条目且不误触打开抽屉', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } })
    const al: StallAlert = {
      id: 'al-role-1',
      kind: 'no_aide',
      dedup_key: 'no_aide:p1',
      project_id: 'p1',
      project_name: 'kitestring',
      title: '主助理已变更为主调度',
      summary: '当前没有在线主助理，可开启主助理接任。',
      detail: '会话原为主助理，现已变更为主调度。',
      status: 'active',
      created_at: '2026-12-18T12:00:00Z',
      updated_at: '2026-12-18T12:00:00Z',
    }
    qc.setQueryData(qk.alerts, { alerts: [al] })

    const postSpy = vi.spyOn(api, 'POST').mockResolvedValue({
      data: { ok: true },
      response: new Response(JSON.stringify({ ok: true }), { status: 200 }),
    } as never)

    const onOpen = vi.fn()
    const ask: Ask = {
      key: `al:${al.id}`,
      kind: 'alert',
      title: al.title,
      at: al.created_at,
      counted: true,
      alert: al,
      projectId: al.project_id ?? '',
      projectName: al.project_name ?? '',
    }

    const Wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <TipProvider>
            <OutboxProvider>{children}</OutboxProvider>
          </TipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    )

    render(
      <AskItem a={ask} now={Date.parse('2026-12-21T12:00:00Z')} onOpen={onOpen} />,
      { wrapper: Wrapper },
    )

    const btn = document.querySelector(`[data-dismiss-alert="${al.id}"]`) as HTMLButtonElement
    expect(btn).toBeTruthy()
    expect(btn.textContent).toBe('忽略')

    fireEvent.click(btn)

    await waitFor(() => {
      expect(postSpy).toHaveBeenCalledWith('/api/alerts/{id}/dismiss', {
        params: { path: { id: al.id } },
      })
    })
    expect(onOpen).not.toHaveBeenCalled()
    await waitFor(() => {
      const cached = qc.getQueryData<{ alerts?: StallAlert[] }>(qk.alerts)
      expect(cached?.alerts).toEqual([])
    })
  })
})
