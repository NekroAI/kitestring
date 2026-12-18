import { Link, useLocation } from 'react-router'
import { ChevronRight, MessagesSquare, PauseCircle } from 'lucide-react'
import { useDiscussions, type Discussion } from '../../api/discuss'
import { t } from '../../i18n'
import { anyMention, sideMark } from '../../lib/discuss'
import { cx } from '../../lib/util'
import { Tip } from '../../ui/base'
import { useScope } from '../scope'
import { shareUntil } from './people'

// 进行中的讨论（R-556）：桌面侧栏排在当前空间的菜单（项目设置）下面，中间一条细线；手机放在「更多」页最上面一组。
// 有人 @ 你：朱砂「@」；只是有新消息：灰色数字（都不进「待处理」）；@ 唤醒暂停时标一个暂停图标。

const D = t.discuss

export function useScopeDiscussions() {
  const sc = useScope()
  return useDiscussions(sc.query)
}

// useMentionDot：手机底部「更多」胶囊的小点变朱砂（当前空间里有讨论 @ 你）
export function useMentionDot() {
  const q = useScopeDiscussions()
  return anyMention(q.data ?? [])
}

function Mark({ d }: { d: Discussion }) {
  const m = sideMark(d)
  return (
    <span className="ml-auto flex shrink-0 items-center gap-1.5">
      {m.paused && (
        <Tip content={D.pausedTip}>
          <PauseCircle className="!size-3.5 !text-wait" aria-label={D.pausedTip} />
        </Tip>
      )}
      {m.mention ? (
        <Tip content={D.mentionTip}>
          <span aria-label={D.mentionTip} data-mention-mark="" className="flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-seal px-1 text-[11px] leading-none font-semibold text-seal-fg">
            @
          </span>
        </Tip>
      ) : (
        m.unread > 0 && (
          <span aria-label={D.unreadTip(m.unread)} className="text-xs font-semibold text-fg-3 tabular">
            {m.unread}
          </span>
        )
      )}
    </span>
  )
}

export function SideChannels({ collapsed, itemCls }: { collapsed: boolean; itemCls: (active: boolean) => string }) {
  const sc = useScope()
  const { pathname } = useLocation()
  const list = useScopeDiscussions().data ?? []
  if (!list.length) return null
  return (
    <>
      <div aria-hidden className={cx('my-2 h-px shrink-0 bg-line', collapsed ? 'mx-auto w-6' : 'mx-1')} />
      {list.map((d) => {
        const to = sc.to(`discuss/${d.id}`)
        const active = pathname.endsWith(`/discuss/${d.id}`)
        const m = sideMark(d)
        return (
          <Tip key={d.id} side="right" content={collapsed ? d.title : null}>
            <Link to={to} aria-current={active ? 'page' : undefined} aria-label={d.title} className={itemCls(active)} data-channel={d.code}>
              <MessagesSquare />
              {!collapsed && <span className="min-w-0 flex-1 truncate">{d.title}</span>}
              {collapsed ? (m.mention || m.unread > 0) && <span className={cx('absolute top-[7px] right-[7px] size-1.5 rounded-full ring-2 ring-sunken', m.mention ? 'bg-reply' : 'bg-fg-3')} /> : <Mark d={d} />}
            </Link>
          </Tip>
        )
      })}
    </>
  )
}

// 手机「更多」页最上面一组
export function MoreChannels({ Head }: { Head: (p: { children: string }) => React.ReactNode }) {
  const sc = useScope()
  const list = useScopeDiscussions().data ?? []
  if (!list.length) return null
  return (
    <>
      <Head>{D.group}</Head>
      <div className="mb-1 overflow-hidden rounded-card bg-surface shadow-sh1" data-more-discuss="">
        {list.map((d) => (
          <Link key={d.id} to={sc.to(`discuss/${d.id}`)} className="press group flex w-full items-center gap-3.5 pl-4 text-left">
            <MessagesSquare className="size-[19px] shrink-0 text-fg-3 dark:text-fg-2" />
            <span className="flex h-[62px] min-w-0 flex-1 items-center gap-2 border-t border-line pr-3.5 group-first:border-t-0">
              <span className="min-w-0 flex-1">
                <span className="block truncate text-[16px] text-fg">{d.title}</span>
                <span className="block truncate text-[12.5px] text-fg-3">{[D.people(d.members.filter((m) => m.state === 'joined').length), d.share ? shareUntil(d.share.expires_at) : D.internalOnly].join(t.common.sep)}</span>
              </span>
              <Mark d={d} />
              <ChevronRight className="size-4 shrink-0 text-fg-3/70 dark:text-fg-3" />
            </span>
          </Link>
        ))}
      </div>
    </>
  )
}
