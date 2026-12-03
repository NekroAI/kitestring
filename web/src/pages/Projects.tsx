import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { AnimatePresence } from 'motion/react'
import { useNavigate, useParams } from 'react-router'
import { ArrowRight, ChevronLeft, ChevronRight, Copy, FileCheck2, FolderGit2, HardDrive, Merge, Plus, PowerOff, Settings2, UserPlus } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Requirement, type Session } from '../api/client'
import { useQueryClient } from '@tanstack/react-query'
import { useProjects, useRequirements, useSessions } from '../api/queries'
import { t } from '../i18n'
import { copyText, cx, relTime, savePref, shortPath, useMedia, useNow } from '../lib/util'
import { Badge, Button, Card, CardSkeleton, Checkbox, Empty, Field, Input, Segmented, Switch, Textarea } from '../ui/base'
import { buildIdleTogglePatch } from '../lib/projectSettings'
import { Menu, Modal, useConfirm } from '../ui/overlay'
import { displayState, presence, presenceDot } from '../ui/marks'
import { Item, List } from '../ui/motion'
import { useActions } from '../app/actions'
import { useOpenAsk, useOpenReq } from '../app/nav'
import { AskItem, useAsks, useStaying } from '../app/asks'
import { useWorkbench } from '../app/inbox'
import { NewReqModal, statusCls } from '../app/requirements'
import { SessionRow } from '../app/thread'
import { RefLine, ReqGlyph, useOpenRef } from '../ui/refmark'
import { useRecent } from '../app/recent'
import { RecentFilter, showRecentFilter, useRecentMine } from '../app/recentFilter'
import { reviewHeld } from '../app/verify'
import { canStop, OfflineCmd, StopIcon } from '../app/compact'

// 项目：左侧项目列表常驻，右侧回答“这个项目现在怎样”（D-20 选定 B 主从双栏；窄屏退化为列表 → 详情）。

type Stat = {
  id: string
  name: string
  remote: string
  docRoot: string
  workspaceId?: string
  hidden?: boolean
  workingStyle: string
  workingStyleAt?: string
  workingStyleRef?: string
  sessions: Session[]
  live: Session[]
  reqs: Requirement[]
  open: Requirement[]
  review: number
  last: string
  needDevs: number
  needReason: string
  needAt?: string | null
}

const order = ['in_progress', 'review', 'ready', 'blocked', 'draft'] as const

// 列表里每个项目的状态点：有人在等你 > 待命 > 运行中 > 其它。
function headline(p: Stat): string {
  const states = p.live.map(displayState)
  for (const s of ['waiting_approval', 'waiting_answer', 'waiting_reply', 'parked', 'running', 'background']) if (states.includes(s)) return s
  return p.live.length ? 'idle' : 'ended'
}

function useStats(): { list: Stat[]; loading: boolean } {
  const projects = useProjects()
  const sessions = useSessions()
  const reqs = useRequirements()
  return useMemo(() => {
    const ss = sessions.data?.sessions ?? []
    const rs = reqs.data ?? []
    const list = (projects.data?.projects ?? []).map((p) => {
      const mine = ss.filter((s) => s.project_id === p.id)
      const rq = rs.filter((r) => r.project_id === p.id)
      const open = rq.filter((r) => r.status !== 'done' && r.status !== 'shelved')
      const last = [...mine.map((s) => s.last_active_at), ...rq.map((r) => r.updated_at)].sort().at(-1) ?? p.created_at
      return {
        id: p.id,
        name: p.name,
        remote: p.remote,
        docRoot: p.doc_root,
        workspaceId: p.workspace_id,
        hidden: p.hidden,
        workingStyle: p.working_style ?? '',
        workingStyleAt: p.working_style_at,
        workingStyleRef: p.working_style_ref,
        sessions: mine,
        live: mine.filter((s) => s.state !== 'ended' && s.state !== 'lost'),
        reqs: rq,
        open,
        review: open.filter((r) => r.status === 'review' && !reviewHeld(r)).length,
        last,
        needDevs: p.need_devs,
        needReason: p.need_reason,
        needAt: p.need_at,
      }
    })
    list.sort((a, b) => Number(!!(b.sessions.length || b.reqs.length)) - Number(!!(a.sessions.length || a.reqs.length)) || b.last.localeCompare(a.last))
    return { list, loading: projects.isPending || sessions.isPending || reqs.isPending }
  }, [projects.data, sessions.data, reqs.data, projects.isPending, sessions.isPending, reqs.isPending])
}

