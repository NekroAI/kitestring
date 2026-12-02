// 文案折叠与真实 DOM 溢出测量的纯逻辑（R-434）：
// - 统一支持 line-clamp 与 maxHeight 两种模式；
// - 基于真实 scrollHeight / clientHeight + 容差判定溢出，并配合 ResizeObserver / MutationObserver 响应容器缩放与内容变化；
// - 提供状态申请原文与通讯原文的真实差异判断，避免无隐藏内容时误显「展开 / 查看原文」按钮。

export type FoldMode =
  | { mode: 'clamp'; lines: number; tolerance?: number }
  | { mode: 'height'; maxHeight: number; tolerance?: number }

export type MeasurableElement = {
  readonly scrollHeight: number
  readonly clientHeight: number
  readonly firstElementChild?: unknown | null
}

export type ResizeObserverLike = {
  observe(target: unknown): void
  disconnect(): void
}

export type ResizeObserverCtor = new (cb: () => void) => ResizeObserverLike

export type MutationObserverLike = {
  observe(target: unknown, options?: { childList?: boolean; subtree?: boolean; characterData?: boolean }): void
  disconnect(): void
}

export type MutationObserverCtor = new (cb: () => void) => MutationObserverLike

export type OverflowState = {
  open: boolean
  collapsedHeight?: number | null
}

export type OverflowResult = {
  overflow: boolean
  collapsedHeight: number | null
}

export const DEFAULT_CLAMP_TOLERANCE = 2
export const DEFAULT_HEIGHT_TOLERANCE = 4

// estimateClampHeight：当元素处于展开态（已移除 line-clamp）且尚未记录过折叠高度时，按计算样式估算 N 行高度。
export function estimateClampHeight(el: unknown, lines: number): number | null {
  if (lines <= 0 || typeof getComputedStyle !== 'function' || typeof Element === 'undefined' || !(el instanceof Element)) return null
  const cs = getComputedStyle(el)
  const fontSize = parseFloat(cs.fontSize) || 14
  const rawLh = parseFloat(cs.lineHeight)
  const lh = Number.isFinite(rawLh) && rawLh > 0 ? rawLh : fontSize * 1.4
  const padY = (parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0)
  return lh * lines + padY
}

// isOverflowing：判断元素在当前折叠模式下是否确实存在被隐藏的溢出内容。
// - height 模式：比较 scrollHeight > maxHeight + tolerance（折叠与展开态均成立，容器变宽后立即感知不再溢出）。
// - clamp 模式：折叠态比较 scrollHeight > clientHeight + tolerance 并记住折叠高度；展开态比较 scrollHeight > collapsedHeight + tolerance。
export function isOverflowing(el: MeasurableElement, opts: FoldMode, state: OverflowState): OverflowResult {
  if (opts.mode === 'height') {
    const tol = opts.tolerance ?? DEFAULT_HEIGHT_TOLERANCE
    return {
      overflow: el.scrollHeight > opts.maxHeight + tol,
      collapsedHeight: opts.maxHeight,
    }
  }
  const tol = opts.tolerance ?? DEFAULT_CLAMP_TOLERANCE
  if (!state.open) {
    const overflow = el.clientHeight > 0 && el.scrollHeight > el.clientHeight + tol
    return {
      overflow,
      collapsedHeight: overflow ? el.clientHeight : (state.collapsedHeight ?? null),
    }
  }
  const limit = state.collapsedHeight ?? estimateClampHeight(el, opts.lines)
  if (limit == null || limit <= 0) {
    return { overflow: false, collapsedHeight: state.collapsedHeight ?? null }
  }
  return {
    overflow: el.scrollHeight > limit + tol,
    collapsedHeight: limit,
  }
}

export type ObserveOverflowOptions = {
  observeInner?: boolean
  ResizeObserverCtor?: ResizeObserverCtor
  MutationObserverCtor?: MutationObserverCtor
}

// observeOverflow：立即测量一次，并通过 ResizeObserver（及可选 MutationObserver）在尺寸或子树文本变化时自动重测。
export function observeOverflow(el: MeasurableElement, measure: () => void, options: ObserveOverflowOptions = {}): () => void {
  measure()
  const RO = options.ResizeObserverCtor ?? (typeof ResizeObserver !== 'undefined' ? (ResizeObserver as unknown as ResizeObserverCtor) : undefined)
  const MO = options.MutationObserverCtor ?? (typeof MutationObserver !== 'undefined' ? (MutationObserver as unknown as MutationObserverCtor) : undefined)
  let ro: ResizeObserverLike | null = null
  let mo: MutationObserverLike | null = null
  if (RO) {
    ro = new RO(() => measure())
    ro.observe(el)
    if (options.observeInner && el.firstElementChild) {
      ro.observe(el.firstElementChild)
    }
  }
  if (MO) {
    mo = new MO(() => measure())
    mo.observe(el, { childList: true, subtree: true, characterData: true })
  }
  return () => {
    ro?.disconnect()
    mo?.disconnect()
  }
}

// plainText：把 Markdown 去掉语法符号，给折叠预览 / 卡片摘要用（标题、列表、粗体、链接、代码围栏都不留符号）。
export function plainText(md: string): string {
  return md
    .replace(/```[^\n]*\n?/g, '')
    .replace(/^\s{0,3}#{1,6}\s+/gm, '')
    .replace(/^\s*>\s?/gm, '')
    .replace(/^\s*(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?/gm, '')
    .replace(/^\s*([-*_]\s*){3,}$/gm, '')
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/(\*\*|__|~~)(.+?)\1/g, '$2')
    .replace(/(?<![\w*])[*_]([^*_\n]+)[*_](?![\w*])/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\n{2,}/g, '\n')
    .trim()
}

// firstLine：一句话说明——取去掉 Markdown 后的第一个非空行。
export function firstLine(s?: string | null): string {
  return (
    plainText(s ?? '')
      .split('\n')
      .map((x) => x.trim())
      .find(Boolean) ?? ''
  )
}

// hasExtraStatusDetail：审批抽屉状态申请（StatusReqNote）是否还有除首行 brief 之外的隐藏原文。
// 仅当存在非空 acceptance，或 detail 去掉 Markdown 后包含超过首行 brief 的额外行时才显示「展开需求原文」。
export function hasExtraStatusDetail(detail?: string | null, acceptance?: string | null): boolean {
  if ((acceptance ?? '').trim()) return true
  const lines = plainText(detail ?? '')
    .split('\n')
    .map((x) => x.trim())
    .filter(Boolean)
  return lines.length > 1
}

// hasDistinctRaw：通讯详情抽屉（CommsDrawer）的原文是否与展示正文不同；完全一致时不显示「查看原文」。
export function hasDistinctRaw(text?: string | null, full?: string | null): boolean {
  const f = (full ?? '').trim()
  if (!f) return false
  return f !== (text ?? '').trim()
}
