import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ClipboardEvent, type CSSProperties, type DragEvent, type PointerEvent as ReactPointerEvent, type ReactNode, type SyntheticEvent } from 'react'
import { AnimatePresence, motion, useMotionValueEvent, useTransform } from 'motion/react'
import { createPortal } from 'react-dom'
import { Dialog } from 'radix-ui'
import { ChevronLeft, ChevronRight, Download, File as FileIcon, FileArchive, FileAudio, FileCode, FileImage, FileJson, FileSpreadsheet, FileText, FileVideo, Loader2, Maximize2, Paperclip, PenLine, Play, X, type LucideIcon } from 'lucide-react'
import { Annotator, shield, useAnnotateTarget } from './annotate'
import { BoxLayer, shotTitle, type Box } from './shots'
import { boxLabel, focusView, type Cite } from '../lib/proofs'
import { toast } from 'sonner'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { pickTier, tierRank, type ThumbTier } from '../lib/thumb'
import { Button, Tip } from './base'
import { G, tracker, useStrip } from './gesture'
import { wheelImage, WheelKind } from '../lib/wheelKind'
import { useSettings } from '../api/queries'
import { accelFetch, accelFileUrl, accelUpload, setAccelScope } from '../lib/accel'
import { UpError } from '../lib/accelcore'
import { fmtSize, isImage, isMedia, isText, isVideo, kindOf, limitFor, previewText, PREVIEW_BYTES, typeLabel, viewable, type FileKind } from '../lib/files'

// 附件：任何可以写字的地方都可以附任意文件（粘贴、拖拽、选择文件，R-221）。
// 图片、录屏显示缩略图并进统一看图；其它文件显示为文件块（图标、文件名、大小），文本类在看图里直接看内容，其余点了下载。

// title / boxes：证据截图的一句话标题与改动框（R-183），只有证据的附图有
export type FileRef = { id: string; name: string; mime: string; size: number; title?: string | null; boxes?: Box[] | null }

// 附件地址的前缀：访客页（R-281）换成 /api/share/<token>/files/，只取分享里的附件（guestToken 用来向访客接口取加速地址的签名密钥）。
// 设了加速地址且可用时（R-369），地址换成加速地址上的签名链接；加载失败时由 lib/accel 逐个换回这里的主地址。
export const setFileBase = (base: string, guestToken?: string) => {
  setAccelScope(base, guestToken)
}
export const fileUrl = (id: string) => accelFileUrl(id)
// 缩小版（R-246）：w 取 480 / 960 / 1920，Hub 首次请求时生成；生成不了会回落原图。
export const thumbUrl = (id: string, w: ThumbTier = 480) => accelFileUrl(id, { w })
// 看大图默认用 1920 档（R-369 省流量），放大查看时再换原图
export const viewUrl = (id: string, full = false) => (full ? fileUrl(id) : thumbUrl(id, 1920))

// ThumbImg：按图实际显示宽度（× 设备像素比）自动选档的图，别处一律用它显示附件图片，不要写死档位。
// 先量好宽度再给 src，只升不降（窗口变宽会换更清楚的档，变窄不换）。
export function ThumbImg({ id, ...rest }: { id: string } & Omit<React.ImgHTMLAttributes<HTMLImageElement>, 'src'>) {
  const ref = useRef<HTMLImageElement>(null)
  const [tier, setTier] = useState<ThumbTier | null>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => {
      const next = pickTier(el.clientWidth, window.devicePixelRatio || 1)
      setTier((cur) => (cur !== null && tierRank(cur) >= tierRank(next) ? cur : next))
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [id])
  return <img ref={ref} src={tier === null ? undefined : thumbUrl(id, tier)} {...rest} />
}
export const downloadUrl = (id: string) => accelFileUrl(id, { download: true })
// NoDownloadContext：为真时不显示下载按钮（R-365：资源库分享关了下载时的访客页），看图、播放照常。
export const NoDownloadContext = createContext(false)
export { isVideo }

// 正在上传的附件数：没传完时不让发送（否则发出去的留言里没有这个附件）。
let uploading = 0
const listeners = new Set<() => void>()
const setUploading = (d: number) => {
  uploading += d
  listeners.forEach((f) => f())
}
export const uploadsBusy = () => uploading > 0
export const useUploading = () =>
  useSyncExternalStore(
    (f) => (listeners.add(f), () => listeners.delete(f)),
    () => uploading > 0,
  )

// 卡住多久算失败：上传途中这么久没有进度，或传完后这么久等不到 Hub 回应。
// iPhone 上选完大视频后，浏览器可能要先准备一阵才开始报进度，给足时间；真卡住了也可以手动取消。
const STALL_MS = 120_000

// 经加速地址上传时（R-554），这么久还没开始报进度就当加速地址不通，改当前地址重传。
const ACCEL_START_MS = 30_000

// uploadOne 上传一个文件，onProgress 报告 0～1 的进度。网页上传链路开着且加速地址可用时先经加速地址传，失败或超时改当前地址重传（R-554）。
function uploadOne(file: File, onProgress: (p: number) => void, onXhr: (x: XMLHttpRequest) => void): Promise<FileRef> {
  return accelUpload('/api/files', (url, viaAccel) => uploadTo(url, viaAccel, file, onProgress, onXhr))
}

// uploadTo 往一个地址传一次。
// 用 XHR 而不是 fetch：要上传进度；连接被反向代理掐断（例如超过它的大小上限）时也能及时报错，不会一直转圈。
// 经加速地址时不带 cookie（凭据在地址里），失败抛 UpError 交给 accelUpload 判断是否改当前地址。
function uploadTo(url: string, viaAccel: boolean, file: File, onProgress: (p: number) => void, onXhr: (x: XMLHttpRequest) => void): Promise<FileRef> {
  return new Promise((resolve, reject) => {
    let sent = 0
    let started = false
    const fd = new FormData()
    fd.append('file', file, file.name || (isMedia(file.type) ? 'image.png' : 'file'))
    const xhr = new XMLHttpRequest()
    let timer = 0
    const arm = () => {
      window.clearTimeout(timer)
      timer = window.setTimeout(() => xhr.abort(), viaAccel && !started ? ACCEL_START_MS : STALL_MS)
    }
    const fail = (msg: string, status: number, fromHub = false, cancelled = false) => {
      window.clearTimeout(timer)
      reject(new UpError(msg, status, fromHub, cancelled))
    }
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) {
        sent = e.loaded / e.total
        onProgress(sent)
      }
      if (e.loaded > 0) started = true
      arm()
    }
    xhr.upload.onload = () => {
      started = true
      arm()
    }
    xhr.onload = () => {
      window.clearTimeout(timer)
      let body: unknown = null
      try {
        body = JSON.parse(xhr.responseText)
      } catch {
        /* 不是 Hub 的 JSON */
      }
      // 413 且不是 Hub 的 JSON：被 Hub 前面的反向代理拦下了
      if (xhr.status === 413 && !body) return fail(t.attach.proxyTooLarge, 413)
      if (xhr.status < 200 || xhr.status >= 300) return fail((body as { detail?: string } | null)?.detail || t.attach.failed, xhr.status, !!body)
      resolve(body as FileRef)
    }
    xhr.onerror = () => fail(t.attach.broken, 0)
    xhr.onabort = () => {
      const cancelled = !!(xhr as XMLHttpRequest & { cancelled?: boolean }).cancelled
      fail(cancelled ? '' : t.attach.stalled(Math.round(sent * 100)), -1, false, cancelled)
    }
    xhr.open('POST', url)
    xhr.withCredentials = !viaAccel
    onXhr(xhr)
    xhr.send(fd)
    arm()
  })
}

