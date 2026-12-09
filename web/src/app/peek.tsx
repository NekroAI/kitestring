import { useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChevronLeft, X } from 'lucide-react'
import { ApiError } from '../api/client'
import { useAsset, useAssets, useDecision, usePlans } from '../api/queries'
import { t } from '../i18n'
import type { AssetLite } from '../lib/assets'
import { peekBack, peekKind, peekOpen, peekPush } from '../lib/peek'
import { Button, ErrorState, Skeleton, Tip } from '../ui/base'
import { AsideStackedContext } from '../ui/overlay'
import { RefChip, useGoRef } from '../ui/refmark'
import { AssetBody, AssetNavContext, type AssetNav } from './assets'
import { DecisionPeek } from './DecisionCard'
import { PeekContext, SideReqContext } from './nav'
import { PlanBody } from './plans'
import { ReqView } from './reqDrawer'

// 引用在左边再展开一张纸（R-196、R-699）：抽屉里点需求 / 决策 / 计划 / 素材编号，不切走当前抽屉，在它左边展开一张只读预览纸。
// 宽屏放得下就并排，放不下（iPad、窄窗）盖在上面、后面那张露一条边，手机上盖满整个抽屉（布局由 ui/overlay.tsx 的 Panel 决定）。
// 纸里再点编号（含素材的变体 / 所属 / 取代 / 文档内链）：压入预览纸栈，纸顶「‹ R-前一条 / A-前一条」返回；只叠一层，不往左无限摞。
// 「在这里打开」/「在资源库打开」：切过去查看完整编辑或审核。
// 需求、审批、会话、计划、决策抽屉用同一张纸、同一种返回（设计原则第 2 条：同一类动作只有一种手感）。

export type Peek = { stack: string[]; open: (code: string) => void; push: (code: string) => void; back: () => void; close: () => void }

// usePeek：一个抽屉的纸。main 是抽屉自己的编号（点它自己不开纸）；reset 变了（抽屉换了内容）就收起。
export function usePeek(main: string | null | undefined, reset: unknown): Peek {
  const [stack, setStack] = useState<string[]>([])
  useEffect(() => setStack([]), [reset])
  const open = useCallback((code: string) => setStack((s) => peekOpen(s, main, code)), [main])
  const push = useCallback((code: string) => setStack((s) => peekPush(s, main, code)), [main])
  const back = useCallback(() => setStack((s) => peekBack(s)), [])
  const close = useCallback(() => setStack([]), [])
  return useMemo(() => ({ stack, open, push, back, close }), [stack, open, push, back, close])
}

// PeekScope：抽屉里点引用交给这张纸（包住整个 Panel）。
export function PeekScope({ peek, children }: { peek: Peek; children: ReactNode }) {
  return (
    <PeekContext value={peek.open}>
      <SideReqContext value={peek.open}>{children}</SideReqContext>
    </PeekContext>
  )
}

// RefPeek：纸本身。from 是当前抽屉（「在这里打开」后用来返回），mainLabel 是盖在上面时「‹ 返回 …」写的编号。
export function RefPeek({ peek, from, mainLabel }: { peek: Peek; from: string; mainLabel?: string }) {
  const stacked = useContext(AsideStackedContext)
  const goRef = useGoRef()
  const code = peek.stack[peek.stack.length - 1]
  if (!code) return null
  const isAsset = peekKind(code) === 'asset'
  const prev = peek.stack.length > 1 ? peek.stack[peek.stack.length - 2] : ''
  // 纸里有前一条时回前一条；盖在上面时第一张也给「返回」，回到后面那个抽屉
  const backLabel = prev || (stacked ? (mainLabel ? t.peek.back(mainLabel) : t.peek.backPlain) : '')
  const head = (
    <div className="flex shrink-0 items-center gap-1.5 px-3 pt-3 pb-1 sm:px-4" data-peek-head="">
      {backLabel && (
        <button onClick={peek.stack.length > 1 ? peek.back : peek.close} className="inline-flex shrink-0 items-center gap-0.5 rounded-lg bg-sunken py-1 pr-2.5 pl-1.5 text-[13px] font-medium text-fg-2 transition hover:bg-hover hover:text-fg active:scale-[0.97] pointer-coarse:py-1.5" data-peek-back="">
          <ChevronLeft className="size-4" />
          {prev ? <RefChip code={prev} link={false} className="border-0 bg-transparent px-0" /> : backLabel}
        </button>
      )}
      <span className="min-w-0 truncate px-1 text-xs text-fg-3">{t.peek.label}</span>
      <span className="flex-1" />
      <Tip content={isAsset ? t.peek.openAssetTip : t.peek.openHereTip}>
        <Button size="sm" variant="ghost" onClick={() => goRef(code, from)} className="shrink-0">
          {isAsset ? t.peek.openAsset : t.peek.openHere}
        </Button>
      </Tip>
      <Button size="icon-sm" variant="ghost" aria-label={t.common.close} onClick={peek.close} data-peek-close="">
        <X className="size-4" />
      </Button>
    </div>
  )
  // 纸里再点编号：换掉这张纸的内容（可返回）
  const inner = (
    <PeekContext value={peek.push}>
      <SideReqContext value={peek.push}>
        <PeekBody key={code} code={code} head={head} onClose={peek.close} />
      </SideReqContext>
    </PeekContext>
  )
  return inner
}

