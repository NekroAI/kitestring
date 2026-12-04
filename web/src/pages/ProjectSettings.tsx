import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router'
import { FolderGit2, HardDrive, Merge, ScrollText, Settings2, Timer, Users } from 'lucide-react'
import { SettingsFrame, type SettingsCat } from '../ui/settingsFrame'
import { toast } from 'sonner'
import { useProjects, useSessions } from '../api/queries'
import { t } from '../i18n'
import { cx, relTime, shortPath, useNow } from '../lib/util'
import { scopedPath } from '../lib/scope'
import { Badge, Button, Card, CardSkeleton, Checkbox, Empty, Field, Input, Segmented, Switch, Textarea } from '../ui/base'
import { buildIdleTogglePatch } from '../lib/projectSettings'
import { Menu, useConfirm } from '../ui/overlay'
import { useActions } from '../app/actions'
import { useScope } from '../app/scope'

// 项目设置（R-510）：原项目页（/projects）的设置弹窗、本机路径、隐藏、合并项目搬到单项目范围的「项目设置」页。
// 常驻身份、需要开发、需求进展、最近动态、全部停下改放工作台。

export default function ProjectSettingsPage() {
  const { project: proj, projectId, missing } = useScope()
  const projects = useProjects()
  if (projects.isPending) return <CardSkeleton rows={4} />
  if (!proj || !projectId || missing)
    return (
      <Card>
        <Empty icon={<FolderGit2 />} title={t.scope.notFound}>
          {t.scope.notFoundSub}
        </Empty>
      </Card>
    )
  return <ProjectSettingsForm key={proj.id} id={proj.id} />
}

