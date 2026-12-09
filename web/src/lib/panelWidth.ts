import { SPLIT_W } from './assets.ts'

// 宽屏面板宽度与左边缘拖拽调宽（R-698，D-13871）：
// - 普通 1440px 屏保持原有紧凑宽度，21:9 超宽屏（2560 / 3440）按视口比例舒展到更高上限。
// - 支持桌面端左边缘拖拽调宽（按面板类型持久化到 localStorage）与双击恢复默认，拖拽与恢复都受当前视口安全边界限制。
// 纯函数不碰 React / DOM，便于单测。

export type PanelKind = 'normal' | 'wide' | 'approval' | 'split'

export type PanelWidthSpec = {
  min: number
  vw: number
  max: number
  dragMin: number
}

export const PANEL_SPECS: Record<PanelKind, PanelWidthSpec> = {
  normal: { min: 520, vw: 28, max: 680, dragMin: 420 },
  wide: { min: 640, vw: 32, max: 960, dragMin: 480 },
  approval: { min: 860, vw: 42, max: 1200, dragMin: 640 },
  split: { min: SPLIT_W.min, vw: SPLIT_W.vw, max: SPLIT_W.max, dragMin: 460 },
}

export const ASIDE_MIN = 460
export const ASIDE_GAP = 24
export const ASIDE_SPEC = { min: 640, vw: 32, max: 960 }
export const PANEL_MARGIN = 16
export const PANEL_MIN_BACKDROP = 80
export const SPLIT_MIN_WALL = 520

export function panelKindOf(wide?: boolean | 'approval'): Exclude<PanelKind, 'split'> {
  return wide === 'approval' ? 'approval' : wide ? 'wide' : 'normal'
}

export function defaultPanelWidth(kind: PanelKind, viewport: number): number {
  const s = PANEL_SPECS[kind]
  const raw = Math.round(Math.min(s.max, Math.max(s.min, (viewport * s.vw) / 100)))
  if (kind === 'split') return raw
  return Math.min(raw, Math.max(320, viewport - PANEL_MARGIN))
}

export function panelDragBounds(kind: PanelKind, viewport: number, containerWidth?: number): { min: number; max: number } {
  if (kind === 'split') {
    const avail = containerWidth && containerWidth > 0 ? containerWidth : Math.max(viewport - 296, 960)
    const min = Math.min(PANEL_SPECS.split.dragMin, Math.max(360, avail - 360))
    const max = Math.max(min, Math.min(Math.round(avail * 0.68), avail - SPLIT_MIN_WALL))
    return { min, max }
  }
  const cap = Math.max(320, viewport - PANEL_MARGIN)
  const min = Math.min(PANEL_SPECS[kind].dragMin, cap)
  const max = Math.max(min, Math.min(cap, viewport - PANEL_MIN_BACKDROP, Math.round(viewport * 0.88)))
  return { min, max }
}

export function resolvePanelWidth(kind: PanelKind, saved: number | null | undefined, viewport: number, containerWidth?: number): number {
  const bounds = panelDragBounds(kind, viewport, containerWidth)
  if (saved != null && Number.isFinite(saved) && saved > 0) {
    return Math.round(Math.min(bounds.max, Math.max(bounds.min, saved)))
  }
  const def = defaultPanelWidth(kind, viewport)
  return kind === 'split' ? Math.min(bounds.max, Math.max(bounds.min, def)) : def
}

// dragNextWidth：左边缘手柄往左拖（currentX < startX）变宽，往右拖变窄，限制在安全边界内。
export function dragNextWidth(startWidth: number, startX: number, currentX: number, bounds: { min: number; max: number }): number {
  const next = Math.round(startWidth + (startX - currentX))
  return Math.min(bounds.max, Math.max(bounds.min, next))
}

export function asideFitsSideBySide(viewport: number, mainWidth: number): boolean {
  return viewport >= mainWidth + ASIDE_GAP + ASIDE_MIN
}

export function asideSideWidth(viewport: number, mainWidth: number): number {
  const maxByVw = Math.round(Math.min(ASIDE_SPEC.max, Math.max(ASIDE_SPEC.min, (viewport * ASIDE_SPEC.vw) / 100)))
  const avail = Math.max(0, viewport - mainWidth - ASIDE_GAP)
  return Math.min(maxByVw, avail)
}

export const panelWidthStorageKey = (kind: PanelKind) => `ks.panel.w.${kind}`

export function parseSavedWidth(raw: string | null | undefined): number | null {
  if (!raw) return null
  const n = Number(raw)
  if (!Number.isFinite(n) || n < 200) return null
  return Math.round(n)
}
