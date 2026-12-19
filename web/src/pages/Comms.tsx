import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Navigate, useLocation, useNavigate, useSearchParams } from 'react-router'
import { Globe, MessageSquare, ShieldAlert } from 'lucide-react'
import { useCommsPending, useSessions } from '../api/queries'
import { t } from '../i18n'
import { ALL, scopedPath } from '../lib/scope'
import { useDesktop } from '../lib/util'
import {
  disambiguateSessionIdentities,
  normalizeCommsSearch,
  parseCommsUrl,
  readLastThread,
  saveLastThread,
  splitAndSortWorkspaceSessions,
  threadHref,
  type OptimisticSend,
  type WebDelivery,
} from '../lib/workspace'
import { useCommand } from '../app/command'
import { useOpenSessionDetail } from '../app/nav'
import { useScope } from '../app/scope'
import { SessionDetailBody } from '../app/SessionDetail'
import { ConversationPane } from '../app/workspace/ConversationPane'
import { SessionListPane } from '../app/workspace/SessionListPane'
import { TeamCommsView } from '../app/workspace/TeamCommsView'
import { useMobileShell } from '../mobile/shell/MobileContext'
import { Button, Empty } from '../ui/base'
import { PageModeContext } from '../ui/overlay'

// 统一会话工作区（R-905）：
// - 沿用 /all/comms、/proj/<id>/comms、/w/<id>/comms 一级路由；
// - 规范会话地址 ?thread=<完整会话键>；团队通信记录显式 ?view=team；
// - 旧 ?tab=link、?chat=、?session=、?msg=、?relay=、?unsent=1 先解析再一次性规范化，无循环、无丢目标；
// - 桌面按容器实宽响应两栏 / 三栏（正文不足 560px 时详情改为右侧浮层覆盖）；手机列表 / 对话 / 详情三层切换。

export default function CommsPage() {
  const loc = useLocation()
  const sc = useScope()
  const parsed = useMemo(() => parseCommsUrl(loc.search), [loc.search])

  if (parsed.redirectLink) {
    const n = new URLSearchParams(loc.search)
    n.delete('tab')
    n.delete('project')
    const targetScope = parsed.redirectProject ? { kind: 'project' as const, id: parsed.redirectProject } : sc.scope
    return <Navigate replace to={scopedPath(targetScope, 'link', n.toString())} />
  }

  if (parsed.redirectProject) {
    const normalized = normalizeCommsSearch(loc.search)
    return <Navigate replace to={scopedPath({ kind: 'project', id: parsed.redirectProject }, 'comms', normalized)} />
  }

  if (parsed.needsNormalize) {
    const normalized = normalizeCommsSearch(loc.search)
    const target = `${loc.pathname}${normalized}`
    if (target !== `${loc.pathname}${loc.search}`) {
      return <Navigate replace to={target} />
    }
  }

  if (parsed.mode === 'team') {
    return <TeamCommsView />
  }

  return <SessionWorkspace threadParam={parsed.thread} locateParam={parsed.locate} detailParam={parsed.detailOpen} />
}