function ProjectList({ list: all, current, now }: { list: Stat[]; current?: string; now: number }) {
  const navigate = useNavigate()
  const [showHidden, setShowHidden] = useState(false)
  // 隐藏的项目（误识别的目录等）默认不列，底部可以展开（R-51）
  const hidden = all.filter((p) => p.hidden)
  const list = all.filter((p) => !p.hidden || p.id === current)
  const quiet = list.filter((p) => !p.sessions.length && !p.reqs.length)
  const busy = list.filter((p) => p.sessions.length || p.reqs.length)
  const row = (p: Stat) => {
    const on = p.id === current
    const st = headline(p)
    return (
      <button
        key={p.id}
        onClick={() => navigate(`/projects/${p.id}`)}
        className={cx('flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left transition-colors', on ? 'bg-surface shadow-xs' : 'hover:bg-hover/70')}
      >
        <span className={cx('inline-block size-[7px] shrink-0 rotate-45 rounded-[1.5px]', st === 'ended' ? 'bg-line-strong' : statusDot[st] ?? 'bg-idle')} />
        <span className="min-w-0 flex-1">
          <span className="block truncate font-display text-[15px] text-fg">{p.name}</span>
          <span className="block truncate text-xs text-fg-3">
            {t.projects.openCount(p.open.length)}
            {t.common.sep}
            {relTime(p.last, now)}
          </span>
        </span>
        {p.review > 0 && <span className="rounded-full bg-reply-soft px-2 py-0.5 text-xs font-medium text-reply tabular">{p.review}</span>}
        <ChevronRight className="size-4 shrink-0 text-fg-3 min-[900px]:hidden" />
      </button>
    )
  }
  return (
    <div className="space-y-0.5">
      {busy.map(row)}
      {quiet.length > 0 && <div className="px-3 pt-4 pb-1 text-xs text-fg-3">{t.projects.quiet}</div>}
      {quiet.map(row)}
      {hidden.length > 0 && (
        <>
          <button onClick={() => setShowHidden(!showHidden)} className="flex items-center gap-1 px-3 pt-4 pb-1 text-xs text-fg-3 hover:text-fg-2">
            <ChevronRight className={cx('size-3.5 transition-transform', showHidden && 'rotate-90')} />
            {t.projects.hiddenCount(hidden.length)}
          </button>
          {showHidden && <div className="opacity-70">{hidden.filter((p) => p.id !== current).map(row)}</div>}
        </>
      )}
      <p className="px-3 pt-4 text-xs leading-relaxed text-fg-3">{t.projects.autoHint}</p>
    </div>
  )
}

const statusDot: Record<string, string> = {
  waiting_approval: 'bg-wait',
  waiting_answer: 'bg-reply',
  waiting_reply: 'bg-reply',
  parked: 'bg-accent',
  running: 'bg-run',
  background: 'bg-accent',
  idle: 'bg-idle',
}

function Section({ title, right, children }: { title: string; right?: ReactNode; children: ReactNode }) {
  return (
    <section className="mt-7">
      <div className="mb-2 flex items-center gap-2">
        <h2 className="font-display text-base text-fg-2">{title}</h2>
        <span aria-hidden className="h-0 flex-1 border-t border-dashed border-line-strong/70" />
        {right}
      </div>
      {children}
    </section>
  )
}

// Team：这个项目有没有 PM、几个开发在线（R-84）。没有任何身份会话时不显示；Dev 离线不当异常（R-169）。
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
      {/* 主助理（R-190）：有才显示，和主调度一样每项目一个 */}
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
      {/* 开发会话按需才开（R-169）：离线不算缺人，只在有在线的 Dev 时显示 */}
      {online > 0 && (
        <span className="flex items-center gap-1.5">
          <span className={cx('size-1.5 rounded-full', presenceDot.standby)} />
          {t.projects.devs(online)}
        </span>
      )}
    </span>
  )
}

