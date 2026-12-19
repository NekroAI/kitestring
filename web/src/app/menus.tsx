import { Lock, LockOpen, MessageSquare, Palette, Pencil, Pin, PinOff, Send, Share2, Archive, ArchiveRestore, Check, CircleDot, ClipboardCopy, ExternalLink, Flag, ListTodo, PanelRight, Terminal, Trash2 } from 'lucide-react'
import { toast } from 'sonner'
import { useNavigate } from 'react-router'
import type { ReqFields, Requirement, Session } from '../api/client'
import { t } from '../i18n'
import { copyText, deadlineTime, useNow } from '../lib/util'
import { resumeCommand, resumeNeedsLogin } from '../lib/resume'
import type { CtxItem } from '../ui/contextMenu'
import { PriorityDot } from '../ui/marks'
import { useConfirm } from '../ui/overlay'
import { useActions } from './actions'
import { useSessions } from '../api/queries'
import { assignItems, useAssign } from './assign'
import { openAssignPicker } from '../lib/assignPicker'
import { useOpenReq, useOpenSessionDetail, useOpenThread } from './nav'
import { allStatuses, priorities, toFields, useSetStatus } from './requirements'
import { ReqGlyph } from '../ui/refmark'
import { sessionTitle } from './SessionCard'
import { openSessionRename } from './SessionRenameDialog'
import { canHandoff, canKeepOnline, canStop, HandoffIcon, KEEP_ONLINE_PRESETS, keepOnlineActive, StopIcon, useRequestHandoff, useStopSession } from './compact'
import { KillIcon, useKillSession } from './killSession'
import { canShowKill, killDisabledReason } from '../lib/killSession'
import { useScopedTo } from './scope'
import { ALL, scopedPath } from '../lib/scope'

const copy = async (text: string) => (await copyText(text)) && toast.success(t.common.copied)


// useSessionMenu：会话的右键 / 长按菜单（进入会话 + 就地查看详情 + 置顶 + 管理动作，R-905 §1）。
export function useSessionMenu() {
  const openThread = useOpenThread()
  const openDetail = useOpenSessionDetail()
  const openReq = useOpenReq()
  const now = useNow()
  const { markDone, keepOnline, pinSession } = useActions()
  const handoff = useRequestHandoff()
  const stop = useStopSession()
  const kill = useKillSession()
  return (s: Session): CtxItem[] => {
    const reqs = s.requirements.filter((r) => r.status !== 'done' && r.status !== 'shelved')
    const canDone = s.state !== 'ended'
    const busy = s.state === 'running' || s.state === 'background'
    const locked = keepOnlineActive(s, now)
    const keepOnlineItems = (): CtxItem[] => {
      if (!locked) {
        return KEEP_ONLINE_PRESETS.map((h) => ({
          label: t.keepOnline.hours(h),
          trailing: <span className="text-xs text-fg-3 tabular">{t.keepOnline.until(deadlineTime(new Date(now + h * 3600_000).toISOString(), now))}</span>,
          onSelect: async () => {
            const res = await keepOnline(s.key, { minutes: h * 60 })
            if (res?.keep_online_until) {
              const at = deadlineTime(res.keep_online_until, Date.now())
              toast.success(res.next_turn ? t.keepOnline.lockedNextTurn(at) : t.keepOnline.locked(at))
            }
          },
        }))
      }
      const curMs = Math.max(now, Date.parse(s.keep_online_until!))
      return [
        { type: 'label', label: t.keepOnline.untilLabel(deadlineTime(s.keep_online_until, now)) },
        ...KEEP_ONLINE_PRESETS.map((h) => ({
          label: t.keepOnline.extendHours(h),
          trailing: <span className="text-xs text-fg-3 tabular">{t.keepOnline.until(deadlineTime(new Date(curMs + h * 3600_000).toISOString(), now))}</span>,
          onSelect: async () => {
            const res = await keepOnline(s.key, { minutes: h * 60, extend: true })
            if (res?.keep_online_until) {
              const at = deadlineTime(res.keep_online_until, Date.now())
              toast.success(res.next_turn ? t.keepOnline.extendedNextTurn(at) : t.keepOnline.extended(at))
            }
          },
        })),
        { type: 'separator' },
        {
          label: t.keepOnline.clear,
          icon: <LockOpen />,
          danger: true,
          onSelect: async () => {
            if (await keepOnline(s.key, { clear: true })) toast.success(t.keepOnline.cleared)
          },
        },
      ]
    }
    return [
      { type: 'label', label: sessionTitle(s) },
      { label: t.menu.openThread, icon: <MessageSquare />, onSelect: () => openThread(s.key, { projectId: s.project_id }) },
      { label: t.menu.openSession, icon: <PanelRight />, onSelect: () => openDetail(s.key) },
      { label: t.menu.renameSession, icon: <Pencil />, onSelect: () => openSessionRename(s) },
      {
        label: s.workspace_pinned ? t.menu.unpin : t.menu.pin,
        icon: s.workspace_pinned ? <PinOff /> : <Pin />,
        onSelect: async () => {
          const next = !s.workspace_pinned
          if (await pinSession(s.key, next)) toast.success(next ? t.ws.pinnedToast : t.ws.unpinnedToast)
        },
      },
      ...(canKeepOnline(s) ? [{ type: 'sub' as const, label: t.keepOnline.action, icon: <Lock />, items: keepOnlineItems() }] : []),
      ...(canDone
        ? [
            s.done_at
              ? { label: t.menu.undoDone, icon: <ArchiveRestore />, onSelect: () => void markDone(s.key, false) }
              : {
                  label: busy ? t.menu.markStopped : t.menu.markDone,
                  hint: busy ? t.menu.markStoppedHint : t.menu.markDoneHint,
                  icon: <Archive />,
                  onSelect: async () => (await markDone(s.key, true)) && toast.success(t.menu.markedDone),
                },
          ]
        : []),
      ...(reqs.length
        ? [{ type: 'sub' as const, label: t.menu.reqs(reqs.length), icon: <ListTodo />, items: reqs.map((r) => ({ label: r.title, hint: r.code, onSelect: () => openReq(r.code) })) }]
        : []),
      ...(canHandoff(s) ? [{ label: t.menu.handoff, hint: t.menu.handoffHint, icon: <HandoffIcon />, onSelect: () => void handoff(s) }] : []),
      ...(canStop(s) ? [{ label: t.stop.action, hint: t.stop.hint, icon: <StopIcon />, onSelect: () => void stop(s, sessionTitle(s)) }] : []),
      ...(canShowKill(s)
        ? (() => {
            const disabledReason = killDisabledReason(s, t.kill)
            return [
              {
                label: t.kill.action,
                hint: disabledReason ?? t.kill.hint,
                icon: <KillIcon />,
                danger: !disabledReason,
                disabled: !!disabledReason,
                onSelect: () => {
                  if (!disabledReason) kill(s)
                },
              },
            ]
          })()
        : []),
      { type: 'separator' },
      ...(s.tool !== 'dsh'
        ? [
            { label: t.menu.copyResume, hint: resumeCommand(s), icon: <Terminal />, onSelect: () => void copy(resumeCommand(s)) },
            ...(resumeNeedsLogin(s) ? [{ type: 'label' as const, label: t.menu.resumeLoginHint }] : []),
          ]
        : []),
      { label: t.menu.copySessionId, icon: <ClipboardCopy />, onSelect: () => void copy(s.session_id) },
    ]
  }
}

