import Markdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { cx } from '../lib/util'
import { headingSlug } from '../lib/assets'
import { refPattern, RefText } from './refmark'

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

// Md：显示 Agent 写的 Markdown（R-109）。用 react-markdown 渲染成 React 元素，不用 innerHTML；
// 原始 HTML 一律丢弃（skipHtml），链接走默认的安全地址过滤，图片不加载外链、只显示成链接。
// doc：资源库文档的正文（R-586），见 MdDoc。
export function Md({ text, className, doc }: { text: string; className?: string; doc?: MdDoc }) {
  return (
    <div className={cx('md', className)}>
      <Markdown
        remarkPlugins={[remarkGfm, remarkBreaks]}
        rehypePlugins={[rehypeRefs]}
        skipHtml
        components={{
          ...({ 'ref-chip': ({ code }: { code: string }) => <RefText code={code} /> } as Components),
          a: ({ node: _n, ...p }) => <a {...p} target="_blank" rel="noopener noreferrer" />,
          img: ({ src, alt }) =>
            typeof src === 'string' && src ? (
              <a href={src} target="_blank" rel="noopener noreferrer">
                {alt || src}
              </a>
            ) : (
              <span>{alt}</span>
            ),
          table: ({ node: _n, ...p }) => (
            <div className="md-table">
              <table {...p} />
            </div>
          ),
          ...(doc ? docComponents(doc) : {}),
        }}
      >
        {text}
      </Markdown>
    </div>
  )
}

export { plainText } from '../lib/fold'
