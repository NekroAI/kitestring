import { useCallback, useMemo, useState, type ReactNode } from 'react'
import { useGuestDiscussRefs, type Msg } from '../api/discuss'
import { t } from '../i18n'
import { msgRefCodes } from '../lib/discuss'
import type { AssetLite } from '../lib/assets'
import { NoDownloadContext } from '../ui/attach'
import { Panel } from '../ui/overlay'
import { refKind } from '../ui/refmark'
import { AssetDrawer, AssetExtrasContext, AssetNavContext, type AssetExtras, type AssetNav } from '../app/assets'
import { RefLayer } from '../app/discuss/refs'
import { guestAssetDetail, useGuestAssets, useOverview } from './data'
import { PlanView, ReqView } from './views'

// 访客讨论页里点引用（R-621）：需求、计划在抽屉里看（手机全屏），素材在素材抽屉里看分享里的最新版；
// 关掉回到原来的位置，输入框草稿不丢。只有分享范围里的内容能点开（引用信息和详情接口都只给范围里的）。

export function GuestRefs({ token, msgs, children }: { token: string; msgs: Msg[]; children: ReactNode }) {
  const codes = useMemo(() => msgRefCodes(msgs), [msgs])
  const q = useGuestDiscussRefs(token, codes)
  const [open, setOpen] = useState<string | null>(null)
  // 只打开查得到的（范围外的编号是虚线、本来就点不开）
  const peek = useCallback((code: string) => setOpen(code), [])
  const kind = open ? refKind(open) : null
  return (
    <RefLayer refs={q.data ?? []} open={peek}>
      {children}
      <DocPanel token={token} code={kind === 'req' || kind === 'plan' ? open : null} onClose={() => setOpen(null)} />
      <GuestAsset token={token} code={kind === 'asset' ? open : null} onOpen={peek} onClose={() => setOpen(null)} />
    </RefLayer>
  )
}

function DocPanel({ token, code, onClose }: { token: string; code: string | null; onClose: () => void }) {
  const ov = useOverview(token)
  // 关闭动画期间还要画内容：记住最后打开的那一项
  const [last, setLast] = useState(code)
  if (code && code !== last) setLast(code)
  const shown = code ?? last
  return (
    <Panel open={!!code} onClose={onClose} title={shown ?? ''} wide>
      {shown && ov.data && (refKind(shown) === 'plan' ? <PlanView key={shown} token={token} code={shown} /> : <ReqView key={shown} token={token} code={shown} ov={ov.data} />)}
    </Panel>
  )
}

function GuestAsset({ token, code, onOpen, onClose }: { token: string; code: string | null; onOpen: (code: string) => void; onClose: () => void }) {
  const q = useGuestAssets(token)
  const useDetail = useMemo(() => guestAssetDetail(token), [token])
  const extras = useMemo<AssetExtras>(() => ({ useDetail: useDetail as unknown as AssetExtras['useDetail'], footer: () => null }), [useDetail])
  // 文档之间的相对链接（R-586）只在分享里的素材中找
  const nav = useMemo<AssetNav>(() => ({ list: (q.data?.assets ?? []) as AssetLite[], open: onOpen, missing: t.asset.doc.linkNotShared }), [q.data, onOpen])
  return (
    <AssetNavContext.Provider value={nav}>
      <AssetExtrasContext.Provider value={extras}>
        <NoDownloadContext.Provider value={!q.data?.allow_download}>
          <AssetDrawer code={code} onClose={onClose} />
        </NoDownloadContext.Provider>
      </AssetExtrasContext.Provider>
    </AssetNavContext.Provider>
  )
}
