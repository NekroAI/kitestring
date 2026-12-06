import { Copy, Plus, ScanSearch, Sparkles, Zap } from 'lucide-react'
import { toast } from 'sonner'
import { useDevices, useProjects, useSessions } from '../api/queries'
import { t } from '../i18n'
import { pickQuickReviewerTarget, toolLabel } from '../lib/autoSession'
import { copyText } from '../lib/util'
import { Button } from '../ui/base'
import { StatusDot, displayState } from '../ui/marks'
import { Menu, type MenuItem } from '../ui/overlay'
import { useActions } from './actions'
import { assignCandidates, CtxMark, targetGroup } from './assign'
import { useCommand } from './command'
import { sessionTitle } from './SessionCard'

// ReviewerButton：需求抽屉底部的“交给审查员”（R-88 / R-627）。只列本项目身份为审查员的会话；
// 交给它只送达一条审查任务，不改需求状态、不关联会话，验收照常。没有审查员时若有可用设备可直接开启评审会话并提交，否则给出手动开启步骤。
// useReviewerItems：「邀请评审」菜单的条目（按钮和手机详情页 ⋯ 里的子菜单共用，R-510）
export function useReviewerItems(code: string, projectId?: string | null, projectName?: string | null): MenuItem[] {
  const sessionsQ = useSessions()
  const devicesQ = useDevices()
  const projectsQ = useProjects()
  const { askReview, startSession } = useActions()
  const { openNewSession } = useCommand()
  const allSessions = sessionsQ.data?.sessions ?? []
  const list = assignCandidates(allSessions, projectId).filter((s) => s.role === 'reviewer' && (s.project_id ?? '') === (projectId ?? ''))
  const proj = (projectsQ.data?.projects ?? []).find((p) => p.id === projectId)
  const quickTarget = !proj?.disable_auto_start ? pickQuickReviewerTarget(projectId ?? undefined, allSessions, devicesQ.data ?? []) : null
  const phrase = t.reviewer.joinPhrase(projectName || t.reqs.noProject)

  const startAndReview = async () => {
    if (!quickTarget) return
    const loadingId = toast.loading(t.reviewer.autoStarting)
    const res = await startSession({
      project_id: projectId || undefined,
      role: 'reviewer',
      tool: quickTarget.tool,
      device: quickTarget.device.id,
      mode: 'plan',
      worktree: false,
      task: `审查需求 ${code}`,
      wait: true,
      timeout_sec: 45,
    })
    toast.dismiss(loadingId)
    if (!res) return
    if (res.status === 'pending_approval') {
      toast(t.reviewer.autoPending(res.decision_code || ''))
      return
    }
    if (res.session_key) {
      if (await askReview(code, res.session_key)) {
        toast.success(t.reviewer.autoStarted(code, res.device_name || quickTarget.device.name))
      }
    }
  }

  const items: MenuItem[] = list.length
    ? [
        { type: 'label', label: t.reviewer.title },
        ...list.map(
          (s): MenuItem => ({
            label: sessionTitle(s),
            hint: (
              <span className="flex min-w-0 items-center gap-1.5">
                <span className="truncate">{[t.state[displayState(s)], s.device_name].filter(Boolean).join(t.common.sep)}</span>
                <CtxMark s={s} />
              </span>
            ),
            icon: targetGroup(s) === 'now' ? <Zap className="text-accent" /> : <StatusDot state={displayState(s)} />,
            onSelect: async () => {
              if (await askReview(code, s.key)) toast.success(t.reviewer.done(code, sessionTitle(s), targetGroup(s) === 'now'))
            },
          }),
        ),
      ]
    : [
        ...(quickTarget
          ? [
              {
                label: t.reviewer.autoStart,
                hint: `${quickTarget.device.name}${t.common.sep}${toolLabel(quickTarget.tool)}`,
                icon: <Sparkles className="text-accent" />,
                onSelect: () => void startAndReview(),
              } as MenuItem,
            ]
          : []),
        {
          label: t.reviewer.customStart,
          icon: <Plus />,
          onSelect: () =>
            openNewSession({
              projectId: projectId || undefined,
              role: 'reviewer',
              mode: 'plan',
              task: `审查需求 ${code}`,
            }),
        },
        { type: 'separator' },
        {
          type: 'label',
          label: (
            <span className="block space-y-1.5 py-0.5 font-normal whitespace-normal">
              <span className="block">{t.reviewer.none}</span>
              <span className="block rounded-md bg-sunken px-2 py-1.5 text-[13px] leading-relaxed text-fg">{phrase}</span>
            </span>
          ),
        },
        { label: t.reviewer.copy, icon: <Copy />, onSelect: async () => void ((await copyText(phrase)) && toast.success(t.common.copied)) },
      ]
  return items
}

export function ReviewerButton({ code, projectId, projectName }: { code: string; projectId?: string | null; projectName?: string | null }) {
  const items = useReviewerItems(code, projectId, projectName)
  return (
    <Menu
      width="w-80"
      trigger={
        <Button variant="ghost" icon={<ScanSearch className="size-4" />} aria-label={t.reviewer.button} title={t.reviewer.hint} className="max-sm:px-2">
          <span className="max-sm:hidden">{t.reviewer.button}</span>
        </Button>
      }
      items={items}
    />
  )
}
