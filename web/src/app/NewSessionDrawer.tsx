import { useEffect, useMemo, useState } from 'react'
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
  effectiveMaxConcurrent,
  manualStartCommand,
  resolvePmDevice,
  toolLabel,
  type AutoTool,
} from '../lib/autoSession'
import { copyText, cx } from '../lib/util'
import { Badge, Button, Checkbox, Field, Input, Segmented, Textarea } from '../ui/base'
import { Panel } from '../ui/overlay'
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

const MODE_OPTIONS = ['auto', 'accept_edits', 'plan', 'default'] as const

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
  const [tool, setTool] = useState<AutoTool>('agy')
  // '' 表示自动选择（严格按 D-11072 #2 只选主调度所在设备）
  const [deviceId, setDeviceId] = useState('')
  const [cwd, setCwd] = useState('')
  const [editingCwd, setEditingCwd] = useState(false)
  const [task, setTask] = useState('')
  const [moreOpen, setMoreOpen] = useState(false)
  const [model, setModel] = useState('')
  const [mode, setMode] = useState<'' | 'auto' | 'accept_edits' | 'plan' | 'default'>('auto')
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
    setTool(preset?.tool ?? 'agy')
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
  const targetReadiness = targetDevice ? checkDeviceToolReady(targetDevice, tool) : null

  const deviceKnownPaths = useMemo(() => {
    if (!targetDevice) return []
    return projectPaths.filter((p) => p.device_id === targetDevice.id)
  }, [projectPaths, targetDevice])

  const defaultKnownPath = useMemo(() => {
    return deviceKnownPaths.find((p) => p.is_default && !p.is_worktree) ?? deviceKnownPaths.find((p) => !p.is_worktree) ?? deviceKnownPaths[0]
  }, [deviceKnownPaths])

  // 切换项目或设备时，若无已知目录且设备在线支持探测，自动探测一次候选目录（只读）。
  const probeKey = projectId && targetDevice ? `${projectId}:${targetDevice.id}` : ''
  useEffect(() => {
    if (!open || !probeKey || !projectId || !targetDevice) return
    if (tool === 'claude' || project?.disable_auto_start) return
    if (defaultKnownPath) {
      setCwd(defaultKnownPath.path)
      setEditingCwd(false)
      return
    }
    setCwd('')
    if (!targetDevice.online || !targetDevice.supports_auto_session) return
    if (probeState?.key === probeKey) return
    let cancelled = false
    void wrapProbe(async () => {
      const res = await probeProjectDir(projectId, targetDevice.id)
      if (cancelled || !res) return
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
  }, [open, probeKey, projectId, targetDevice, defaultKnownPath, tool, project?.disable_auto_start])

  const runProbe = () =>
    wrapProbe(async () => {
      if (!projectId || !targetDevice) return
      const res = await probeProjectDir(projectId, targetDevice.id)
      if (!res) return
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
      const ok = await saveProjectPath(projectId, { device_id: targetDevice.id, path: p, is_default: true })
      if (ok) {
        setCwd(p)
        setEditingCwd(false)
        setProbeState(null)
        toast.success(t.projects.pathManage.saved)
      }
    })

  const isManualOnly = tool === 'claude' || !!project?.disable_auto_start
  const effectiveCwd = cwd.trim() || defaultKnownPath?.path || ''
  const targetLimit = targetDevice ? effectiveMaxConcurrent(targetDevice.tool_config) : 3
  const overLimit = !!targetDevice && targetDevice.active_auto_sessions >= targetLimit

  const canSubmit =
    !isManualOnly &&
    !!targetDevice &&
    !!targetReadiness?.ready &&
    (!!effectiveCwd || !!defaultKnownPath)

  const manualCmd = manualStartCommand(tool, role, project?.name ?? '', task)

  const submit = () =>
    wrap(async () => {
      if (!canSubmit) return
      const res = await startSession({
        project_id: projectId || undefined,
        role: role || undefined,
        tool,
        device: deviceId || undefined,
        cwd: effectiveCwd || undefined,
        worktree,
        model: model.trim() || undefined,
        mode: mode || undefined,
        task: task.trim() || undefined,
        handoff_code: handoffCode.trim() || undefined,
        wait: false,
      })
      if (!res) return
      if (res.status === 'pending_approval') {
        toast(S.pendingToast(res.decision_code || ''))
        onClose()
        return
      }
      toast.success(S.startedToast(res.device_name || targetDevice?.name || ''))
      onClose()
      if (res.session_key) openSession(res.session_key)
    })

  const currentProbe = probeState?.key === probeKey ? probeState : null

  return (
    <Panel open={open} onClose={onClose} title={S.title} wide>
      <div className="flex min-h-0 flex-1 flex-col" data-new-session-drawer="">
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {/* 项目与身份 */}
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={S.project}>
              <select
                value={projectId}
                onChange={(e) => {
                  setProjectId(e.target.value)
                  setCwd('')
                  setProbeState(null)
                }}
                className="h-9 w-full rounded-lg border border-line bg-surface px-2.5 text-sm text-fg outline-none focus:border-accent"
                data-new-session-project=""
              >
                <option value="">{S.noProject}</option>
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            </Field>
            <Field label={S.role}>
              <select
                value={role}
                onChange={(e) => onRoleChange(e.target.value)}
                className="h-9 w-full rounded-lg border border-line bg-surface px-2.5 text-sm text-fg outline-none focus:border-accent"
                data-new-session-role=""
              >
                {ROLE_OPTIONS.map((r) => (
                  <option key={r.value} value={r.value}>
                    {r.label()}
                  </option>
                ))}
              </select>
            </Field>
          </div>

          {/* 工具 */}
          <Field label={S.tool}>
            <Segmented<AutoTool>
              value={tool}
              onChange={(v) => setTool(v)}
              options={AUTO_TOOLS.map((k) => ({ value: k, label: toolLabel(k) }))}
            />
          </Field>

          {project?.disable_auto_start && (
            <div className="flex items-start gap-2 rounded-xl border border-wait/30 bg-wait-soft/60 px-3 py-2.5 text-xs leading-relaxed text-fg-2" data-new-session-proj-disabled="">
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-wait" />
              <span>{S.projectDisabled}</span>
            </div>
          )}

          {tool === 'codex' && !project?.disable_auto_start && (
            <div className="rounded-xl border border-line bg-sunken/50 px-3 py-2 text-xs leading-relaxed text-fg-2">
              {S.codexNotice}
            </div>
          )}

          {/* 设备选择（仅自动开启模式需要） */}
          {!isManualOnly && (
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
                  const pmReady = pmDev ? checkDeviceToolReady(pmDev, tool) : null
                  const ok = !!pmReady?.ready
                  return (
                    <button
                      type="button"
                      onClick={() => setDeviceId('')}
                      className={cx(
                        'flex w-full items-center gap-2.5 rounded-xl border px-3 py-2 text-left text-sm transition',
                        selected ? 'border-accent bg-accent-soft/50' : 'border-line bg-surface hover:border-line-strong',
                        !ok && 'opacity-75',
                      )}
                      data-new-session-device="auto"
                    >
                      <Monitor className="size-4 shrink-0 text-fg-3" />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-medium text-fg">
                          {pmDev ? S.autoDeviceHit(pmDev.name) : S.autoDevice}
                        </span>
                        {!ok && (
                          <span className="block text-xs text-wait">
                            {pmResolved.reason || pmReady?.reason}
                          </span>
                        )}
                      </span>
                      {ok && pmDev && (
                        <Badge tone="run">
                          {pmDev.active_auto_sessions} / {effectiveMaxConcurrent(pmDev.tool_config)}
                        </Badge>
                      )}
                    </button>
                  )
                })()}

                {/* 具体设备列表：可用可选，不可用灰显写明原因 */}
                {devices.map((d) => {
                  const st = checkDeviceToolReady(d, tool)
                  const selected = deviceId === d.id
                  const limit = effectiveMaxConcurrent(d.tool_config)
                  return (
                    <button
                      key={d.id}
                      type="button"
                      disabled={!st.ready}
                      onClick={() => setDeviceId(d.id)}
                      className={cx(
                        'flex w-full items-center gap-2.5 rounded-xl border px-3 py-2 text-left text-sm transition',
                        selected ? 'border-accent bg-accent-soft/50' : 'border-line bg-surface',
                        st.ready ? 'hover:border-line-strong' : 'cursor-not-allowed bg-sunken/40 opacity-60',
                      )}
                      data-new-session-device={d.id}
                    >
                      <span className={cx('size-2 shrink-0 rounded-full', d.online ? 'bg-run' : 'bg-fg-3/50')} />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-medium text-fg">{d.name}</span>
                        <span className="block truncate text-xs text-fg-3">
                          {st.ready ? [d.platform, d.hostname].filter(Boolean).join(t.common.sep) : st.reason}
                        </span>
                      </span>
                      {st.ready ? (
                        <Badge tone={d.active_auto_sessions >= limit ? 'wait' : 'neutral'}>
                          {d.active_auto_sessions} / {limit}
                        </Badge>
                      ) : (
                        <Badge tone="neutral">{st.reason}</Badge>
                      )}
                    </button>
                  )
                })}
              </div>
            </Field>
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
                      onChange={(e) => setCwd(e.target.value)}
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

          {/* 任务说明 */}
          <Field label={S.task}>
            <Textarea
              value={task}
              onChange={(e) => setTask(e.target.value)}
              placeholder={S.taskPlaceholder}
              minRows={3}
              data-new-session-task=""
            />
          </Field>

          {/* 手动开启命令卡片（Claude Code 或项目禁止自动开启） */}
          {isManualOnly && (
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
                      <select
                        value={mode}
                        onChange={(e) => setMode(e.target.value as '' | 'auto' | 'accept_edits' | 'plan' | 'default')}
                        className="h-9 w-full rounded-lg border border-line bg-surface px-2.5 text-sm text-fg outline-none focus:border-accent"
                      >
                        {MODE_OPTIONS.map((m) => (
                          <option key={m} value={m}>
                            {S.modes[m]}
                          </option>
                        ))}
                      </select>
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
