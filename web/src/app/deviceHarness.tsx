// 按设备配置 Harness：「设置 → 设备」与「设置 → Harness」共用的组件。
// 能否开启、原因、启动方式一律读 Hub 算好的 device.harness / device.rex，这里只负责显示和发 PATCH。
import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { CheckCircle2, ChevronDown, Copy, ExternalLink, Loader2, Monitor, RefreshCw, ShieldAlert, TerminalSquare, XCircle } from 'lucide-react'
import { toast } from 'sonner'
import type { Device } from '../api/client'
import { useDevices } from '../api/queries'
import { t } from '../i18n'
import {
  authActions,
  deviceHarness,
  formatCodexTokenLimit,
  nextStep,
  parseCodexAutoCompactLimit,
  rexView,
  toolLabel,
  toolShownByDefault,
  type AutoTool,
  type DeviceToolPatch,
  type HarnessStatus,
  type RexAction,
} from '../lib/autoSession'
import { copyText, cx, relTime, useNow } from '../lib/util'
import { Badge, Button, Checkbox, Input, Switch } from '../ui/base'
import { Modal } from '../ui/overlay'
import { useActions, useBusy } from './actions'

const T = () => t.settings.devices.tools
const R = () => t.settings.devices.rex

// 设备版本过旧（不支持工具检测与自动开启）
export function deviceOldAuto(d: Device): boolean {
  return (d.online || !!d.last_seen) && !d.supports_auto_session
}

export function rexStateText(d: Device): string {
  const v = rexView(d)
  return R().state[v.state] ?? R().state.unknown
}

// 不能开启时的短说法（按原因代码取 zh.ts）；Hub 给了未知代码时用 Hub 的原文
export function blockText(d: Device, h: HarnessStatus): string {
  if (h.ready) return T().ready
  if (h.block === 'unsupported_tool' && h.reason) return h.reason
  if (h.block === 'version') return T().lowVersion(h.version ?? '', h.min_version ?? '')
  if (h.block === 'rex_not_ready') return `${T().block.rex_not_ready}（${rexStateText(d)}）`
  return T().block[h.block ?? ''] ?? h.reason ?? T().block.not_probed
}

export function harnessTone(h: HarnessStatus): 'run' | 'neutral' | 'wait' | 'danger' {
  if (h.ready) return 'run'
  switch (h.block) {
    case 'offline':
    case 'revoked':
    case 'old_daemon':
    case 'disabled':
    case 'not_installed':
    case 'not_probed':
    case 'unsupported_tool':
      return 'neutral'
    case 'logged_out':
      return 'danger'
    default:
      return 'wait'
  }
}

export function HarnessBadge({ d, h }: { d: Device; h: HarnessStatus }) {
  return (
    <Badge tone={harnessTone(h)} className="max-w-[16rem] truncate">
      <span className="truncate" data-harness-state={h.ready ? 'ready' : h.block}>
        {blockText(d, h)}
      </span>
    </Badge>
  )
}

export function launchText(mode: string): string {
  if (mode === 'rex') return T().launchRex
  if (mode === 'exec') return T().launchExec
  return T().launchAcp
}

// 只改一项设置的 PATCH；成功后两个入口读到同一份设备对象
export function usePatchTool(d: Device) {
  const { patchDeviceTool } = useActions()
  const [busy, wrap] = useBusy()
  const patch = (body: DeviceToolPatch) =>
    wrap(async () => {
      const dev = await patchDeviceTool(d.id, body)
      if (dev) toast.success(T().saved)
      return dev
    })
  return [busy, patch] as const
}

// 「允许自动开启」开关：设备页和 Harness 页同一个
export function ToolAutoSwitch({ d, tool }: { d: Device; tool: AutoTool }) {
  const h = deviceHarness(d, tool)
  const [busy, patch] = usePatchTool(d)
  return (
    <label className="flex shrink-0 items-center gap-2 text-xs text-fg-2">
      <span>{T().autoLabel}</span>
      <Switch
        checked={!!h.auto_enabled}
        disabled={busy || d.revoked || deviceOldAuto(d)}
        aria-label={`${d.name} ${toolLabel(tool)} ${T().autoLabel}`}
        onChange={(v) => void patch({ tool, auto: v ? 'on' : 'off' })}
      />
    </label>
  )
}

