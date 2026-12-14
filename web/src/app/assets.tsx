import { createContext, lazy, Suspense, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Dialog as RDialog } from 'radix-ui'
import { useSearchParams } from 'react-router'
import { useScope } from './scope'
import { useQueryClient } from '@tanstack/react-query'
import { AudioLines, Box as BoxIcon, FileText, Type, Check, ChevronDown, ChevronLeft, ChevronRight, Columns2, Image as ImageIcon, Images, Layers, ListChecks, Maximize2, PanelRightClose, PanelRightOpen, Search, SplitSquareHorizontal, X } from 'lucide-react'
import { api, unwrap } from '../api/client'
import { useAsset, useAssets, useProjects } from '../api/queries'
import { t } from '../i18n'
import { toast } from 'sonner'
import { accelPostForm } from '../lib/accel'
import { copyText, cx, relTime, useDesktop, useMedia, useNow, usePref } from '../lib/util'
import { titleOf, detailTitleOf, rawDisplayNameOf, subIdOf, catNameOf, subNameOf, catLabelOf, batchesOf, candidateLabel, canReview, compareCoverOf, defaultCompareMode, subtypeOf, variantFamily, variantLabel, variantNoteOf, VARIANT_CMP, ROOT_DIR, type AssetDir, comparePair, variantNames, viewGroups, coverOf, audioOf, fontOf, docOf, docImage, resolveDocRef, isSvg, defaultView, detailViews, facetsOf, fileTagsOf, fileTypesOf, naturalSort, projectSegments, segmentShown, type ProjectSegment, uniqTags, SPLIT_MIN, isWideMetaValue, isWideScalarField, partitionSpecRows, type FileTag, type MediaKind, fmtPixels, fmtSize, fmtTris, glbOf, groupMembers, groupStatus, needsAutoThumb, nextInQueue, overBudget, pendingStatus, reviewKey, reviewProgress, reviewQueue, stepQueue, wallCover, type AssetKind, type AssetLite, type AssetStatus, type FileLite, type VersionLite, type WallTile, metaView, META_COLS, type MetaTable, type CatNames } from '../lib/assets'
import { createCamSync, type CamSync } from '../lib/camSync'
import { Badge, Button, Card, Empty, ErrorState, Input, Segmented, Skeleton, Tip } from '../ui/base'
import { Menu, Panel, PanelBack, ResizeHandle, useResizableWidth } from '../ui/overlay'
import { fileUrl, FileSrcContext, Lightbox, NoDownloadContext, ThumbImg, Thumbs, type ViewShot } from '../ui/attach'
import { DocPane, scrollToHeading, type DocView } from '../ui/fileview'
import { ReviewBar, ReviewHistory, ReviewNav } from './assetReview'
import { AssetLinks, DeleteAsset, VariantSwitcher } from './assetLinks'
import { useActions } from './actions'
import { done, schedule, useAdvance, usePending, usePendingMap } from './verdict'
import { browseAssets, CountPills, DirBrowser, SortMenu, useAssetSort, dirParams, sectionDir, sectionLabel, sectionHint, KeyHint, useBrowse, type Browse } from './assetDir'
import { KeyCaps } from './command'
import { useFillHeight } from './pool'
import { AnimBar, FrameCtx, type FrameCtxValue, type FrameMark } from './animBar'
import { createAnimSync, type AnimSync, type Frame } from '../lib/anim'
import { composeOf } from '../lib/compose'
import { eventsOf } from '../lib/events'
import { assetChromeMode } from '../lib/peek'
import { BaselineChip, BaselineLink, BatchBar, PickBox, ReviewerMenu, SelectButton, SelectCtx, UndoLastBatch, useTileClick, useWallSelect } from './assetBatch'
import { tileCodes } from '../lib/assetBatch'
import { AudioCover, AudioStage, audioRows, PlayChip, VariantPlays } from './assetAudio'
import { FontCover, FontStage } from './assetFont'
import { SvgImg, SvgStage } from './assetSvg'

// 资源库页（R-351 第 3 步，D-1713 方案 B 的图片墙部分）：按项目浏览会话推送的素材。
// 图片墙按批次 / 类别 / 状态筛选；点一格在右侧抽屉里看大图、3D（three.js 按需加载）、版本对比；
// 同一用途的候选（概念图 A / B 版）在墙上收成一格，点开并排比较。
// 审核（第 4 步）：抽屉底部是通过 / 返工的判断栏（app/assetReview.tsx），页头「审片」把当前筛选下的待审素材排成队列逐个过：
// ← → 切换、P 通过、R 返工；下了判断停在这一件，3 秒撤销期走完才翻到下一个待审的（docs/principles.md 第 8 条）。
//
// 目录层级（R-394）：左侧目录 / 手机横滑标签按类别 → 细类逐层筛，图片墙按下一层分组，见 app/assetDir.tsx。
// 批量审核（R-393）：页头「多选」后点选格子（Shift 连选）或全选当前筛选结果，底部操作条一次通过 / 返工，见 app/assetBatch.tsx。
// URL：?p=项目 ID、?b=批次、?c=类别、?sub=细类、?old=1&ob=批次（按批次（旧）一栏）、?st=状态、?ft=文件类型，?asset=A-x 打开素材抽屉，?cmp=批次/组名 打开并排比较，?rv=1 审片模式。

const Viewer3D = lazy(() => import('./viewer3d'))

// AssetExtras：抽屉的数据来源和底栏。所有者用 /api/assets 和判断栏；访客页（R-365）换成 /api/share/<token>/assets，
// 底栏换成访客的留言、上传、下载，不显示审核记录。
export type AssetExtras = { useDetail: typeof useAsset; footer: (a: Detail, shown: number) => ReactNode }
export const AssetExtrasContext = createContext<AssetExtras | null>(null)

// AssetNav：文档之间的相对链接（R-586）和变体/取代关系（R-699）在哪些素材里找、怎么打开。所有者页是本项目全部素材，访客页是分享里的；missing 是找不到时的说明。
export type AssetNav = { list: AssetLite[]; open: (code: string) => void; missing: string; compare?: (uid: string) => void }
export const AssetNavContext = createContext<AssetNav | null>(null)
// AssetCatNamesContext（R-701）：按项目取类别 / 细类中文名，供卡片副行与详情元数据表统一显示中文名。
export const AssetCatNamesContext = createContext<((projectId?: string) => CatNames | undefined) | null>(null)
// 跨篇跳转带的 #章节：打开目标文档后滚到那里（只用一次）
let pendingDocHash = ''

const tone: Record<AssetStatus, 'neutral' | 'wait' | 'run' | 'danger'> = { wip: 'neutral', pending: 'wait', approved: 'run', rework: 'danger' }
// AssetBadge：素材状态；传了 code 时撤销期里先按审核后的状态显示（结果立刻到位）。
export function AssetBadge({ status, code, className }: { status: AssetStatus; code?: string; className?: string }) {
  const e = usePending(code ? reviewKey(code) : undefined)
  const st = pendingStatus(status, e?.act, e?.to)
  return (
    <Badge tone={tone[st]} className={className}>
      {t.asset.status[st]}
    </Badge>
  )
}

// Review：审片模式。queue 是进入时冻结的待审队列（之后审过的留在原位，← → 还能翻回去看）。
// exit(true) 退出后回到图片墙（桌面的审片舞台）；不带参数时留在正在看的这一件（手机的抽屉）。
type Review = { queue: string[]; finished: boolean; go: (code: string) => void; advance: () => void; exit: (toWall?: boolean) => void }

function useAssetParams() {
  const [params, setParams] = useSearchParams()
  const set = (kv: Record<string, string | null>) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      for (const [k, v] of Object.entries(kv)) {
        if (v) n.set(k, v)
        else n.delete(k)
      }
      return n
    })
  return { params, set }
}

const noNames: Record<string, CatNames | undefined> = {}

