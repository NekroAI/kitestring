import { Copy, Hourglass, UserPlus } from 'lucide-react'
import { toast } from 'sonner'
import { useQueryClient } from '@tanstack/react-query'
import { api, errMsg, unwrap, type Project, type Session } from '../api/client'
import { useProjects, useSessions } from '../api/queries'
import { t } from '../i18n'
import { stoppableByProject, type StopProjectGroup } from '../lib/stopAll'
import { copyText, cx, relTime } from '../lib/util'
import { Button, Card, Tip } from '../ui/base'
import { useConfirm } from '../ui/overlay'
import { presence, presenceDot } from '../ui/marks'
import { ProjGlyph } from '../ui/refmark'
import { useActions } from './actions'
import { useCommand } from './command'
import { StopIcon, stuckOf, stuckTip } from './compact'

// 原项目页（/projects）上「这个项目的人手」相关的部件，R-510 去掉项目页后搬到工作台：
//   Team：常驻身份一行（主调度 / 主助理在线状态、开发在线数），工作台左栏「常驻身份」用；
//   NeedDevs：你批准了开启开发会话后显示接入语（R-169），工作台左栏「待处理」上方；
//   StopAll：「全部停下…」（R-291），单项目范围的工作台顶栏。

// Team：这个项目有没有主调度、几个开发在线（R-84）。没有任何身份会话时不显示；开发离线不当异常（R-169）。
export function Team({ sessions }: { sessions: Session[] }) {
  const { openNewSession } = useCommand()
  const pm = sessions.filter((s) => s.role === 'pm').sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))[0]
  const aide = sessions.filter((s) => s.role === 'aide' && (s.state !== 'ended' || !!s.offline_at)).sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))[0]
  const devs = sessions.filter((s) => s.role === 'dev' && s.state !== 'ended')
  const online = devs.filter((s) => ['standby', 'working'].includes(presence(s))).length
  if (!pm && !devs.length && !aide) return null
  const pp = pm ? presence(pm) : 'ended'
  const ap = aide ? presence(aide) || 'ended' : 'ended'
  // 空等下线（R-272 / R-627）：身份还在、等新会话接任，写「已下线」，点击可快速打开新建会话抽屉接任
  const label = (role: 'pm' | 'aide', x: Session | undefined, st: string) => (x?.offline_at ? t.projects.offlineSeat(role) : role === 'pm' ? t.projects.pm(t.presence[st]) : t.projects.aide(t.presence[st]))
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-3">
      {aide && (
        <span className="flex items-center gap-1.5">
          <span className={cx('size-1.5 rounded-full', presenceDot[ap])} />
          {aide.offline_at ? (
            <button type="button" onClick={() => openNewSession({ projectId: aide.project_id, role: 'aide' })} className="hover:text-accent hover:underline" title={t.settings.newSession.button}>
              {label('aide', aide, ap)}
            </button>
          ) : (
            label('aide', aide, ap)
          )}
          <SilentMark s={aide} />
        </span>
      )}
      <span className="flex items-center gap-1.5">
        <span className={cx('size-1.5 rounded-full', presenceDot[pp])} />
        {pm ? (
          pm.offline_at ? (
            <button type="button" onClick={() => openNewSession({ projectId: pm.project_id, role: 'pm' })} className="hover:text-accent hover:underline" title={t.settings.newSession.button}>
              {label('pm', pm, pp)}
            </button>
          ) : (
            label('pm', pm, pp)
          )
        ) : (
          t.projects.noPm
        )}
        {pm && <SilentMark s={pm} />}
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

// SilentMark：主调度 / 主助理运行中却连续 20 分钟无活动（R-714）时，在常驻身份那一行状态后标「无活动」，悬停看详情。
function SilentMark({ s }: { s: Session }) {
  if (stuckOf(s) !== 'silent') return null
  return (
    <Tip content={stuckTip(s, Date.now())}>
      <span data-stuck="silent" className="inline-flex items-center gap-0.5 font-medium text-wait">
        <Hourglass className="size-3 shrink-0" />
        {t.session.stuck.silent}
      </span>
    </Tip>
  )
}

