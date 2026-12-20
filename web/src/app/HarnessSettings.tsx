import { useEffect, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Info } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type SettingsView } from '../api/client'
import { qk, useCacheHolds, useSettings } from '../api/queries'
import { StopAllSection } from './team'
import { t } from '../i18n'
import {
  CACHE_HOLD_MAX,
  CACHE_HOLD_MIN,
  CONTEXT_RELAY_MAX,
  HARNESS_SPECS,
  cacheHoldMapOf,
  extraCacheHoldTools,
  isContextRelayDirty,
  isHarnessCardDirty,
  mergeCacheHolds,
  mergeContextRelayPatch,
  mergeIdleOfflinePatch,
  mergeWaitMaxPatch,
  serverContextRelayOf,
  serverIdleOfflineOf,
  serverWaitMaxOf,
  validateCacheHold,
  validateContextRelay,
  validateIdleOffline,
  validateWaitMax,
  type CacheHoldEntry,
  type HarnessSpec,
} from '../lib/harness'
import { cx, wan } from '../lib/util'
import { Badge, Button, Card, ErrorState, Field, Input, Skeleton, Switch, Tip } from '../ui/base'
import { ToolMark } from '../ui/marks'
import { useBusy } from './actions'
import { HarnessDeviceList } from './deviceHarness'
import { DshHarnessSection } from './dshGuide'
import { isAutoTool } from '../lib/autoSession'

export type SaveSettingsFn = (patch: Partial<SettingsView> & { summary_api_key?: string }, okMsg?: string | false) => Promise<boolean>

// 扩展位上下文：供后续按 Harness 挂载独立配置区块（例如上下文快满提醒阈值）直接落入对应卡片。
export type HarnessSectionContext = {
  spec: HarnessSpec
  settings: SettingsView
  saveSettings: SaveSettingsFn
}

export type HarnessExtension = {
  id: string
  render: (ctx: HarnessSectionContext) => ReactNode
}

function LabelWithTip({ label, tip }: { label: string; tip?: string }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <span>{label}</span>
      {tip && (
        <Tip content={tip}>
          <span className="inline-flex text-fg-3 hover:text-fg-2" aria-label={tip}>
            <Info className="size-3.5" />
          </span>
        </Tip>
      )}
    </span>
  )
}

function waitMaxHintText(def: number, min: number, max: number) {
  const L = t.settings.harness.waitMax
  if (def >= 60 && def % 60 === 0) return L.hintHours(def, def / 60, min, max)
  return L.hint(def, min, max)
}

