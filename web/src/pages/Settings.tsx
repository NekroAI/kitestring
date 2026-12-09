import { useEffect, useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowUpCircle, Bell, BellRing, CheckCircle2, ChevronDown, ChevronRight, Cpu, ExternalLink, FileText, FolderGit2, Globe, HardDrive, History, Info, KeyRound, LogOut, MessageSquareText, Monitor, MonitorSmartphone, Moon, Palette, Pencil, Plus, RefreshCw, RotateCcw, ScrollText, Send, Smartphone, Sparkles, Sun, SunMoon, Tag, Trash2, User, XCircle, type LucideIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Schemas, type Device, type DeviceToolConfig, type NotifyConfig, type SettingsView, type Workspace } from '../api/client'
import { qk, useConnected, useDevices, useProjects, usePush, useSettings, useStreamBuffered } from '../api/queries'
import { disablePush, enablePush, pushState, type PushState } from '../lib/push'
import { accelBoot, accelDownAt, useAccel } from '../lib/accel'
import { deviceAccelEnabled, summarizeDeviceAccel } from '../lib/accelcore'
import { passkeySupported, registerPasskey } from '../lib/passkey'
import { t } from '../i18n'
import { absTime, copyText, cx, relTime, useNow } from '../lib/util'
import { useTheme, type ThemePref } from '../lib/theme'
import { usePenOnly } from '../ui/annotate'
import { roleNameIn, useRoleLang, type RoleLang } from '../i18n/roles'
import { RoleTag } from '../ui/marks'
import { Badge, Blank, Button, Card, Empty, ErrorState, Field, Input, Segmented, Skeleton, Switch, Textarea, Tip } from '../ui/base'
import { Modal, useConfirm } from '../ui/overlay'
import { SettingsFrame, type SettingsCat } from '../ui/settingsFrame'
import { useActions, useBusy } from '../app/actions'
import { DeviceGuide } from '../app/deviceGuide'
import { PublicGuide, ShareGuide } from '../app/shareGuide'
import { discussOps, useOwnerName } from '../api/discuss'
import { DISCUSS_NAME_MAX, nameProblem } from '../lib/discuss'
import { HarnessSettings } from '../app/HarnessSettings'
import { canMaskText, secretInputProps } from '../lib/secrets'
import { fmtSize } from '../lib/files'
import { AUTO_TOOLS, checkDeviceToolReady, deviceToolInfo, effectiveMaxConcurrent, effectiveToolAuthState, effectiveToolAutoEnabled, MAX_MAX_CONCURRENT, MIN_MAX_CONCURRENT, toolLabel, type AutoTool } from '../lib/autoSession'

type Tab = 'devices' | 'harness' | 'notify' | 'prompts' | 'ai' | 'appearance' | 'access' | 'storage' | 'account'
const tabs: { id: Tab; icon: LucideIcon }[] = [
  { id: 'devices', icon: Monitor },
  { id: 'harness', icon: Cpu },
  { id: 'notify', icon: Bell },
  { id: 'prompts', icon: ScrollText },
  { id: 'ai', icon: Sparkles },
  { id: 'appearance', icon: Palette },
  { id: 'access', icon: Globe },
  { id: 'storage', icon: HardDrive },
  { id: 'account', icon: User },
]

function Row({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cx('flex items-center gap-3 px-4 py-3.5', className)}>{children}</div>
}

function Hint({ children }: { children: ReactNode }) {
  return (
    <Tip content={children}>
      <span className="inline-flex text-fg-3 hover:text-fg-2" aria-label={typeof children === 'string' ? children : undefined}>
        <Info className="size-3.5" />
      </span>
    </Tip>
  )
}

function Label({ children, hint }: { children: ReactNode; hint?: ReactNode }) {
  return (
    <span className="flex items-center gap-1.5">
      {children}
      {hint && <Hint>{hint}</Hint>}
    </span>
  )
}

function Group({ title, hint, children, action }: { title: ReactNode; hint?: ReactNode; children: ReactNode; action?: ReactNode }) {
  return (
    <section className="mb-8">
      <div className="mb-2.5 flex items-center gap-2">
        <h3 className="text-[13px] font-semibold text-fg-2">{title}</h3>
        {hint && <Hint>{hint}</Hint>}
        <span className="ml-auto">{action}</span>
      </div>
      {children}
    </section>
  )
}

// 保存设置：服务端接口要求整份提交，这里在当前值上合并修改。
function useSaveSettings() {
  const q = useSettings()
  const qc = useQueryClient()
  return async (patch: Partial<SettingsView> & { summary_api_key?: string }, okMsg: string | false = t.common.saved) => {
    const s = q.data
    if (!s) return false
    try {
      await unwrap(
        api.PUT('/api/settings', {
          body: {
            public_url: patch.public_url ?? s.public_url,
            accel_url: patch.accel_url,
            share_url: patch.share_url,
            accel_use: patch.accel_use,
            ai: patch.ai ?? s.ai,
            summary_base_url: patch.summary_base_url ?? s.summary_base_url,
            summary_model: patch.summary_model ?? s.summary_model,
            summary_api_key: patch.summary_api_key || undefined,
            notify_default: patch.notify_default ?? s.notify_default,
            upload_image_mb: patch.upload_image_mb ?? s.upload_image_mb,
            upload_video_mb: patch.upload_video_mb ?? s.upload_video_mb,
            upload_file_mb: patch.upload_file_mb ?? s.upload_file_mb,
            upload_prototype_mb: patch.upload_prototype_mb ?? s.upload_prototype_mb,
            upload_glb_mb: patch.upload_glb_mb ?? s.upload_glb_mb,
            dev_request_minutes: patch.dev_request_minutes ?? s.dev_request_minutes,
            compact_tokens: patch.compact_tokens ?? s.compact_tokens,
            wait_max_by_tool: patch.wait_max_by_tool ?? s.wait_max_by_tool,
            idle_offline_by_tool: patch.idle_offline_by_tool ?? s.idle_offline_by_tool,
          },
        }),
      )
      await qc.invalidateQueries({ queryKey: qk.settings })
      if (okMsg) toast.success(okMsg)
      return true
    } catch (e) {
      toast.error(errMsg(e, t.fail.save))
      return false
    }
  }
}

// ---------- 设备 ----------

