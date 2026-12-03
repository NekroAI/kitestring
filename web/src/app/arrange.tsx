import { useEffect, useId, useState } from 'react'
import { ChevronDown, Pin, Plus } from 'lucide-react'
import { toast } from 'sonner'
import type { Arrangement, Session } from '../api/client'
import { useArrangements, useProjects } from '../api/queries'
import { t } from '../i18n'
import { roleName } from '../i18n/roles'
import { arrangeNeedsReason, arrangeStripState, previewTip } from '../lib/arrange'
import { cx } from '../lib/util'
import { Button, Segmented, Textarea, Tip } from '../ui/base'
import { Collapse } from '../ui/motion'
import { Modal } from '../ui/overlay'
import { Linkify } from '../ui/refmark'
import { useActions } from './actions'
import { DraftField, useDraft } from './draft'
import { PendingCover, schedule, usePendingMap } from './verdict'

// 当前安排条（R-245 / R-420）：工作台简报条下方的一条小条，列各项目生效中的安排（用户口头交代的临时安排，如「额度紧，做完这几条就停」「这次可以 push」）。
//   - 默认折叠为单行（h-9），避免多条安排把下方工作台主内容往下顶；点击整行或右侧箭头平滑展开全部条目
//   - 展开后每条展示：项目名（跨多项目）、内容（Linkify + Tip）、谁记的 · 到期时间 ·「撤销」；撤销走全站统一的 3 秒撤销期（docs/principles.md 第 8 条）
//   - 右边「添加」：你在网页上也能记一条，署名是你；接任主调度 / 主助理的会话从纸鸢读到，不靠交接转述
//   - 留痕不删：撤销 / 到期的不再显示，记录还在

const arrangeKey = (a: Arrangement) => `arrange:${a.code}`

function fmtAt(s: string) {
  const d = new Date(s)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function who(a: Arrangement) {
  if (!a.by_session) return t.arrange.byUser
  const name = a.by_title || a.by_session
  return a.by_role ? `${roleName(a.by_role) ?? ''}「${name}」` : `「${name}」`
}

function AddArrange({ open, onClose, sessions }: { open: boolean; onClose: () => void; sessions: Session[] }) {
  const { addArrangement } = useActions()
  // 可选的项目：工作台上有会话的（没隐藏的）；默认记到有主调度 / 主助理在线的那个项目
  const all = (useProjects().data?.projects ?? []).filter((p) => !p.hidden)
  const used = new Set(sessions.map((s) => s.project_id).filter(Boolean))
  const projects = all.some((p) => used.has(p.id)) ? all.filter((p) => used.has(p.id)) : all
  const live = sessions.find((s) => (s.role === 'pm' || s.role === 'aide') && s.state !== 'ended' && s.project_id)?.project_id
  const dr = useDraft<{ text: string }>('arrange:new', { text: '' }, undefined, open)
  const [pid, setPid] = useState('')
  const [until, setUntil] = useState('24h')
  const [reason, setReason] = useState('')
  const [busy, setBusy] = useState(false)
  const project = pid || live || projects[0]?.id || ''
  const needsReason = arrangeNeedsReason(until)
  const canSave = !busy && !!dr.value.text.trim() && !!project && (!needsReason || !!reason.trim())
  const go = async () => {
    const text = dr.value.text.trim()
    const cleanReason = reason.trim()
    if (!text || !project || (needsReason && !cleanReason)) return
    setBusy(true)
    const r = await addArrangement({ project_id: project, text, until, reason: needsReason ? cleanReason : undefined })
    setBusy(false)
    if (r) {
      dr.drop()
      setUntil('24h')
      setReason('')
      toast.success(t.arrange.saved)
      onClose()
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.arrange.addTitle}
      description={t.arrange.addIntro}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button variant="primary" disabled={!canSave} onClick={go}>
            {t.arrange.save}
          </Button>
        </>
      }
    >
      <div className="space-y-4 pb-1">
        {projects.length > 1 && (
          <section className="space-y-1.5">
            <h4 className="text-[13px] font-medium text-fg-2">{t.arrange.project}</h4>
            <select
              value={project}
              onChange={(e) => setPid(e.target.value)}
              className="block h-9 w-full min-w-0 rounded-lg border border-line bg-surface px-3 text-sm text-fg shadow-xs hover:border-line-strong focus:border-accent focus:outline-none"
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </section>
        )}
        <section className="space-y-1.5">
          <h4 className="text-[13px] font-medium text-fg-2">{t.arrange.text}</h4>
          <DraftField h={dr}>{(pad) => <Textarea value={dr.value.text} onChange={(e) => dr.set({ text: e.target.value })} placeholder={t.arrange.placeholder} maxLength={200} minRows={2} autoFocus className={pad} />}</DraftField>
          <p className="text-xs leading-relaxed text-fg-3">{t.arrange.textHint}</p>
        </section>
        <section className="space-y-1.5">
          <h4 className="text-[13px] font-medium text-fg-2">{t.arrange.until}</h4>
          <Segmented value={until} onChange={setUntil} options={t.arrange.untils} />
        </section>
        {needsReason && (
          <section className="space-y-1.5">
            <h4 className="text-[13px] font-medium text-fg-2">{t.arrange.reason}</h4>
            <Textarea value={reason} onChange={(e) => setReason(e.target.value)} placeholder={t.arrange.reasonPlaceholder} maxLength={200} minRows={2} />
          </section>
        )}
      </div>
    </Modal>
  )
}

