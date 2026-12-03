import { useState } from 'react'
import { Pin, Plus } from 'lucide-react'
import { toast } from 'sonner'
import type { Arrangement, Session } from '../api/client'
import { useProjects } from '../api/queries'
import { t } from '../i18n'
import { roleName } from '../i18n/roles'
import { arrangeNeedsReason } from '../lib/arrange'
import { Button, Segmented, Textarea, Tip } from '../ui/base'
import { Modal } from '../ui/overlay'
import { Linkify } from '../ui/refmark'
import { useActions } from './actions'
import { DraftField, useDraft } from './draft'
import { PendingCover, schedule } from './verdict'

// 当前安排区块与添加弹窗（R-245 / R-420 / R-481 / R-490）：
//   - R-490（D-6984 方案 A）起不再在工作台顶部单独占一行，而是整合进顶部统一滚动条与展开面板中。
//   - 展开后每条展示：项目名（跨多项目）、内容（Linkify + Tip）、谁记的 · 到期时间 ·「撤销」；撤销走全站统一的 3 秒撤销期（docs/principles.md 第 8 条）。
//   - 右上角「添加」：网页上记一条，默认 24 小时到期，超过 24 小时必填理由（R-481）。

const arrangeKey = (a: Arrangement) => `arrange:${a.code}`

export function fmtArrangeAt(s: string) {
  const d = new Date(s)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function who(a: Arrangement) {
  if (!a.by_session) return t.arrange.byUser
  const name = a.by_title || a.by_session
  return a.by_role ? `${roleName(a.by_role) ?? ''}「${name}」` : `「${name}」`
}

export function AddArrange({ open, onClose, sessions }: { open: boolean; onClose: () => void; sessions: Session[] }) {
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

// ArrangeSection：顶栏统一展开面板里的「当前安排」区（查看全部、添加、3 秒撤销期撤销）。
export function ArrangeSection({ list, multi, onAdd }: { list: Arrangement[]; multi: boolean; onAdd: () => void }) {
  const { revokeArrangement } = useActions()
  const revoke = (a: Arrangement) =>
    schedule(arrangeKey(a), {
      act: 'move',
      label: t.arrange.revokeAct,
      subject: a.code,
      beacon: { method: 'POST', url: `/api/arrangements/${a.code}/revoke`, body: {} },
      commit: async () => !!(await revokeArrangement(a.code)),
    })

  return (
    <section aria-label={t.arrange.title} className="space-y-2">
      <div className="flex items-center justify-between gap-2 px-1">
        <h4 className="flex items-center gap-1.5 text-[13px] font-semibold text-fg-2">
          <Pin className="size-3.5 text-accent" />
          <span>{t.arrange.title}</span>
          {list.length > 0 && <span className="text-xs font-normal text-fg-3 tabular">{t.arrange.count(list.length)}</span>}
        </h4>
        <Button size="sm" variant="ghost" onClick={onAdd}>
          <Plus className="size-3.5" />
          {t.arrange.add}
        </Button>
      </div>
      {list.length === 0 ? (
        <div className="rounded-xl bg-surface px-3.5 py-2.5 text-[13px] text-fg-3 shadow-xs">{t.arrange.empty}</div>
      ) : (
        <ul className="divide-y divide-line overflow-hidden rounded-xl bg-surface shadow-xs">
          {list.map((a) => {
            const expiry = a.expires_at ? t.arrange.until_(fmtArrangeAt(a.expires_at)) : t.arrange.forever
            return (
              <li key={a.code} className="relative flex min-h-9 min-w-0 items-start gap-2 py-2 pr-1.5 pl-3.5 text-[13px] md:items-center">
                <Pin className="mt-1 size-3.5 shrink-0 text-accent md:mt-0" />
                <div className="flex min-w-0 flex-1 flex-col gap-0.5 md:flex-row md:items-center md:gap-2">
                  {multi && a.project_name && <span className="hidden shrink-0 text-xs text-fg-3 md:inline">{a.project_name}</span>}
                  <Tip content={a.reason ? `${a.text}\n${t.arrange.reasonTip(a.reason)}` : a.text} truncated>
                    <span className="min-w-0 break-words text-fg md:flex-1 md:truncate">
                      <Linkify text={a.text} />
                    </span>
                  </Tip>
                  <span className="text-xs text-fg-3 tabular md:shrink-0">
                    {multi && a.project_name && (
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
      )}
    </section>
  )
}