// uploadFile：直接上传一个文件（如 3D 查看里截的当前画面，R-392），不显示进度。
export async function uploadFile(file: File): Promise<FileRef> {
  setUploading(1)
  try {
    return await uploadOne(file, () => {}, () => {})
  } finally {
    setUploading(-1)
  }
}

// useAttach：管理一组附图的上传状态。
export function useAttach(value: FileRef[], onChange: (v: FileRef[]) => void) {
  const limits = useSettings().data // 上限在设置里调（R-72）；没拿到时交给 Hub 检查
  const [pending, setPending] = useState<{ key: string; url: string; kind: 'image' | 'video' | 'file'; name: string; progress: number }[]>([])
  const xhrs = useRef(new Map<string, XMLHttpRequest>())
  const latest = useRef(value)
  latest.current = value

  const add = useCallback(
    async (files: File[]) => {
      const list = files
      if (!list.length) return
      // 本次已传完的图：每传完一张都和最新的列表合并。父组件可能还没刷新（例如需求描述要等保存回来），
      // 只用 latest 会让后一张把前一张盖掉——一次选多张只剩一张（R-24）
      const added: FileRef[] = []
      for (const f of list) {
        const { kind, mb } = limitFor(f.type, limits)
        if (mb && f.size > mb * 1024 * 1024) {
          toast.error(kind === 'video' ? t.attach.videoTooLarge(mb) : kind === 'image' ? t.attach.tooLarge(mb) : t.attach.fileTooLarge(f.name, mb))
          continue
        }
        const key = `${f.name}-${f.size}-${Math.random()}`
        const url = kind === 'file' ? '' : URL.createObjectURL(f)
        setPending((p) => [...p, { key, url, kind: kind as 'image' | 'video' | 'file', name: f.name || t.attach.file, progress: 0 }])
        setUploading(1)
        try {
          added.push(
            await uploadOne(
              f,
              (progress) => setPending((p) => p.map((x) => (x.key === key ? { ...x, progress } : x))),
              (x) => xhrs.current.set(key, x),
            ),
          )
          const cur = latest.current
          const next = [...cur, ...added.filter((a) => !cur.some((c) => c.id === a.id))]
          latest.current = next
          onChange(next)
        } catch (e) {
          if (!(e instanceof Error && !e.message)) toast.error(e instanceof Error ? e.message : t.attach.failed) // 手动取消不报错
        } finally {
          xhrs.current.delete(key)
          setUploading(-1)
          setPending((p) => p.filter((x) => x.key !== key))
          if (url) URL.revokeObjectURL(url)
        }
      }
    },
    [onChange, limits],
  )

  const onPaste = useCallback(
    (e: ClipboardEvent) => {
      const files = [...e.clipboardData.files]
      if (files.length) {
        e.preventDefault()
        void add(files)
      }
    },
    [add],
  )

  // 取消一个正在上传的附件
  const cancel = (key: string) => {
    const x = xhrs.current.get(key) as (XMLHttpRequest & { cancelled?: boolean }) | undefined
    if (!x) return
    x.cancelled = true
    x.abort()
  }
  return { pending, add, onPaste, cancel, remove: (id: string) => onChange(latest.current.filter((f) => f.id !== id)) }
}

// Still：GIF 在列表里只显示第一帧，放大后才播放。
function Still({ src, alt }: { src: string; alt: string }) {
  const ref = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    const img = new Image()
    img.onload = () => {
      const c = ref.current
      if (!c) return
      c.width = img.naturalWidth
      c.height = img.naturalHeight
      c.getContext('2d')?.drawImage(img, 0, 0)
    }
    img.src = src
  }, [src])
  return <canvas ref={ref} aria-label={alt} className="size-full object-cover" />
}

function Preview({ f }: { f: FileRef }) {
  if (isVideo(f.mime)) return <video src={`${fileUrl(f.id)}#t=0.1`} muted playsInline preload="metadata" className="size-full object-cover" />
  if (f.mime === 'image/gif') return <Still src={fileUrl(f.id)} alt={f.name} />
  return <ThumbImg id={f.id} alt={f.name} className="size-full object-cover" loading="lazy" />
}

// Thumb：附件缩略图，点击放大；录屏与动图带播放标记。
// group：同组的其它附件，放大后可以左右切换（R-69）。
export function Thumb({ f, onRemove, onAnnotate, size = 'md', group }: { f: FileRef; onRemove?: () => void; onAnnotate?: () => void; size?: 'sm' | 'md'; group?: FileRef[] }) {
  if (!isMedia(f.mime)) return <FileChip f={f} onRemove={onRemove} size={size} group={group} />
  const box = size === 'sm' ? 'size-12' : 'size-16'
  return (
    <span className={cx('group relative inline-block shrink-0', box)}>
      <Lightbox f={f} group={group}>
        <button className={cx('relative block overflow-hidden rounded-lg border border-line bg-sunken transition hover:border-line-strong', box)} aria-label={f.name}>
          <Preview f={f} />
          {(isVideo(f.mime) || f.mime === 'image/gif') && (
            <span className="absolute inset-0 m-auto flex size-6 items-center justify-center rounded-full bg-black/55 text-white">
              <Play className="size-3 translate-x-px fill-current" />
            </span>
          )}
        </button>
      </Lightbox>
      {onAnnotate && isImage(f.mime) && (
        <button onClick={onAnnotate} aria-label={t.annotate.title} className="absolute -bottom-1.5 -left-1.5 flex size-5 pointer-coarse:size-7 items-center justify-center rounded-full border border-line bg-surface text-fg-2 shadow-xs opacity-0 transition group-hover:opacity-100 hover:text-accent focus:opacity-100 max-lg:opacity-100 pointer-coarse:opacity-100">
          <PenLine className="size-3" />
        </button>
      )}
      {onRemove && (
        <button onClick={onRemove} aria-label={t.attach.remove} className="absolute -top-1.5 -right-1.5 flex size-5 pointer-coarse:size-7 items-center justify-center rounded-full border border-line bg-surface text-fg-2 shadow-xs opacity-0 transition group-hover:opacity-100 hover:text-danger focus:opacity-100 max-lg:opacity-100 pointer-coarse:opacity-100">
          <X className="size-3" />
        </button>
      )}
    </span>
  )
}

export function Thumbs({ files, size }: { files?: FileRef[] | null; size?: 'sm' | 'md' }) {
  if (!files?.length) return null
  const group = files.filter(viewable)
  return (
    <div className="flex flex-wrap gap-2">
      {files.map((f) => (
        <Thumb key={f.id} f={f} size={size} group={group} />
      ))}
    </div>
  )
}

const KIND_ICON: Record<FileKind, LucideIcon> = { json: FileJson, table: FileSpreadsheet, code: FileCode, text: FileText, archive: FileArchive, pdf: FileText, image: FileImage, audio: FileAudio, video: FileVideo, file: FileIcon }

// FileIconBox：文件块左边的类型图标
function FileIconBox({ f, className }: { f: { name: string; mime: string }; className?: string }) {
  const Icon = KIND_ICON[kindOf(f)]
  return (
    <span className={cx('flex shrink-0 items-center justify-center rounded-md bg-sunken text-fg-2', className)}>
      <Icon className="size-[18px]" strokeWidth={1.75} />
    </span>
  )
}