// offlineSeats：空等交接下线、还没有新会话接任的主调度 / 主助理（接任后身份转走，自动消失）；常驻身份那一行据此写「已下线」
export const offlineSeats = (sessions: Session[]) => sessions.filter((s) => s.offline_at && !s.retired_at && (s.role === 'pm' || s.role === 'aide'))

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

// useStopProjects：「全部停下…」（R-291 / R-546）：先弹确认说明会发生什么，再让所选项目所有未结束的会话停下；不改自动派发设置。
// 供 ⌘K 命令面板和「设置 → Harness」底部操作区共用。
export function useStopProjects() {
  const confirm = useConfirm()
  const qc = useQueryClient()

  const stopProject = async (id: string, name: string, count: number) => {
    if (!count) {
      toast(t.stop.allNone)
      return
    }
    if (!(await confirm({ title: t.stop.allTitle(name), description: t.stop.allBody(count), confirmText: t.stop.act, danger: true }))) return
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

  const stopMany = async (groups: readonly StopProjectGroup[]) => {
    if (!groups.length) {
      toast(t.stop.allNone)
      return
    }
    if (groups.length === 1) {
      await stopProject(groups[0].id, groups[0].name, groups[0].count)
      return
    }
    const total = groups.reduce((s, g) => s + g.count, 0)
    if (!(await confirm({ title: t.stop.allProjectsTitle, description: t.stop.allProjectsBody(total, groups.length), confirmText: t.stop.act, danger: true }))) return
    try {
      let stopped = 0
      for (const g of groups) {
        const out = (await unwrap(api.POST('/api/projects/{id}/stop', { params: { path: { id: g.id } } }))) as { stopped: string[] }
        stopped += out.stopped?.length ?? 0
      }
      void qc.invalidateQueries({ queryKey: ['sessions'] })
      if (stopped) toast.success(t.stop.allDone(stopped))
      else toast(t.stop.allNone)
    } catch (e) {
      toast.error(errMsg(e, t.fail.stopAll))
    }
  }

  return { stopProject, stopMany }
}

// StopAllSection：「设置 → Harness」底部的「全部停下」操作区（R-546）：工作台不再放防误点，收归此处与 ⌘K。
export function StopAllSection() {
  const sessions = useSessions().data?.sessions ?? []
  const projects = useProjects().data?.projects ?? []
  const { stopProject, stopMany } = useStopProjects()
  const groups = stoppableByProject(sessions, projects)
  const total = groups.reduce((s, g) => s + g.count, 0)
  return (
    <Card className="p-4 sm:p-5" data-stop-all-section="">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2 text-sm font-semibold text-fg">
            <StopIcon className="size-4 shrink-0 text-danger" />
            <span>{t.stop.sectionTitle}</span>
          </div>
          <p className="mt-1 text-xs leading-relaxed text-fg-3">{t.stop.sectionDesc}</p>
        </div>
        {groups.length > 1 && (
          <Button size="sm" variant="danger" icon={<StopIcon className="size-3.5" />} onClick={() => void stopMany(groups)}>
            {t.stop.allProjects}
          </Button>
        )}
      </div>
      {!groups.length ? (
        <div className="mt-3 flex items-center justify-between gap-3 border-t border-line/70 pt-3">
          <span className="text-xs text-fg-3">{t.stop.sectionEmpty}</span>
          <Button size="sm" variant="danger" disabled icon={<StopIcon className="size-3.5" />}>
            {t.stop.allProjects}
          </Button>
        </div>
      ) : (
        <div className="mt-3 divide-y divide-line/60 border-t border-line/70">
          {groups.map((g) => (
            <div key={g.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-3 last:pb-0">
              <div className="min-w-0">
                <div className="truncate text-sm font-medium text-fg">{g.name}</div>
                <div className="text-xs text-fg-3 tabular">{t.stop.projectSessions(g.count)}</div>
              </div>
              <Button size="sm" variant="danger" icon={<StopIcon className="size-3.5" />} onClick={() => void stopProject(g.id, g.name, g.count)}>
                {t.stop.act}
              </Button>
            </div>
          ))}
          {groups.length > 1 && (
            <div className="pt-2.5 text-xs text-fg-3 tabular">{t.stop.allProjectsMeta(total, groups.length)}</div>
          )}
        </div>
      )}
    </Card>
  )
}