function PeekBody({ code, head, onClose }: { code: string; head: ReactNode; onClose: () => void }) {
  const kind = peekKind(code)
  if (kind === 'req') return <ReqView refId={code} top={head} peek />
  if (kind === 'plan') return <PlanPeek code={code} head={head} />
  if (kind === 'asset') return <AssetPeek code={code} head={head} onClose={onClose} />
  return <DecPeek code={code} head={head} />
}

// AssetPeek（R-699）：二级预览纸直看素材，复用 R-698 的 AssetBody（3D 旋转 / 动画 / 预览图 / 挂点 / 全屏放大），
// 并在预览纸内提供 AssetNavContext，使文档相对链接与变体 / 所属 / 取代素材均压入预览纸栈而不改主页面 URL。
function AssetPeek({ code, head, onClose }: { code: string; head: ReactNode; onClose: () => void }) {
  const q = useAsset(code)
  const list = useAssets()
  const push = useContext(PeekContext)
  const shell = useRef<HTMLDivElement>(null)
  const nav = useMemo<AssetNav>(
    () => ({
      list: (list.data?.assets ?? []) as AssetLite[],
      open: (next) => push?.(next),
      missing: t.asset.doc.linkMissing,
    }),
    [list.data, push],
  )
  if (q.isError && q.error instanceof ApiError && q.error.status === 404) return <Missing head={head} loading={false} />
  if (q.isError)
    return (
      <div className="flex min-h-0 flex-1 flex-col" data-asset-peek={code}>
        {head}
        <div className="p-5">
          <ErrorState error={q.error} onRetry={() => q.refetch()} />
        </div>
      </div>
    )
  const a = q.data
  if (!a)
    return (
      <div className="flex min-h-0 flex-1 flex-col" data-asset-peek={code}>
        {head}
        <div className="space-y-3 px-4 py-4 sm:px-5">
          <Skeleton className="h-6 w-1/2" />
          <Skeleton className="aspect-[4/3] w-full rounded-xl" />
          <Skeleton className="h-24 w-full" />
        </div>
      </div>
    )
  return (
    <AssetNavContext.Provider value={nav}>
      <div ref={shell} className="flex min-h-0 flex-1 flex-col" data-asset-peek={a.code}>
        <AssetBody key={a.code} a={a} onClose={onClose} shell={shell} top={head} peek />
      </div>
    </AssetNavContext.Provider>
  )
}

function PlanPeek({ code, head }: { code: string; head: ReactNode }) {
  const plans = usePlans()
  const x = (plans.data ?? []).find((v) => v.code === code)
  if (x) return <PlanBody x={x} top={head} />
  return <Missing head={head} loading={plans.isPending} />
}

function DecPeek({ code, head }: { code: string; head: ReactNode }) {
  const q = useDecision(code)
  const d = q.data
  if (!d) return <Missing head={head} loading={q.isPending} />
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {head}
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pt-2 pb-5 sm:px-5">
        <DecisionPeek d={d} />
      </div>
    </div>
  )
}

function Missing({ head, loading }: { head: ReactNode; loading: boolean }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {head}
      {!loading && <p className="px-5 py-6 text-sm text-fg-3">{t.peek.missing}</p>}
    </div>
  )
}