// 「允许按申请压缩上下文」开关（仅 agy，默认关闭，与自动开启独立，R-904）
export function ToolAutoCompactSwitch({ d, tool }: { d: Device; tool: AutoTool }) {
  const h = deviceHarness(d, tool)
  const [busy, patch] = usePatchTool(d)
  if (tool !== 'agy') return null
  return (
    <label className="flex shrink-0 items-center gap-2 text-xs text-fg-2" data-tool-auto-compact={tool}>
      <span>{T().autoCompactLabel}</span>
      <Switch
        checked={!!h.auto_compact_enabled}
        disabled={busy || d.revoked || deviceOldAuto(d)}
        aria-label={`${d.name} ${toolLabel(tool)} ${T().autoCompactLabel}`}
        onChange={(v) => void patch({ tool, auto_compact: v ? 'on' : 'off' })}
      />
    </label>
  )
}

export function useProbe(d: Device) {
  const { probeDeviceTools } = useActions()
  const [probing, wrap] = useBusy()
  const probe = (silent = false) =>
    wrap(async () => {
      const res = await probeDeviceTools(d.id)
      if (res && !silent) toast.success(T().probed)
      return res
    })
  return [probing, probe] as const
}

export function ProbeButton({ d }: { d: Device }) {
  const [probing, probe] = useProbe(d)
  return (
    <Button
      size="sm"
      variant="ghost"
      icon={<RefreshCw className={cx('size-3.5', probing && 'animate-spin')} />}
      loading={probing}
      disabled={!d.online || deviceOldAuto(d) || d.revoked}
      onClick={() => void probe()}
      data-device-probe-tools=""
    >
      {probing ? T().probing : T().probe}
    </Button>
  )
}

// ---------- 工具行（设置 → 设备） ----------

function LaunchModePicker({ d, h }: { d: Device; h: HarnessStatus }) {
  const [busy, patch] = usePatchTool(d)
  const modes = (h.launch_modes ?? []).filter((m) => m === 'rex' || m === 'exec')
  const tool = h.tool as AutoTool
  if (modes.length < 2) {
    return (
      <div className="text-xs text-fg-2" data-tool-launch={h.launch_mode}>
        <span className="text-fg-3">{T().launch}：</span>
        {launchText(h.launch_mode)}
        {tool === 'claude' && <span className="ml-1.5 text-fg-3">{T().claudeLaunchHint}</span>}
      </div>
    )
  }
  const recommended = modes[0]
  return (
    <div className="space-y-1.5">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="text-fg-3">{T().launch}</span>
        <div role="radiogroup" aria-label={`${toolLabel(tool)} ${T().launch}`} className="inline-flex max-w-full flex-wrap gap-1 rounded-xl bg-sunken p-1" data-tool-launch-picker={tool}>
          {modes.map((m) => {
            const on = h.launch_mode === m
            return (
              <button
                key={m}
                type="button"
                role="radio"
                aria-checked={on}
                disabled={busy || d.revoked || deviceOldAuto(d)}
                onClick={() => !on && void patch({ tool, launch_mode: m as 'rex' | 'exec' })}
                className={cx(
                  'flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-[12.5px] font-medium transition disabled:opacity-60',
                  on ? 'bg-surface text-fg shadow-xs' : 'text-fg-3 hover:text-fg-2',
                )}
                data-launch-option={m}
              >
                <span className={cx('size-2.5 rounded-full border', on ? 'border-accent bg-accent' : 'border-line-strong')} />
                {launchText(m)}
                {m === recommended && <Badge tone="accent">{T().recommended}</Badge>}
              </button>
            )
          })}
        </div>
      </div>
      {!h.launch_mode_set ? (
        <p className="text-xs leading-relaxed text-fg-3" data-launch-unset="">
          {T().codexUnsetHint}
        </p>
      ) : h.launch_mode === 'exec' ? (
        <p className="text-xs leading-relaxed text-fg-3">{T().codexExecHint}</p>
      ) : null}
    </div>
  )
}