export function ArrangeStrip({ sessions, className }: { sessions: Session[]; className?: string }) {
  const q = useArrangements()
  const { revokeArrangement } = useActions()
  const pend = usePendingMap()
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState(false)
  const panelId = useId()
  const { list, multi, head, expanded } = arrangeStripState(q.data ?? [], pend, open)
  useEffect(() => {
    if (list.length === 0 && open) setOpen(false)
  }, [list.length, open])
  const revoke = (a: Arrangement) =>
    schedule(arrangeKey(a), {
      act: 'move',
      label: t.arrange.revokeAct,
      subject: a.code,
      beacon: { method: 'POST', url: `/api/arrangements/${a.code}/revoke`, body: {} },
      commit: async () => !!(await revokeArrangement(a.code)),
    })
  if (q.isPending) return null
  const add = (
    <Button
      size="sm"
      variant="ghost"
      className="shrink-0"
      onClick={(e) => {
        e.stopPropagation()
        setAdding(true)
      }}
    >
      <Plus className="size-3.5" />
      {t.arrange.add}
    </Button>
  )
  const toggle = () => setOpen((v) => !v)
  return (
    <section aria-label={t.arrange.title} className={cx('min-w-0 overflow-hidden rounded-xl bg-surface shadow-card', className)}>
      {list.length === 0 ? (
        <div className="flex h-9 min-w-0 items-center gap-2 pr-1.5 pl-3.5 text-[12.5px]">
          <Pin className="size-3.5 shrink-0 text-fg-3" />
          <span className="shrink-0 font-medium text-fg-2">{t.arrange.title}</span>
          <span className="min-w-0 flex-1 truncate text-fg-3">{t.arrange.empty}</span>
          {add}
        </div>
      ) : (
        <>
          <div className="flex h-9 min-w-0 items-center gap-1 pr-1.5 pl-3.5 text-[13px]">
            <button type="button" onClick={toggle} aria-expanded={expanded} aria-controls={panelId} className="flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2 text-left">
              <Pin className="size-3.5 shrink-0 text-accent" />
              <span className="flex shrink-0 items-baseline gap-1.5">
                <span className="font-medium text-fg-2">{t.arrange.title}</span>
                <span className="text-xs text-fg-3 tabular">
                  {t.common.sep.trimStart()}
                  {t.arrange.count(list.length)}
                </span>
              </span>
              {!expanded && head ? (
                <>
                  {multi && <span className="shrink-0 text-xs text-fg-3 max-sm:hidden">{head.project_name}</span>}
                  <Tip content={previewTip(head, multi, t.common.sep)} truncated>
                    <span className="min-w-0 flex-1 truncate text-fg">
                      <Linkify text={head.text} />
                    </span>
                  </Tip>
                </>
              ) : (
                <span className="min-w-0 flex-1" />
              )}
            </button>
            {add}
            <button
              type="button"
              onClick={toggle}
              aria-expanded={expanded}
              aria-controls={panelId}
              aria-label={expanded ? t.arrange.collapse : t.arrange.expand}
              className="flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg-2 hover:bg-hover/60"
            >
              <ChevronDown className={cx('size-4 transition-transform', expanded && 'rotate-180')} />
            </button>
          </div>
          <Collapse show={expanded}>
            <ul id={panelId} className="divide-y divide-line border-t border-line">
              {list.map((a) => {
                const expiry = a.expires_at ? t.arrange.until_(fmtAt(a.expires_at)) : t.arrange.forever
                return (
                  <li key={a.code} className="relative flex min-h-9 min-w-0 items-start gap-2 py-2 pr-1.5 pl-3.5 text-[13px] md:h-9 md:items-center md:py-0">
                    <Pin className="mt-1 size-3.5 shrink-0 text-accent md:mt-0" />
                    <div className="flex min-w-0 flex-1 flex-col gap-0.5 md:flex-row md:items-center md:gap-2">
                      {multi && <span className="hidden shrink-0 text-xs text-fg-3 md:inline">{a.project_name}</span>}
                      <Tip content={a.reason ? `${a.text}\n${t.arrange.reasonTip(a.reason)}` : a.text} truncated>
                        <span className="min-w-0 break-words text-fg md:flex-1 md:truncate">
                          <Linkify text={a.text} />
                        </span>
                      </Tip>
                      <span className="text-xs text-fg-3 tabular md:shrink-0">
                        {multi && (
                          <span className="md:hidden">
                            {a.project_name}
                            {t.common.sep}
                          </span>
                        )}
                        {who(a)}
                        {t.common.sep}
                        {expiry}
                      </span>
                    </div>
                    <Button size="sm" variant="ghost" className="shrink-0" onClick={() => revoke(a)}>
                      {t.arrange.revoke}
                    </Button>
                    <PendingCover k={arrangeKey(a)} />
                  </li>
                )
              })}
            </ul>
          </Collapse>
        </>
      )}
      <AddArrange open={adding} onClose={() => setAdding(false)} sessions={sessions} />
    </section>
  )
}
