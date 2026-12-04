// PDF（R-585）：查看器打开 PDF 时才加载 pdf.js（import('./pdf')），不进首屏包。
// 只把页面画到 canvas 上：不加载注释层与表单层，PDF 里的脚本、表单、链接都不运行；pdf.js 6 已不再用 eval 编译字体，
// 仍显式传 isEvalSupported: false 兜底。worker 是打包出来的本地文件，不走 CDN；中文 PDF 用到的 CMap 也随前端打包（vite.config.ts）。
import { AnnotationMode, getDocument, GlobalWorkerOptions, type PDFDocumentProxy } from 'pdfjs-dist/legacy/build/pdf.mjs'
import workerUrl from 'pdfjs-dist/legacy/build/pdf.worker.min.mjs?url'

declare const __PDFJS_VERSION__: string // vite.config.ts 里定义

// sameOrigin：前端经加速地址加载时，打包文件的地址在另一个域名上；worker 与 CMap 一律从当前页面的域名取（静态文件两边相同）
const sameOrigin = (u: string) => {
  const x = new URL(u, document.baseURI)
  if (x.origin === location.origin) return x.href
  const i = x.pathname.indexOf('/assets/')
  return location.origin + (i >= 0 ? x.pathname.slice(i) : x.pathname)
}

let worker: Worker | null = null
function port(): Worker {
  if (!worker) worker = new Worker(sameOrigin(workerUrl), { type: 'module' })
  return worker
}

export const CMAP_DIR = `/assets/pdfjs-${__PDFJS_VERSION__}/cmaps/`

export async function openPdf(data: Uint8Array): Promise<PDFDocumentProxy> {
  GlobalWorkerOptions.workerPort = port()
  const params = {
    data,
    isEvalSupported: false,
    enableXfa: false,
    useWasm: false,
    cMapUrl: location.origin + CMAP_DIR,
    cMapPacked: true,
  }
  return getDocument(params as Parameters<typeof getDocument>[0]).promise
}

// renderPage：把第 n 页按宽度 cssW（CSS 像素）画进 canvas；返回可取消的任务
export async function renderPage(doc: PDFDocumentProxy, n: number, canvas: HTMLCanvasElement, cssW: number) {
  const page = await doc.getPage(n)
  const base = page.getViewport({ scale: 1 })
  const dpr = Math.min(window.devicePixelRatio || 1, 3)
  const scale = cssW / base.width
  const vp = page.getViewport({ scale: scale * dpr })
  // iOS 上单个 canvas 面积有上限（约 1600 万像素），超过时降清晰度
  const limit = 16_000_000
  const shrink = vp.width * vp.height > limit ? Math.sqrt(limit / (vp.width * vp.height)) : 1
  const v = shrink < 1 ? page.getViewport({ scale: scale * dpr * shrink }) : vp
  canvas.width = Math.floor(v.width)
  canvas.height = Math.floor(v.height)
  canvas.style.width = `${cssW}px`
  canvas.style.height = `${(cssW * base.height) / base.width}px`
  return page.render({ canvas, viewport: v, annotationMode: AnnotationMode.DISABLE })
}

// pageRatio：各页高宽比（先排好占位，懒渲染时不跳）
export async function pageRatios(doc: PDFDocumentProxy): Promise<number[]> {
  const out: number[] = []
  for (let i = 1; i <= doc.numPages; i++) {
    const p = await doc.getPage(i)
    const v = p.getViewport({ scale: 1 })
    out.push(v.height / v.width)
  }
  return out
}
