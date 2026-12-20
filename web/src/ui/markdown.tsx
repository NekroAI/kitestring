import {
  createContext,
  isValidElement,
  memo,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type AnchorHTMLAttributes,
  type ImgHTMLAttributes,
  type ReactNode,
  type TableHTMLAttributes,
} from 'react'
import { Check, ChevronRight, Copy } from 'lucide-react'
import Markdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { copyText, cx } from '../lib/util'
import { headingSlug } from '../lib/assets'
import { t } from '../i18n'
import { refPattern, RefText } from './refmark'

// 会话阅读区注入的锚点锁定回调（#13）：展开/收起长代码块前锁定块起点，避免 ResizeObserver 把视口强拉回底部。
export const MdScrollAnchorContext = createContext<((el: HTMLElement | null) => void) | null>(null)
type MdSearchState = { kw: string; sessionKey: string }
const EMPTY_SEARCH_STATE: MdSearchState = { kw: '', sessionKey: '' }
const MdSearchHighlightContext = createContext<MdSearchState>(EMPTY_SEARCH_STATE)

// rehypeRefs：把正文里的 R-/P-/D- 编号换成 <ref-chip> 节点，渲染成印记（R-96）。代码、链接里的不动。
type HNode = { type: string; tagName?: string; value?: string; properties?: Record<string, unknown>; children?: HNode[] }
function rehypeRefs() {
  const walk = (n: HNode) => {
    if (!n.children || (n.type === 'element' && (n.tagName === 'code' || n.tagName === 'pre' || n.tagName === 'a'))) return
    const out: HNode[] = []
    for (const c of n.children) {
      if (c.type !== 'text' || !c.value) {
        walk(c)
        out.push(c)
        continue
      }
      c.value.split(refPattern).forEach((p, i) => {
        if (i % 2) out.push({ type: 'element', tagName: 'ref-chip', properties: { code: p }, children: [{ type: 'text', value: p }] })
        else if (p) out.push({ type: 'text', value: p })
      })
    }
    n.children = out
  }
  return (tree: HNode) => walk(tree)
}

// remarkBreaks：段落里的单个换行也换行（等同 remark-breaks），Agent 分行写的说明保持原样（R-151）。
// 只拆 text 节点：代码块（code）、行内代码（inlineCode）不是 text，不受影响；列表、标题等结构照常。
type MNode = { type: string; value?: string; children?: MNode[] }
function remarkBreaks() {
  const walk = (n: MNode) => {
    if (!n.children) return
    const out: MNode[] = []
    for (const c of n.children) {
      if (c.type !== 'text' || !c.value?.includes('\n')) {
        walk(c)
        out.push(c)
        continue
      }
      c.value.split(/\r?\n/).forEach((p, i) => {
        if (i) out.push({ type: 'break' })
        if (p) out.push({ type: 'text', value: p })
      })
    }
    n.children = out
  }
  return (tree: MNode) => walk(tree)
}

// MdDoc：资源库文档（R-586）的正文——相对链接在查看器里跳到对应文档，相对引用的图片按推送时记下的路径显示，标题带锚点。
// link 返回 null 时按外链处理；'missing' 时标灰（资源库里没有这篇）。image 返回 null 时按外链处理（显示成链接）；'missing' 时写明没随文档推送。
export type MdDoc = {
  link: (href: string) => (() => void) | 'missing' | null
  image: (src: string) => string | 'missing' | null
  missingLink: string
  missingImage: (src: string) => string
}

type HText = { type: string; value?: string; children?: HText[] }
const hastText = (n?: HText): string => (!n ? '' : n.type === 'text' ? (n.value ?? '') : (n.children ?? []).map(hastText).join(''))
// docAnchor：标题的元素 id（加前缀，不和页面上别的 id 撞）
export const docAnchor = (slug: string) => `md-${slug}`