export function AssetsPage() {
  const list = useAssets()
  const projects = useProjects()
  const desktop = useDesktop()
  const { params, set } = useAssetParams()
  const all = useMemo(() => (list.data?.assets ?? []) as AssetLite[], [list.data])
  // 资源库跟范围走（R-510）：单项目范围固定为该项目。全部 / 工作空间范围默认按项目分段合并查看（D-7455），
  // 每段用该项目自己的类别和批次；?p= 指定项目时（点段里的类别、「单独查看」）进到这个项目的目录，和单项目范围一样浏览。
  const sc = useScope()
  const projOrder = useMemo(() => (projects.data?.projects ?? []).map((p) => p.id), [projects.data])
  const segs = useMemo(() => (sc.projectId ? [] : projectSegments(all, projOrder, sc.inScope)), [all, projOrder, sc])
  const segIds = segs.map((x) => x.project)
  const pick = params.get('p') ?? ''
  const project = sc.projectId ?? (segIds.includes(pick) ? pick : '')
  const merged = !sc.projectId && !project && segs.length > 0
  // 各项目自己的类别名随列表一次拿全（facets.category_names_by_project）；某项目没有时退回合在一起的那份
  const catNames = list.data?.byProject ?? noNames
  const namesOf = useCallback((p?: string) => (p ? catNames[p] : undefined) ?? list.data?.categoryNames, [catNames, list.data?.categoryNames])
  const batch = params.get('b') ?? ''
  const status = params.get('st') ?? ''
  const ftype = params.get('ft') ?? ''
  const q = params.get('q') ?? ''
  const facets = useMemo(() => facetsOf(all, project), [all, project])
  const [sort, setSort] = useAssetSort()
  const b = useBrowse(all, project, params, sort, namesOf(project))
  // 分段：批次不在页头筛（各项目的批次不同，段里照样按「按批次（旧）」分组）；状态、文件类型、关键字、排序对每段都生效
  const [folded, setFolded] = usePref<string[]>('ks.assets.folded', [])
  const segBrowse = useMemo(
    () => (merged ? segs.map((x) => ({ ...x, b: browseAssets(all, x.project, { batch: '', status, ftype, q }, ROOT_DIR, sort, catNames[x.project] ?? list.data?.categoryNames) })) : []),
    [merged, segs, all, status, ftype, q, sort, catNames, list.data?.categoryNames],
  )
  const segFileTypes = useMemo(() => (merged ? naturalSort(new Set(all.filter((a) => segIds.includes(a.project_id)).flatMap(fileTypesOf))) : []), [merged, all, segIds.join()]) // eslint-disable-line react-hooks/exhaustive-deps
  const segCounts = useMemo(() => {
    const c: Record<string, number> = {}
    for (const x of segBrowse) for (const [k, n] of Object.entries(x.b.counts)) c[k] = (c[k] ?? 0) + n
    return c
  }, [segBrowse])
  // 审片队列：分段时排全部段（收起的段也算，和待审数一致）；多选的顺序只算展开的段
  const tiles = merged ? segBrowse.flatMap((x) => x.b.tiles) : b.tiles
  const nameOf = (id: string) => (projects.data?.projects ?? []).find((p) => p.id === id)?.name ?? id
  const review = useReviewMode(all, tiles, params.get('rv') === '1', params.get('asset'), set)
  const pendingN = reviewQueue(tiles).length
  // 桌面上审片是全宽的舞台（R-366，D-1713 方案 B）；手机上仍是底部抽屉里逐个翻
  const stage = review.on && desktop
  // 宽屏（R-396、R-698）：单项目与按项目分段视图下详情都在右侧固定分栏里看，不弹抽屉；审片仍是全宽的舞台
  const split = useSplit()
  const go = (d: AssetDir) => set(dirParams(d))
  const open = all.find((a) => a.code === params.get('asset'))
  const reset = { q: null, b: null, c: null, sub: null, old: null, ob: null, ft: null, st: null, asset: null, cmp: null }
  // 多选（R-393）：墙上的顺序用于 Shift 连选和「全选」；换项目时退出多选
  const order = useMemo(
    () => (merged ? segBrowse.filter((x) => !folded.includes(x.project)).flatMap((x) => x.b.sections.flatMap((s) => tileCodes(s.tiles))) : b.sections.flatMap((s) => tileCodes(s.tiles))),
    [merged, segBrowse, folded, b.sections],
  )
  const ws = useWallSelect(order)
  const exitSelect = ws.exit
  useEffect(() => exitSelect(), [project, merged]) // eslint-disable-line react-hooks/exhaustive-deps
  const nav = useMemo<AssetNav>(
    () => ({
      list: all,
      open: (code) => set({ asset: code, cmp: null }),
      compare: (uid) => set({ cmp: VARIANT_CMP + uid, asset: null }),
      missing: t.asset.doc.linkMissing,
    }),
    [all, set],
  )

  return (
    <AssetCatNamesContext.Provider value={namesOf}>
    <AssetNavContext.Provider value={nav}>
      <div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2 lg:mb-5">
        <h1 className="font-display text-[24px] font-semibold tracking-wide text-fg lg:text-[28px]">{t.asset.title}</h1>
        {!sc.projectId && segs.length > 0 && (
          <Menu
            align="start"
            trigger={
              <Button size="sm" variant="ghost" className="flex-row-reverse text-fg-2" icon={<ChevronDown className="size-4" />}>
                {project ? nameOf(project) : t.asset.byProject}
              </Button>
            }
            items={[
              { label: t.asset.byProject, checked: !project, onSelect: () => set({ ...reset, p: null }) },
              ...segIds.map((p) => ({ label: nameOf(p), checked: p === project, onSelect: () => set({ ...reset, p }) })),
            ]}
          />
        )}
        {merged && (
          <div className="flex flex-wrap items-center gap-2 max-lg:order-last max-lg:w-full lg:ml-2">
            <Segmented
              size="sm"
              value={status || 'all'}
              onChange={(v) => set({ st: v === 'all' ? null : v })}
              options={[{ value: 'all', label: t.asset.all }, ...(list.data?.statuses ?? []).map((s) => ({ value: s, label: t.asset.status[s] ?? s, count: segCounts[s] ?? 0 }))]}
            />
            <FacetMenu label={t.asset.fileType} allLabel={t.asset.allFileTypes} value={ftype} options={segFileTypes} onChange={(v) => set({ ft: v || null })} />
            <AssetSearch value={q} onChange={(v) => set({ q: v.trim() || null })} />
            <SortMenu value={sort} onChange={setSort} />
          </div>
        )}
        {project && (
          <div className="flex flex-wrap items-center gap-2 max-lg:order-last max-lg:w-full lg:ml-2">
            <Segmented
              size="sm"
              value={status || 'all'}
              onChange={(v) => set({ st: v === 'all' ? null : v })}
              options={[{ value: 'all', label: t.asset.all }, ...(list.data?.statuses ?? []).map((s) => ({ value: s, label: t.asset.status[s] ?? s, count: b.counts[s] ?? 0 }))]}
            />
            <FacetMenu label={t.asset.batch} allLabel={t.asset.allBatches} value={batch} options={facets.batches} onChange={(v) => set({ b: v || null })} />
            <FacetMenu label={t.asset.fileType} allLabel={t.asset.allFileTypes} value={ftype} options={facets.fileTypes} onChange={(v) => set({ ft: v || null })} />
            <AssetSearch value={params.get('q') ?? ''} onChange={(v) => set({ q: v.trim() || null })} />
            <SortMenu value={sort} onChange={setSort} />
          </div>
        )}
        <span className="flex-1" />
        {(project || merged) && (
          <div className="flex flex-wrap items-center gap-1">
            <UndoLastBatch />
            {project && <ReviewerMenu project={project} />}
            <SelectButton on={ws.api.on} onClick={ws.api.on ? ws.exit : ws.start} />
          </div>
        )}
        {(project || merged) && (
          <Tip content={pendingN ? t.asset.review.modeTip(pendingN) : t.asset.review.noQueue}>
            <span>
              <Button size="sm" variant={pendingN ? 'primary' : 'secondary'} disabled={!pendingN} icon={<ListChecks className="size-4" />} onClick={review.start} data-review-start="">
                {t.asset.review.mode}
                {pendingN > 0 && <span className="tabular">{pendingN}</span>}
              </Button>
            </span>
          </Tip>
        )}
      </div>

      {list.isPending ? (
        <WallGrid>
          {Array.from({ length: 12 }, (_, i) => (
            <Skeleton key={i} className="h-[232px] rounded-2xl" />
          ))}
        </WallGrid>
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => list.refetch()} />
      ) : merged ? (
        <WallArea>
          {(h) => (
            <div className="lg:flex lg:gap-5" style={h ? { height: h } : undefined}>
              <div className={cx('min-w-0 flex-1', h && 'lg:-mx-2 lg:overflow-y-auto lg:overscroll-contain lg:px-2 lg:pb-4')} data-asset-wall="">
                <ProjectWalls
                  segs={segBrowse}
                  filtered={!!(status || ftype || q.trim())}
                  folded={folded}
                  onFold={(p) => setFolded(folded.includes(p) ? folded.filter((x) => x !== p) : [...folded, p])}
                  nameOf={nameOf}
                  enter={(p, d) => set({ ...reset, ...(d ? dirParams(d) : {}), p, st: status || null, ft: ftype || null, q: q || null })}
                  onClear={() => set(reset)}
                  ws={ws}
                  all={all}
                  order={order}
                  active={params.get('asset')}
                  activeGroup={params.get('cmp')}
                  onOpen={(code) => set({ asset: code, cmp: null })}
                  onGroup={(k) => set({ cmp: k, asset: null })}
                />
              </div>
              {split && <AssetSplit code={stage ? null : params.get('asset')} onClose={() => set({ asset: null })} height />}
            </div>
          )}
        </WallArea>
      ) : !project ? (
        <Card>
          <Empty icon={<Images />} title={t.asset.empty}>
            {t.asset.emptyHint}
          </Empty>
        </Card>
      ) : (
        <WallArea>
          {(h) => (
            <DirBrowser b={b} go={go} openName={open ? (b.dir.asset ? variantLabel(open) : titleOf(open)) : undefined} height={h} detail={split && <AssetSplit code={stage ? null : params.get('asset')} onClose={() => set({ asset: null })} height />}>
              {!tiles.length ? (
                <Card>
                  <Empty
                    icon={<Images />}
                    title={t.asset.noMatch}
                    action={
                      b.filtered && (
                        <Button size="sm" onClick={() => set({ ...reset, p: params.get('p') })}>
                          {t.asset.clearFilter}
                        </Button>
                      )
                    }
                  />
                </Card>
              ) : (
                <SelectCtx.Provider value={ws.api}>
                  <SectionWall b={b} go={go} active={params.get('asset')} activeGroup={params.get('cmp')} onOpen={(code) => set({ asset: code, cmp: null })} onGroup={(k) => set({ cmp: k, asset: null })} />
                  {ws.api.on && <BatchBar sel={ws.sel} list={all} total={order.length} onAll={ws.all} onClear={ws.clear} onExit={ws.exit} />}
                </SelectCtx.Provider>
              )}
            </DirBrowser>
          )}
        </WallArea>
      )}

      {stage && <ReviewStage review={review} code={params.get('asset')} all={all} />}
      <AssetDrawer code={stage || split ? null : params.get('asset')} review={review.on ? review : undefined} onClose={() => set({ asset: null, rv: null })} />
      <CompareDrawer gkey={params.get('cmp')} all={all} onClose={() => set({ cmp: null })} onOpen={(code) => set({ asset: code, cmp: null })} />
    </AssetNavContext.Provider>
    </AssetCatNamesContext.Provider>
  )
}

// ProjectWalls（R-510，D-7455）：全部 / 工作空间范围按项目分段合并查看。段标题写项目名、件数和待审 / 返工数，可收起（记在本机）；
// 段里是这个项目全部素材这一层的图片墙（按它自己的类别分组，旧条目按批次），点组名或「单独查看」进到这个项目的目录。
type SegBrowse = ProjectSegment & { b: Browse }
function ProjectWalls({ segs, filtered, folded, onFold, nameOf, enter, onClear, ws, all, order, ...wall }: WallProps & {
  segs: SegBrowse[]
  filtered: boolean
  folded: string[]
  onFold: (project: string) => void
  nameOf: (project: string) => string
  enter: (project: string, d?: AssetDir) => void
  onClear: () => void
  ws: ReturnType<typeof useWallSelect>
  all: AssetLite[]
  order: string[]
}) {
  const shown = segs.filter((x) => segmentShown(x.b.tiles.length, filtered))
  if (!shown.length)
    return (
      <Card>
        <Empty
          icon={<Images />}
          title={t.asset.noMatch}
          action={
            <Button size="sm" onClick={onClear}>
              {t.asset.clearFilter}
            </Button>
          }
        />
      </Card>
    )
  return (
    <SelectCtx.Provider value={ws.api}>
      <div className="grid gap-7">
        {shown.map((x) => {
          const closed = folded.includes(x.project)
          const name = nameOf(x.project)
          return (
            <section key={x.project} data-asset-project={x.project}>
              <h2 className="mb-3 flex items-center gap-2">
                <button
                  className="flex min-w-0 items-center gap-1.5 text-[15px] font-semibold text-fg hover:text-accent"
                  onClick={() => onFold(x.project)}
                  aria-expanded={!closed}
                  aria-label={closed ? t.asset.unfoldProject(name) : t.asset.foldProject(name)}
                >
                  <ChevronRight className={cx('size-4 shrink-0 text-fg-3 transition-transform', !closed && 'rotate-90')} />
                  <span className="truncate">{name}</span>
                </button>
                <CountPills c={x.count} />
                <span className="h-px flex-1 bg-line" />
                <Button size="sm" variant="ghost" onClick={() => enter(x.project)}>
                  {t.asset.openProject}
                </Button>
              </h2>
              {!closed && <SectionWall b={x.b} go={(d) => enter(x.project, d)} {...wall} />}
            </section>
          )
        })}
      </div>
      {ws.api.on && <BatchBar sel={ws.sel} list={all} total={order.length} onAll={ws.all} onClear={ws.clear} onExit={ws.exit} />}
    </SelectCtx.Provider>
  )
}

// WallArea：1024px 起目录和图片墙铺满页面剩下的高度、各自滚动，页头和筛选不动（R-383，和工作台一样一屏）；更窄时整页照常滚动。
function WallArea({ children }: { children: (h: number | undefined) => ReactNode }) {
  const wide = useMedia('(min-width: 1024px)')
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const h = useFillHeight(el, wide)
  return <div ref={setEl}>{children(wide ? h : undefined)}</div>
}

// 图片墙的格子：每格固定高度（设计原则第 3 条），列数随宽度增加，宽屏上一行放得更多。
export function WallGrid({ children }: { children: ReactNode }) {
  return <div className="grid grid-cols-2 gap-3 sm:grid-cols-[repeat(auto-fill,minmax(190px,1fr))] lg:grid-cols-[repeat(auto-fill,minmax(200px,1fr))] lg:gap-3.5">{children}</div>
}

type WallProps = { active: string | null; activeGroup: string | null; onOpen: (code: string) => void; onGroup: (key: string) => void }

// SectionWall（R-394）：图片墙按目录的下一层分组，组名可点进那一层；不分组时直接是一面墙。所有者页和分享页共用。
export function SectionWall({ b, go, ...p }: WallProps & { b: Browse; go: (d: AssetDir) => void }) {
  // 变体层（R-380）：卡片上的「N 个变体」点进去，列出这件素材和它的变体；变体层里卡片写变体名
  const onFamily = (a: AssetLite) => a.uid && go({ ...ROOT_DIR, cat: a.category, sub: subtypeOf(a), asset: a.uid })
  return (
    <div className="grid gap-5">
      {b.sections.map((s) => {
        const to = sectionDir(s, b.dir)
        const label = sectionLabel(s, b.dir)
        return (
          <section key={`${s.kind}:${s.key}`} data-wall-section={s.key}>
            {s.kind && (
              <h2 className="mb-2.5 flex items-center gap-2 text-[13px]">
                {to ? (
                  <button className="font-medium text-fg-2 hover:text-accent" onClick={() => go(to)}>
                    {label}
                    <KeyHint k={sectionHint(s)} />
                  </button>
                ) : (
                  <span className="font-medium text-fg-3">{label}</span>
                )}
                <span className="text-xs text-fg-3 tabular">{s.assets.length}</span>
                <span className="h-px flex-1 bg-line" />
                {s.kind === 'variant' && s.assets.length > 1 && (
                  <Button size="sm" variant="ghost" icon={<Columns2 className="size-4" />} onClick={() => p.onGroup(VARIANT_CMP + s.key)} data-compare-variants="">
                    {t.asset.compareVariants}
                  </Button>
                )}
              </h2>
            )}
            <AssetWall tiles={s.tiles} {...p} names={b.names} onFamily={b.dir.asset ? undefined : onFamily} variantLayer={!!b.dir.asset} />
          </section>
        )
      })}
    </div>
  )
}

// AssetWall：图片墙（所有者页和访客页共用，R-365）。
export function AssetWall({ tiles, active, activeGroup, onOpen, onGroup, onFamily, variantLayer, names }: WallProps & { tiles: WallTile[]; onFamily?: (a: AssetLite) => void; variantLayer?: boolean; names?: CatNames }) {
  return (
    <WallGrid>
      {tiles.map((tile) =>
        tile.type === 'one' ? (
          <AssetCard
            key={tile.asset.id}
            a={tile.asset}
            names={names}
            active={active === tile.asset.code}
            onOpen={() => onOpen(tile.asset.code)}
            variants={variantLayer ? 0 : tile.variants?.length ? tile.variants.length + 1 : 0}
            onFamily={tile.variants?.length && onFamily ? () => onFamily(tile.asset) : undefined}
            label={variantLayer ? variantLabel(tile.asset) : undefined}
          />
        ) : (
          <GroupCard key={tile.key} tile={tile} names={names} active={activeGroup === tile.key} onOpen={() => onGroup(tile.key)} />
        ),
      )}
    </WallGrid>
  )
}