function hhmm(iso?: string | null): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}`
}

function DeviceAccelLine({ d, enabled, now }: { d: Device; enabled: boolean; now: number }) {
  const A = t.settings.devices.accel
  const T = t.settings.account.accel
  let text: string
  let tone = 'text-fg-3'
  let dot = 'bg-fg-3/50'
  let err: string | undefined
  if (!enabled || d.accel?.state === 'off') {
    text = T.status.off
  } else if (!d.accel) {
    text = A.old
  } else if (d.accel.state === 'on') {
    text = T.status.on
    tone = 'text-run'
    dot = 'bg-run'
  } else if (d.accel.state === 'down') {
    const retryMs = d.accel.retry_at ? Date.parse(d.accel.retry_at) : 0
    const at = retryMs > now ? hhmm(d.accel.retry_at) : ''
    text = at ? T.downRetry(at) : T.status.down
    tone = 'text-wait'
    dot = 'bg-wait'
    err = d.accel.last_error || undefined
  } else {
    text = T.status.checking
  }
  return (
    <div className={cx('mt-1 flex items-center gap-1.5 text-xs', tone)} data-device-accel={d.accel?.state ?? (enabled ? 'old' : 'off')}>
      <span className={cx('size-1.5 shrink-0 rounded-full', dot)} />
      <span className="truncate">
        <span className="text-fg-3">{A.label}</span>
        {text}
      </span>
      {err && <Hint>{err}</Hint>}
    </div>
  )
}

type DeviceMainMode = 'follow' | 'custom'
type DeviceAccelMode = 'follow' | 'custom' | 'off'

// 单台设备的线路设置面板（R-554）：主地址与加速地址两项，老版本设备显示提示并禁用。
function DeviceRoutePanel({ d, globalAccelUrl, globalDeviceOn }: { d: Device; globalAccelUrl: string; globalDeviceOn: boolean }) {
  const R = t.settings.devices.route
  const qc = useQueryClient()
  const [busy, wrap] = useBusy()
  const oldUnsupported = (d.online || !!d.last_seen) && !d.supports_route

  const initMainMode: DeviceMainMode = d.route_config?.main_url ? 'custom' : 'follow'
  const initMainUrl = d.route_config?.main_url ?? ''
  const initAccelMode: DeviceAccelMode = d.route_config?.accel_mode ?? 'follow'
  const initAccelUrl = d.route_config?.accel_url ?? ''

  const [mainMode, setMainMode] = useState<DeviceMainMode>(initMainMode)
  const [mainUrl, setMainUrl] = useState(initMainUrl)
  const [accelMode, setAccelMode] = useState<DeviceAccelMode>(initAccelMode)
  const [accelUrl, setAccelUrl] = useState(initAccelUrl)

  useEffect(() => {
    setMainMode(initMainMode)
    setMainUrl(initMainUrl)
    setAccelMode(initAccelMode)
    setAccelUrl(initAccelUrl)
  }, [initMainMode, initMainUrl, initAccelMode, initAccelUrl])

  const nextMain = mainMode === 'custom' ? mainUrl.trim() : ''
  const nextAccel = accelMode === 'custom' ? accelUrl.trim() : ''
  const dirty = nextMain !== initMainUrl || accelMode !== initAccelMode || nextAccel !== initAccelUrl
  const retryFailed = !dirty && !!d.route_status?.main_error && mainMode === 'custom' && !!nextMain
  const invalid = (mainMode === 'custom' && !nextMain) || (accelMode === 'custom' && !nextAccel)
  const canSave = !oldUnsupported && !invalid && (dirty || retryFailed)

  const save = () =>
    wrap(async () => {
      try {
        await unwrap(
          api.PUT('/api/devices/{id}/route', {
            params: { path: { id: d.id } },
            body: {
              main_url: nextMain,
              accel_mode: accelMode,
              accel_url: nextAccel,
            },
          }),
        )
        await qc.invalidateQueries({ queryKey: qk.devices })
        toast.success(d.online ? R.saved : R.savedOffline)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })

  const globalDesc = !globalAccelUrl ? R.accelGlobalNone : globalDeviceOn ? R.accelGlobalVal(globalAccelUrl) : R.accelGlobalOff

  return (
    <div className="pt-4" data-device-route-panel={d.id}>
      <div className="mb-3 text-xs font-semibold text-fg-2">{R.routeTitle}</div>
      {oldUnsupported && (
        <div className="mb-3 rounded-lg border border-line bg-surface px-3 py-2 text-xs text-fg-2" data-device-route-old="">
          {R.oldUnsupported}
        </div>
      )}
      <div className={cx('space-y-4', oldUnsupported && 'pointer-events-none opacity-55')} aria-disabled={oldUnsupported || undefined}>
        <div className="space-y-2">
          <div className="text-xs font-medium text-fg-2">
            <Label hint={R.mainTip}>{R.mainLabel}</Label>
          </div>
          <Segmented<DeviceMainMode>
            value={mainMode}
            onChange={(v) => {
              if (!oldUnsupported) setMainMode(v)
            }}
            options={[
              { value: 'follow', label: R.mainFollow },
              { value: 'custom', label: R.mainCustom },
            ]}
          />
          {mainMode === 'custom' && (
            <Input
              value={mainUrl}
              disabled={oldUnsupported}
              onChange={(e) => setMainUrl(e.target.value)}
              placeholder={R.mainPlaceholder}
              className="font-mono"
              data-device-main-input=""
            />
          )}
          <div className="font-mono text-xs break-all text-fg-3" data-device-main-current="">
            {d.route_status?.hub_url ? R.mainCurrent(d.route_status.hub_url) : R.mainUnknown}
          </div>
          {d.route_status?.main_error && (
            <div className="rounded-lg bg-wait-soft px-3 py-2 text-xs text-wait" data-device-main-error="">
              {R.mainNotSwitched(d.route_status.main_error)}
            </div>
          )}
        </div>

        <div className="space-y-2">
          <div className="text-xs font-medium text-fg-2">
            <Label hint={R.accelTip}>{R.accelLabel}</Label>
          </div>
          <Segmented<DeviceAccelMode>
            value={accelMode}
            onChange={(v) => {
              if (!oldUnsupported) setAccelMode(v)
            }}
            options={[
              { value: 'follow', label: R.accelFollow },
              { value: 'custom', label: R.accelCustom },
              { value: 'off', label: R.accelOff },
            ]}
          />
          {accelMode === 'follow' && <div className="font-mono text-xs break-all text-fg-3">{globalDesc}</div>}
          {accelMode === 'custom' && (
            <Input
              value={accelUrl}
              disabled={oldUnsupported}
              onChange={(e) => setAccelUrl(e.target.value)}
              placeholder={R.accelPlaceholder}
              className="font-mono"
              data-device-accel-input=""
            />
          )}
        </div>

        <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
          {!oldUnsupported && !d.online && <span className="mr-auto text-xs text-fg-3">{R.offlineHint}</span>}
          <Button size="sm" variant="primary" loading={busy} disabled={!canSave} onClick={save} data-device-route-save="">
            {t.common.save}
          </Button>
        </div>
      </div>
    </div>
  )
}

// 设备行下方的紧凑工具状态胶囊（R-627）
function DeviceToolPills({ d }: { d: Device }) {
  const T = t.settings.devices.tools
  if (d.revoked) return null
  const limit = effectiveMaxConcurrent(d.tool_config)
  return (
    <div className="mt-1.5 flex flex-wrap items-center gap-1.5" data-device-tool-pills={d.id}>
      {AUTO_TOOLS.map((tool) => {
        const label = toolLabel(tool)
        if (tool === 'claude') {
          return (
            <Badge key={tool} tone="neutral">
              {T.pillObserve(label)}
            </Badge>
          )
        }
        const st = checkDeviceToolReady(d, tool)
        if (st.ready) {
          return (
            <Badge key={tool} tone="run">
              {T.pillReady(label)}
            </Badge>
          )
        }
        if (st.kind === 'off') {
          return (
            <Badge key={tool} tone="neutral">
              {T.pillOff(label)}
            </Badge>
          )
        }
        return (
          <Badge key={tool} tone={st.kind === 'offline' || st.kind === 'old' ? 'neutral' : 'wait'}>
            {T.pillWarn(label, st.reason)}
          </Badge>
        )
      })}
      {d.active_auto_sessions > 0 && (
        <Badge tone="accent">{T.concurrencyNow(d.active_auto_sessions, limit)}</Badge>
      )}
    </div>
  )
}

// 单台设备的工具配置、同时运行上限与线路设置面板（R-627 + R-554）
function DeviceConfigPanel({ d, globalAccelUrl, globalDeviceOn }: { d: Device; globalAccelUrl: string; globalDeviceOn: boolean }) {
  const T = t.settings.devices.tools
  const { updateDeviceTools, probeDeviceTools } = useActions()
  const [busy, wrap] = useBusy()
  const [probing, wrapProbe] = useBusy()
  const oldAuto = (d.online || !!d.last_seen) && !d.supports_auto_session
  const limit = effectiveMaxConcurrent(d.tool_config)
  const [maxConc, setMaxConc] = useState(String(limit))

  useEffect(() => {
    setMaxConc(String(limit))
  }, [limit])

  const parsedConc = Math.round(Number(maxConc))
  const concValid = Number.isFinite(parsedConc) && parsedConc >= MIN_MAX_CONCURRENT && parsedConc <= MAX_MAX_CONCURRENT
  const concDirty = concValid && parsedConc !== limit

  const buildConfig = (patchTool?: { tool: AutoTool; auto_enabled?: boolean; manual_auth_state?: '' | 'logged_in' | 'logged_out' }, nextConc?: number): DeviceToolConfig => {
    const tools: NonNullable<DeviceToolConfig['tools']> = {}
    for (const k of AUTO_TOOLS) {
      const prev = d.tool_config?.tools?.[k]
      if (prev) tools[k] = { ...prev }
    }
    if (patchTool) {
      const cur = tools[patchTool.tool] ?? {}
      tools[patchTool.tool] = {
        ...cur,
        ...(patchTool.auto_enabled !== undefined ? { auto_enabled: patchTool.auto_enabled } : {}),
        ...(patchTool.manual_auth_state !== undefined ? { manual_auth_state: patchTool.manual_auth_state } : {}),
      }
    }
    return {
      tools,
      max_concurrent: nextConc ?? limit,
    }
  }

  const toggleAuto = (tool: AutoTool, checked: boolean) =>
    wrap(async () => {
      const ok = await updateDeviceTools(d.id, buildConfig({ tool, auto_enabled: checked }))
      if (ok) toast.success(T.saved)
    })

  const setManualAuth = (tool: AutoTool, val: '' | 'logged_in' | 'logged_out') =>
    wrap(async () => {
      const ok = await updateDeviceTools(d.id, buildConfig({ tool, manual_auth_state: val }))
      if (ok) toast.success(T.saved)
    })

  const saveConcurrency = () =>
    wrap(async () => {
      if (!concValid) return
      const ok = await updateDeviceTools(d.id, buildConfig(undefined, parsedConc))
      if (ok) toast.success(T.saved)
    })

  const probe = () =>
    wrapProbe(async () => {
      const res = await probeDeviceTools(d.id)
      if (res) toast.success(T.probed)
    })

  return (
    <div className="border-t border-line bg-sunken/35 px-4 py-4 sm:pl-[64px]" data-device-config-panel={d.id}>
      <div className="space-y-4 divide-y divide-line">
        {/* 区块一：可用工具与自动开启 */}
        <div className="space-y-3" data-device-tools-panel={d.id}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-xs font-semibold text-fg-2">{T.title}</div>
            <Button
              size="sm"
              variant="ghost"
              icon={<RefreshCw className={cx('size-3.5', probing && 'animate-spin')} />}
              loading={probing}
              disabled={!d.online || oldAuto}
              onClick={probe}
              data-device-probe-tools=""
            >
              {probing ? T.probing : T.probe}
            </Button>
          </div>
          {oldAuto && (
            <div className="rounded-lg border border-line bg-surface px-3 py-2 text-xs text-fg-2" data-device-tools-old="">
              {T.oldUnsupported}
            </div>
          )}
          <div className="space-y-2">
            {AUTO_TOOLS.map((tool) => {
              const info = deviceToolInfo(d, tool)
              const auth = effectiveToolAuthState(tool, info, d.tool_config)
              const manualVal = (d.tool_config?.tools?.[tool]?.manual_auth_state ?? '') as '' | 'logged_in' | 'logged_out'
              const autoOn = effectiveToolAutoEnabled(tool, d.tool_config)
              const isClaude = tool === 'claude'
              const switchDisabled = busy || oldAuto || isClaude || (info ? !info.installed || !info.min_version_ok : false)
              const authTone = auth.state === 'logged_in' ? 'run' : auth.state === 'logged_out' ? 'danger' : 'wait'
              const authText = auth.state === 'logged_in' ? T.authLoggedIn : auth.state === 'logged_out' ? T.authLoggedOut : T.authUnknown

              return (
                <div key={tool} className="rounded-xl border border-line bg-surface px-3.5 py-2.5" data-device-tool-row={tool}>
                  <div className="flex flex-wrap items-center gap-2.5">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-[13px] font-medium text-fg">{toolLabel(tool)}</span>
                        {info && !info.installed ? (
                          <Badge tone="neutral">{T.notInstalled}</Badge>
                        ) : info && info.version ? (
                          <Badge tone={info.min_version_ok ? 'neutral' : 'danger'}>
                            {info.min_version_ok ? info.version : T.lowVersion(info.version)}
                          </Badge>
                        ) : null}
                        {(!info || info.installed) && (
                          <Badge tone={authTone}>
                            {authText}
                            {auth.source === 'manual' ? ` · ${T.authManual}` : ''}
                          </Badge>
                        )}
                        {info?.auth_note && info.auth_note !== authText && auth.source === 'auto' && <span className="text-xs text-fg-3">{info.auth_note}</span>}
                      </div>
                      {tool === 'codex' && <div className="mt-1 text-xs leading-relaxed text-fg-3">{T.codexNote}</div>}
                      {isClaude && <div className="mt-1 text-xs leading-relaxed text-fg-3">{T.claudeNote}</div>}
                    </div>
                    <div className="flex shrink-0 flex-wrap items-center gap-2.5">
                      {(!info || info.installed) && (
                        <select
                          aria-label={`${toolLabel(tool)} ${T.authManual}`}
                          disabled={busy || oldAuto}
                          value={manualVal}
                          onChange={(e) => setManualAuth(tool, e.target.value as '' | 'logged_in' | 'logged_out')}
                          className="h-7 rounded-md border border-line bg-surface px-2 text-xs text-fg-2 outline-none focus:border-accent disabled:opacity-50"
                          data-device-tool-auth={tool}
                        >
                          <option value="">{T.authAutoOpt}</option>
                          <option value="logged_in">{T.authLoggedInOpt}</option>
                          <option value="logged_out">{T.authLoggedOutOpt}</option>
                        </select>
                      )}
                      {isClaude ? (
                        <Badge tone="neutral">{T.observeOnly}</Badge>
                      ) : (
                        <label className="flex items-center gap-2 text-xs text-fg-2">
                          <span>{T.autoLabel}</span>
                          <Switch
                            checked={autoOn}
                            disabled={switchDisabled}
                            aria-label={`${toolLabel(tool)} ${T.autoLabel}`}
                            onChange={(v) => toggleAuto(tool, v)}
                          />
                        </label>
                      )}
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        </div>

        {/* 区块二：同时运行上限 */}
        <div className="pt-4" data-device-concurrency-panel={d.id}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <span className="text-xs font-semibold text-fg-2">{T.concurrencyTitle}</span>
              <Badge tone="neutral">{T.concurrencyNow(d.active_auto_sessions, limit)}</Badge>
            </div>
            <div className="flex items-center gap-2">
              <div className="w-20">
                <Input
                  type="number"
                  inputMode="numeric"
                  min={MIN_MAX_CONCURRENT}
                  max={MAX_MAX_CONCURRENT}
                  disabled={busy || oldAuto}
                  value={maxConc}
                  onChange={(e) => setMaxConc(e.target.value)}
                  aria-label={T.concurrencyTitle}
                  className="h-8 tabular"
                  data-device-max-concurrent=""
                />
              </div>
              <Button size="sm" variant="primary" loading={busy} disabled={!concDirty || oldAuto} onClick={saveConcurrency} data-device-max-concurrent-save="">
                {t.common.save}
              </Button>
            </div>
          </div>
          <p className="mt-1.5 text-xs leading-relaxed text-fg-3">{T.concurrencyHint}</p>
        </div>

        {/* 区块三：线路设置（R-554） */}
        <DeviceRoutePanel d={d} globalAccelUrl={globalAccelUrl} globalDeviceOn={globalDeviceOn} />
      </div>
    </div>
  )
}

function Devices() {
  const now = useNow()
  const q = useDevices()
  const settings = useSettings()
  const globalAccelUrl = settings.data?.accel_url ?? ''
  const accelConfigured = !!globalAccelUrl
  const accelDeviceOn = !!settings.data?.accel_use?.device
  const { createDevice, revokeDevice, deleteDevice } = useActions()
  const confirm = useConfirm()
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const [expanded, setExpanded] = useState<string | null>(null)
  const [busy, wrap] = useBusy()
  // 接入指引：新建后带令牌弹出；没连上过的设备从列表再打开时不带令牌（令牌只显示一次）
  const [guide, setGuide] = useState<{ id: string; name: string; token: string | null } | null>(null)

  const add = () =>
    wrap(async () => {
      const r = await createDevice(name.trim())
      if (r) {
        setAdding(false)
        setName('')
        setGuide({ id: r.device.id, name: r.device.name, token: r.token })
      }
    })
  const revoke = async (d: Device) => {
    if (await confirm({ title: `${t.settings.devices.revoke}「${d.name}」`, description: t.settings.devices.revokeConfirm(d.name), confirmText: t.settings.devices.revoke, danger: true })) {
      if (await revokeDevice(d.id)) toast(t.settings.devices.revoked)
    }
  }

  const remove = async (d: Device) => {
    if (await confirm({ title: `${t.settings.devices.delete}「${d.name}」`, description: t.settings.devices.deleteConfirm(d.name), confirmText: t.settings.devices.delete, danger: true })) {
      if (await deleteDevice(d.id)) toast(t.settings.devices.deleted)
    }
  }

  return (
    <>
      <Card className="divide-y divide-line overflow-hidden">
        {q.isPending ? (
          <Row>
            <Skeleton className="h-10 w-full" />
          </Row>
        ) : q.isError ? (
          <div className="p-4">
            <ErrorState error={q.error} />
          </div>
        ) : !q.data.length ? (
          <Empty icon={<MonitorSmartphone />} title={t.settings.devices.empty} />
        ) : (
          q.data.map((d) => {
            const open = !d.revoked && expanded === d.id
            const mode = d.route_config?.accel_mode ?? 'follow'
            const showAccelLine = !d.revoked && d.online && (accelConfigured || mode === 'custom' || mode === 'off')
            const accelEnabled = deviceAccelEnabled(d.route_config, globalAccelUrl, accelDeviceOn)
            return (
              <div key={d.id} data-device-row={d.id}>
                <Row className={cx(d.revoked && 'opacity-55')}>
                  <span className="relative flex size-9 shrink-0 items-center justify-center rounded-xl bg-sunken text-fg-2">
                    <Monitor className="size-[18px]" />
                    {!d.revoked && <span className={cx('absolute -right-0.5 -bottom-0.5 size-2.5 rounded-full border-2 border-surface', d.online ? 'bg-run' : 'bg-fg-3/50')} />}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 text-sm font-medium text-fg">
                      {d.name}
                      {d.revoked && <Badge tone="danger">{t.settings.devices.revokedTag}</Badge>}
                    </div>
                    <div className="mt-0.5 truncate text-xs text-fg-3">{[d.online ? t.device.online : d.last_seen ? t.device.lastSeen(relTime(d.last_seen, now)) : d.revoked ? t.device.never : t.settings.devices.pending, d.hostname, d.platform, d.version].filter(Boolean).join(t.common.sep)}</div>
                    <DeviceToolPills d={d} />
                    {showAccelLine && <DeviceAccelLine d={d} enabled={accelEnabled} now={now} />}
                    {!open && !d.revoked && d.route_status?.main_error && (
                      <div className="mt-1 truncate text-xs text-wait" title={t.settings.devices.route.mainNotSwitched(d.route_status.main_error)} data-device-row-main-error="">
                        {t.settings.devices.route.mainNotSwitched(d.route_status.main_error)}
                      </div>
                    )}
                  </div>
                  {!d.revoked && !d.online && !d.last_seen && (
                    <Button size="sm" variant="ghost" className="text-fg-2" onClick={() => setGuide({ id: d.id, name: d.name, token: null })}>
                      {t.settings.devices.guide}
                    </Button>
                  )}
                  {!d.revoked && (
                    <Button
                      size="sm"
                      variant="ghost"
                      className="shrink-0 text-fg-2"
                      aria-expanded={open}
                      data-device-route-toggle={d.id}
                      onClick={() => setExpanded((cur) => (cur === d.id ? null : d.id))}
                    >
                      {t.settings.devices.route.toggle}
                      <ChevronDown className={cx('size-3.5 transition-transform', open && 'rotate-180')} />
                    </Button>
                  )}
                  {!d.revoked && (
                    <Tip content={t.settings.devices.revoke}>
                      <Button size="icon-sm" variant="ghost" className="text-fg-3 hover:text-danger" aria-label={t.settings.devices.revoke} onClick={() => revoke(d)}>
                        <Trash2 className="size-4" />
                      </Button>
                    </Tip>
                  )}
                  {d.revoked && (
                    <Button size="sm" variant="ghost" className="text-fg-2 hover:text-danger" onClick={() => remove(d)}>
                      {t.settings.devices.delete}
                    </Button>
                  )}
                </Row>
                {open && <DeviceConfigPanel d={d} globalAccelUrl={globalAccelUrl} globalDeviceOn={accelDeviceOn} />}
              </div>
            )
          })
        )}
        <Row className="bg-surface-2/50">
          {adding ? (
            <div className="flex w-full flex-wrap gap-2">
              <Input autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder={t.settings.devices.namePlaceholder} onKeyDown={(e) => e.key === 'Enter' && name.trim() && add()} className="min-w-[200px] flex-1" />
              <Button onClick={() => setAdding(false)}>{t.common.cancel}</Button>
              <Button variant="primary" loading={busy} disabled={!name.trim()} onClick={add}>
                {t.common.create}
              </Button>
            </div>
          ) : (
            <Button variant="ghost" icon={<Plus className="size-4" />} onClick={() => setAdding(true)}>
              {t.settings.devices.add}
            </Button>
          )}
        </Row>
      </Card>
      {guide && <DeviceGuide open deviceId={guide.id} name={guide.name} token={guide.token} onClose={() => setGuide(null)} />}
    </>
  )
}

// ---------- 通知 ----------

function channels(n: NotifyConfig): string[] {
  const out: string[] = []
  if (n.bark?.key) out.push(t.settings.notify.bark)
  if (n.wecom?.webhook) out.push(t.settings.notify.wecom)
  return out
}

const allEvents = ['decision_raised', 'waiting_approval', 'requirement_review', 'waiting_reply', 'device_lost']

function NotifyForm({ value, onChange }: { value: NotifyConfig; onChange: (v: NotifyConfig) => void }) {
  const [busy, wrap] = useBusy()
  const chosen = value.events?.length ? value.events : allEvents.slice(0, 3)
  const test = () =>
    wrap(async () => {
      try {
        await unwrap(api.POST('/api/notify/test', { body: value }))
        toast.success(t.settings.notify.testOk)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })
  return (
    <div className="space-y-5">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label={<Label hint={t.settings.notify.barkKeyTip}>{t.settings.notify.barkKey}</Label>}>
          <Input value={value.bark?.key ?? ''} onChange={(e) => onChange({ ...value, bark: { server: value.bark?.server ?? '', key: e.target.value } })} className="font-mono" />
        </Field>
        <Field label={t.settings.notify.barkServer}>
          <Input value={value.bark?.server ?? ''} placeholder="https://api.day.app" onChange={(e) => onChange({ ...value, bark: { key: value.bark?.key ?? '', server: e.target.value } })} className="font-mono" />
        </Field>
      </div>
      <Field label={<Label hint={t.settings.notify.wecomTip}>{t.settings.notify.wecomWebhook}</Label>}>
        <Input value={value.wecom?.webhook ?? ''} placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…" onChange={(e) => onChange({ ...value, wecom: { webhook: e.target.value } })} className="font-mono" />
      </Field>
      <div>
        <div className="mb-2 text-[13px] font-medium text-fg-2">{t.settings.notify.events}</div>
        <div className="flex flex-wrap gap-2">
          {allEvents.map((ev) => {
            const on = chosen.includes(ev)
            return (
              <button
                key={ev}
                onClick={() => onChange({ ...value, events: on ? chosen.filter((x) => x !== ev) : [...chosen, ev] })}
                aria-pressed={on}
                className={cx('rounded-full border px-3 py-1.5 text-[13px] font-medium transition-colors', on ? 'border-accent bg-accent-soft text-accent' : 'border-line text-fg-2 hover:border-line-strong')}
              >
                {t.settings.notify.ev[ev]}
              </button>
            )
          })}
        </div>
      </div>
      <Button size="sm" icon={<Send className="size-3.5" />} loading={busy} disabled={!channels(value).length} onClick={test}>
        {t.settings.notify.test}
      </Button>
    </div>
  )
}

function WorkspaceModal({ ws, onClose }: { ws: Workspace | 'new' | null; onClose: () => void }) {
  const { createWorkspace, updateWorkspace } = useActions()
  const [busy, wrap] = useBusy()
  const [name, setName] = useState('')
  const [n, setN] = useState<NotifyConfig>({})
  useEffect(() => {
    setName(ws && ws !== 'new' ? ws.name : '')
    setN(ws && ws !== 'new' ? ws.notify : {})
  }, [ws])
  const save = () =>
    wrap(async () => {
      const ok = ws === 'new' ? await createWorkspace(name.trim(), n) : ws && (await updateWorkspace(ws.id, name.trim(), n))
      if (ok) {
        toast.success(t.common.saved)
        onClose()
      }
    })
  return (
    <Modal
      open={!!ws}
      onClose={onClose}
      title={ws === 'new' ? t.settings.notify.addWorkspace : name}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button variant="primary" loading={busy} disabled={!name.trim()} onClick={save}>
            {t.common.save}
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        <Field label={t.settings.notify.workspaceName}>
          <Input autoFocus value={name} placeholder={t.settings.notify.workspaceNamePlaceholder} onChange={(e) => setName(e.target.value)} />
        </Field>
        <NotifyForm value={n} onChange={setN} />
      </div>
    </Modal>
  )
}

// 系统推送（R-49）：这台设备的开关、测试，以及已开启推送的全部设备
function PushGroup() {
  const push = usePush()
  const qc = useQueryClient()
  const now = useNow()
  const [busy, wrap] = useBusy()
  const [st, setSt] = useState<{ state: PushState; endpoint?: string } | null>(null)
  const refresh = () => void pushState().then(setSt)
  useEffect(refresh, [])
  const run = (fn: () => Promise<unknown>, done?: string) =>
    wrap(async () => {
      try {
        await fn()
        if (done) toast.success(done)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
      refresh()
      void qc.invalidateQueries({ queryKey: ['settings', 'push'] })
    })
  const mine = (push.data?.subs ?? []).find((x) => x.endpoint === st?.endpoint)
  const test = (ref: string) => run(() => unwrap(api.POST('/api/push/test', { body: { ref } })), t.settings.push.testSent)
  return (
    <Group title={t.settings.push.title} hint={t.settings.push.hint}>
      <Card className="divide-y divide-line overflow-hidden">
        <Row>
          <BellRing className="size-5 shrink-0 text-fg-3" />
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium text-fg">{t.settings.push.thisDevice}</div>
            <div className="mt-0.5 text-xs leading-relaxed text-fg-3">{st ? t.settings.push.state[st.state] : '…'}</div>
          </div>
          {st?.state === 'on' ? (
            <>
              <Button size="sm" disabled={busy} onClick={() => void test(st.endpoint!)}>
                {t.settings.push.test}
              </Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => void run(disablePush, t.settings.push.disabled)}>
                {t.settings.push.disable}
              </Button>
            </>
          ) : (
            st?.state === 'off' && (
              <Button size="sm" variant="primary" loading={busy} onClick={() => void run(enablePush, t.settings.push.enabled)}>
                {t.settings.push.enable}
              </Button>
            )
          )}
        </Row>
        {(push.data?.subs ?? [])
          .filter((x) => x.id !== mine?.id)
          .map((x) => (
            <Row key={x.id}>
              <Smartphone className="size-5 shrink-0 text-fg-3" />
              <div className="min-w-0 flex-1">
                <div className="truncate text-sm text-fg">{x.name || t.settings.push.unnamed}</div>
                <div className="mt-0.5 text-xs text-fg-3">{x.last_ok_at ? t.settings.push.lastOk(relTime(x.last_ok_at, now)) : t.settings.push.since(relTime(x.created_at, now))}</div>
              </div>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => void test(x.id)}>
                {t.settings.push.test}
              </Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => void run(() => unwrap(api.POST('/api/push/unsubscribe', { body: { ref: x.id } })), t.settings.push.removed)}>
                {t.settings.push.remove}
              </Button>
            </Row>
          ))}
      </Card>
    </Group>
  )
}

function Notify() {
  const settings = useSettings()
  const projects = useProjects()
  const { deleteWorkspace } = useActions()
  const confirm = useConfirm()
  const save = useSaveSettings()
  const [editing, setEditing] = useState<Workspace | 'new' | null>(null)
  const [def, setDef] = useState<NotifyConfig | null>(null)
  const [busy, wrap] = useBusy()
  useEffect(() => {
    if (settings.data && !def) setDef(settings.data.notify_default)
  }, [settings.data, def])

  return (
    <>
      <PushGroup />
      <Group
        title={t.settings.notify.workspaces}
        hint={t.settings.notify.workspacesHint}
        action={
          <Button size="sm" variant="ghost" icon={<Plus className="size-3.5" />} onClick={() => setEditing('new')}>
            {t.settings.notify.addWorkspace}
          </Button>
        }
      >
        {(projects.data?.workspaces ?? []).length > 0 && (
          <Card className="divide-y divide-line overflow-hidden">
            {projects.data!.workspaces.map((w) => {
              const ch = channels(w.notify)
              const n = projects.data!.projects.filter((p) => p.workspace_id === w.id).length
              return (
                <Row key={w.id}>
                  <div className="min-w-0 flex-1">
                    <div className="text-sm font-medium text-fg">{w.name}</div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5">
                      {ch.length ? ch.map((c) => <Badge key={c}>{c}</Badge>) : <span className="text-xs text-fg-3">{t.settings.notify.noChannel}</span>}
                      <Tip content={t.settings.sections.projects}>
                        <span className="inline-flex items-center gap-1 text-xs text-fg-3">
                          <FolderGit2 className="size-3.5" />
                          {n}
                        </span>
                      </Tip>
                    </div>
                  </div>
                  <Tip content={t.common.edit}>
                    <Button size="icon-sm" variant="ghost" aria-label={t.common.edit} onClick={() => setEditing(w)}>
                      <Pencil className="size-3.5" />
                    </Button>
                  </Tip>
                  <Tip content={t.common.delete}>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      aria-label={t.common.delete}
                      onClick={async () => (await confirm({ title: t.common.delete, description: t.settings.notify.deleteConfirm(w.name), danger: true, confirmText: t.common.delete })) && deleteWorkspace(w.id)}
                    >
                      <Trash2 className="size-3.5" />
                    </Button>
                  </Tip>
                </Row>
              )
            })}
          </Card>
        )}
      </Group>

      <Group title={t.settings.notify.defaultTitle} hint={t.settings.notify.defaultHint}>
        <Card className="p-4 sm:p-5">
          {def ? (
            <>
              <NotifyForm value={def} onChange={setDef} />
              <div className="mt-5 flex justify-end border-t border-line pt-4">
                <Button variant="primary" loading={busy} onClick={() => wrap(() => save({ notify_default: def }))}>
                  {t.common.save}
                </Button>
              </div>
            </>
          ) : (
            <Skeleton className="h-40" />
          )}
        </Card>
      </Group>
      <WorkspaceModal ws={editing} onClose={() => setEditing(null)} />
    </>
  )
}

// ---------- 智能 ----------

// token 数紧凑显示：1234 → 1.2k，1234567 → 1.2M
const fmtTok = (n: number) => (n >= 1_000_000 ? `${(n / 1_000_000).toFixed(1)}M` : n >= 10_000 ? `${Math.round(n / 1000)}k` : n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n))

type AIUsage = Schemas['AIUsage']

function UsageCell({ u }: { u: AIUsage }) {
  const u2 = t.settings.ai.usage
  if (!u.calls) return <div className="tabular"><Blank /></div>
  const noTok = u.calls - u.failed === u.no_usage // 成功的调用都没返回 usage：token 没有数，不是 0
  return (
    <div className="space-y-0.5 text-xs text-fg-3 tabular">
      <div className="text-sm font-medium text-fg">{u2.calls(u.calls)}</div>
      <div className={cx(u.failed > 0 && 'text-danger')}>{u2.failed(u.failed)}</div>
      {noTok ? (
        <Tip content={u2.noUsageTip}>
          <div className="w-fit text-wait">{u2.allNoUsage}</div>
        </Tip>
      ) : (
        <>
          <div>
            {u2.input} {fmtTok(u.prompt_tokens)}
          </div>
          <div>
            {u2.output} {fmtTok(u.completion_tokens)}
          </div>
        </>
      )}
      {!noTok && u.no_usage > 0 && (
        <Tip content={u2.noUsageTip}>
          <div className="w-fit text-wait">{u2.noUsage(u.no_usage)}</div>
        </Tip>
      )}
    </div>
  )
}

function AIUsagePanel() {
  const u2 = t.settings.ai.usage
  const q = useQuery({ queryKey: ['settings', 'ai-usage'], queryFn: () => unwrap(api.GET('/api/ai/usage')), refetchInterval: 30_000 })
  if (!q.data) return <Skeleton className="h-48" />
  const d = q.data
  const total = (d.features ?? []).reduce((n, f) => n + f.week.calls, 0)
  return (
    <Group title={u2.title} hint={u2.hint}>
      <Card className="overflow-hidden">
        <div className="grid grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)_minmax(0,1fr)] gap-x-3 border-b border-line bg-sunken/50 px-4 py-2 text-xs font-medium text-fg-3">
          <span>{u2.feature}</span>
          <span>{u2.today}</span>
          <span>{u2.week}</span>
        </div>
        <div className="divide-y divide-line">
          {(d.features ?? []).map((f) => (
            <div key={f.id} className="grid grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)_minmax(0,1fr)] gap-x-3 px-4 py-3">
              <div className="min-w-0">
                <div className="text-sm font-medium text-fg">{u2.names[f.id]?.name ?? f.id}</div>
                <div className="mt-0.5 text-xs text-fg-3">{u2.names[f.id]?.desc}</div>
              </div>
              <UsageCell u={f.today} />
              <UsageCell u={f.week} />
            </div>
          ))}
        </div>
      </Card>
      <p className="mt-2.5 text-xs text-fg-3">
        {total === 0 || !d.since ? u2.none : u2.since(absTime(d.since))} {u2.weekNote}
      </p>
    </Group>
  )
}

type Feature = 'summary' | 'title' | 'digest' | 'decision_title' | 'recap'
const features: { id: Feature; icon: LucideIcon }[] = [
  { id: 'summary', icon: FileText },
  { id: 'title', icon: Tag },
  { id: 'digest', icon: MessageSquareText },
  { id: 'decision_title', icon: Sparkles },
  { id: 'recap', icon: History },
]

type TestResult = { ok: true; sample_prompt: string; sample_reply: string; summary: string; latency_ms: number } | { ok: false; error: string }

function AI() {
  const q = useSettings()
  const save = useSaveSettings()
  const [base, setBase] = useState('')
  const [model, setModel] = useState('')
  const [key, setKey] = useState('')
  const keyInput = secretInputProps(false, canMaskText()) // API Key 框不弹浏览器已存密码（R-327）
  const [busy, wrap] = useBusy()
  const [result, setResult] = useState<TestResult | null>(null)
  const [sample, setSample] = useState(false)
  useEffect(() => {
    if (q.data) {
      setBase(q.data.summary_base_url)
      setModel(q.data.summary_model)
    }
  }, [q.data])

  if (!q.data) return <Skeleton className="h-64" />
  const ai = q.data.ai ?? {}
  const configured = !!q.data.summary_base_url && !!q.data.summary_model
  const dirty = base !== q.data.summary_base_url || model !== q.data.summary_model || !!key

  const test = () =>
    wrap(async () => {
      setResult(null)
      if (dirty && !(await save({ summary_base_url: base.trim(), summary_model: model.trim(), summary_api_key: key }, false))) return
      setKey('')
      try {
        const r = await unwrap(api.POST('/api/settings/test-summary'))
        setResult({ ok: true, ...r })
      } catch (e) {
        setResult({ ok: false, error: errMsg(e) })
      }
    })

  return (
    <>
      <Group title={t.settings.ai.model} hint={t.settings.ai.modelHint}>
        <Card className="space-y-4 p-4 sm:p-5">
          <Field label={t.settings.ai.baseUrl}>
            <Input value={base} onChange={(e) => setBase(e.target.value)} placeholder="https://api.deepseek.com/v1" className="font-mono" />
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t.settings.ai.modelName}>
              <Input value={model} onChange={(e) => setModel(e.target.value)} placeholder="deepseek-chat" className="font-mono" />
            </Field>
            <Field label={<Label>{t.settings.ai.apiKey}</Label>}>
              {/* API Key 不是登录密码：不用 password 框，浏览器不弹已存密码（R-327） */}
              <Input {...keyInput} value={key} onChange={(e) => setKey(e.target.value)} placeholder={q.data.summary_api_key_set ? `•••••••• ${t.settings.ai.apiKeySet}` : 'sk-…'} className={cx('font-mono', keyInput.className)} />
            </Field>
          </div>
          <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line pt-4">
            {result &&
              (result.ok ? (
                <button onClick={() => setSample(!sample)} className="mr-auto flex items-center gap-1.5 text-sm text-run">
                  <CheckCircle2 className="size-4" />
                  {t.settings.ai.testOk(result.latency_ms)}
                  <span className="text-fg-3">· {t.settings.ai.sample}</span>
                  <ChevronDown className={cx('size-3.5 text-fg-3 transition-transform', sample && 'rotate-180')} />
                </button>
              ) : (
                <Tip truncated content={result.error}>
                  <span className="mr-auto flex min-w-0 items-center gap-1.5 text-sm text-danger">
                    <XCircle className="size-4 shrink-0" />
                    <span className="truncate">{t.settings.ai.testFail}：{result.error}</span>
                  </span>
                </Tip>
              ))}
            {dirty && (
              <Button onClick={() => wrap(async () => (await save({ summary_base_url: base.trim(), summary_model: model.trim(), summary_api_key: key })) && setKey(''))}>
                {t.common.save}
              </Button>
            )}
            <Button variant="primary" loading={busy} disabled={!base || !model} onClick={test}>
              {t.settings.ai.test}
            </Button>
          </div>
          {result?.ok && sample && (
            <div className="rise grid gap-2 text-[13px] sm:grid-cols-[auto_1fr]">
              <span className="text-fg-3">{t.settings.ai.sampleIn}</span>
              <span className="text-fg-2">
                {result.sample_prompt} → {result.sample_reply}
              </span>
              <span className="text-fg-3">{t.settings.ai.sampleOut}</span>
              <span className="font-medium text-fg">{result.summary}</span>
            </div>
          )}
        </Card>
      </Group>

      <Group title={t.settings.ai.features} hint={t.settings.ai.featuresHint}>
        <Card className="divide-y divide-line overflow-hidden">
          {features.map((f) => (
            <Row key={f.id} className={cx(!configured && 'opacity-60')}>
              <span className="flex size-8 shrink-0 items-center justify-center rounded-[10px] bg-accent-soft text-accent">
                <f.icon className="size-4" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium text-fg">{t.settings.ai.f[f.id].name}</div>
                <div className="mt-0.5 text-xs text-fg-3">{t.settings.ai.f[f.id].desc}</div>
              </div>
              <Tip content={configured ? undefined : t.settings.ai.needModel}>
                <span>
                  <Switch checked={!!ai[f.id]} disabled={!configured} onChange={(v) => void save({ ai: { ...ai, [f.id]: v } }, false)} />
                </span>
              </Tip>
            </Row>
          ))}
        </Card>
        {(ai.summary || ai.title || ai.digest) && <p className="mt-2.5 text-xs text-fg-3">{t.settings.ai.privacy}</p>}
      </Group>

      <AIUsagePanel />
    </>
  )
}

// ---------- 外观 ----------

function Appearance() {
  const [pref, setPref] = useTheme()
  const opts: { v: ThemePref; icon: LucideIcon; label: string }[] = [
    { v: 'system', icon: SunMoon, label: t.theme.system },
    { v: 'light', icon: Sun, label: t.theme.light },
    { v: 'dark', icon: Moon, label: t.theme.dark },
  ]
  return (
    <>
      <div className="mb-8 grid max-w-md grid-cols-3 gap-3">
        {opts.map((o) => (
          <button key={o.v} onClick={() => setPref(o.v)} className={cx('flex flex-col items-center gap-2 rounded-2xl border p-4 transition-colors', pref === o.v ? 'border-accent bg-accent-soft ring-1 ring-accent/40' : 'border-line bg-surface hover:border-line-strong')}>
            <o.icon className={cx('size-6', pref === o.v ? 'text-accent' : 'text-fg-3')} />
            <span className="text-sm font-medium text-fg">{o.label}</span>
          </button>
        ))}
      </div>
      <RoleNamesGroup />
      <AnnotateGroup />
    </>
  )
}

// 身份名（R-190）：显示中文（主助理 / 顾问 / 评审 / 主调度 / 开发）还是英文（Aide / Adv / Rev / PM / Dev），默认跟随界面语言；本机偏好。
function RoleNamesGroup() {
  const [lang, setLang] = useRoleLang()
  const order = ['aide', 'advisor', 'reviewer', 'pm', 'dev']
  return (
    <Group title={t.roleNames.title}>
      <Card className="overflow-hidden">
        <Row className="flex-wrap">
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium text-fg">{t.roleNames.label}</div>
            <div className="mt-0.5 text-xs text-fg-3">{t.roleNames.hint}</div>
          </div>
          <Segmented<RoleLang>
            value={lang}
            onChange={setLang}
            options={[
              { value: 'auto', label: t.roleNames.auto },
              { value: 'zh', label: t.roleNames.zh },
              { value: 'en', label: t.roleNames.en },
            ]}
          />
        </Row>
        <Row>
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5" data-role-preview>
            {order.map((r) => (
              <RoleTag key={r} role={r} />
            ))}
            <span className="ml-1 text-xs text-fg-3">{t.roleNames.preview(order.map((r) => `${roleNameIn(r, 'zh')} ${roleNameIn(r, 'en')}`).join(' · '))}</span>
          </div>
        </Row>
      </Card>
    </Group>
  )
}

// 圈画标注（R-174）：「手指不画（防误触）」的本机默认值，与标注工具栏上的开关是同一个偏好。
function AnnotateGroup() {
  const [penOnly, setPenOnly] = usePenOnly()
  return (
    <Group title={t.annotate.setting}>
      <Card className="overflow-hidden">
        <Row>
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium text-fg">{t.annotate.settingPenOnly}</div>
            <div className="mt-0.5 text-xs text-fg-3">{t.annotate.settingPenOnlyHint}</div>
          </div>
          <Switch checked={penOnly} onChange={setPenOnly} />
        </Row>
      </Card>
    </Group>
  )
}

// ---------- 账户 ----------

// passkey（R-7）：登记、查看、删除。passkey 绑定在当前网址上，换了网址要重新登记。
function Passkeys() {
  const q = useQuery({ queryKey: ['settings', 'passkeys'], queryFn: () => unwrap(api.GET('/api/passkeys')), select: (d) => d.passkeys ?? [] })
  const qc = useQueryClient()
  const confirm = useConfirm()
  const now = useNow()
  const [busy, wrap] = useBusy()
  const here = (q.data ?? []).filter((p) => p.origin === window.location.origin)
  const others = (q.data ?? []).filter((p) => p.origin !== window.location.origin)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['settings', 'passkeys'] })
    void qc.invalidateQueries({ queryKey: qk.auth })
  }
  const add = () =>
    wrap(async () => {
      try {
        await registerPasskey()
        toast.success(t.settings.passkey.added)
      } catch (e) {
        if (!(e instanceof DOMException && e.name === 'NotAllowedError')) toast.error(errMsg(e, t.fail.save))
      }
      refresh()
    })
  const remove = async (id: string, name: string) => {
    if (!(await confirm({ title: t.settings.passkey.removeConfirm(name), description: t.settings.passkey.removeBody, confirmText: t.common.delete, danger: true }))) return
    try {
      await unwrap(api.DELETE('/api/passkeys/{id}', { params: { path: { id } } }))
      refresh()
    } catch (e) {
      toast.error(errMsg(e, t.fail.save))
    }
  }
  const row = (p: (typeof here)[number]) => (
    <div key={p.id} className="flex items-center gap-3 py-2.5">
      <KeyRound className="size-4 shrink-0 text-fg-3" />
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm text-fg">{p.name}</div>
        <div className="truncate text-xs text-fg-3">
          {p.last_used_at ? t.settings.passkey.used(relTime(p.last_used_at, now)) : t.settings.passkey.created(relTime(p.created_at, now))}
          {p.origin !== window.location.origin && ` · ${p.origin}`}
        </div>
      </div>
      <Button size="icon-sm" variant="ghost" aria-label={t.common.delete} onClick={() => void remove(p.id, p.name)}>
        <Trash2 className="size-3.5" />
      </Button>
    </div>
  )
  return (
    <Card className="p-4 sm:p-5">
      <div className="flex items-center gap-2">
        <div className="text-sm font-semibold text-fg">{t.settings.passkey.title}</div>
        <span className="ml-auto">
          <Button size="sm" loading={busy} disabled={!passkeySupported()} onClick={() => void add()} icon={<Plus className="size-3.5" />}>
            {t.settings.passkey.add}
          </Button>
        </span>
      </div>
      <p className="mt-1 text-xs leading-relaxed text-fg-3">{passkeySupported() ? t.settings.passkey.hint : t.settings.passkey.unsupported}</p>
      {(here.length > 0 || others.length > 0) && <div className="mt-2 divide-y divide-line">{[...here, ...others].map(row)}</div>}
    </Card>
  )
}

// ---------- 身份提示词（R-98） ----------

type RolePrompt = Schemas['RolePromptView']

function RolePromptCard({ rp }: { rp: RolePrompt }) {
  const L = t.settings.prompts
  const qc = useQueryClient()
  const confirm = useConfirm()
  const [text, setText] = useState(rp.body)
  const [showDefault, setShowDefault] = useState(false)
  const [busy, wrap] = useBusy()
  useEffect(() => setText(rp.body), [rp.body])
  const refresh = () => qc.invalidateQueries({ queryKey: qk.rolePrompts })
  const save = () =>
    wrap(async () => {
      if (!text.trim()) return void toast.error(L.empty)
      try {
        await unwrap(api.PUT('/api/role-prompts/{role}', { params: { path: { role: rp.role as 'pm' } }, body: { body: text } }))
        await refresh()
        toast.success(L.saved)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })
  const restore = async () => {
    if (!(await confirm({ title: L.restore, description: L.restoreConfirm(rp.label), confirmText: L.restore, danger: true }))) return
    await wrap(async () => {
      try {
        await unwrap(api.DELETE('/api/role-prompts/{role}', { params: { path: { role: rp.role as 'pm' } } }))
        await refresh()
        toast.success(L.restored)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })
  }
  return (
    <Card className="space-y-3 p-4 sm:p-5">
      <div className="flex flex-wrap items-center gap-2">
        <div className="text-sm font-semibold text-fg">{rp.label}</div>
        <span className="text-xs text-fg-3">{t.settings.prompts.chars(text.length)}</span>
        <Badge tone={rp.custom ? 'accent' : 'neutral'}>{rp.custom ? L.custom : L.builtin}</Badge>
        {rp.outdated && <Badge tone="wait">{L.outdated}</Badge>}
      </div>
      {rp.outdated && <p className="text-xs text-fg-3">{L.outdatedHint}</p>}
      <Textarea minRows={8} value={text} onChange={(e) => setText(e.target.value)} className="max-h-[28rem] overflow-y-auto font-mono text-xs" />
      {showDefault && (
        <div className="space-y-1.5">
          <div className="text-xs font-medium text-fg-2">{L.defaultTitle}</div>
          <pre className="max-h-72 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-sunken p-3 font-mono text-xs leading-relaxed text-fg-2">{rp.default}</pre>
        </div>
      )}
      <div className="flex flex-wrap items-center justify-end gap-2">
        {rp.custom && (
          <Button variant="ghost" onClick={() => setShowDefault((v) => !v)}>
            {showDefault ? L.hideDefault : L.showDefault}
          </Button>
        )}
        <Button icon={<RotateCcw className="size-4" />} disabled={!rp.custom || busy} onClick={restore}>
          {L.restore}
        </Button>
        <Button variant="primary" loading={busy} disabled={text.trim() === rp.body.trim()} onClick={save}>
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
}

function RolePrompts() {
  const q = useQuery({ queryKey: qk.rolePrompts, queryFn: () => unwrap(api.GET('/api/role-prompts')) })
  if (q.isLoading) return <Skeleton className="h-64 w-full" />
  if (q.error) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  return (
    <div className="max-w-3xl space-y-4">
      <p className="text-xs text-fg-3">{t.settings.prompts.hint}</p>
      {(q.data ?? []).map((rp) => (
        <RolePromptCard key={rp.role} rp={rp} />
      ))}
    </div>
  )
}

// 附件存储（R-353）：目录、是否可用（不可用时显示原因）、已用量
function Storage() {
  const q = useQuery({ queryKey: ['settings', 'storage'], queryFn: () => unwrap(api.GET('/api/storage')), refetchOnWindowFocus: true })
  const L = t.settings.account.storage
  const v = q.data
  return (
    <Card className="space-y-4 p-4 sm:p-5">
      <div>
        <div className="flex items-center gap-2">
          <span className="text-sm font-semibold text-fg">{L.title}</span>
          {v && (v.ok ? <Badge tone="run" icon={<CheckCircle2 className="size-3" />}>{L.ok}</Badge> : <Badge tone="danger" icon={<XCircle className="size-3" />}>{L.unavailable}</Badge>)}
        </div>
        <p className="mt-1 text-xs text-fg-3">{L.hint}</p>
      </div>
      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : !v ? (
        <Skeleton className="h-12" />
      ) : (
        <dl className="grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[5rem_minmax(0,1fr)]">
          <dt className="text-fg-3">{L.dir}</dt>
          <dd className="flex min-w-0 items-center gap-2">
            <span className="min-w-0 font-mono text-xs break-all text-fg">{v.dir}</span>
            <Badge tone="neutral" className="shrink-0">{v.configured ? L.customDir : L.defaultDir}</Badge>
          </dd>
          {v.ok ? (
            <>
              <dt className="text-fg-3">{L.used}</dt>
              <dd className="tabular text-fg">{L.usedValue(fmtSize(v.used_bytes), v.files)}</dd>
            </>
          ) : (
            <dd className="rounded-lg bg-danger-soft px-3 py-2 text-xs text-danger sm:col-span-2">
              <div className="font-medium break-all">{v.reason}</div>
              {v.hint && <div className="mt-1 break-all">{v.hint}</div>}
              <div className="mt-1">{L.unavailableHint}</div>
            </dd>
          )}
        </dl>
      )}
    </Card>
  )
}

// 附件大小上限（R-72、R-221）：图片、录屏、其它文件分开设，网页和 Agent 上传都按这里的值检查。
function UploadLimits() {
  const q = useSettings()
  const save = useSaveSettings()
  const [busy, wrap] = useBusy()
  const [v, setV] = useState({ image: '', video: '', file: '', proto: '', glb: '' })
  useEffect(() => {
    if (q.data) setV({ image: String(q.data.upload_image_mb), video: String(q.data.upload_video_mb), file: String(q.data.upload_file_mb), proto: String(q.data.upload_prototype_mb), glb: String(q.data.upload_glb_mb) })
  }, [q.data])
  const num = (x: string) => Math.min(4096, Math.max(1, Math.round(Number(x)) || 1))
  const dirty = q.data && (num(v.image) !== q.data.upload_image_mb || num(v.video) !== q.data.upload_video_mb || num(v.file) !== q.data.upload_file_mb || num(v.proto) !== q.data.upload_prototype_mb || num(v.glb) !== q.data.upload_glb_mb)
  const L = t.settings.account.upload
  return (
    <Card className="space-y-4 p-4 sm:p-5">
      <div>
        <div className="text-sm font-semibold text-fg">{L.title}</div>
        <p className="mt-1 text-xs text-fg-3">{L.hint}</p>
      </div>
      <div className="grid gap-3 sm:grid-cols-5">
        <Field label={L.image}>
          <Input type="number" inputMode="numeric" min={1} max={4096} value={v.image} onChange={(e) => setV({ ...v, image: e.target.value })} />
        </Field>
        <Field label={L.video}>
          <Input type="number" inputMode="numeric" min={1} max={4096} value={v.video} onChange={(e) => setV({ ...v, video: e.target.value })} />
        </Field>
        <Field label={L.file}>
          <Input type="number" inputMode="numeric" min={1} max={4096} value={v.file} onChange={(e) => setV({ ...v, file: e.target.value })} />
        </Field>
        <Field label={L.prototype}>
          <Input type="number" inputMode="numeric" min={1} max={4096} value={v.proto} onChange={(e) => setV({ ...v, proto: e.target.value })} />
        </Field>
        <Field label={L.glb}>
          <Input type="number" inputMode="numeric" min={1} max={4096} value={v.glb} onChange={(e) => setV({ ...v, glb: e.target.value })} />
        </Field>
      </div>
      <div className="flex justify-end">
        <Button variant="primary" loading={busy} disabled={!dirty} onClick={() => wrap(() => save({ upload_image_mb: num(v.image), upload_video_mb: num(v.video), upload_file_mb: num(v.file), upload_prototype_mb: num(v.proto), upload_glb_mb: num(v.glb) }))}>
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
}

// 开 Dev 会话的批准时限（R-169）：PM 推荐开 Dev 会话后，到点没批按规则视为拒绝。
function DevRequestLimit() {
  const q = useSettings()
  const save = useSaveSettings()
  const [busy, wrap] = useBusy()
  const [v, setV] = useState('')
  useEffect(() => {
    if (q.data) setV(String(q.data.dev_request_minutes))
  }, [q.data])
  const num = (x: string) => Math.min(1440, Math.max(1, Math.round(Number(x)) || 1))
  const dirty = q.data && num(v) !== q.data.dev_request_minutes
  const L = t.settings.account.devRequest
  return (
    <Card className="space-y-4 p-4 sm:p-5">
      <div>
        <div className="text-sm font-semibold text-fg">{L.title}</div>
        <p className="mt-1 text-xs text-fg-3">{L.hint}</p>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={L.minutes}>
          <Input type="number" inputMode="numeric" min={1} max={1440} value={v} onChange={(e) => setV(e.target.value)} />
        </Field>
      </div>
      <div className="flex justify-end">
        <Button variant="primary" loading={busy} disabled={!dirty} onClick={() => wrap(() => save({ dev_request_minutes: num(v) }))}>
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
}

// 建议压缩的阈值（R-224、R-225）：圆环变黄 / 变红和「建议压缩」都按它判定，一处配置。
function CompactLimit() {
  const q = useSettings()
  const save = useSaveSettings()
  const [busy, wrap] = useBusy()
  const [v, setV] = useState('')
  useEffect(() => {
    if (q.data) setV(String(Math.round(q.data.compact_tokens / 1e4)))
  }, [q.data])
  const num = (x: string) => Math.min(200, Math.max(5, Math.round(Number(x)) || 30)) * 1e4
  const dirty = q.data && num(v) !== q.data.compact_tokens
  const L = t.settings.account.compact
  return (
    <Card className="space-y-4 p-4 sm:p-5">
      <div>
        <div className="text-sm font-semibold text-fg">{L.title}</div>
        <p className="mt-1 text-xs text-fg-3">{L.hint}</p>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={L.wan}>
          <Input type="number" inputMode="numeric" min={5} max={200} value={v} onChange={(e) => setV(e.target.value)} />
        </Field>
      </div>
      <div className="flex justify-end">
        <Button variant="primary" loading={busy} disabled={!dirty} onClick={() => wrap(() => save({ compact_tokens: num(v) }))}>
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
}

// 分享地址（R-622）：给外人用的单独入口，新生成的访客链接、讨论邀请、访客 AI 接口说明和接收地址用它
// 下方附 Cloudflare 配置教程入口（R-635），默认收起，点开在抽屉里看
function ShareUrl() {
  const q = useSettings()
  const save = useSaveSettings()
  const [url, setUrl] = useState('')
  const [guideOpen, setGuideOpen] = useState(false)
  const [busy, wrap] = useBusy()
  const saved = q.data?.share_url ?? ''
  useEffect(() => {
    if (q.data) setUrl(q.data.share_url ?? '')
  }, [q.data])
  const T = t.settings.account.share
  return (
    <Field className="mt-4" label={<Label hint={T.tip}>{T.label}</Label>}>
      <div className="flex gap-2" data-share-url="">
        <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://share.example.com" className="font-mono" />
        <Button loading={busy} disabled={url.trim().replace(/\/+$/, '') === saved} onClick={() => wrap(() => save({ share_url: url.trim() }, T.saved))}>
          {t.common.save}
        </Button>
      </div>
      {saved && <p className="mt-2 text-xs text-fg-3">{T.note}</p>}
      <div className="mt-2">
        <button
          type="button"
          data-share-guide-open=""
          onClick={() => setGuideOpen(true)}
          className="inline-flex items-center gap-0.5 text-xs text-fg-3 transition-colors hover:text-fg hover:underline"
        >
          <span>{T.guideEntry}</span>
          <ChevronRight className="size-3.5 shrink-0 opacity-75" />
        </button>
      </div>
      <ShareGuide
        open={guideOpen}
        listenAddr={q.data?.hub_listen_addr}
        hubPlatform={q.data?.hub_platform}
        shareUrl={url || saved}
        onClose={() => setGuideOpen(false)}
      />
    </Field>
  )
}

// 加速地址（R-369）：同一个 Hub 的另一条入口，可用时大文件经它传输；下面是使用范围（R-554）
function AccelUrl() {
  const q = useSettings()
  const save = useSaveSettings()
  const [url, setUrl] = useState('')
  const [busy, wrap] = useBusy()
  const saved = q.data?.accel_url ?? ''
  useEffect(() => {
    if (q.data) setUrl(q.data.accel_url)
  }, [q.data])
  const T = t.settings.account.accel
  return (
    <Field className="mt-4" label={<Label hint={T.tip}>{T.label}</Label>}>
      <div className="flex gap-2">
        <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://accel.example.com:8443" className="font-mono" />
        <Button loading={busy} disabled={url.trim() === saved} onClick={() => wrap(() => save({ accel_url: url.trim() }, T.saved))}>
          {t.common.save}
        </Button>
      </div>
      {saved && <AccelScope />}
      <p className="mt-2.5 text-xs text-fg-3">{T.deviceNote}</p>
    </Field>
  )
}

type AccelLink = 'web_download' | 'device' | 'web_upload'
const accelLinks: AccelLink[] = ['web_download', 'device', 'web_upload']

// 加速地址的使用范围（R-554）：三条链路各一个开关，旁边显示当前正在使用加速线路还是已切回主线路。
// 网页两条看这次页面加载时的状态（改过开关要刷新才生效）；设备那条汇总在线设备的上报状态，点击跳转设备页查看明细。
function AccelScope() {
  const now = useNow()
  const q = useSettings()
  const devices = useDevices()
  const [, setParams] = useSearchParams()
  const save = useSaveSettings()
  const state = useAccel()
  const downAt = accelDownAt()
  const T = t.settings.account.accel
  const use = q.data?.accel_use
  if (!use) return null
  const boot = accelBoot()
  const devSum = summarizeDeviceAccel(devices.data ?? [])
  const devSummary = () => {
    if (!devices.data) return T.status.checking
    if (devSum.online === 0) return T.deviceNone
    const parts: string[] = []
    if (devSum.on) parts.push(T.deviceOn(devSum.on))
    if (devSum.down) parts.push(T.deviceDown(devSum.down))
    if (devSum.pending) parts.push(T.devicePending(devSum.pending))
    if (devSum.off) parts.push(T.deviceOff(devSum.off))
    if (devSum.old) parts.push(T.deviceOld(devSum.old))
    return parts.join(t.common.sep)
  }
  const goDevices = () =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.set('tab', 'devices')
      return n
    })
  const webDown = () => {
    const at = downAt > now ? hhmm(new Date(downAt).toISOString()) : ''
    return at ? T.downRetry(at) : T.status.down
  }
  const status = (k: AccelLink) => {
    if (!use[k]) return T.status.off
    if (k === 'device') return devSummary()
    if (boot.base !== q.data?.accel_url || (k === 'web_download' ? !boot.dl : !boot.up)) return T.reloadState
    return state === 'on' ? T.status.on : state === 'checking' ? T.status.checking : webDown()
  }
  const tone = (k: AccelLink) => {
    if (!use[k]) return 'text-fg-3'
    if (k === 'device') return devSum.down > 0 ? 'text-wait' : devSum.on > 0 ? 'text-run' : 'text-fg-3'
    if (boot.base !== q.data?.accel_url || (k === 'web_download' ? !boot.dl : !boot.up)) return 'text-fg-3'
    return state === 'on' ? 'text-run' : state === 'down' ? 'text-wait' : 'text-fg-3'
  }
  return (
    <div className="mt-4">
      <div className="mb-1.5 text-xs font-medium text-fg-2">
        <Label hint={T.scopeTip}>{T.scope}</Label>
      </div>
      <div className="divide-y divide-line rounded-lg border border-line">
        {accelLinks.map((k) => (
          <div key={k} className="flex items-center gap-3 px-3 py-2.5">
            <div className="min-w-0 flex-1">
              <div className="text-sm text-fg">
                <Label hint={T.links[k].hint}>{T.links[k].label}</Label>
              </div>
              {k === 'device' && use[k] ? (
                <button
                  type="button"
                  onClick={goDevices}
                  title={T.deviceLinkTip}
                  data-accel-device-summary=""
                  className={cx('mt-0.5 inline-flex items-center gap-0.5 text-left text-xs hover:underline', tone(k))}
                >
                  <span>{status(k)}</span>
                  <ChevronRight className="size-3.5 shrink-0 opacity-75" />
                </button>
              ) : (
                <div className={cx('mt-0.5 text-xs', tone(k))}>{status(k)}</div>
              )}
            </div>
            <Switch aria-label={T.links[k].label} checked={use[k]} onChange={(v) => void save({ accel_use: { ...use, [k]: v } })} />
          </div>
        ))}
      </div>
    </div>
  )
}

// 访问地址（R-544 / D-8710，原在「账户」）：对外地址、分享地址（R-622）与加速地址；对外地址与分享地址旁各附默认收起的配置教程抽屉（R-635）
function Access() {
  const q = useSettings()
  const save = useSaveSettings()
  const [url, setUrl] = useState('')
  const [publicGuideOpen, setPublicGuideOpen] = useState(false)
  const [busy, wrap] = useBusy()
  useEffect(() => {
    if (q.data) setUrl(q.data.public_url)
  }, [q.data])
  return (
    <div className="max-w-xl space-y-6">
      <Card className="p-4 sm:p-5">
        <Field label={<Label hint={t.settings.account.publicUrlTip}>{t.settings.account.publicUrl}</Label>}>
          <div className="flex gap-2" data-public-url="">
            <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://ks.example.com" className="font-mono" />
            <Button loading={busy} disabled={url === q.data?.public_url} onClick={() => wrap(() => save({ public_url: url.trim() }))}>
              {t.common.save}
            </Button>
          </div>
          <div className="mt-2">
            <button
              type="button"
              data-public-guide-open=""
              onClick={() => setPublicGuideOpen(true)}
              className="inline-flex items-center gap-0.5 text-xs text-fg-3 transition-colors hover:text-fg hover:underline"
            >
              <span>{t.settings.account.publicGuideEntry}</span>
              <ChevronRight className="size-3.5 shrink-0 opacity-75" />
            </button>
          </div>
          <PublicGuide
            open={publicGuideOpen}
            listenAddr={q.data?.hub_listen_addr}
            hubPlatform={q.data?.hub_platform}
            publicUrl={url || q.data?.public_url}
            onClose={() => setPublicGuideOpen(false)}
          />
        </Field>
        <ShareUrl />
        <AccelUrl />
        <LiveStatus />
      </Card>
    </div>
  )
}

// 实时推送的连接诊断（R-556）：事件流被反向代理缓冲、已改用长轮询时在这里标明，界面别处不提示。
function LiveStatus() {
  const L = t.settings.account.live
  const connected = useConnected()
  const buffered = useStreamBuffered()
  const text = !connected ? L.down : buffered ? L.buffered : L.on
  const tone = !connected ? 'text-wait' : buffered ? 'text-fg-2' : 'text-run'
  const dot = !connected ? 'bg-wait' : buffered ? 'bg-fg-3/50' : 'bg-run'
  return (
    <div className="mt-4" data-live-status={!connected ? 'down' : buffered ? 'poll' : 'sse'}>
      <div className="mb-1.5 text-xs font-medium text-fg-2">
        <Label hint={L.tip}>{L.label}</Label>
      </div>
      <div className={cx('flex items-center gap-1.5 text-xs', tone)}>
        <span className={cx('size-1.5 shrink-0 rounded-full', dot)} />
        <span>{text}</span>
      </div>
    </div>
  )
}

// 存储（R-544 / D-8710，原在「账户」）：存储位置与用量、上传上限
function StorageTab() {
  return (
    <div className="max-w-xl space-y-6">
      <Storage />
      <UploadLimits />
    </div>
  )
}

// 账户（R-544 / D-8710）：只放密码、通行密钥、退出登录；版本号挪到「关于」
// 你的称呼（R-556）：讨论里参与者用它 @ 你；不填时为「分享者」
function OwnerName() {
  const q = useOwnerName()
  const [v, setV] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const cur = q.data?.custom ? q.data.name : ''
  const val = v ?? cur
  const problem = val.trim() ? nameProblem(val) : ''
  const qc = useQueryClient()
  const save = async () => {
    setBusy(true)
    try {
      await discussOps.setOwnerName(val.trim().replace(/^@/, ''))
      await qc.invalidateQueries({ queryKey: ['discussions'] })
      setV(null)
      toast.success(t.discuss.ownerName.saved)
    } catch (e) {
      toast.error(errMsg(e, t.discuss.fail.ownerName))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Card className="space-y-3 p-4 sm:p-5" data-owner-name="">
      <div className="text-sm font-semibold text-fg">{t.discuss.ownerName.title}</div>
      <Field label={t.discuss.ownerName.label} hint={t.discuss.ownerName.hint}>
        <div className="flex gap-2">
          <Input value={val} maxLength={DISCUSS_NAME_MAX + 1} placeholder={q.data?.default ?? ''} aria-invalid={!!problem} onChange={(e) => setV(e.target.value)} className="max-w-[280px]" />
          <Button variant="primary" loading={busy} disabled={v === null || v.trim() === cur || !!problem} onClick={() => void save()}>
            {t.common.save}
          </Button>
        </div>
      </Field>
      {problem && <p className="text-[12.5px] text-danger">{t.discuss.guestPage.nameErr[problem]}</p>}
    </Card>
  )
}

function Account() {
  const { logout } = useActions()
  const [pw, setPw] = useState({ old: '', next: '' })
  const [busy2, wrap2] = useBusy()
  const changePw = () =>
    wrap2(async () => {
      try {
        await unwrap(api.POST('/api/password', { body: { old: pw.old, new: pw.next } }))
        setPw({ old: '', next: '' })
        toast.success(t.settings.account.passwordChanged)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })
  return (
    <div className="max-w-xl space-y-6">
      <OwnerName />
      <Card className="space-y-4 p-4 sm:p-5">
        <div className="text-sm font-semibold text-fg">{t.settings.account.password}</div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t.settings.account.oldPassword}>
            <Input type="password" value={pw.old} onChange={(e) => setPw({ ...pw, old: e.target.value })} autoComplete="current-password" />
          </Field>
          <Field label={t.settings.account.newPassword}>
            <Input type="password" value={pw.next} onChange={(e) => setPw({ ...pw, next: e.target.value })} autoComplete="new-password" />
          </Field>
        </div>
        <div className="flex justify-end">
          <Button variant="primary" loading={busy2} disabled={!pw.old || pw.next.length < 8} onClick={changePw}>
            {t.common.save}
          </Button>
        </div>
      </Card>
      <Passkeys />
      <div className="flex justify-end">
        <Button variant="danger" icon={<LogOut className="size-4" />} onClick={() => void logout()}>
          {t.settings.account.logout}
        </Button>
      </div>
    </div>
  )
}

// 关于（R-544）：版本、提交号、构建时间来自 Hub（/api/about，构建时写入）。
// 源码构建的版本串是 git describe（如 0.5.6-15-g227d0ba），拆出基准版本和之后的提交数。
function parseVersion(v: string) {
  const dirty = v.endsWith('-dirty')
  const core = dirty ? v.slice(0, -6) : v
  const m = core.match(/^(.+?)-(\d+)-g([0-9a-f]{7,})$/)
  if (m) return { base: m[1], ahead: Number(m[2]), commit: m[3], dirty }
  if (/^[0-9a-f]{7,40}$/.test(core)) return { base: '', ahead: 0, commit: core, dirty }
  return { base: core, ahead: 0, commit: '', dirty }
}

const REPO = 'https://github.com/NekroAI/kitestring'
const UPDATE_CMD = 'ks update'

function AboutRow({ k, children, mono }: { k: string; children: ReactNode; mono?: boolean }) {
  return (
    <div className="flex min-h-12 items-center gap-4 px-4 py-2.5 sm:px-5">
      <dt className="w-20 shrink-0 text-[13px] text-fg-3">{k}</dt>
      <dd className={cx('min-w-0 flex-1 truncate text-sm text-fg', mono && 'font-mono text-[13px]')}>{children}</dd>
    </div>
  )
}

type UpdateCheck = Schemas['UpdateCheck']

function updateText(r: UpdateCheck) {
  const A = t.settings.about
  if (r.status === 'newer') return A.updNewer(r.latest, r.current)
  if (r.status === 'latest') return A.updLatest(r.latest)
  if (r.status === 'ahead') return A.updAhead(r.latest)
  return A.updDev(r.latest)
}

function About({ version }: { version: string }) {
  const A = t.settings.about
  const info = useQuery({ queryKey: ['about'], queryFn: () => unwrap(api.GET('/api/about')), staleTime: 5 * 60_000 })
  const ver = info.data?.version || version
  const v = parseVersion(ver)
  const commit = info.data?.commit || v.commit
  const built = info.data?.build_time
  const q = useSettings()
  const devices = useDevices()
  const list = (devices.data ?? []).filter((d) => !d.revoked)
  const online = list.filter((d) => d.online).length
  const hub = q.data?.public_url || window.location.origin
  const [checking, setChecking] = useState(false)
  const [res, setRes] = useState<{ ok: true; r: UpdateCheck } | { ok: false; msg: string } | null>(null)
  const check = async () => {
    setChecking(true)
    try {
      setRes({ ok: true, r: await unwrap(api.POST('/api/about/check-update')) })
    } catch (e) {
      setRes({ ok: false, msg: errMsg(e, A.check) })
    } finally {
      setChecking(false)
    }
  }
  return (
    <div className="max-w-2xl space-y-5">
      <Card className="relative overflow-hidden" data-about="">
        <div className="flex items-stretch gap-5 p-5 sm:gap-7 sm:p-7">
          {/* 题签：竖排书名条 + 朱印 */}
          <div className="seal-paper relative flex w-[58px] shrink-0 flex-col items-center rounded-[6px] border border-line-strong px-2 pt-3.5 pb-2.5 shadow-xs sm:w-[64px]">
            <span className="font-display text-[26px] leading-[1.15] font-semibold tracking-[0.18em] text-fg [writing-mode:vertical-rl] sm:text-[28px]">{A.name}</span>
            <span className="mt-auto flex size-9 items-center justify-center rounded-[5px] bg-seal/10 ring-1 ring-seal/40">
              <svg viewBox="0 0 128 128" aria-hidden className="size-6">
                <g transform="rotate(-10 64 64)">
                  <polygon points="64,10 22,54 64,54" fill="#D9503D" />
                  <polygon points="64,10 64,54 106,54" fill="#EE7A60" />
                  <polygon points="22,54 64,118 64,54" fill="#A9311F" />
                  <polygon points="64,54 64,118 106,54" fill="#C2402D" />
                </g>
              </svg>
            </span>
          </div>
          <div className="flex min-w-0 flex-1 flex-col">
            <div className="text-[13px] font-medium tracking-[0.2em] text-fg-3 uppercase">Kitestring</div>
            <p className="mt-2 font-display text-[17px] leading-relaxed text-fg-2 sm:text-[19px]">{A.tagline}</p>
            <div className="mt-auto flex flex-wrap items-baseline gap-x-3 gap-y-1 pt-5">
              <span className="font-display text-[34px] leading-none font-semibold text-fg tabular sm:text-[40px]">{v.base || ver}</span>
              {v.ahead > 0 && <span className="text-xs text-fg-3">{A.ahead(v.ahead)}{v.dirty ? t.common.sep + A.dirty : ''}</span>}
            </div>
          </div>
        </div>
      </Card>

      <Card className="overflow-hidden">
        <dl className="divide-y divide-line">
          <AboutRow k={A.commit} mono>
            {commit ? (
              <a href={`${REPO}/commit/${commit}`} target="_blank" rel="noreferrer" className="text-accent hover:underline">
                {commit}
              </a>
            ) : (
              <span className="text-fg-3">{A.none}</span>
            )}
          </AboutRow>
          <AboutRow k={A.built}>{built ? <span className="tabular">{fullTime(built)}</span> : <span className="text-fg-3">{info.isPending ? '' : A.none}</span>}</AboutRow>
          <AboutRow k={A.hub} mono>{hub}</AboutRow>
          <AboutRow k={A.devices}>{devices.data ? A.devicesCount(list.length, online) : ''}</AboutRow>
          <AboutRow k={A.license}>GNU AGPL-3.0</AboutRow>
          <AboutRow k={A.source}>
            <a href={REPO} target="_blank" rel="noreferrer" className="font-mono text-[13px] text-accent hover:underline">
              github.com/NekroAI/kitestring
            </a>
          </AboutRow>
        </dl>
      </Card>

      <Card className="space-y-3 p-4 sm:p-5" data-about-update="">
        <div className="text-sm font-semibold text-fg">{A.update}</div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex min-w-0 flex-1 basis-56 items-center gap-2 rounded-lg border border-line bg-sunken/60 py-1.5 pr-1.5 pl-3">
            <code className="min-w-0 flex-1 truncate font-mono text-[13px] text-fg">{UPDATE_CMD}</code>
            <Button size="sm" variant="ghost" onClick={async () => (await copyText(UPDATE_CMD)) && toast.success(A.copied)}>
              {t.common.copy}
            </Button>
          </div>
          <Button loading={checking} icon={<RefreshCw className="size-4" />} onClick={() => void check()}>
            {A.check}
          </Button>
        </div>
        {res && (
          <p role="status" className={cx('flex items-start gap-1.5 text-[13px] leading-relaxed', !res.ok ? 'text-danger' : res.r.status === 'newer' ? 'text-fg' : 'text-fg-2')}>
            {res.ok && res.r.status === 'newer' ? <ArrowUpCircle className="mt-0.5 size-4 shrink-0 text-accent" /> : res.ok ? <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" /> : <XCircle className="mt-0.5 size-4 shrink-0" />}
            <span>{res.ok ? updateText(res.r) : res.msg}</span>
          </p>
        )}
        <p className="text-xs leading-relaxed text-fg-3">{A.updateHint}</p>
      </Card>

      <div className="grid gap-2.5 sm:grid-cols-3">
        {[
          { label: A.changelog, href: `${REPO}/blob/main/CHANGELOG.md`, icon: History },
          { label: A.releases, href: `${REPO}/releases`, icon: Tag },
          { label: A.docs, href: `${REPO}/blob/main/docs/install.zh-CN.md`, icon: FileText },
        ].map((l) => (
          <a key={l.label} href={l.href} target="_blank" rel="noreferrer" className="press flex h-12 items-center gap-2.5 rounded-xl border border-line bg-surface px-3.5 text-sm text-fg shadow-xs hover:bg-hover">
            <l.icon className="size-4 shrink-0 text-fg-3" />
            <span className="min-w-0 flex-1 truncate">{l.label}</span>
            <ExternalLink className="size-3.5 shrink-0 text-fg-3" />
          </a>
        ))}
      </div>
    </div>
  )
}

// 构建时间写全：2026-12-04 11:57（本地时区）
function fullTime(iso: string) {
  const d = new Date(iso)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

export default function SettingsPage({ version }: { version: string }) {
  const saveSettings = useSaveSettings()
  const body: Record<Tab, ReactNode> = {
    devices: <Devices />,
    harness: (
      <div className="space-y-4">
        <HarnessSettings saveSettings={saveSettings} />
        <DevRequestLimit />
        <CompactLimit />
      </div>
    ),
    notify: <Notify />,
    prompts: <RolePrompts />,
    ai: <AI />,
    appearance: <Appearance />,
    access: <Access />,
    storage: <StorageTab />,
    account: <Account />,
  }
  const cats: SettingsCat[] = [
    ...tabs.map((x) => ({ id: x.id, label: t.settings.sections[x.id], icon: x.icon, body: body[x.id] })),
    { id: 'about', label: t.settings.sections.about, icon: Info, body: <About version={version} />, foot: true },
  ]
  return <SettingsFrame title={t.settings.title} cats={cats} defaultTab="harness" />
}
