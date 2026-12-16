import { useRef, useState } from 'react'
import { ArrowUp, ClipboardList, Maximize2, Plus } from 'lucide-react'
import type { Session } from '../api/client'
import { useRequirements } from '../api/queries'
import { t } from '../i18n'
import { cx, useDesktop } from '../lib/util'
import { Button, Textarea, Tip } from '../ui/base'
import { AttachZone, useUploading, type FileRef } from '../ui/attach'
import { Menu } from '../ui/overlay'
import { displayState } from '../ui/marks'
import { ReqGlyph } from '../ui/refmark'
import { useActions, useBusy } from './actions'
import { useAssign } from './assign'
import { isMemberRole, offlineOf } from './compact'
import { isManagedSession } from '../lib/stuck'
import { DraftField, DraftHint, useDraft } from './draft'
import { shouldOfferFullscreenEdit, useComposerMaxHeight } from '../mobile/composer/sizing'
import { FullscreenEditor } from '../mobile/components/FullscreenEditor'
import { MOBILE_TEXTAREA_CLS, MOBILE_TEXTAREA_TIGHT_CLS, MobileAttachButton, MobileInputShell } from '../mobile/components/MobileInputShell'

// canMessage：会话面板上能不能直接给它发一句话——没结束、没被接任卸任的会话都能发；
// 送达方式同留言：挂着 ks wait 时立刻叫醒，在跑时排到下一轮，已交接下线的排队等新会话接任（R-273）。
export const canMessage = (s: Session) => s.state !== 'ended' && !s.retired_at

// sendHint：输入框里写的「发出后会怎样」，按会话现在的状态（只认记录：待命 / 在跑 / 已下线）。
export function sendHint(s: Session): string {
  if (!canMessage(s)) return t.turns.phEnded
  if (offlineOf(s)) return isMemberRole(s.role) ? t.turns.phOffline : t.turns.phOfflinePlain
  const ds = displayState(s)
  if (ds === 'parked') return t.turns.phParked
  // 纸鸢托管的 agy 会话：网页上发的消息由设备直接送进会话，空闲时开始新的一轮，本轮进行中并进这一轮、做完当前这一步就处理（R-665、R-678）
  if (isManagedSession(s) && s.tool === 'agy') return t.turns.phParked
  if (ds === 'running' || ds === 'background' || ds === 'waiting_approval' || ds === 'waiting_answer') return t.turns.phBusy
  // 纸鸢托管的 Codex 会话没有终端，未待命时消息送不进去（R-678）
  if (isManagedSession(s)) return t.turns.phManagedCodexIdle
  return t.turns.phIdle
}

const rank: Record<string, number> = { P0: 0, P1: 1, P2: 2, P3: 3 }

// GiveButton：输入框左侧「交需求」——交一条需求给它开工，或新建一条交给它。
function GiveButton({ s, onNew }: { s: Session; onNew: () => void }) {
  const reqs = useRequirements()
  const assign = useAssign()
  const [open, setOpen] = useState(false)
  // 能交给它开工的需求：没做完、没锁在计划后面阶段、不是它已经在做的；同项目、高优先级排前面
  const givable = (reqs.data ?? [])
    .filter((r) => ['draft', 'ready', 'in_progress', 'blocked'].includes(r.status) && r.stage_status !== 'locked' && !(r.status === 'in_progress' && r.sessions.includes(s.key)) && r.offered_to !== s.key)
    .sort((a, b) => Number(b.project_id === s.project_id) - Number(a.project_id === s.project_id) || (rank[a.priority] ?? 9) - (rank[b.priority] ?? 9) || a.code.localeCompare(b.code, undefined, { numeric: true }))
  return (
    <Menu
      align="start"
      width="min-w-[300px]"
      open={open}
      onOpenChange={setOpen}
      trigger={
        <span className="inline-flex">
          <Tip content={t.turns.giveTip}>
            <Button size="icon" variant="ghost" aria-label={t.turns.give} className="shrink-0 text-fg-2 pointer-coarse:size-11">
              <ClipboardList className="size-[18px]" />
            </Button>
          </Tip>
        </span>
      }
      items={[
        { label: t.turns.giveNew, icon: <Plus className="size-3.5" />, onSelect: onNew },
        ...(givable.length ? [{ type: 'separator' as const }, { type: 'label' as const, label: t.session.givePick }] : []),
        ...givable.slice(0, 30).map((r) => ({
          label: `${r.code} ${r.title}`,
          icon: <ReqGlyph status={r.status} />,
          hint: [t.reqStatus[r.status], r.priority, r.project_id !== s.project_id && r.project_name].filter(Boolean).join(t.common.sep),
          onSelect: () => void assign(r.code, s, { projectId: r.project_id, reselect: () => setOpen(true) }),
        })),
      ]}
    />
  )
}