function AuthLine({ d, h }: { d: Device; h: HarnessStatus }) {
  const [busy, patch] = usePatchTool(d)
  const tool = h.tool as AutoTool
  const acts = authActions(h)
  const text = h.auth_state === 'logged_in' ? T().authLoggedIn : h.auth_state === 'logged_out' ? T().authLoggedOut : T().authUnknown
  const tone = h.auth_state === 'logged_in' ? 'run' : h.auth_state === 'logged_out' ? 'danger' : 'wait'
  const off = busy || d.revoked || deviceOldAuto(d)
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs" data-tool-auth={tool}>
      <Badge tone={tone}>{text}</Badge>
      <span className="text-fg-3" data-auth-source={h.auth_source}>
        {h.auth_source === 'manual' ? T().authManual : T().authAuto}
      </span>
      {h.auth_note && h.auth_source === 'auto' && h.auth_note !== text && <span className="text-fg-3">{h.auth_note}</span>}
      {h.manual_ignored && <span className="text-wait">{T().manualIgnored}</span>}
      <span className="flex flex-wrap items-center gap-1">
        {acts.markIn && (
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" disabled={off} onClick={() => void patch({ tool, manual_auth: 'logged_in' })} data-auth-mark="in">
            {T().markIn}
          </Button>
        )}
        {acts.markOut && (
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" disabled={off} onClick={() => void patch({ tool, manual_auth: 'logged_out' })} data-auth-mark="out">
            {T().markOut}
          </Button>
        )}
        {acts.restore && (
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" disabled={off} onClick={() => void patch({ tool, manual_auth: 'auto' })} data-auth-mark="auto">
            {T().markAuto}
          </Button>
        )}
      </span>
    </div>
  )
}

function stepHint(h: HarnessStatus): string {
  const name = toolLabel(h.tool)
  const S = T().step
  switch (h.block) {
    case 'old_daemon':
      return S.old_daemon
    case 'not_installed':
      return S.not_installed(name)
    case 'version':
      return S.version(name)
    case 'logged_out':
      return S.logged_out(name)
    case 'auth_unknown':
      return S.auth_unknown
    case 'not_probed':
      return S.not_probed
    case 'quota':
      return S.quota
    default:
      return ''
  }
}

function NextStepLine({ d, h, onGoRex }: { d: Device; h: HarnessStatus; onGoRex?: () => void }) {
  const [probing, probe] = useProbe(d)
  const [busy, patch] = usePatchTool(d)
  if (h.ready) return null
  const step = nextStep(h)
  const hint = stepHint(h)
  const canProbe = d.online && !d.revoked && !deviceOldAuto(d)
  // 未允许自动开启：开关就在本行，不另放按钮
  if (step === 'enable') return null
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs" data-tool-next={step}>
      {hint && <span className="text-fg-3">{hint}</span>}
      {step === 'rex' && onGoRex && (
        <Button size="sm" variant="soft" className="h-7 px-2 text-xs" icon={<TerminalSquare className="size-3.5" />} onClick={onGoRex} data-tool-go-rex="">
          {T().goRex}
        </Button>
      )}
      {(step === 'probe' || step === 'probe_mark') && canProbe && (
        <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" loading={probing} icon={<RefreshCw className="size-3.5" />} onClick={() => void probe()}>
          {T().probe}
        </Button>
      )}
      {step === 'probe_mark' && authActions(h).markIn && (
        <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" disabled={busy || deviceOldAuto(d)} onClick={() => void patch({ tool: h.tool as AutoTool, manual_auth: 'logged_in' })}>
          {T().markIn}
        </Button>
      )}
    </div>
  )
}

function CodexFullAccessConfirm({ d, busy, onConfirm, onClose }: { d: Device; busy: boolean; onConfirm: () => void; onClose: () => void }) {
  const L = T()
  const rows: [string, string][] = [
    [L.codexFullAccessConfirmDevice, d.name],
    [L.codexFullAccessConfirmScope, L.codexFullAccessConfirmScopeVal],
    [L.codexFullAccessConfirmApply, L.codexFullAccessConfirmApplyVal],
    [L.codexFullAccessConfirmExclude, L.codexFullAccessConfirmExcludeVal],
  ]
  return (
    <Modal
      open
      onClose={onClose}
      title={L.codexFullAccessConfirmTitle}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button variant="danger" loading={busy} onClick={onConfirm} data-codex-full-access-confirm="">
            {L.codexFullAccessConfirmOk}
          </Button>
        </>
      }
    >
      <div className="space-y-3" data-codex-full-access-dialog="">
        <dl className="divide-y divide-line rounded-xl border border-line text-sm">
          {rows.map(([k, val]) => (
            <div key={k} className="flex flex-wrap gap-x-3 gap-y-0.5 px-3 py-2">
              <dt className="w-20 shrink-0 text-fg-3">{k}</dt>
              <dd className="min-w-0 flex-1 leading-relaxed font-medium text-fg">{val}</dd>
            </div>
          ))}
        </dl>
        <div className="flex items-start gap-2 rounded-xl border border-wait/30 bg-wait-soft/65 px-3 py-2.5 text-xs leading-relaxed text-fg-2">
          <ShieldAlert className="mt-0.5 size-4 shrink-0 text-wait" />
          <span>{L.codexFullAccessConfirmRisk}</span>
        </div>
      </div>
    </Modal>
  )
}

