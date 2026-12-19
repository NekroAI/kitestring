import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router'
import { AlertTriangle, Check, ChevronDown, Copy, FolderOpen, Monitor, RefreshCw, Terminal } from 'lucide-react'
import { toast } from 'sonner'
import type { ProbeDirCandidate } from '../api/client'
import { useDevices, useProjectPaths, useProjects, useSessions } from '../api/queries'
import { t } from '../i18n'
import { roleName } from '../i18n/roles'
import {
  AUTO_TOOLS,
  checkDeviceToolReady,
  deviceHarness,
  effectiveMaxConcurrent,
  manualStartCommand,
  onDeviceSwitch,
  resolvePmDevice,
  startFeedback,
  toolLabel,
  type AutoTool,
} from '../lib/autoSession'
import type { Device } from '../api/client'
import { blockText, deviceSettingsHref, launchText } from './deviceHarness'
import { copyText, cx } from '../lib/util'
import { Badge, Button, Checkbox, Field, Input, Segmented, Textarea } from '../ui/base'
import { Panel, SelectField } from '../ui/overlay'
import { useActions, useBusy } from './actions'
import { useOpenSession } from './nav'
import { useScope } from './scope'

export type NewSessionPreset = {
  projectId?: string
  role?: string
  tool?: AutoTool
  device?: string
  task?: string
  mode?: '' | 'auto' | 'accept_edits' | 'plan' | 'default'
  handoffCode?: string
}

const ROLE_OPTIONS = [
  { value: 'dev', label: () => roleName('dev') },
  { value: 'pm', label: () => roleName('pm') },
  { value: 'aide', label: () => roleName('aide') },
  { value: 'reviewer', label: () => roleName('reviewer') },
  { value: 'advisor', label: () => roleName('advisor') },
  { value: 'lite', label: () => roleName('lite') },
  { value: '', label: () => t.settings.newSession.roleNone },
] as const

type SessionMode = NonNullable<NewSessionPreset['mode']>
function availableModes(tool: AutoTool | '', role: string): SessionMode[] {
  if (role === 'reviewer' || role === 'advisor') return ['plan']
  if (tool === 'codex') return ['', 'plan']
  if (tool === 'claude') return ['', 'default', 'accept_edits', 'plan']
  return ['auto', 'accept_edits', 'plan', 'default']
}