function HarnessCard({
  spec,
  settings,
  existingHolds,
  serverCacheHold,
  saveSettings,
  extensions,
}: {
  spec: HarnessSpec
  settings: SettingsView
  existingHolds: readonly CacheHoldEntry[]
  serverCacheHold: number | undefined
  saveSettings: SaveSettingsFn
  extensions: readonly HarnessExtension[]
}) {
  const qc = useQueryClient()
  const [busy, wrap] = useBusy()
  const L = t.settings.harness
  const name = t.tool[spec.id] ?? spec.id
  const waitLim = spec.capabilities.waitMax
  const idleLim = spec.capabilities.idleOffline
  const serverWait = serverWaitMaxOf(spec, settings.wait_max_by_tool)
  const serverIdle = serverIdleOfflineOf(spec, settings.idle_offline_by_tool)

  const [waitInput, setWaitInput] = useState(serverWait != null ? String(serverWait) : '')
  const [idleInput, setIdleInput] = useState(serverIdle != null ? String(serverIdle) : '')
  const [holdInput, setHoldInput] = useState(serverCacheHold != null ? String(serverCacheHold) : '')

  // 仅在本卡片对应的服务端值变化时同步，避免保存另一张卡片时冲掉当前卡片未保存的输入。
  useEffect(() => {
    setWaitInput(serverWait != null ? String(serverWait) : '')
  }, [serverWait])

  useEffect(() => {
    setIdleInput(serverIdle != null ? String(serverIdle) : '')
  }, [serverIdle])

  useEffect(() => {
    setHoldInput(serverCacheHold != null ? String(serverCacheHold) : '')
  }, [serverCacheHold])

  const waitRes = validateWaitMax(spec, waitInput)
  const idleRes = validateIdleOffline(spec, idleInput)
  const holdRes = validateCacheHold(holdInput, spec.capabilities.cacheHold)
  const waitBad = waitRes != null && !waitRes.ok
  const idleBad = idleRes != null && !idleRes.ok
  const holdBad = !holdRes.ok
  const valid = !waitBad && !idleBad && !holdBad
  const dirty = isHarnessCardDirty(
    spec,
    { waitMax: waitInput, idleOffline: idleLim ? idleInput : undefined, cacheHold: holdInput },
    { waitMax: serverWait, idleOffline: serverIdle, cacheHold: serverCacheHold },
  )

  const save = () =>
    wrap(async () => {
      if (!valid || !dirty) return
      const waitChanged = waitRes != null && waitRes.ok && waitRes.value !== serverWait
      const idleChanged = idleRes != null && idleRes.ok && idleRes.value !== serverIdle
      const holdChanged = holdRes.ok && holdRes.value !== serverCacheHold

      if ((waitChanged && waitRes?.ok) || (idleChanged && idleRes?.ok)) {
        const patch: Partial<SettingsView> = {}
        if (waitChanged && waitRes?.ok) {
          patch.wait_max_by_tool = mergeWaitMaxPatch(settings.wait_max_by_tool, spec.id, waitRes.value)
        }
        if (idleChanged && idleRes?.ok) {
          patch.idle_offline_by_tool = mergeIdleOfflinePatch(settings.idle_offline_by_tool, spec.id, idleRes.value)
        }
        const ok = await saveSettings(patch, false)
        if (!ok) return
      }

      if (holdChanged && holdRes.ok) {
        try {
          await unwrap(
            api.PUT('/api/cache-holds', {
              body: { holds: mergeCacheHolds(existingHolds, { [spec.id]: holdRes.value }) },
            }),
          )
          await qc.invalidateQueries({ queryKey: qk.cacheHolds })
        } catch (e) {
          toast.error(errMsg(e, t.fail.save))
          return
        }
      }

      toast.success(t.common.saved)
    })

  const renderedExtensions = extensions
    .map((ext) => ({ id: ext.id, node: ext.render({ spec, settings, saveSettings }) }))
    .filter((x) => x.node != null)

  return (
    <Card className="space-y-4 p-4 sm:p-5" data-harness-card={spec.id}>
      <div className="flex items-start gap-3">
        <ToolMark tool={spec.id} size="lg" />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="text-[15px] font-semibold text-fg">{name}</h3>
            <Badge tone="neutral">{L.waitMode[spec.capabilities.waitMode]}</Badge>
          </div>
          {L.items[spec.id]?.summary && <p className="mt-1 text-xs leading-relaxed text-fg-3">{L.items[spec.id].summary}</p>}
        </div>
      </div>

      <div className="grid gap-4 sm:grid-cols-2">
        {waitLim && (
          <Field
            label={L.waitMax.label}
            hint={waitBad ? <span className="text-danger">{L.waitMax.rangeErr(waitLim.min, waitLim.max)}</span> : waitMaxHintText(waitLim.def, waitLim.min, waitLim.max)}
          >
            <div className="flex items-center gap-2">
              <div className="w-36 shrink-0">
                <Input
                  type="number"
                  inputMode="numeric"
                  min={waitLim.min}
                  max={waitLim.max}
                  step={1}
                  aria-label={`${name} ${L.waitMax.label}`}
                  value={waitInput}
                  onChange={(e) => setWaitInput(e.target.value)}
                  className="tabular"
                />
              </div>
              <span className="shrink-0 text-sm text-fg-2">{t.common.minuteUnit}</span>
            </div>
          </Field>
        )}

        {idleLim && (
          <Field
            label={L.idleOffline.label}
            hint={
              idleBad ? (
                <span className="text-danger">{L.idleOffline.rangeErr(idleLim.min, idleLim.max)}</span>
              ) : (
                L.idleOffline.hint(idleLim.def, idleLim.def / 60, idleLim.min, idleLim.max)
              )
            }
          >
            <div className="flex items-center gap-2">
              <div className="w-36 shrink-0">
                <Input
                  type="number"
                  inputMode="numeric"
                  min={idleLim.min}
                  max={idleLim.max}
                  step={1}
                  aria-label={`${name} ${L.idleOffline.label}`}
                  value={idleInput}
                  onChange={(e) => setIdleInput(e.target.value)}
                  className="tabular"
                />
              </div>
              <span className="shrink-0 text-sm text-fg-2">{t.common.minuteUnit}</span>
            </div>
          </Field>
        )}

        <Field
          label={<LabelWithTip label={L.cacheHold.label} tip={L.cacheHold.tip} />}
          hint={
            holdBad ? (
              <span className="text-danger">{L.cacheHold.rangeErr(spec.capabilities.cacheHold.min, spec.capabilities.cacheHold.max)}</span>
            ) : spec.capabilities.cacheHold.hasNativeTier ? (
              L.cacheHold.hintNative
            ) : (
              L.cacheHold.hintManual
            )
          }
        >
          <div className="flex items-center gap-2">
            <div className="w-36 shrink-0">
              <Input
                type="number"
                inputMode="numeric"
                min={spec.capabilities.cacheHold.min}
                max={spec.capabilities.cacheHold.max}
                step={1}
                aria-label={`${name} ${L.cacheHold.label}`}
                placeholder={spec.capabilities.cacheHold.hasNativeTier ? L.cacheHold.placeholderNative : L.cacheHold.placeholderManual}
                value={holdInput}
                onChange={(e) => setHoldInput(e.target.value)}
                className="tabular"
              />
            </div>
            <span className="shrink-0 text-sm text-fg-2">{t.common.minuteUnit}</span>
          </div>
        </Field>
      </div>

      <div className="flex justify-end">
        <Button variant="primary" loading={busy} disabled={!dirty || !valid} onClick={save}>
          {t.common.save}
        </Button>
      </div>

      {renderedExtensions.length > 0 && (
        <div className="space-y-4 border-t border-line pt-4" data-harness-extensions={spec.id}>
          {renderedExtensions.map((ext) => (
            <div key={ext.id}>{ext.node}</div>
          ))}
        </div>
      )}

      {/* 关联设备：自动开启类工具列设备开关；DSH 为插件接入，展示各设备状态与 3 步快速指引 */}
      {isAutoTool(spec.id) ? <HarnessDeviceList tool={spec.id} /> : spec.id === 'dsh' && <DshHarnessSection />}
    </Card>
  )
}

