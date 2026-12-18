import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Download, ExternalLink, File as FileIcon, FileAudio, Loader2, ZoomIn, ZoomOut } from 'lucide-react'
import type { PDFDocumentProxy } from 'pdfjs-dist/legacy/build/pdf.mjs'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { accelFetch } from '../lib/accel'
import type { FileOpts } from '../lib/accelcore'
import { clipLines, CSV_ROWS, csvDelim, decodeText, ext, fmtSize, HIGHLIGHT_BYTES, langOf, parseCSV, typeLabel, VIEW_BYTES, VIEW_LINES, viewKind, type Decoded } from '../lib/files'
import { docAnchor, Md, type MdDoc } from './markdown'
import { headingSlug } from '../lib/assets'
import { Segmented } from './base'

// 统一查看器的内容面板（R-585）：看图（ui/attach.tsx 的 Lightbox）里，图片、录屏以外的文件按类型换面板，放在浅色纸面上。
// 内容一律由前端取回后自己渲染，不靠浏览器直接打开原文件（下载接口仍是 attachment，R-221）：
// Markdown 用 Md（丢弃原始 HTML）；代码着色、PDF 按需加载；HTML 默认显示源码，另可在隔离环境（原型的 /p/ 隔离路径）里打开；
// 其它类型显示文件信息与下载。大文件只取开头一段并写明。

// FileSrc：取文件的地址。工作台是 /api/files（经加速地址）；访客页是分享下的地址；讨论的访客页是讨论附件的地址（R-556）。
export type FileSrc = { file: (id: string, o?: FileOpts) => string; isolated: (id: string) => string }

type F = { id: string; name: string; mime: string; size: number }

// DocView：资源库文档（R-586）嵌在素材详情里时的选项：md 处理相对链接和图片，hash 是打开后要跳到的标题，fill 铺满外框（不当浮层里的纸面）。
export type DocView = { md: MdDoc; hash?: string; fill?: boolean }

// readHead：取文件开头至多 limit 字节；cut 表示文件比这长
async function readHead(url: string, limit: number, signal: AbortSignal): Promise<{ bytes: Uint8Array; cut: boolean }> {
  const res = await accelFetch(url, { credentials: 'same-origin', signal })
  if (!res.ok || !res.body) throw new Error(String(res.status))
  const reader = res.body.getReader()
  const chunks: Uint8Array[] = []
  let n = 0
  let cut = false
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    chunks.push(value)
    n += value.length
    if (n > limit) {
      cut = true
      void reader.cancel()
      break
    }
  }
  const buf = new Uint8Array(Math.min(n, limit))
  let o = 0
  for (const c of chunks) {
    const take = Math.min(c.length, buf.length - o)
    buf.set(c.subarray(0, take), o)
    o += take
    if (o >= buf.length) break
  }
  return { bytes: buf, cut }
}

type Load<T> = T | 'loading' | 'error'

