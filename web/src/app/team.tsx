import { Copy, PowerOff, UserPlus } from 'lucide-react'
import { toast } from 'sonner'
import { useQueryClient } from '@tanstack/react-query'
import { api, errMsg, unwrap, type Project, type Session } from '../api/client'
import { t } from '../i18n'
import { copyText, cx, relTime } from '../lib/util'
import { Button } from '../ui/base'
import { useConfirm } from '../ui/overlay'
import { presence, presenceDot } from '../ui/marks'
import { ProjGlyph } from '../ui/refmark'
import { useActions } from './actions'
import { canStop, OfflineCmd, StopIcon } from './compact'

// 原项目页（/projects）上「这个项目的人手」相关的部件，R-510 去掉项目页后搬到工作台：
//   Team：常驻身份一行（主调度 / 主助理在线状态、开发在线数），工作台左栏「常驻身份」用；
//   OfflineSeat：主调度 / 主助理空等下线后的接任命令（R-272），接在「常驻身份」那一行下面；
//   NeedDevs：你批准了开启开发会话后显示接入语（R-169），工作台左栏「待处理」上方；
//   StopAll：「全部停下…」（R-291），单项目范围的工作台顶栏。

// Team：这个项目有没有主调度、几个开发在线（R-84）。没有任何身份会话时不显示；开发离线不当异常（R-169）。
export function Team({ sessions }: { sessions: Session[] }) {
  const pm = sessions.filter((s) => s.role === 'pm').sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))[0]
  const aide = sessions.filter((s) => s.role === 'aide' && (s.state !== 'ended' || !!s.offline_at)).sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))[0]
  const devs = sessions.filter((s) => s.role === 'dev' && s.state !== 'ended')
  const online = devs.filter((s) => ['standby', 'working'].includes(presence(s))).length
  if (!pm && !devs.length && !aide) return null
  const pp = pm ? presence(pm) : 'ended'
  const ap = aide ? presence(aide) || 'ended' : 'ended'
  // 空等下线（R-272）：身份还在、等新会话接任，写「已下线」而不是在线状态
  const label = (role: 'pm' | 'aide', x: Session | undefined, st: string) => (x?.offline_at ? t.projects.offlineSeat(role) : role === 'pm' ? t.projects.pm(t.presence[st]) : t.projects.aide(t.presence[st]))
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-3">
      {aide && (
        <span className="flex items-center gap-1.5">
          <span className={cx('size-1.5 rounded-full', presenceDot[ap])} />
          {label('aide', aide, ap)}
        </span>
      )}
      <span className="flex items-center gap-1.5">
        <span className={cx('size-1.5 rounded-full', presenceDot[pp])} />
        {pm ? label('pm', pm, pp) : t.projects.noPm}
      </span>
      {online > 0 && (
        <span className="flex items-center gap-1.5">
          <span className={cx('size-1.5 rounded-full', presenceDot.standby)} />
          {t.projects.devs(online)}
        </span>
      )}
    </span>
  )
}

// offlineSeats：空等交接下线、还没有新会话接任的主调度 / 主助理（接任后身份转走，自动消失）
export const offlineSeats = (sessions: Session[]) => sessions.filter((s) => s.offline_at && !s.retired_at && (s.role === 'pm' || s.role === 'aide'))

// OfflineSeat：一句说明 + 接任命令（R-272）。「已下线」几个字已在 Team 那一行写过，这里只写下线时间和做法。
export function OfflineSeat({ s, now }: { s: Session; now: number }) {
  return (
    <div className="flex items-start gap-2 rounded-lg bg-sunken px-2.5 py-2">
      <PowerOff className="mt-0.5 size-3.5 shrink-0 text-fg-3" />
      <div className="min-w-0 flex-1 space-y-1.5">
        <div className="text-[12px] leading-relaxed text-fg-2">
          <span className="mr-1.5 text-fg-3 tabular">{t.session.offlineSince(relTime(s.offline_at, now))}</span>
          {t.projects.offlineSeatHint}
        </div>
        <OfflineCmd role={s.role} />
      </div>
    </div>
  )
}

// NeedDevs：你批准了主调度的推荐、要开开发会话（R-87 → R-169）：显示接入语。开发上线够数后由纸鸢自动清除。
// showName：多项目范围下写明是哪个项目。
export function NeedDevs({ p, now, showName }: { p: Project; now: number; showName?: boolean }) {
  const act = useActions()
  if (!p.need_devs) return null
  const phrase = t.projects.joinPhrase(p.name)
  return (
    <div data-need-devs className="flex shrink-0 items-start gap-2.5 rounded-[14px] bg-accent-soft px-3.5 py-3">
      <UserPlus className="mt-0.5 size-4 shrink-0 text-accent" />
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline gap-2 text-sm font-medium text-fg">
          <span className="min-w-0 flex-1">
            {t.projects.needDevs(p.need_devs)}
            {p.need_at && <span className="ml-2 text-xs font-normal text-fg-3">{relTime(p.need_at, now)}</span>}
          </span>
          <button onClick={() => act.dismissNeedDevs(p.id)} className="shrink-0 text-xs font-normal text-fg-3 hover:text-fg">
            {t.projects.needDismiss}
          </button>
        </div>
        {showName && (
          <div className="mt-0.5 flex items-center gap-1 text-xs text-fg-3">
            <ProjGlyph />
            <span className="truncate">{p.name}</span>
          </div>
        )}
        {p.need_reason && <div className="mt-0.5 text-[13px] leading-relaxed text-fg-2">{p.need_reason}</div>}
        <div className="mt-2 text-xs text-fg-3">{t.projects.joinHint}</div>
        <div className="mt-1 flex items-center gap-1.5">
          <code className="min-w-0 flex-1 rounded-md bg-surface px-2 py-1.5 font-mono text-[12px] break-words text-fg">{phrase}</code>
          <Button size="icon-sm" variant="ghost" aria-label={t.common.copy} onClick={async () => (await copyText(phrase)) && toast.success(t.common.copied)}>
            <Copy className="size-4" />
          </Button>
        </div>
      </div>
    </div>
  )
}

// StopAll：「全部停下…」（R-291）：先弹确认说明会发生什么，再让这个项目所有未结束的会话停下；不改自动派发设置。
// 没有可停下的会话时不显示。
export function StopAll({ id, name, sessions }: { id: string; name: string; sessions: Session[] }) {
  const confirm = useConfirm()
  const qc = useQueryClient()
  const n = sessions.filter((s) => s.project_id === id && canStop(s) && !s.done_at).length // 与后端「全部停下」一致：不含已归档的
  if (!n) return null
  const run = async () => {
    if (!(await confirm({ title: t.stop.allTitle(name), description: t.stop.allBody(n), confirmText: t.stop.act, danger: true }))) return
    try {
      const out = (await unwrap(api.POST('/api/projects/{id}/stop', { params: { path: { id } } }))) as { stopped: string[] }
      void qc.invalidateQueries({ queryKey: ['sessions'] })
      const k = out.stopped?.length ?? 0
      if (k) toast.success(t.stop.allDone(k))
      else toast(t.stop.allNone)
    } catch (e) {
      toast.error(errMsg(e, t.fail.stopAll))
    }
  }
  return (
    <Button size="sm" icon={<StopIcon className="size-4" />} onClick={() => void run()} aria-label={t.stop.all}>
      <span className="max-sm:hidden">{t.stop.all}</span>
    </Button>
  )
}
