import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { ChevronRight, type LucideIcon } from 'lucide-react'
import { cx, useDesktop } from '../lib/util'
import { resolveSettingsTab } from '../lib/settingsNav'
import { GroupCard } from './group'
import { Panel } from './overlay'
import { useParamPage } from '../app/nav'

// 设置页外框（R-544）：全局设置、项目设置、工作空间设置共用。
// 桌面：整体最大宽 1080px 并在主区域水平居中（R-553）；标题和左侧分类固定，右侧内容自己滚动；窗口矮时左栏自己滚动；foot 的分类（关于、危险操作）沉到左栏底部，分隔线隔开。
// 手机：分类是一级列表（foot 的单独一组），点进去是二级全屏页（?tab=，浏览器返回键回到列表）。
// 保存按钮跟全局设置一样放在各卡片右下角，按卡片分别保存（R-544 / D-8704）。
export type SettingsCat = { id: string; label: string; icon: LucideIcon; body: ReactNode; foot?: boolean; tone?: 'danger' }

export function SettingsFrame({ title, subtitle, cats, defaultTab }: { title: string; subtitle?: ReactNode; cats: SettingsCat[]; defaultTab?: string }) {
  const desktop = useDesktop()
  const [, setParams] = useSearchParams()
  const [tabParam, , closeTab] = useParamPage('tab')
  const { open, cur } = resolveSettingsTab(cats, tabParam, defaultTab)
  const go = (id: string) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.set('tab', id)
      return n
    })
  if (!desktop) return <MobileList title={title} subtitle={subtitle} cats={cats} cur={cur} open={open} go={go} close={closeTab} />
  return <FixedFrame title={title} subtitle={subtitle} cats={cats} cur={cur} go={go} />
}

function NavItem({ c, active, onClick }: { c: SettingsCat; active: boolean; onClick: () => void }) {
  return (
    <button
      onClick={onClick}
      aria-current={active ? 'page' : undefined}
      className={cx(
        'relative flex h-9 w-full shrink-0 items-center gap-2.5 rounded-lg px-2.5 text-left text-sm font-medium transition-colors',
        active ? 'bg-surface shadow-xs' : 'hover:bg-hover',
        c.tone === 'danger' ? 'text-danger' : active ? 'text-fg' : 'text-fg-2 hover:text-fg',
      )}
    >
      {active && <span aria-hidden className="absolute top-2 bottom-2 -left-2 w-[3px] rounded-full bg-seal" />}
      <c.icon className={cx('size-[18px] shrink-0', c.tone === 'danger' ? 'text-danger/80' : active ? 'text-fg-2' : 'text-fg-3')} />
      <span className="truncate">{c.label}</span>
    </button>
  )
}

function FixedFrame({ title, subtitle, cats, cur, go }: { title: string; subtitle?: ReactNode; cats: SettingsCat[]; cur: SettingsCat; go: (id: string) => void }) {
  const body = useRef<HTMLDivElement>(null)
  const [shadow, setShadow] = useState(false)
  useEffect(() => {
    body.current?.scrollTo({ top: 0 })
    setShadow(false)
  }, [cur.id])
  const main = cats.filter((c) => !c.foot)
  const foot = cats.filter((c) => c.foot)
  // 高度 = 视口减去主区上内边距（pc:pt-9）和下内边距（pc:pb-10 抵掉 -mb-5 后剩 20px），整页不滚
  return (
    <div data-settings-frame="" className="mx-auto -mb-5 flex h-[calc(100dvh-36px-20px)] min-h-[420px] w-full max-w-[1080px] gap-6 lg:gap-10">
      <aside className="flex w-[164px] shrink-0 flex-col lg:w-[200px]">
        <div className="shrink-0 pb-5">
          <h1 className="font-display text-[24px] font-semibold tracking-wide text-fg lg:text-[28px]">{title}</h1>
          {subtitle && <p className="mt-1 truncate text-sm text-fg-3">{subtitle}</p>}
        </div>
        <nav data-settings-nav="" className="-mr-1 -ml-1 flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto pr-1 pb-2 pl-3">
          {main.map((c) => (
            <NavItem key={c.id} c={c} active={cur.id === c.id} onClick={() => go(c.id)} />
          ))}
          {foot.length > 0 && (
            <>
              <div className="min-h-4 flex-1" />
              <div className="mb-1.5 h-px shrink-0 bg-line-strong" />
              {foot.map((c) => (
                <NavItem key={c.id} c={c} active={cur.id === c.id} onClick={() => go(c.id)} />
              ))}
            </>
          )}
        </nav>
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <div className={cx('relative z-[1] max-w-3xl shrink-0 pt-[50px] pb-3 transition-shadow lg:pt-[58px]', shadow && 'shadow-[0_10px_12px_-12px_rgb(0_0_0/0.18)]')}>
          <h2 className={cx('flex h-8 items-center text-lg font-semibold', cur.tone === 'danger' ? 'text-danger' : 'text-fg')}>{cur.label}</h2>
        </div>
        <div data-settings-body="" ref={body} onScroll={(e) => setShadow(e.currentTarget.scrollTop > 4)} className="-mr-3 min-h-0 flex-1 overflow-y-auto overscroll-contain pt-1 pr-3 pb-10">
          <div key={cur.id} className="rise max-w-3xl">
            {cur.body}
          </div>
        </div>
      </div>
    </div>
  )
}

function MobileList({ title, subtitle, cats, cur, open, go, close }: { title: string; subtitle?: ReactNode; cats: SettingsCat[]; cur: SettingsCat; open: boolean; go: (id: string) => void; close: () => void }) {
  const groups = [cats.filter((c) => !c.foot), cats.filter((c) => c.foot)].filter((g) => g.length)
  return (
    <>
      <h1 className="font-display text-h-page text-fg">{title}</h1>
      {subtitle && <p className="mt-0.5 text-sm break-all text-fg-3">{subtitle}</p>}
      <div className="mt-4 space-y-4">
        {groups.map((g, i) => (
          <GroupCard key={i} inset={58}>
            {g.map((x) => (
              <button key={x.id} onClick={() => go(x.id)} className="press flex h-[52px] w-full items-center gap-3 bg-surface pr-3 pl-3.5 text-left active:scale-100">
                <span className={cx('flex size-[30px] shrink-0 items-center justify-center rounded-chip bg-surface-3', x.tone === 'danger' ? 'text-danger' : 'text-fg-2')}>
                  <x.icon className="size-[17px]" />
                </span>
                <span className={cx('min-w-0 flex-1 truncate text-[16px]', x.tone === 'danger' ? 'text-danger' : 'text-fg')}>{x.label}</span>
                <ChevronRight className="size-4 shrink-0 text-fg-3" />
              </button>
            ))}
          </GroupCard>
        ))}
      </div>
      <Panel open={open} onClose={close} title={cur.label}>
        {cur.body}
      </Panel>
    </>
  )
}