function CodexRexOptionsSection({ d, h }: { d: Device; h: HarnessStatus }) {
  const L = T()
  const [busy, patch] = usePatchTool(d)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const serverLimit = h.codex_auto_compact_token_limit ?? 0
  const [limitInput, setLimitInput] = useState(serverLimit > 0 ? String(serverLimit) : '')

  useEffect(() => {
    setLimitInput(serverLimit > 0 ? String(serverLimit) : '')
  }, [serverLimit])

  const disabled = busy || d.revoked || deviceOldAuto(d)
  const parsed = parseCodexAutoCompactLimit(limitInput)
  const dirty = parsed.ok && parsed.value !== serverLimit
  const rexMode = h.launch_mode === 'rex'

  const toggleFullAccess = (next: boolean) => {
    if (next) {
      setConfirmOpen(true)
      return
    }
    void patch({ tool: 'codex', codex_full_access: 'off' })
  }

  const confirmFullAccess = () => {
    void patch({ tool: 'codex', codex_full_access: 'on' }).then((dev) => {
      if (dev) setConfirmOpen(false)
    })
  }

  const saveLimit = () => {
    if (!parsed.ok || !dirty || disabled) return
    void patch({ tool: 'codex', codex_auto_compact_token_limit: limitInput.trim() })
  }

  const limitErr = !parsed.ok
    ? parsed.code === 'fraction'
      ? L.codexAutoCompactErrFraction
      : parsed.code === 'range'
        ? L.codexAutoCompactErrRange
        : L.codexAutoCompactErrFormat
    : ''

  return (
    <div className="space-y-2.5 border-t border-line/70 pt-2.5" data-device-codex-options={d.id}>
      {/* 默认完整访问 */}
      <div className="space-y-1.5" data-tool-codex-full-access="">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span className="text-xs font-medium text-fg-2">{L.codexFullAccessLabel}</span>
            {h.codex_full_access && (
              <Badge tone="wait">
                <span className="inline-flex items-center gap-1">
                  <ShieldAlert className="size-3 shrink-0" />
                  <span>{L.codexFullAccessOnTag}</span>
                </span>
              </Badge>
            )}
          </div>
          <Switch
            checked={!!h.codex_full_access}
            disabled={disabled}
            aria-label={`${d.name} ${toolLabel('codex')} ${L.codexFullAccessLabel}`}
            onChange={toggleFullAccess}
          />
        </div>
        {h.codex_full_access ? (
          <p className="rounded-lg border border-wait/25 bg-wait-soft/55 px-2.5 py-1.5 text-xs leading-relaxed text-fg-2" data-codex-full-access-active="">
            {L.codexFullAccessActiveNote}
          </p>
        ) : (
          <p className="text-xs leading-relaxed text-fg-3">{L.codexFullAccessHint}</p>
        )}
        {!rexMode && (
          <p className="text-xs leading-relaxed text-fg-3" data-codex-rex-only-hint="">
            {L.codexFullAccessRexOnlyHint}
          </p>
        )}
        {!h.codex_full_access_supported && h.codex_full_access_reason && (
          <p className="text-xs leading-relaxed text-wait" data-codex-full-access-reason="">
            {L.codexFullAccessUnsupported(h.codex_full_access_reason)}
          </p>
        )}
      </div>

      {/* 自动压缩阈值 */}
      <div className="space-y-1.5 border-t border-line/60 pt-2.5" data-tool-codex-auto-compact="">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span className="text-xs font-medium text-fg-2">{L.codexAutoCompactLabel}</span>
            {serverLimit > 0 && (
              <Badge tone="neutral" mono>
                <span data-codex-compact-badge="">{formatCodexTokenLimit(serverLimit)} token</span>
              </Badge>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="w-36 sm:w-40">
              <Input
                value={limitInput}
                disabled={disabled}
                placeholder={L.codexAutoCompactPlaceholder}
                aria-label={`${d.name} ${toolLabel('codex')} ${L.codexAutoCompactLabel}`}
                onChange={(e) => setLimitInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    saveLimit()
                  }
                }}
                className="h-8 font-mono text-xs tabular"
                data-codex-compact-input=""
              />
            </div>
            <Button
              size="sm"
              variant="primary"
              loading={busy}
              disabled={!dirty || !parsed.ok || disabled}
              onClick={saveLimit}
              data-codex-compact-save=""
            >
              {t.common.save}
            </Button>
          </div>
        </div>
        {limitErr ? (
          <p className="text-xs leading-relaxed text-danger" data-codex-compact-error="">
            {limitErr}
          </p>
        ) : parsed.ok && parsed.value > 0 ? (
          <p className="text-xs leading-relaxed text-fg-2" data-codex-compact-preview="">
            {parsed.value === serverLimit
              ? L.codexAutoCompactCurrent(formatCodexTokenLimit(parsed.value))
              : L.codexAutoCompactPreview(formatCodexTokenLimit(parsed.value))}
          </p>
        ) : (
          <p className="text-xs leading-relaxed text-fg-3">{L.codexAutoCompactHint}</p>
        )}
        {!h.codex_auto_compact_supported && h.codex_auto_compact_reason && (
          <p className="text-xs leading-relaxed text-wait" data-codex-compact-reason="">
            {L.codexAutoCompactUnsupported(h.codex_auto_compact_reason)}
          </p>
        )}
      </div>

      {confirmOpen && (
        <CodexFullAccessConfirm d={d} busy={busy} onConfirm={confirmFullAccess} onClose={() => setConfirmOpen(false)} />
      )}
    </div>
  )
}