// FileChip：非图片附件的文件块——图标、文件名、类型与大小；文本类点了在看图里看内容，其它点了下载。
// 高度与缩略图一致（sm 48px / md 64px），一行里和图片排在一起不跳。
export function FileChip({ f, onRemove, size = 'md', group }: { f: FileRef; onRemove?: () => void; size?: 'sm' | 'md'; group?: FileRef[] }) {
  const noDl = useContext(NoDownloadContext)
  const meta = [typeLabel(f), fmtSize(f.size)].filter(Boolean).join(' · ')
  const body = (
    <>
      <FileIconBox f={f} className={size === 'sm' ? 'size-8' : 'size-10'} />
      <span className="min-w-0 flex-1 text-left">
        <span className="block truncate text-[13px] leading-snug text-fg">{f.name}</span>
        <span className="block truncate text-[11.5px] leading-snug text-fg-3 tabular">{meta}</span>
      </span>
    </>
  )
  const cls = cx('flex w-[13.5rem] max-w-full items-center gap-2 rounded-lg border border-line bg-surface px-2 transition hover:border-line-strong hover:bg-sunken/60', size === 'sm' ? 'h-12' : 'h-16')
  return (
    <span className="group relative inline-flex max-w-full shrink-0">
      {isText(f) ? (
        <Lightbox f={f} group={group}>
          <button type="button" className={cls} title={f.name} aria-label={t.attach.previewOf(f.name)}>
            {body}
          </button>
        </Lightbox>
      ) : noDl ? (
        <span className={cls} title={f.name}>
          {body}
        </span>
      ) : (
        <a href={downloadUrl(f.id)} download={f.name} className={cls} title={t.attach.downloadOf(f.name)} onClick={(e) => e.stopPropagation()}>
          {body}
        </a>
      )}
      {onRemove && (
        <button onClick={onRemove} aria-label={t.attach.remove} className="absolute -top-1.5 -right-1.5 flex size-5 pointer-coarse:size-7 items-center justify-center rounded-full border border-line bg-surface text-fg-2 shadow-xs opacity-0 transition group-hover:opacity-100 hover:text-danger focus:opacity-100 max-lg:opacity-100 pointer-coarse:opacity-100">
          <X className="size-3" />
        </button>
      )}
    </span>
  )
}

// TextPane：看图里预览文本文件的前若干行（只当纯文字显示，不执行任何内容）。
function TextPane({ f, room }: { f: FileRef; room: { w: number; h: number } }) {
  const [state, setState] = useState<{ text: string; lines: number; more: boolean } | 'loading' | 'error'>('loading')
  useEffect(() => {
    let off = false
    const ctl = new AbortController()
    ;(async () => {
      try {
        const res = await accelFetch(fileUrl(f.id), { credentials: 'same-origin', signal: ctl.signal })
        if (!res.ok || !res.body) throw new Error(String(res.status))
        // 只读前一段：大日志不整个下载
        const reader = res.body.getReader()
        const chunks: Uint8Array[] = []
        let n = 0
        let cut = false
        for (;;) {
          const { done, value } = await reader.read()
          if (done) break
          chunks.push(value)
          n += value.length
          if (n >= PREVIEW_BYTES) {
            cut = true
            void reader.cancel()
            break
          }
        }
        const buf = new Uint8Array(Math.min(n, PREVIEW_BYTES))
        let o = 0
        for (const c of chunks) {
          const take = Math.min(c.length, buf.length - o)
          buf.set(c.subarray(0, take), o)
          o += take
          if (o >= buf.length) break
        }
        const raw = new TextDecoder('utf-8', { fatal: false }).decode(buf)
        if (!off) setState(previewText(cut ? raw.replace(/[^\n]*$/, '') : raw, f, cut))
      } catch (e) {
        if (!off && !(e instanceof DOMException && e.name === 'AbortError')) setState('error')
      }
    })()
    return () => {
      off = true
      ctl.abort()
    }
  }, [f])
  return (
    <div className="pointer-events-auto flex flex-col overflow-hidden rounded-lg border border-white/12 bg-[#1b1916] shadow-pop" style={{ width: Math.min(room.w || 960, 960), height: room.h || undefined }}>
      {state === 'loading' ? (
        <div className="flex flex-1 items-center justify-center text-white/60">
          <Loader2 className="size-5 animate-spin" />
        </div>
      ) : state === 'error' ? (
        <div className="flex flex-1 items-center justify-center px-6 text-center text-[13px] text-white/70">{t.attach.previewFailed}</div>
      ) : (
        <>
          <pre className="min-h-0 flex-1 touch-pan-y overflow-auto overscroll-contain px-4 py-3 font-mono text-[12.5px] leading-[1.6] whitespace-pre-wrap break-words text-white/90 select-text [scrollbar-width:thin]">{state.text || t.attach.empty}</pre>
          {state.more && (
            <div className="flex shrink-0 items-center justify-between gap-3 border-t border-white/12 px-4 py-2 text-[12px] text-white/60">
              <span>{t.attach.previewMore(state.lines)}</span>
              <a href={downloadUrl(f.id)} download={f.name} className="shrink-0 text-white/85 underline-offset-2 hover:text-white hover:underline">
                {t.attach.downloadFull}
              </a>
            </div>
          )}
        </>
      )}
    </div>
  )
}

// ViewShot：看图时的一张图。证据截图另带改前（before，对比块）、这张图证明的验收点（cites：证据有验收清单时才有，
// 空数组表示是补充图）和标注文字的写法（explicit：新写法原样显示，老证据去掉开头的编号）。其它地方的图就是普通附件。
export type ViewShot = FileRef & { before?: FileRef | null; cites?: Cite[] | null; explicit?: boolean }