function docComponents(doc: MdDoc): Components {
  const heading =
    (Tag: 'h1' | 'h2' | 'h3' | 'h4' | 'h5' | 'h6') =>
    ({ node, ...p }: { node?: unknown } & React.HTMLAttributes<HTMLHeadingElement>) => <Tag {...p} id={docAnchor(headingSlug(hastText(node as HText)))} />
  return {
    h1: heading('h1'),
    h2: heading('h2'),
    h3: heading('h3'),
    h4: heading('h4'),
    h5: heading('h5'),
    h6: heading('h6'),
    a: ({ node: _n, href, children, ...p }) => {
      const go = typeof href === 'string' ? doc.link(href) : null
      if (go === 'missing')
        return (
          <span className="cursor-not-allowed text-fg-3 underline decoration-dotted underline-offset-2" title={doc.missingLink} data-doc-link="missing">
            {children}
          </span>
        )
      if (go)
        return (
          <a
            {...p}
            href={href}
            data-doc-link=""
            onClick={(e) => {
              if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
              e.preventDefault()
              go()
            }}
          >
            {children}
          </a>
        )
      return (
        <a {...p} href={href} target="_blank" rel="noopener noreferrer">
          {children}
        </a>
      )
    },
    img: ({ src, alt }) => {
      const url = typeof src === 'string' && src ? doc.image(src) : null
      if (url === 'missing') return <span className="text-[13px] text-fg-3">{doc.missingImage(String(src))}</span>
      if (url) return <img src={url} alt={alt ?? ''} loading="lazy" className="my-2 max-w-full rounded" data-doc-img="" />
      return typeof src === 'string' && src ? (
        <a href={src} target="_blank" rel="noopener noreferrer">
          {alt || src}
        </a>
      ) : (
        <span>{alt}</span>
      )
    },
  }
}