export function DeviceToolRow({ d, tool, onGoRex }: { d: Device; tool: AutoTool; onGoRex?: () => void }) {
  const h = deviceHarness(d, tool)
  const installedKnown = h.probed
  return (
    <div className="space-y-2 rounded-xl border border-line bg-surface px-3.5 py-2.5" data-device-tool-row={tool}>
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
          <span className="text-[13px] font-medium text-fg">{toolLabel(tool)}</span>
          {installedKnown && !h.installed ? (
            <Badge tone="neutral">{T().notInstalled}</Badge>
          ) : installedKnown && h.version ? (
            <Badge tone={h.version_ok ? 'neutral' : 'danger'} mono>
              {h.version_ok ? h.version : T().lowVersion(h.version, h.min_version ?? '')}
            </Badge>
          ) : !installedKnown ? (
            <Badge tone="neutral">{T().notChecked}</Badge>
          ) : null}
          {/* 原因与左侧安装 / 检测标签相同时不重复显示 */}
          {h.block !== 'not_installed' && h.block !== 'not_probed' && <HarnessBadge d={d} h={h} />}
        </div>
        <ToolAutoSwitch d={d} tool={tool} />
      </div>
      {(!installedKnown || h.installed) && <AuthLine d={d} h={h} />}
      <LaunchModePicker d={d} h={h} />
      {tool === 'codex' && <CodexRexOptionsSection d={d} h={h} />}
      {tool === 'agy' && (
        <div className="space-y-1 border-t border-line/70 pt-2" data-device-auto-compact={d.id}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <ToolAutoCompactSwitch d={d} tool={tool} />
            {!h.auto_compact_supported && h.auto_compact_reason && (
              <span className="text-xs text-wait" data-auto-compact-reason="">
                {T().autoCompactUnsupported(h.auto_compact_reason)}
              </span>
            )}
          </div>
          <p className="text-xs leading-relaxed text-fg-3">{T().autoCompactHint}</p>
        </div>
      )}
      <NextStepLine d={d} h={h} onGoRex={onGoRex} />
    </div>
  )
}

// ---------- Rex（每台设备一处） ----------

const ACTIVE_PHASES = new Set(['queued', 'downloading', 'verifying', 'installing', 'starting'])

function CopyCmd({ cmd }: { cmd: string }) {
  return (
    <div className="flex items-start gap-1.5">
      <code className="min-w-0 flex-1 rounded-md bg-surface px-2 py-1.5 font-mono text-[12px] break-all whitespace-pre-wrap text-fg">{cmd}</code>
      <Button size="icon-sm" variant="ghost" aria-label={t.common.copy} onClick={async () => void ((await copyText(cmd)) && toast.success(t.common.copied))}>
        <Copy className="size-3.5" />
      </Button>
    </div>
  )
}