// useReqMenu：需求的右键 / 长按菜单。
export function useReqMenu() {
  const openReq = useOpenReq()
  const sessions = useSessions()
  const pick = useAssign()
  const setStatus = useSetStatus()
  const { updateReq, deleteReq } = useActions()
  const confirm = useConfirm()
  const navigate = useNavigate()
  const to = useScopedTo()
  return (r: Requirement): CtxItem[] => [
    { type: 'label', label: `${r.code} ${r.title}` },
    { label: t.menu.openReq, icon: <PanelRight />, onSelect: () => openReq(r.code) },
    // 待验收：只给「去验收」，打开抽屉在底部判断（R-177：审批只在抽屉里做，不在菜单里就地通过 / 退回）
    ...(r.status === 'review' ? [{ label: t.desk.review, icon: <Check />, onSelect: () => openReq(r.code) }] : []),
    ...(r.status !== 'done' && r.status !== 'shelved'
      ? [{ type: 'sub' as const, label: t.assign.menu, icon: <Send />, items: assignItems(sessions.data?.sessions ?? [], r.project_id, (s) => void pick(r.code, s, { projectId: r.project_id, reselect: () => openAssignPicker(r.code, r.project_id) })) }]
      : []),
    r.kind === 'design'
      ? { label: t.design.unmake, icon: <Palette />, onSelect: () => void updateReq(r.code, { ...toFields(r), kind: 'feature' }) }
      : { label: t.design.make, hint: t.design.makeHint, icon: <Palette />, onSelect: () => void updateReq(r.code, { ...toFields(r), kind: 'design' }) },
    {
      type: 'sub',
      label: t.menu.status,
      icon: <CircleDot />,
      items: allStatuses.map((st) => ({ label: t.reqStatus[st], checked: st === r.status, icon: <ReqGlyph status={st} />, onSelect: () => void setStatus(r, st) })),
    },
    {
      type: 'sub',
      label: t.menu.priority,
      icon: <Flag />,
      items: priorities.map((p) => ({ label: t.priority[p], checked: p === r.priority, icon: <PriorityDot p={p} />, onSelect: () => void updateReq(r.code, toFields(r, { priority: p as ReqFields['priority'] })) })),
    },
    { type: 'separator' },
    // 分享（R-281）：新建分享并预先勾好这条需求和它下面的会话
    { label: t.share.menu, icon: <Share2 />, onSelect: () => navigate(to('shares/new', `with=${encodeURIComponent(r.code)}`)) },
    { label: t.menu.copyCode, icon: <ClipboardCopy />, onSelect: () => void copy(r.code) },
    { label: t.menu.copyLink, icon: <ExternalLink />, onSelect: () => void copy(`${location.origin}${r.project_id ? scopedPath({ kind: 'project', id: r.project_id }, 'requirements', `r=${encodeURIComponent(r.code)}`) : scopedPath(ALL, 'requirements', `r=${encodeURIComponent(r.code)}`)}`) },
    { type: 'separator' },
    {
      label: t.common.delete,
      icon: <Trash2 />,
      danger: true,
      onSelect: async () => {
        if (await confirm({ title: t.common.delete, description: t.reqs.deleteConfirm, confirmText: t.common.delete, danger: true })) {
          if (await deleteReq(r.code)) toast(t.reqs.deleted)
        }
      },
    },
  ]
}