function useText(f: F, src: FileSrc): Load<Decoded & { cut: boolean }> {
  const [state, setState] = useState<Load<Decoded & { cut: boolean }>>('loading')
  const url = src.file(f.id)
  useEffect(() => {
    let off = false
    const ctl = new AbortController()
    setState('loading')
    readHead(url, VIEW_BYTES, ctl.signal)
      .then(({ bytes, cut }) => !off && setState({ ...decodeText(bytes, cut), cut }))
      .catch((e) => {
        if (!off && !(e instanceof DOMException && e.name === 'AbortError')) setState('error')
      })
    return () => {
      off = true
      ctl.abort()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [f.id])
  return state
}

const Spin = () => (
  <div className="flex flex-1 items-center justify-center text-fg-3">
    <Loader2 className="size-5 animate-spin" />
  </div>
)
const Failed = () => <div className="flex flex-1 items-center justify-center px-6 text-center text-[13px] text-fg-2">{t.attach.previewFailed}</div>

// Bar：纸面顶部的工具条（切换显示方式、编码、页数、缩放）
function Bar({ children }: { children: ReactNode }) {
  return <div className="flex min-h-11 shrink-0 flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line px-3 py-1.5 text-[12.5px] text-fg-3">{children}</div>
}

// Foot：截断提示与下载完整文件
function Foot({ note, f, src, noDl }: { note: string; f: F; src: FileSrc; noDl: boolean }) {
  return (
    <div className="flex shrink-0 items-center justify-between gap-3 border-t border-line px-4 py-2 pb-[max(0.5rem,var(--mv-safe-b))] text-[12px] text-fg-3">
      <span>{note}</span>
      {!noDl && (
        <a href={src.file(f.id, { download: true })} download={f.name} className="shrink-0 text-accent underline-offset-2 hover:underline">
          {t.attach.downloadFull}
        </a>
      )}
    </div>
  )
}

// CodeView：代码与纯文字。code：带行号、不折行、按需着色；否则按行折行（日志、说明文字）。
function CodeView({ text, lang, numbered }: { text: string; lang: string; numbered: boolean }) {
  const [hl, setHl] = useState<ReactNode | null>(null)
  const lines = useMemo(() => text.split('\n').length, [text])
  useEffect(() => {
    setHl(null)
    if (!lang || text.length > HIGHLIGHT_BYTES || lines > VIEW_LINES) return
    let off = false
    void import('./highlight').then((m) => {
      if (!off) setHl(m.highlight(text, lang))
    })
    return () => {
      off = true
    }
  }, [text, lang, lines])
  if (!numbered)
    return <pre className="min-h-0 flex-1 touch-pan-y overflow-auto overscroll-contain px-4 py-3 font-mono text-[12.5px] leading-[1.65] break-words whitespace-pre-wrap text-fg select-text [scrollbar-width:thin]">{text || t.attach.empty}</pre>
  const gutter = Array.from({ length: lines }, (_, i) => i + 1).join('\n')
  return (
    <div data-pan-x="" className="doc-code min-h-0 flex-1 overflow-auto overscroll-contain [scrollbar-width:thin]">
      <div className="flex min-w-max font-mono text-[12.5px] leading-[1.65]">
        <pre aria-hidden className="sticky left-0 shrink-0 border-r border-line bg-surface-2 py-3 pr-2.5 pl-3 text-right text-fg-3/70 select-none tabular dark:text-fg-3">{gutter}</pre>
        <pre className="py-3 pr-6 pl-3 whitespace-pre text-fg select-text">{hl ?? (text || t.attach.empty)}</pre>
      </div>
    </div>
  )
}

// Csv：表头固定的表格，最多 CSV_ROWS 行
function Csv({ text, name }: { text: string; name: string }) {
  const { rows, more } = useMemo(() => parseCSV(text, csvDelim(name, text), CSV_ROWS + 1), [text, name])
  const [head, ...body] = rows
  return (
    <>
      <div data-pan-x="" className="min-h-0 flex-1 overflow-auto overscroll-contain [scrollbar-width:thin]">
        <table className="min-w-full border-separate border-spacing-0 text-[12.5px] leading-snug">
          {head && (
            <thead className="sticky top-0 z-[1]">
              <tr>
                <th className="sticky left-0 z-[1] border-r border-b border-line bg-surface-3 px-2 py-1.5 text-right font-normal text-fg-3 tabular" />
                {head.map((c, i) => (
                  <th key={i} className="border-r border-b border-line bg-surface-3 px-2.5 py-1.5 text-left font-semibold whitespace-nowrap text-fg">
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
          )}
          <tbody>
            {body.map((r, i) => (
              <tr key={i} className="even:bg-surface-2">
                <td className="sticky left-0 border-r border-b border-line bg-surface-2 px-2 py-1 text-right text-fg-3 tabular">{i + 1}</td>
                {r.map((c, j) => (
                  <td key={j} className="max-w-[28rem] border-r border-b border-line px-2.5 py-1 align-top break-words whitespace-pre-wrap text-fg">
                    {c}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {more && <MoreRows n={CSV_ROWS} />}
    </>
  )
}
const MoreRows = ({ n }: { n: number }) => <div className="shrink-0 border-t border-line px-4 py-2 text-[12px] text-fg-3">{t.attach.previewMore(n)}</div>

// TextDoc：Markdown、CSV、HTML、代码、纯文字共用：取回文字后按类型显示
function TextDoc({ f, src, noDl, kind, doc }: { f: F; src: FileSrc; noDl: boolean; kind: 'markdown' | 'csv' | 'html' | 'code' | 'text'; doc?: DocView }) {
  const state = useText(f, src)
  const [mode, setMode] = useState<'rendered' | 'source'>('rendered')
  const [iso, setIso] = useState<Load<string> | null>(null)
  const paper = useRef<HTMLDivElement>(null)
  // 资源库文档（R-586）：#章节 在本篇里跳；别的相对链接交给 doc.md.link
  const md = useMemo<MdDoc | undefined>(() => {
    if (!doc) return undefined
    return {
      ...doc.md,
      link: (href) => (href.startsWith('#') ? () => scrollToHeading(paper.current, href.slice(1)) : doc.md.link(href)),
    }
  }, [doc])
  const loaded = state !== 'loading' && state !== 'error'
  useEffect(() => {
    if (loaded && doc?.hash) scrollToHeading(paper.current, doc.hash)
  }, [loaded, doc?.hash])
  if (state === 'loading') return <Spin />
  if (state === 'error') return <Failed />
  const { text: raw, encoding, cut } = state
  let text = raw
  const e = ext(f.name)
  if (!cut && (e === 'json' || /json$/.test(f.mime.split(';')[0])) && e !== 'jsonl' && e !== 'ndjson') {
    try {
      text = JSON.stringify(JSON.parse(raw), null, 2)
    } catch {
      /* 不是完整 JSON：原样显示 */
    }
  }
  const clip = clipLines(text, kind === 'markdown' || kind === 'csv' ? Infinity : VIEW_LINES, cut)
  const note = cut ? t.attach.previewBytes(VIEW_BYTES / 1024 / 1024) : clip.more ? t.attach.previewMore(clip.lines) : ''
  const toggle = kind === 'markdown' || kind === 'csv'
  const openIso = async () => {
    setIso('loading')
    try {
      const r = await fetch(src.isolated(f.id), { credentials: 'same-origin', cache: 'no-store' })
      if (!r.ok) throw new Error(String(r.status))
      setIso(((await r.json()) as { url: string }).url)
    } catch {
      setIso('error')
    }
  }
  const showIso = kind === 'html' && iso && iso !== 'error'
  const bar = (toggle || kind === 'html' || encoding !== 'UTF-8') && (
    <Bar>
      {toggle && (
        <Segmented<'rendered' | 'source'>
          size="sm"
          value={mode}
          onChange={setMode}
          options={[
            { value: 'rendered', label: kind === 'csv' ? t.attach.table : t.attach.rendered },
            { value: 'source', label: t.attach.source },
          ]}
        />
      )}
      {kind === 'html' &&
        (showIso ? (
          <>
            <button type="button" onClick={() => setIso(null)} className="rounded-lg border border-line bg-surface px-2.5 py-1 text-[12.5px] text-fg-2 transition hover:bg-surface-hover">
              {t.attach.viewSource}
            </button>
            <span className="min-w-0 flex-1 text-[12px] text-fg-3 max-sm:basis-full">{t.attach.isolatedHint}</span>
          </>
        ) : (
          <button type="button" data-isolate="" onClick={() => void openIso()} className="inline-flex items-center gap-1.5 rounded-lg border border-line bg-surface px-2.5 py-1 text-[12.5px] text-fg-2 transition hover:bg-surface-hover">
            <ExternalLink className="size-3.5" />
            {t.attach.isolated}
          </button>
        ))}
      {iso === 'error' && <span className="text-[12px] text-danger">{t.attach.isolatedFailed}</span>}
      {encoding !== 'UTF-8' && <span className="ml-auto shrink-0 tabular">{t.attach.encoding(encoding)}</span>}
    </Bar>
  )
  let body: ReactNode
  if (showIso) {
    body =
      iso === 'loading' ? (
        <Spin />
      ) : (
        // 与原型同样的隔离：框不给 allow-same-origin，服务端另带 CSP sandbox
        <iframe title={f.name} src={iso} sandbox="allow-scripts allow-forms" referrerPolicy="no-referrer" className="min-h-0 w-full flex-1 border-0 bg-white" />
      )
  } else if (kind === 'markdown' && mode === 'rendered') {
    body = (
      <div ref={paper} className="min-h-0 flex-1 touch-pan-y overflow-auto overscroll-contain px-5 py-5 select-text [scrollbar-width:thin] sm:px-10 sm:py-8">
        <Md text={clip.text} doc={md} className="mx-auto max-w-[46rem] text-[15px] leading-[1.75] break-words" />
      </div>
    )
  } else if (kind === 'csv' && mode === 'rendered') {
    body = <Csv text={clip.text} name={f.name} />
  } else {
    body = <CodeView text={clip.text} lang={kind === 'text' ? '' : kind === 'html' ? 'xml' : kind === 'markdown' ? 'markdown' : kind === 'csv' ? '' : langOf(f.name)} numbered={kind !== 'text'} />
  }
  return (
    <>
      {bar}
      {body}
      {note && !showIso && <Foot note={note} f={f} src={src} noDl={noDl} />}
    </>
  )
}

// scrollToHeading：滚到正文里的标题（#章节；按标题文字生成的锚点找，原样的也试一次）
export function scrollToHeading(root: HTMLElement | null, hash: string) {
  if (!root || !hash) return
  let h = hash
  try {
    h = decodeURIComponent(hash)
  } catch {
    /* 原样 */
  }
  const el = root.querySelector<HTMLElement>(`#${CSS.escape(docAnchor(headingSlug(h)))}`) ?? root.querySelector<HTMLElement>(`#${CSS.escape(docAnchor(h))}`)
  if (!el) return
  let scroller: HTMLElement | null = root
  while (scroller) {
    const oy = getComputedStyle(scroller).overflowY
    if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight + 1) break
    scroller = scroller.parentElement
  }
  if (scroller) {
    const sr = scroller.getBoundingClientRect()
    const er = el.getBoundingClientRect()
    scroller.scrollTo({ top: Math.max(0, scroller.scrollTop + er.top - sr.top - 12) })
  } else {
    el.scrollIntoView({ block: 'start' })
  }
}

// ---------- PDF ----------

const ZOOMS = [0.5, 0.75, 1, 1.25, 1.5, 2, 3]

// PdfDoc：pdf.js 把每页画进 canvas，竖着排；滚到附近才画，离远了释放（iPhone 内存有限）。
// 多页在纸面里上下滚动，整个过程不离开页面（iOS 主屏应用里不会跳到系统的 PDF 预览）。
function PdfDoc({ f, src }: { f: F; src: FileSrc }) {
  const [doc, setDoc] = useState<Load<{ pdf: PDFDocumentProxy; ratios: number[]; mod: typeof import('./pdf') }>>('loading')
  const [zi, setZi] = useState(2)
  const scroller = useRef<HTMLDivElement>(null)
  const [w, setW] = useState(0)
  useEffect(() => {
    let off = false
    let pdf: PDFDocumentProxy | null = null
    const ctl = new AbortController()
    ;(async () => {
      try {
        const [mod, res] = await Promise.all([import('./pdf'), accelFetch(src.file(f.id), { credentials: 'same-origin', signal: ctl.signal })])
        if (!res.ok) throw new Error(String(res.status))
        const data = new Uint8Array(await res.arrayBuffer())
        pdf = await mod.openPdf(data)
        const ratios = await mod.pageRatios(pdf)
        if (off) return void pdf.loadingTask.destroy()
        setDoc({ pdf, ratios, mod })
      } catch (e) {
        if (!off && !(e instanceof DOMException && e.name === 'AbortError')) setDoc('error')
      }
    })()
    return () => {
      off = true
      ctl.abort()
      void pdf?.loadingTask.destroy()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [f.id])
  useEffect(() => {
    const el = scroller.current
    if (!el) return
    const measure = () => setW(el.clientWidth)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [doc === 'loading' || doc === 'error'])
  if (doc === 'loading') return <Spin />
  if (doc === 'error') return <Failed />
  const pad = w < 640 ? 8 : 24
  const pageW = Math.max(120, Math.round((w - pad * 2) * ZOOMS[zi]))
  const zoomBtn = 'flex size-8 items-center justify-center rounded-lg text-fg-2 transition hover:bg-surface-hover disabled:opacity-40'
  return (
    <>
      <Bar>
        <span className="tabular">{t.attach.pdfPages(doc.pdf.numPages)}</span>
        <span className="ml-auto flex items-center gap-1">
          <button type="button" className={zoomBtn} aria-label={t.attach.zoomOut} title={t.attach.zoomOut} disabled={zi === 0} onClick={() => setZi((z) => Math.max(0, z - 1))}>
            <ZoomOut className="size-4" />
          </button>
          <span className="w-11 text-center tabular">{Math.round(ZOOMS[zi] * 100)}%</span>
          <button type="button" className={zoomBtn} aria-label={t.attach.zoomIn} title={t.attach.zoomIn} disabled={zi === ZOOMS.length - 1} onClick={() => setZi((z) => Math.min(ZOOMS.length - 1, z + 1))}>
            <ZoomIn className="size-4" />
          </button>
        </span>
      </Bar>
      <div ref={scroller} {...(ZOOMS[zi] > 1 ? { 'data-pan-x': '' } : {})} className="min-h-0 flex-1 overflow-auto overscroll-contain bg-surface-3 [scrollbar-width:thin]" style={{ padding: pad }}>
        <div className="mx-auto flex w-max flex-col gap-3">
          {w > 0 && doc.ratios.map((r, i) => <PdfPage key={i} n={i + 1} pdf={doc.pdf} mod={doc.mod} width={pageW} ratio={r} root={scroller} />)}
        </div>
      </div>
    </>
  )
}

function PdfPage({ n, pdf, mod, width, ratio, root }: { n: number; pdf: PDFDocumentProxy; mod: typeof import('./pdf'); width: number; ratio: number; root: React.RefObject<HTMLDivElement | null> }) {
  const box = useRef<HTMLDivElement>(null)
  const canvas = useRef<HTMLCanvasElement>(null)
  const [near, setNear] = useState(false)
  useEffect(() => {
    const el = box.current
    if (!el) return
    const io = new IntersectionObserver(([e]) => setNear(e.isIntersecting), { root: root.current, rootMargin: '150% 0px' })
    io.observe(el)
    return () => io.disconnect()
  }, [root])
  useEffect(() => {
    const c = canvas.current
    if (!c) return
    if (!near) {
      c.width = 0 // 离远了释放
      c.height = 0
      return
    }
    let task: { cancel: () => void } | null = null
    let off = false
    void mod.renderPage(pdf, n, c, width).then((t) => {
      if (off) return t.cancel()
      task = t
      t.promise.catch(() => {})
    })
    return () => {
      off = true
      task?.cancel()
    }
  }, [near, width, n, pdf, mod])
  return (
    <div ref={box} data-pdf-page={n} className="relative bg-white shadow-sm" style={{ width, height: Math.round(width * ratio) }}>
      <canvas ref={canvas} className="block" style={{ width, height: Math.round(width * ratio) }} />
    </div>
  )
}

// ---------- 其它 ----------

// Info：不能在网页里看的文件：图标、名字、类型与大小、下载；音频另给播放器
function Info({ f, src, noDl, audio }: { f: F; src: FileSrc; noDl: boolean; audio?: boolean }) {
  const Icon = audio ? FileAudio : FileIcon
  const meta = [typeLabel(f), fmtSize(f.size)].filter(Boolean).join(' · ')
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 py-10 text-center">
      <span className="flex size-14 items-center justify-center rounded-xl bg-sunken text-fg-2">
        <Icon className="size-7" strokeWidth={1.5} />
      </span>
      <div className="max-w-full">
        <div className="text-[15px] font-medium break-all text-fg">{f.name}</div>
        <div className="mt-0.5 text-[12.5px] text-fg-3 tabular">{meta}</div>
      </div>
      {audio ? (
        <audio src={src.file(f.id)} controls preload="metadata" className="w-full max-w-sm" />
      ) : (
        <p className="max-w-sm text-[13px] leading-relaxed text-fg-2">{noDl ? t.attach.noPreviewNoDl : t.attach.noPreview}</p>
      )}
      {!noDl && (
        <a href={src.file(f.id, { download: true })} download={f.name} className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-accent px-3.5 text-[13px] font-medium text-accent-fg transition hover:bg-accent-hover">
          <Download className="size-4" />
          {t.attach.download}
        </a>
      )}
    </div>
  )
}

// DocPane：查看器里图片、录屏以外的一页。active：当前页；相邻页先不取内容，翻到时再取（PDF、大文件不白下载）。
// doc：资源库文档嵌在素材详情里（R-586），见 DocView。
export function DocPane({ f, room, active, src, noDl, phone, doc }: { f: F; room: { w: number; h: number }; active: boolean; src: FileSrc; noDl: boolean; phone: boolean; doc?: DocView }) {
  const kind = viewKind(f)
  const [seen, setSeen] = useState(active)
  if (active && !seen) setSeen(true)
  const wide = kind === 'pdf' || kind === 'csv' ? 1120 : 960
  return (
    <div
      data-doc-pane={kind}
      className={cx('doc-paper pointer-events-auto flex flex-col overflow-hidden', doc?.fill ? 'h-full w-full' : 'shadow-pop', !doc?.fill && !phone && 'rounded-lg')}
      style={doc?.fill ? undefined : { width: phone ? room.w : Math.min(room.w || wide, wide), height: room.h || undefined }}
    >
      {!seen ? (
        <Spin />
      ) : kind === 'pdf' ? (
        <PdfDoc f={f} src={src} />
      ) : kind === 'svg' ? (
        // SVG 只当图片显示（图片模式不执行脚本，服务端另带 svgCSP）
        <div className="flex min-h-0 flex-1 items-center justify-center overflow-auto bg-[repeating-conic-gradient(var(--checker-a)_0_25%,var(--checker-b)_0_50%)] bg-[length:20px_20px] p-6">
          <img src={src.file(f.id)} alt={f.name} className="max-h-full max-w-full" />
        </div>
      ) : kind === 'audio' || kind === 'other' || kind === 'image' || kind === 'video' ? (
        <Info f={f} src={src} noDl={noDl} audio={kind === 'audio'} />
      ) : (
        <TextDoc key={f.id} f={f} src={src} noDl={noDl} kind={kind} doc={doc} />
      )}
    </div>
  )
}
