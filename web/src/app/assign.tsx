import { Send, Zap } from 'lucide-react'
import { toast } from 'sonner'
import type { Session } from '../api/client'
import { useState, useSyncExternalStore } from 'react'
import { usePlans, useProjects, useSessions, useSettings } from '../api/queries'
import { t } from '../i18n'
import { RoleTag, StatusDot, displayState, presence } from '../ui/marks'
import { Menu, useConfirm, type MenuItem } from '../ui/overlay'
import { Button, Tip } from '../ui/base'
import { cx, wan } from '../lib/util'
import { ctxLevel, DEFAULT_COMPACT, DEFAULT_WINDOW, type CtxLevel } from '../lib/ctx'
import { Sheet, type CtxItem } from '../ui/contextMenu'
import { assignPickerTarget, closeAssignPicker, openAssignPicker, subscribeAssignPicker } from '../lib/assignPicker'
import { assignOrder, crossProject as crossProjectOf, readyOrder, sameProject, type AssignKey } from '../lib/assignOrder'
import { useActions } from './actions'
import { sessionNow, sessionTitle } from './SessionCard'

// 把需求交给某个会话开工（D-14）。选会话时按“能不能马上接手”分三组：
// 待命中的会立刻开工；其它活跃会话在你下次和它对话（或它进入待命）时收到；你收起的会话要你回终端唤醒。

export type TargetGroup = 'now' | 'later' | 'stale'

// 上下文占用（R-60、R-225）：轻重判定在 lib/ctx 的 ctxLevel（全站一处），阈值来自设置（R-224）。
export type CtxLoad = { used: number; max: number; ratio: number; level: CtxLevel; limit: number; label: string; short: string }
let compactAt = DEFAULT_COMPACT
// useCompactSync：在外壳里调用一次，把设置里的阈值同步给 ctxLoad（设置变了外壳重渲染，下面的圆环跟着变）。
export function useCompactSync() {
  const q = useSettings()
  compactAt = q.data?.compact_tokens || DEFAULT_COMPACT
}
export function ctxLoad(s: Session): CtxLoad | null {
  const used = s.context_tokens ?? 0
  const max = s.context_max ?? 0
  if (!used) return null
  const { level, limit, ratio } = ctxLevel(used, max, compactAt)
  const p = `${Math.round(ratio * 100)}%`
  return { used, max, ratio, level, limit, label: max ? t.session.ctxOf(wan(used), wan(max), p) : t.session.ctxOfGuess(wan(used), wan(DEFAULT_WINDOW), p), short: max ? p : wan(used) }
}

// CtxRing：小圆环，填充比例 = 当前对话占上下文窗口的比例；偏重变黄、很重变红。
export function CtxRing({ c, className }: { c: CtxLoad; className?: string }) {
  const r = 5.5
  const len = 2 * Math.PI * r
  return (
    <svg viewBox="0 0 14 14" className={cx('size-3.5 shrink-0 -rotate-90', className)} aria-hidden>
      <circle cx="7" cy="7" r={r} fill="none" stroke="currentColor" strokeOpacity={0.25} strokeWidth="2" />
      <circle cx="7" cy="7" r={r} fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeDasharray={`${Math.max(0.5, c.ratio * len)} ${len}`} />
    </svg>
  )
}

export const ctxColor = (c: CtxLoad) => (c.level === 'high' ? 'text-danger' : c.level === 'mid' ? 'text-wait' : 'text-fg-3')
export const ctxTip = (c: CtxLoad) => (c.level === 'high' ? t.session.ctxHeavyTip(c.label, wan(c.limit)) : c.level === 'mid' ? t.session.ctxTip(c.label, wan(c.limit)) : t.session.ctxOkTip(c.label))

// CtxMark：会话卡 / 列表里的上下文占用——圆环加简短数字，悬停看详情。
export function CtxMark({ s }: { s: Session }) {
  const c = s.state !== 'ended' && ctxLoad(s)
  if (!c) return null
  return (
    <Tip content={ctxTip(c)}>
      <span className={cx('inline-flex shrink-0 items-center gap-1 tabular', ctxColor(c))}>
        <CtxRing c={c} />
        {c.short}
      </span>
    </Tip>
  )
}

const heavy = (s: Session) => (ctxLoad(s)?.level === 'high' ? 2 : ctxLoad(s)?.level === 'mid' ? 1 : 0)

export function targetGroup(s: Session): TargetGroup {
  const ds = displayState(s)
  // 挂着 ks wait 的会话（哪怕本轮还没结束、仍显示运行中）收到就会立刻响应
  if (ds === 'parked' || (s.parked && ds !== 'done')) return 'now'
  if (ds === 'done') return 'stale'
  return 'later'
}