function ExtraCacheHoldsCard({
  tools,
  existingHolds,
  holdMap,
}: {
  tools: readonly string[]
  existingHolds: readonly CacheHoldEntry[]
  holdMap: Record<string, number>
}) {
  const qc = useQueryClient()
  const [busy, wrap] = useBusy()
  const L = t.settings.harness
  const [vals, setVals] = useState<Record<string, string>>({})

  const serverSig = tools.map((name) => `${name}:${holdMap[name] ?? ''}`).join('|')
  useEffect(() => {
    setVals(Object.fromEntries(tools.map((name) => [name, holdMap[name] != null ? String(holdMap[name]) : ''])))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serverSig])

  const results = Object.fromEntries(tools.map((name) => [name, validateCacheHold(vals[name] ?? '')]))
  const allValid = tools.every((name) => results[name].ok)
  const dirty = tools.some((name) => {
    const r = results[name]
    return !r.ok || r.value !== holdMap[name]
  })

  const save = () =>
    wrap(async () => {
      if (!allValid || !dirty) return
      const patch: Record<string, number | undefined> = {}
      for (const name of tools) {
        const r = results[name]
        if (r.ok) patch[name] = r.value
      }
      try {
        await unwrap(api.PUT('/api/cache-holds', { body: { holds: mergeCacheHolds(existingHolds, patch) } }))
        await qc.invalidateQueries({ queryKey: qk.cacheHolds })
        toast.success(t.common.saved)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })

  return (
    <Card className="space-y-4 p-4 sm:p-5" data-harness-extra>
      <div>
        <h3 className="text-[15px] font-semibold text-fg">{L.extra.title}</h3>
        <p className="mt-1 text-xs leading-relaxed text-fg-3">{L.extra.hint}</p>
      </div>
      <div className="space-y-3">
        {tools.map((tool) => {
          const r = results[tool]
          const bad = r && !r.ok
          return (
            <Field key={tool} label={t.tool[tool] ?? tool} hint={bad ? <span className="text-danger">{L.cacheHold.rangeErr(CACHE_HOLD_MIN, CACHE_HOLD_MAX)}</span> : undefined}>
              <div className="flex items-center gap-2">
                <div className="w-36 shrink-0">
                  <Input
                    type="number"
                    inputMode="numeric"
                    min={CACHE_HOLD_MIN}
                    max={CACHE_HOLD_MAX}
                    step={1}
                    aria-label={`${t.tool[tool] ?? tool} ${L.cacheHold.label}`}
                    placeholder={L.cacheHold.placeholderManual}
                    value={vals[tool] ?? ''}
                    onChange={(e) => setVals((prev) => ({ ...prev, [tool]: e.target.value }))}
                    className="tabular"
                  />
                </div>
                <span className="shrink-0 text-sm text-fg-2">{t.common.minuteUnit}</span>
              </div>
            </Field>
          )
        })}
      </div>
      <div className="flex justify-end">
        <Button variant="primary" loading={busy} disabled={!dirty || !allValid} onClick={save}>
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
}

function ContextRelaySection({ spec, settings, saveSettings }: HarnessSectionContext) {
  const [busy, wrap] = useBusy()
  const C = t.settings.harness.contextRelay
  const name = t.tool[spec.id] ?? spec.id
  const server = serverContextRelayOf(spec, settings.context_relay_by_tool)

  const [enabled, setEnabled] = useState(server.enabled)
  const [warn, setWarn] = useState(String(server.warn))
  const [advise, setAdvise] = useState(String(server.advise))
  const [limit, setLimit] = useState(String(server.limit))

  const serverSig = `${server.enabled ? 1 : 0}:${server.warn}:${server.advise}:${server.limit}`
  useEffect(() => {
    setEnabled(server.enabled)
    setWarn(String(server.warn))
    setAdvise(String(server.advise))
    setLimit(String(server.limit))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serverSig])

  const draft = { enabled, warn, advise, limit }
  const res = validateContextRelay(draft)
  const dirty = isContextRelayDirty(draft, server)
  const errText = !res.ok
    ? res.code === 'positive'
      ? C.errPositive
      : res.code === 'max'
        ? C.errMax(wan(CONTEXT_RELAY_MAX))
        : C.errOrder
    : ''

  const save = () =>
    wrap(async () => {
      if (!res.ok || !dirty) return
      await saveSettings({ context_relay_by_tool: mergeContextRelayPatch(settings.context_relay_by_tool, spec.id, res.value) })
    })

  const preview = (raw: string) => {
    const n = Number(raw.trim())
    return Number.isFinite(n) && n > 0 ? `${wan(n)} ${C.tokenUnit}` : C.tokenUnit
  }

  return (
    <div className="space-y-3" data-context-relay={spec.id}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h4 className="text-[13.5px] font-semibold text-fg">{C.title}</h4>
          </div>
          <p className="mt-1 text-xs leading-relaxed text-fg-3">{C.intro}</p>
        </div>
        <div className="shrink-0 pt-0.5">
          <Switch checked={enabled} onChange={setEnabled} />
        </div>
      </div>

      <div className={cx('grid grid-cols-1 gap-3 sm:grid-cols-3', !enabled && 'opacity-65')}>
        {(
          [
            { key: 'warn', label: C.warn, val: warn, set: setWarn },
            { key: 'advise', label: C.advise, val: advise, set: setAdvise },
            { key: 'limit', label: C.limit, val: limit, set: setLimit },
          ] as const
        ).map((item) => (
          <Field key={item.key} label={item.label} hint={<span className="tabular">{preview(item.val)}</span>}>
            <Input
              type="number"
              inputMode="numeric"
              min={1}
              max={CONTEXT_RELAY_MAX}
              step={10000}
              aria-label={`${name} ${C.title} ${item.label}`}
              value={item.val}
              onChange={(e) => item.set(e.target.value)}
              className="tabular"
            />
          </Field>
        ))}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className={cx('text-xs', errText ? 'text-danger' : 'text-fg-3')}>{errText || C.hintOrder}</p>
        <Button variant="primary" size="sm" loading={busy} disabled={!dirty || !res.ok} onClick={save}>
          {t.common.save}
        </Button>
      </div>
    </div>
  )
}

const DEFAULT_HARNESS_EXTENSIONS: readonly HarnessExtension[] = [
  {
    id: 'context-relay',
    render: (ctx) => <ContextRelaySection {...ctx} />,
  },
]

export function HarnessSettings({
  saveSettings,
  extensions = [],
}: {
  saveSettings: SaveSettingsFn
  extensions?: readonly HarnessExtension[]
}) {
  const allExtensions = [...DEFAULT_HARNESS_EXTENSIONS, ...extensions]
  const settingsQ = useSettings()
  const holdsQ = useCacheHolds()

  if (settingsQ.isPending || holdsQ.isPending) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-44" />
        <Skeleton className="h-44" />
        <Skeleton className="h-44" />
      </div>
    )
  }

  if (settingsQ.isError || holdsQ.isError) {
    return (
      <ErrorState
        error={settingsQ.error ?? holdsQ.error}
        onRetry={() => {
          void settingsQ.refetch()
          void holdsQ.refetch()
        }}
      />
    )
  }

  const settings = settingsQ.data
  const existingHolds = holdsQ.data?.holds ?? []
  const holdMap = cacheHoldMapOf(existingHolds)
  const extraTools = extraCacheHoldTools(holdsQ.data)

  return (
    <div className="space-y-4" data-harness-settings>
      <p className="text-xs leading-relaxed text-fg-3">{t.settings.harness.intro}</p>
      {HARNESS_SPECS.map((spec) => (
        <HarnessCard
          key={spec.id}
          spec={spec}
          settings={settings}
          existingHolds={existingHolds}
          serverCacheHold={holdMap[spec.id]}
          saveSettings={saveSettings}
          extensions={allExtensions}
        />
      ))}
      {extraTools.length > 0 && <ExtraCacheHoldsCard tools={extraTools} existingHolds={existingHolds} holdMap={holdMap} />}
      <StopAllSection />
    </div>
  )
}