export function NewSessionDrawer({ open, onClose, preset }: { open: boolean; onClose: () => void; preset?: NewSessionPreset | null }) {
  const S = t.settings.newSession
  const sc = useScope()
  const projectsQ = useProjects()
  const devicesQ = useDevices()
  const sessionsQ = useSessions()
  const { startSession, probeProjectDir, saveProjectPath } = useActions()
  const openSession = useOpenSession()
  const [busy, wrap] = useBusy()
  const [probing, wrapProbe] = useBusy()
  const [savingPath, wrapSavePath] = useBusy()

  const projects = useMemo(() => (projectsQ.data?.projects ?? []).filter((p) => !p.hidden), [projectsQ.data?.projects])
  const devices = useMemo(() => (devicesQ.data ?? []).filter((d) => !d.revoked), [devicesQ.data])
  const sessions = sessionsQ.data?.sessions ?? []

  const [projectId, setProjectId] = useState('')
  const [role, setRole] = useState('dev')
  // '' 表示未选工具：没有可用工具时不预选（不固定选中未安装的 Antigravity）
  // 你明确选过工具（explicit）后，切换设备时保留（不可用时写明原因）；否则按设备重新挑
  const [pick, setPick] = useState<{ tool: AutoTool | ''; explicit: boolean }>({ tool: '', explicit: false })
  const tool = pick.tool
  // '' 表示自动选择（严格按 D-11072 #2 只选主调度所在设备）
  const [deviceId, setDeviceId] = useState('')
  const [cwd, setCwd] = useState('')
  const [editingCwd, setEditingCwd] = useState(false)
  const [task, setTask] = useState('')
  const [moreOpen, setMoreOpen] = useState(false)
  const [targetExpanded, setTargetExpanded] = useState(false)
  const [model, setModel] = useState('')
  const [mode, setMode] = useState<SessionMode>('auto')
  const modeOptions = availableModes(tool, role)
  const effectiveMode = modeOptions.includes(mode) ? mode : modeOptions[0]
  const [worktree, setWorktree] = useState(true)
  const [handoffCode, setHandoffCode] = useState('')
  const [probeState, setProbeState] = useState<{
    key: string
    matched?: string
    candidates: ProbeDirCandidate[]
    cloneCmd?: string
  } | null>(null)

  useEffect(() => {
    if (!open) return
    const initProj = preset?.projectId ?? sc.projectId ?? projects[0]?.id ?? ''
    const initRole = preset?.role ?? 'dev'
    setProjectId(initProj)
    setRole(initRole)
    setPick({ tool: preset?.tool ?? '', explicit: !!preset?.tool })
    setDeviceId(preset?.device ?? '')
    setCwd('')
    setEditingCwd(false)
    setTask(preset?.task ?? '')
    setModel('')
    setMode(preset?.mode ?? (initRole === 'reviewer' || initRole === 'advisor' ? 'plan' : 'auto'))
    setWorktree(initRole === 'dev')
    setHandoffCode(preset?.handoffCode ?? '')
    setProbeState(null)
    setMoreOpen(!!preset?.handoffCode || !!preset?.mode)
    setTargetExpanded(false)
  }, [open, preset, sc.projectId, projects])

  const onRoleChange = (next: string) => {
    setRole(next)
    if (next === 'reviewer' || next === 'advisor') {
      setMode('plan')
      setWorktree(false)
    } else if (next === 'dev') {
      setMode('auto')
      setWorktree(true)
    } else {
      setWorktree(false)
    }
  }

  const project = projects.find((p) => p.id === projectId)
  const projectPathsQ = useProjectPaths(projectId || undefined)
  const projectPaths = projectPathsQ.data ?? []

  const pmResolved = useMemo(() => resolvePmDevice(projectId || undefined, sessions, devices), [projectId, sessions, devices])
  const targetDevice = deviceId ? devices.find((d) => d.id === deviceId) : pmResolved.device
  const targetReadiness = targetDevice && tool ? checkDeviceToolReady(targetDevice, tool) : null

  // 切换设备：重新挑工具（明确选过的保留），模型和目录不带到另一台设备
  const targetId = targetDevice?.id ?? ''
  const previousTarget = useRef('')
  useEffect(() => {
    if (!open) {
      previousTarget.current = ''
      return
    }
    if (previousTarget.current && previousTarget.current !== targetId) {
      setMode(availableModes(tool, role)[0])
      setProbeState(null)
    }
    previousTarget.current = targetId
    // 函数式更新：和打开面板时的初始化同一轮执行也读到最新的选择
    setPick((p) => {
      const next = onDeviceSwitch({ tool: p.tool, toolExplicit: p.explicit, cwd: '', model: '' }, targetDevice)
      return { tool: next.tool, explicit: next.toolExplicit }
    })
    setModel('')
    setCwd('')
    setEditingCwd(false)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, targetId])

  const pickTool = (v: AutoTool) => {
    if (v !== tool) {
      setModel('')
      setMode(availableModes(v, role)[0])
    }
    setPick({ tool: v, explicit: true })
  }

  const deviceKnownPaths = useMemo(() => {
    if (!targetDevice) return []
    return projectPaths.filter((p) => p.device_id === targetDevice.id)
  }, [projectPaths, targetDevice])

  const defaultKnownPath = useMemo(() => {
    return deviceKnownPaths.find((p) => p.is_default && !p.is_worktree) ?? deviceKnownPaths.find((p) => !p.is_worktree) ?? deviceKnownPaths[0]
  }, [deviceKnownPaths])

  // 切换项目或设备时，若无已知目录且设备在线支持探测，自动探测一次候选目录（只读）。
  const probeKey = projectId && targetDevice ? `${projectId}:${targetDevice.id}` : ''
  // 包括 A → B → A 和关掉重开。旧请求即使最后返回也不能回填目录。
  const dirGeneration = useRef(0)
  useEffect(() => {
    dirGeneration.current++
    return () => { dirGeneration.current++ }
  }, [open, probeKey])
  useEffect(() => {
    if (!open || !probeKey || !projectId || !targetDevice) return
    if (project?.disable_auto_start) return
    if (defaultKnownPath) {
      setCwd(defaultKnownPath.path)
      setEditingCwd(false)
      return
    }
    setCwd('')
    if (!targetDevice.online || !targetDevice.supports_auto_session) return
    if (probeState?.key === probeKey) return
    const generation = ++dirGeneration.current
    let cancelled = false
    void wrapProbe(async () => {
      const res = await probeProjectDir(projectId, targetDevice.id)
      if (cancelled || !res || dirGeneration.current !== generation) return
      setProbeState({
        key: probeKey,
        matched: res.matched_path || undefined,
        candidates: res.candidates ?? [],
        cloneCmd: res.clone_cmd || undefined,
      })
      if (res.matched_path) setCwd(res.matched_path)
    })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, probeKey, defaultKnownPath?.path, project?.disable_auto_start])

  const runProbe = () =>
    wrapProbe(async () => {
      if (!projectId || !targetDevice) return
      const generation = ++dirGeneration.current
      const res = await probeProjectDir(projectId, targetDevice.id)
      if (!res || dirGeneration.current !== generation) return
      setProbeState({
        key: probeKey,
        matched: res.matched_path || undefined,
        candidates: res.candidates ?? [],
        cloneCmd: res.clone_cmd || undefined,
      })
      if (res.matched_path) setCwd(res.matched_path)
    })

  const confirmAndRememberDir = (dir: string) =>
    wrapSavePath(async () => {
      const p = dir.trim()
      if (!projectId || !targetDevice || !p) return
      const generation = ++dirGeneration.current
      const ok = await saveProjectPath(projectId, { device_id: targetDevice.id, path: p, is_default: true })
      if (ok && generation === dirGeneration.current) {
        setCwd(p)
        setEditingCwd(false)
        setProbeState(null)
        toast.success(t.projects.pathManage.saved)
      }
    })

  const isManualOnly = !!project?.disable_auto_start
  const targetHarness = targetDevice && tool ? deviceHarness(targetDevice, tool) : null
  // 选定的组合不能自动开启时给出手动开启命令
  const showManual = !!tool && (isManualOnly || (!!targetDevice && !targetReadiness?.ready))
  const effectiveCwd = cwd.trim() || defaultKnownPath?.path || ''
  const targetLimit = targetDevice ? effectiveMaxConcurrent(targetDevice.tool_config) : 3
  const overLimit = !!targetDevice && targetDevice.active_auto_sessions >= targetLimit

  const canSubmit =
    !isManualOnly &&
    !!tool &&
    !!targetDevice &&
    !!targetReadiness?.ready &&
    (!!effectiveCwd || !!defaultKnownPath)

  const manualCmd = tool ? manualStartCommand(tool, role, project?.name ?? '', task) : ''

  const submit = () =>
    wrap(async () => {
      if (!canSubmit || !tool) return
      const res = await startSession({
        project_id: projectId || undefined,
        role: role || undefined,
        tool,
        device: deviceId || undefined,
        cwd: effectiveCwd || undefined,
        worktree,
        model: model.trim() || undefined,
        mode: effectiveMode || undefined,
        task: task.trim() || undefined,
        handoff_code: handoffCode.trim() || undefined,
        wait: false,
      })
      if (!res) return
      const fb = startFeedback(res, targetDevice?.name || '')
      switch (fb.kind) {
        case 'pending':
          toast(S.pendingToast(fb.code))
          break
        case 'online':
          toast.success(S.startedToast(fb.device))
          break
        case 'terminal':
          toast.success(S.terminalToast(fb.device, fb.terminal), { duration: 8000 })
          break
        case 'needs_user':
          toast.warning(S.needsUserToast(fb.device, fb.terminal, fb.message), { duration: 12000 })
          break
        case 'failed':
          toast.error(S.failedToast(fb.device, fb.message), { duration: 12000 })
          return
        case 'accepted':
          toast.success(S.acceptedToast(fb.device))
          break
      }
      onClose()
      if ((fb.kind === 'online' || fb.kind === 'accepted') && fb.sessionKey) openSession(fb.sessionKey)
    })

  const currentProbe = probeState?.key === probeKey ? probeState : null

  // 工具：按目标设备标出能否自动开启，不能时仍可选（下方写明原因并给手动命令）
  const toolField = (
    <Field label={S.tool}>
      <div className="space-y-1.5" data-new-session-tools="">
        <Segmented<AutoTool>
          value={tool as AutoTool}
          onChange={pickTool}
          options={AUTO_TOOLS.map((k) => {
            const h = targetDevice ? deviceHarness(targetDevice, k) : null
            return {
              value: k,
              tip: h && !h.ready ? blockText(targetDevice!, h) : undefined,
              label: (
                <span className="flex items-center gap-1.5" data-new-session-tool={k} data-ready={h ? String(h.ready) : undefined}>
                  {h && <span className={cx('size-1.5 rounded-full', h.ready ? 'bg-run' : 'bg-fg-3/40')} />}
                  {toolLabel(k)}
                </span>
              ),
            }
          })}
        />
        {!tool && <div className="text-xs text-fg-3">{S.pickTool}</div>}
        {targetHarness && !isManualOnly && <div className="text-xs text-fg-3" data-new-session-launch={targetHarness.launch_mode}>{S.launchVia(launchText(targetHarness.launch_mode))}</div>}
      </div>
    </Field>
  )

  // 设备行的第二行：列这台设备能自动开启的工具或不可用原因
  const deviceSub = (d: Device) => {
    const ready = AUTO_TOOLS.filter((k) => deviceHarness(d, k).ready).map(toolLabel)
    if (ready.length) return { ok: true, text: S.deviceTools(ready.join('、')) }
    if (!d.online) return { ok: false, text: t.device.offline }
    return { ok: false, text: S.deviceNoTools }
  }

  const deviceField = (
    <Field
      label={
        <span className="flex items-center justify-between gap-2">
          <span>{S.device}</span>
          <Link to="/settings?tab=devices" onClick={onClose} className="text-xs font-normal text-accent hover:underline">
            {S.goDeviceSettings}
          </Link>
        </span>
      }
    >
      <div className="space-y-1.5" data-new-session-devices="">
        {/* 自动选择（只选主调度所在设备，D-11072 #2） */}
        {(() => {
          const selected = deviceId === ''
          const pmDev = pmResolved.device
          const sub = pmDev ? deviceSub(pmDev) : null
          return (
            <button
              type="button"
              onClick={() => setDeviceId('')}
              className={cx(
                'flex w-full items-center gap-2.5 rounded-xl border px-3 py-2 text-left text-sm transition',
                selected ? 'border-accent bg-accent-soft/50' : 'border-line bg-surface hover:border-line-strong',
                !sub?.ok && 'opacity-75',
              )}
              data-new-session-device="auto"
            >
              <Monitor className="size-4 shrink-0 text-fg-3" />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium text-fg">{pmDev ? S.autoDeviceHit(pmDev.name) : S.autoDevice}</span>
                <span className={cx('block truncate text-xs', sub?.ok ? 'text-fg-3' : 'text-wait')}>{sub ? sub.text : pmResolved.reason}</span>
              </span>
              {sub?.ok && pmDev && (
                <Badge tone="neutral">
                  {pmDev.active_auto_sessions} / {effectiveMaxConcurrent(pmDev.tool_config)}
                </Badge>
              )}
            </button>
          )
        })()}

        {/* 具体设备：都能选，不能自动开启的灰显并写明原因 */}
        {devices.map((d) => {
          const sub = deviceSub(d)
          const selected = deviceId === d.id
          const limit = effectiveMaxConcurrent(d.tool_config)
          return (
            <button
              key={d.id}
              type="button"
              onClick={() => setDeviceId(d.id)}
              aria-pressed={selected}
              className={cx(
                'flex w-full items-center gap-2.5 rounded-xl border px-3 py-2 text-left text-sm transition hover:border-line-strong',
                selected ? 'border-accent bg-accent-soft/50' : 'border-line bg-surface',
                !sub.ok && !selected && 'bg-sunken/40 opacity-70',
              )}
              data-new-session-device={d.id}
              data-ready={String(sub.ok)}
            >
              <span className={cx('size-2 shrink-0 rounded-full', d.online ? 'bg-run' : 'bg-fg-3/50')} />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium text-fg">{d.name}</span>
                <span className={cx('block truncate text-xs', sub.ok ? 'text-fg-3' : 'text-wait')}>{sub.text}</span>
              </span>
              {sub.ok && (
                <Badge tone={d.active_auto_sessions >= limit ? 'wait' : 'neutral'}>
                  {d.active_auto_sessions} / {limit}
                </Badge>
              )}
            </button>
          )
        })}
      </div>
    </Field>
  )

  const singleDevice = devices.length <= 1
  const singleDevInfo = targetDevice ? deviceSub(targetDevice) : null
  const singleNeedsExplicit = singleDevice && devices.length === 1 && !targetDevice
  const showSingleDevicePicker = targetExpanded || singleNeedsExplicit

  return (
    <Panel open={open} onClose={onClose} title={S.title} wide>
      <div className="flex min-h-0 flex-1 flex-col" data-new-session-drawer="">
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {/* 项目与身份 */}
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={S.project}>
              <SelectField
                aria-label={S.project}
                value={projectId}
                onChange={(v) => {
                  setProjectId(v)
                  setCwd('')
                  setProbeState(null)
                }}
                options={[
                  { value: '', label: S.noProject },
                  ...projects.map((p) => ({ value: p.id, label: p.name })),
                ]}
                className="w-full"
                data-new-session-project=""
              />
            </Field>
            <Field label={S.role}>
              <SelectField
                aria-label={S.role}
                value={role}
                onChange={onRoleChange}
                options={ROLE_OPTIONS.map((r) => ({ value: r.value, label: r.label() }))}
                className="w-full"
                data-new-session-role=""
              />
            </Field>
          </div>

          {/* 任务说明置前：让用户尽早填写要做的事（U7） */}
          <Field label={S.task}>
            <Textarea
              value={task}
              onChange={(e) => setTask(e.target.value)}
              placeholder={S.taskPlaceholder}
              minRows={2}
              data-new-session-task=""
            />
          </Field>

          {project?.disable_auto_start && (
            <div className="flex items-start gap-2 rounded-xl border border-wait/30 bg-wait-soft/60 px-3 py-2.5 text-xs leading-relaxed text-fg-2" data-new-session-proj-disabled="">
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-wait" />
              <span>{S.projectDisabled}</span>
            </div>
          )}

          {/* 单设备精简路径：合并重复的「自动选择」与唯一设备卡片，隐藏无意义的选择顺序，仍可一键展开修改（U7） */}
          {isManualOnly ? (
            toolField
          ) : singleDevice ? (
            <div className="space-y-3" data-new-session-single-device="">
              <div className="rounded-xl border border-line bg-surface-2/50 px-3 py-2.5">
                <div className="flex items-center gap-2.5 text-sm">
                  {targetDevice ? (
                    <span className={cx('size-2 shrink-0 rounded-full', targetDevice.online ? 'bg-run' : 'bg-fg-3/50')} />
                  ) : (
                    <Monitor className="size-4 shrink-0 text-fg-3" />
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-fg">
                      {targetDevice
                        ? deviceId === ''
                          ? S.singleDeviceAuto(targetDevice.name)
                          : targetDevice.name
                        : S.autoDevice}
                    </div>
                    <div className={cx('truncate text-xs', singleDevInfo?.ok ? 'text-fg-3' : 'text-wait')}>
                      {singleDevInfo ? singleDevInfo.text : pmResolved.reason}
                    </div>
                  </div>
                  {targetDevice && singleDevInfo?.ok && (
                    <Badge tone={overLimit ? 'wait' : 'neutral'}>
                      {targetDevice.active_auto_sessions} / {targetLimit}
                    </Badge>
                  )}
                  {devices.length > 0 ? (
                    singleNeedsExplicit ? (
                      <span
                        data-new-session-pick-device-hint=""
                        className="inline-flex shrink-0 items-center rounded-md bg-wait-soft px-2 py-0.5 text-xs font-medium text-wait"
                      >
                        请选择设备
                      </span>
                    ) : (
                      <button
                        type="button"
                        data-new-session-toggle-device=""
                        aria-expanded={showSingleDevicePicker}
                        onClick={() => setTargetExpanded((v) => !v)}
                        className="inline-flex shrink-0 items-center text-xs font-medium text-accent hover:underline max-sm:min-h-[44px] max-sm:px-1.5"
                      >
                        {showSingleDevicePicker ? S.foldTarget : S.changeTarget}
                      </button>
                    )
                  ) : (
                    <Link to="/settings?tab=devices" onClick={onClose} className="shrink-0 text-xs font-medium text-accent hover:underline">
                      {S.goDeviceSettings}
                    </Link>
                  )}
                </div>
                {showSingleDevicePicker && <div className="mt-3 border-t border-line/70 pt-3">{deviceField}</div>}
              </div>
              {toolField}
            </div>
          ) : (
            <>
              {deviceField}
              {toolField}
            </>
          )}

          {/* 选定组合不能自动开启：写明原因 */}
          {!isManualOnly && tool && targetDevice && targetHarness && !targetHarness.ready && (
            <div className="flex items-start gap-2 rounded-xl border border-wait/30 bg-wait-soft/60 px-3 py-2.5 text-xs leading-relaxed text-fg-2" data-new-session-unavailable={targetHarness.block}>
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-wait" />
              <span className="min-w-0 flex-1">
                {S.toolUnavailable(toolLabel(tool), targetDevice.name, blockText(targetDevice, targetHarness))}
                <Link to={deviceSettingsHref(targetDevice.id)} onClick={onClose} className="ml-1.5 text-accent hover:underline">
                  {S.goDeviceSettings}
                </Link>
              </span>
            </div>
          )}

          {!isManualOnly && targetHarness?.ready && targetHarness.launch_mode === 'exec' && tool === 'codex' && (
            <div className="rounded-xl border border-line bg-sunken/50 px-3 py-2 text-xs leading-relaxed text-fg-2">{S.codexNotice}</div>
          )}

          {/* 超限提醒 */}
          {!isManualOnly && targetDevice && targetReadiness?.ready && overLimit && (
            <div className="flex items-start gap-2 rounded-xl border border-wait/35 bg-wait-soft/65 px-3 py-2.5 text-xs leading-relaxed text-fg-2" data-new-session-concurrency-warn="">
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-wait" />
              <span>{S.concurrencyWarn(targetDevice.name, targetDevice.active_auto_sessions, targetLimit)}</span>
            </div>
          )}

          {/* 项目目录确认条（自动开启且选定设备时） */}
          {!isManualOnly && targetDevice && targetReadiness?.ready && (
            <div className="space-y-2 rounded-xl border border-line bg-sunken/35 p-3" data-new-session-cwd-box="">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-xs font-medium text-fg-2">
                  <FolderOpen className="size-3.5" />
                  {S.cwd}
                </span>
                <div className="flex items-center gap-1.5">
                  {projectId && (
                    <Button
                      size="sm"
                      variant="ghost"
                      icon={<RefreshCw className={cx('size-3', probing && 'animate-spin')} />}
                      loading={probing}
                      onClick={runProbe}
                    >
                      {probing ? S.cwdProbing : S.cwdProbe}
                    </Button>
                  )}
                  {defaultKnownPath && !editingCwd && (
                    <Button size="sm" variant="ghost" onClick={() => setEditingCwd(true)}>
                      {S.cwdChange}
                    </Button>
                  )}
                </div>
              </div>

              {defaultKnownPath && !editingCwd ? (
                <div className="flex items-center gap-2 text-xs">
                  <Badge tone="run">{S.cwdMatched}</Badge>
                  <span className="min-w-0 flex-1 truncate font-mono text-fg" title={effectiveCwd}>
                    {effectiveCwd}
                  </span>
                </div>
              ) : (
                <div className="space-y-2">
                  {project && !defaultKnownPath && currentProbe && currentProbe.candidates.length > 0 && (
                    <div className="space-y-1.5 text-xs">
                      <div className="text-fg-2">{S.cwdCandidates}</div>
                      {currentProbe.candidates.map((c) => (
                        <div key={c.path} className="flex items-center justify-between gap-2 rounded-lg border border-line bg-surface px-2.5 py-1.5">
                          <span className="min-w-0 flex-1 font-mono break-all text-fg">{c.path}</span>
                          <Button size="sm" variant="primary" icon={<Check className="size-3" />} loading={savingPath} onClick={() => confirmAndRememberDir(c.path)}>
                            {S.cwdConfirm}
                          </Button>
                        </div>
                      ))}
                    </div>
                  )}

                  {project && !defaultKnownPath && (!currentProbe || currentProbe.candidates.length === 0) && (
                    <div className="space-y-1.5 text-xs text-fg-2">
                      <div>{S.cwdMissing(targetDevice.name, project.name)}</div>
                      {currentProbe?.cloneCmd && (
                        <div className="flex items-center gap-1.5">
                          <code className="min-w-0 flex-1 rounded-md bg-surface px-2 py-1.5 font-mono text-[12px] break-all text-fg">{currentProbe.cloneCmd}</code>
                          <Button
                            size="sm"
                            variant="ghost"
                            icon={<Copy className="size-3.5" />}
                            onClick={async () => void ((await copyText(currentProbe.cloneCmd!)) && toast.success(t.common.copied))}
                          >
                            {S.cloneCopy}
                          </Button>
                        </div>
                      )}
                    </div>
                  )}

                  {deviceKnownPaths.length > 1 && (
                    <div className="flex flex-wrap gap-1.5">
                      {deviceKnownPaths.map((kp) => (
                        <button
                          key={kp.path}
                          type="button"
                          onClick={() => {
                            setCwd(kp.path)
                            setEditingCwd(false)
                          }}
                          className={cx(
                            'rounded-md border px-2 py-1 font-mono text-[11px] transition',
                            cwd === kp.path ? 'border-accent bg-accent-soft text-accent' : 'border-line bg-surface text-fg-2 hover:border-line-strong',
                          )}
                        >
                          {kp.path}
                        </button>
                      ))}
                    </div>
                  )}

                  <div className="flex items-center gap-2">
                    <Input
                      value={cwd}
                      onChange={(e) => { dirGeneration.current++; setCwd(e.target.value) }}
                      placeholder={S.cwdPlaceholder}
                      className="flex-1 font-mono text-xs"
                      data-new-session-cwd-input=""
                    />
                    {projectId && cwd.trim() && cwd.trim() !== defaultKnownPath?.path && (
                      <Button size="sm" variant="ghost" loading={savingPath} onClick={() => confirmAndRememberDir(cwd)}>
                        {S.cwdConfirm}
                      </Button>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}

          {/* 手动开启命令卡片（项目禁止自动开启，或选定的组合暂不能自动开启） */}
          {showManual && (
            <div className="space-y-2 rounded-xl border border-line bg-sunken/45 p-3.5" data-new-session-manual="">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-fg-2">
                <Terminal className="size-3.5" />
                {S.manualTitle(toolLabel(tool))}
              </div>
              <div className="text-xs text-fg-3">{S.manualHint}</div>
              <div className="flex items-start gap-2">
                <code className="min-w-0 flex-1 rounded-lg bg-surface px-2.5 py-2 font-mono text-xs break-all whitespace-pre-wrap text-fg">{manualCmd}</code>
                <Button size="sm" variant="primary" icon={<Copy className="size-3.5" />} onClick={async () => void ((await copyText(manualCmd)) && toast.success(t.common.copied))}>
                  {t.common.copy}
                </Button>
              </div>
            </div>
          )}

          {/* 更多选项 */}
          {!isManualOnly && (
            <div className="border-t border-line pt-2">
              <button
                type="button"
                onClick={() => setMoreOpen((v) => !v)}
                className="flex items-center gap-1.5 text-xs font-medium text-fg-2 hover:text-fg"
                aria-expanded={moreOpen}
              >
                <ChevronDown className={cx('size-3.5 transition-transform', moreOpen && 'rotate-180')} />
                {S.moreOptions}
              </button>
              {moreOpen && (
                <div className="mt-3 space-y-3">
                  <div className="grid gap-3 sm:grid-cols-2">
                    <Field label={S.model}>
                      <Input value={model} onChange={(e) => setModel(e.target.value)} placeholder={S.modelPlaceholder} className="font-mono text-xs" />
                    </Field>
                    <Field label={S.mode}>
                      <SelectField<SessionMode>
                        aria-label={S.mode}
                        value={effectiveMode}
                        disabled={modeOptions.length === 1}
                        data-session-mode=""
                        onChange={(v) => setMode(v)}
                        options={modeOptions.map((m) => ({
                          value: m,
                          label: m === '' ? S.toolDefault : S.modes[m],
                        }))}
                        className="w-full"
                      />
                    </Field>
                  </div>
                  <Field label={S.handoff}>
                    <Input value={handoffCode} onChange={(e) => setHandoffCode(e.target.value)} placeholder={S.handoffPlaceholder} className="font-mono text-xs" />
                  </Field>
                  <Checkbox checked={worktree} onChange={setWorktree} hint={S.worktreeHint}>
                    {S.worktree}
                  </Checkbox>
                </div>
              )}
            </div>
          )}
        </div>

        {/* 底部操作栏 */}
        <div className="flex shrink-0 items-center justify-end gap-2 border-t border-line bg-surface px-5 py-3">
          <Button onClick={onClose}>{t.common.cancel}</Button>
          {!isManualOnly && (
            <Button variant="primary" loading={busy} disabled={!canSubmit} onClick={submit} data-new-session-submit="">
              {busy ? S.submitting : S.submit}
            </Button>
          )}
        </div>
      </div>
    </Panel>
  )
}
