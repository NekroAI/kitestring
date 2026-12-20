// DSH（DeepSeek Harness）插件状态与新用户快速接入指引：
// 1. DeviceDshRow：落在「设置 → 设备」展开面板的工具区下方，展示该设备的 DSH 检测状态与一键复制接入步骤；
// 2. DshHarnessSection：落在「设置 → Harness → DSH」卡片底部，总览全部设备 DSH 状态并给出 3 步快速配置指引。
import { useState } from 'react'
import { Link } from 'react-router'
import { ChevronDown, ChevronRight, Terminal } from 'lucide-react'
import type { Device } from '../api/client'
import { useDevices } from '../api/queries'
import { t } from '../i18n'
import { DSH_STATUS_CMD, DSH_UNINSTALL_CMD, DSH_UPDATE_CMD, dshCmd } from '../lib/deviceGuide'
import { dshStatusTone, evalDshDevice, type DshDeviceStatus } from '../lib/dshSetup'
import { cx } from '../lib/util'
import { Badge, Button, Skeleton } from '../ui/base'
import { ToolMark } from '../ui/marks'
import { CommandBlock } from './deviceGuide'
import { deviceSettingsHref } from './deviceHarness'

function statusSummary(st: DshDeviceStatus): string {
  const L = t.settings.devices.dsh
  switch (st.state) {
    case 'connected':
      return st.pending.length > 0 ? `${L.summaryConnected} ${L.pendingProfiles(st.pending.join(' / '))}` : L.summaryConnected
    case 'not_connected':
      return L.summaryNotConnected
    case 'not_initialized':
      return L.summaryNotInitialized
    case 'not_installed':
      return L.summaryNotInstalled
    case 'old_daemon':
      return L.summaryOldDaemon
    case 'offline':
      return L.summaryOffline
    default:
      return L.summaryUnknown
  }
}

function profileMeta(st: DshDeviceStatus): string {
  const L = t.settings.devices.dsh
  const parts: string[] = []
  if (st.version) parts.push(st.version)
  if (st.connected.length > 0) parts.push(L.connectedProfiles(st.connected.join(' / ')))
  else if (st.profiles.length > 0) parts.push(L.detectedProfiles(st.profiles.join(' / ')))
  return parts.join(t.common.sep)
}