// 顺序见 lib/assignOrder（R-539）：本项目在前；在线的主助理、主调度排前；已归档的靠后
const live = (s: Session) => s.state !== 'ended' && s.state !== 'lost'
const keyOf = (s: Session): AssignKey => ({ project_id: s.project_id, role: s.role, group: targetGroup(s), heavy: heavy(s), last_active_at: s.last_active_at })

export function assignCandidates(sessions: Session[], projectId?: string | null): Session[] {
  return assignSort(sessions.filter(live), projectId)
}
// assignSort：按指派列表的顺序排（不筛选）；讨论参与者的会话选择器也用这个顺序（R-578）
export const assignSort = (list: Session[], projectId?: string | null) => [...list].sort((a, b) => assignOrder(keyOf(a), keyOf(b), projectId))

// defaultTarget：新建需求时默认交给谁——同项目里待命的会话，其次一小时内活跃过的；收起的不算。
// 按能不能马上接手挑（readyOrder），不按列表里身份的先后：主助理排在列表第一，但不该默认把活交给它。
export function defaultTarget(sessions: Session[], projectId?: string | null): Session | undefined {
  const same = sessions.filter((s) => live(s) && sameProject(s, projectId) && targetGroup(s) !== 'stale').sort((a, b) => readyOrder(keyOf(a), keyOf(b)))
  const light = same.filter((s) => ctxLoad(s)?.level !== 'high') // 很重的会话不默认推荐
  return light.find((s) => targetGroup(s) === 'now') ?? light.find((s) => Date.now() - Date.parse(s.last_active_at) < 3600_000)
}

// crossProject：需求和会话分属两个项目时，指派前要确认把需求移过去（R-539）
export const crossProject = (projectId: string | null | undefined, s: Session) => crossProjectOf(projectId, s.project_id)

// targetItems：生成菜单项（下拉菜单与右键菜单共用）。有项目时按「本项目」「其他项目」分组（R-539），
// 送达时机看每行的图标（闪电 = 立即开始）和右侧状态；没有项目时仍按送达时机分组。
export function targetItems(sessions: Session[], projectId: string | null | undefined, onPick: (s: Session) => void, opts: { exclude?: string; checked?: string } = {}): MenuItem[] {
  const list = assignCandidates(sessions, projectId).filter((s) => s.key !== opts.exclude)
  return sessionItems(list, projectId, onPick, { checked: (s) => opts.checked === s.key, limit: projectId ? 15 : 10 })
}

// sessionItems：会话选择器的条目（R-578 从 targetItems 抽出）：指派、负责会话、转交决策用下拉菜单，讨论参与者用 ItemList 就地展开，
// 行的样式和信息一致。list 已筛好、排好序；分组同 targetItems。
// doing：第二行写此刻在做的事 · 工具 · 设备（讨论选人时同一项目，项目名不用重复写）；不写时第二行是项目 · 设备。
// limit：每组最多几条，0 表示不限。
export function sessionItems(list: Session[], projectId: string | null | undefined, onPick: (s: Session) => void, opts: { checked?: (s: Session) => boolean; doing?: boolean; limit?: number } = {}): MenuItem[] {
  const cut = (xs: Session[]) => (opts.limit ? xs.slice(0, opts.limit) : xs)
  const groups = projectId
    ? [
        { label: t.assign.here, part: cut(list.filter((s) => sameProject(s, projectId))) },
        { label: t.assign.elsewhere, part: cut(list.filter((s) => !sameProject(s, projectId))) },
      ]
    : (['now', 'later', 'stale'] as const).map((g) => ({ label: t.assign.group[g], part: cut(list.filter((s) => targetGroup(s) === g)) }))
  const out: MenuItem[] = []
  for (const { label, part } of groups) {
    if (!part.length) continue
    if (out.length) out.push({ type: 'separator' })
    out.push({ type: 'label', label })
    for (const s of part)
      out.push({
        // 第一行只放标题；身份标和状态作为一组靠右、上下居中（R-173），标题过长只截断标题；第二行放项目 · 设备 · 上下文（R-60）
        label: <span className="block truncate">{sessionTitle(s)}</span>,
        trailing: (
          <>
            {s.role && <RoleTag role={s.role} presence={presence(s) || undefined} />}
            <span className="text-xs text-fg-3">{t.state[displayState(s)]}</span>
          </>
        ),
        hint: (
          <span className="flex min-w-0 items-center gap-1.5">
            <span className="truncate">{(opts.doing ? [sessionNow(s), t.tool[s.tool] ?? s.tool, s.device_name] : [s.project_name, s.device_name]).filter(Boolean).join(t.common.sep)}</span>
            <CtxMark s={s} />
          </span>
        ),
        icon: targetGroup(s) === 'now' ? <Zap className="text-accent" /> : <StatusDot state={displayState(s)} />,
        checked: opts.checked?.(s),
        onSelect: () => onPick(s),
      })
  }
  return out
}