function SessionWorkspace({
  threadParam,
  locateParam,
  detailParam,
}: {
  threadParam: string | null
  locateParam: string | null
  detailParam: boolean
}) {
  const sc = useScope()
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const desktop = useDesktop()
  const mobileShell = useMobileShell()
  const { openNewSession } = useCommand()
  const openDetailDrawer = useOpenSessionDetail()

  const sessionsQ = useSessions()
  const pendingQ = useCommsPending()
  const allSessions = sessionsQ.data?.sessions ?? []
  const devices = sessionsQ.data?.devices ?? []

  // 当前空间内可见的会话列表（严格遵守空间与项目权限边界，不越权展示其他空间会话）
  const scopedSessions = useMemo(
    () => (sc.scope.kind === 'all' ? allSessions : allSessions.filter((s) => sc.inScope(s.project_id))),
    [allSessions, sc],
  )

  const unsentCount = useMemo(
    () => (pendingQ.data?.projects ?? []).filter((p) => sc.inScope(p.project_id)).reduce((n, p) => n + p.count, 0),
    [pendingQ.data, sc],
  )

  const disambig = useMemo(() => disambiguateSessionIdentities(scopedSessions), [scopedSessions])
  const sorted = useMemo(() => splitAndSortWorkspaceSessions(scopedSessions), [scopedSessions])
  const scopedByKey = useMemo(() => new Map(scopedSessions.map((s) => [s.key, s])), [scopedSessions])
  const allByKey = useMemo(() => new Map(allSessions.map((s) => [s.key, s])), [allSessions])

  // 容器实宽监测（考虑侧栏展开/收起，严格遵循 §2 宽度规则）
  const containerRef = useRef<HTMLDivElement>(null)
  const [containerW, setContainerW] = useState(() => (typeof window !== 'undefined' ? window.innerWidth : 1200))
  useEffect(() => {
    const el = containerRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const sync = () => setContainerW(Math.round(el.getBoundingClientRect().width))
    sync()
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const isSingleCol = mobileShell.active || !desktop || containerW < 768
  const listW = containerW >= 1040 ? 288 : 264
  const detailW = containerW >= 1260 ? 360 : 340
  const canInlineDetail = !isSingleCol && containerW - listW - detailW >= 560

  // 桌面无 ?thread= 时：优先恢复本范围上次有效会话，否则预览最近第一条（自动预览不标已读，explicitOpen=false）
  const fallbackPreviewKey = useMemo(() => {
    if (isSingleCol || threadParam) return null
    const saved = readLastThread(sc.scope)
    if (saved && scopedByKey.has(saved)) return saved
    return sorted.pinned[0]?.key ?? sorted.recent[0]?.key ?? sorted.history[0]?.key ?? null
  }, [isSingleCol, threadParam, sc.scope, scopedByKey, sorted])

  const activeKey = threadParam ?? fallbackPreviewKey
  const explicitOpen = !!threadParam

  // 记住上次在当前空间显式打开的有效会话
  useEffect(() => {
    if (threadParam && scopedByKey.has(threadParam)) {
      saveLastThread(sc.scope, threadParam)
    }
  }, [threadParam, scopedByKey, sc.scope])

  // 桌面详情栏开关与 URL ?detail=1 双向同步；移动端内部打开时回退历史栈，深链进入关闭时 replace，杜绝回退循环（#31）
  const openedDetailInAppRef = useRef(false)
  const openedThreadFromListRef = useRef(false)
  const [desktopDetailOpen, setDesktopDetailOpen] = useState(detailParam)
  useEffect(() => {
    setDesktopDetailOpen(detailParam)
  }, [detailParam])
  const detailOpen = isSingleCol ? detailParam : desktopDetailOpen

  const setDetailOpen = useCallback(
    (next: boolean) => {
      if (isSingleCol) {
        if (next) {
          if (!detailParam) {
            openedDetailInAppRef.current = true
            setParams(
              (p) => {
                const n = new URLSearchParams(p)
                n.set('detail', '1')
                return n
              },
              { replace: false },
            )
          }
          return
        }
        if (detailParam) {
          if (openedDetailInAppRef.current) {
            openedDetailInAppRef.current = false
            navigate(-1)
            return
          }
          setParams(
            (p) => {
              const n = new URLSearchParams(p)
              n.delete('detail')
              return n
            },
            { replace: true },
          )
        }
        return
      }
      setDesktopDetailOpen(next)
      setParams(
        (p) => {
          const n = new URLSearchParams(p)
          if (next) n.set('detail', '1')
          else n.delete('detail')
          return n
        },
        { replace: true },
      )
    },
    [isSingleCol, setParams, detailParam, navigate],
  )

  // Esc 关闭浮层详情并将焦点还给详情按钮（R-905 §9.3）
  useEffect(() => {
    if (!detailOpen || canInlineDetail) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      setDetailOpen(false)
      window.requestAnimationFrame(() => {
        document.querySelector<HTMLElement>('[data-ws-detail-toggle]')?.focus()
      })
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [detailOpen, canInlineDetail, setDetailOpen])

  // 乐观发送按会话实例隔离存储，切会话不丢失、不串线
  const [optimisticBySession, setOptimisticBySession] = useState<Record<string, OptimisticSend[]>>({})

  const handleOptimisticSend = useCallback((entry: OptimisticSend) => {
    setOptimisticBySession((prev) => {
      const list = prev[entry.sessionKey] ?? []
      const existIdx = list.findIndex((x) => x.clientRequestId === entry.clientRequestId)
      if (existIdx >= 0) {
        const next = [...list]
        next[existIdx] = entry
        return { ...prev, [entry.sessionKey]: next }
      }
      return { ...prev, [entry.sessionKey]: [...list, entry] }
    })
  }, [])

  // #05：POST 成功后用服务端返回的 ID 与 delivery 原地确认，待下一次快照接管再由 reconcileOptimisticSends 去重，消除气泡闪失空档
  const handleSendConfirmed = useCallback(
    (sessionKey: string, clientRequestId: string, ack?: { id?: string; delivery?: WebDelivery }) => {
      setOptimisticBySession((prev) => {
        const list = prev[sessionKey]
        if (!list) return prev
        return {
          ...prev,
          [sessionKey]: list.map((x) =>
            x.clientRequestId === clientRequestId
              ? {
                  ...x,
                  state: 'confirmed',
                  serverId: ack?.id ?? x.serverId,
                  delivery: ack?.delivery ?? x.delivery,
                  error: undefined,
                }
              : x,
          ),
        }
      })
    },
    [],
  )

  const handleSendUnknown = useCallback((sessionKey: string, clientRequestId: string) => {
    setOptimisticBySession((prev) => {
      const list = prev[sessionKey]
      if (!list) return prev
      return {
        ...prev,
        [sessionKey]: list.map((x) => (x.clientRequestId === clientRequestId ? { ...x, state: 'unknown' } : x)),
      }
    })
  }, [])

  const handleSendFailed = useCallback((sessionKey: string, clientRequestId: string, error: string) => {
    setOptimisticBySession((prev) => {
      const list = prev[sessionKey]
      if (!list) return prev
      return {
        ...prev,
        [sessionKey]: list.map((x) => (x.clientRequestId === clientRequestId ? { ...x, state: 'failed', error } : x)),
      }
    })
  }, [])

  const handleDiscardOptimistic = useCallback((sessionKey: string, clientRequestId: string) => {
    setOptimisticBySession((prev) => {
      const list = prev[sessionKey]
      if (!list) return prev
      return { ...prev, [sessionKey]: list.filter((x) => x.clientRequestId !== clientRequestId) }
    })
  }, [])

  // A4：服务端权威列表（turns/pending）首次匹配到已确认记录后，立即从父级存储永久回收，绝不在换页或切回时复活旧 v1
  const handleReclaimOptimistic = useCallback((sessionKey: string, clientRequestIds: readonly string[]) => {
    if (!clientRequestIds.length) return
    const drop = new Set(clientRequestIds)
    setOptimisticBySession((prev) => {
      const list = prev[sessionKey]
      if (!list || !list.some((x) => drop.has(x.clientRequestId))) return prev
      const next = list.filter((x) => !drop.has(x.clientRequestId))
      if (next.length === 0) {
        const copy = { ...prev }
        delete copy[sessionKey]
        return copy
      }
      return { ...prev, [sessionKey]: next }
    })
  }, [])

  // B7：关闭未找到定位提示条时清理 URL 中的 ?locate=，避免状态复位后重复触发定位横幅
  const handleClearLocate = useCallback(() => {
    if (!locateParam) return
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.delete('locate')
        return n
      },
      { replace: true },
    )
  }, [locateParam, setParams])

  // 切换会话：桌面工作区内使用 replace（返回一次回到原来源页），手机从列表进会话使用 push 并记录来源（#31）
  const handleSelectSession = useCallback(
    (key: string) => {
      if (isSingleCol && !threadParam) {
        openedThreadFromListRef.current = true
      }
      const target = scopedByKey.get(key)
      const href = threadHref(sc.scope, key, { projectId: target?.project_id, members: sc.members })
      navigate(href, { replace: !isSingleCol && !!threadParam })
    },
    [scopedByKey, sc.scope, sc.members, navigate, isSingleCol, threadParam],
  )

  const handleBackToList = useCallback(() => {
    if (detailParam) {
      setDetailOpen(false)
      return
    }
    if (isSingleCol && openedThreadFromListRef.current) {
      openedThreadFromListRef.current = false
      navigate(-1)
      return
    }
    const n = new URLSearchParams(params)
    n.delete('thread')
    n.delete('locate')
    n.delete('detail')
    setParams(n, { replace: true })
  }, [detailParam, setDetailOpen, isSingleCol, navigate, params, setParams])

  const handleNewSession = () => {
    openNewSession(sc.projectId ? { projectId: sc.projectId } : undefined)
  }

  const handleSwitchAllSpaces = () => {
    if (activeKey) {
      navigate(threadHref(ALL, activeKey))
    } else {
      navigate(scopedPath(ALL, 'comms'))
    }
  }

  // 安全退路检查：URL 指定了 ?thread= 但失效或不属于当前空间时，绝不静默切到其他实例接受输入（R-905 §1）
  const loaded = sessionsQ.isSuccess
  const inScopeSession = activeKey ? scopedByKey.get(activeKey) : undefined
  const existsAnywhere = activeKey ? allByKey.has(activeKey) : false
  const isOutOfScope = !!threadParam && loaded && !inScopeSession && existsAnywhere && sc.scope.kind !== 'all'
  const isNotFound = !!threadParam && loaded && !existsAnywhere

  const rightBody = (() => {
    if (isOutOfScope) {
      return (
        <div data-ws-out-of-scope="" className="flex min-h-0 flex-1 items-center justify-center p-6">
          <Empty
            icon={<Globe />}
            title={t.ws.outOfScopeTitle}
            action={
              <Button variant="primary" onClick={handleSwitchAllSpaces}>
                {t.ws.switchToAll}
              </Button>
            }
          >
            {t.ws.outOfScopeSub}
          </Empty>
        </div>
      )
    }

    if (isNotFound) {
      return (
        <div data-ws-not-found="" className="flex min-h-0 flex-1 items-center justify-center p-6">
          <Empty
            icon={<ShieldAlert />}
            title={t.ws.notFoundTitle}
            action={
              <Button variant="soft" onClick={handleBackToList}>
                {t.ws.backToList}
              </Button>
            }
          >
            {t.ws.notFoundSub}
          </Empty>
        </div>
      )
    }

    if (!activeKey) {
      return (
        <div data-ws-empty-pane="" className="flex min-h-0 flex-1 items-center justify-center p-6">
          <Empty
            icon={<MessageSquare />}
            title={t.ws.pickPrompt}
            action={
              <Button variant="primary" onClick={handleNewSession}>
                {t.ws.newSession}
              </Button>
            }
          >
            {t.ws.pickSub}
          </Empty>
        </div>
      )
    }

    return (
      <ConversationPane
        sessionKey={activeKey}
        listSession={inScopeSession}
        disambig={disambig.get(activeKey)}
        explicitOpen={explicitOpen}
        isObscured={isSingleCol && detailOpen}
        locateId={locateParam}
        detailOpen={detailOpen}
        onToggleDetail={() => setDetailOpen(!detailOpen)}
        showMobileBack={isSingleCol}
        onBackMobile={handleBackToList}
        optimisticList={optimisticBySession[activeKey] ?? []}
        onOptimisticSend={handleOptimisticSend}
        onSendConfirmed={handleSendConfirmed}
        onSendUnknown={handleSendUnknown}
        onSendFailed={handleSendFailed}
        onDiscardOptimistic={handleDiscardOptimistic}
        onReclaimOptimistic={handleReclaimOptimistic}
        onClearLocate={handleClearLocate}
      />
    )
  })()

  // 移动端单列三层：列表 / 全屏对话 / 详情页
  if (isSingleCol) {
    if (!threadParam) {
      return (
        <div ref={containerRef} data-ws-root="mobile-list" className="ws-scope -mx-4 -mt-3 flex min-h-0 flex-1 flex-col">
          <SessionListPane
            sessions={scopedSessions}
            devices={devices}
            scope={sc.scope}
            scopeName={sc.name}
            members={sc.members}
            activeKey={null}
            unsentCount={unsentCount}
            mobile
            onSelect={handleSelectSession}
            onOpenDetail={openDetailDrawer}
            onNewSession={handleNewSession}
            onSwitchAllSpaces={handleSwitchAllSpaces}
          />
        </div>
      )
    }

    return (
      <div
        ref={containerRef}
        data-ws-root="mobile-thread"
        className="ws-scope relative flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden bg-bg"
      >
        {rightBody}
        {detailOpen && activeKey && !isOutOfScope && !isNotFound && (
          <PageModeContext.Provider value={true}>
            <div
              data-ws-mobile-detail=""
              className="absolute inset-0 z-20 flex min-h-0 flex-col bg-surface"
            >
              <SessionDetailBody
                sessionKey={activeKey}
                showBack
                onClose={() => setDetailOpen(false)}
              />
            </div>
          </PageModeContext.Provider>
        )}
      </div>
    )
  }

  // 桌面两栏 / 三栏（连续平面，栏间细线，满视口高）
  return (
    <div
      ref={containerRef}
      data-ws-root="desktop"
      className="ws-scope relative flex h-dvh min-h-0 w-full overflow-hidden bg-bg"
    >
      <div style={{ width: listW }} className="flex min-h-0 shrink-0 flex-col">
        <SessionListPane
          sessions={scopedSessions}
          devices={devices}
          scope={sc.scope}
          scopeName={sc.name}
          members={sc.members}
          activeKey={activeKey}
          unsentCount={unsentCount}
          onSelect={handleSelectSession}
          onOpenDetail={openDetailDrawer}
          onNewSession={handleNewSession}
          onSwitchAllSpaces={handleSwitchAllSpaces}
          className="h-full"
        />
      </div>

      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden">
        {rightBody}

        {/* 详情右栏：正文剩余 >= 560px 时并排展开；不足 560px 时右侧浮层覆盖（不挤扁正文） */}
        {detailOpen && activeKey && !isOutOfScope && !isNotFound && canInlineDetail && (
          <aside
            style={{ width: detailW }}
            data-ws-detail-inline=""
            className="flex min-h-0 shrink-0 flex-col border-l border-line bg-surface"
          >
            <SessionDetailBody sessionKey={activeKey} onClose={() => setDetailOpen(false)} />
          </aside>
        )}
      </div>

      {detailOpen && activeKey && !isOutOfScope && !isNotFound && !canInlineDetail && (
        <>
          <div
            aria-hidden
            onClick={() => setDetailOpen(false)}
            className="absolute inset-0 z-20 bg-black/15 transition-opacity dark:bg-black/35"
          />
          <aside
            style={{ width: Math.min(detailW, Math.max(300, containerW - 48)) }}
            data-ws-detail-overlay=""
            className="absolute inset-y-0 right-0 z-30 flex min-h-0 flex-col border-l border-line bg-surface shadow-lg"
          >
            <SessionDetailBody sessionKey={activeKey} onClose={() => setDetailOpen(false)} />
          </aside>
        </>
      )}
    </div>
  )
}