function RexConfirm({ d, action, onClose }: { d: Device; action: RexAction; onClose: () => void }) {
  const { rexDevice } = useActions()
  const [busy, wrap] = useBusy()
  const [persist, setPersist] = useState(true)
  const v = rexView(d)
  const L = R()
  const install = action === 'install'
  const submit = () =>
    wrap(async () => {
      const dev = await rexDevice(d.id, { action, persist })
      if (dev) {
        toast.success(L.started)
        onClose()
      }
    })
  const rows: [string, string][] = [[L.device, d.name]]
  if (install) {
    rows.push([L.channel, L.channelStable])
    rows.push([L.location, v.windows ? L.locationWindows : L.locationUnix])
  }
  rows.push([L.permission, L.permissionUser])
  return (
    <Modal
      open
      onClose={onClose}
      title={install ? L.confirmInstallTitle(d.name) : L.confirmStartTitle(d.name)}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button variant="primary" loading={busy} onClick={submit} data-rex-confirm={action}>
            {install ? L.install : L.start}
          </Button>
        </>
      }
    >
      <div className="space-y-3" data-rex-dialog={action}>
        <dl className="divide-y divide-line rounded-xl border border-line text-sm">
          {rows.map(([k, val]) => (
            <div key={k} className="flex flex-wrap gap-x-3 gap-y-0.5 px-3 py-2">
              <dt className="w-20 shrink-0 text-fg-3">{k}</dt>
              <dd className="min-w-0 flex-1 font-medium break-all text-fg">{val}</dd>
            </div>
          ))}
        </dl>
        <Checkbox checked={persist} onChange={setPersist} hint={L.persistHint}>
          {L.persist}
        </Checkbox>
        <p className="text-xs leading-relaxed text-fg-3">{L.installNote}</p>
        {v.windows && <p className="text-xs leading-relaxed text-fg-3">{L.windowsNote}</p>}
      </div>
    </Modal>
  )
}

export function rexAnchorId(deviceId: string) {
  return `rex-${deviceId}`
}