// MessageBox：会话面板底部固定的输入框（R-273）。和在终端里给它发话一样，发出的话在时间线上标「网页」并显示送达状态。
// 只是留言，不算待办、不进「要你处理」（R-239）。草稿存本机（设计原则第 9 条）。
export function MessageBox({
  s,
  who,
  onNew,
  onSent,
  headerReserve,
  tight,
}: {
  s: Session
  who: string
  onNew: () => void
  onSent?: () => void
  headerReserve?: number
  tight?: boolean
}) {
  const desktop = useDesktop()
  const { replySession } = useActions()
  const [busy, wrap] = useBusy()
  const uploading = useUploading()
  const [expanded, setExpanded] = useState(false)
  const boxRef = useRef<HTMLTextAreaElement>(null)
  const attachRef = useRef<(() => void) | null>(null)
  // 草稿（R-202）：reply:会话键
  const dr = useDraft<{ text: string; files: FileRef[] }>(`reply:${s.key}`, { text: '', files: [] })
  const { text, files } = dr.value
  const ok = canMessage(s)
  const dirty = dr.dirty && ok
  const canExpand = ok && shouldOfferFullscreenEdit(text)
  const hasToolsBar = !desktop && ok && (canExpand || (dirty && dr.hint))
  const maxBoxH = useComposerMaxHeight({
    hasAttachments: files.length > 0,
    hasActionRow: false,
    hasToolsBar,
    headerReserve,
    compact: true,
  })
  const send = () =>
    wrap(async () => {
      if (!dirty || uploading) return
      if (await replySession(s.key, text, files.map((f) => f.id))) {
        setExpanded(false)
        dr.drop()
        onSent?.()
      }
    })
  const coarse = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches
  const ph = t.turns.to(who) + sendHint(s)
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key !== 'Enter' || e.nativeEvent.isComposing || e.keyCode === 229) return
    // 桌面上 Enter 发送、Shift+Enter 换行；触屏上 Enter 换行，用发送按钮；⌘ / Ctrl+Enter 都发送
    if (e.metaKey || e.ctrlKey || (!coarse && !e.shiftKey)) {
      e.preventDefault()
      void send()
    }
  }
  return (
    <div
      data-composer=""
      className={cx(
        'relative z-[1] shrink-0 border-t border-line bg-surface px-3 sm:px-4',
        tight ? 'pt-1.5 pb-[max(0.375rem,var(--mv-safe-b))]' : 'pt-2.5 pb-[max(0.625rem,var(--mv-safe-b))] sm:pt-3 sm:pb-3',
      )}
    >
      {desktop ? (
        <>
          <div className="flex items-end gap-1.5">
            {ok && <GiveButton s={s} onNew={onNew} />}
            <div className="min-w-0 flex-1" onKeyDown={onKeyDown}>
              <AttachZone value={files} onChange={(v) => dr.set({ files: v })} compact>
                <DraftField h={dr}>{(pad) => <Textarea ref={boxRef} minRows={1} maxHeight={maxBoxH} value={text} disabled={!ok} placeholder={ph} onChange={(e) => dr.set({ text: e.target.value })} className={pad} />}</DraftField>
              </AttachZone>
            </div>
            {canExpand && (
              <Button size="icon" variant="ghost" data-expand-editor="" aria-label={t.draft.expandEdit} onClick={() => setExpanded(true)} className="shrink-0 text-fg-3 hover:text-fg">
                <Maximize2 className="size-4" />
              </Button>
            )}
            <Button size="icon" variant="primary" aria-label={t.turns.send} disabled={!dirty || uploading} loading={busy} icon={<ArrowUp className="size-4" />} onClick={() => void send()} className="shrink-0" />
          </div>
          <div className={cx('mt-1 flex items-center gap-2 text-[11.5px] text-fg-3', !ok && 'hidden')}>
            <span className="min-w-0 flex-1">
              <DraftHint h={dr} className="text-[11.5px]" />
            </span>
            <span className="ml-auto hidden shrink-0 items-center gap-1 pointer-fine:flex">
              <kbd className="rounded border border-line px-1 font-mono text-[10.5px]">Enter</kbd>
              {t.turns.keys}
              <kbd className="ml-1.5 rounded border border-line px-1 font-mono text-[10.5px]">⇧Enter</kbd>
              {t.turns.newline}
            </span>
          </div>
        </>
      ) : (
        // 移动端统一三段式：[附件] + [宽输入框（短文本纯单行，长文本独立底栏不遮字不挤列）] + [发送]，去掉移动端「交需求」
        <AttachZone value={files} onChange={(v) => dr.set({ files: v })} compact tight={tight} hideTrigger stripAbove triggerRef={attachRef}>
          <div className="flex items-end gap-1.5" onKeyDown={onKeyDown}>
            <MobileAttachButton disabled={!ok} tight={tight} onClick={() => attachRef.current?.()} />
            <MobileInputShell
              disabled={!ok}
              tight={tight}
              hint={dr.hint ? <DraftHint h={dr} className="text-[11.5px]" /> : undefined}
              canClear={dirty}
              onClear={() => {
                dr.clear()
                boxRef.current?.focus()
              }}
              canExpand={canExpand}
              onExpand={() => setExpanded(true)}
            >
              <Textarea
                ref={boxRef}
                unstyled
                minRows={1}
                maxHeight={maxBoxH}
                value={text}
                disabled={!ok}
                placeholder={ph}
                onChange={(e) => dr.set({ text: e.target.value })}
                className={tight ? MOBILE_TEXTAREA_TIGHT_CLS : MOBILE_TEXTAREA_CLS}
              />
            </MobileInputShell>
            <Button
              size="icon"
              variant="primary"
              aria-label={t.turns.send}
              disabled={!dirty || uploading}
              loading={busy}
              icon={<ArrowUp className={tight ? 'size-4' : 'size-[18px]'} />}
              onClick={() => void send()}
              className={cx('shrink-0 rounded-full', tight ? 'size-9' : 'size-10')}
            />
          </div>
        </AttachZone>
      )}
      <FullscreenEditor
        open={expanded}
        onClose={() => setExpanded(false)}
        title={t.turns.send}
        value={text}
        onChange={(v) => dr.set({ text: v })}
        placeholder={ph}
        disabled={!ok}
        sourceRef={boxRef}
        footer={
          <div className="flex items-center justify-end gap-2">
            <span className="min-w-0 flex-1">
              <DraftHint h={dr} className="text-[11.5px]" />
            </span>
            <Button variant="primary" disabled={!dirty || uploading} loading={busy} icon={<ArrowUp className="size-4" />} onClick={() => void send()}>
              {t.turns.send}
            </Button>
          </div>
        }
      />
    </div>
  )
}
