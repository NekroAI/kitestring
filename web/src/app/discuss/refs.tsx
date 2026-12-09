import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { useDiscussRefs, type DiscussRef, type Msg } from '../../api/discuss'
import { useAssets } from '../../api/queries'
import { t } from '../../i18n'
import { assetCodesOf, msgRefCodes } from '../../lib/discuss'
import type { AssetLite, VersionLite } from '../../lib/assets'
import { cx } from '../../lib/util'
import { RefIndexContext, refKind, useGoRef, type RefInfo } from '../../ui/refmark'
import { PeekContext, useNavReq, useOpenPlan } from '../nav'
import { AssetCatNamesContext, AssetCover, AssetDrawer, AssetNavContext, type AssetNav } from '../assets'

// 讨论里引用分享内容（R-621）：正文里的 R-x / P-x / A-x 画成印记，点开在讨论页里看，不离开讨论、不丢输入框草稿。
// 引用信息按消息里出现的编号向纸鸢取一次：所有者看全部，访客只拿到分享范围里的（范围外的画成虚线、点不开，后端也拒）。
// 素材另在消息下方画卡片（封面、标题、最新版本）；素材推了新版本，卡片跟着刷新，不用重新发。

const D = t.discuss

type RefsCtx = { refs: Map<string, DiscussRef>; open: (code: string) => void }
const DiscussRefsContext = createContext<RefsCtx | null>(null)

// 素材没有中文名时标题是素材 id（core:concept.hats）：印记里去掉命名空间，不然短标题只剩「core」
const chipTitle = (r: DiscussRef) => (r.kind === 'asset' ? r.title.replace(/^[a-z0-9_.-]+:/, '') : r.title)
const toInfo = (r: DiscussRef): RefInfo => ({ kind: r.kind as RefInfo['kind'], code: r.code, title: chipTitle(r), status: r.status, turn: false, doc: r.asset_kind === 'doc' })

// RefLayer：把引用信息并进印记的索引（外层已有的需求、计划照旧用外层的），点印记交给 open。
export function RefLayer({ refs, open, children }: { refs: DiscussRef[]; open: (code: string) => void; children: ReactNode }) {
  const parent = useContext(RefIndexContext)
  const index = useMemo(() => {
    const m = new Map(parent ?? [])
    for (const r of refs) if (r.kind === 'asset' || !m.has(r.code)) m.set(r.code, toInfo(r))
    return m
  }, [parent, refs])
  const ctx = useMemo<RefsCtx>(() => ({ refs: new Map(refs.map((r) => [r.code, r])), open }), [refs, open])
  return (
    <RefIndexContext.Provider value={index}>
      <PeekContext.Provider value={open}>
        <DiscussRefsContext.Provider value={ctx}>{children}</DiscussRefsContext.Provider>
      </PeekContext.Provider>
    </RefIndexContext.Provider>
  )
}

// AssetRefCards：消息里引用的素材，在正文下方各画一张卡片（只画查得到的：访客页只有分享里的）。
export function AssetRefCards({ text }: { text: string }) {
  const ctx = useContext(DiscussRefsContext)
  if (!ctx) return null
  const list = assetCodesOf(text)
    .map((c) => ctx.refs.get(c))
    .filter((r): r is DiscussRef => !!r && r.kind === 'asset')
  if (!list.length) return null
  return (
    <div className="mt-2 grid min-w-0 grid-cols-[minmax(0,1fr)] gap-1.5" data-asset-refs="">
      {list.map((r) => (
        <AssetRefCard key={r.code} r={r} onOpen={() => ctx.open(r.code)} />
      ))}
    </div>
  )
}

function AssetRefCard({ r, onOpen }: { r: DiscussRef; onOpen: () => void }) {
  const kind = (r.asset_kind || 'image') as AssetLite['kind']
  const doc = kind === 'doc'
  return (
    <button
      type="button"
      data-asset-ref={r.code}
      data-asset-ver={r.version ?? 0}
      onClick={onOpen}
      aria-label={D.refs.openAsset(r.code, r.title)}
      className="flex w-full max-w-[360px] min-w-0 items-center gap-3 rounded-[10px] border border-line bg-surface p-2 text-left whitespace-normal transition hover:border-line-strong"
    >
      <AssetCover a={{ code: r.code, kind }} v={(r.latest ?? null) as VersionLite | null} tag={false} className={cx('shrink-0 rounded-lg', doc ? 'h-14 w-11' : 'size-14')} />
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[13.5px] font-medium text-fg">{r.variant ? `${r.title}${t.common.sep}${r.variant}` : r.title}</span>
        <span className="mt-0.5 flex items-center gap-1.5 text-xs text-fg-3">
          <span className="font-mono">{r.code}</span>
          {!!r.version && <span className="rounded bg-sunken px-1 font-mono text-[11px] leading-4 text-fg-2 tabular">{t.asset.ver(r.version)}</span>}
          <span>{D.refs.kind[kind] ?? ''}</span>
        </span>
      </span>
      <ChevronRight className="size-4 shrink-0 text-fg-3" />
    </button>
  )
}

// OwnerRefs：所有者的讨论页。需求、计划在右侧的需求 / 计划抽屉里打开（手机全屏），素材在素材抽屉里看最新版，文档间链接在本项目素材里找。
export function OwnerRefs({ id, msgs, children }: { id: string; msgs: Msg[]; children: ReactNode }) {
  const codes = useMemo(() => msgRefCodes(msgs), [msgs])
  const q = useDiscussRefs(id, codes)
  const navReq = useNavReq()
  const openPlan = useOpenPlan()
  const go = useGoRef()
  const [asset, setAsset] = useState<string | null>(null)
  const open = useCallback(
    (code: string) => {
      const kind = refKind(code)
      if (kind === 'req') return navReq(code)
      if (kind === 'plan') return openPlan(code)
      if (kind === 'asset') return setAsset(code)
      go(code)
    },
    [navReq, openPlan, go],
  )
  return (
    <RefLayer refs={q.data ?? []} open={open}>
      {children}
      <OwnerAsset code={asset} onClose={() => setAsset(null)} onOpen={setAsset} />
    </RefLayer>
  )
}

function OwnerAsset({ code, onClose, onOpen }: { code: string | null; onClose: () => void; onOpen: (code: string) => void }) {
  const list = useAssets()
  const nav = useMemo<AssetNav>(() => ({ list: (list.data?.assets ?? []) as AssetLite[], open: onOpen, missing: t.asset.doc.linkMissing }), [list.data, onOpen])
  const namesOf = useCallback((p?: string) => (p ? list.data?.byProject?.[p] : undefined) ?? list.data?.categoryNames, [list.data])
  return (
    <AssetCatNamesContext.Provider value={namesOf}>
      <AssetNavContext.Provider value={nav}>
        <AssetDrawer code={code} onClose={onClose} />
      </AssetNavContext.Provider>
    </AssetCatNamesContext.Provider>
  )
}