// OfflineSeats：主调度 / 主助理空等交接下线了（R-272）：说明一句，给出接任命令。新会话接任后身份转走，这里自动消失。
function OfflineSeats({ sessions, now }: { sessions: Session[]; now: number }) {
  const list = sessions.filter((s) => s.offline_at && (s.role === 'pm' || s.role === 'aide'))
  if (!list.length) return null
  return (
    <div className="mb-3 space-y-2">
      {list.map((s) => (
        <div key={s.key} className="flex items-start gap-2.5 rounded-xl bg-sunken px-3.5 py-3">
          <PowerOff className="mt-0.5 size-4 shrink-0 text-fg-2" />
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium text-fg">
              {t.projects.offlineSeat(s.role)}
              <span className="ml-2 text-xs font-normal text-fg-3">{t.session.offlineSince(relTime(s.offline_at, now))}</span>
            </div>
            <div className="mt-0.5 mb-1.5 text-[12.5px] leading-relaxed text-fg-2">{t.projects.offlineSeatHint}</div>
            <OfflineCmd role={s.role} />
          </div>
        </div>
      ))}
    </div>
  )
}

// StopAll：项目页「全部停下…」（R-291）：先弹确认说明会发生什么，再让这个项目所有未结束的会话停下；不改自动派发设置。
function StopAll({ p }: { p: Stat }) {
  const confirm = useConfirm()
  const qc = useQueryClient()
  const n = p.sessions.filter((s) => canStop(s) && !s.done_at).length // 与后端「全部停下」一致：不含已归档的
  if (!n) return null
  const run = async () => {
    if (!(await confirm({ title: t.stop.allTitle(p.name), description: t.stop.allBody(n), confirmText: t.stop.act, danger: true }))) return
    try {
      const out = (await unwrap(api.POST('/api/projects/{id}/stop', { params: { path: { id: p.id } } }))) as { stopped: string[] }
      void qc.invalidateQueries({ queryKey: ['sessions'] })
      const k = out.stopped?.length ?? 0
      if (k) toast.success(t.stop.allDone(k))
      else toast(t.stop.allNone)
    } catch (e) {
      toast.error(errMsg(e, t.fail.stopAll))
    }
  }
  return (
    <Button icon={<StopIcon className="size-4" />} onClick={() => void run()}>
      <span className="max-sm:hidden">{t.stop.all}</span>
    </Button>
  )
}

