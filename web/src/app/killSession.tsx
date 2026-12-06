import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Check, MonitorDot, Power, Terminal } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Schemas, type Session } from '../api/client'
import { useSessions } from '../api/queries'
import { t } from '../i18n'
import { activeKillReqs, defaultKillMode, formatKillToast, killBgCount, killHarnessLabel, type KillMode } from '../lib/killSession'
import { cx } from '../lib/util'
import { Blank, Button } from '../ui/base'
import { displayState, RoleBadge, StatusDot, ToolMark } from '../ui/marks'
import { Modal } from '../ui/overlay'
import { sessionTitle } from './SessionCard'

type KillOut = Schemas['KillSessionOutBody']

export const KillIcon = Power

const KillCtx = createContext<(s: Session) => void>(() => {})

export function useKillSession() {
  return useContext(KillCtx)
}

export function KillSessionProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient()
  const sessions = useSessions().data?.sessions
  const [target, setTarget] = useState<Session | null>(null)
  const [mode, setMode] = useState<KillMode>('graceful')
  const [closeTerminal, setCloseTerminal] = useState(false)
  const [killBgTasks, setKillBgTasks] = useState(false)
  const [busy, setBusy] = useState(false)
  const [forceState, setForceState] = useState<KillOut | null>(null)
  const [errorText, setErrorText] = useState<string | null>(null)

  // 用实时会话列表刷新弹窗里的状态、多终端数与后台任务数
  const live = useMemo(() => {
    if (!target) return null
    return sessions?.find((x) => x.key === target.key) ?? target
  }, [sessions, target])

  const open = useCallback((s: Session) => {
    setTarget(s)
    setMode(defaultKillMode(s))
    setCloseTerminal(false)
    setKillBgTasks(false)
    setBusy(false)
    setForceState(null)
    setErrorText(null)
  }, [])

  const close = useCallback(() => {
    if (busy) return
    setTarget(null)
    setForceState(null)
    setErrorText(null)
  }, [busy])

  const submit = async (force: boolean) => {
    if (!live || busy) return
    setBusy(true)
    setErrorText(null)
    const effectiveMode: KillMode = force ? 'immediate' : mode
    const termEnabled = Boolean(live.remote_kill_terminal)
    const bgCount = killBgCount(live)
    try {
      const res = (await unwrap(
        api.POST('/api/sessions/{key}/kill', {
          params: { path: { key: live.key } },
          body: {
            mode: effectiveMode,
            force,
            close_terminal: termEnabled && closeTerminal,
            kill_bg_tasks: bgCount > 0 && killBgTasks,
          },
        }),
      )) as KillOut
      void qc.invalidateQueries({ queryKey: ['sessions'] })
      void qc.invalidateQueries({ queryKey: ['orphans'] })
      if (res.result === 'running') {
        setForceState(res)
        return
      }
      if (res.result === 'refused' || res.result === 'failed') {
        setErrorText(res.detail || res.message)
        return
      }
      const { title, description } = formatKillToast(res)
      toast.success(title, description ? { description } : undefined)
      setTarget(null)
      setForceState(null)
    } catch (e) {
      setErrorText(errMsg(e, t.fail.killSession))
    } finally {
      setBusy(false)
    }
  }

  const reqs = live ? activeKillReqs(live) : []
  const bgCount = live ? killBgCount(live) : 0
  const termSupported = Boolean(live?.remote_kill_terminal)
  const ds = live ? displayState(live) : 'idle'
  const statusLabel = live ? (live.offline_at ? t.turns.st.offline : live.stopped_at ? t.stop.stopping : (t.turns.st[ds] ?? t.state[ds] ?? ds)) : ''

  return (
    <KillCtx.Provider value={open}>
      {children}
      <Modal
        open={!!live}
        onClose={close}
        title={forceState ? t.kill.forceTitle : t.kill.title}
        description={forceState ? undefined : t.kill.description}
        footer={
          forceState ? (
            <>
              <Button variant="ghost" disabled={busy} onClick={close}>
                {t.common.cancel}
              </Button>
              <Button variant="danger" loading={busy} onClick={() => void submit(true)}>
                {busy ? t.kill.forcing : t.kill.forceSubmit}
              </Button>
            </>
          ) : (
            <>
              <Button variant="ghost" disabled={busy} onClick={close}>
                {t.common.cancel}
              </Button>
              <Button variant="danger" loading={busy} onClick={() => void submit(false)}>
                {busy ? t.kill.submitting : mode === 'graceful' ? t.kill.modeGraceful : t.kill.modeImmediate}
              </Button>
            </>
          )
        }
      >
        {live && (
          <div className="space-y-4">
            {/* 会话基本信息与当前状态 */}
            <div className="rounded-xl border border-line bg-sunken/70 p-3 text-[13px]" data-kill-info>
              <div className="flex flex-wrap items-center gap-2">
                <RoleBadge s={live} />
                <span className="min-w-0 flex-1 truncate font-medium text-fg">{sessionTitle(live)}</span>
                <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full bg-surface px-2 py-0.5 text-[12px] font-medium text-fg">
                  <StatusDot state={live.offline_at ? 'ended' : ds} />
                  {statusLabel}
                </span>
              </div>
              <dl className="mt-2.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-[12.5px]">
                <dt className="text-fg-3">{t.kill.info.role}</dt>
                <dd className="truncate text-fg">{live.role && t.role[live.role] ? t.role[live.role] : t.kill.info.roleNone}</dd>
                <dt className="text-fg-3">{t.kill.info.project}</dt>
                <dd className="truncate text-fg">{live.project_name || t.kill.info.projectNone}</dd>
                <dt className="text-fg-3">{t.kill.info.device}</dt>
                <dd className="truncate text-fg">{live.device_name || <Blank />}</dd>
                <dt className="text-fg-3">{t.kill.info.harness}</dt>
                <dd className="flex min-w-0 items-center gap-1.5 text-fg">
                  <ToolMark tool={live.tool} size="sm" />
                  <span className="truncate">{killHarnessLabel(live, t.tool, t.kill.harnessCli)}</span>
                </dd>
                <dt className="text-fg-3">{t.kill.info.reqs}</dt>
                <dd className="min-w-0 text-fg">
                  {reqs.length > 0 ? (
                    <div className="space-y-0.5">
                      {reqs.slice(0, 3).map((r) => (
                        <div key={r.code} className="truncate">
                          <span className="font-mono text-[12px] text-fg-2">{r.code}</span> {r.title}
                        </div>
                      ))}
                      {reqs.length > 3 && <div className="text-xs text-fg-3">+{reqs.length - 3}</div>}
                    </div>
                  ) : (
                    <span className="text-fg-3">{t.kill.info.reqsNone}</span>
                  )}
                </dd>
                {bgCount > 0 && (
                  <>
                    <dt className="text-fg-3">{t.kill.info.bgTasks}</dt>
                    <dd className="text-fg tabular">{t.kill.info.bgTasksCount(bgCount)}</dd>
                  </>
                )}
              </dl>
            </div>

            {(live.terminal_count ?? 0) > 1 && (
              <div className="flex items-start gap-2 rounded-lg bg-accent-soft/70 px-3 py-2 text-[12.5px] leading-relaxed text-fg-2">
                <MonitorDot className="mt-0.5 size-4 shrink-0 text-accent" />
                <span>{t.kill.multiTerminal(live.terminal_count!)}</span>
              </div>
            )}

            {live.kill_after_stop && !forceState && (
              <div className="rounded-lg bg-wait-soft/70 px-3 py-2 text-[12.5px] leading-relaxed text-fg-2">{t.kill.drainingNotice}</div>
            )}

            {forceState ? (
              <div className="space-y-2 rounded-xl border border-danger/35 bg-danger-soft/50 p-3 text-[13px] leading-relaxed text-fg" data-kill-force>
                <div className="flex items-start gap-2">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-danger" />
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="font-medium text-danger">{forceState.message}</div>
                    <p className="text-[12.5px] text-fg-2">{t.kill.forceDesc}</p>
                    {forceState.bg_detail && <p className="text-[12px] text-fg-3">{forceState.bg_detail}</p>}
                  </div>
                </div>
              </div>
            ) : (
              <>
                {/* 结束方式选择：收尾后结束 / 立即结束 */}
                <div className="space-y-1.5" role="radiogroup" aria-label={t.kill.modeLabel}>
                  <div className="text-[12px] font-medium text-fg-3">{t.kill.modeLabel}</div>
                  <div className="grid gap-2">
                    {(
                      [
                        { value: 'graceful' as const, label: t.kill.modeGraceful, desc: t.kill.modeGracefulDesc },
                        { value: 'immediate' as const, label: t.kill.modeImmediate, desc: t.kill.modeImmediateDesc },
                      ]
                    ).map((opt) => {
                      const active = mode === opt.value
                      return (
                        <button
                          key={opt.value}
                          type="button"
                          role="radio"
                          aria-checked={active}
                          disabled={busy}
                          onClick={() => setMode(opt.value)}
                          className={cx(
                            'flex items-start gap-2.5 rounded-xl border p-3 text-left transition-colors',
                            active ? 'border-accent bg-accent-soft/45' : 'border-line bg-surface hover:border-line-strong hover:bg-hover/60',
                          )}
                        >
                          <span className={cx('mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full border', active ? 'border-accent' : 'border-line-strong')}>
                            {active && <span className="size-2 rounded-full bg-accent" />}
                          </span>
                          <span className="min-w-0 flex-1">
                            <span className="block text-[13.5px] font-medium text-fg">{opt.label}</span>
                            <span className="mt-0.5 block text-[12px] leading-relaxed text-fg-3">{opt.desc}</span>
                          </span>
                        </button>
                      )
                    })}
                  </div>
                </div>

                {/* 勾选项：同时关闭终端 + （有后台任务时）同时结束 N 个后台任务 */}
                <div className="space-y-2">
                  <button
                    type="button"
                    role="checkbox"
                    aria-checked={termSupported && closeTerminal}
                    disabled={busy || !termSupported}
                    onClick={() => termSupported && setCloseTerminal((v) => !v)}
                    className={cx(
                      'flex w-full items-start gap-2.5 rounded-xl border border-line bg-surface p-3 text-left transition-colors',
                      termSupported ? 'hover:border-line-strong hover:bg-hover/60' : 'cursor-not-allowed opacity-60',
                    )}
                  >
                    <span
                      className={cx(
                        'mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-[4px] border',
                        termSupported && closeTerminal ? 'border-accent bg-accent text-bg' : 'border-line-strong',
                      )}
                    >
                      {termSupported && closeTerminal && <Check className="size-3" strokeWidth={3} />}
                    </span>
                    <span className="min-w-0 flex-1">
                      <span className="flex items-center gap-1.5 text-[13px] font-medium text-fg">
                        <Terminal className="size-3.5 text-fg-3" />
                        {t.kill.closeTerminal}
                      </span>
                      <span className="mt-0.5 block text-[12px] leading-relaxed text-fg-3">
                        {termSupported ? t.kill.closeTerminalHint : t.kill.closeTerminalWinHint}
                      </span>
                    </span>
                  </button>

                  {bgCount > 0 && (
                    <button
                      type="button"
                      role="checkbox"
                      aria-checked={killBgTasks}
                      disabled={busy}
                      onClick={() => setKillBgTasks((v) => !v)}
                      data-kill-bg-toggle
                      className="flex w-full items-start gap-2.5 rounded-xl border border-line bg-surface p-3 text-left transition-colors hover:border-line-strong hover:bg-hover/60"
                    >
                      <span
                        className={cx(
                          'mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-[4px] border',
                          killBgTasks ? 'border-accent bg-accent text-bg' : 'border-line-strong',
                        )}
                      >
                        {killBgTasks && <Check className="size-3" strokeWidth={3} />}
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className="block text-[13px] font-medium text-fg tabular">{t.kill.killBg(bgCount)}</span>
                        <span className="mt-0.5 block text-[12px] leading-relaxed text-fg-3">{t.kill.killBgHint}</span>
                      </span>
                    </button>
                  )}
                </div>
              </>
            )}

            {errorText && (
              <div className="rounded-lg border border-danger/35 bg-danger-soft/50 px-3 py-2 text-[12.5px] leading-relaxed text-danger" role="alert">
                {errorText}
              </div>
            )}
          </div>
        )}
      </Modal>
    </KillCtx.Provider>
  )
}