function ProjectSettingsForm({ id }: { id: string }) {
  const projects = useProjects()
  const sessions = useSessions()
  const { updateProject, mergeProject } = useActions()
  const proj = projects.data?.projects.find((x) => x.id === id)
  const p = { id, name: proj?.name ?? '', docRoot: proj?.doc_root ?? '', workspaceId: proj?.workspace_id, hidden: proj?.hidden }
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
  const [saving, setSaving] = useState('')
  const now = useNow()

  // 服务端的值变了（别的标签页保存、会话申请被批准写入工作方式）且这里没改过时跟着更新
  const [dirty, setDirty] = useState<ReadonlySet<string>>(new Set())
  useEffect(() => {
    if (dirty.size || !proj) return
    setName(proj.name)
    setDoc(proj.doc_root)
    setWs(proj.workspace_id ?? '')
    setAuto(proj.auto_dispatch ?? true)
    setHidden(!!proj.hidden)
    setRelease(!!proj.agent_release)
    setCommitOnAccept(!!proj.commit_on_accept)
    setPolicy(proj.model_policy || 'balanced')
    setWorkingStyle(proj.working_style ?? '')
    setDevIdleEnabled(proj.dev_idle_enabled ?? true)
    setIdle(String(proj.dev_idle_minutes || 30))
    setStall(String(proj.stall_minutes || 120))
    setNudge(String(proj.start_nudge_minutes || 10))
    setIdleOfflineEnabled(proj.idle_offline_enabled ?? true)
    const offVal = proj.idle_offline_minutes ?? 0
    setOffline(offVal > 0 ? String(offVal) : '')
  }, [proj, dirty])

  const idleToggleRes = buildIdleTogglePatch({
    devIdleEnabled,
    devIdleRaw: idle,
    idleOfflineEnabled,
    idleOfflineRaw: offline,
  })
  const offlineBad = !idleToggleRes.ok && idleToggleRes.offlineBad
  const confirm = useConfirm()
  const navigate = useNavigate()
  const others = (projects.data?.projects ?? []).filter((x) => x.id !== p.id)
  const merge = async (into: { id: string; name: string }) => {
    if (!(await confirm({ title: t.projects.mergeConfirm(p.name, into.name), description: t.projects.mergeBody, confirmText: t.projects.merge, danger: true }))) return
    if (await mergeProject(p.id, into.id)) {
      toast.success(t.projects.merged(p.name, into.name))
      navigate(scopedPath({ kind: 'project', id: into.id }, 'settings'))
    }
  }
  // 按卡片分别保存（R-544，与全局设置一致）：只提交这张卡片的字段；名称、文档根目录、工作空间接口必填，别的卡片保存时用服务端的值
  type CardId = 'general' | 'collab' | 'style' | 'timers'
  const save = async (card: CardId) => {
    if (card === 'timers' && !idleToggleRes.ok) return
    if (card === 'style' && wsBad) return
    setSaving(card)
    const g = card === 'general'
    const ok = await updateProject(p.id, {
      name: g ? name.trim() : (proj?.name ?? p.name),
      doc_root: g ? doc : (proj?.doc_root ?? p.docRoot),
      workspace_id: (g ? ws : (proj?.workspace_id ?? '')) || undefined,
      ...(g && { hidden }),
      ...(card === 'collab' && { auto_dispatch: auto, agent_release: release, commit_on_accept: commitOnAccept, model_policy: policy as 'economy' | 'balanced' | 'quality' }),
      ...(card === 'style' && { working_style: workingStyle.trim() }),
      ...(card === 'timers' && idleToggleRes.ok && { stall_minutes: stallMin, start_nudge_minutes: nudgeMin, ...idleToggleRes.patch }),
    })
    setSaving('')
    if (ok) {
      setDirty((d) => {
        const n = new Set(d)
        n.delete(card)
        return n
      })
      toast.success(t.common.saved)
    }
  }

  // 本机路径：按设备汇总会话所在目录（原项目页「本机路径」）
  const paths = useMemo(() => {
    const m = new Map<string, Set<string>>()
    for (const s of sessions.data?.sessions ?? []) {
      if (s.project_id !== id || !s.cwd) continue
      const set = m.get(s.device_name) ?? new Set()
      set.add(s.cwd)
      m.set(s.device_name, set)
    }
    return [...m.entries()]
  }, [sessions.data, id])

  const blocked: Record<CardId, boolean> = { general: !name.trim(), collab: false, style: wsBad, timers: !idleToggleRes.ok }
  const touch = (card: CardId) => setDirty((d) => (d.has(card) ? d : new Set(d).add(card)))
  const editable = (card: CardId, node: React.ReactNode) => (
    <Card className="p-4 sm:p-5" data-project-card={card}>
      <div className="space-y-4" onChangeCapture={() => touch(card)} onClickCapture={(e) => (e.target as HTMLElement).closest('button, [role="switch"], [role="checkbox"], [role="radio"]') && touch(card)}>
        {node}
      </div>
      <div className="mt-4 flex justify-end">
        <Button variant="primary" loading={saving === card} disabled={!dirty.has(card) || blocked[card]} onClick={() => void save(card)}>
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
  const C = t.projects.cats
  const cats: SettingsCat[] = [
    { id: 'general', label: C.general, icon: Settings2, body: editable('general', <>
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
        <Checkbox checked={hidden} onChange={setHidden} hint={t.projects.hideHint}>
          {t.projects.hide}
        </Checkbox>
    </>) },
    { id: 'collab', label: C.collab, icon: Users, body: editable('collab', <>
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
    </>) },
    { id: 'style', label: C.style, icon: ScrollText, body: editable('style', <>
        {/* 项目工作方式（R-481）：项目级长期协作规矩，仅用户可编辑，接任 / 声明身份 / 压缩后自动带上 */}
        <div>
          <div className="mb-1.5 flex items-baseline justify-between gap-2">
            <span className="text-[13px] font-medium text-fg-2">{t.projects.workingStyle}</span>
            <span className={cx('text-xs tabular', wsBad ? 'text-danger' : 'text-fg-3')}>{t.projects.workingStyleCount(wsLen, wsMax)}</span>
          </div>
          <Textarea value={workingStyle} onChange={(e) => setWorkingStyle(e.target.value)} placeholder={t.projects.workingStylePlaceholder} minRows={4} maxLength={wsMax} />
          <span className={cx('mt-1.5 block text-xs leading-relaxed', wsBad ? 'text-danger' : 'text-fg-3')}>{wsBad ? t.projects.workingStyleTooLong(wsMax) : t.projects.workingStyleHint}</span>
          {/* 最近一次修改与依据（R-493，原项目页的工作方式卡片）：批准会话的申请写入时写明依据的 D-x */}
          {proj?.working_style_at && (
            <span data-ws-last className="mt-1 block text-xs text-fg-3">
              {t.projects.workingStyleLast(relTime(proj.working_style_at, now), proj.working_style_ref || undefined)}
            </span>
          )}
        </div>
    </>) },
    { id: 'timers', label: C.timers, icon: Timer, body: editable('timers', <>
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
    </>) },
    ...(paths.length ? [{ id: 'paths', label: C.paths, icon: HardDrive, body: (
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
    ) }] : []),
    ...(others.length ? [{ id: 'merge', label: C.merge, icon: Merge, tone: 'danger' as const, foot: true, body: (
      <div className="max-w-xl space-y-3">
        <p className="text-sm leading-relaxed text-fg-2">{t.projects.mergeHint}</p>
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
      </div>
    ) }] : []),
  ]
  return <SettingsFrame title={t.nav.projectSettings} subtitle={<span className="font-mono text-xs" title={proj?.remote || undefined}>{proj?.remote || t.settings.projects.local}</span>} cats={cats} />
}