// 看图（R-195）：全站只有这一种看图。上面是「图 i / n · 标题 · 改后 / 改前 · 标注 · 关闭」，
// 有标注或对应验收点时右边多一栏「这张图证明」「标注」（手机上是底部列表），点哪条就放大到哪个框、其余变暗；
// 下面是同组图片的胶片（手机上不显示，左右滑翻页）。空格切改前 / 改后，← → 翻图。没有标注、也不对应验收点的图不显示右栏，只能翻图和缩放。
//
// Lightbox：同组图片排成一条胶片带（R-69）：手指 / 触控板拖多少，带子就跟着走多少；
// 松手按位移与速度决定翻页还是弹回，弹簧动画随时可被新的手势打断、从当前位置接着拖（像 macOS 的可中断动画）。
// 一次手势最多走一页：触控板的惯性滚动到了一页的边界就直接落定，不会连翻。
// focus：打开时直接放大到这张图的第几个框（验收点旁边的证据小图点进来时）。
export function Lightbox({ f, group, focus: focusAt, children }: { f: ViewShot; group?: ViewShot[]; focus?: number | null; children: ReactNode }) {
  const noDl = useContext(NoDownloadContext)
  const [open, setOpen] = useState(false)
  const stop = (e: SyntheticEvent) => e.stopPropagation()
  // 同组里能看的（图片、录屏）；不在组里就只看这一张
  const list: ViewShot[] = group?.some((x) => x.id === f.id) ? group : [f]
  const start = Math.max(0, list.findIndex((x) => x.id === f.id))
  const n = list.length
  const idxOf = (k: number) => (((start + k) % n) + n) % n
  const at = (k: number) => list[idxOf(k)]
  const [stage, setStage] = useState<HTMLDivElement | null>(null)
  const [W, setW] = useState(() => (typeof window === 'undefined' ? 1000 : window.innerWidth))
  const [phone, setPhone] = useState(() => typeof window !== 'undefined' && window.innerWidth < 640)
  useLayoutEffect(() => {
    if (!stage) return
    const measure = () => {
      setW(stage.clientWidth || window.innerWidth)
      setPhone(window.innerWidth < 640)
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(stage)
    return () => ro.disconnect()
  }, [stage])
  // 胶片带：第 k 页在 k * W；拖动、触控板、弹簧都是全站同一套（ui/gesture.tsx 的 useStrip，R-73）
  const strip = useStrip(W, { name: 'viewer' })
  const { pos, go, begin, move, end, wheel } = strip
  const trackX = useTransform(pos, (v) => -v)
  const [k, setK] = useState(0)
  const kRef = useRef(0)
  const [hideBoxes, setHideBoxes] = useState(false) // 标注开关：翻页时保持同一个
  const [focus, setFocus] = useState<number | null>(null) // 当前页放大到的框
  const [lit, setLit] = useState<number | null>(null) // 右栏点中的验收点（第几条清单项）
  const [before, setBefore] = useState(false) // 对比图正在看改前
  useMotionValueEvent(pos, 'change', (v) => {
    const np = Math.round(v / W)
    if (np === kRef.current) return
    kRef.current = np
    setK(np)
    setFocus(null) // 翻到别的图：复原，回到改后
    setLit(null)
    setBefore(false)
  })
  const [host, setHost] = useState<HTMLDivElement | null>(null)
  const cur = at(k)
  const hasBefore = !!cur.before
  useEffect(() => {
    if (!open) return
    // 看图时左右键、空格归看图器：先于后面的需求抽屉（它也用左右键切换需求）拿到并拦下
    const onKey = (e: KeyboardEvent) => {
      if ((e.target as HTMLElement | null)?.closest?.('input, textarea, [contenteditable=true]')) return
      if (e.key === ' ' && hasBefore) {
        e.preventDefault()
        e.stopImmediatePropagation()
        setBefore((v) => !v)
        return
      }
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return
      e.stopImmediatePropagation()
      if (n > 1) go(e.key === 'ArrowRight' ? 1 : -1)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, n, W, hasBefore])
  // 预取前后两张，切换时不闪白
  useEffect(() => {
    if (!open || n < 2) return
    for (const x of [at(k + 1), at(k - 1), at(k + 2), at(k - 2)]) if (isImage(x.mime)) new Image().src = viewUrl(x.id)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, k])

  const nav: Nav | undefined = n > 1 ? { i: idxOf(k), n, go, begin, move, end, wheel } : undefined
  const pages = n > 1 ? [k - 1, k, k + 1] : [0]
  const boxes = cur.boxes ?? []
  const cites = cur.cites
  // 右栏：这张图有标注、或对应了验收点时才有；手机上变成底部列表
  const side = isImage(cur.mime) && (boxes.length > 0 || !!cites?.length)
  const sideW = side && !phone ? 300 : 0
  const sideH = side && phone ? Math.round(Math.min(260, (typeof window === 'undefined' ? 800 : window.innerHeight) * 0.34)) : 0
  const pickBox = (bi: number | null, ck: number | null = null) => {
    setBefore(false)
    setLit(ck)
    setFocus((x) => (ck == null && x === bi ? null : bi))
  }
  const seg = 'rounded-md px-2.5 py-1 text-xs transition pointer-coarse:px-3 pointer-coarse:py-1.5'
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(o) => {
        if (o) {
          strip.stop()
          pos.set(0)
          kRef.current = 0
          setK(0)
          setBefore(false)
          setLit(null)
          setFocus(focusAt ?? null)
          if (focusAt != null) {
            // 从验收点的小图点进来：右栏同时点亮它证明的那条验收点
            const c = f.cites?.find((x) => x.bi === focusAt)
            setLit(c ? c.k : null)
          }
        }
        setOpen(o)
      }}
    >
      <Dialog.Trigger asChild onClick={stop}>
        {children}
      </Dialog.Trigger>
      <AnimatePresence>
        {open && (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="fixed inset-0 z-[70] bg-[#141210]" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.2 }} />
            </Dialog.Overlay>
            <Dialog.Content forceMount aria-describedby={undefined} data-ks-modal="" data-viewer="" data-kb="fill" {...shield} className="fixed inset-0 z-[70] flex flex-col overflow-hidden text-white outline-none">
              <Dialog.Title className="sr-only">{shotTitle(cur)}</Dialog.Title>
              <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="flex shrink-0 flex-wrap items-center gap-x-2.5 gap-y-1.5 px-3 pt-[max(0.625rem,env(safe-area-inset-top))] pb-2.5 text-[13px] sm:flex-nowrap sm:px-4">
                {nav && <span className="shrink-0 text-white/55 tabular">{t.proof.figure(nav.i + 1)} / {nav.n}</span>}
                <span className="min-w-0 flex-1 truncate font-medium max-sm:order-last max-sm:line-clamp-2 max-sm:basis-full max-sm:whitespace-normal" title={shotTitle(cur)}>
                  {shotTitle(cur)}
                </span>
                <span className="ml-auto flex shrink-0 items-center gap-2.5">
                  {hasBefore && (
                    <span className="inline-flex shrink-0 rounded-lg border border-white/25 bg-black/40 p-0.5" role="group" aria-label={t.viewer.toggleHint} title={t.viewer.toggleHint}>
                      <button className={cx(seg, !before ? 'bg-white text-black' : 'text-white/80 hover:text-white')} aria-pressed={!before} onClick={() => setBefore(false)}>
                        {t.viewer.after}
                      </button>
                      <button className={cx(seg, before ? 'bg-white text-black' : 'text-white/80 hover:text-white')} aria-pressed={before} onClick={() => setBefore(true)}>
                        {t.viewer.before}
                      </button>
                    </span>
                  )}
                  {boxes.length > 0 && !before && (
                    <button aria-pressed={!hideBoxes} onClick={() => setHideBoxes((v) => !v)} className={cx('shrink-0 rounded-lg border border-white/25 p-0.5', 'bg-black/40')}>
                      <span className={cx(seg, 'block', !hideBoxes ? 'bg-white text-black' : 'text-white/80 hover:text-white')}>{t.viewer.boxes}</span>
                    </button>
                  )}
                  {!noDl && (
                    <a href={downloadUrl(cur.id)} download={cur.name} aria-label={t.attach.download} title={t.attach.download} className="flex size-9 shrink-0 items-center justify-center rounded-full bg-white/12 text-white transition hover:bg-white/25 active:scale-95">
                      <Download className="size-[17px]" />
                    </a>
                  )}
                  <Dialog.Close asChild>
                    <button aria-label={t.common.close} className="flex size-9 shrink-0 items-center justify-center rounded-full bg-white/12 text-white transition hover:bg-white/25 active:scale-95">
                      <X className="size-[18px]" />
                    </button>
                  </Dialog.Close>
                </span>
              </motion.div>
              <div ref={setStage} className="relative min-h-0 flex-1 overflow-hidden">
                <motion.div className="absolute inset-0" style={{ x: trackX }}>
                  {pages.map((j) => (
                    <div key={j} className="absolute inset-0" style={{ transform: `translateX(${j * W}px)` }}>
                      <Viewer
                        f={at(j)}
                        active={j === k}
                        intro={j === 0}
                        chromeHost={host}
                        onClose={() => setOpen(false)}
                        nav={nav}
                        hideBoxes={hideBoxes}
                        focus={j === k ? focus : null}
                        before={j === k && before}
                        onUnfocus={() => {
                          setFocus(null)
                          setLit(null)
                        }}
                        padRight={j === k ? sideW : at(j).boxes?.length || at(j).cites?.length ? sideW : 0}
                        padBottom={j === k ? sideH : 0}
                      />
                    </div>
                  ))}
                </motion.div>
                <div ref={setHost} className="pointer-events-none absolute inset-0" style={{ right: sideW, bottom: sideH }} />
                {side && (
                  <motion.aside
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0 }}
                    className={cx(
                      'absolute overflow-y-auto overscroll-contain bg-[#1b1916]/95 px-3 pb-4 text-[13px] text-white/90 [scrollbar-width:thin]',
                      phone ? 'inset-x-0 bottom-0 border-t border-white/12 pb-[max(1rem,var(--safe-b))]' : 'top-0 right-0 bottom-0 border-l border-white/12',
                    )}
                    style={phone ? { height: sideH } : { width: sideW }}
                  >
                    {cites && (
                      <>
                        <h3 className="mt-3 mb-1.5 px-2 text-[11.5px] font-medium tracking-[0.05em] text-white/55">{t.viewer.proves}</h3>
                        {cites.length ? (
                          cites.map((c) => (
                            <button key={c.k} onClick={() => pickBox(c.bi, c.k)} className={cx('flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left leading-normal transition', lit === c.k ? 'bg-white/14' : 'hover:bg-white/8')}>
                              <span className={cx('mt-px shrink-0', c.result === 'fail' ? 'text-[#ec7a63]' : c.result === 'ask' ? 'text-[#e8b54a]' : 'text-[#72c7a0]')}>{c.result === 'fail' ? '✕' : c.result === 'ask' ? '?' : '✓'}</span>
                              <span className="min-w-0 break-words">
                                {c.n}. {c.text}
                              </span>
                            </button>
                          ))
                        ) : (
                          <p className="px-2 py-1 text-[12.5px] text-white/50">{t.viewer.proveNone}</p>
                        )}
                      </>
                    )}
                    {boxes.length > 0 && (
                      <>
                        <h3 className="mt-3 mb-1.5 px-2 text-[11.5px] font-medium tracking-[0.05em] text-white/55">
                          {t.viewer.marks(boxes.length)}
                          {before && t.viewer.marksBefore}
                        </h3>
                        {boxes.map((b, bi) => (
                          <button key={bi} onClick={() => pickBox(bi)} className={cx('flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left leading-normal transition', focus === bi && lit == null ? 'bg-white/14' : 'hover:bg-white/8')}>
                            <span className="mt-0.5 flex h-[18px] min-w-5 shrink-0 items-center justify-center rounded-[4px] bg-seal px-1 text-[11px] font-semibold text-seal-fg tabular">{bi + 1}</span>
                            <span className="min-w-0 break-words">{boxLabel(b, !!cur.explicit) || shotTitle(cur)}</span>
                          </button>
                        ))}
                      </>
                    )}
                  </motion.aside>
                )}
              </div>
              {nav && !phone && (
                <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="flex shrink-0 gap-2 overflow-x-auto border-t border-white/12 px-3.5 py-2.5 [scrollbar-width:thin]">
                  {list.map((x, i) => (
                    <button
                      key={x.id + i}
                      aria-label={shotTitle(x)}
                      onClick={() => i !== nav.i && go(i - nav.i)}
                      className={cx('relative h-[58px] w-[92px] shrink-0 overflow-hidden rounded-[7px] border-2 bg-white/5 transition', i === nav.i ? 'border-white' : 'border-transparent opacity-70 hover:opacity-100')}
                    >
                      {isVideo(x.mime) ? (
                        <video src={`${fileUrl(x.id)}#t=0.1`} muted playsInline preload="metadata" className="size-full object-cover object-left-top" />
                      ) : isImage(x.mime) ? (
                        <ThumbImg id={x.id} alt="" loading="lazy" className="size-full object-cover object-left-top" />
                      ) : (
                        <span className="flex size-full flex-col items-center gap-1 px-1.5 pt-2 text-white/75">
                          <FileText className="size-4 shrink-0" />
                          <span className="block w-full truncate text-center text-[10.5px]">{x.name}</span>
                        </span>
                      )}
                      <span className="absolute bottom-[3px] left-[3px] rounded-[4px] bg-black/60 px-1 text-[10.5px] leading-[15px] tabular">{t.proof.figure(i + 1)}</span>
                    </button>
                  ))}
                </motion.div>
              )}
            </Dialog.Content>
          </Dialog.Portal>
        )}
      </AnimatePresence>
    </Dialog.Root>
  )
}

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v))
type View = { s: number; x: number; y: number }

