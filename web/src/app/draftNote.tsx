import { useState } from 'react'
import { Check, Undo2 } from 'lucide-react'
import { useRequirements, useSessions } from '../api/queries'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { draftNoticeKind } from '../lib/waiton'
import { Button } from '../ui/base'
import { presence, RoleTag } from '../ui/marks'
import { useActions } from './actions'
import { useSetStatus, useWithdrawRelease } from './requirements'
import { sessionTitle } from './SessionCard'

// NoteBar：会话记下的草稿在审批抽屉顶上的说明和操作（R-668）。抽屉中部就是这条需求，标题、描述、验收标准可以原地修改。
// - 草稿：谁记的、为什么记，「搁置」「放行」（改为待开始）；只改内容不离开待处理，改完再放行即「改了再放行」。
// - 已被主调度 / 主助理放行：只告知（谁放行、理由在下方进展里，不重复写），「撤回放行」（3 秒撤销期，撤回后回到草稿条目）或「标为已读」（R-673：只把告知从待处理拿掉，需求照常推进，用次要按钮）。
// 已经处理过（不在待处理里了）时不画。
export function NoteBar({ code }: { code: string }) {
  const reqs = useRequirements()
  const sessions = useSessions()
  const setStatus = useSetStatus()
  const wr = useWithdrawRelease()
  const { ackDraftNotice } = useActions()
  const [doing, setDoing] = useState('') // 正在做的那一个操作，只在它的按钮上转圈
  const busy = !!doing
  const r = (reqs.data ?? []).find((x) => x.code === code)
  const kind = r ? draftNoticeKind(r) : undefined
  const n = r?.draft_notice
  if (!r || !kind || !n) return null
  const s = (sessions.data?.sessions ?? []).find((x) => x.key === n.session)
  const name = (s ? sessionTitle(s) : n.session_title) || t.ask.noted.someone // 身份写记下时的，画成身份标签
  const why = n.why?.trim() // 抽屉里只写会话写的原因；没写时不拿描述充数，描述就在下方
  const act = async (what: string, f: () => Promise<unknown>) => {
    setDoing(what)
    await f().finally(() => setDoing(''))
  }
  const released = kind === 'released'
  return (
    <div data-note-bar={kind} className={cx('mx-4 mb-1 shrink-0 space-y-1.5 rounded-lg border px-3 py-2 text-[13px] leading-relaxed text-fg-2 sm:mx-5', released ? 'border-line bg-sunken/70' : 'border-wait/25 bg-wait-soft')}>
      <p className="flex min-w-0 flex-wrap items-center gap-1.5 font-medium text-fg">
        {n.role && <RoleTag role={n.role} presence={s ? presence(s, true) || 'ended' : 'ended'} />}
        <span>{t.ask.noted.by(name)}</span>
      </p>
      {why && (
        <p>
          <span className="text-fg-3">{t.ask.noted.why}：</span>
          {why}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2 pt-0.5">
        <span className="min-w-0 flex-1 text-xs text-fg-3">{released ? t.ask.noted.releasedHint : t.ask.noted.hint}</span>
        <div className="ml-auto flex items-center gap-1.5">
          {released ? (
            <>
              <Button size="sm" icon={<Undo2 className="size-3.5" />} disabled={wr.pending(r.code) || busy} onClick={() => wr.withdraw(r.code)}>
                {t.ask.noted.withdraw}
              </Button>
              <Button size="sm" loading={doing === 'ack'} disabled={wr.pending(r.code) || busy} onClick={() => void act('ack', () => ackDraftNotice(r.code))}>
                {t.ask.noted.ack}
              </Button>
            </>
          ) : (
            <>
              <Button size="sm" loading={doing === 'shelved'} disabled={busy} onClick={() => void act('shelved', () => setStatus(r, 'shelved'))}>
                {t.ask.noted.shelve}
              </Button>
              <Button size="sm" variant="primary" icon={<Check className="size-3.5" />} loading={doing === 'ready'} disabled={busy} onClick={() => void act('ready', () => setStatus(r, 'ready'))}>
                {t.ask.noted.release}
              </Button>
            </>
          )}
        </div>
      </div>
    </div>
  )
}
