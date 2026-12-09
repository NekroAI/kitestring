import { useState } from 'react'
import { Check, Undo2 } from 'lucide-react'
import type { Requirement } from '../api/client'
import { useSessions } from '../api/queries'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { draftNoticeKind } from '../lib/waiton'
import { Button } from '../ui/base'
import { presence, RoleTag } from '../ui/marks'
import { useActions } from './actions'
import { releaseKey, useSetStatus, useWithdrawRelease } from './requirements'
import { sessionTitle } from './SessionCard'
import { PendingBar, PendingCover, usePending } from './verdict'

// NoteBar：会话记下的草稿在审批抽屉底部的固定判断区（R-668、R-697）。抽屉上方和中部就是这条需求，标题、描述、验收标准可以原地修改。
// - 草稿（noted）：谁记的、为什么记，「搁置」「放行」（改为待开始）；只改内容不离开待处理，改完再放行即「改了再放行」。
// - 已被主调度 / 主助理放行（released）：只告知（谁放行、理由在上方时间线里，不重复写），「撤回放行」（3 秒撤销期，撤回后回到草稿条目）或「标为已读」（R-673：只把告知从待处理移除，需求照常推进，用次要按钮）。
// - 撤销期样式与 Verdict 保持一致（R-218）：撤销期内在底部操作区上盖半透明遮罩与倒计时圆环，生效阶段切换为 PendingBar。
// 已经处理过（不在待处理里了）时不画。
export function NoteBar({ r }: { r: Requirement }) {
  const sessions = useSessions()
  const setStatus = useSetStatus()
  const wr = useWithdrawRelease()
  const { ackDraftNotice } = useActions()
  const [doing, setDoing] = useState('') // 正在做的那一个操作，只在它的按钮上转圈
  const kind = draftNoticeKind(r)
  const n = r.draft_notice
  const released = kind === 'released'
  const pendKey = released ? releaseKey(r.code) : r.code
  const pend = usePending(pendKey)
  if (!kind || !n) return null
  if (pend && pend.phase !== 'wait') return <PendingBar k={pendKey} />

  const busy = !!doing
  const off = !!pend || busy
  const s = (sessions.data?.sessions ?? []).find((x) => x.key === n.session)
  const name = (s ? sessionTitle(s) : n.session_title) || t.ask.noted.someone // 身份写记下时的，画成身份标签
  const why = n.why?.trim() // 抽屉里只写会话写的原因；没写时不拿描述充数，描述就在上方
  const act = async (what: string, f: () => Promise<unknown>) => {
    setDoing(what)
    await f().finally(() => setDoing(''))
  }
  return (
    <div data-note-bar={kind} className="relative space-y-2.5">
      <PendingCover k={pendKey} className="-m-1 rounded-xl" />
      <div className={cx('max-h-28 space-y-1 overflow-y-auto overscroll-contain rounded-xl border px-3 py-2 text-[13px] leading-relaxed text-fg-2', released ? 'border-line bg-sunken/70' : 'border-wait/25 bg-wait-soft')}>
        <p className="flex min-w-0 flex-wrap items-center gap-1.5 font-medium text-fg">
          {n.role && <RoleTag role={n.role} presence={s ? presence(s, true) || 'ended' : 'ended'} />}
          <span className="min-w-0 break-words">{t.ask.noted.by(name)}</span>
        </p>
        {why && (
          <p className="break-words">
            <span className="text-fg-3">{t.ask.noted.why}：</span>
            {why}
          </p>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <span className="min-w-[180px] flex-1 text-xs leading-relaxed text-fg-3">{released ? t.ask.noted.releasedHint : t.ask.noted.hint}</span>
        <div className="ml-auto flex shrink-0 items-center gap-2">
          {released ? (
            <>
              <Button icon={<Undo2 className="size-4" />} disabled={off} onClick={() => wr.withdraw(r.code)}>
                {t.ask.noted.withdraw}
              </Button>
              <Button loading={doing === 'ack'} disabled={off} onClick={() => void act('ack', () => ackDraftNotice(r.code))}>
                {t.ask.noted.ack}
              </Button>
            </>
          ) : (
            <>
              <Button loading={doing === 'shelved'} disabled={off} onClick={() => void act('shelved', () => setStatus(r, 'shelved'))}>
                {t.ask.noted.shelve}
              </Button>
              <Button variant="primary" className="min-w-20" icon={<Check className="size-4" />} loading={doing === 'ready'} disabled={off} onClick={() => void act('ready', () => setStatus(r, 'ready'))}>
                {t.ask.noted.release}
              </Button>
            </>
          )}
        </div>
      </div>
    </div>
  )
}