// useReviewMode：审片模式。进入时把当前筛选下的待审素材排成队列（图片墙顺序，候选组展开）；
// 下了判断后由抽屉里的 useAdvance 在撤销期走完时翻到下一个仍待审的，都审完就停在这里写「已全部审完」。
function useReviewMode(all: AssetLite[], tiles: WallTile[], on: boolean, code: string | null, set: (kv: Record<string, string | null>) => void) {
  const pend = usePendingMap()
  const [queue, setQueue] = useState<string[]>([])
  const [finished, setFinished] = useState(false)
  // 带着 ?rv=1 刷新回来：按当前筛选重新排队，正在看的那个排在最前
  useEffect(() => {
    if (!on || queue.length || !all.length) return
    const q = reviewQueue(tiles)
    if (code && !q.includes(code)) q.unshift(code)
    if (q.length) setQueue(q)
  }, [on, all.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const statusOf = (c: string) => {
    const a = all.find((x) => x.code === c)
    const e = pend.get(reviewKey(c))
    return a ? pendingStatus(a.status, e?.act, e?.to) : undefined
  }
  const go = (c: string) => {
    setFinished(false)
    set({ asset: c, cmp: null })
  }
  return {
    on: on && queue.length > 0,
    queue,
    finished,
    go,
    start: () => {
      const q = reviewQueue(tiles)
      if (!q.length) return
      setQueue(q)
      setFinished(false)
      set({ asset: q[0], rv: '1', cmp: null })
    },
    advance: () => {
      const i = code ? queue.indexOf(code) : -1
      const j = nextInQueue(queue, Math.max(0, i), statusOf)
      if (j === null) setFinished(true)
      else go(queue[j])
    },
    exit: (toWall?: boolean) => {
      setQueue([])
      setFinished(false)
      set(toWall ? { rv: null, asset: null } : { rv: null })
    },
  }
}

// AssetSearch（R-400）：按素材 id 或中文名找，写进地址栏的 q；输入时稍等一下再筛，不每个字都记一条历史。
export function AssetSearch({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const [text, setText] = useState(value)
  useEffect(() => setText(value), [value])
  useEffect(() => {
    if (text === value) return
    const h = setTimeout(() => onChange(text), 250)
    return () => clearTimeout(h)
  }, [text]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="relative w-full min-w-0 sm:w-56">
      <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-fg-3" />
      <Input type="search" value={text} onChange={(e) => setText(e.target.value)} placeholder={t.asset.searchHint} aria-label={t.asset.search} className="h-8 pl-8 sm:h-8" data-asset-search="" />
    </div>
  )
}

export function FacetMenu({ label, allLabel, value, options, onChange }: { label: string; allLabel: string; value: string; options: string[]; onChange: (v: string) => void }) {
  if (options.length < 2 && !value) return null
  return (
    <Menu
      align="start"
      trigger={
        <Button size="sm" className={cx(value && 'border-accent/40 text-accent')}>
          <span className="text-fg-3">{label}</span>
          {value || t.asset.all}
          <ChevronDown className="size-4 text-fg-3" />
        </Button>
      }
      items={[{ label: allLabel, checked: !value, onSelect: () => onChange('') }, ...options.map((o) => ({ label: o, checked: o === value, onSelect: () => onChange(o) }))]}
    />
  )
}

// 图片墙的一格：高度固定（设计原则第 3 条），名字截断。
const cardCls = (active: boolean) =>
  cx(
    'group relative flex h-[220px] flex-col overflow-hidden rounded-2xl border bg-surface text-left shadow-card transition hover:border-line-strong active:scale-[.99]',
    active ? 'border-accent ring-2 ring-accent/30' : 'border-line',
  )
const metaLine = (...xs: (string | number | undefined)[]) => xs.filter((x) => x !== undefined && x !== '').join(t.common.sep)

// ---------- 封面（R-383：只有 GLB 的零件自动生成缩略图） ----------

// 浏览器里渲染好的缩略图（素材编号:版本 → 本页的图片地址），同一页里翻来翻去不重复渲染；所有者页渲染完回传 Hub，之后列表里直接带上。
const localThumbs = new Map<string, string>()
const thumbJobs = new Map<string, Promise<string | null>>()

async function saveAutoThumb(code: string, version: number, blob: Blob) {
  const fd = new FormData()
  fd.append('file', blob, `${code}-v${version}-auto.png`)
  const r = await accelPostForm('/api/files', fd) // 网页上传可经加速地址（R-554）
  if (!r.ok) throw new Error(String(r.status))
  const f = (await r.json()) as { id: string }
  await unwrap(api.POST('/api/assets/{ref}/auto-thumb', { params: { path: { ref: code } }, body: { version, file: f.id } }))
}

function autoThumb(k: string, glb: string, save: { code: string; version: number } | null): Promise<string | null> {
  let job = thumbJobs.get(k)
  if (!job) {
    job = import('./autoThumb')
      .then((m) => m.renderGlbThumb(fileUrl(glb)))
      .then(async (blob) => {
        const url = URL.createObjectURL(blob)
        localThumbs.set(k, url)
        if (save) await saveAutoThumb(save.code, save.version, blob).catch(() => undefined) // 回传失败下次打开再渲染，不打扰
        return url
      })
      .catch(() => null)
    thumbJobs.set(k, job)
  }
  return job
}

type CoverSrc = { id?: string; url?: string; auto: boolean } | null

// useCover：图片墙这一格用哪张图。有预览图用预览图；只有 GLB 的零件用 Hub 存的自动缩略图，还没有时滚到眼前才在浏览器里渲染。
// 访客页（R-365）只在本页渲染、不回传。
function useCover(a: Pick<AssetLite, 'code' | 'kind'>, v: VersionLite | null | undefined, el: HTMLElement | null): CoverSrc {
  const ex = useContext(AssetExtrasContext)
  const qc = useQueryClient()
  const c = wallCover(a.kind, v)
  const need = needsAutoThumb(a.kind, v)
  const k = `${a.code}:${v?.version ?? 0}`
  const [url, setUrl] = useState<string | null>(() => localThumbs.get(k) ?? null)
  const glb = v?.file?.id ?? ''
  const ver = v?.version ?? 0
  useEffect(() => {
    if (!need || !el || !glb) return
    const ready = localThumbs.get(k)
    if (ready) return setUrl(ready)
    let alive = true
    const io = new IntersectionObserver(
      (es) => {
        if (!es.some((e) => e.isIntersecting)) return
        io.disconnect()
        void autoThumb(k, glb, ex ? null : { code: a.code, version: ver }).then((u) => {
          if (!alive || !u) return
          setUrl(u)
          if (!ex) void qc.invalidateQueries({ queryKey: ['assets'] })
        })
      },
      { rootMargin: '240px' },
    )
    io.observe(el)
    return () => {
      alive = false
      io.disconnect()
    }
  }, [need, el, k, glb]) // eslint-disable-line react-hooks/exhaustive-deps
  if (c) return { id: c.file.id, auto: c.auto }
  if (need && url) return { url, auto: true }
  return null
}

// DocStage（R-586）：文档的正文，用统一查看器的面板（Markdown、纯文本、PDF）。Markdown 之间的相对链接跳到对应的那篇，
// #章节 在本篇里跳；相对引用的图片按推送时记下的路径显示；找不到的链接标灰。
function DocStage({ a, v, file }: { a: Detail; v: Ver; file: FileLite }) {
  const nav = useContext(AssetNavContext)
  const src = useContext(FileSrcContext)
  const noDl = useContext(NoDownloadContext)
  const box = useRef<HTMLDivElement>(null)
  const [hash] = useState(() => {
    const h = pendingDocHash
    pendingDocHash = ''
    return h
  })
  const uid = a.uid ?? ''
  const doc = useMemo<DocView>(
    () => ({
      fill: true,
      hash,
      md: {
        link: (href) => {
          const r = resolveDocRef(uid, href)
          if (!r) return null
          if (r.uid === uid) return () => scrollToHeading(box.current ?? document.querySelector('[data-stage="doc"]'), r.hash)
          const to = nav?.list.find((x) => x.uid === r.uid && x.project_id === a.project_id)
          if (!to || !nav) return 'missing'
          return () => {
            pendingDocHash = r.hash
            nav.open(to.code)
          }
        },
        image: (s) => {
          if (!resolveDocRef(uid, s)) return null
          const p = docImage(uid, s, v.previews)
          return p ? src.file(p.id) : 'missing'
        },
        missingLink: nav?.missing ?? t.asset.doc.linkMissing,
        missingImage: t.asset.doc.imageMissing,
      },
    }),
    [uid, hash, nav, a.project_id, v.previews, src],
  )
  return (
    <div ref={box} className="h-full w-full">
      <DocPane f={file} room={{ w: 0, h: 0 }} active src={src} noDl={noDl} phone={false} doc={doc} />
    </div>
  )
}

// DocCover：文档的封面（R-586）——像阅读软件的书架，一页纸上写标题和正文开头几行（Hub 收文档时取好的 excerpt，不下载全文）。
// 纸面和查看器同一张（doc-paper，浅色宣纸、深色暗纸）；格子太小（胶片条、版本行）或 PDF 没有文字时只放文档图标。
export function DocCover({ v, className }: { v?: VersionLite | null; className?: string }) {
  const title = rawDisplayNameOf(v) || (v?.file?.name ?? '').replace(/\.[^.]+$/, '')
  const paras = (v?.excerpt ?? '').split('\n').filter(Boolean)
  const icon = <FileText className="size-9" strokeWidth={1.3} />
  return (
    <div className={cx('doc-paper @container h-full w-full', className)} data-doc-cover={paras.length ? 'excerpt' : 'icon'}>
      {paras.length === 0 ? (
        <div className="flex h-full w-full items-center justify-center text-fg-3">{icon}</div>
      ) : (
        <>
          <div className="flex h-full w-full items-center justify-center text-fg-3 @[9rem]:hidden">{icon}</div>
          <div className="hidden h-full w-full overflow-hidden px-4 pt-9 pb-2 shadow-[inset_7px_0_9px_-7px_rgb(0_0_0/0.18)] [mask-image:linear-gradient(to_bottom,#000_70%,transparent)] @[9rem]:block">
            <div className="font-display truncate text-[14px] leading-snug text-fg">{title}</div>
            <div className="mt-1.5 text-[11.5px] leading-[1.7] text-fg-2" data-doc-excerpt="">
              {paras.map((p, i) => (
                <p key={i} className="indent-[2em]">
                  {p}
                </p>
              ))}
            </div>
          </div>
        </>
      )}
    </div>
  )
}

// AssetCover：一张封面，自动生成的在角上标明。tag = false 时不标（胶片条这类很小的格子只在悬停说明里写）。
export function AssetCover({ a, v, className, tag = true }: { a: Pick<AssetLite, 'code' | 'kind'>; v?: VersionLite | null; className?: string; tag?: boolean }) {
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const c = useCover(a, v, el)
  const svg = !!c?.id && isSvg(coverOf(a.kind, v)) // SVG（R-387）：用 <img> 原样加载，铺棋盘格，不取缩略图
  return (
    <div ref={setEl} className={cx('relative overflow-hidden', c?.auto ? 'bg-[radial-gradient(ellipse_at_50%_40%,var(--color-surface-2),var(--color-sunken))]' : 'bg-sunken', className)} title={c?.auto ? t.asset.autoThumbTip : undefined} data-auto-thumb={c?.auto ? (c.id ? 'saved' : 'local') : undefined}>
      {!c && a.kind === 'audio' ? (
        <AudioCover v={v} />
      ) : !c && a.kind === 'font' ? (
        <FontCover file={v?.file} />
      ) : !c && a.kind === 'doc' ? (
        <DocCover v={v} />
      ) : svg && c?.id ? (
        <SvgImg id={c.id} className="h-full w-full" pad="p-[12%]" />
      ) : !c ? (
        <div className="flex h-full w-full items-center justify-center text-fg-3">
          <BoxIcon className="size-8" strokeWidth={1.4} />
        </div>
      ) : c.id ? (
        <ThumbImg id={c.id} alt="" loading="lazy" draggable={false} className={cx('h-full w-full', c.auto ? 'object-contain p-2' : 'object-cover')} />
      ) : (
        <img src={c.url} alt="" draggable={false} className="h-full w-full object-contain p-2" />
      )}
      {c?.auto && tag && <span className="pointer-events-none absolute right-1.5 bottom-1.5 rounded bg-black/45 px-1.5 text-[11px] leading-[18px] text-white">{t.asset.autoThumb}</span>}
    </div>
  )
}

// 类型标签按种类分色（R-397）：颜色是设计令牌（index.css 的 --kind-*），深浅色各一套；「其他」用中性色。
const kindTone: Record<MediaKind, string> = {
  model: 'bg-kind-model-soft text-kind-model',
  image: 'bg-kind-image-soft text-kind-image',
  audio: 'bg-kind-audio-soft text-kind-audio',
  video: 'bg-kind-video-soft text-kind-video',
  font: 'bg-kind-font-soft text-kind-font',
  doc: 'bg-kind-doc-soft text-kind-doc',
  other: 'bg-sunken text-fg-2',
}

// FileTypeTags（R-388、R-397）：类型标签写成「种类 · 文件类型」（模型 · GLB、图片 · PNG），按种类分色，文字照写不只靠颜色。
// 卡片、详情、分享页共用；一件素材有几种文件就列几个。
export function FileTypeTags({ tags, className }: { tags: FileTag[]; className?: string }) {
  if (!tags.length) return null
  return (
    <span className={cx('flex min-w-0 gap-1 overflow-hidden', className)} data-file-types="">
      {tags.map((x) => (
        <span key={x.type} className={cx('shrink-0 rounded px-1.5 text-[11px] leading-[18px] font-medium whitespace-nowrap', kindTone[x.kind])} data-kind={x.kind}>
          {t.asset.media[x.kind]}
          {t.common.sep}
          <span className="font-mono">{x.type}</span>
        </span>
      ))}
    </span>
  )
}

// AssetCard：一件素材。外层留给多选（R-393）的勾选框，不嵌进按钮里，右上角归勾选框。
// 封面左下角：「N 个变体」（变体拆开存了时点它进到变体层，R-380；多选时不接点击，点格子仍是选中）和「已被取代」。
// label：变体层里写变体名。
export function AssetCard({ a, active, onOpen, variants = 0, onFamily, label, names }: { a: AssetLite; active: boolean; onOpen: () => void; variants?: number; onFamily?: () => void; label?: string; names?: CatNames }) {
  const catNamesCtx = useContext(AssetCatNamesContext)
  const catNames = names ?? catNamesCtx?.(a.project_id)
  const nv = variants
  const tap = useTileClick([a.code], onOpen)
  const selecting = !!useContext(SelectCtx)?.on
  const chipCls = 'flex items-center gap-1 rounded-md bg-black/55 px-1.5 text-[11px] leading-[20px] text-white'
  return (
    <div className="group/tile relative min-w-0" data-asset-tile={a.code}>
      <button onClick={tap.onClick} className={cx(cardCls(active || tap.picked), 'w-full')} data-asset={a.code}>
        <AssetCover a={a} v={a.latest} className="h-[164px] w-full shrink-0" />
        <span className="absolute top-2 left-2 flex flex-col items-start gap-1">
          <AssetBadge status={a.status} code={a.code} className="shadow-xs" />
          <BaselineChip code={a.baseline} />
        </span>
        {(nv > 1 || a.superseded_by) && (
          <span className="pointer-events-none absolute top-[136px] left-2 flex gap-1">
            {nv > 1 && (
              // 能点进变体层时，下面的按钮盖在同一位置上；这里只占位显示
              <span className={cx(chipCls, onFamily && !selecting && 'invisible')} data-variants={nv}>
                <Layers className="size-3" />
                {t.asset.dir.variants(nv)}
              </span>
            )}
            {a.superseded_by && (
              <span className={chipCls} title={t.asset.supersededBy(a.superseded_by.uid || a.superseded_by.code)} data-superseded={a.superseded_by.code}>
                {t.asset.superseded}
              </span>
            )}
          </span>
        )}
        <div className="flex min-h-0 flex-1 flex-col justify-center px-3">
          <div className="truncate text-sm font-medium text-fg" title={a.key}>
            {label ?? titleOf(a)}
          </div>
          {!label && subIdOf(a) && (
            <div className="truncate font-mono text-[11px] text-fg-3" data-asset-id="">
              {a.key}
            </div>
          )}
          <div className="mt-0.5 flex items-center gap-2">
            <div className="min-w-0 flex-1 truncate text-xs text-fg-3">{metaLine(batchesOf(a).join(t.asset.listSep), catLabelOf(catNames, a), t.asset.ver(a.version))}</div>
            <FileTypeTags tags={fileTagsOf(a)} className="shrink-0" />
          </div>
        </div>
      </button>
      <PickBox codes={[a.code]} name={titleOf(a)} />
      {a.kind === 'audio' && a.latest?.file && (
        // 音效（R-381）：封面右下角试听，写着时长；和卡片的点击分开，不打开详情
        <PlayChip file={a.latest.file} audio={a.latest.audio} name={label ?? titleOf(a)} className="absolute top-[135px] right-2" />
      )}
      {nv > 1 && onFamily && !selecting && (
        <button className={cx(chipCls, 'absolute top-[136px] left-2 transition hover:bg-black/75')} onClick={onFamily} title={t.asset.openVariants} data-variants={nv} data-open-variants="">
          <Layers className="size-3" />
          {t.asset.dir.variants(nv)}
        </button>
      )}
    </div>
  )
}

export function GroupCard({ tile, active, onOpen, names }: { tile: Extract<WallTile, { type: 'group' }>; active: boolean; onOpen: () => void; names?: CatNames }) {
  const catNamesCtx = useContext(AssetCatNamesContext)
  const catNames = names ?? catNamesCtx?.(tile.assets[0]?.project_id)
  const shown = tile.assets.slice(0, 3)
  const pend = usePendingMap()
  const st = groupStatus(
    tile.assets.map((a) => {
      const e = pend.get(reviewKey(a.code))
      return { status: pendingStatus(a.status, e?.act, e?.to) }
    }),
  )
  const codes = tile.assets.map((a) => a.code)
  const tap = useTileClick(codes, onOpen)
  return (
    <div className="group/tile relative min-w-0" data-group-tile={tile.key}>
      <button onClick={tap.onClick} className={cx(cardCls(active || tap.picked), 'w-full')} data-group={tile.key}>
        <div className="flex h-[164px] w-full shrink-0 gap-px bg-line">
          {shown.map((a) => (
            <div key={a.id} className="relative min-w-0 flex-1">
              <AssetCover a={a} v={a.latest} tag={false} className="h-full w-full" />
              <span className="absolute bottom-1.5 left-1.5 rounded bg-black/55 px-1.5 text-[11px] font-semibold text-white">{candidateLabel(a)}</span>
            </div>
          ))}
        </div>
        <AssetBadge status={st} className="absolute top-2 left-2 shadow-xs" />
        <Columns2 className={cx('absolute top-2 size-6 rounded-md bg-black/45 p-1 text-white', tap.pickable ? 'right-10' : 'right-2')} />
        <div className="flex min-h-0 flex-1 flex-col justify-center px-3">
          <div className="truncate text-sm font-medium text-fg" title={tile.group}>
            {tile.group}
          </div>
          <div className="mt-0.5 flex items-center gap-2">
            <div className="min-w-0 flex-1 truncate text-xs text-fg-3">{metaLine(tile.batch, catNameOf(catNames, tile.assets[0].category) || tile.assets[0].category, t.asset.candidates(tile.assets.map(candidateLabel)))}</div>
            <FileTypeTags tags={uniqTags(tile.assets.flatMap(fileTagsOf))} className="shrink-0" />
          </div>
        </div>
      </button>
      <PickBox codes={codes} name={tile.group} />
    </div>
  )
}

// ---------- 素材抽屉 ----------

type View = 'image' | 'model' | 'audio' | 'font' | 'doc' | 'compare' | 'compare3d'

const inField = (el: HTMLElement) => !!el.closest?.('input, textarea, [contenteditable=true], [role=menu]')
// 有别的弹层（看大图、别的抽屉）盖在上面时不拦截按键
const covered = (shell: HTMLElement | null) => [...document.querySelectorAll('[data-ks-modal]')].some((m) => !shell || !m.contains(shell))

// useReviewNav：审片时 ← → 在队列里切换（输入时、看大图时不拦截）；下了判断停在这一件，撤销期走完盖印后翻到下一个待审的，
// 撤销期内撤回不翻，自己翻走则取消这次自动跳转。手机抽屉和桌面舞台共用。
function useReviewNav(code: string | null, review: Review | undefined, shell: React.RefObject<HTMLDivElement | null>) {
  useAdvance(code ? reviewKey(code) : undefined, !!review && !review.finished, () => review?.advance(), () => code && review?.go(code))
  const prev = review && code ? stepQueue(review.queue, code, -1) : null
  const next = review && code ? stepQueue(review.queue, code, 1) : null
  const nav = useRef({ prev, next, go: review?.go })
  nav.current = { prev, next, go: review?.go }
  useEffect(() => {
    if (!review) return
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return
      if (inField(e.target as HTMLElement) || covered(shell.current)) return
      const to = e.key === 'ArrowLeft' ? nav.current.prev : e.key === 'ArrowRight' ? nav.current.next : null
      if (to) {
        e.preventDefault()
        nav.current.go?.(to)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [!!review]) // eslint-disable-line react-hooks/exhaustive-deps
  return { prev, next, pos: review && code ? review.queue.indexOf(code) + 1 : 0 }
}

// useSplit（R-396）：视口够宽（SPLIT_MIN）时资源库右侧固定一栏详情，点素材直接在栏里切换，不遮挡图片墙；更窄时仍用抽屉。
export const useSplit = () => useMedia(`(min-width: ${SPLIT_MIN}px)`)

// DetailInner：抽屉和宽屏详情栏共用的内容（审片导航、加载 / 出错、素材详情），只换外壳。
function DetailInner({ q, review, onClose, shell, code }: { q: ReturnType<typeof useAsset>; review?: Review; onClose: () => void; shell: React.RefObject<HTMLDivElement | null>; code: string | null }) {
  const a = q.data
  const { prev, next, pos } = useReviewNav(code, review, shell)
  return (
    <>
      {review && (
        <ReviewNav
          pos={pos}
          total={review.queue.length}
          prev={!!prev}
          next={!!next}
          finished={review.finished}
          onPrev={() => prev && review.go(prev)}
          onNext={() => next && review.go(next)}
          onExit={() => review.exit()}
        />
      )}
      {q.isError ? (
        <div className="p-6">
          <ErrorState error={q.error} />
        </div>
      ) : !a ? (
        <div className="space-y-3 px-5 py-5">
          <Skeleton className="h-6 w-1/2" />
          <Skeleton className="aspect-[4/3] w-full rounded-xl" />
          <Skeleton className="h-24 w-full" />
        </div>
      ) : (
        <AssetBody key={a.code} a={a} onClose={onClose} keys={!!review} shell={shell} />
      )}
    </>
  )
}

export function AssetDrawer({ code, review, onClose }: { code: string | null; review?: Review; onClose: () => void }) {
  const ex = useContext(AssetExtrasContext)
  const q = (ex?.useDetail ?? useAsset)(code)
  const shell = useRef<HTMLDivElement>(null)
  return (
    <Panel open={!!code} onClose={onClose} wide bare title={q.data ? titleOf(q.data) : t.asset.title}>
      <div ref={shell} className="flex min-h-0 flex-1 flex-col">
        <DetailInner q={q} review={review} onClose={onClose} shell={shell} code={code} />
      </div>
    </Panel>
  )
}

// AssetSplit（R-396、R-698）：宽屏时资源库右侧固定的详情栏，内容和抽屉一样（3D / 大图 / 对比、动作播放、判断栏或访客底栏）；
// 左边缘支持拖拽调宽（双击还原默认，按分栏类型持久化到 localStorage）。
// 没选素材时写一句提示；Esc 关掉当前素材（有别的弹层盖着、或正在输入时不拦截）。
// height 给了时（所有者页铺满一屏）占满这一屏的高度；不给时（分享页整页滚动）贴在顶部、高一屏。
export function AssetSplit({ code, onClose, height }: { code: string | null; onClose: () => void; height?: boolean }) {
  const ex = useContext(AssetExtrasContext)
  const q = (ex?.useDetail ?? useAsset)(code)
  const shell = useRef<HTMLDivElement>(null)
  const [containerW, setContainerW] = useState<number>()
  useLayoutEffect(() => {
    const parent = shell.current?.parentElement
    if (!parent) return
    const measure = () => setContainerW(parent.clientWidth || undefined)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(parent)
    return () => ro.disconnect()
  }, [])
  const { width, resizing, handleProps } = useResizableWidth('split', containerW)
  const close = useRef(onClose)
  close.current = onClose
  useEffect(() => {
    if (!code) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || inField(e.target as HTMLElement) || covered(null)) return
      e.preventDefault()
      close.current()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [code])
  return (
    <aside
      ref={shell}
      style={{ width }}
      className={cx(
        'relative flex shrink-0 flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-card',
        !resizing && 'transition-[width] duration-200 ease-out',
        height ? 'h-full' : 'sticky top-4 h-[calc(100dvh-2rem)] self-start',
      )}
      aria-label={t.asset.detail}
      data-asset-split={code ?? ''}
    >
      <ResizeHandle resizing={resizing} handleProps={handleProps} />
      {code ? (
        <DetailInner q={q} onClose={onClose} shell={shell} code={code} />
      ) : (
        <div className="flex flex-1 items-center justify-center p-6">
          <Empty icon={<Images />} title={t.asset.splitEmpty} />
        </div>
      )}
    </aside>
  )
}

// ---------- 审片舞台（R-366，D-1713 方案 B） ----------

// ReviewStage：桌面上的审片——顶栏（返回、进度、按键）、全宽大图 / 3D 舞台、右侧固定的审核栏、底部待审胶片条。
// 盖住侧边栏右边的整块区域，侧边导航保留；Esc 或「资源库」回到图片墙。
function ReviewStage({ review, code, all }: { review: Review; code: string | null; all: AssetLite[] }) {
  const q = useAsset(code)
  const a = q.data
  const shell = useRef<HTMLDivElement>(null)
  const { prev, next } = useReviewNav(code, review, shell)
  const pend = usePendingMap()
  const R = t.asset.review
  const byCode = useMemo(() => new Map(all.map((x) => [x.code, x])), [all])
  const statusOf = (c: string) => {
    const x = byCode.get(c)
    const e = pend.get(reviewKey(c))
    return x ? pendingStatus(x.status, e?.act, e?.to) : undefined
  }
  const prog = reviewProgress(review.queue, statusOf)
  const exit = useRef(review.exit)
  exit.current = review.exit
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || inField(e.target as HTMLElement) || covered(shell.current)) return
      e.preventDefault()
      exit.current(true)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  const film = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const f = film.current
    const curEl = f?.querySelector<HTMLElement>('[aria-current=true]')
    if (!f || !curEl) return
    const left = curEl.offsetLeft - (f.clientWidth - curEl.offsetWidth) / 2
    f.scrollTo({ left: Math.max(0, left), behavior: 'smooth' })
  }, [code])
  const navBtn =
    'flex size-8 items-center justify-center rounded-lg text-fg-2 transition hover:bg-hover hover:text-fg active:scale-95 disabled:pointer-events-none disabled:opacity-30'
  return (
    <div
      ref={shell}
      data-kb="fill"
      data-no-edge-back=""
      className="fixed inset-y-0 right-0 left-0 z-30 flex flex-col bg-bg pt-[var(--mv-safe-t)] pb-[var(--mv-safe-b)] transition-[left] duration-200 ease-out pc:left-[var(--sidebar-w,232px)] pc:pt-0 pc:pb-0"
      data-review-stage=""
    >
      <div className="flex shrink-0 items-center gap-2 border-b border-line bg-surface-2 px-3 py-2 sm:gap-3 sm:px-5 sm:py-2.5">
        <Button size="sm" variant="ghost" icon={<ChevronLeft className="size-4" />} onClick={() => review.exit(true)}>
          {t.asset.title}
        </Button>
        <b className="font-display text-[16px] font-semibold tracking-wide text-fg sm:text-[17px]">{R.mode}</b>
        <span className="hidden h-1.5 w-32 overflow-hidden rounded-full bg-sunken sm:block lg:w-40" aria-hidden>
          <i className="block h-full rounded-full bg-run transition-[width] duration-200" style={{ width: `${review.queue.length ? (prog.done / review.queue.length) * 100 : 0}%` }} />
        </span>
        <span className="text-[13px] text-fg-3 tabular" data-review-progress="">
          {R.reviewed(prog.done, review.queue.length)}
        </span>
        <span className="flex-1" />
        <span className="hidden items-center gap-3 text-xs text-fg-3 lg:flex">
          <span className="flex items-center gap-1">
            <KeyCaps keys={['←', '→']} />
            {R.keySwitch}
          </span>
          <span className="flex items-center gap-1">
            <KeyCaps keys={['P']} />
            {t.verdict.pass('asset')}
          </span>
          <span className="flex items-center gap-1">
            <KeyCaps keys={['R']} />
            {t.verdict.back('asset')}
          </span>
          <span className="flex items-center gap-1">
            <KeyCaps keys={['Esc']} />
            {R.keyExit}
          </span>
        </span>
        <span className="flex items-center">
          <button className={navBtn} disabled={!prev} aria-label={R.prev} onClick={() => prev && review.go(prev)}>
            <ChevronLeft className="size-[18px]" />
          </button>
          <button className={cx(navBtn, 'rotate-180')} disabled={!next} aria-label={R.next} onClick={() => next && review.go(next)}>
            <ChevronLeft className="size-[18px]" />
          </button>
        </span>
      </div>

      <div className="flex min-h-0 flex-1 flex-col pc:flex-row">
        {review.finished ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-2" data-review-done="">
            <span className="flex size-12 items-center justify-center rounded-full bg-run-soft text-run">
              <Check className="size-6" />
            </span>
            <h2 className="mt-2 font-display text-[22px] font-semibold text-fg">{R.allDone}</h2>
            <p className="mb-3 text-sm text-fg-3">{R.summary(review.queue.length, prog.approved, prog.rework)}</p>
            <Button variant="primary" onClick={() => review.exit(true)}>
              {R.backToWall}
            </Button>
          </div>
        ) : q.isError ? (
          <div className="flex-1 p-6">
            <ErrorState error={q.error} />
          </div>
        ) : !a ? (
          <div className="flex min-w-0 flex-1 gap-0">
            <div className="flex-1 p-5">
              <Skeleton className="h-full w-full rounded-xl" />
            </div>
            <div className="w-[360px] space-y-3 border-l border-line p-5">
              <Skeleton className="h-6 w-1/2" />
              <Skeleton className="h-40 w-full" />
            </div>
          </div>
        ) : (
          <AssetBody key={a.code} a={a} onClose={() => review.exit(true)} keys shell={shell} layout="stage" pos={R.position(review.queue.indexOf(a.code) + 1, review.queue.length)} />
        )}
      </div>

      <div ref={film} className="flex h-[112px] shrink-0 gap-2.5 overflow-x-auto border-t border-line bg-surface-2 px-5 py-3" aria-label={R.queue} data-film="">
        {review.queue.map((c, i) => {
          const x = byCode.get(c)
          const cur = c === code && !review.finished
          const st = statusOf(c)
          return (
            <button
              key={c}
              onClick={() => review.go(c)}
              aria-current={cur}
              title={x ? titleOf(x) : c}
              className={cx('relative h-[86px] w-[132px] shrink-0 overflow-hidden rounded-lg border-2 bg-sunken transition', cur ? 'border-accent ring-3 ring-accent/30' : 'border-transparent hover:border-line-strong')}
              data-film-item={c}
            >
              {x && <AssetCover a={x} v={x.latest} tag={false} className="h-full w-full" />}
              <span className="absolute top-1 left-1 rounded bg-black/60 px-1 text-[10px] font-semibold text-white tabular">{i + 1}</span>
              {st && <AssetBadge status={st as AssetStatus} className="absolute bottom-1 left-1 h-[17px] px-1.5 text-[10px] shadow-xs" />}
            </button>
          )
        })}
      </div>
    </div>
  )
}

export type Detail = NonNullable<ReturnType<typeof useAsset>['data']>
type Ver = Detail['versions'][number]

// AssetBody：一条素材的详情。layout = drawer（抽屉 / 分栏 / 二级抽屉：大图在上、信息在下，一起滚动，3D 支持一键全屏）/ stage（审片舞台：大图占满左边，信息和审核栏固定在右侧）。
// top / peek（R-699）：用于二级预览纸（RefPeek），顶栏复用 RefPeek，隐藏重复关闭按钮与只读态不展示的底部审核/删除条。
export function AssetBody({
  a,
  onClose,
  keys = false,
  shell,
  layout = 'drawer',
  pos,
  top,
  peek,
}: {
  a: Detail
  onClose: () => void
  keys?: boolean
  shell: React.RefObject<HTMLDivElement | null>
  layout?: 'drawer' | 'stage'
  pos?: string
  top?: ReactNode
  peek?: boolean
}) {
  const chrome = assetChromeMode({ layout, peek })
  const ex = useContext(AssetExtrasContext)
  const catNames = useContext(AssetCatNamesContext)?.(a.project_id)
  const now = useNow()
  const versions = a.versions
  const [shownN, setShownN] = useState(a.version)
  const v = versions.find((x) => x.version === shownN) ?? versions[0]
  const pair = comparePair(versions.filter((x) => coverOf(a.kind, x)), shownN)
  const glb = glbOf(a.kind, v)
  // 3D 对比（R-392）：两版都有 GLB 时并排看，动作同步播放
  const pair3d = comparePair(versions.filter((x) => glbOf(a.kind, x)), shownN)
  // 音效（R-381）：先试听；有封面图时才有大图
  const sound = audioOf(a.kind, v)
  // 字体（R-387）：先看字形；有封面图时才有大图
  const font = fontOf(a.kind, v)
  // 文档（R-586）：正文用统一查看器的面板，嵌在详情里
  const docFile = docOf(a.kind, v)
  const views: View[] = detailViews({ glb: !!glb, pair: !!pair, pair3d: !!pair3d, audio: !!sound, font: !!font, image: !!coverOf(a.kind, v), doc: !!docFile })
  // 有 GLB 的零件打开时直接看 3D（R-395），可切回大图；只有图片的照旧看大图
  const [view, setView] = useState<View>(() => defaultView(a.kind, v))
  const cur = views.includes(view) ? view : views[0]
  const previews = a.kind !== 'image' && a.kind !== 'doc' ? (v?.previews ?? []).filter((p) => p.mime.startsWith('image/')) : []
  const cover = coverOf(a.kind, v)
  const [pick, setPick] = useState<string | null>(null)
  // 只有 GLB 的零件：大图看自动生成的缩略图（R-383），标明是自动生成的
  const auto = !cover && a.kind === 'part' && v?.auto_thumb ? v.auto_thumb : null
  const main = previews.find((p) => p.id === pick) ?? cover ?? auto
  // 按机位分组（R-376）：预览图按机位排在一起，缩略图下标出机位
  const groups = viewGroups(previews)
  const ordered = groups.flatMap((g) => g.items)
  const variants = variantNames(v?.variants)
  const batchText = batchesOf(a.uid ? a : (v ?? a)).join(t.asset.listSep)
  const variantsText = a.variants?.length || a.parent ? '' : variants.join(t.asset.listSep)
  const submitterText = v ? submitterName(v.submitter) : ''
  const sizeText = fmtSize(v?.size)
  const pixelsText = fmtPixels(v?.pixels)
  const trisText = v ? fmtTris(v.triangles, v.budget) : ''
  const previewText = v?.previews?.length && a.kind !== 'doc' ? t.asset.previewCount(v.previews.length) : ''
  const fileTags = fileTagsOf({ latest: v })
  const catCN = catNameOf(catNames, a.category)
  const subCN = v?.subtype ? subNameOf(catNames, a.category, v.subtype) : ''
  // 固定元信息（R-698、R-701）：顶栏副标题已写编号与版本，此处不再重复「编号」；类别 / 细类优先显示中文名并附英文 key；短字段按 @container 2~4 列排布，长值跨满整行。
  type SpecRow = { key: string; label: string; value: ReactNode; title?: string; wide?: boolean }
  const rawMeta: (SpecRow | null)[] = [
    batchText ? { key: 'batch', label: t.asset.meta.batch, value: batchText, title: batchText, wide: isWideMetaValue(batchText) } : null,
    a.category
      ? {
          key: 'category',
          label: t.asset.meta.category,
          value: catCN ? (
            <>
              {catCN}
              <KeyHint k={a.category} />
            </>
          ) : (
            a.category
          ),
          title: catCN ? `${catCN} (${a.category})` : a.category,
          wide: isWideMetaValue(catCN || a.category),
        }
      : null,
    v?.subtype
      ? {
          key: 'subtype',
          label: t.asset.meta.subtype,
          value: subCN ? (
            <>
              {subCN}
              <KeyHint k={v.subtype} />
            </>
          ) : (
            v.subtype
          ),
          title: subCN ? `${subCN} (${v.subtype})` : v.subtype,
          wide: isWideMetaValue(subCN || v.subtype),
        }
      : null,
    fileTags.length ? { key: 'fileType', label: t.asset.meta.fileType, value: <FileTypeTags tags={fileTags} /> } : null,
    previewText ? { key: 'previews', label: t.asset.meta.previews, value: previewText } : null,
    v?.branch ? { key: 'branch', label: t.asset.meta.branch, value: v.branch, title: v.branch, wide: isWideMetaValue(v.branch) } : null,
    v?.commit ? { key: 'commit', label: t.asset.meta.commit, value: <span className="font-mono text-[12px]">{v.commit.slice(0, 10)}</span>, title: v.commit } : null,
    trisText
      ? {
          key: 'triangles',
          label: t.asset.meta.triangles,
          value: (
            <span className={cx('tabular', overBudget(v?.triangles, v?.budget) && 'text-danger')} title={overBudget(v?.triangles, v?.budget) ? t.asset.overBudget : undefined}>
              {trisText}
            </span>
          ),
        }
      : null,
    sizeText ? { key: 'size', label: t.asset.meta.size, value: <span className="text-[12.5px] tabular">{sizeText}</span>, title: sizeText } : null,
    pixelsText ? { key: 'pixels', label: t.asset.meta.pixels, value: <span className="tabular">{pixelsText}</span>, title: pixelsText } : null,
    ...audioRows(a.kind === 'audio' ? v?.audio : null).map(([label, val], i) => (val ? { key: `audio-${i}`, label, value: val } : null)),
    variantsText ? { key: 'variants', label: t.asset.meta.variants, value: variantsText, title: variantsText, wide: isWideMetaValue(variantsText) } : null,
    submitterText ? { key: 'submitter', label: t.asset.meta.submitter, value: submitterText, title: submitterText, wide: isWideMetaValue(submitterText, { preferWide: true }) } : null,
    v?.source ? { key: 'source', label: t.asset.meta.source, value: v.source, title: v.source, wide: isWideMetaValue(v.source, { preferWide: true }) } : null,
    v?.license ? { key: 'license', label: t.asset.meta.license, value: v.license, title: v.license, wide: isWideMetaValue(v.license, { preferWide: true }) } : null,
  ]
  const rows = partitionSpecRows(rawMeta.filter((x): x is SpecRow => x !== null))
  // 项目特有字段（R-376、R-698）：asset.json 里纸鸢不认识的字段，短标量同样用紧凑多列排布，长正文跨整行
  const fields = useMemo(() => metaView(v?.meta), [v?.meta])
  const scalarRows = useMemo(
    () => partitionSpecRows(fields.scalars.map(([k, val]) => ({ key: k, val, wide: isWideScalarField(k, val) }))),
    [fields.scalars],
  )
  const onStage = layout === 'stage'

  // 通用 3D 全屏查看器（R-698，D-13871 #5）：通过单一稳定的 stageHost Portal 在抽屉/分栏与全屏弹层间迁移舞台 DOM，
  // 避免重复挂载两份 Viewer3D WebGL 上下文或重新拉取 GLB，动画/挂点/相机/版本对比状态完整保留。
  const [fullscreen, setFullscreen] = useState(false)
  const [sideOpen, setSideOpen] = useState(false)
  const fullShell = useRef<HTMLDivElement>(null)
  const activeShell = fullscreen ? fullShell : shell
  const [stageHost] = useState<HTMLDivElement | null>(() => {
    if (typeof document === 'undefined') return null
    const d = document.createElement('div')
    d.className = 'relative h-full w-full'
    return d
  })
  const [inlineSlot, setInlineSlot] = useState<HTMLDivElement | null>(null)
  const [fullSlot, setFullSlot] = useState<HTMLDivElement | null>(null)
  useLayoutEffect(() => {
    if (onStage || !stageHost) return
    const target = fullscreen ? fullSlot : inlineSlot
    if (target && stageHost.parentNode !== target) target.appendChild(stageHost)
  }, [onStage, fullscreen, fullSlot, inlineSlot, stageHost])
  useEffect(() => () => stageHost?.remove(), [stageHost])

  // 动作动画（R-392）：一件素材一个时钟，切版本、切 3D / 3D 对比或进出全屏时动作和进度不丢；动作名、循环标记以这一版的 asset.json 为准
  const sync = useMemo<AnimSync>(() => createAnimSync(), [])
  useEffect(() => sync.setMeta(v?.meta), [sync, v?.meta])
  const [sink, setSinkState] = useState<((m: FrameMark) => void) | null>(null)
  const setSink = useCallback((f: ((m: FrameMark) => void) | null) => setSinkState(() => f), [])
  const dispatchSink = useCallback(
    (m: FrameMark) => {
      if (fullscreen) setSideOpen(true)
      sink?.(m)
    },
    [fullscreen, sink],
  )
  const jump = useCallback(
    (f: Frame) => {
      if (f.v && f.v !== shownN && versions.some((x) => x.version === f.v)) setShownN(f.v) // 旧版本上的意见：先切到那一版
      setView('model')
      sync.select(f.anim, f.t, false)
    },
    [sync, shownN, versions],
  )
  const frameCtx = useMemo<FrameCtxValue>(
    () => ({ sync, version: v?.version ?? a.version, jump, sink: sink ? dispatchSink : null, setSink }),
    [sync, v?.version, a.version, jump, sink, dispatchSink, setSink],
  )
  const animated = (cur === 'model' && !!glb) || (cur === 'compare3d' && !!pair3d)
  const showExpandBtn = !onStage && !fullscreen && animated

  const viewSwitchEl = views.length > 1 && (
    <Segmented
      size="sm"
      value={cur}
      onChange={(x) => setView(x)}
      options={views.map((x) => ({
        value: x,
        label: (
          <span className="flex items-center gap-1.5">
            {x === 'image' ? <ImageIcon className="size-3.5" /> : x === 'doc' ? <FileText className="size-3.5" /> : x === 'audio' ? <AudioLines className="size-3.5" /> : x === 'font' ? <Type className="size-3.5" /> : x === 'model' ? <BoxIcon className="size-3.5" /> : x === 'compare3d' ? <Columns2 className="size-3.5" /> : <SplitSquareHorizontal className="size-3.5" />}
            {x === 'compare' && pair ? `${t.asset.view.compare} ${t.asset.ver(pair.before.version)}` : x === 'compare3d' && pair3d ? `${t.asset.view.compare3d} ${t.asset.ver(pair3d.before.version)}` : t.asset.view[x]}
          </span>
        ),
      }))}
    />
  )
  const viewSwitch = <VariantSwitcher a={a} lead={viewSwitchEl} className={onStage ? '' : 'mb-2.5'} />

  const stageBox = (
    <div
      className={cx(
        'relative w-full overflow-hidden rounded-xl border border-line bg-[radial-gradient(ellipse_at_50%_40%,var(--color-surface-2),var(--color-sunken))]',
        onStage ? 'min-h-0 flex-1' : 'h-full',
      )}
      data-stage={cur}
    >
      {cur === 'doc' && docFile && v ? (
        <DocStage key={docFile.id} a={a} v={v} file={docFile} />
      ) : cur === 'audio' && sound ? (
        <AudioStage key={sound.id} file={sound} audio={v?.audio} />
      ) : cur === 'font' && font ? (
        <FontStage key={font.id} file={font} />
      ) : cur === 'image' && main && isSvg(main) ? (
        <SvgStage key={main.id} id={main.id} />
      ) : cur === 'model' && glb ? (
        <Suspense fallback={null}>
          <Viewer3D key={glb.id} url={fileUrl(glb.id)} className="absolute inset-0 rounded-[11px]" sync={sync} main compose={composeOf(v)} events={eventsOf(v)} topRightInset={showExpandBtn} />
        </Suspense>
      ) : cur === 'compare3d' && pair3d ? (
        <Suspense fallback={null}>
          <div className="absolute inset-0 grid grid-cols-2 divide-x divide-line" data-compare3d="">
            {[pair3d.before, pair3d.after].map((x) => (
              <Viewer3D key={x.id} url={fileUrl(glbOf(a.kind, x)!.id)} className={cx('relative min-w-0', x === pair3d.before ? 'rounded-l-[11px]' : 'rounded-r-[11px]')} sync={sync} label={t.asset.ver(x.version)} main={x === pair3d.after} compose={composeOf(x)} events={eventsOf(x)} topRightInset={showExpandBtn && x === pair3d.after} />
            ))}
          </div>
        </Suspense>
      ) : cur === 'compare' && pair ? (
        <CompareSlider kind={a.kind} before={pair.before} after={pair.after} />
      ) : main ? (
        <Lightbox f={main} group={ordered.length > 1 ? ordered : undefined}>
          <button className="absolute inset-0 cursor-zoom-in">
            <img src={fileUrl(main.id)} alt="" className={cx('h-full w-full object-contain', main === auto && 'p-6')} draggable={false} />
            {main === auto && <span className="pointer-events-none absolute right-2 bottom-2 rounded bg-black/45 px-1.5 py-0.5 text-[11px] text-white">{t.asset.autoThumbTip}</span>}
          </button>
        </Lightbox>
      ) : (
        <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 text-sm text-fg-3">
          <BoxIcon className="size-8" strokeWidth={1.4} />
          {t.asset.noPreview}
        </div>
      )}
      {showExpandBtn && (
        <Tip content={t.asset.fullscreen.open}>
          <button
            type="button"
            aria-label={t.asset.fullscreen.open}
            onClick={() => setFullscreen(true)}
            data-stage-fullscreen=""
            className="absolute top-2 right-2 z-10 flex size-8 items-center justify-center rounded-lg bg-black/45 text-white backdrop-blur transition hover:bg-black/65 active:scale-95"
          >
            <Maximize2 className="size-4" />
          </button>
        </Tip>
      )}
    </div>
  )

  const animBar = animated && <AnimBar sync={sync} className={onStage || fullscreen ? 'shrink-0' : 'mt-2'} />
  // 同一件音效的变体逐个试听（R-381）
  const plays = sound && <VariantPlays a={a} shown={v} />

  const strip = cur === 'image' && previews.length > 1 && (
    <div className={cx('flex gap-3 overflow-x-auto', onStage || fullscreen ? 'shrink-0' : 'mt-2')} aria-label={t.asset.previews} data-views={groups.length}>
      {groups.map((g) => (
        <div key={g.view} className="flex shrink-0 flex-col gap-1">
          <div className="flex gap-2">
            {g.items.map((p) => (
              <button key={p.id} onClick={() => setPick(p.id)} title={p.name} className={cx('h-14 w-20 shrink-0 overflow-hidden rounded-lg border', (main?.id ?? '') === p.id ? 'border-accent ring-2 ring-accent/30' : 'border-line')}>
                <ThumbImg id={p.id} alt="" className="h-full w-full object-cover" />
              </button>
            ))}
          </div>
          {g.view && <span className="truncate text-center text-[12px] text-fg-3">{g.view}</span>}
        </div>
      ))}
    </div>
  )

  const singleShortMeta = rows.filter((r) => !r.wide).length === 1
  const singleShortScalar = scalarRows.filter((r) => !r.wide).length === 1
  const info = (
    <div className="@container">
      {rows.length > 0 && (
        <div className={cx('overflow-hidden rounded-xl border border-line bg-surface', !onStage && !fullscreen && 'mt-3')}>
          <dl className={cx('-mr-px -mb-px grid', singleShortMeta ? 'grid-cols-1' : 'grid-cols-2 @[30rem]:grid-cols-3 @[52rem]:grid-cols-4')} data-asset-meta="">
            {rows.map((r) => (
              <div key={r.key} className={cx('min-w-0 border-r border-b border-line px-2.5 py-1.5 @[30rem]:px-3', r.wide && 'col-span-full')}>
                <dt className="truncate text-[11px] leading-[15px] text-fg-3">{r.label}</dt>
                <dd className={cx('mt-0.5 min-w-0 text-[13px] leading-[19px] text-fg', r.wide ? 'break-words whitespace-pre-wrap' : 'truncate')} title={r.wide ? undefined : r.title}>
                  {r.value}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      )}
      <AssetLinks a={a} />

      {(scalarRows.length > 0 || fields.tables.length > 0 || fields.raw) && (
        <section className="mt-3.5" data-fields>
          <h3 className="mb-1.5 text-[12.5px] font-medium text-fg-3">{t.asset.projectFields}</h3>
          {scalarRows.length > 0 && (
            <div className="overflow-hidden rounded-xl border border-line bg-surface">
              <dl className={cx('-mr-px -mb-px grid', singleShortScalar ? 'grid-cols-1' : 'grid-cols-2 @[30rem]:grid-cols-3 @[52rem]:grid-cols-4')}>
                {scalarRows.map(({ key: k, val, wide }) => (
                  <div key={k} className={cx('min-w-0 border-r border-b border-line px-2.5 py-1.5 @[30rem]:px-3', wide && 'col-span-full')}>
                    <dt className="truncate font-mono text-[11px] leading-[15px] text-fg-3" title={k}>
                      {k}
                    </dt>
                    <dd className={cx('mt-0.5 min-w-0 text-[13px] leading-[19px] text-fg', wide ? 'break-words whitespace-pre-wrap' : 'truncate')} title={wide ? undefined : val}>
                      {val}
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          )}
          {fields.tables.map((tb) => (
            <MetaTableView key={tb.key} tb={tb} />
          ))}
          {fields.raw && <MetaRaw raw={fields.raw} />}
        </section>
      )}

      {versions.length > 1 && (
        <section className="mt-4">
          <h3 className="mb-1.5 text-[12.5px] font-medium text-fg-3">{t.asset.versions}</h3>
          <div className="overflow-hidden rounded-xl border border-line">
            {versions.map((x) => (
              <VersionRow key={x.id} a={a} x={x} latest={x.version === a.version} active={x.version === (v?.version ?? a.version)} now={now} onPick={() => setShownN(x.version)} />
            ))}
          </div>
        </section>
      )}
      <Attachments list={a.attachments} now={now} />
      {!ex && <ReviewHistory reviews={a.reviews} />}
      {pos && <p className="mt-3.5 text-xs text-fg-3 tabular">{pos}</p>}
      {!pos && chrome.showDelete && <DeleteAsset a={a} />}
    </div>
  )

  const head = (
    <div className={cx('flex items-start gap-3 border-b border-line', peek ? 'px-4 pt-1 pb-2.5 sm:px-5' : 'px-5 py-3.5 max-pc:px-3 max-pc:pt-1')}>
      {chrome.showHeaderBack && <PanelBack onClose={onClose} className="-my-1" />}
      <div className="min-w-0 flex-1">
        <div className="truncate font-display text-[17px] font-semibold text-fg" title={a.key}>
          {detailTitleOf(a)}
        </div>
        {subIdOf(a) && (
          <div className="truncate font-mono text-[12px] text-fg-3" data-asset-id="">
            {a.key}
          </div>
        )}
        <div className="mt-0.5 text-[13px] text-fg-3">{metaLine(a.code, t.asset.ver(a.version), relTime(a.updated_at, now))}</div>
      </div>
      <BaselineLink code={a.baseline} />
      <AssetBadge status={a.status as AssetStatus} code={a.code} className="mt-1" />
      {chrome.showHeaderClose && (
        <Button variant="ghost" size="icon-sm" aria-label={t.common.close} onClick={onClose} className="max-pc:hidden">
          <X className="size-4" />
        </Button>
      )}
    </div>
  )
  const footer = !chrome.showFooter ? null : ex ? ex.footer(a, v?.version ?? a.version) : <ReviewBar a={a} shown={v?.version ?? a.version} keys={keys} barRef={activeShell} />

  if (onStage)
    return (
      <FrameCtx.Provider value={frameCtx}>
        <div className="flex min-w-0 flex-1 flex-col gap-3 p-5" data-review-main="">
          {viewSwitch}
          {stageBox}
          {animBar}
          {strip}
          {plays}
        </div>
        <aside className="flex min-h-0 shrink-0 flex-col border-t border-line bg-surface max-pc:max-h-[44%] pc:w-[360px] pc:border-t-0 pc:border-l xl:w-[380px]" data-review-side="">
          {head}
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 py-4">{info}</div>
          {footer}
        </aside>
      </FrameCtx.Provider>
    )

  return (
    <FrameCtx.Provider value={frameCtx}>
      {stageHost && createPortal(stageBox, stageHost)}
      <div className="flex min-h-0 flex-1 flex-col">
        {top}
        {head}
        <div className={cx('min-h-0 flex-1 overflow-y-auto overscroll-contain', peek ? 'px-4 py-3 sm:px-5' : 'px-5 py-4 max-pc:px-3.5')}>
          {viewSwitch}
          <div ref={setInlineSlot} className={cx('relative w-full', cur === 'doc' ? 'h-[min(72vh,52rem)]' : 'aspect-[4/3]')} />
          {!fullscreen && animBar}
          {!fullscreen && strip}
          {!fullscreen && plays}
          {info}
        </div>
        {!fullscreen && footer}
      </div>
      <RDialog.Root open={fullscreen} onOpenChange={(o) => !o && setFullscreen(false)}>
        <RDialog.Portal>
          <RDialog.Content
            aria-describedby={undefined}
            data-ks-modal=""
            data-asset-fullscreen=""
            data-no-edge-back=""
            data-kb="fill"
            onOpenAutoFocus={(e) => e.preventDefault()}
            onInteractOutside={(e) => (e.target as HTMLElement | null)?.closest?.('[data-undo-dock]') && e.preventDefault()}
            className="fixed inset-0 z-[60] flex flex-col bg-bg outline-none"
          >
            <div ref={fullShell} className="flex min-h-0 flex-1 flex-col">
              <RDialog.Title className="sr-only">{detailTitleOf(a)}</RDialog.Title>
              <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b border-line bg-surface-2 px-4 py-2 pt-[max(0.5rem,var(--mv-safe-t))]">
                <div className="flex min-w-0 items-center gap-2">
                  <span className="truncate font-display text-[16px] font-semibold text-fg" title={a.key}>
                    {detailTitleOf(a)}
                  </span>
                  <span className="hidden shrink-0 text-xs text-fg-3 sm:inline">{metaLine(a.code, t.asset.ver(v?.version ?? a.version))}</span>
                  <BaselineLink code={a.baseline} />
                  <AssetBadge status={a.status as AssetStatus} code={a.code} className="shrink-0" />
                </div>
                <VariantSwitcher a={a} lead={viewSwitchEl} className="max-sm:order-last max-sm:w-full" />
                <span className="flex-1" />
                <div className="flex shrink-0 items-center gap-1.5">
                  <Button
                    size="sm"
                    variant={sideOpen ? 'secondary' : 'ghost'}
                    aria-pressed={sideOpen}
                    icon={sideOpen ? <PanelRightClose className="size-4" /> : <PanelRightOpen className="size-4" />}
                    onClick={() => setSideOpen((o) => !o)}
                    data-fullscreen-side-toggle=""
                  >
                    {ex || chrome.fullscreenDetailOnly ? (sideOpen ? t.asset.fullscreen.hideDetail : t.asset.fullscreen.showDetail) : sideOpen ? t.asset.fullscreen.hideSide : t.asset.fullscreen.showSide}
                  </Button>
                  <Button size="icon-sm" variant="ghost" aria-label={t.asset.fullscreen.exit} title={t.asset.fullscreen.exit} onClick={() => setFullscreen(false)} data-fullscreen-close="">
                    <X className="size-4" />
                  </Button>
                </div>
              </div>
              <div className="relative flex min-h-0 flex-1">
                <div className="flex min-w-0 flex-1 flex-col gap-2.5 p-3 sm:p-4" data-fullscreen-stage="">
                  <div ref={setFullSlot} className="relative min-h-0 flex-1" />
                  {animBar}
                  {strip}
                  {plays}
                </div>
                <aside
                  className={cx(
                    'flex w-[360px] shrink-0 flex-col border-l border-line bg-surface xl:w-[400px] max-pc:absolute max-pc:inset-0 max-pc:z-20 max-pc:w-full max-pc:border-l-0',
                    !sideOpen && 'hidden',
                  )}
                  data-fullscreen-side=""
                >
                  <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 py-4 max-pc:px-3.5">{info}</div>
                  {fullscreen && footer}
                </aside>
              </div>
            </div>
          </RDialog.Content>
        </RDialog.Portal>
      </RDialog.Root>
    </FrameCtx.Provider>
  )
}

// Attachments：素材的附件（R-365：访客上传、你收下为附件的文件），图片和录屏能直接看，其它显示为文件块。
function Attachments({ list, now }: { list: Detail['attachments']; now: number }) {
  if (!list.length) return null
  return (
    <section className="mt-5" data-attachments="">
      <h3 className="mb-2 text-[13px] font-medium text-fg-3">{t.asset.attachments}</h3>
      <ul className="space-y-2">
        {list.map((x) => (
          <li key={x.id} className="rounded-xl border border-line px-3 py-2.5">
            <Thumbs files={[x.file]} size="sm" />
            <div className="mt-1.5 truncate text-xs text-fg-3">{metaLine(submitterName(x.submitter), t.asset.ver(x.version), relTime(x.created_at, now))}</div>
            {x.note && <p className="mt-1 text-[13px] whitespace-pre-wrap text-fg-2">{x.note}</p>}
          </li>
        ))}
      </ul>
    </section>
  )
}

// 提交者（D-1782）：会话写会话标题（没有标题时写「会话」），访客写名字；guest 给 R-365 资源库分享预留。
function submitterName(x?: { kind: string; ref?: string; name?: string }): string {
  if (!x?.kind) return ''
  if (x.kind === 'user') return t.asset.submitter.user
  if (x.kind === 'guest') return t.asset.submitter.guest(x.name || x.ref || '')
  return x.name || t.asset.submitter.session // 会话键不上界面（copywriting 2.5）
}

function VersionRow({ a, x, latest, active, now, onPick }: { a: Pick<AssetLite, 'code' | 'kind'>; x: Ver; latest: boolean; active: boolean; now: number; onPick: () => void }) {
  return (
    <button onClick={onPick} aria-pressed={active} className={cx('flex w-full items-center gap-2.5 border-b border-line px-3 py-1.5 text-left text-[13px] last:border-b-0 transition', active ? 'bg-accent-soft/60' : 'hover:bg-hover')}>
      <AssetCover a={a} v={x} tag={false} className="h-8 w-11 shrink-0 rounded-md border border-line [&_svg]:size-4" />
      <b className="w-7 shrink-0 font-mono text-fg">{t.asset.ver(x.version)}</b>
      <span className="min-w-0 flex-1 truncate text-fg-3">{metaLine(latest ? t.asset.current : undefined, relTime(x.created_at, now), x.commit ? x.commit.slice(0, 7) : undefined)}</span>
      {active && !latest && <span className="shrink-0 text-xs text-accent">{t.asset.viewing}</span>}
    </button>
  )
}

// 版本对比：左边旧版、右边新版，拖动分隔线（或方向键）调整；点图进看图，空格切改前 / 改后。触屏上竖着滑照常滚动页面（R-378）。
function CompareSlider({ kind, before, after }: { kind: AssetKind; before: Ver; after: Ver }) {
  const [pos, setPos] = useState(50)
  const b = coverOf(kind, before)!
  const a = coverOf(kind, after)!
  const shot: ViewShot = { ...a, before: b }
  return (
    <div className="absolute inset-0 touch-pan-y select-none" data-no-drag="">
      <img src={fileUrl(b.id)} alt="" className="absolute inset-0 h-full w-full object-contain" draggable={false} />
      <img src={fileUrl(a.id)} alt="" className="absolute inset-0 h-full w-full object-contain" style={{ clipPath: `inset(0 0 0 ${pos}%)` }} draggable={false} />
      <div className="pointer-events-none absolute inset-y-0 w-0.5 -translate-x-1/2 bg-white shadow-[0_0_0_1px_rgb(0_0_0/0.25)]" style={{ left: `${pos}%` }}>
        <span className="absolute top-1/2 left-1/2 flex size-7 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full bg-white text-[11px] font-semibold text-fg shadow-pop">⇆</span>
      </div>
      <input
        type="range"
        min={0}
        max={100}
        value={pos}
        onChange={(e) => setPos(+e.target.value)}
        aria-label={t.asset.compareSlider(before.version, after.version)}
        className="absolute inset-0 h-full w-full cursor-ew-resize opacity-0"
      />
      <span className="pointer-events-none absolute top-2 left-2 rounded bg-black/55 px-1.5 py-0.5 font-mono text-[11px] text-white">{t.asset.ver(before.version)}</span>
      <span className="pointer-events-none absolute top-2 right-2 rounded bg-black/55 px-1.5 py-0.5 font-mono text-[11px] text-white">{t.asset.ver(after.version)}</span>
      <div className="absolute right-2 bottom-2 flex items-center gap-2">
        <span className="pointer-events-none text-[11px] text-fg-3">{t.asset.compareHint}</span>
        <Lightbox f={shot}>
          <button aria-label={t.attach.zoom} className="flex size-8 items-center justify-center rounded-lg bg-black/45 text-white backdrop-blur transition hover:bg-black/65">
            <Maximize2 className="size-4" />
          </button>
        </Lightbox>
      </div>
    </div>
  )
}

// ---------- 并排比较（同一用途的候选；一件素材的变体，R-380） ----------

// MemberViewer：并排比较里的一个 3D 查看器。图片墙的列表不带组合预览（R-407），先取这件素材的详情拿到挂件和参照再加载，免得加载两遍
function MemberViewer({ m, sync, camSync, label, main }: { m: AssetLite; sync: AnimSync; camSync: CamSync; label: string; main: boolean }) {
  const useDetail = useContext(AssetExtrasContext)?.useDetail ?? useAsset
  const d = useDetail(m.code)
  if (d.isPending) return null
  const v = d.data?.versions.find((x) => x.version === m.version) ?? d.data?.latest
  return <Viewer3D url={fileUrl(glbOf(m.kind, m.latest)!.id)} className="absolute inset-0 rounded-[11px]" sync={sync} camSync={camSync} label={label} main={main} compose={composeOf(v)} events={eventsOf(v)} />
}

// CompareMemberFooter（R-701）：对比卡片底部紧凑展示变体中文名、差异说明、关键指标（面数 / 尺寸 / 状态）与直接通过 / 返工审核操作。
function CompareMemberFooter({ m, fam, label, mainVariants, onOpen }: { m: AssetLite; fam: boolean; label: string; mainVariants?: unknown; onOpen: (code: string) => void }) {
  const ex = useContext(AssetExtrasContext)
  const { reviewAsset } = useActions()
  const k = reviewKey(m.code)
  const pend = usePending(k)
  const curStatus = pendingStatus(m.status, pend?.act, pend?.to)
  const [reworking, setReworking] = useState(false)
  const [noteText, setNoteText] = useState('')
  const note = fam ? variantNoteOf(m, mainVariants) : ''
  const tris = fmtTris(m.latest?.triangles, m.latest?.budget)
  const over = overBudget(m.latest?.triangles, m.latest?.budget)
  const dim = fmtSize(m.latest?.size) || fmtPixels(m.latest?.pixels)
  const canPass = !ex && !pend && canReview(curStatus, 'approved')
  const canBack = !ex && !pend && canReview(curStatus, 'rework')
  const showDef = fam && !m.parent && label !== t.asset.defaultVariantTag

  const submit = (verdict: 'approved' | 'rework', comment?: string) => {
    if (pend || !canReview(curStatus, verdict)) return
    const body = { verdict, comment: comment?.trim() || undefined, version: m.version, from: m.status }
    schedule(k, {
      act: verdict === 'approved' ? 'pass' : 'back',
      scene: 'asset',
      subject: m.code,
      to: verdict,
      beacon: { method: 'POST', url: `/api/assets/${encodeURIComponent(m.code)}/review`, body },
      commit: () => done(reviewAsset(m.code, body)),
    })
    if (verdict === 'rework') {
      setReworking(false)
      setNoteText('')
    }
  }

  return (
    <div className="mt-2 space-y-1" data-compare-footer={m.code}>
      <div className="flex items-center gap-1.5">
        <b className="truncate text-sm text-fg" title={m.variant ? `${label} (${m.variant})` : label}>
          {label}
        </b>
        {showDef && <span className="shrink-0 rounded bg-sunken px-1 text-[10.5px] leading-[17px] text-fg-3">{t.asset.defaultVariantTag}</span>}
        <AssetBadge status={m.status} code={m.code} className="shrink-0" />
        <span className="min-w-0 flex-1 truncate text-xs text-fg-3">{metaLine(m.code, t.asset.ver(m.version))}</span>
        <Button size="sm" variant="ghost" className="h-6 shrink-0 px-1.5 text-xs" onClick={() => onOpen(m.code)}>
          {t.asset.openOne}
        </Button>
      </div>
      {note && (
        <p className="truncate text-xs text-fg-2" title={note} data-compare-note="">
          {note}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-3">
        <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-0.5 tabular" data-compare-metrics="">
          {tris && (
            <span className={cx(over && 'font-medium text-danger')} title={over ? t.asset.overBudget : t.asset.meta.triangles}>
              {t.asset.meta.triangles} {tris}
            </span>
          )}
          {dim && <span title={t.asset.meta.size}>{dim}</span>}
        </span>
        {(canPass || canBack) && (
          <span className="flex shrink-0 items-center gap-1" data-compare-actions="">
            {canPass && (
              <Button size="sm" variant="secondary" className="h-6 px-2 text-xs" onClick={() => submit('approved')} data-compare-pass={m.code}>
                {t.verdict.pass('asset')}
              </Button>
            )}
            {canBack && (
              <Button size="sm" variant={reworking ? 'primary' : 'ghost'} className={cx('h-6 px-2 text-xs', !reworking && 'text-danger hover:text-danger')} onClick={() => setReworking((v) => !v)} data-compare-rework={m.code}>
                {t.verdict.back('asset')}
              </Button>
            )}
          </span>
        )}
      </div>
      {reworking && canBack && (
        <form
          className="flex items-center gap-1.5 pt-0.5"
          data-compare-rework-form={m.code}
          onSubmit={(e) => {
            e.preventDefault()
            if (!noteText.trim()) return
            submit('rework', noteText)
          }}
        >
          <Input
            value={noteText}
            onChange={(e) => setNoteText(e.target.value)}
            placeholder={t.asset.review.note}
            className="h-7 min-w-0 flex-1 text-xs"
            autoFocus
          />
          <Button type="submit" size="sm" variant="danger" className="h-7 shrink-0 px-2 text-xs" disabled={!noteText.trim()}>
            {t.asset.compareReworkSubmit}
          </Button>
        </form>
      )}
    </div>
  )
}

export function CompareDrawer({ gkey, all, onClose, onOpen }: { gkey: string | null; all: AssetLite[]; onClose: () => void; onOpen: (code: string) => void }) {
  // ?cmp=v:<素材 id> 比的是这件素材的变体（各自的最新版），其余是同一用途的候选
  const fam = !!gkey?.startsWith(VARIANT_CMP)
  const members = useMemo(() => (!gkey ? [] : fam ? variantFamily(all, gkey.slice(VARIANT_CMP.length)) : groupMembers(all, gkey)), [gkey, fam, all])
  const labelOf = (m: AssetLite) => (fam ? variantLabel(m, first?.latest?.variants) : candidateLabel(m))
  const shots: ViewShot[] = members.map((m) => compareCoverOf(m)?.file).filter((f): f is FileLite => !!f && !isSvg(f)) // SVG 不进看图（看图会把它当文本），在格子里直接显示
  const first = members[0]
  // R-701：含 3D 模型的变体对比默认直进 3D 同步对比（同步动画时钟 + 同步视角旋转缩放）
  const glbs = useMemo(() => members.filter((m) => glbOf(m.kind, m.latest)), [members])
  const can3d = glbs.length >= 2
  const [by, setBy] = useState<'image' | 'model'>(() => defaultCompareMode(members))
  useEffect(() => {
    setBy(defaultCompareMode(members))
  }, [gkey, can3d]) // eslint-disable-line react-hooks/exhaustive-deps
  const sync = useMemo<AnimSync>(() => createAnimSync(), [gkey])
  const camSync = useMemo<CamSync>(() => createCamSync(), [gkey])
  const in3d = by === 'model' && can3d
  return (
    <Panel
      open={!!gkey}
      onClose={onClose}
      wide="approval"
      title={first ? `${t.asset.compareTitle}${t.common.sep}${fam ? titleOf(first) : first.group}` : t.asset.compareTitle}
      subtitle={first ? (fam ? t.asset.compareVariantsSub(members.length) : t.asset.compareSub(first.batch, members.length)) : undefined}
    >
      {can3d && (
        <div className="mb-2.5 flex items-center justify-between gap-2">
          <Segmented
            size="sm"
            value={by}
            onChange={setBy}
            options={[
              { value: 'model', label: <span className="flex items-center gap-1.5"><BoxIcon className="size-3.5" />{t.asset.compareBy.model}</span> },
              { value: 'image', label: <span className="flex items-center gap-1.5"><ImageIcon className="size-3.5" />{t.asset.compareBy.image}</span> },
            ]}
          />
        </div>
      )}
      {in3d ? (
        <div data-compare-3d="">
          <div className={cx('grid gap-3.5', glbs.length === 2 ? 'sm:grid-cols-2' : 'sm:grid-cols-2 lg:grid-cols-3')}>
            {glbs.map((m, i) => (
              <div key={m.id} className="min-w-0" data-candidate={labelOf(m)}>
                <div className="relative aspect-[4/3] overflow-hidden rounded-xl border border-line bg-[radial-gradient(ellipse_at_50%_40%,var(--color-surface-2),var(--color-sunken))]">
                  <Suspense fallback={null}>
                    <MemberViewer m={m} sync={sync} camSync={camSync} label={labelOf(m)} main={i === 0} />
                  </Suspense>
                </div>
                <CompareMemberFooter m={m} fam={fam} label={labelOf(m)} mainVariants={first?.latest?.variants} onOpen={onOpen} />
              </div>
            ))}
          </div>
          <AnimBar sync={sync} className="mt-2.5" />
        </div>
      ) : !members.length ? (
        <Empty icon={<Images />} title={t.asset.notFound} />
      ) : (
        <div className={cx('grid gap-3.5', members.length === 2 ? 'sm:grid-cols-2' : 'sm:grid-cols-2 lg:grid-cols-3')} data-compare-image="">
          {members.map((m) => {
            const c = compareCoverOf(m)
            const f = c?.file ?? null
            return (
              <div key={m.id} className="min-w-0" data-candidate={labelOf(m)}>
                <div className={cx('relative aspect-[4/3] overflow-hidden rounded-xl border border-line', c?.auto ? 'bg-[radial-gradient(ellipse_at_50%_40%,var(--color-surface-2),var(--color-sunken))]' : 'bg-sunken')}>
                  {f && isSvg(f) ? (
                    <SvgImg id={f.id} className="absolute inset-0" />
                  ) : f ? (
                    <Lightbox f={f} group={shots}>
                      <button className="absolute inset-0 cursor-zoom-in">
                        <img src={fileUrl(f.id)} alt="" className={cx('h-full w-full object-contain', c?.auto && 'p-3')} draggable={false} />
                        {c?.auto && <span className="pointer-events-none absolute right-2 bottom-2 rounded bg-black/45 px-1.5 text-[11px] leading-[18px] text-white">{t.asset.autoThumb}</span>}
                      </button>
                    </Lightbox>
                  ) : needsAutoThumb(m.kind, m.latest) ? (
                    <AssetCover a={m} v={m.latest} className="absolute inset-0" />
                  ) : m.kind === 'doc' ? (
                    <DocCover v={m.latest} className="absolute inset-0" />
                  ) : m.kind === 'font' ? (
                    // 字体（R-387）：并排比较时各自写「Aa 永」
                    <FontCover file={m.latest?.file} className="absolute inset-0" />
                  ) : m.kind === 'audio' ? (
                    // 音效（R-381）：并排比较时逐个试听
                    <>
                      <AudioCover v={m.latest} className="absolute inset-0" />
                      {m.latest?.file && <PlayChip file={m.latest.file} audio={m.latest.audio} name={labelOf(m)} className="absolute right-2 bottom-2" />}
                    </>
                  ) : (
                    <div className="absolute inset-0 flex items-center justify-center text-sm text-fg-3">{t.asset.noPreview}</div>
                  )}
                </div>
                <CompareMemberFooter m={m} fam={fam} label={labelOf(m)} mainVariants={first?.latest?.variants} onOpen={onOpen} />
              </div>
            )
          })}
        </div>
      )}
    </Panel>
  )
}

// 项目字段里的对象数组 / 对象（R-401）：默认折叠，展开是小表格，行多时在框内滚动。
function MetaTableView({ tb }: { tb: MetaTable }) {
  return (
    <details className="group mt-2 overflow-hidden rounded-xl border border-line text-[13px]" data-meta-table={tb.key}>
      <summary className="flex cursor-pointer items-center gap-2 px-3 py-1.5 hover:bg-bg-2">
        <ChevronDown className="size-3.5 -rotate-90 text-fg-3 transition-transform group-open:rotate-0" />
        <span className="font-mono text-[12px] text-fg">{tb.key}</span>
        <span className="text-xs text-fg-3">{t.asset.fieldCount(tb.rows.length)}</span>
      </summary>
      <div className="max-h-72 overflow-auto border-t border-line">
        <table className="w-full border-collapse text-left text-[12px]">
          {tb.columns.length > 0 && (
            <thead className="sticky top-0 bg-bg-2 text-fg-3">
              <tr>
                {tb.columns.map((c) => (
                  <th key={c} className="whitespace-nowrap px-3 py-1.5 font-mono font-normal">
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
          )}
          <tbody>
            {tb.rows.map((r, i) => (
              <tr key={i} className="border-t border-line first:border-t-0">
                {r.map((c, j) => (
                  <td key={j} className={cx('max-w-[16rem] truncate px-3 py-1.5', tb.columns.length === 0 && j === 0 ? 'font-mono text-fg-3' : 'text-fg')} title={c}>
                    {c}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {tb.cut && <p className="border-t border-line px-3 py-1.5 text-[12px] text-fg-3">{t.asset.fieldCut(META_COLS)}</p>}
    </details>
  )
}

// 原始数据：整份 meta 的格式化 JSON，默认折叠，可一键复制。
function MetaRaw({ raw }: { raw: string }) {
  return (
    <details className="group mt-2 overflow-hidden rounded-xl border border-line text-[13px]" data-meta-raw>
      <summary className="flex cursor-pointer items-center gap-2 px-3 py-1.5 hover:bg-bg-2">
        <ChevronDown className="size-3.5 -rotate-90 text-fg-3 transition-transform group-open:rotate-0" />
        <span className="text-fg">{t.asset.rawData}</span>
        <Button
          size="sm"
          variant="ghost"
          className="ml-auto h-6 px-2 text-xs"
          onClick={async (e) => {
            e.preventDefault()
            if (await copyText(raw)) toast.success(t.common.copied)
          }}
        >
          {t.common.copy}
        </Button>
      </summary>
      <pre className="max-h-72 overflow-auto border-t border-line bg-bg-2 px-3 py-2 font-mono text-[12px] leading-relaxed">{raw}</pre>
    </details>
  )
}
