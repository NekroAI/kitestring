import { useEffect, useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Bell, BellRing, Box, CheckCircle2, ChevronDown, ChevronRight, Share2, FileText, FolderGit2, History, Info, KeyRound, LogOut, MessageSquareText, Monitor, MonitorSmartphone, Moon, Palette, Pencil, Plus, RotateCcw, ScrollText, Send, Smartphone, Sparkles, Sun, SunMoon, Tag, Trash2, User, XCircle, type LucideIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Schemas, type Device, type NotifyConfig, type SettingsView, type Workspace } from '../api/client'
import { qk, useDevices, useProjects, useCacheHolds, usePush, useSettings, useTokenPrices, useShareComments } from '../api/queries'
import { disablePush, enablePush, pushState, type PushState } from '../lib/push'
import { accelConfiguredBase, useAccel } from '../lib/accel'
import { passkeySupported, registerPasskey } from '../lib/passkey'
import { t } from '../i18n'
import { absTime, cx, relTime, useNow } from '../lib/util'
import { useTheme, type ThemePref } from '../lib/theme'
import { usePenOnly } from '../ui/annotate'
import { roleNameIn, useRoleLang, type RoleLang } from '../i18n/roles'
import { RoleTag } from '../ui/marks'
import { Badge, Button, Card, Empty, ErrorState, Field, Input, PageHeader, Segmented, Skeleton, Switch, Textarea, Tip } from '../ui/base'
import { Modal, useConfirm } from '../ui/overlay'
import { useActions, useBusy } from '../app/actions'
import { DeviceGuide } from '../app/deviceGuide'
import { canMaskText, secretInputProps } from '../lib/secrets'
import { fmtSize } from '../lib/files'