export function RexPanel({ d }: { d: Device }) {
  const now = useNow()
  const v = rexView(d)
  const L = R()
  const [confirm, setConfirm] = useState<RexAction | null>(null)
  const [, probe] = useProbe(d)
  const rex = d.rex
  const inst = v.install

  // 本页看着安装走到「已完成」时重新检测一次，刷新工具状态
  const seen = useRef<{ id: string; phase: string } | null>(null)
  useEffect(() => {
    if (!inst) return
    const prev = seen.current
    seen.current = { id: inst.req_id, phase: inst.phase }
    if (prev && prev.id === inst.req_id && ACTIVE_PHASES.has(prev.phase) && inst.phase === 'done') void probe(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [inst?.req_id, inst?.phase])

  const stateTone = v.ready ? 'run' : v.busy ? 'accent' : v.state === 'unknown' ? 'neutral' : 'wait'
  const actionLabel = v.result === 'failed' || v.result === 'partial' ? L.retry : v.action === 'install' ? L.install : L.start

  return (
    <div id={rexAnchorId(d.id)} className="space-y-2 rounded-xl border border-line bg-surface px-3.5 py-3 scroll-mt-20" data-device-rex={d.id} data-rex-state={v.state}>
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
          <TerminalSquare className="size-4 text-fg-3" />
          <span className="text-[13px] font-medium text-fg">{L.title}</span>
          <Badge tone={stateTone}>{L.state[v.state] ?? L.state.unknown}</Badge>
          {rex?.version && (
            <Badge tone="neutral" mono>
              {rex.version}
            </Badge>
          )}
          {rex?.persistent && <Badge tone="neutral">{L.persistent}</Badge>}
          {rex?.checked_at && <span className="text-xs text-fg-3">{T().checkedAt(relTime(rex.checked_at, now))}</span>}
        </div>
        {v.action && (
          <Button
            size="sm"
            variant={v.ready ? 'secondary' : 'primary'}
            disabled={!!v.disabled}
            loading={v.busy}
            onClick={() => setConfirm(v.action)}
            data-rex-action={v.action}
          >
            {actionLabel}
          </Button>
        )}
      </div>
      <p className="text-xs leading-relaxed text-fg-3">{v.needed && !v.ready ? L.neededHint : L.hint}</p>
      {rex?.note && !v.ready && <p className="text-xs leading-relaxed text-wait">{rex.note}</p>}
      {v.action && v.disabled && v.disabled !== 'busy' && (
        <p className="text-xs leading-relaxed text-fg-3" data-rex-disabled={v.disabled}>
          {L.disabled[v.disabled]}
        </p>
      )}
      {inst && (
        <div className="space-y-1.5 rounded-lg bg-sunken/50 px-3 py-2 text-xs" data-rex-phase={inst.phase}>
          <div className="flex items-center gap-1.5">
            {v.busy ? (
              <Loader2 className="size-3.5 animate-spin text-accent" />
            ) : inst.phase === 'done' ? (
              <CheckCircle2 className="size-3.5 text-run" />
            ) : (
              <XCircle className={cx('size-3.5', inst.phase === 'failed' ? 'text-danger' : 'text-wait')} />
            )}
            <span className="font-medium text-fg">
              {inst.phase === 'done' ? (inst.action === 'start_server' ? L.doneStart : L.doneInstall(inst.version ?? '')) : L.phase[inst.phase]}
            </span>
            <span className="text-fg-3">{relTime(inst.updated_at, now)}</span>
          </div>
          {inst.message && <div className="leading-relaxed text-fg-2">{inst.message}</div>}
          {(inst.phase === 'partial' || inst.phase === 'failed') && (inst.commands?.length || inst.doc_url) ? (
            <div className="space-y-1.5" data-rex-manual="">
              <div className="text-fg-3">{inst.phase === 'partial' ? L.partialHint : L.failedHint}</div>
              {(inst.commands ?? []).map((c) => (
                <CopyCmd key={c} cmd={c} />
              ))}
              {inst.doc_url && (
                <a href={inst.doc_url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-accent hover:underline">
                  {L.doc}
                  <ExternalLink className="size-3" />
                </a>
              )}
            </div>
          ) : null}
        </div>
      )}
      {confirm && <RexConfirm d={d} action={confirm} onClose={() => setConfirm(null)} />}
    </div>
  )
}

// ---------- 「设置 → Harness」工具卡里的设备列表 ----------

export function deviceSettingsHref(id: string) {
  return `/settings?tab=devices&device=${encodeURIComponent(id)}`
}

export function HarnessDeviceList({ tool }: { tool: AutoTool }) {
  const q = useDevices()
  const [all, setAll] = useState(false)
  const L = t.settings.devices.harnessDevices
  const devices = (q.data ?? []).filter((d) => !d.revoked)
  if (!devices.length) return null
  const shown = devices.filter((d) => toolShownByDefault(deviceHarness(d, tool)))
  const hidden = devices.length - shown.length
  const list = all ? devices : shown
  return (
    <div className="space-y-2 border-t border-line pt-4" data-harness-devices={tool}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs font-semibold text-fg-2">{L.title}</span>
        {hidden > 0 && (
          <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={() => setAll((v) => !v)} aria-expanded={all} data-harness-devices-all="">
            {all ? L.showLess : L.showAll(devices.length)}
            <ChevronDown className={cx('size-3.5 transition-transform', all && 'rotate-180')} />
          </Button>
        )}
      </div>
      {!list.length ? (
        <p className="text-xs text-fg-3">{L.empty}</p>
      ) : (
        <div className="divide-y divide-line rounded-xl border border-line">
          {list.map((d) => {
            const h = deviceHarness(d, tool)
            return (
              <div key={d.id} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-3 py-2" data-harness-device-row={d.id}>
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  <span className="relative flex size-6 shrink-0 items-center justify-center rounded-md bg-sunken text-fg-3">
                    <Monitor className="size-3.5" />
                    <span className={cx('absolute -right-0.5 -bottom-0.5 size-2 rounded-full border border-surface', d.online ? 'bg-run' : 'bg-fg-3/50')} />
                  </span>
                  <span className="truncate text-[13px] font-medium text-fg">{d.name}</span>
                  <HarnessBadge d={d} h={h} />
                </div>
                <div className="flex flex-wrap shrink-0 items-center gap-3">
                  <ToolAutoSwitch d={d} tool={tool} />
                  {tool === 'agy' && <ToolAutoCompactSwitch d={d} tool={tool} />}
                  <Link to={deviceSettingsHref(d.id)} className="text-xs text-accent hover:underline" data-harness-device-open={d.id}>
                    {L.open}
                  </Link>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