export function DeviceDshRow({ d }: { d: Device }) {
  const L = t.settings.devices.dsh
  const st = evalDshDevice(d)
  // 检测到本机已装 DSH 但尚未接入、或需要更新时，默认展开步骤方便用户一步到位
  const defaultOpen = st.state === 'not_connected' || st.state === 'not_initialized' || st.state === 'old_daemon'
  const [open, setOpen] = useState(defaultOpen)
  const meta = profileMeta(st)

  return (
    <div className="rounded-xl border border-line bg-surface p-3" data-device-dsh-row={d.id} data-dsh-state={st.state}>
      <div className="flex flex-wrap items-start justify-between gap-2.5">
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <ToolMark tool="dsh" size="md" />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-sm font-medium text-fg">{t.tool.dsh}</span>
              <Badge tone="neutral">{L.tag}</Badge>
              <Badge tone={dshStatusTone(st.state)}>{L.status[st.state]}</Badge>
              {meta && <span className="text-xs text-fg-3 tabular">{meta}</span>}
            </div>
            <p className="mt-1 text-xs leading-relaxed text-fg-3">{statusSummary(st)}</p>
          </div>
        </div>
        <Button
          size="sm"
          variant="ghost"
          className="shrink-0 text-fg-2"
          aria-expanded={open}
          data-device-dsh-toggle={d.id}
          onClick={() => setOpen((v) => !v)}
        >
          {open ? L.hideSteps : L.showSteps}
          <ChevronDown className={cx('size-3.5 transition-transform', open && 'rotate-180')} />
        </Button>
      </div>

      {open && (
        <div className="mt-3 space-y-3 border-t border-line/80 pt-3" data-device-dsh-steps={d.id}>
          {st.needsUpdate && (
            <div className="space-y-1.5">
              <div className="text-xs font-medium text-fg-2">{L.stepUpdate}</div>
              <CommandBlock cmd={DSH_UPDATE_CMD} />
            </div>
          )}
          <div className="space-y-1.5">
            <div className="text-xs font-medium text-fg-2">{L.stepInstall}</div>
            <CommandBlock cmd={dshCmd()} />
            <p className="text-xs leading-relaxed text-fg-3">{L.stepRestart}</p>
          </div>
          <div className="grid gap-2 lg:grid-cols-2">
            <div className="space-y-1">
              <div className="text-[11.5px] text-fg-3">{L.stepCheckNote}</div>
              <CommandBlock cmd={DSH_STATUS_CMD} />
            </div>
            <div className="space-y-1">
              <div className="text-[11.5px] text-fg-3">{L.stepUninstallNote}</div>
              <CommandBlock cmd={DSH_UNINSTALL_CMD} />
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

function GuideStep({ n, title, desc, children }: { n: number; title: string; desc: string; children?: React.ReactNode }) {
  return (
    <li className="flex gap-3">
      <span className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-accent-soft text-[11px] font-semibold text-accent tabular">
        {n}
      </span>
      <div className="min-w-0 flex-1 space-y-2">
        <div>
          <div className="text-[13px] font-medium text-fg">{title}</div>
          <p className="mt-0.5 text-xs leading-relaxed text-fg-3">{desc}</p>
        </div>
        {children}
      </div>
    </li>
  )
}

export function DshHarnessSection() {
  const G = t.settings.harness.dshGuide
  const L = t.settings.devices.dsh
  const q = useDevices()
  const devices = (q.data ?? []).filter((d) => !d.revoked)

  return (
    <div className="space-y-4 border-t border-line pt-4" data-dsh-harness-section="">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          <h4 className="text-[13.5px] font-semibold text-fg">{G.title}</h4>
          <Badge tone="neutral">{L.tag}</Badge>
        </div>
        <p className="mt-1 text-xs leading-relaxed text-fg-3">{G.intro}</p>
      </div>

      {/* 各设备当前 DSH 检测状态 */}
      <div className="space-y-2">
        <div className="text-xs font-medium text-fg-2">{G.devicesTitle}</div>
        {q.isPending ? (
          <Skeleton className="h-14" />
        ) : devices.length === 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-dashed border-line bg-sunken/35 px-3.5 py-3">
            <span className="text-xs leading-relaxed text-fg-3">{G.noDevices}</span>
            <Link to="/settings?tab=devices" className="shrink-0">
              <Button size="sm" variant="primary">
                {G.addDeviceLink}
              </Button>
            </Link>
          </div>
        ) : (
          <div className="divide-y divide-line overflow-hidden rounded-xl border border-line bg-surface">
            {devices.map((d) => {
              const st = evalDshDevice(d)
              const meta = profileMeta(st)
              return (
                <div key={d.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5" data-dsh-harness-device={d.id}>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate text-[13px] font-medium text-fg">{d.name}</span>
                      {d.platform && <span className="text-[11.5px] text-fg-3">{d.platform}</span>}
                      <Badge tone={dshStatusTone(st.state)}>{L.status[st.state]}</Badge>
                      {meta && <span className="text-xs text-fg-3 tabular">{meta}</span>}
                    </div>
                  </div>
                  <Link
                    to={deviceSettingsHref(d.id)}
                    className="inline-flex shrink-0 items-center gap-0.5 text-xs font-medium text-accent hover:underline"
                  >
                    {G.deviceSettingsLink}
                    <ChevronRight className="size-3.5" />
                  </Link>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* 新用户 3 步快速配置指引 */}
      <div className="rounded-xl border border-line bg-sunken/35 p-3.5 sm:p-4" data-dsh-quickstart="">
        <div className="mb-3 flex items-center gap-1.5 text-xs font-semibold text-fg-2">
          <Terminal className="size-3.5 text-accent" />
          <span>{G.stepsTitle}</span>
        </div>
        <ol className="space-y-4">
          <GuideStep n={1} title={G.step1Title} desc={G.step1Desc} />
          <GuideStep n={2} title={G.step2Title} desc={G.step2Desc}>
            <CommandBlock cmd={dshCmd()} />
            <div className="space-y-1.5 pt-0.5">
              <div className="text-[11.5px] text-fg-3">{G.step2ProfileHint}</div>
              <div className="grid gap-2 lg:grid-cols-2">
                <CommandBlock cmd={dshCmd('desktop')} />
                <CommandBlock cmd={dshCmd('web')} />
              </div>
            </div>
          </GuideStep>
          <GuideStep n={3} title={G.step3Title} desc={G.step3Desc}>
            <div className="grid gap-2 lg:grid-cols-2">
              <div className="space-y-1">
                <div className="text-[11.5px] text-fg-3">{G.checkLabel}</div>
                <CommandBlock cmd={DSH_STATUS_CMD} />
              </div>
              <div className="space-y-1">
                <div className="text-[11.5px] text-fg-3">{G.uninstallLabel}</div>
                <CommandBlock cmd={DSH_UNINSTALL_CMD} />
              </div>
            </div>
          </GuideStep>
        </ol>
      </div>
    </div>
  )
}