export const targetLabel = (s: Session) => [sessionTitle(s), s.device_name].filter(Boolean).join(t.common.sep)

// useAssign：指派。会话在别的项目时先弹确认框（R-539），确认后需求移到会话所在的项目再指派；
// 点「重选会话」（或关掉确认框）不指派，有 reselect 时重新打开会话列表。
// moved：新建需求时已经直接建在会话的项目里，完成提示照样说移到了哪里。
export type AssignOpts = { projectId?: string | null; reselect?: () => void; moved?: { to: string } }
export function useAssign() {
  const { assign, updatePlan } = useActions()
  const plans = usePlans()
  const projects = useProjects()
  const confirm = useConfirm()
  const nameOf = (id?: string | null) => projects.data?.projects.find((p) => p.id === id)?.name ?? ''
  return async (code: string, s: Session, o: AssignOpts = {}) => {
    const move = crossProject(o.projectId, s)
    const to = s.project_name || nameOf(s.project_id)
    if (move) {
      const ok = await confirm({
        title: t.assign.move.title(to),
        description: t.assign.move.bodyOld(sessionTitle(s), to, code, nameOf(o.projectId)),
        confirmText: t.assign.move.confirm,
        cancelText: t.assign.move.reselect,
      })
      if (!ok) {
        if (o.reselect) window.setTimeout(o.reselect, 60) // 等确认框关掉、焦点回去之后再打开列表
        return
      }
    }
    if (!(await assign(code, s.key, '', move))) return
    const movedTo = move ? to : o.moved?.to
    toast.success(movedTo ? t.assign.move.done(code, movedTo, sessionTitle(s), targetGroup(s)) : t.assign.done(code, sessionTitle(s), targetGroup(s)))
    // 手动把计划里的需求交给别人：顺手问一句是否把计划的负责会话也改过去（R-99）；顾问 / 审查员不能当负责会话
    const plan = (plans.data ?? []).find((x) => (x.status === 'active' || x.status === 'draft') && x.stages.some((st) => st.requirements.some((r) => r.code === code)))
    if (plan && plan.owner_session !== s.key && s.role !== 'advisor' && s.role !== 'reviewer' && s.role !== 'aide') {
      toast(t.plan.ownerFollow(plan.code, sessionTitle(s)), {
        duration: 12000,
        action: {
          label: t.plan.ownerFollowDo(plan.code),
          onClick: () => void updatePlan(plan.code, { title: plan.title, goal: plan.goal, project_id: plan.project_id || undefined, owner_session: s.key }),
        },
      })
    }
  }
}

// assignItems：右键菜单“交给会话”子菜单的条目。
export function assignItems(sessions: Session[], projectId: string | null | undefined, onPick: (s: Session) => void): CtxItem[] {
  const items = targetItems(sessions, projectId, onPick)
  return items.length ? (items as CtxItem[]) : [{ label: t.assign.none, onSelect: () => {}, disabled: true }]
}

// AssignButton：需求抽屉底部的“交给…”。
// inline：手机详情页并进告警条右端的文字按钮（R-510）
export function AssignButton({ code, projectId, inline }: { code: string; projectId?: string | null; inline?: boolean }) {
  const sessions = useSessions()
  const pick = useAssign()
  const [open, setOpen] = useState(false)
  const list = assignCandidates(sessions.data?.sessions ?? [], projectId)
  return (
    <Menu
      width="w-80"
      open={open}
      onOpenChange={setOpen}
      trigger={
        inline ? (
          <button disabled={!list.length} className="press tap -my-1 ml-auto shrink-0 rounded-md px-1.5 py-1 font-semibold disabled:opacity-40">
            {t.assign.button}
          </button>
        ) : (
          <Button variant="secondary" icon={<Send className="size-4" />} disabled={!list.length}>
            {t.assign.button}
          </Button>
        )
      }
      items={targetItems(sessions.data?.sessions ?? [], projectId, (s) => void pick(code, s, { projectId, reselect: () => setOpen(true) }))}
    />
  )
}

// AssignPickerHost：右键菜单里确认框点「重选会话」后，重新打开会话列表（R-539）。挂在应用根上。
export function AssignPickerHost() {
  const target = useSyncExternalStore(subscribeAssignPicker, assignPickerTarget)
  const sessions = useSessions()
  const pick = useAssign()
  const items = target
    ? assignItems(sessions.data?.sessions ?? [], target.projectId, (s) => void pick(target.code, s, { projectId: target.projectId, reselect: () => openAssignPicker(target.code, target.projectId) }))
    : []
  return <Sheet items={items} open={!!target} onClose={closeAssignPicker} />
}