function extractCodeText(node: ReactNode): string {
  if (typeof node === 'string') return node
  if (typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(extractCodeText).join('')
  if (isValidElement<{ children?: ReactNode }>(node)) return extractCodeText(node.props.children)
  return ''
}

function useHScrollState() {
  const ref = useRef<HTMLDivElement | null>(null)
  const [state, setState] = useState({ left: false, right: false })
  const sync = useCallback(() => {
    const el = ref.current
    if (!el) return
    const left = el.scrollLeft > 2
    const right = el.scrollWidth - el.clientWidth - el.scrollLeft > 2
    setState((prev) => (prev.left === left && prev.right === right ? prev : { left, right }))
  }, [])
  useEffect(() => {
    sync()
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    if (el.firstElementChild) ro.observe(el.firstElementChild)
    return () => ro.disconnect()
  }, [sync])
  return { ref, left: state.left, right: state.right, onScroll: sync }
}

function ScrollableTable(props: React.TableHTMLAttributes<HTMLTableElement>) {
  const hs = useHScrollState()
  const overflow = hs.left || hs.right
  return (
    <div className="ws-hscroll-wrap my-3" data-hscroll-overflow={overflow ? '1' : undefined}>
      {/* 横滚提示移到表格外上方，绝不盖住单元格正文 */}
      {hs.right && (
        <div className="mb-1 flex justify-end">
          <span
            aria-hidden
            data-hscroll-hint=""
            className="inline-flex items-center gap-0.5 text-[11px] font-medium text-fg-3"
          >
            <span>{t.ws.hScrollHint}</span>
            <ChevronRight className="size-3" />
          </span>
        </div>
      )}
      <div className="relative">
        <div
          ref={hs.ref}
          data-ws-hscroll=""
          onScroll={hs.onScroll}
          className="md-table !my-0"
        >
          <table {...props} />
        </div>
        {hs.left && <span aria-hidden className="ws-hscroll-fade-left pointer-events-none" />}
        {hs.right && <span aria-hidden className="ws-hscroll-fade-right pointer-events-none" />}
      </div>
    </div>
  )
}

function extractCodeLang(node: ReactNode): string {
  if (isValidElement<{ className?: string; children?: ReactNode }>(node)) {
    const cls = node.props.className ?? ''
    const m = cls.match(/language-([\w#+.-]+)/)
    if (m) return m[1]
  }
  return ''
}

function RichPre({ children }: { children?: ReactNode }) {
  const raw = extractCodeText(children).replace(/\n$/, '')
  const lang = extractCodeLang(children)
  const lines = raw ? raw.split('\n').length : 0
  const isLong = lines > 26
  const [expanded, setExpanded] = useState(false)
  // V3 #08 / P1-08：搜索命中临时展开允许被用户显式点击「收起」覆盖，
  // 但仅绑定当前搜索生命周期（sessionKey + kw）；关闭搜索、清空词或发起新一轮搜索时自动失效并恢复展开。
  const [searchOverride, setSearchOverride] = useState<{ token: string; expanded: boolean } | null>(null)
  const [copied, setCopied] = useState(false)
  const blockRef = useRef<HTMLDivElement>(null)
  const onBeforeToggle = useContext(MdScrollAnchorContext)
  const { kw: searchKw, sessionKey: searchSessionKey } = useContext(MdSearchHighlightContext)
  const searchToken = searchKw ? `${searchSessionKey}\0${searchKw}` : ''
  useEffect(() => {
    if (!searchToken) {
      setSearchOverride(null)
    }
  }, [searchToken])
  const searchReveals = isLong && !!searchKw && raw.toLowerCase().includes(searchKw.toLowerCase())
  const effectiveExpanded =
    searchOverride && searchToken && searchOverride.token === searchToken
      ? searchOverride.expanded
      : expanded || searchReveals
  const hs = useHScrollState()
  const overflow = hs.left || hs.right
  const copy = async () => {
    if (await copyText(raw)) {
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1600)
    }
  }
  const toggleExpand = () => {
    onBeforeToggle?.(blockRef.current)
    const next = !effectiveExpanded
    setExpanded(next)
    setSearchOverride(searchToken ? { token: searchToken, expanded: next } : null)
  }
  return (
    <div
      ref={blockRef}
      data-ws-code-block=""
      data-expanded={effectiveExpanded ? '1' : '0'}
      className="ws-code-block group/code relative my-3 overflow-hidden rounded-[12px] border border-line/85 bg-sunken/85 dark:border-line dark:bg-[var(--ws-code,var(--bg-sunken))]"
      data-hscroll-overflow={overflow ? '1' : undefined}
    >
      <div data-ws-code-chrome="" className="flex items-center justify-between gap-2 border-b border-line/70 px-3 py-1 text-[11.5px] text-fg-3">
        <div className="flex min-w-0 items-center gap-2">
          {lang && <span className="truncate font-mono text-[11px] font-medium text-fg-2">{lang}</span>}
          {lines > 0 && <span className="shrink-0 tabular">{`${lines} 行`}</span>}
          {hs.right && (
            <span data-hscroll-hint="" className="inline-flex shrink-0 items-center gap-0.5 text-[11px] text-fg-2">
              <span>{t.ws.hScrollHint}</span>
              <ChevronRight className="size-3" />
            </span>
          )}
        </div>
        <button
          type="button"
          onClick={() => void copy()}
          className="inline-flex items-center gap-1 rounded-[6px] px-2 py-1 text-[11.5px] text-fg-2 transition hover:bg-hover hover:text-fg max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:justify-center max-sm:px-2.5 pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px] pointer-coarse:justify-center"
        >
          {copied ? <Check className="size-3 text-run" /> : <Copy className="size-3" />}
          <span>{copied ? t.common.copied : t.common.copy}</span>
        </button>
      </div>
      <div className="relative">
        <div ref={hs.ref} data-ws-hscroll="" onScroll={hs.onScroll} className={cx('overflow-x-auto', isLong && !effectiveExpanded && 'max-h-[340px] overflow-y-hidden')}>
          <pre className="!m-0 !rounded-none !bg-transparent !px-3.5 !py-2.5 !overflow-visible">
            {children}
          </pre>
        </div>
        {hs.left && <span aria-hidden className="ws-hscroll-fade-left ws-hscroll-fade-sunken pointer-events-none" />}
        {hs.right && <span aria-hidden className="ws-hscroll-fade-right ws-hscroll-fade-sunken pointer-events-none" />}
      </div>
      {isLong && (
        <div data-ws-code-chrome="" className="border-t border-line/70 bg-sunken/90 px-3 py-1 text-center dark:bg-[var(--ws-code,var(--bg-sunken))]">
          <button
            type="button"
            data-ws-code-toggle=""
            aria-expanded={effectiveExpanded}
            onClick={toggleExpand}
            className="inline-flex min-h-[28px] items-center justify-center rounded-[6px] px-3 text-[12px] font-medium text-accent transition hover:bg-hover/60 hover:underline max-sm:min-h-[44px] max-sm:min-w-[44px] pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px]"
          >
            {effectiveExpanded ? t.turns.fold : t.turns.expand}
          </button>
        </div>
      )}
    </div>
  )
}

// 模块级稳定的自定义渲染组件，避免父级刷新或时钟跳动重建函数导致代码块折叠态 / 表格横滚位置丢失（#07）。
const REMARK_PLUGINS = [remarkGfm, remarkBreaks]
const REHYPE_PLUGINS = [rehypeRefs]

function MdAnchor({ node: _n, ...p }: AnchorHTMLAttributes<HTMLAnchorElement> & { node?: unknown }) {
  return <a {...p} target="_blank" rel="noopener noreferrer" />
}

function MdImg({ src, alt }: ImgHTMLAttributes<HTMLImageElement> & { node?: unknown }) {
  return typeof src === 'string' && src ? (
    <a href={src} target="_blank" rel="noopener noreferrer">
      {alt || src}
    </a>
  ) : (
    <span>{alt}</span>
  )
}

function MdTable({ node: _n, ...p }: TableHTMLAttributes<HTMLTableElement> & { node?: unknown }) {
  return <ScrollableTable {...p} />
}

function MdPre({ children }: { children?: ReactNode }) {
  return <RichPre>{children}</RichPre>
}

function MdRefChip({ code }: { code: string }) {
  return <RefText code={code} variant="chip" />
}

function MdRefPlain({ code }: { code: string }) {
  return <RefText code={code} variant="plain" />
}

const STATIC_COMPONENTS_CHIP: Components = {
  ...({ 'ref-chip': MdRefChip } as Components),
  a: MdAnchor,
  img: MdImg,
  table: MdTable,
}
const STATIC_COMPONENTS_PLAIN: Components = {
  ...({ 'ref-chip': MdRefPlain } as Components),
  a: MdAnchor,
  img: MdImg,
  table: MdTable,
}
const STATIC_COMPONENTS_CHIP_RICH: Components = {
  ...STATIC_COMPONENTS_CHIP,
  pre: MdPre,
}
const STATIC_COMPONENTS_PLAIN_RICH: Components = {
  ...STATIC_COMPONENTS_PLAIN,
  pre: MdPre,
}

// Md：显示 Agent 写的 Markdown（R-109）。用 react-markdown 渲染成 React 元素，不用 innerHTML；
// 原始 HTML 一律丢弃（skipHtml），链接走默认的安全地址过滤，图片不加载外链、只显示成链接。
// doc：资源库文档的正文（R-586），见 MdDoc。richCode：会话阅读区启用代码复制与长代码独立折叠（R-905 §4）。
// refVariant：plain 时仅把原始编号变为轻量链接，不扩写标题与胶囊（R-905 §11.2）。
export const Md = memo(function Md({
  text,
  className,
  doc,
  richCode,
  refVariant = 'chip',
  searchHighlight,
  searchSessionKey,
}: {
  text: string
  className?: string
  doc?: MdDoc
  richCode?: boolean
  refVariant?: 'chip' | 'plain'
  searchHighlight?: string
  searchSessionKey?: string | number
}) {
  const components = useMemo<Components>(() => {
    const base =
      refVariant === 'plain'
        ? richCode
          ? STATIC_COMPONENTS_PLAIN_RICH
          : STATIC_COMPONENTS_PLAIN
        : richCode
          ? STATIC_COMPONENTS_CHIP_RICH
          : STATIC_COMPONENTS_CHIP
    return doc ? { ...base, ...docComponents(doc) } : base
  }, [doc, richCode, refVariant])

  const kw = searchHighlight?.trim() || ''
  const searchCtx = useMemo<MdSearchState>(
    () => (kw ? { kw, sessionKey: searchSessionKey !== undefined ? String(searchSessionKey) : '' } : EMPTY_SEARCH_STATE),
    [kw, searchSessionKey],
  )

  return (
    <MdSearchHighlightContext.Provider value={searchCtx}>
      <div className={cx('md', className)}>
        <Markdown
          remarkPlugins={REMARK_PLUGINS}
          rehypePlugins={REHYPE_PLUGINS}
          skipHtml
          components={components}
        >
          {text}
        </Markdown>
      </div>
    </MdSearchHighlightContext.Provider>
  )
})

export { plainText } from '../lib/fold'