// NeedDevs：你批准了 PM 的推荐、要开开发会话（R-87 → R-169）：显示接入语。开发上线够数后由 hub 自动清除。
function NeedDevs({ p, now }: { p: Stat; now: number }) {
  const act = useActions()
  if (!p.needDevs) return null
  const phrase = t.projects.joinPhrase(p.name)
  return (
    <div className="mb-3 flex items-start gap-2.5 rounded-xl bg-accent-soft px-3.5 py-3">
      <UserPlus className="mt-0.5 size-4 shrink-0 text-accent" />
      <div className="min-w-0 flex-1">
        <div className="text-sm font-medium text-fg">
          {t.projects.needDevs(p.needDevs)}
          {p.needAt && <span className="ml-2 text-xs font-normal text-fg-3">{relTime(p.needAt, now)}</span>}
          <button onClick={() => act.dismissNeedDevs(p.id)} className="float-right text-xs font-normal text-fg-3 hover:text-fg">
            {t.projects.needDismiss}
          </button>
        </div>
        {p.needReason && <div className="mt-0.5 text-sm leading-relaxed text-fg-2">{p.needReason}</div>}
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

// ProjectAsks：这个项目里要你处理的事——固定大小的条目，点开审批抽屉（R-177）。
function ProjectAsks({ id, now }: { id: string; now: number }) {
  const asks = useStaying(useAsks(useWorkbench())).filter((a) => a.projectId === id)
  const openAsk = useOpenAsk()
  if (!asks.length) return null
  return (
    <Section title={`${t.desk.paneAsk} · ${asks.filter((a) => a.counted).length}`}>
      <div className="grid grid-cols-1 gap-x-2 @container sm:grid-cols-2">
        <AnimatePresence initial={false}>
          {asks.map((a) => (
            <Item key={a.key} space={8} fluid layout>
              <AskItem a={a} now={now} onOpen={openAsk} />
            </Item>
          ))}
        </AnimatePresence>
      </div>
    </Section>
  )
}

function Detail({ p, now, back }: { p: Stat; now: number; back?: () => void }) {
  const openReq = useOpenReq()
  const openRef = useOpenRef()
  const navigate = useNavigate()
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState(false)
  const counts = order.map((s) => [s, p.open.filter((r) => r.status === s).length] as const).filter(([, n]) => n)
  const done = p.reqs.filter((r) => r.status === 'done').length
  const firstReview = p.open.filter((r) => r.status === 'review' && !reviewHeld(r)).sort((a, b) => a.updated_at.localeCompare(b.updated_at))[0]
  const live = [...p.live].sort((a, b) => Number(displayState(b) === 'parked') - Number(displayState(a) === 'parked') || b.last_active_at.localeCompare(a.last_active_at))

  // 最近进展：跨会话汇总这个项目的提交验收、退回、留言、交出与决策答复（与工作台右栏共用）
  const [mine, setMine] = useRecentMine()
  const { items: recent, loading: recentLoading } = useRecent(p.id, 8, mine)

  // 本机路径：按设备汇总会话所在目录。
  const paths = useMemo(() => {
    const m = new Map<string, Set<string>>()
    for (const s of p.sessions) {
      if (!s.cwd) continue
      const set = m.get(s.device_name) ?? new Set()
      set.add(s.cwd)
      m.set(s.device_name, set)
    }
    return [...m.entries()]
  }, [p.sessions])

  return (
    <div className="min-w-0">
      {back && (
        <button onClick={back} className="-ml-1 mb-3 flex items-center gap-1 text-sm text-fg-3 hover:text-fg">
          <ChevronLeft className="size-4" />
          {t.projects.title}
        </button>
      )}
      <div className="flex flex-wrap items-start gap-3">
        <div className="min-w-0 flex-1">
          <h1 className="truncate font-display text-[26px] text-fg lg:text-[30px]">{p.name}</h1>
          <div className="mt-1 truncate font-mono text-xs text-fg-3">
            {p.remote || t.settings.projects.local}
            {p.docRoot && `${t.common.sep}${t.projects.docRoot} ${p.docRoot}`}
          </div>
        </div>
        <div className="flex gap-2">
          <StopAll p={p} />
          <Button icon={<Settings2 className="size-4" />} onClick={() => setEditing(true)}>
            <span className="max-sm:hidden">{t.projects.settings}</span>
          </Button>
          <Button variant="primary" icon={<Plus className="size-4" />} onClick={() => setCreating(true)}>
            {t.projects.newReq}
          </Button>
        </div>
      </div>

      <ProjectAsks id={p.id} now={now} />

      {p.workingStyle.trim() !== '' && (
        <Section
          title={t.projects.workingStyle}
          right={
            <button type="button" onClick={() => setEditing(true)} className="text-xs text-fg-3 hover:text-accent">
              {t.common.edit}
            </button>
          }
        >
          <Card className="px-4 py-3">
            <div className="max-h-48 overflow-y-auto whitespace-pre-wrap break-words text-sm leading-relaxed text-fg-2">{p.workingStyle}</div>
            {/* 最近一次修改与依据（R-493）：批准会话的申请写入时写明依据的 D-x */}
            {p.workingStyleAt && (
              <div data-ws-last className="mt-2 flex flex-wrap items-center gap-1 border-t border-line pt-2 text-xs text-fg-3">
                {t.projects.workingStyleLast(relTime(p.workingStyleAt, now), p.workingStyleRef || undefined)}
              </div>
            )}
          </Card>
        </Section>
      )}

      <Section title={t.projects.now} right={<Team sessions={p.sessions} />}>
        <OfflineSeats sessions={p.sessions} now={now} />
        <NeedDevs p={p} now={now} />
        {live.length ? (
          <Card className="@container p-1.5">
            <List>
              {live.map((s) => (
                <Item key={s.key}>
                  <SessionRow s={s} now={now} />
                </Item>
              ))}
            </List>
          </Card>
        ) : (
          <p className="text-sm text-fg-3">{t.projects.noLive}</p>
        )}
      </Section>

      <Section
        title={t.projects.reqs}
        right={
          <button
            onClick={() => {
              // 跳到需求池盘面并带上项目筛选（R-133）
              savePref('ks.reqs.project', p.id)
              savePref('ks.reqs.view2', 'pool')
              navigate('/requirements')
            }}
            className="inline-flex items-center gap-0.5 text-xs text-fg-3 hover:text-accent"
          >
            {t.projects.allReqs}
            <ArrowRight size={12} aria-hidden />
          </button>
        }
      >
        <Card className="p-4">
          {p.open.length ? (
            <>
              <div className="flex h-2 overflow-hidden rounded-full bg-sunken">
                {counts.map(([s, n]) => (
                  <span key={s} className={cx('h-full transition-[width] duration-500', statusCls[s].dot)} style={{ width: `${(n / p.open.length) * 100}%` }} />
                ))}
              </div>
              <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
                {counts.map(([s, n]) => (
                  <span key={s} className="flex items-center gap-1.5 text-fg-2">
                    <ReqGlyph status={s} />
                    {t.reqStatus[s]} <span className="tabular">{n}</span>
                  </span>
                ))}
                <span className="ml-auto text-xs text-fg-3">{t.projects.doneCount(done)}</span>
              </div>
              {firstReview && (
                <Button className="mt-3" variant="soft" icon={<FileCheck2 className="size-4" />} onClick={() => openReq(firstReview.code)}>
                  {t.projects.reviewAll(p.review)}
                </Button>
              )}
            </>
          ) : (
            <p className="text-sm text-fg-3">{t.projects.noOpen(done)}</p>
          )}
        </Card>
      </Section>

      <Section title={t.projects.recent} right={showRecentFilter(recent.length, mine) && <RecentFilter mine={mine} onChange={setMine} />}>
        {recent.length ? (
          <Card className="divide-y divide-dashed divide-line px-4 py-1">
            {recent.map((e, i) => (
              <div
                key={i}
                role={e.code ? 'button' : undefined}
                tabIndex={e.code ? 0 : undefined}
                onClick={() => e.code && openRef(e.code)}
                onKeyDown={(ev) => {
                  if (e.code && ev.target === ev.currentTarget && (ev.key === 'Enter' || ev.key === ' ')) {
                    ev.preventDefault()
                    openRef(e.code)
                  }
                }}
                className={cx('flex w-full items-center gap-3 py-2.5 text-left text-sm text-fg-2 outline-none', e.code && 'cursor-pointer hover:text-fg focus-visible:text-fg')}
              >
                <span className="min-w-0 flex-1">
                  <RefLine text={e.text} label={e.stage ? 'code' : 'title'} />
                </span>
                <span className="shrink-0 text-xs text-fg-3 tabular">{relTime(e.at, now)}</span>
              </div>
            ))}
          </Card>
        ) : (
          !recentLoading && <p className="text-sm text-fg-3">{mine ? t.projects.noRecentMine : t.projects.noRecent}</p>
        )}
      </Section>

      {paths.length > 0 && (
        <Section title={t.projects.paths}>
          <Card className="divide-y divide-line">
            {paths.map(([dev, set]) => (
              <div key={dev} className="flex items-start gap-3 px-4 py-2.5">
                <HardDrive className="mt-0.5 size-4 shrink-0 text-fg-3" />
                <span className="w-28 shrink-0 truncate text-sm text-fg-2">{dev}</span>
                <span className="min-w-0 flex-1 space-y-0.5 font-mono text-xs text-fg-3">
                  {[...set].map((c) => (
                    <span key={c} className="block truncate" title={c}>
                      {shortPath(c, 72)}
                    </span>
                  ))}
                </span>
              </div>
            ))}
          </Card>
        </Section>
      )}

      <NewReqModal open={creating} onClose={() => setCreating(false)} defaultProject={p.id} />
      <ProjectSettings p={p} open={editing} onClose={() => setEditing(false)} />
    </div>
  )
}

function ProjectSettings({ p, open, onClose }: { p: Stat; open: boolean; onClose: () => void }) {
  const projects = useProjects()
  const { updateProject } = useActions()
  const proj = projects.data?.projects.find((x) => x.id === p.id)
  const [name, setName] = useState(p.name)
  const [doc, setDoc] = useState(p.docRoot)
  const [ws, setWs] = useState(p.workspaceId ?? '')
  const workspaces = projects.data?.workspaces ?? []
  const [auto, setAuto] = useState(proj?.auto_dispatch ?? true)
  const [hidden, setHidden] = useState(!!p.hidden)
  const [release, setRelease] = useState(!!proj?.agent_release)
  const [commitOnAccept, setCommitOnAccept] = useState(!!proj?.commit_on_accept)
  const [policy, setPolicy] = useState(proj?.model_policy || 'balanced')
  const [workingStyle, setWorkingStyle] = useState(proj?.working_style ?? '')
  const wsMax = 1500
  const wsLen = Array.from(workingStyle).length
  const wsBad = wsLen > wsMax
  const [devIdleEnabled, setDevIdleEnabled] = useState(proj?.dev_idle_enabled ?? true)
  const [idle, setIdle] = useState(String(proj?.dev_idle_minutes || 30))
  const [stall, setStall] = useState(String(proj?.stall_minutes || 120))
  const stallMin = Math.min(2880, Math.max(30, Math.round(Number(stall)) || 120))
  const [nudge, setNudge] = useState(String(proj?.start_nudge_minutes || 10))
  const nudgeMin = Math.min(240, Math.max(2, Math.round(Number(nudge)) || 10))
  const [idleOfflineEnabled, setIdleOfflineEnabled] = useState(proj?.idle_offline_enabled ?? true)
  const rawOffline = proj?.idle_offline_minutes ?? 0
  const [offline, setOffline] = useState(rawOffline > 0 ? String(rawOffline) : '')

  // 每次打开弹窗或切换项目时按服务端最新值同步表单，保证开关、工作方式与保留的分钟数准确回显
  useEffect(() => {
    if (!open) return
    const cur = projects.data?.projects.find((x) => x.id === p.id)
    setName(cur?.name ?? p.name)
    setDoc(cur?.doc_root ?? p.docRoot)
    setWs(cur?.workspace_id ?? p.workspaceId ?? '')
    setAuto(cur?.auto_dispatch ?? true)
    setHidden(!!(cur?.hidden ?? p.hidden))
    setRelease(!!cur?.agent_release)
    setCommitOnAccept(!!cur?.commit_on_accept)
    setPolicy(cur?.model_policy || 'balanced')
    setWorkingStyle(cur?.working_style ?? '')
    setDevIdleEnabled(cur?.dev_idle_enabled ?? true)
    setIdle(String(cur?.dev_idle_minutes || 30))
    setStall(String(cur?.stall_minutes || 120))
    setNudge(String(cur?.start_nudge_minutes || 10))
    setIdleOfflineEnabled(cur?.idle_offline_enabled ?? true)
    const offVal = cur?.idle_offline_minutes ?? 0
    setOffline(offVal > 0 ? String(offVal) : '')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, p.id])

  const idleToggleRes = buildIdleTogglePatch({
    devIdleEnabled,
    devIdleRaw: idle,
    idleOfflineEnabled,
    idleOfflineRaw: offline,
  })
  const offlineBad = !idleToggleRes.ok && idleToggleRes.offlineBad
  const { mergeProject } = useActions()
  const confirm = useConfirm()
  const navigate = useNavigate()
  const others = (projects.data?.projects ?? []).filter((x) => x.id !== p.id)
  const merge = async (into: { id: string; name: string }) => {
    if (!(await confirm({ title: t.projects.mergeConfirm(p.name, into.name), description: t.projects.mergeBody, confirmText: t.projects.merge, danger: true }))) return
    if (await mergeProject(p.id, into.id)) {
      toast.success(t.projects.merged(p.name, into.name))
      onClose()
      navigate(`/projects/${into.id}`)
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.projects.settings}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button
            variant="primary"
            disabled={!name.trim() || !idleToggleRes.ok || wsBad}
            onClick={async () =>
              idleToggleRes.ok &&
              !wsBad &&
              (await updateProject(p.id, {
                name: name.trim(),
                doc_root: doc,
                workspace_id: ws || undefined,
                auto_dispatch: auto,
                hidden,
                agent_release: release,
                commit_on_accept: commitOnAccept,
                model_policy: policy as 'economy' | 'balanced' | 'quality',
                working_style: workingStyle.trim(),
                stall_minutes: stallMin,
                start_nudge_minutes: nudgeMin,
                ...idleToggleRes.patch,
              })) &&
              onClose()
            }
          >
            {t.common.save}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field label={t.settings.projects.name}>
          <Input value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label={t.settings.projects.docRoot}>
          <Input value={doc} placeholder={t.settings.projects.docRootPlaceholder} onChange={(e) => setDoc(e.target.value)} className="font-mono" />
        </Field>
        <Field label={t.settings.projects.workspace}>
          <Menu
            align="start"
            trigger={<Button className="w-full justify-start">{workspaces.find((w) => w.id === ws)?.name ?? t.settings.projects.noWorkspace}</Button>}
            items={[{ label: t.settings.projects.noWorkspace, checked: !ws, onSelect: () => setWs('') }, ...workspaces.map((w) => ({ label: w.name, checked: w.id === ws, onSelect: () => setWs(w.id) }))]}
          />
        </Field>
        <Checkbox checked={auto} onChange={setAuto} hint={t.projects.autoDispatchHint}>
          {t.projects.autoDispatch}
        </Checkbox>
        <Checkbox checked={release} onChange={setRelease} hint={t.projects.agentReleaseHint}>
          {t.projects.agentRelease}
        </Checkbox>
        <Checkbox checked={commitOnAccept} onChange={setCommitOnAccept} hint={t.projects.commitOnAcceptHint}>
          {t.projects.commitOnAccept}
        </Checkbox>
        <div>
          <span className="mb-1.5 block text-[13px] font-medium text-fg-2">{t.projects.modelPolicy}</span>
          <Segmented value={policy} onChange={setPolicy} options={Object.entries(t.projects.modelPolicyOptions).map(([value, label]) => ({ value, label }))} />
          <span className="mt-1.5 block text-xs leading-relaxed text-fg-3">{t.projects.modelPolicyHints[policy]}</span>
        </div>
        {/* 项目工作方式（R-481）：项目级长期协作规矩，仅用户可编辑，接任 / 声明身份 / 压缩后自动带上 */}
        <div>
          <div className="mb-1.5 flex items-baseline justify-between gap-2">
            <span className="text-[13px] font-medium text-fg-2">{t.projects.workingStyle}</span>
            <span className={cx('text-xs tabular', wsBad ? 'text-danger' : 'text-fg-3')}>{t.projects.workingStyleCount(wsLen, wsMax)}</span>
          </div>
          <Textarea value={workingStyle} onChange={(e) => setWorkingStyle(e.target.value)} placeholder={t.projects.workingStylePlaceholder} minRows={4} maxLength={wsMax} />
          <span className={cx('mt-1.5 block text-xs leading-relaxed', wsBad ? 'text-danger' : 'text-fg-3')}>{wsBad ? t.projects.workingStyleTooLong(wsMax) : t.projects.workingStyleHint}</span>
        </div>
        {/* 开发待命超时（R-229、R-475 / D-6559）：分组卡片 + 右侧开关，关闭时保留原自定义分钟数 */}
        <div className="space-y-2.5 rounded-xl border border-line bg-sunken/40 p-3.5" data-project-setting="dev-idle">
          <div className="flex items-start justify-between gap-3">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="text-[13px] font-medium text-fg">{t.projects.devIdle}</span>
              {!devIdleEnabled && <Badge tone="neutral">{t.projects.devIdleOffBadge}</Badge>}
            </div>
            <Switch checked={devIdleEnabled} onChange={setDevIdleEnabled} aria-label={t.projects.devIdle} />
          </div>
          <div className={cx('flex items-center gap-2', !devIdleEnabled && 'opacity-55')}>
            <div className="w-28 shrink-0">
              <Input
                type="number"
                inputMode="numeric"
                min={5}
                max={720}
                disabled={!devIdleEnabled}
                aria-label={t.projects.devIdle}
                value={idle}
                onChange={(e) => setIdle(e.target.value)}
                className="tabular"
              />
            </div>
            <span className="shrink-0 text-sm text-fg-2">{t.projects.minutes}</span>
          </div>
          <p className="text-xs leading-relaxed text-fg-3">{devIdleEnabled ? t.projects.devIdleHint : t.projects.devIdleOffHint}</p>
        </div>
        {/* 进行中停滞（R-243）：进行中的需求这么久没动静、又没有会话在跑，就进「待处理」 */}
        <Field label={t.projects.stall} hint={t.projects.stallHint}>
          <div className="flex items-center gap-2">
            <div className="w-28 shrink-0">
              <Input type="number" inputMode="numeric" min={30} max={2880} value={stall} onChange={(e) => setStall(e.target.value)} />
            </div>
            <span className="shrink-0 text-sm text-fg-2">{t.projects.minutes}</span>
          </div>
        </Field>
        {/* 指派后未开始处理（R-278）：送达后这么久没开始处理就再提醒一次，再过同样时长进「待处理」 */}
        <Field label={t.projects.startNudge} hint={t.projects.startNudgeHint}>
          <div className="flex items-center gap-2">
            <div className="w-28 shrink-0">
              <Input type="number" inputMode="numeric" min={2} max={240} value={nudge} onChange={(e) => setNudge(e.target.value)} />
            </div>
            <span className="shrink-0 text-sm text-fg-2">{t.projects.minutes}</span>
          </div>
        </Field>
        {/* 空等下线（R-272、R-436、R-475 / D-6559）：分组卡片 + 右侧开关，关闭时保留原自定义分钟数 */}
        <div className="space-y-2.5 rounded-xl border border-line bg-sunken/40 p-3.5" data-project-setting="idle-offline">
          <div className="flex items-start justify-between gap-3">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="text-[13px] font-medium text-fg">{t.projects.idleOffline}</span>
              {!idleOfflineEnabled && <Badge tone="neutral">{t.projects.idleOfflineOffBadge}</Badge>}
            </div>
            <Switch checked={idleOfflineEnabled} onChange={setIdleOfflineEnabled} aria-label={t.projects.idleOffline} />
          </div>
          <div className={cx('flex items-center gap-2', !idleOfflineEnabled && 'opacity-55')}>
            <div className="w-36 shrink-0">
              <Input
                type="number"
                inputMode="numeric"
                min={60}
                max={1440}
                disabled={!idleOfflineEnabled}
                aria-label={t.projects.idleOffline}
                placeholder={t.projects.idleOfflinePlaceholder}
                value={offline}
                onChange={(e) => setOffline(e.target.value)}
                className="tabular"
              />
            </div>
            <span className="shrink-0 text-sm text-fg-2">{t.projects.minutes}</span>
          </div>
          <p className="text-xs leading-relaxed text-fg-3">
            {!idleOfflineEnabled ? (
              t.projects.idleOfflineOffHint
            ) : offlineBad ? (
              <span className="text-danger">{t.projects.idleOfflineRangeErr}</span>
            ) : (
              t.projects.idleOfflineHint
            )}
          </p>
        </div>
        <Checkbox checked={hidden} onChange={setHidden} hint={t.projects.hideHint}>
          {t.projects.hide}
        </Checkbox>
        {others.length > 0 && (
          <Field label={t.projects.mergeLabel}>
            <Menu
              align="start"
              width="min-w-[260px]"
              trigger={
                <Button className="w-full justify-start" icon={<Merge className="size-4" />}>
                  {t.projects.mergePick}
                </Button>
              }
              items={others.map((x) => ({ label: x.name, hint: x.remote, onSelect: () => void merge(x) }))}
            />
            <p className="mt-1.5 text-xs leading-relaxed text-fg-3">{t.projects.mergeHint}</p>
          </Field>
        )}
      </div>
    </Modal>
  )
}

export default function ProjectsPage() {
  const { id } = useParams()
  const navigate = useNavigate()
  const now = useNow()
  const wide = useMedia('(min-width: 900px)')
  const { list, loading } = useStats()
  const cur = list.find((p) => p.id === id) ?? (wide ? list[0] : undefined)

  if (loading) return <CardSkeleton rows={3} />
  if (!list.length)
    return (
      <Card>
        <Empty icon={<FolderGit2 />} title={t.settings.projects.empty}>
          {t.settings.projects.emptySub}
        </Empty>
      </Card>
    )

  if (!wide)
    return cur && id ? (
      <Detail key={cur.id} p={cur} now={now} back={() => navigate('/projects')} />
    ) : (
      <>
        <h1 className="mb-4 font-display text-[24px] text-fg">{t.projects.title}</h1>
        <ProjectList list={list} now={now} />
      </>
    )

  return (
    <div className="flex gap-6 lg:-my-2">
      <aside className="sticky top-6 w-64 shrink-0 self-start">
        <h1 className="mb-3 px-3 font-display text-[24px] text-fg">{t.projects.title}</h1>
        <ProjectList list={list} current={cur?.id} now={now} />
      </aside>
      <div className="min-w-0 flex-1 border-l border-line pl-6">{cur && <Detail key={cur.id} p={cur} now={now} />}</div>
    </div>
  )
}