type Tab = 'devices' | 'notify' | 'prompts' | 'ai' | 'appearance' | 'account'
const tabs: { id: Tab; icon: LucideIcon }[] = [
  { id: 'devices', icon: Monitor },
  { id: 'notify', icon: Bell },
  { id: 'prompts', icon: ScrollText },
  { id: 'ai', icon: Sparkles },
  { id: 'appearance', icon: Palette },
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

function Devices() {
  const now = useNow()
  const q = useDevices()
  const { createDevice, revokeDevice, deleteDevice } = useActions()
  const confirm = useConfirm()
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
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
          q.data.map((d) => (
            <Row key={d.id} className={cx(d.revoked && 'opacity-55')}>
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
              </div>
              {!d.revoked && !d.online && !d.last_seen && (
                <Button size="sm" variant="ghost" className="text-fg-2" onClick={() => setGuide({ id: d.id, name: d.name, token: null })}>
                  {t.settings.devices.guide}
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
          ))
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
  if (!u.calls) return <div className="text-fg-3 tabular">—</div>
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
      <TokenPricesGroup />
      <CacheHoldsGroup />
    </>
  )
}

// 缓存保留时长（R-207，选填）：默认不填。拿不到缓存档位的来源（Codex、去掉了用量字段的转接）不显示缓存余温，
// 在这里填了大概的保留时长才按它估算，界面标「按你设置的时长估算」。取得到档位的会话仍按实际档位算。
function CacheHoldsGroup() {
  const q = useCacheHolds()
  const qc = useQueryClient()
  const [busy, wrap] = useBusy()
  const [vals, setVals] = useState<Record<string, string>>({})
  const L = t.settings.hold
  const fromServer = () => {
    const d = q.data
    const by = new Map((d?.holds ?? []).map((h) => [h.tool, h.minutes]))
    const names = [...new Set([...(d?.tools ?? []), ...by.keys()])]
    return Object.fromEntries(names.map((n) => [n, by.has(n) ? String(by.get(n)) : '']))
  }
  useEffect(() => {
    setVals(fromServer())
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q.data])
  const num = (v: string) => (v.trim() === '' || !Number.isFinite(Number(v)) || Number(v) < 1 ? undefined : Math.min(10080, Math.round(Number(v))))
  const dirty = JSON.stringify(vals) !== JSON.stringify(fromServer())
  const names = Object.keys(vals)
  const save = () =>
    wrap(async () => {
      try {
        await unwrap(api.PUT('/api/cache-holds', { body: { holds: names.filter((n) => num(vals[n]) != null).map((n) => ({ tool: n, minutes: num(vals[n])! })) } }))
        await qc.invalidateQueries({ queryKey: qk.cacheHolds })
        toast.success(t.common.saved)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })
  return (
    <Group title={L.title} hint={L.hint}>
      <Card className="space-y-3 p-4 sm:p-5" data-cache-holds>
        {q.isPending ? (
          <Skeleton className="h-16" />
        ) : names.length === 0 ? (
          <p className="text-[13px] text-fg-3">{L.empty}</p>
        ) : (
          <div className="space-y-2">
            {names.map((n) => (
              <div key={n} className="flex items-center gap-3">
                <span className="min-w-0 flex-1 truncate text-[13px] text-fg">{t.tool[n] ?? n}</span>
                <div className="w-40 shrink-0">
                  <Input type="number" inputMode="numeric" min={1} max={10080} step={1} aria-label={`${t.tool[n] ?? n} ${L.minutes}`} placeholder={L.placeholder} value={vals[n] ?? ''} onChange={(e) => setVals({ ...vals, [n]: e.target.value })} className="h-8 tabular" />
                </div>
                <span className="w-8 text-[12px] text-fg-3">{t.common.minuteUnit}</span>
              </div>
            ))}
          </div>
        )}
        <div className="flex">
          <Button variant="primary" className="ml-auto" loading={busy} disabled={!dirty} onClick={save}>
            {t.common.save}
          </Button>
        </div>
      </Card>
    </Group>
  )
}

// 模型价格（R-206，选填）：默认不填、不显示金额。每个模型四项（每百万 token）都填了，泳道标签和悬停里才附金额；
// 没填全的这一行写明不显示金额，不替用户猜缺的项。模型列表 = 近 30 天用到的 + 已经填过的 + 手动添加的。
type PriceKey = 'in' | 'out' | 'cw' | 'cr'
const priceKeys: PriceKey[] = ['in', 'out', 'cw', 'cr']
type PriceRow = { model: string } & Record<PriceKey, string>

function TokenPricesGroup() {
  const q = useTokenPrices()
  const qc = useQueryClient()
  const [busy, wrap] = useBusy()
  const [rows, setRows] = useState<PriceRow[]>([])
  const [cur, setCur] = useState('')
  const [extra, setExtra] = useState('')
  const L = t.settings.prices
  const fromServer = () => {
    const d = q.data
    if (!d) return { rows: [] as PriceRow[], cur: '' }
    const by = new Map((d.prices ?? []).map((p) => [p.model, p]))
    const names = [...new Set([...(d.models ?? []), ...by.keys()])]
    const str = (v?: number) => (v == null ? '' : String(v))
    return { rows: names.map((m) => ({ model: m, in: str(by.get(m)?.in), out: str(by.get(m)?.out), cw: str(by.get(m)?.cw), cr: str(by.get(m)?.cr) })), cur: d.currency ?? '' }
  }
  useEffect(() => {
    const f = fromServer()
    setRows(f.rows)
    setCur(f.cur)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q.data])
  const num = (v: string) => (v.trim() === '' || !Number.isFinite(Number(v)) || Number(v) < 0 ? undefined : Number(v))
  const filled = (r: PriceRow) => priceKeys.filter((k) => num(r[k]) != null).length
  const base = fromServer()
  const dirty = cur !== base.cur || JSON.stringify(rows) !== JSON.stringify(base.rows)
  const set = (i: number, k: PriceKey, v: string) => setRows(rows.map((r, j) => (j === i ? { ...r, [k]: v } : r)))
  const save = () =>
    wrap(async () => {
      try {
        await unwrap(api.PUT('/api/token-prices', { body: { currency: cur.trim(), prices: rows.filter((r) => filled(r) > 0).map((r) => ({ model: r.model, in: num(r.in), out: num(r.out), cw: num(r.cw), cr: num(r.cr) })) } }))
        await qc.invalidateQueries({ queryKey: qk.tokenPrices })
        toast.success(t.common.saved)
      } catch (e) {
        toast.error(errMsg(e, t.fail.save))
      }
    })
  const add = () => {
    const m = extra.trim()
    if (!m || rows.some((r) => r.model === m)) return setExtra('')
    setRows([...rows, { model: m, in: '', out: '', cw: '', cr: '' }])
    setExtra('')
  }
  return (
    <Group title={L.title} hint={L.hint}>
      <Card className="space-y-3 p-4 sm:p-5" data-token-prices>
        <div className="flex flex-wrap items-end gap-3">
          <p className="min-w-0 flex-1 text-xs text-fg-3">{L.unit}</p>
          <Field label={L.currency} className="w-24">
            <Input value={cur} maxLength={8} placeholder="$" onChange={(e) => setCur(e.target.value)} />
          </Field>
        </div>
        {q.isPending ? (
          <Skeleton className="h-24" />
        ) : rows.length === 0 ? (
          <p className="text-[13px] text-fg-3">{L.empty}</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[560px] text-[13px]">
              <thead>
                <tr className="text-left text-[12px] text-fg-3">
                  <th className="py-1.5 pr-3 font-medium">{L.model}</th>
                  {priceKeys.map((k) => (
                    <th key={k} className="w-24 px-1 py-1.5 font-medium">
                      {L.cols[k]}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {rows.map((r, i) => {
                  const n = filled(r)
                  return (
                    <tr key={r.model} className="border-t border-line align-top">
                      <td className="py-2 pr-3">
                        <div className="truncate font-mono text-[12.5px] text-fg">{r.model}</div>
                        {n > 0 && n < 4 && <div className="mt-0.5 text-[11.5px] text-wait">{L.incomplete}</div>}
                      </td>
                      {priceKeys.map((k) => (
                        <td key={k} className="px-1 py-1.5">
                          <Input type="number" inputMode="decimal" min={0} step="any" aria-label={`${r.model} ${L.cols[k]}`} value={r[k]} onChange={(e) => set(i, k, e.target.value)} className="h-8 tabular" />
                        </td>
                      ))}
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Input value={extra} placeholder={L.addPlaceholder} onChange={(e) => setExtra(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && add()} className="h-8 max-w-64 min-w-0 flex-1" />
          <Button size="sm" variant="ghost" disabled={!extra.trim()} onClick={add}>
            <Plus className="size-4" />
            {L.add}
          </Button>
          <Button variant="primary" className="ml-auto" loading={busy} disabled={!dirty} onClick={save}>
            {t.common.save}
          </Button>
        </div>
      </Card>
    </Group>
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

// 各工具单次待命时长（R-419）：收口到全局设置，所有项目共用；常驻会话仍受项目「空等下线时长」约束。
const WAIT_MAX_TOOLS = [
  { key: 'claude', def: 55, min: 5, max: 720 },
  { key: 'codex', def: 480, min: 5, max: 1440 },
  { key: 'agy', def: 480, min: 5, max: 1440 },
] as const

type WaitMaxKey = (typeof WAIT_MAX_TOOLS)[number]['key']

function WaitMaxLimits() {
  const q = useSettings()
  const save = useSaveSettings()
  const [busy, wrap] = useBusy()
  const [v, setV] = useState<Record<WaitMaxKey, string>>({ claude: '', codex: '', agy: '' })
  useEffect(() => {
    if (!q.data) return
    const m = q.data.wait_max_by_tool ?? {}
    setV({
      claude: String(m.claude ?? 55),
      codex: String(m.codex ?? 480),
      agy: String(m.agy ?? 480),
    })
  }, [q.data])

  const parsed = (k: WaitMaxKey) => {
    const raw = v[k].trim()
    if (!/^\d+$/.test(raw)) return NaN
    return Number(raw)
  }
  const cur = (k: WaitMaxKey, def: number) => q.data?.wait_max_by_tool?.[k] ?? def
  const invalid = (k: WaitMaxKey, min: number, max: number) => {
    const n = parsed(k)
    return !Number.isFinite(n) || n < min || n > max
  }
  const allValid = WAIT_MAX_TOOLS.every((x) => !invalid(x.key, x.min, x.max))
  const dirty = !!q.data && WAIT_MAX_TOOLS.some((x) => parsed(x.key) !== cur(x.key, x.def))
  const L = t.settings.account.waitMax

  return (
    <Card className="space-y-4 p-4 sm:p-5" data-testid="wait-max-card">
      <div>
        <div className="text-sm font-semibold text-fg">{L.title}</div>
        <p className="mt-1 text-xs text-fg-3">{L.hint}</p>
      </div>
      <div className="space-y-4">
        {WAIT_MAX_TOOLS.map((x) => {
          const item = L.tools[x.key]
          const bad = v[x.key] !== '' && invalid(x.key, x.min, x.max)
          return (
            <Field
              key={x.key}
              label={item.label}
              hint={bad ? <span className="text-danger">{L.rangeErr(x.min, x.max)}</span> : item.hint}
            >
              <div className="flex items-center gap-2">
                <div className="w-28 shrink-0">
                  <Input
                    type="number"
                    inputMode="numeric"
                    min={x.min}
                    max={x.max}
                    aria-label={item.label}
                    value={v[x.key]}
                    onChange={(e) => setV((prev) => ({ ...prev, [x.key]: e.target.value }))}
                  />
                </div>
                <span className="shrink-0 text-sm text-fg-2">{L.minutes}</span>
              </div>
            </Field>
          )
        })}
        <div className="rounded-lg border border-line bg-bg/50 px-3 py-2.5">
          <div className="text-[13px] font-medium text-fg-2">{L.dsh.label}</div>
          <p className="mt-0.5 text-xs leading-relaxed text-fg-3">{L.dsh.note}</p>
        </div>
      </div>
      <div className="flex justify-end">
        <Button
          variant="primary"
          loading={busy}
          disabled={!dirty || !allValid}
          onClick={() =>
            wrap(() =>
              save({
                wait_max_by_tool: {
                  claude: parsed('claude'),
                  codex: parsed('codex'),
                  agy: parsed('agy'),
                },
              }),
            )
          }
        >
          {t.common.save}
        </Button>
      </div>
    </Card>
  )
}

// 加速地址（R-369）：同一个 Hub 的另一条入口，可用时大文件从它加载；下面一行显示本机这次是否经它加载
function AccelUrl() {
  const q = useSettings()
  const save = useSaveSettings()
  const [url, setUrl] = useState('')
  const [busy, wrap] = useBusy()
  const state = useAccel()
  const saved = q.data?.accel_url ?? ''
  useEffect(() => {
    if (q.data) setUrl(q.data.accel_url)
  }, [q.data])
  const T = t.settings.account.accel
  // 本机状态只在这次页面加载时的地址与已保存的一致时显示；改过地址要刷新后才生效
  const changed = saved !== accelConfiguredBase()
  return (
    <Field className="mt-4" label={<Label hint={T.tip}>{T.label}</Label>}>
      <div className="flex gap-2">
        <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://accel.example.com:8443" className="font-mono" />
        <Button loading={busy} disabled={url.trim() === saved} onClick={() => wrap(() => save({ accel_url: url.trim() }, T.saved))}>
          {t.common.save}
        </Button>
      </div>
      {saved && (
        <p className="mt-1.5 text-xs text-fg-3">{changed ? T.reload : state === 'on' ? T.on : T.down}</p>
      )}
    </Field>
  )
}

function Account({ version }: { version: string }) {
  const q = useSettings()
  const save = useSaveSettings()
  const { logout } = useActions()
  const [url, setUrl] = useState('')
  const [pw, setPw] = useState({ old: '', next: '' })
  const [busy, wrap] = useBusy()
  const [busy2, wrap2] = useBusy()
  useEffect(() => {
    if (q.data) setUrl(q.data.public_url)
  }, [q.data])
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
      <Card className="p-4 sm:p-5">
        <Field label={<Label hint={t.settings.account.publicUrlTip}>{t.settings.account.publicUrl}</Label>}>
          <div className="flex gap-2">
            <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://ks.example.com" className="font-mono" />
            <Button loading={busy} disabled={url === q.data?.public_url} onClick={() => wrap(() => save({ public_url: url.trim() }))}>
              {t.common.save}
            </Button>
          </div>
        </Field>
        <AccelUrl />
      </Card>
      <Storage />
      <UploadLimits />
      <DevRequestLimit />
      <CompactLimit />
      <WaitMaxLimits />
      <Passkeys />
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
      <div className="flex items-center justify-between">
        <span className="text-xs text-fg-3">{t.settings.account.version(version)}</span>
        <Button variant="danger" icon={<LogOut className="size-4" />} onClick={() => void logout()}>
          {t.settings.account.logout}
        </Button>
      </div>
    </div>
  )
}

export default function SettingsPage({ version }: { version: string }) {
  const [params, setParams] = useSearchParams()
  const guests = useShareComments().data?.length ?? 0 // 待收的访客留言（R-281），手机入口旁显示
  const tab = (tabs.find((x) => x.id === params.get('tab'))?.id ?? 'devices') as Tab
  const go = (id: Tab) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.set('tab', id)
      return n
    })
  const body: Record<Tab, ReactNode> = {
    devices: <Devices />,
    notify: <Notify />,
    prompts: <RolePrompts />,
    ai: <AI />,
    appearance: <Appearance />,
    account: <Account version={version} />,
  }
  return (
    <>
      <PageHeader title={t.settings.title} />
      {/* 手机底部导航保持 5 格，「分享」（R-281）从这里进入；桌面在侧边栏 */}
      <Link to="/shares" className="mb-4 flex h-12 items-center gap-2.5 rounded-2xl border border-line bg-surface px-4 text-sm font-medium text-fg shadow-card transition active:bg-hover lg:hidden">
        <Share2 className="size-[18px] shrink-0 text-fg-3" />
        <span className="flex-1">{t.nav.shares}</span>
        {guests > 0 && (
          <span aria-label={t.share.inbox.pending(guests)} className="flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-wait px-1 text-[11px] font-semibold text-white tabular dark:text-bg">
            {guests}
          </span>
        )}
        <ChevronRight className="size-4 text-fg-3" />
      </Link>
      {/* 「凭据」（R-295）同样只在桌面侧边栏，手机从这里进入 */}
      <Link to="/secrets" className="mb-4 flex h-12 items-center gap-2.5 rounded-2xl border border-line bg-surface px-4 text-sm font-medium text-fg shadow-card transition active:bg-hover lg:hidden">
        <KeyRound className="size-[18px] shrink-0 text-fg-3" />
        <span className="flex-1">{t.nav.secrets}</span>
        <ChevronRight className="size-4 text-fg-3" />
      </Link>
      {/* 「资源库」（R-351）同样只在桌面侧边栏，手机从这里进入 */}
      <Link to="/assets" className="mb-4 flex h-12 items-center gap-2.5 rounded-2xl border border-line bg-surface px-4 text-sm font-medium text-fg shadow-card transition active:bg-hover lg:hidden">
        <Box className="size-[18px] shrink-0 text-fg-3" />
        <span className="flex-1">{t.nav.assets}</span>
        <ChevronRight className="size-4 text-fg-3" />
      </Link>
      <div className="-mx-4 mb-5 overflow-x-auto px-4 lg:hidden">
        <Segmented size="sm" value={tab} onChange={go} options={tabs.map((x) => ({ value: x.id, label: t.settings.sections[x.id] }))} />
      </div>
      <div className="grid grid-cols-1 gap-10 lg:grid-cols-[200px_minmax(0,1fr)]">
        <nav className="hidden space-y-0.5 lg:block">
          {tabs.map((x) => (
            <button key={x.id} onClick={() => go(x.id)} className={cx('flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-sm font-medium transition-colors', tab === x.id ? 'bg-surface text-fg shadow-xs' : 'text-fg-2 hover:bg-hover hover:text-fg')}>
              <x.icon className="size-[18px] shrink-0 text-fg-3" />
              {t.settings.sections[x.id]}
            </button>
          ))}
        </nav>
        <div key={tab} className="rise min-w-0 max-w-3xl">
          <h2 className="mb-4 hidden text-lg font-semibold text-fg lg:block">{t.settings.sections[tab]}</h2>
          {body[tab]}
        </div>
      </div>
    </>
  )
}