// Viewer：胶片带上的一页。滚轮上下滚（鼠标滚轮、触控板双指上下滑）与触控板捏合缩放，放大后拖动平移；
// 触屏双指缩放、单指拖动、下滑关闭；单击任意处关闭（拖动、平移、捏合后松手不算；放大到某个框时单击是复原）。
// 左右滑（触屏左右拖、触控板双指左右滑）交给胶片带翻页。翻页按钮、缩放复原等只由当前页画在胶片带外面（chromeHost）。
// focus：放大到第几个框（右栏点的、或从证据小图点进来的）；before：对比图看改前（不画框）。
// padRight / padBottom：右栏（手机上是底部列表）占掉的宽 / 高，图在剩下的地方居中。
// 清晰度：静止时图片不挂 transform；放大停下后直接按放大后的宽高排版，让浏览器按原图高质量重采样，
// 只有手势和动画进行中才用 transform 跟手（R-121）。
type Nav = { i: number; n: number; go: (d: number) => void; begin: () => void; move: (dx: number) => void; end: () => void; wheel: (dx: number, dy: number, t?: number) => boolean }

function Viewer({
  f,
  onClose,
  nav,
  active = true,
  intro = true,
  chromeHost,
  hideBoxes = false,
  focus = null,
  before = false,
  onUnfocus,
  padRight = 0,
  padBottom = 0,
}: {
  f: ViewShot
  onClose: () => void
  nav?: Nav
  active?: boolean
  intro?: boolean
  chromeHost?: HTMLElement | null
  hideBoxes?: boolean
  focus?: number | null
  before?: boolean
  onUnfocus?: () => void
  padRight?: number
  padBottom?: number
}) {
  const box = useRef<HTMLDivElement>(null)
  const area = useRef<HTMLDivElement>(null)
  const [v, setV] = useState<View>({ s: 1, x: 0, y: 0 })
  const [smooth, setSmooth] = useState(false)
  const [live, setLive] = useState(false) // 手势 / 动画进行中：用 transform 跟手；停下后换成真实宽高
  const liveTimer = useRef(0)
  const [nat, setNat] = useState<{ w: number; h: number } | null>(null)
  // 默认看 1920 档，放大过一次就换原图（R-369）
  const [full, setFull] = useState(false)
  if (v.s > 1 && !full) setFull(true)
  const [room, setRoom] = useState<{ w: number; h: number }>({ w: 0, h: 0 }) // 放图的地方（去掉边距和右栏）
  const cur = useRef(v)
  cur.current = v
  const pts = useRef(new Map<number, { x: number; y: number }>())
  const pinch = useRef<{ d: number; c: { x: number; y: number }; base: View } | null>(null)
  const drag = useRef<{ x: number; y: number; base: View; touch: boolean; axis?: 'x' | 'y'; tr?: ReturnType<typeof tracker> } | null>(null)
  const moved = useRef(false)
  const target = useAnnotateTarget()
  const [annotating, setAnnotating] = useState(false)
  const onBackdrop = useRef(false) // 按下时是否在图片外（指针捕获后 click 的 target 不可靠）
  const video = isVideo(f.mime)
  const text = !video && !isImage(f.mime) // 文本文件：只预览内容，不缩放、不标注
  const still = video || text // 不接管缩放、平移
  const src = before && f.before ? f.before : f

  useLayoutEffect(() => {
    const el = area.current
    if (!el) return
    const measure = () => setRoom({ w: el.clientWidth, h: el.clientHeight })
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  // 以屏幕点 (cx, cy)（相对放图区域中心）为锚点缩放到 ns。
  const zoomAt = (ns: number, cx: number, cy: number, base = cur.current): View => {
    const s = clamp(ns, 1, 8)
    if (s === 1) return { s: 1, x: 0, y: 0 }
    const k = s / base.s
    return { s, x: cx - (cx - base.x) * k, y: cy - (cy - base.y) * k }
  }
  const rel = (x: number, y: number) => {
    const r = (area.current ?? box.current!).getBoundingClientRect()
    return { x: x - r.left - r.width / 2, y: y - r.top - r.height / 2 }
  }
  const wake = (ms = 160) => {
    setLive(true)
    window.clearTimeout(liveTimer.current)
    liveTimer.current = window.setTimeout(() => setLive(false), ms)
  }
  // 手势里改视图：先切回 transform 跟手
  const track = (nv: View) => {
    wake()
    setV(nv)
  }
  // 动画：先在当前视图上切回 transform（几何不变），下一帧再改目标，过渡才有起点
  const animate = (nv: View) => {
    wake(380)
    setSmooth(true)
    requestAnimationFrame(() => requestAnimationFrame(() => setV(nv)))
    window.setTimeout(() => setSmooth(false), 360)
  }
  useEffect(() => () => window.clearTimeout(liveTimer.current), [])
  // 翻走的那一页复原，翻回来时不是放大的
  useEffect(() => {
    if (!active) setV({ s: 1, x: 0, y: 0 })
  }, [active])
  // 适配缩放：图按原尺寸放进放图区域（不放大）
  const fit = nat && room.w && room.h ? Math.min(1, room.w / nat.w, room.h / nat.h) : 0
  // 放大到框：框占放图区域六成左右；取消时复原
  const focused = useRef(false)
  useEffect(() => {
    if (!active || still) return
    const b = focus != null && !before ? f.boxes?.[focus] : null
    if (b && nat && fit) {
      focused.current = true
      animate(focusView(b, { w: nat.w * fit, h: nat.h * fit }, room, nat.w))
    } else if (focused.current) {
      focused.current = false
      animate({ s: 1, x: 0, y: 0 })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focus, before, !!nat, fit, active])

  const navRef = useRef(nav)
  navRef.current = nav
  useEffect(() => {
    const el = box.current
    if (!el || still) return
    // 捏合（带 ctrlKey 的滚轮事件）缩放。鼠标滚轮照旧：上下缩放，左右交给胶片带跟手翻页（R-69、R-121）。
    // 触控板双指滑动（R-378）：放大后跟手平移；没放大时左右翻页，上下不再缩放。鼠标和触控板的判别见 lib/wheelKind.ts。
    const kinds = new WheelKind()
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const p = rel(e.clientX, e.clientY)
      const mode = e.deltaMode // 先读 deltaMode（Firefox 只在这样时才按行报鼠标滚轮）
      const unit = mode === 1 ? 16 : mode === 2 ? 400 : 1 // 按行 / 按页滚动的换成像素
      const dx = e.deltaX * unit
      const dy = e.deltaY * unit
      const kind = kinds.feed({ dx, dy, mode, ctrl: e.ctrlKey, shift: e.shiftKey, wdy: (e as WheelEvent & { wheelDeltaY?: number }).wheelDeltaY, t: e.timeStamp })
      const act = wheelImage(kind, { zoomed: cur.current.s > 1 })
      if (act === 'zoom') return track(zoomAt(cur.current.s * Math.exp(-dy * 0.01), p.x, p.y))
      if (act === 'pan') return track({ ...cur.current, x: cur.current.x - dx, y: cur.current.y - dy })
      if (navRef.current?.wheel(dx, dy, e.timeStamp)) return
      if (act === 'nav') return
      if (Math.abs(dy) >= Math.abs(dx)) track(zoomAt(cur.current.s * Math.exp(-dy * 0.0025), p.x, p.y))
      else if (cur.current.s > 1) track({ ...cur.current, x: cur.current.x - dx }) // 单张图没法翻页：放大后左右滑平移
    }
    // Safari 的触控板捏合走手势事件。
    let gBase = cur.current
    const onGStart = (e: Event) => {
      e.preventDefault()
      gBase = cur.current
    }
    const onGChange = (e: Event) => {
      e.preventDefault()
      const g = e as Event & { scale: number; clientX: number; clientY: number }
      const p = rel(g.clientX, g.clientY)
      track(zoomAt(gBase.s * g.scale, p.x, p.y, gBase))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    el.addEventListener('gesturestart', onGStart)
    el.addEventListener('gesturechange', onGChange)
    return () => {
      el.removeEventListener('wheel', onWheel)
      el.removeEventListener('gesturestart', onGStart)
      el.removeEventListener('gesturechange', onGChange)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [still])

  const onDown = (e: ReactPointerEvent) => {
    onBackdrop.current = e.target === e.currentTarget
    if (video || (text && e.pointerType !== 'touch')) return // 鼠标在文本上是选文字
    ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
    pts.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    moved.current = false
    if (pts.current.size === 2) {
      const [a, b] = [...pts.current.values()]
      pinch.current = { d: Math.hypot(a.x - b.x, a.y - b.y), c: rel((a.x + b.x) / 2, (a.y + b.y) / 2), base: cur.current }
      drag.current = null
    } else if (pts.current.size === 1) {
      drag.current = { x: e.clientX, y: e.clientY, base: cur.current, touch: e.pointerType === 'touch', tr: tracker() }
    }
  }
  const onMove = (e: ReactPointerEvent) => {
    if (!pts.current.has(e.pointerId)) return
    pts.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    if (pinch.current && pts.current.size >= 2) {
      const [a, b] = [...pts.current.values()]
      const c = rel((a.x + b.x) / 2, (a.y + b.y) / 2)
      const { d, c: c0, base } = pinch.current
      const nv = zoomAt((base.s * Math.hypot(a.x - b.x, a.y - b.y)) / d, c0.x, c0.y, base)
      track(nv.s === 1 ? nv : { ...nv, x: nv.x + c.x - c0.x, y: nv.y + c.y - c0.y })
      moved.current = true
      return
    }
    const g = drag.current
    if (!g) return
    const dx = e.clientX - g.x
    const dy = e.clientY - g.y
    if (Math.abs(dx) + Math.abs(dy) > 4) moved.current = true
    if (g.base.s > 1) return track({ ...g.base, x: g.base.x + dx, y: g.base.y + dy })
    if (!g.touch) return
    // 先看手指往哪个方向走：左右交给胶片带跟手翻页，向下是关闭
    g.tr?.add(e.clientX, e.clientY)
    if (!g.axis && Math.hypot(dx, dy) > G.slop) {
      g.axis = nav && Math.abs(dx) > Math.abs(dy) * G.ratio ? 'x' : 'y'
      if (g.axis === 'x') nav!.begin()
    }
    if (g.axis === 'x') nav!.move(dx)
    else if (g.axis === 'y' && !text) track({ s: 1, x: 0, y: Math.max(0, dy) }) // 文本上下是滚动，不是下滑关闭
  }
  const onUp = (e: ReactPointerEvent) => {
    pts.current.delete(e.pointerId)
    if (pinch.current && pts.current.size < 2) {
      pinch.current = null
      const [rest] = [...pts.current.entries()]
      drag.current = rest ? { x: rest[1].x, y: rest[1].y, base: cur.current, touch: true } : null
      return
    }
    const g = drag.current
    drag.current = null
    if (g?.axis === 'x') return nav?.end()
    if (g && g.base.s === 1 && cur.current.y > 0) {
      const vy = g.tr?.v().y ?? 0
      if ((cur.current.y > G.closeDist && vy > -200) || vy > G.closeV) onClose()
      else animate({ s: 1, x: 0, y: 0 })
    }
  }
  const fade = v.s === 1 && v.y > 0 ? Math.max(0.3, 1 - v.y / 400) : 1
  // 图片样式：知道原图尺寸后按适配缩放的宽高排版；放大停下后按放大后的宽高排版（不靠 scale 放大位图）；手势中用 transform 跟手
  const imgStyle = (): CSSProperties => {
    const rest = v.s === 1 && v.x === 0 && v.y === 0
    const base: CSSProperties = nat && fit ? { width: nat.w * fit, height: nat.h * fit } : { maxWidth: room.w || undefined, maxHeight: room.h || undefined }
    if (rest && !smooth) return base
    if (v.s > 1 && !live && !smooth && nat && fit) {
      return { width: nat.w * fit * v.s, height: nat.h * fit * v.s, maxWidth: 'none', maxHeight: 'none', transform: `translate(${Math.round(v.x)}px, ${Math.round(v.y)}px)` }
    }
    return { ...base, transform: rest ? 'none' : `translate(${v.x}px, ${v.y}px) scale(${v.s})`, transition: smooth ? 'transform 0.34s cubic-bezier(0.2, 0.7, 0.2, 1)' : 'none' }
  }
  const style = imgStyle()

  return (
    <>
      <div
        ref={box}
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onPointerCancel={onUp}
        onClick={() => {
          if (!(onBackdrop.current || !still) || moved.current) return // 录屏、文本只在画面外单击才关，免得点控件、选文字时关掉
          if (focus != null && onUnfocus) return onUnfocus() // 放大到某个框时：单击复原
          onClose()
        }}
        className={cx('absolute inset-0 overflow-hidden', !text && 'select-none', !still ? 'touch-none' : text && 'touch-pan-y', v.s > 1 && 'cursor-grab active:cursor-grabbing')}
        style={{ opacity: fade }}
      >
        <div ref={area} className="pointer-events-none absolute flex items-center justify-center" style={{ left: 16, top: 8, right: 16 + padRight, bottom: 16 + padBottom }}>
          <motion.div initial={intro ? { opacity: 0, scale: 0.94 } : false} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0, scale: 0.94 }} transition={{ duration: 0.24, ease: [0.2, 0.8, 0.2, 1] }} className="pointer-events-none flex items-center justify-center">
            {text ? (
              <TextPane f={f} room={room} />
            ) : video ? (
              <video src={fileUrl(f.id)} controls autoPlay playsInline className="pointer-events-auto rounded-lg bg-black shadow-pop" style={{ maxWidth: room.w || undefined, maxHeight: room.h || undefined }} />
            ) : (
              // 图和改动框包在同一个容器里一起缩放、平移（R-183）
              <div className="pointer-events-auto relative shrink-0 rounded-lg shadow-pop" style={style}>
                <img
                  key={src.id}
                  src={viewUrl(src.id, full)}
                  alt={shotTitle(f)}
                  draggable={false}
                  onLoad={(e) => setNat({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })}
                  className={cx('block rounded-lg object-contain', style.width ? 'size-full' : '')}
                  style={style.width ? undefined : { maxWidth: room.w || undefined, maxHeight: room.h || undefined }}
                />
                <BoxLayer boxes={f.boxes} hidden={hideBoxes || before} focus={focus} />
              </div>
            )}
          </motion.div>
        </div>
      </div>
      {/* 翻页按钮与工具只由当前页画在胶片带外面，翻页时不跟着带子跑 */}
      {active &&
        chromeHost &&
        createPortal(
          <>
            {nav && (
              <>
                <button aria-label={t.attach.prev} onClick={() => nav.go(-1)} className="pointer-events-auto absolute top-1/2 left-3 flex size-10 -translate-y-1/2 items-center justify-center rounded-full bg-black/50 text-white backdrop-blur transition hover:bg-black/75 active:scale-95 max-sm:hidden">
                  <ChevronLeft className="size-5" />
                </button>
                <button aria-label={t.attach.next} onClick={() => nav.go(1)} className="pointer-events-auto absolute top-1/2 right-3 flex size-10 -translate-y-1/2 items-center justify-center rounded-full bg-black/50 text-white backdrop-blur transition hover:bg-black/75 active:scale-95 max-sm:hidden">
                  <ChevronRight className="size-5" />
                </button>
              </>
            )}
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="pointer-events-none absolute inset-x-0 bottom-0 flex flex-wrap items-end justify-center gap-2 p-3">
              {target && !still && (
                <button onClick={() => setAnnotating(true)} className="pointer-events-auto flex items-center gap-1.5 rounded-lg bg-white/90 px-3 py-1.5 text-xs font-medium text-black backdrop-blur hover:bg-white">
                  <PenLine className="size-3.5" />
                  {t.annotate.attach}
                </button>
              )}
              {v.s > 1 && (
                <button
                  onClick={() => {
                    if (focus != null && onUnfocus) onUnfocus()
                    else animate({ s: 1, x: 0, y: 0 })
                  }}
                  className="pointer-events-auto rounded-lg bg-black/60 px-3 py-1.5 text-xs text-white tabular backdrop-blur hover:bg-black/80"
                >
                  {t.attach.zoomReset(Math.round(v.s * 100))}
                </button>
              )}
            </motion.div>
          </>,
          chromeHost,
        )}
      {target && (
        <Annotator
          src={fileUrl(src.id)}
          name={f.name}
          open={annotating}
          onClose={() => setAnnotating(false)}
          onDone={(file) => {
            target(file)
            onClose()
          }}
        />
      )}
    </>
  )
}

// ZoomButton：放大查看某张图（用于方案对比卡等不想显示缩略图的地方）。
export function ZoomButton({ f, className, group }: { f: ViewShot; className?: string; group?: ViewShot[] }) {
  return (
    <Lightbox f={f} group={group}>
      <button aria-label={t.attach.zoom} className={cx('flex size-8 items-center justify-center rounded-lg bg-black/45 text-white backdrop-blur transition hover:bg-black/65 active:scale-95 pointer-coarse:size-10', className)}>
        <Maximize2 className="size-4" />
      </button>
    </Lightbox>
  )
}

// AttachZone：包住输入框，支持粘贴与拖拽任意文件；下方显示附件（图片缩略图、文件块）与“添加附件”按钮。
// compact：输入框右上角的工具槽里放回形针（最右一格），框里的清空 / 恢复原文从它左边排起（SlotCtx，R-317）。
// listClassName：附件列表那一行的额外样式（输入框向外伸出时让附件仍和标题对齐）。
export function AttachZone({ value, onChange, children, className, listClassName, compact, incoming, onIncoming }: { value: FileRef[]; onChange: (v: FileRef[]) => void; children: ReactNode; className?: string; listClassName?: string; compact?: boolean; incoming?: File[]; onIncoming?: () => void }) {
  const { pending, add, onPaste, cancel, remove } = useAttach(value, onChange)
  const [annotating, setAnnotating] = useState<FileRef | null>(null)
  // 从看图处“标注并附上”送来的图片：上传后加进来
  useEffect(() => {
    if (incoming?.length) {
      void add(incoming)
      onIncoming?.()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [incoming])
  const [over, setOver] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const onDrop = (e: DragEvent) => {
    e.preventDefault()
    setOver(false)
    void add([...e.dataTransfer.files])
  }
  return (
    <div
      onPaste={onPaste}
      onDragOver={(e) => {
        if ([...e.dataTransfer.items].some((i) => i.kind === 'file')) {
          e.preventDefault()
          setOver(true)
        }
      }}
      onDragLeave={() => setOver(false)}
      onDrop={onDrop}
      className={cx('relative rounded-xl transition', over && 'ring-2 ring-accent/50', className)}
    >
      {/* 回形针紧跟输入框（和框里的清空同一个槽），Tab 顺序：输入框 → 清空 → 附件 → 附件缩略图。
          包一层定位：触屏上槽贴输入框底边（R-532），不能跟着下面的附件缩略图跑 */}
      <div className="relative">
        <SlotCtx.Provider value={compact ? 1 : 0}>{children}</SlotCtx.Provider>
        {compact && <AttachTrigger onPick={() => input.current?.click()} />}
      </div>
      <div className={cx('flex flex-wrap items-center gap-2', (value.length || pending.length || !compact) && 'mt-2', listClassName)}>
        {value.map((f) => (
          <Thumb key={f.id} f={f} size="sm" onRemove={() => remove(f.id)} onAnnotate={() => setAnnotating(f)} group={value.filter(viewable)} />
        ))}
        {pending.map((p) => (
          <span key={p.key} className={cx('relative h-12 shrink-0', p.kind === 'file' ? 'w-[13.5rem] max-w-full' : 'w-12')}>
            <span className="absolute inset-0 overflow-hidden rounded-lg border border-line">
            {p.kind === 'video' ? (
              <video src={p.url} muted className="size-full object-cover opacity-50" />
            ) : p.kind === 'image' ? (
              <img src={p.url} alt="" className="size-full object-cover opacity-50" />
            ) : (
              <span className="flex size-full items-center gap-2 px-2 opacity-60">
                <FileIconBox f={{ name: p.name, mime: '' }} className="size-8" />
                <span className="min-w-0 flex-1 truncate text-[13px] text-fg">{p.name}</span>
              </span>
            )}
            {p.progress > 0 && p.progress < 1 ? (
              <span className="absolute inset-0 m-auto flex items-center justify-center text-[11px] font-semibold text-fg tabular">{Math.round(p.progress * 100)}%</span>
            ) : (
              <Loader2 className="absolute inset-0 m-auto size-4 animate-spin text-fg" />
            )}
            <span className="absolute inset-x-0 bottom-0 h-1 bg-accent transition-[width]" style={{ width: `${p.progress * 100}%` }} />
            </span>
            <button type="button" onClick={() => cancel(p.key)} aria-label={t.attach.cancel} className="absolute -top-1.5 -right-1.5 flex size-5 items-center justify-center rounded-full border border-line bg-surface text-fg-2 shadow-xs pointer-coarse:size-7 hover:text-danger">
              <X className="size-3" />
            </button>
          </span>
        ))}
        {!compact && <AddImageButton onPick={() => input.current?.click()} />}
      </div>
      <input ref={input} type="file" multiple hidden onChange={(e) => void add([...(e.target.files ?? [])]).then(() => (e.target.value = ''))} />
      {over && <div className="pointer-events-none absolute inset-0 flex items-center justify-center rounded-xl bg-accent-soft/80 text-sm font-medium text-accent">{t.attach.drop}</div>}
      {annotating && (
        <Annotator
          src={fileUrl(annotating.id)}
          name={annotating.name}
          open
          onClose={() => setAnnotating(null)}
          onDone={(file) => {
            const old = annotating.id
            void add([file]).then(() => remove(old)) // 标注后的图替换原图
          }}
        />
      )}
    </div>
  )
}

function AddImageButton({ onPick }: { onPick: () => void }) {
  return (
    <button type="button" onClick={onPick} className="flex h-8 items-center gap-1.5 rounded-lg border border-dashed border-line-strong px-2.5 text-xs text-fg-3 transition hover:border-accent hover:text-accent">
      <Paperclip className="size-3.5" />
      {t.attach.add}
    </button>
  )
}

// ---------- 框内工具槽（R-317）----------
// 草稿输入框右上角固定的一格工具槽：从右往左依次是附件、清空、恢复原文（lib/drafts.ts 的 slotTools / slotPad）。
// 多行框贴第一行顶端，框变高时不动；单行框垂直居中（和需求池搜索框的 × 同一位置）。
// 触屏的多行框（R-532）：槽在框内最下面一行的右侧，文字占满宽度、不再被按钮挤成一窄列；框变高时跟着框底走。

// SlotCtx：外层已经占了几格（紧凑的 AttachZone 里回形针占最右一格）。
export const SlotCtx = createContext(0)

export function ToolSlot({ children, single, offset = 0 }: { children: ReactNode; single?: boolean; offset?: number }) {
  return (
    <span data-tool-slot="" className={cx('absolute flex items-center gap-0.5', single ? 'top-1/2 -translate-y-1/2' : 'top-1.5 pointer-coarse:top-auto pointer-coarse:bottom-1', offset ? 'right-[36px] pointer-coarse:right-[44px]' : 'right-1.5')}>
      {children}
    </span>
  )
}

// SlotButton：槽里的一个图标按钮（桌面 28px，触屏 36px）。hidden：只隐藏、仍占位，不能聚焦。
// 按下时不让输入框失焦（失焦就保存了），点完焦点仍在输入框里。
export function SlotButton({ label, tip, icon, onClick, hidden }: { label: string; tip?: string; icon: ReactNode; onClick: () => void; hidden?: boolean }) {
  const btn = (
    <Button
      type="button"
      size="icon-sm"
      variant="ghost"
      aria-label={label}
      aria-hidden={hidden || undefined}
      tabIndex={hidden ? -1 : undefined}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={cx(hidden && 'invisible')}
    >
      {icon}
    </Button>
  )
  return hidden ? btn : <Tip content={tip ?? label}>{btn}</Tip>
}

// 紧凑模式下的触发按钮：输入框右上角工具槽的最右一格。
function AttachTrigger({ onPick }: { onPick: () => void }) {
  return (
    <ToolSlot>
      <Tip content={t.attach.hint}>
        <Button type="button" size="icon-sm" variant="ghost" aria-label={t.attach.add} onClick={onPick}>
          <Paperclip className="size-4" />
        </Button>
      </Tip>
    </ToolSlot>
  )
}
